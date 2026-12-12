package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParseNumstat(t *testing.T) {
	out := []byte("12\t3\tinternal/git/git.go\x00" +
		"-\t-\tbin.dat\x00" +
		"1\t0\t\x00old name.txt\x00new name.txt\x00")
	files, err := ParseNumstat(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("got %d files, want 3: %+v", len(files), files)
	}
	if files[0].Added != 12 || files[0].Deleted != 3 || files[0].Binary {
		t.Fatalf("text file parsed wrong: %+v", files[0])
	}
	if !files[1].Binary {
		t.Fatalf("binary file parsed wrong: %+v", files[1])
	}
	if files[2].Path != "new name.txt" || files[2].OrigPath != "old name.txt" {
		t.Fatalf("rename parsed wrong: %+v", files[2])
	}
	if _, err := ParseNumstat([]byte("bogus\x00")); err == nil {
		t.Fatal("malformed record should error")
	}
}

func TestCommitFilesAndFileAtAgainstRealRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "first")
	runGit(t, dir, "mv", "a.txt", "renamed.txt")
	if err := os.WriteFile(filepath.Join(dir, "renamed.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "second")

	ctx := context.Background()
	repo, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	commits, err := repo.Log(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || commits[0].Refs != "HEAD -> main" {
		t.Fatalf("log = %+v", commits)
	}

	// Root commit: both files, binary flagged.
	files, err := repo.CommitFiles(ctx, commits[1])
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("root commit files = %+v, want 2", files)
	}
	byPath := map[string]FileChange{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	if !byPath["bin.dat"].Binary || byPath["a.txt"].Added != 1 {
		t.Fatalf("root commit files parsed wrong: %+v", files)
	}

	// Second commit: the rename keeps its original path.
	files, err = repo.CommitFiles(ctx, commits[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != "renamed.txt" || files[0].OrigPath != "a.txt" {
		t.Fatalf("rename commit files = %+v", files)
	}

	content, ok, err := repo.FileAt(ctx, commits[0].Hash, "renamed.txt")
	if err != nil || !ok || content != "one\ntwo\n" {
		t.Fatalf("FileAt new = %q, %v, %v", content, ok, err)
	}
	content, ok, err = repo.FileAt(ctx, commits[1].Hash, "renamed.txt")
	if err != nil || ok || content != "" {
		t.Fatalf("FileAt absent = %q, %v, %v, want absent without error", content, ok, err)
	}
	if _, _, err := repo.FileAt(ctx, "deadbeef", "renamed.txt"); err == nil {
		t.Fatal("FileAt with a bad revision should error, not report absent")
	}

	tracked, err := repo.TrackedFiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracked) != 2 || tracked[0] != "bin.dat" || tracked[1] != "renamed.txt" {
		t.Fatalf("tracked = %v", tracked)
	}
}

func TestEmptyRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	ctx := context.Background()
	repo, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Head != "" || repo.Branch != "main" {
		t.Fatalf("empty repo = %+v, want branch main, no HEAD", repo)
	}
	commits, err := repo.Log(ctx, 0)
	if err != nil || len(commits) != 0 {
		t.Fatalf("empty log = %v, %v", commits, err)
	}
}

func TestOpenNotARepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	if _, err := Open(context.Background(), t.TempDir()); err == nil {
		t.Fatal("opening a non-repository should error")
	}
}
