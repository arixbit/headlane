package git

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Batch 6 engine pieces: shelf export/import (a shelf as one
// portable archive file, so parked work can move between
// clones/machines — the per-worktree shelf store's documented
// limit) and the index-build offer probe (is this history large
// enough that the UI should offer the opt-in search index /
// commit-graph, and do they already exist?).
//
// Nothing here builds an index or writes a commit-graph: the
// offer probe only reads, exactly like SearchIndexStatus and
// CommitGraphInfo. Building stays the explicit, opted-in
// BuildSearchIndex / WriteCommitGraph actions.

// --- Shelf export / import ---------------------------------------
//
// Archive format (version 1): a zip with exactly these entries:
//
//	headlane-shelf.json   manifest: magic, version, export time,
//	                      and the shelf metadata (name, created,
//	                      branch, HEAD, tracked files, untracked
//	                      files with modes and symlink targets)
//	changes.patch         the tracked-changes patch, present iff
//	                      the shelf has tracked files
//	untracked/<path>      verbatim bytes of each regular untracked
//	                      file; symlinks have no entry — their
//	                      target lives in the manifest
//
// Import is paranoid because an archive is untrusted input (it
// may come from another machine or another person): size caps on
// the archive and on the total uncompressed payload, a strict
// entry whitelist, zip-slip rejection, symlink-entry rejection,
// and manifest/payload cross-checks (every declared regular
// untracked file has exactly one entry, every entry is declared,
// patch presence matches the tracked file list). The shelf lands
// under a fresh ID in a .tmp- directory renamed into place only
// after every check passes, so a corrupt or hostile archive
// leaves no partial shelf and never overwrites an existing one.

const (
	// ShelfArchiveMagic is the manifest magic identifying a
	// Headlane shelf archive.
	ShelfArchiveMagic = "headlane-shelf"
	// ShelfArchiveVersion is the archive format version this
	// build writes and the newest it can read.
	ShelfArchiveVersion = 1
	// MaxShelfArchiveBytes caps an archive read on import (and
	// is the export-side budget the uncompressed cap is checked
	// against before anything is written).
	MaxShelfArchiveBytes = 256 << 20
	// MaxShelfArchiveUncompressedBytes caps the total
	// uncompressed payload (manifest + patch + untracked
	// copies), the zip-bomb guard.
	MaxShelfArchiveUncompressedBytes = 512 << 20

	shelfArchiveManifestName = "headlane-shelf.json"
	shelfArchiveMaxEntries   = 100_000
)

// ErrInvalidShelfArchive wraps every import validation failure:
// not a zip, wrong magic, unsupported version, traversal entry,
// corrupt or inconsistent payload. The wrapped message names the
// specific problem; errors.Is distinguishes "this file is not a
// usable shelf archive" from an I/O failure in the shelf store.
var ErrInvalidShelfArchive = errors.New("invalid shelf archive")

// shelfArchiveManifest is the headlane-shelf.json entry. Shelf.ID
// records the ID the shelf had where it was exported, for
// provenance only — import always assigns a new ID.
type shelfArchiveManifest struct {
	Magic      string    `json:"magic"`
	Version    int       `json:"version"`
	ExportedAt time.Time `json:"exportedAt"`
	Shelf      Shelf     `json:"shelf"`
}

// ShelfArchiveFileName is the suggested file name for exporting
// shelf: its name reduced to filename-safe characters plus the
// archive suffix, for a save dialog's default.
func ShelfArchiveFileName(shelf Shelf) string {
	var b strings.Builder
	for _, r := range shelf.Name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), "-.")
	if name == "" {
		name = "shelf"
	}
	if len(name) > 80 {
		name = strings.Trim(name[:80], "-.")
	}
	return name + ".headlane-shelf.zip"
}

