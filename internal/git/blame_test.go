package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runGitAs commits as a named author (runGit's env pins "test").
func runGitAs(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+name+"@example.com",
		"GIT_COMMITTER_NAME="+name, "GIT_COMMITTER_EMAIL="+name+"@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// makeBlameRepo: old.txt by alice, renamed to new.txt with edits
// by bob, then an uncommitted line appended.
func makeBlameRepo(t *testing.T) (string, *Repo) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("old.txt", "one\ntwo\nthree\n")
	runGit(t, dir, "add", ".")
	runGitAs(t, dir, "alice", "commit", "-m", "first")
	runGit(t, dir, "mv", "old.txt", "new.txt")
	write("new.txt", "one\nTWO\nthree\nfour\n")
	runGit(t, dir, "add", ".")
	runGitAs(t, dir, "bob", "commit", "-m", "second")
	write("new.txt", "one\nTWO\nthree\nfour\nfive uncommitted\n")
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, repo
}

func TestBlameWorkingTreeFollowsRenameAndMarksUncommitted(t *testing.T) {
	_, repo := makeBlameRepo(t)
	lines, err := repo.Blame(context.Background(), "", "new.txt", BlameOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 5 {
		t.Fatalf("got %d lines, want 5: %+v", len(lines), lines)
	}
	// Lines surviving the rename attribute to alice's commit
	// under the old name; edited/added lines to bob.
	if lines[0].Author != "alice" || lines[0].OrigPath != "old.txt" || lines[0].Summary != "first" {
		t.Errorf("line 1 = %+v, want alice/old.txt/first", lines[0])
	}
	if lines[1].Author != "bob" || lines[1].Content != "TWO" || lines[1].Short() == "" {
		t.Errorf("line 2 = %+v, want bob/TWO", lines[1])
	}
	if lines[2].Hash != lines[0].Hash {
		t.Errorf("lines 1 and 3 should share a commit: %s vs %s", lines[0].Hash, lines[2].Hash)
	}
	last := lines[4]
	if !last.Uncommitted || last.Short() != "" || last.Content != "five uncommitted" {
		t.Errorf("last line = %+v, want uncommitted", last)
	}
}

func TestBlameAtRevisionExcludesUncommitted(t *testing.T) {
	_, repo := makeBlameRepo(t)
	lines, err := repo.Blame(context.Background(), repo.Head, "new.txt", BlameOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 4 {
		t.Fatalf("got %d lines at HEAD, want 4", len(lines))
	}
	for _, l := range lines {
		if l.Uncommitted {
			t.Errorf("revision blame has uncommitted line %+v", l)
		}
	}
	// Blaming the parent under the old name works too.
	parent := lines[0].Hash
	old, err := repo.Blame(context.Background(), parent, "old.txt", BlameOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(old) != 3 || old[1].Content != "two" {
		t.Errorf("parent blame = %+v, want 3 lines with 'two'", old)
	}
}

func TestBlameGuards(t *testing.T) {
	dir, repo := makeBlameRepo(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Blame(ctx, "", "bin.dat", BlameOptions{}); !errors.Is(err, ErrBinaryFile) {
		t.Errorf("binary blame err = %v, want ErrBinaryFile", err)
	}
	if _, err := repo.Blame(ctx, "-rf", "new.txt", BlameOptions{}); err == nil {
		t.Error("flag-like revision accepted")
	}
	if _, err := repo.Blame(ctx, "", "../outside.txt", BlameOptions{}); err == nil {
		t.Error("escaping path accepted")
	}
	if _, err := repo.Blame(ctx, repo.Head, "missing.txt", BlameOptions{}); err == nil {
		t.Error("missing file at revision accepted")
	}
}

func TestFileHistoryFollowsRenameChain(t *testing.T) {
	_, repo := makeBlameRepo(t)
	entries, hasMore, err := repo.FileHistory(context.Background(), "", "new.txt", 10)
	if err != nil {
		t.Fatal(err)
	}
	if hasMore || len(entries) != 2 {
		t.Fatalf("entries = %d hasMore=%v, want 2/false: %+v", len(entries), hasMore, entries)
	}
	newest, oldest := entries[0], entries[1]
	if newest.Commit.Subject != "second" || newest.Path != "new.txt" || newest.OrigPath != "old.txt" {
		t.Errorf("newest = %+v, want second/new.txt from old.txt", newest)
	}
	if newest.Added != 2 || newest.Deleted != 1 {
		t.Errorf("newest counts = +%d −%d, want +2 −1", newest.Added, newest.Deleted)
	}
	if oldest.Commit.Subject != "first" || oldest.Path != "old.txt" || oldest.Added != 3 {
		t.Errorf("oldest = %+v, want first/old.txt +3", oldest)
	}
	if len(oldest.Commit.Parents) != 0 || len(newest.Commit.Parents) != 1 {
		t.Errorf("parents wrong: %+v / %+v", oldest.Commit, newest.Commit)
	}
	// Limit + hasMore.
	entries, hasMore, err = repo.FileHistory(context.Background(), "", "new.txt", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !hasMore {
		t.Errorf("limited history = %d hasMore=%v, want 1/true", len(entries), hasMore)
	}
	// History starting at the parent under the old name.
	entries, _, err = repo.FileHistory(context.Background(), oldest.Commit.Hash, "old.txt", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Path != "old.txt" {
		t.Errorf("parent history = %+v, want just first/old.txt", entries)
	}
}

func TestRestoreFileGetFromRevision(t *testing.T) {
	dir, repo := makeBlameRepo(t)
	ctx := context.Background()
	entries, _, err := repo.FileHistory(ctx, "", "new.txt", 10)
	if err != nil {
		t.Fatal(err)
	}
	first := entries[1].Commit.Hash
	// Get the first version (under its old name) over new.txt:
	// uncommitted line and bob's edits are replaced.
	if err := repo.RestoreFile(ctx, first, "old.txt", "new.txt"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one\ntwo\nthree\n" {
		t.Errorf("restored content = %q", data)
	}
	// Getting a version where the file does not exist removes it.
	if err := repo.RestoreFile(ctx, first, "new.txt", "new.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("file should be removed, stat err = %v", err)
	}
	if err := repo.RestoreFile(ctx, first, "old.txt", "../escape.txt"); err == nil {
		t.Error("escaping destination accepted")
	}
}

func TestParseBlamePorcelain(t *testing.T) {
	hash := strings.Repeat("a", 40)
	out := []byte(hash + " 1 1 2\nauthor alice\nauthor-time 1704103200\nsummary first\nfilename a.txt\n\tone\n" +
		hash + " 2 2 2\nauthor alice\nauthor-time 1704103200\nsummary first\nfilename a.txt\n\t\ttabbed\n")
	lines, err := ParseBlame(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[1].Content != "\ttabbed" || lines[0].Author != "alice" {
		t.Fatalf("parsed wrong: %+v", lines)
	}
	if _, err := ParseBlame([]byte("\torphan\n")); err == nil {
		t.Error("content without header accepted")
	}
}
