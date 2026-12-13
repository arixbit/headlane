package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Batch 7 guards: bounded state reads, first-chunk binary
// detection, capped shelf-file diff. See guards.go.

// readFileCapped refuses over-limit with ErrFileTooLarge and
// passes ErrNotExist through; exactly at the limit reads.
func TestReadFileCapped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if data, err := readFileCapped(path, 5); err != nil || string(data) != "12345" {
		t.Errorf("at limit = %q, %v", data, err)
	}
	if _, err := readFileCapped(path, 4); !errors.Is(err, ErrFileTooLarge) {
		t.Errorf("over limit err = %v, want ErrFileTooLarge", err)
	}
	if _, err := readFileCapped(filepath.Join(dir, "nope"), 4); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing err = %v, want ErrNotExist", err)
	}
	if data, truncated, err := readFilePrefix(path, 3); err != nil || !truncated || string(data) != "123" {
		t.Errorf("prefix = %q truncated %v err %v", data, truncated, err)
	}
}

// An oversize changelists.json is corrupt-with-reason: Default
// state plus an error naming the guard, never loaded whole.
func TestLoadChangelistsOversize(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	headlane := filepath.Join(dir, ".git", "headlane")
	if err := os.MkdirAll(headlane, 0o755); err != nil {
		t.Fatal(err)
	}
	big := `{"version":1,"lists":[{"id":"default","name":"` +
		strings.Repeat("x", maxChangelistBytes) + `"}]}`
	if err := os.WriteFile(filepath.Join(headlane, "changelists.json"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	state, err := repo.LoadChangelists(context.Background())
	if !errors.Is(err, ErrFileTooLarge) || !strings.Contains(err.Error(), "changelists file") {
		t.Fatalf("oversize changelists err = %v, want ErrFileTooLarge naming the file", err)
	}
	if len(state.Lists) != 1 || state.ActiveID != DefaultChangelistID {
		t.Errorf("oversize changelists state = %+v, want Default", state)
	}
}

// An oversize shelf meta.json refuses by size, naming the shelf,
// through loadShelf and therefore ListShelves/ShelfFileDiff.
func TestLoadShelfMetaOversize(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	shelfDir := filepath.Join(dir, ".git", "headlane", "shelves", "bigmeta")
	if err := os.MkdirAll(shelfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	big := `{"name":"` + strings.Repeat("x", maxShelfMetaBytes) + `"}`
	if err := os.WriteFile(filepath.Join(shelfDir, shelfMetaName), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := repo.loadShelf(ctx, "bigmeta"); !errors.Is(err, ErrFileTooLarge) ||
		!strings.Contains(err.Error(), "shelf bigmeta") {
		t.Fatalf("oversize meta err = %v, want ErrFileTooLarge naming the shelf", err)
	}
	if _, err := repo.ListShelves(ctx); !errors.Is(err, ErrFileTooLarge) {
		t.Errorf("ListShelves oversize err = %v, want ErrFileTooLarge", err)
	}
}

// isBinaryChunk sniffs git's first-8000 window: NUL or invalid
// UTF-8 inside it is binary; either past it is not; a rune
// straddling the edge is not invalid.
func TestIsBinaryChunkWindow(t *testing.T) {
	cases := []struct {
		name string
		s    string
		want bool
	}{
		{"text", "hello\n", false},
		{"nul early", "a\x00b", true},
		{"invalid utf8 early", "a\xffb", true},
		{"nul at last sniff byte", strings.Repeat("x", binarySniffBytes-1) + "\x00", true},
		{"nul past window", strings.Repeat("x", binarySniffBytes) + "\x00", false},
		{"invalid past window", strings.Repeat("x", binarySniffBytes) + "\xff", false},
		{"rune straddling edge", strings.Repeat("x", binarySniffBytes-1) + "é" + "tail", false},
		{"multibyte text", strings.Repeat("é", binarySniffBytes), false},
	}
	for _, tc := range cases {
		if got := isBinaryChunk(tc.s); got != tc.want {
			t.Errorf("%s: isBinaryChunk = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// ThreePane binary detection is the same first-chunk test on
// every side: invalid UTF-8 (no NUL) empties only that side, a
// NUL past the sniff window keeps the text, and a binary HEAD /
// index beside a text working copy empties those sides only.
func TestThreePaneBinaryFirstChunkAllSides(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "text\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	// Invalid UTF-8, no NUL, in the working copy.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte{'b', 0xff, 'n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	pane, err := repo.ThreePaneCompare(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !pane.Binary || pane.Working != "" || pane.Head != "text\n" || pane.Staged != "text\n" {
		t.Fatalf("invalid-utf8 pane = %+v", pane)
	}

	// NUL past the sniff window: text, kept verbatim.
	late := strings.Repeat("x", binarySniffBytes+100) + "\x00tail\n"
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(late), 0o644); err != nil {
		t.Fatal(err)
	}
	pane, err = repo.ThreePaneCompare(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if pane.Binary || pane.Working != late {
		t.Fatalf("late-NUL pane binary=%v working len=%d, want text kept", pane.Binary, len(pane.Working))
	}

	// Binary committed (HEAD and index), text working copy.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte{'b', 0, 'n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "binary")
	write(t, dir, "a.txt", "back to text\n")
	pane, err = repo.ThreePaneCompare(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !pane.Binary || pane.Head != "" || pane.Staged != "" ||
		pane.Working != "back to text\n" || !pane.HeadExists || !pane.StagedExists {
		t.Fatalf("binary HEAD/index pane = %+v", pane)
	}
}

// ShelfFileDiff previews cap at maxShelfFileDiffBytes with a
// truncation marker — tracked patch section and untracked copy
// alike — while an under-cap diff returns unchanged.
func TestShelfFileDiffCapped(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	// ~6 MiB of lines: the tracked section and the untracked
	// synthesized diff both exceed the 4 MiB cap.
	big := strings.Repeat("0123456789abcdefghijklmnopqrstuvwxyz\n", 180_000)
	write(t, dir, "a.txt", big)
	write(t, dir, "notes.txt", big)
	shelf, err := repo.Shelve(ctx, "big", changesFor(t, repo, "a.txt", "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"a.txt", "notes.txt"} {
		diff, err := repo.ShelfFileDiff(ctx, shelf.ID, path)
		if err != nil {
			t.Fatalf("ShelfFileDiff(%s): %v", path, err)
		}
		if len(diff) > maxShelfFileDiffBytes+128 {
			t.Errorf("%s diff len = %d, want capped near %d", path, len(diff), maxShelfFileDiffBytes)
		}
		if !strings.HasPrefix(diff, "diff --git a/"+path) ||
			!strings.Contains(diff, "preview truncated") {
			t.Errorf("%s diff head/marker wrong: %.80q … %.80q", path, diff, diff[len(diff)-80:])
		}
	}

	// Unit: under-cap unchanged, single huge line cut mid-line
	// with the marker still appended.
	if got := capShelfFileDiff("small\n"); got != "small\n" {
		t.Errorf("under-cap = %q", got)
	}
	got := capShelfFileDiff(strings.Repeat("y", maxShelfFileDiffBytes+10))
	if len(got) > maxShelfFileDiffBytes+128 || !strings.Contains(got, "preview truncated") {
		t.Errorf("single-line cap len = %d marker %v", len(got), strings.Contains(got, "preview truncated"))
	}
}
