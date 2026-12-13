package git

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shelveMenagerie builds a shelf with a tracked modification, an
// untracked regular file (executable, nested), and an untracked
// symlink, and returns it.
func shelveMenagerie(t *testing.T, dir string, repo *Repo) Shelf {
	t.Helper()
	ctx := context.Background()
	write(t, dir, "a.txt", "shelved\n")
	write(t, dir, "sub/notes.txt", "untracked notes\n")
	if err := os.Chmod(filepath.Join(dir, "sub/notes.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	shelf, err := repo.Shelve(ctx, "portable work",
		changesFor(t, repo, "a.txt", "sub/notes.txt", "link.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return shelf
}

func TestShelfExportImportRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	shelf := shelveMenagerie(t, dir, repo)

	var archive bytes.Buffer
	if err := repo.ExportShelf(ctx, shelf.ID, &archive); err != nil {
		t.Fatal(err)
	}
	// Export is read-only: the original shelf is still there.
	if shelves, _ := repo.ListShelves(ctx); len(shelves) != 1 {
		t.Fatalf("shelves after export = %+v", shelves)
	}
	if name := ShelfArchiveFileName(shelf); name != "portable-work.headlane-shelf.zip" {
		t.Fatalf("archive file name = %q", name)
	}

	// Delete the original, import into a different clone of the
	// same history, and unshelve there.
	if err := repo.DeleteShelf(ctx, shelf.ID); err != nil {
		t.Fatal(err)
	}
	dir2 := initRepo(t)
	write(t, dir2, "a.txt", "one\n")
	commitAll(t, dir2, "first")
	repo2 := openRepo(t, dir2)

	imported, err := repo2.ImportShelf(ctx, bytes.NewReader(archive.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if imported.ID == shelf.ID || imported.ID == "" {
		t.Fatalf("imported ID = %q, want a fresh ID (original %q)", imported.ID, shelf.ID)
	}
	if imported.Name != shelf.Name || !imported.Created.Equal(shelf.Created) ||
		len(imported.Files) != 1 || len(imported.Untracked) != 2 {
		t.Fatalf("imported shelf = %+v, want metadata preserved from %+v", imported, shelf)
	}
	// Importing again yields a second shelf, never an overwrite.
	again, err := repo2.ImportShelf(ctx, bytes.NewReader(archive.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if again.ID == imported.ID {
		t.Fatalf("second import reused ID %q", again.ID)
	}
	if shelves, _ := repo2.ListShelves(ctx); len(shelves) != 2 {
		t.Fatalf("shelves after two imports = %+v", shelves)
	}
	if err := repo2.DeleteShelf(ctx, again.ID); err != nil {
		t.Fatal(err)
	}

	// Unshelve in the other repo restores everything, mode and
	// symlink included.
	if _, err := repo2.Unshelve(ctx, imported.ID, true); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir2, "a.txt")); string(data) != "shelved\n" {
		t.Fatalf("a.txt = %q, want shelved content", data)
	}
	notes := filepath.Join(dir2, "sub/notes.txt")
	if data, _ := os.ReadFile(notes); string(data) != "untracked notes\n" {
		t.Fatalf("notes = %q", data)
	}
	// The mode is preserved in the shelf metadata exactly; the
	// restored file's mode is that mode filtered by the process
	// umask, as with any file creation (git checkout included),
	// so assert the executable bit survives rather than 0755
	// verbatim.
	for _, f := range imported.Untracked {
		if f.Path == "sub/notes.txt" && f.Mode.Perm() != 0o755 {
			t.Fatalf("imported notes mode = %v, want 0755 in metadata", f.Mode.Perm())
		}
	}
	if info, err := os.Stat(notes); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("notes mode = %v err=%v, want executable bit preserved", info.Mode().Perm(), err)
	}
	if target, err := os.Readlink(filepath.Join(dir2, "link.txt")); err != nil || target != "a.txt" {
		t.Fatalf("link.txt -> %q err=%v, want a.txt", target, err)
	}
}

func TestShelfExportImportFile(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	write(t, dir, "a.txt", "two\n")
	shelf, err := repo.Shelve(ctx, "file form", changesFor(t, repo, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), ShelfArchiveFileName(shelf))
	if err := repo.ExportShelfFile(ctx, shelf.ID, archivePath); err != nil {
		t.Fatal(err)
	}
	imported, err := repo.ImportShelfFile(ctx, archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if imported.ID == shelf.ID || imported.Name != "file form" {
		t.Fatalf("imported = %+v", imported)
	}
	if _, err := repo.ImportShelfFile(ctx, filepath.Join(t.TempDir(), "nope.zip")); err == nil {
		t.Fatal("import of missing file succeeded")
	}
	if err := repo.ExportShelf(ctx, "no-such-shelf", &bytes.Buffer{}); err == nil {
		t.Fatal("export of missing shelf succeeded")
	}
}

// buildArchive assembles a zip from raw entries, for hostile and
// corrupt archive tests.
func buildArchive(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func manifestJSON(t *testing.T, shelf Shelf) string {
	t.Helper()
	data, err := json.Marshal(shelfArchiveManifest{
		Magic: ShelfArchiveMagic, Version: ShelfArchiveVersion, Shelf: shelf,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestImportShelfRejectsHostileAndCorrupt(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	untrackedShelf := Shelf{
		Name:      "x",
		Untracked: []ShelfFile{{Path: "notes.txt", Mode: 0o644}},
	}
	cases := map[string][]byte{
		"not a zip": []byte("this is not an archive at all"),
		"empty":     {},
		"zip without manifest": buildArchive(t, map[string]string{
			"changes.patch": "diff --git a/a.txt b/a.txt\n",
		}),
		"traversal entry": buildArchive(t, map[string]string{
			shelfArchiveManifestName: manifestJSON(t, untrackedShelf),
			"untracked/notes.txt":    "hi\n",
			"untracked/../../evil":   "pwned",
		}),
		"absolute entry": buildArchive(t, map[string]string{
			shelfArchiveManifestName: manifestJSON(t, untrackedShelf),
			"untracked/notes.txt":    "hi\n",
			"/tmp/evil":              "pwned",
		}),
		"undeclared payload": buildArchive(t, map[string]string{
			shelfArchiveManifestName: manifestJSON(t, untrackedShelf),
			"untracked/notes.txt":    "hi\n",
			"untracked/extra.txt":    "surprise",
		}),
		"missing payload": buildArchive(t, map[string]string{
			shelfArchiveManifestName: manifestJSON(t, untrackedShelf),
		}),
		"manifest path traversal": buildArchive(t, map[string]string{
			shelfArchiveManifestName: manifestJSON(t, Shelf{
				Name:      "x",
				Untracked: []ShelfFile{{Path: "../evil.txt", Mode: 0o644}},
			}),
			"untracked/../evil.txt": "pwned",
		}),
		"patch without tracked files": buildArchive(t, map[string]string{
			shelfArchiveManifestName: manifestJSON(t, untrackedShelf),
			"untracked/notes.txt":    "hi\n",
			"changes.patch":          "diff --git a/a.txt b/a.txt\n",
		}),
		"corrupt manifest": buildArchive(t, map[string]string{
			shelfArchiveManifestName: "{not json",
		}),
	}
	// Wrong magic and unsupported version need manifest surgery.
	var wrongMagic shelfArchiveManifest
	if err := json.Unmarshal([]byte(manifestJSON(t, untrackedShelf)), &wrongMagic); err != nil {
		t.Fatal(err)
	}
	wrongMagic.Magic = "something-else"
	data, _ := json.Marshal(wrongMagic)
	cases["wrong magic"] = buildArchive(t, map[string]string{
		shelfArchiveManifestName: string(data),
		"untracked/notes.txt":    "hi\n",
	})
	wrongMagic.Magic = ShelfArchiveMagic
	wrongMagic.Version = ShelfArchiveVersion + 1
	data, _ = json.Marshal(wrongMagic)
	cases["unsupported version"] = buildArchive(t, map[string]string{
		shelfArchiveManifestName: string(data),
		"untracked/notes.txt":    "hi\n",
	})

	for name, archive := range cases {
		if _, err := repo.ImportShelf(ctx, bytes.NewReader(archive)); !errors.Is(err, ErrInvalidShelfArchive) {
			t.Errorf("%s: err = %v, want ErrInvalidShelfArchive", name, err)
		}
	}
	// No partial shelf, no escaped file, from any of them.
	if shelves, err := repo.ListShelves(ctx); err != nil || len(shelves) != 0 {
		t.Fatalf("shelves after rejected imports = %+v err=%v, want none", shelves, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal wrote into the worktree: stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil")); !os.IsNotExist(err) {
		t.Fatalf("traversal wrote outside the repo: stat err = %v", err)
	}
}

func TestImportShelfRejectsSymlinkEntry(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(shelfArchiveManifestName)
	_, _ = w.Write([]byte(manifestJSON(t, Shelf{
		Name:      "x",
		Untracked: []ShelfFile{{Path: "notes.txt", Mode: 0o644}},
	})))
	header := &zip.FileHeader{Name: "untracked/notes.txt", Method: zip.Deflate}
	header.SetMode(os.ModeSymlink | 0o777)
	w, _ = zw.CreateHeader(header)
	_, _ = w.Write([]byte("/etc/passwd"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ImportShelf(ctx, bytes.NewReader(buf.Bytes())); !errors.Is(err, ErrInvalidShelfArchive) ||
		!strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("err = %v, want symlink-entry rejection", err)
	}
}

func TestIndexBuildOffer(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	repo := openRepo(t, dir)

	// Empty repository: no commits, no offers, no error.
	offer, err := repo.IndexBuildOffer(ctx)
	if err != nil || offer.Commits != 0 || offer.Large || offer.OfferSearchIndex || offer.OfferCommitGraph {
		t.Fatalf("empty offer = %+v err=%v", offer, err)
	}

	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	write(t, dir, "a.txt", "two\n")
	commitAll(t, dir, "second")
	repo = openRepo(t, dir)

	// Small history: below the real threshold, nothing offered.
	offer, err = repo.IndexBuildOffer(ctx)
	if err != nil || offer.Commits != 2 || offer.Large || offer.OfferSearchIndex || offer.OfferCommitGraph {
		t.Fatalf("small offer = %+v err=%v", offer, err)
	}
	if offer.SearchIndexExists || offer.CommitGraph.Exists {
		t.Fatalf("small offer claims indexes exist: %+v", offer)
	}

	// Same repo judged against a low threshold: large, both
	// offered.
	offer, err = repo.indexBuildOffer(ctx, 2)
	if err != nil || !offer.Large || !offer.OfferSearchIndex || !offer.OfferCommitGraph {
		t.Fatalf("large offer = %+v err=%v, want both offered", offer, err)
	}

	// Build both (explicitly, as the UI would after the user
	// accepts): neither is offered again.
	if _, err := repo.BuildSearchIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.WriteCommitGraph(ctx); err != nil {
		t.Fatal(err)
	}
	offer, err = repo.indexBuildOffer(ctx, 2)
	if err != nil || offer.OfferSearchIndex || offer.OfferCommitGraph {
		t.Fatalf("offer after building = %+v err=%v, want none", offer, err)
	}
	if !offer.SearchIndexExists || !offer.SearchIndexFresh || !offer.CommitGraph.Exists {
		t.Fatalf("offer after building misses existing state: %+v", offer)
	}

	// A new commit makes the index stale: refresh is offered,
	// the commit-graph (which exists) is not.
	write(t, dir, "a.txt", "three\n")
	commitAll(t, dir, "third")
	offer, err = repo.indexBuildOffer(ctx, 2)
	if err != nil || !offer.OfferSearchIndex || offer.OfferCommitGraph {
		t.Fatalf("stale offer = %+v err=%v, want index refresh only", offer, err)
	}
	if !offer.SearchIndexExists || offer.SearchIndexFresh {
		t.Fatalf("stale offer index state = %+v, want exists+stale", offer)
	}
}
