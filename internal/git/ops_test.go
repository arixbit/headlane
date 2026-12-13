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

// initRepo makes a real repository with a local identity, so engine
// commits (which use the repo's own config, as in production) work.
func initRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	// No background gc/maintenance: a detached `git gc --auto`
	// writing .git/objects races t.TempDir's RemoveAll on macOS
	// ("directory not empty" cleaning the temp .git, seen in
	// TestStatusTreeManyFiles with 2,000 loose objects).
	runGit(t, dir, "config", "gc.auto", "0")
	runGit(t, dir, "config", "maintenance.auto", "false")
	return dir
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, dir, message string) {
	t.Helper()
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-m", message)
}

func openRepo(t *testing.T, dir string) *Repo {
	t.Helper()
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func statusOf(t *testing.T, repo *Repo, path string) (Change, bool) {
	t.Helper()
	changes, err := repo.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Path == path {
			return c, true
		}
	}
	return Change{}, false
}

func TestStageUnstageModifiedUntrackedDeleted(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "gone.txt", "bye\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// Modified: stage, then unstage back to a worktree change.
	write(t, dir, "a.txt", "two\n")
	c, ok := statusOf(t, repo, "a.txt")
	if !ok || c.Staged() {
		t.Fatalf("a.txt status = %+v, want unstaged modification", c)
	}
	if err := repo.Stage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if c, _ = statusOf(t, repo, "a.txt"); !c.Staged() || c.Worktree != ' ' {
		t.Fatalf("after stage a.txt = %+v, want staged only", c)
	}
	if err := repo.Unstage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if c, _ = statusOf(t, repo, "a.txt"); c.Staged() || c.Worktree != 'M' {
		t.Fatalf("after unstage a.txt = %+v, want unstaged modification", c)
	}

	// Untracked: stage adds it, unstage returns it to untracked.
	write(t, dir, "new.txt", "new\n")
	c, _ = statusOf(t, repo, "new.txt")
	if !c.Untracked() {
		t.Fatalf("new.txt = %+v, want untracked", c)
	}
	if err := repo.Stage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if c, _ = statusOf(t, repo, "new.txt"); c.Index != 'A' {
		t.Fatalf("after stage new.txt = %+v, want added", c)
	}
	if err := repo.Unstage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if c, _ = statusOf(t, repo, "new.txt"); !c.Untracked() {
		t.Fatalf("after unstage new.txt = %+v, want untracked again", c)
	}

	// Deleted: stage records the removal, unstage brings the index
	// entry back while the file stays deleted in the worktree.
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	c, _ = statusOf(t, repo, "gone.txt")
	if c.Worktree != 'D' {
		t.Fatalf("gone.txt = %+v, want worktree deletion", c)
	}
	if err := repo.Stage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if c, _ = statusOf(t, repo, "gone.txt"); c.Index != 'D' {
		t.Fatalf("after stage gone.txt = %+v, want staged deletion", c)
	}
	if err := repo.Unstage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if c, _ = statusOf(t, repo, "gone.txt"); c.Staged() || c.Worktree != 'D' {
		t.Fatalf("after unstage gone.txt = %+v, want worktree deletion", c)
	}
}