// ExportShelf writes shelf id as a single archive to w. The
// shelf itself is untouched. A shelf whose stored copies are
// missing or whose payload exceeds the size cap is refused
// before anything is written; a write failure mid-archive leaves
// a partial archive in w, which the caller must discard
// (ExportShelfFile is the atomic-to-disk form).
func (r *Repo) ExportShelf(ctx context.Context, id string, w io.Writer) error {
	shelf, err := r.loadShelf(ctx, id)
	if err != nil {
		return err
	}
	dir, err := r.shelfDir(ctx, id)
	if err != nil {
		return err
	}

	// Resolve and size every payload file up front, so a
	// missing copy or an over-cap shelf fails before w sees a
	// single byte.
	type payload struct {
		entry string
		file  string // stored copy on disk
		mode  fs.FileMode
		size  int64
	}
	var payloads []payload
	var total int64
	if len(shelf.Files) > 0 {
		patchPath := filepath.Join(dir, shelfPatchName)
		info, err := os.Stat(patchPath)
		if err != nil {
			return fmt.Errorf("shelf %q is missing its patch: %w", shelf.Name, err)
		}
		payloads = append(payloads, payload{shelfPatchName, patchPath, 0o644, info.Size()})
		total += info.Size()
	}
	for _, f := range shelf.Untracked {
		if f.Link != "" {
			continue // symlink: target is in the manifest
		}
		stored, err := shelfCopyPath(dir, f.Path)
		if err != nil {
			return err
		}
		info, err := os.Stat(stored)
		if err != nil {
			return fmt.Errorf("shelf %q is missing its copy of %s: %w", shelf.Name, f.Path, err)
		}
		mode := f.Mode.Perm()
		if mode == 0 {
			mode = 0o644
		}
		payloads = append(payloads, payload{"untracked/" + f.Path, stored, mode, info.Size()})
		total += info.Size()
	}
	if total > MaxShelfArchiveUncompressedBytes {
		return fmt.Errorf("shelf %q is %d bytes uncompressed, over the %d-byte archive cap; export refused",
			shelf.Name, total, MaxShelfArchiveUncompressedBytes)
	}

	manifest, err := json.MarshalIndent(shelfArchiveManifest{
		Magic:      ShelfArchiveMagic,
		Version:    ShelfArchiveVersion,
		ExportedAt: time.Now().UTC(),
		Shelf:      shelf,
	}, "", "  ")
	if err != nil {
		return err
	}

	zw := zip.NewWriter(w)
	writeEntry := func(name string, mode fs.FileMode, data []byte, file string) error {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(mode)
		if !shelf.Created.IsZero() {
			header.Modified = shelf.Created
		}
		entry, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		if file == "" {
			_, err = entry.Write(data)
			return err
		}
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(entry, f)
		return err
	}
	if err := writeEntry(shelfArchiveManifestName, 0o644, append(manifest, '\n'), ""); err != nil {
		return fmt.Errorf("export shelf %q: %w", shelf.Name, err)
	}
	for _, p := range payloads {
		if err := writeEntry(p.entry, p.mode, nil, p.file); err != nil {
			return fmt.Errorf("export shelf %q: %w", shelf.Name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("export shelf %q: %w", shelf.Name, err)
	}
	return nil
}

// ExportShelfFile is ExportShelf to a path, atomically: the
// archive is written to a temporary file beside path and renamed
// over it, so a failed export never leaves a truncated archive
// where a good one (or the save dialog's target) was. Overwriting
// an existing file is the caller's confirmed choice (the save
// dialog's), as with any export.
func (r *Repo) ExportShelfFile(ctx context.Context, id, path string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".headlane-shelf-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := r.ExportShelf(ctx, id, tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// ImportShelf reads a shelf archive and stores it as a new shelf
// in this repository, returning it. The imported shelf always
// gets a fresh ID — importing the same archive twice yields two
// shelves, and an existing shelf is never overwritten — while
// name, creation time, branch, HEAD, tracked file list, patch,
// and untracked copies (bytes, modes, symlink targets) are
// preserved as exported. Nothing is applied to the working tree;
// unshelving the imported shelf is the separate, existing
// Unshelve action, whose git apply --3way handles a HEAD that
// differs from the one the patch was made against.
//
// Every validation failure is ErrInvalidShelfArchive and leaves
// the shelf store exactly as it was.
func (r *Repo) ImportShelf(ctx context.Context, rd io.Reader) (Shelf, error) {
	data, err := io.ReadAll(io.LimitReader(rd, MaxShelfArchiveBytes+1))
	if err != nil {
		return Shelf{}, fmt.Errorf("read shelf archive: %w", err)
	}
	if int64(len(data)) > MaxShelfArchiveBytes {
		return Shelf{}, fmt.Errorf("%w: archive is over the %d-byte cap",
			ErrInvalidShelfArchive, MaxShelfArchiveBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Shelf{}, fmt.Errorf("%w: not a zip archive: %v", ErrInvalidShelfArchive, err)
	}
	if len(zr.File) > shelfArchiveMaxEntries {
		return Shelf{}, fmt.Errorf("%w: %d entries, over the %d-entry cap",
			ErrInvalidShelfArchive, len(zr.File), shelfArchiveMaxEntries)
	}

	// Whitelist and size-check every entry before reading any
	// payload: names must be the manifest, the patch, or an
	// untracked copy; no traversal segments, no absolute paths,
	// no symlink or special-file entries, no duplicates.
	entries := map[string]*zip.File{}
	var totalUncompressed uint64
	for _, f := range zr.File {
		if err := validateShelfArchiveEntryName(f.Name); err != nil {
			return Shelf{}, err
		}
		if strings.HasSuffix(f.Name, "/") {
			continue // directory entry (some zip tools add them); carries nothing
		}
		if mode := f.Mode(); !mode.IsRegular() {
			return Shelf{}, fmt.Errorf("%w: entry %q is not a regular file (%s)",
				ErrInvalidShelfArchive, f.Name, mode.Type())
		}
		if _, dup := entries[f.Name]; dup {
			return Shelf{}, fmt.Errorf("%w: duplicate entry %q", ErrInvalidShelfArchive, f.Name)
		}
		entries[f.Name] = f
		totalUncompressed += f.UncompressedSize64
		if totalUncompressed > MaxShelfArchiveUncompressedBytes {
			return Shelf{}, fmt.Errorf("%w: uncompressed payload is over the %d-byte cap",
				ErrInvalidShelfArchive, MaxShelfArchiveUncompressedBytes)
		}
	}

	manifestEntry, ok := entries[shelfArchiveManifestName]
	if !ok {
		return Shelf{}, fmt.Errorf("%w: no %s manifest — not a Headlane shelf archive",
			ErrInvalidShelfArchive, shelfArchiveManifestName)
	}
	manifestData, err := readShelfArchiveEntry(manifestEntry)
	if err != nil {
		return Shelf{}, err
	}
	var manifest shelfArchiveManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return Shelf{}, fmt.Errorf("%w: corrupt manifest: %v", ErrInvalidShelfArchive, err)
	}
	if manifest.Magic != ShelfArchiveMagic {
		return Shelf{}, fmt.Errorf("%w: manifest magic %q, want %q",
			ErrInvalidShelfArchive, manifest.Magic, ShelfArchiveMagic)
	}
	if manifest.Version != ShelfArchiveVersion {
		return Shelf{}, fmt.Errorf("%w: archive version %d, this build reads version %d",
			ErrInvalidShelfArchive, manifest.Version, ShelfArchiveVersion)
	}
	shelf := manifest.Shelf
	if err := validateImportedShelf(shelf, entries); err != nil {
		return Shelf{}, err
	}

	// All checks passed. Materialize into a .tmp- directory
	// (invisible to ListShelves) and rename into place under a
	// fresh ID; any failure removes the temp directory.
	shelvesDir, err := r.shelvesDir(ctx)
	if err != nil {
		return Shelf{}, err
	}
	if err := os.MkdirAll(shelvesDir, 0o755); err != nil {
		return Shelf{}, err
	}
	tmpDir, err := os.MkdirTemp(shelvesDir, ".tmp-")
	if err != nil {
		return Shelf{}, err
	}
	defer os.RemoveAll(tmpDir)

	if patchEntry, ok := entries[shelfPatchName]; ok {
		patch, err := readShelfArchiveEntry(patchEntry)
		if err != nil {
			return Shelf{}, err
		}
		if err := os.WriteFile(filepath.Join(tmpDir, shelfPatchName), patch, 0o644); err != nil {
			return Shelf{}, err
		}
	}
	for _, f := range shelf.Untracked {
		if f.Link != "" {
			continue
		}
		content, err := readShelfArchiveEntry(entries["untracked/"+f.Path])
		if err != nil {
			return Shelf{}, err
		}
		dest, err := shelfCopyPath(tmpDir, f.Path)
		if err != nil {
			return Shelf{}, fmt.Errorf("%w: %v", ErrInvalidShelfArchive, err)
		}
		// Belt and braces on top of shelfCopyPath: the resolved
		// destination must stay inside the temp shelf's
		// untracked store on this platform's separator rules
		// too (a backslash segment is a separator on Windows).
		rel, err := filepath.Rel(filepath.Join(tmpDir, "untracked"), dest)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return Shelf{}, fmt.Errorf("%w: untracked path %q escapes the shelf store",
				ErrInvalidShelfArchive, f.Path)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return Shelf{}, err
		}
		if err := os.WriteFile(dest, content, 0o644); err != nil {
			return Shelf{}, err
		}
	}

	shelf.ID, err = newShelfID(shelvesDir)
	if err != nil {
		return Shelf{}, err
	}
	if strings.TrimSpace(shelf.Name) == "" {
		shelf.Name = "Imported shelf"
	}
	// Modes are permission bits only, whatever the manifest
	// claimed; restoreShelfCopy already defaults 0 to 0644.
	for i := range shelf.Untracked {
		shelf.Untracked[i].Mode = shelf.Untracked[i].Mode.Perm()
	}
	meta, err := json.MarshalIndent(shelf, "", "  ")
	if err != nil {
		return Shelf{}, err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, shelfMetaName), append(meta, '\n'), 0o644); err != nil {
		return Shelf{}, err
	}
	if err := os.Rename(tmpDir, filepath.Join(shelvesDir, shelf.ID)); err != nil {
		return Shelf{}, err
	}
	return shelf, nil
}

// ImportShelfFile is ImportShelf from a path.
func (r *Repo) ImportShelfFile(ctx context.Context, path string) (Shelf, error) {
	f, err := os.Open(path)
	if err != nil {
		return Shelf{}, err
	}
	defer f.Close()
	return r.ImportShelf(ctx, f)
}

// validateShelfArchiveEntryName rejects zip-slip shapes and
// anything outside the archive's entry whitelist. Segments are
// split on both separators: a backslash is an ordinary filename
// character on Linux but a separator on Windows, and an archive
// must be safe to import on either.
func validateShelfArchiveEntryName(name string) error {
	invalid := func(why string) error {
		return fmt.Errorf("%w: entry %q %s", ErrInvalidShelfArchive, name, why)
	}
	if name == "" || strings.ContainsRune(name, 0) {
		return invalid("has an empty or NUL-containing name")
	}
	if path.IsAbs(name) || filepath.IsAbs(name) {
		return invalid("is an absolute path")
	}
	for _, segment := range strings.FieldsFunc(name, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if segment == ".." {
			return invalid("escapes the shelf store (path traversal)")
		}
	}
	trimmed := strings.TrimSuffix(name, "/")
	switch {
	case trimmed == shelfArchiveManifestName, trimmed == shelfPatchName:
		if strings.HasSuffix(name, "/") {
			return invalid("is a directory where a file belongs")
		}
	case strings.HasPrefix(name, "untracked/"):
		if len(name) == len("untracked/") {
			return invalid("names no untracked file")
		}
	default:
		return invalid("is not part of a shelf archive")
	}
	return nil
}

// validateImportedShelf cross-checks the manifest against the
// archive entries: paths are repo-relative and safe, untracked
// declarations and payload entries match exactly, and the patch
// is present iff tracked files are declared.
func validateImportedShelf(shelf Shelf, entries map[string]*zip.File) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidShelfArchive, fmt.Sprintf(format, args...))
	}
	if len(shelf.Files) > shelfArchiveMaxEntries || len(shelf.Untracked) > shelfArchiveMaxEntries {
		return invalid("manifest declares too many files")
	}
	if len(shelf.Files) == 0 && len(shelf.Untracked) == 0 {
		return invalid("manifest declares no files — an empty shelf")
	}
	for _, f := range shelf.Files {
		if err := validateShelfRelPath(f.Path); err != nil {
			return err
		}
		if f.OrigPath != "" {
			if err := validateShelfRelPath(f.OrigPath); err != nil {
				return err
			}
		}
	}
	_, hasPatch := entries[shelfPatchName]
	switch {
	case len(shelf.Files) > 0 && !hasPatch:
		return invalid("manifest declares %d tracked file(s) but the archive has no %s",
			len(shelf.Files), shelfPatchName)
	case len(shelf.Files) == 0 && hasPatch:
		return invalid("archive has a %s but the manifest declares no tracked files", shelfPatchName)
	case hasPatch && entries[shelfPatchName].UncompressedSize64 == 0:
		return invalid("%s is empty", shelfPatchName)
	}

	declared := map[string]bool{}
	for _, f := range shelf.Untracked {
		if err := validateShelfRelPath(f.Path); err != nil {
			return err
		}
		if declared[f.Path] {
			return invalid("untracked file %q is declared twice", f.Path)
		}
		declared[f.Path] = true
		_, hasEntry := entries["untracked/"+f.Path]
		switch {
		case f.Link != "" && hasEntry:
			return invalid("untracked symlink %q also has a payload entry", f.Path)
		case f.Link == "" && !hasEntry:
			return invalid("untracked file %q has no payload entry", f.Path)
		}
	}
	for name := range entries {
		if !strings.HasPrefix(name, "untracked/") {
			continue
		}
		if !declared[strings.TrimPrefix(name, "untracked/")] {
			return invalid("payload entry %q is not declared in the manifest", name)
		}
	}
	return nil
}

