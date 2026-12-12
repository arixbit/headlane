package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLog(t *testing.T) {
	out := []byte("abc123\x00abc\x00feat: a subject | with separators\x00alice\x00alice@example.com\x002026-12-12T10:00:00+08:00\x00def456 789aaa\x00HEAD -> main, tag: v1\x00G\x00Alice <alice@example.com>\x00body line\nsecond line\n\x1e\n" +
		"def456\x00def\x00root commit\x00bob\x00bob@example.com\x002026-12-11T09:00:00+08:00\x00\x00\x00N\x00\x00\x1e\n")
	commits, err := ParseLog(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 {
		t.Fatalf("got %d commits, want 2", len(commits))
	}
	if commits[0].Subject != "feat: a subject | with separators" || len(commits[0].Parents) != 2 {
		t.Fatalf("first commit parsed wrong: %+v", commits[0])
	}
	if commits[0].Refs != "HEAD -> main, tag: v1" || commits[0].Body != "body line\nsecond line" {
		t.Fatalf("refs/body parsed wrong: %+v", commits[0])
	}
	if commits[0].Author != "alice" || commits[0].AuthorEmail != "alice@example.com" ||
		commits[1].AuthorEmail != "bob@example.com" {
		t.Fatalf("author/email parsed wrong: %+v / %+v", commits[0], commits[1])
	}
	if commits[0].Signature != "G" ||
		commits[0].Signer != "Alice <alice@example.com>" ||
		commits[1].Signature != "N" || commits[1].Signer != "" {
		t.Fatalf("signature fields parsed wrong: %+v / %+v", commits[0], commits[1])
	}
	if len(commits[1].Parents) != 0 {
		t.Fatalf("root commit should have no parents: %+v", commits[1])
	}
}

func TestParseStatus(t *testing.T) {
	out := []byte(" M internal/git/git.go\x00" +
		"A  new file.txt\x00" +
		"R  renamed.txt\x00old name.txt\x00" +
		"?? untracked.md\x00")
	changes, err := ParseStatus(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 4 {
		t.Fatalf("got %d changes, want 4: %+v", len(changes), changes)
	}
	if changes[0].Index != ' ' || changes[0].Worktree != 'M' {
		t.Fatalf("modified entry wrong: %+v", changes[0])
	}
	if changes[2].Path != "renamed.txt" || changes[2].OrigPath != "old name.txt" {
		t.Fatalf("rename entry wrong: %+v", changes[2])
	}
	if !changes[3].Untracked() {
		t.Fatalf("untracked entry wrong: %+v", changes[3])
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// TestOpenLogStatusAgainstRealRepo exercises the engine against the real
// git binary, the same one Headlane drives in production.
func TestOpenLogStatusAgainstRealRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "first commit")

	ctx := context.Background()
	repo, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "main" || repo.Head == "" {
		t.Fatalf("repo = %+v, want branch main with a HEAD", repo)
	}
	commits, err := repo.Log(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 || commits[0].Subject != "first commit" {
		t.Fatalf("log = %+v", commits)
	}
	branches, err := repo.Branches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 1 || !branches[0].Current {
		t.Fatalf("branches = %+v", branches)
	}

	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err := repo.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 {
		t.Fatalf("status = %+v, want modified a.txt and untracked b.txt", changes)
	}
}