func TestUnstageRename(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "old.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "mv", "old.txt", "new.txt")
	repo := openRepo(t, dir)
	c, ok := statusOf(t, repo, "new.txt")
	if !ok || c.Index != 'R' || c.OrigPath != "old.txt" {
		t.Fatalf("rename status = %+v, want R old.txt -> new.txt", c)
	}
	if err := repo.Unstage(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	// The rename comes apart: old.txt deleted in the worktree,
	// new.txt untracked. Nothing is staged.
	staged, err := repo.StagedFiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(staged) != 0 {
		t.Fatalf("staged after unstage rename = %v, want none", staged)
	}
	if c, _ = statusOf(t, repo, "old.txt"); c.Worktree != 'D' || c.Staged() {
		t.Fatalf("old.txt = %+v, want unstaged deletion", c)
	}
	if c, _ = statusOf(t, repo, "new.txt"); !c.Untracked() {
		t.Fatalf("new.txt = %+v, want untracked", c)
	}
}

func TestStageUnstageCommitInEmptyRepo(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if repo.Head != "" {
		t.Fatalf("empty repo HEAD = %q", repo.Head)
	}
	c, _ := statusOf(t, repo, "a.txt")
	if err := repo.Stage(ctx, c); err != nil {
		t.Fatal(err)
	}
	c, _ = statusOf(t, repo, "a.txt")
	if c.Index != 'A' {
		t.Fatalf("a.txt = %+v, want added", c)
	}
	// Unstage with no HEAD: back to untracked, not an error.
	if err := repo.Unstage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if c, _ = statusOf(t, repo, "a.txt"); !c.Untracked() {
		t.Fatalf("a.txt = %+v, want untracked again", c)
	}
	if err := repo.Stage(ctx, c); err != nil {
		t.Fatal(err)
	}
	hash, err := repo.Commit(ctx, "first commit")
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" || repo.Head != hash {
		t.Fatalf("commit hash = %q, repo HEAD = %q", hash, repo.Head)
	}
	commits, err := openRepo(t, dir).Log(ctx, 0)
	if err != nil || len(commits) != 1 || commits[0].Subject != "first commit" {
		t.Fatalf("log after first commit = %+v, %v", commits, err)
	}
}

func TestCommitCheckedOnlyAndGuards(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "b.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	write(t, dir, "a.txt", "two\n")
	write(t, dir, "b.txt", "two\n")

	// Guards: nothing checked, then checked but no message.
	if _, err := repo.Commit(ctx, "msg"); !errors.Is(err, ErrNothingStaged) {
		t.Fatalf("commit with nothing staged err = %v, want ErrNothingStaged", err)
	}
	c, _ := statusOf(t, repo, "a.txt")
	if err := repo.Stage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Commit(ctx, "   "); !errors.Is(err, ErrEmptyMessage) {
		t.Fatalf("commit with empty message err = %v, want ErrEmptyMessage", err)
	}

	// Partially staged: a.txt edited again after staging. The commit
	// takes the staged snapshot; the newer edit stays unstaged.
	write(t, dir, "a.txt", "three\n")
	hash, err := repo.Commit(ctx, "second commit\n\nwith a body")
	if err != nil {
		t.Fatal(err)
	}
	commits, err := openRepo(t, dir).Log(ctx, 0)
	if err != nil || len(commits) != 2 || commits[0].Hash != hash {
		t.Fatalf("log = %+v, %v", commits, err)
	}
	if commits[0].Subject != "second commit" || commits[0].Body != "with a body" {
		t.Fatalf("commit message parsed wrong: %+v", commits[0])
	}
	content, ok, err := repo.FileAt(ctx, hash, "a.txt")
	if err != nil || !ok || content != "two\n" {
		t.Fatalf("committed a.txt = %q, want staged snapshot %q", content, "two\n")
	}
	// b.txt was never checked: still an unstaged modification, and
	// a.txt's post-stage edit is still there too.
	if c, _ = statusOf(t, repo, "b.txt"); c.Staged() || c.Worktree != 'M' {
		t.Fatalf("b.txt after commit = %+v, want unstaged modification", c)
	}
	if c, _ = statusOf(t, repo, "a.txt"); c.Staged() || c.Worktree != 'M' {
		t.Fatalf("a.txt after commit = %+v, want unstaged modification", c)
	}
}

// remoteSetup builds a bare remote and two clones with upstream set,
// the shape push/pull tests need.
func remoteSetup(t *testing.T) (bare, one, two string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := t.TempDir()
	bare = filepath.Join(base, "remote.git")
	one = filepath.Join(base, "one")
	two = filepath.Join(base, "two")
	runGit(t, base, "init", "--bare", "-b", "main", bare)
	runGit(t, base, "clone", bare, one)
	for _, dir := range []string{one} {
		runGit(t, dir, "config", "user.name", "alice")
		runGit(t, dir, "config", "user.email", "alice@example.com")
	}
	write(t, one, "a.txt", "one\n")
	commitAll(t, one, "first")
	runGit(t, one, "push", "-u", "origin", "main")
	runGit(t, base, "clone", bare, two)
	runGit(t, two, "config", "user.name", "bob")
	runGit(t, two, "config", "user.email", "bob@example.com")
	return bare, one, two
}