// validateShelfRelPath is the manifest-path form of the
// traversal check: repo-relative, no absolute prefix, no ".."
// segment under either separator.
func validateShelfRelPath(p string) error {
	if p == "" || strings.ContainsRune(p, 0) || path.IsAbs(p) || filepath.IsAbs(p) {
		return fmt.Errorf("%w: unsafe path %q in manifest", ErrInvalidShelfArchive, p)
	}
	for _, segment := range strings.FieldsFunc(p, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if segment == ".." {
			return fmt.Errorf("%w: path %q escapes the repository", ErrInvalidShelfArchive, p)
		}
	}
	return nil
}

// readShelfArchiveEntry reads one entry with the uncompressed
// cap enforced on the actual bytes, not only the header's claim
// (a lying header is exactly the zip-bomb shape).
func readShelfArchiveEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: entry %q: %v", ErrInvalidShelfArchive, f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, MaxShelfArchiveUncompressedBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: entry %q is corrupt: %v", ErrInvalidShelfArchive, f.Name, err)
	}
	if int64(len(data)) > MaxShelfArchiveUncompressedBytes {
		return nil, fmt.Errorf("%w: entry %q is over the %d-byte uncompressed cap",
			ErrInvalidShelfArchive, f.Name, MaxShelfArchiveUncompressedBytes)
	}
	return data, nil
}

// newShelfID mints an ID in Shelve's format that does not
// collide with an existing shelf directory.
func newShelfID(shelvesDir string) (string, error) {
	for range 16 {
		var raw [6]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		id := time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(raw[:])
		if _, err := os.Stat(filepath.Join(shelvesDir, id)); errors.Is(err, os.ErrNotExist) {
			return id, nil
		}
	}
	return "", errors.New("could not mint a unique shelf ID")
}

// --- Index-build offer -------------------------------------------

// LargeRepoCommitThreshold is the history size at which the UI
// should offer the opt-in search index and commit-graph: below
// it a full git log walk answers a text search fast enough that
// prompting would be noise; at and above it the probe numbers
// (50k commits: first Log page ~610ms unindexed, text search
// seconds at 200k) say the indexes earn their disk. It is an
// offer threshold only — nothing builds automatically at any
// size.
const LargeRepoCommitThreshold = 20_000

// IndexBuildOffer is the read-only probe behind a "this
// repository is large — build the search index / commit-graph?"
// prompt. OfferSearchIndex / OfferCommitGraph are the two
// decisions the UI needs; the rest is the evidence to show with
// them ("24,318 commits; no search index yet").
type IndexBuildOffer struct {
	// Commits is the history size over the Log revision set
	// (branches, remotes, tags, HEAD) — the set the search
	// index would cover.
	Commits int
	// Large reports Commits >= LargeRepoCommitThreshold.
	Large bool
	// SearchIndexExists reports a usable persisted index is
	// present (a corrupt or wrong-version file counts as
	// absent: the remedy is the same rebuild).
	SearchIndexExists bool
	// SearchIndexFresh reports the existing index still
	// matches the repository; stale means OfferSearchIndex
	// offers a refresh rather than a first build.
	SearchIndexFresh bool
	// SearchIndex is the existing index's stats, zero when
	// none exists.
	SearchIndex SearchIndexStats
	// CommitGraph is the commit-graph state, as
	// CommitGraphInfo reports it.
	CommitGraph CommitGraphInfo
	// OfferSearchIndex: large history and no fresh index, and
	// the history is within the index's commit cap (offering a
	// build that BuildSearchIndex would refuse is a broken
	// promise).
	OfferSearchIndex bool
	// OfferCommitGraph: large history and no commit-graph yet.
	// An existing graph is never offered a rewrite here;
	// freshness of the graph is git's own incremental concern.
	OfferCommitGraph bool
}