func TestPushPullFastForwardAndSync(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()

	// two commits and pushes through the engine.
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	repoTwo := openRepo(t, two)
	sync, err := repoTwo.Sync(ctx)
	if err != nil || !sync.HasUpstream() || sync.Ahead != 1 || sync.Behind != 0 {
		t.Fatalf("sync before push = %+v, %v, want ahead 1", sync, err)
	}
	if err := repoTwo.Push(ctx); err != nil {
		t.Fatal(err)
	}
	if sync, err = repoTwo.Sync(ctx); err != nil || sync.Ahead != 0 {
		t.Fatalf("sync after push = %+v, %v, want ahead 0", sync, err)
	}

	// one pulls: fast-forward, file and Log arrive.
	repoOne := openRepo(t, one)
	if err := repoOne.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); err != nil {
		t.Fatalf("pulled file missing: %v", err)
	}
	commits, err := openRepo(t, one).Log(ctx, 0)
	if err != nil || len(commits) != 2 || commits[0].Subject != "second" {
		t.Fatalf("log after pull = %+v, %v", commits, err)
	}
}

func TestPushRejectedSurfacesGitError(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	// one diverges without pulling: push must be rejected, verbatim,
	// and the local commit must stay put.
	write(t, one, "c.txt", "from one\n")
	commitAll(t, one, "divergent")
	repoOne := openRepo(t, one)
	err := repoOne.Push(ctx)
	if err == nil {
		t.Fatal("divergent push should be rejected")
	}
	if !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("push error = %v, want git's rejection", err)
	}
	commits, err := openRepo(t, one).Log(ctx, 0)
	if err != nil || len(commits) != 2 || commits[0].Subject != "divergent" {
		t.Fatalf("local log after rejected push = %+v, %v", commits, err)
	}
}

func TestPushPullNoUpstreamAndNoRemote(t *testing.T) {
	_, one, _ := remoteSetup(t)
	ctx := context.Background()
	runGit(t, one, "checkout", "-b", "feature")
	repo := openRepo(t, one)
	if sync, err := repo.Sync(ctx); err != nil || sync.HasUpstream() {
		t.Fatalf("sync on feature = %+v, %v, want no upstream", sync, err)
	}
	if err := repo.Push(ctx); err == nil || !strings.Contains(err.Error(), "no upstream") {
		t.Fatalf("push without upstream err = %v, want git's no-upstream error", err)
	}
	if err := repo.Pull(ctx); err == nil || !strings.Contains(err.Error(), "no tracking information") {
		t.Fatalf("pull without upstream err = %v, want git's error", err)
	}

	// No remote at all.
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	if err := openRepo(t, dir).Push(ctx); err == nil {
		t.Fatal("push with no remote should error")
	}
}

func TestPullConflictSurfacesAndKeepsTree(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "a.txt", "two's version\n")
	commitAll(t, two, "two edits a")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "a.txt", "one's version\n")
	commitAll(t, one, "one edits a")
	repoOne := openRepo(t, one)
	err := repoOne.Pull(ctx)
	if err == nil {
		t.Fatal("conflicting pull should error")
	}
	if !strings.Contains(err.Error(), "CONFLICT") {
		t.Fatalf("pull error = %v, want git's conflict report", err)
	}
	// Nothing discarded: the path is unmerged and both versions are
	// in the file for the user (or a future merge tool) to resolve.
	c, ok := statusOf(t, repoOne, "a.txt")
	if !ok || !c.Conflicted() {
		t.Fatalf("a.txt after conflict = %+v, want conflicted", c)
	}
	content, err := os.ReadFile(filepath.Join(one, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "one's version") ||
		!strings.Contains(string(content), "two's version") {
		t.Fatalf("conflicted file lost a side:\n%s", content)
	}
}