// IndexBuildOffer probes whether to offer building the opt-in
// search index and/or commit-graph. It only reads: a commit
// count, the index status, and the commit-graph stat. An empty
// repository reports zero commits and no offers, not an error.
func (r *Repo) IndexBuildOffer(ctx context.Context) (IndexBuildOffer, error) {
	return r.indexBuildOffer(ctx, LargeRepoCommitThreshold)
}

func (r *Repo) indexBuildOffer(ctx context.Context, threshold int) (IndexBuildOffer, error) {
	offer := IndexBuildOffer{}
	revs := r.searchIndexRevs(ctx)
	out, err := r.runner.Run(ctx, r.Root, append([]string{"rev-list", "--count"}, revs...)...)
	if err != nil {
		// An empty repository has no HEAD to count from some
		// rev sets; rev-list over no refs is 0, but be lenient:
		// no commits is the honest answer, not a probe failure.
		if r.headOID(ctx) != "" {
			return IndexBuildOffer{}, err
		}
	} else {
		count, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			return IndexBuildOffer{}, fmt.Errorf("git rev-list --count: bad count %q", strings.TrimSpace(string(out)))
		}
		offer.Commits = count
	}
	offer.Large = offer.Commits >= threshold

	stats, fresh, err := r.SearchIndexStatus(ctx)
	if err != nil {
		return IndexBuildOffer{}, err
	}
	offer.SearchIndex = stats
	offer.SearchIndexFresh = fresh
	// SearchIndexStatus reports zero stats for missing and for
	// corrupt alike; a readable-but-stale index reports real
	// stats. Exists is "readable index present" either way the
	// offer decision needs it: fresh or stale-but-readable.
	offer.SearchIndexExists = fresh || stats.Commits > 0 || !stats.BuiltAt.IsZero()

	graph, err := r.CommitGraphInfo(ctx)
	if err != nil {
		return IndexBuildOffer{}, err
	}
	offer.CommitGraph = graph

	offer.OfferSearchIndex = offer.Large && !offer.SearchIndexFresh &&
		offer.Commits <= MaxSearchIndexCommits
	offer.OfferCommitGraph = offer.Large && !graph.Exists
	return offer, nil
}
