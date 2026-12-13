package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// noEventWait is comfortably past the 250ms debounce plus delivery,
// so anything the watcher was going to report has arrived.
const noEventWait = 700 * time.Millisecond

type collector struct {
	events chan Kind
	errs   chan error
}

func start(t *testing.T, root string, ignored []string) (*Watcher, *collector) {
	t.Helper()
	c := &collector{events: make(chan Kind, 100), errs: make(chan error, 100)}
	w, err := Start(root, ignored,
		func(k Kind) { c.events <- k },
		func(err error) { c.errs <- err })
	if err != nil {
		t.Fatalf("Start(%s): %v", root, err)
	}
	t.Cleanup(func() { w.Close() })
	return w, c
}

// makeRepo builds a fake repository: a .git directory with the
// entries a real one has. The watcher must not need real git.
func makeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(root, ".git", "index"), "fake index")
	write(t, filepath.Join(root, ".git", "config"), "[core]\n")
	write(t, filepath.Join(root, ".git", "refs", "heads", "main"), "abc123\n")
	write(t, filepath.Join(root, ".git", "logs", "HEAD"), "reflog\n")
	write(t, filepath.Join(root, ".git", "logs", "refs", "heads", "main"), "reflog\n")
	return root
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func expectKind(t *testing.T, c *collector, want Kind) {
	t.Helper()
	select {
	case got := <-c.events:
		if got != want {
			t.Fatalf("event kind = %v, want %v", got, want)
		}
	case err := <-c.errs:
		t.Fatalf("unexpected watcher error: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %v event", want)
	}
}

func expectNoEvent(t *testing.T, c *collector) {
	t.Helper()
	select {
	case got := <-c.events:
		t.Fatalf("unexpected %v event", got)
	case err := <-c.errs:
		t.Fatalf("unexpected watcher error: %v", err)
	case <-time.After(noEventWait):
	}
}

// settle waits out the debounce and drains whatever arrived, for
// operations that may legitimately produce more than one event
// (rename, mkdir -p) before the step under test.
func settle(c *collector) {
	time.Sleep(noEventWait)
	for {
		select {
		case <-c.events:
		case <-c.errs:
		default:
			return
		}
	}
}

func TestWorktreeWrite(t *testing.T) {
	root := makeRepo(t)
	write(t, filepath.Join(root, "src", "main.go"), "package main\n")
	w, c := start(t, root, nil)
	if w.Truncated() {
		t.Fatal("Truncated on a small repo")
	}
	if w.WatchedDirs() == 0 {
		t.Fatal("WatchedDirs = 0")
	}

	write(t, filepath.Join(root, "src", "main.go"), "package main // edited\n")
	expectKind(t, c, Worktree)

	write(t, filepath.Join(root, "new.txt"), "hello\n")
	expectKind(t, c, Worktree)
}

func TestGitChanges(t *testing.T) {
	root := makeRepo(t)
	_, c := start(t, root, nil)

	for _, rel := range []string{
		"HEAD",                 // checkout / commit
		"index",                // staging state
		"config",               // remotes, branch config
		"MERGE_HEAD",           // operation state appears
		"packed-refs",          // packed ref update
		"refs/heads/main",      // branch moved
		"refs/heads/topic",     // branch created
		"logs/refs/heads/main", // reflog
	} {
		write(t, filepath.Join(root, ".git", filepath.FromSlash(rel)), "changed\n")
		expectKind(t, c, Git)
	}
}

func TestGitNoiseIgnored(t *testing.T) {
	root := makeRepo(t)
	// objects/ exists before Start and must not be watched.
	write(t, filepath.Join(root, ".git", "objects", "ab", "cdef"), "blob")
	_, c := start(t, root, nil)

	// Lock churn, as during Headlane's own git operations.
	write(t, filepath.Join(root, ".git", "index.lock"), "")
	write(t, filepath.Join(root, ".git", "refs", "heads", "main.lock"), "")
	if err := os.Remove(filepath.Join(root, ".git", "index.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, ".git", "refs", "heads", "main.lock")); err != nil {
		t.Fatal(err)
	}
	// Other internals that cannot change UI state.
	write(t, filepath.Join(root, ".git", "objects", "ab", "1234"), "blob")
	write(t, filepath.Join(root, ".git", "gc.log"), "gc\n")
	write(t, filepath.Join(root, ".git", "COMMIT_EDITMSG"), "msg\n")
	write(t, filepath.Join(root, ".git", "logs", "HEAD"), "more reflog\n")
	expectNoEvent(t, c)

	// The watcher is still alive afterwards.
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/topic\n")
	expectKind(t, c, Git)
}

func TestIgnoredDirs(t *testing.T) {
	root := makeRepo(t)
	write(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "x")
	write(t, filepath.Join(root, "build", "out", "app"), "x")
	write(t, filepath.Join(root, "build", "keep.txt"), "x")
	_, c := start(t, root, []string{"node_modules", "build/out/"})

	write(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "y")
	write(t, filepath.Join(root, "node_modules", "new.js"), "y")
	write(t, filepath.Join(root, "build", "out", "app"), "y")
	expectNoEvent(t, c)

	// The non-ignored sibling is still watched.
	write(t, filepath.Join(root, "build", "keep.txt"), "y")
	expectKind(t, c, Worktree)
}

func TestBurstCollapsesToOneEvent(t *testing.T) {
	root := makeRepo(t)
	_, c := start(t, root, nil)

	for i := 0; i < 30; i++ {
		write(t, filepath.Join(root, "file.txt"), "burst\n")
		write(t, filepath.Join(root, "other.txt"), "burst\n")
	}
	expectKind(t, c, Worktree)
	expectNoEvent(t, c) // exactly one

	// A burst mixing working tree and .git reports Git, once.
	write(t, filepath.Join(root, "file.txt"), "again\n")
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/topic\n")
	write(t, filepath.Join(root, "other.txt"), "again\n")
	expectKind(t, c, Git)
	expectNoEvent(t, c)
}

func TestNewSubdirIsWatched(t *testing.T) {
	root := makeRepo(t)
	_, c := start(t, root, nil)

	if err := os.Mkdir(filepath.Join(root, "newdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	expectKind(t, c, Worktree)
	// By the time the creation event is delivered the new directory
	// is already watched.
	write(t, filepath.Join(root, "newdir", "file.txt"), "x")
	expectKind(t, c, Worktree)

	// A nested tree moved/created in one go is watched recursively.
	if err := os.MkdirAll(filepath.Join(root, "a", "b", "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	expectKind(t, c, Worktree)
	settle(c)
	write(t, filepath.Join(root, "a", "b", "c", "deep.txt"), "x")
	expectKind(t, c, Worktree)
}

func TestNewIgnoredNameDirNotWatchedInside(t *testing.T) {
	root := makeRepo(t)
	write(t, filepath.Join(root, "pkg", "keep.txt"), "x")
	_, c := start(t, root, []string{"node_modules"})

	// Created after Start: its creation fires once, but the watcher
	// does not descend into a directory named like a top-level
	// ignored entry.
	if err := os.Mkdir(filepath.Join(root, "pkg", "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	expectKind(t, c, Worktree)
	settle(c)
	write(t, filepath.Join(root, "pkg", "node_modules", "index.js"), "x")
	expectNoEvent(t, c)

	write(t, filepath.Join(root, "pkg", "keep.txt"), "y")
	expectKind(t, c, Worktree)
}

func TestRenamedAndDeletedDirs(t *testing.T) {
	root := makeRepo(t)
	write(t, filepath.Join(root, "sub", "file.txt"), "x")
	write(t, filepath.Join(root, "gone", "file.txt"), "x")
	_, c := start(t, root, nil)

	if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "sub2")); err != nil {
		t.Fatal(err)
	}
	expectKind(t, c, Worktree)
	settle(c)
	// The renamed directory is watched under its new name.
	write(t, filepath.Join(root, "sub2", "file.txt"), "y")
	expectKind(t, c, Worktree)

	if err := os.RemoveAll(filepath.Join(root, "gone")); err != nil {
		t.Fatal(err)
	}
	expectKind(t, c, Worktree)
	settle(c) // also asserts no error spam, via the drain below
	select {
	case err := <-c.errs:
		t.Fatalf("watcher error after delete: %v", err)
	default:
	}
	write(t, filepath.Join(root, "file.txt"), "x")
	expectKind(t, c, Worktree)
}

func TestSymlinkedDirNotFollowed(t *testing.T) {
	root := makeRepo(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "file.txt"), "x")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	_, c := start(t, root, nil)
	settle(c) // drain any startup/coalesced events (macOS kqueue)

	write(t, filepath.Join(outside, "file.txt"), "y")
	write(t, filepath.Join(outside, "new.txt"), "y")
	expectNoEvent(t, c)

	write(t, filepath.Join(root, "file.txt"), "x")
	expectKind(t, c, Worktree)
}

func TestCloseStopsEvents(t *testing.T) {
	root := makeRepo(t)
	w, c := start(t, root, nil)

	write(t, filepath.Join(root, "file.txt"), "x")
	expectKind(t, c, Worktree)

	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	write(t, filepath.Join(root, "file.txt"), "y")
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/topic\n")
	expectNoEvent(t, c)
}

func TestMissingGitIsError(t *testing.T) {
	root := t.TempDir()
	if _, err := Start(root, nil, nil, nil); err == nil {
		t.Fatal("Start without .git succeeded")
	}
	write(t, filepath.Join(root, ".git"), "not a gitdir file\n")
	if _, err := Start(root, nil, nil, nil); err == nil {
		t.Fatal("Start with malformed .git file succeeded")
	}
}

func TestGitdirFile(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "work")
	actual := filepath.Join(base, "actual.git")
	write(t, filepath.Join(actual, "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(actual, "refs", "heads", "main"), "abc123\n")
	// Relative gitdir, as git writes for submodules and worktrees.
	write(t, filepath.Join(root, ".git"), "gitdir: ../actual.git\n")
	_, c := start(t, root, nil)

	write(t, filepath.Join(actual, "HEAD"), "ref: refs/heads/topic\n")
	expectKind(t, c, Git)
	write(t, filepath.Join(root, "file.txt"), "x")
	expectKind(t, c, Worktree)
}

func TestGitdirFileWithCommondir(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "linked")
	wtGit := filepath.Join(base, "main.git", "worktrees", "linked")
	common := filepath.Join(base, "main.git")
	// Per-worktree git dir: HEAD and index live here.
	write(t, filepath.Join(wtGit, "HEAD"), "ref: refs/heads/topic\n")
	write(t, filepath.Join(wtGit, "index"), "fake index")
	write(t, filepath.Join(wtGit, "commondir"), "../..\n")
	// Common dir: shared refs and packed-refs live here.
	write(t, filepath.Join(common, "packed-refs"), "# pack-refs\n")
	write(t, filepath.Join(common, "refs", "heads", "main"), "abc123\n")
	write(t, filepath.Join(root, ".git"), "gitdir: "+wtGit+"\n")
	_, c := start(t, root, nil)

	write(t, filepath.Join(common, "packed-refs"), "# pack-refs v2\n")
	expectKind(t, c, Git)
	write(t, filepath.Join(common, "refs", "heads", "main"), "def456\n")
	expectKind(t, c, Git)
	write(t, filepath.Join(wtGit, "index"), "staged")
	expectKind(t, c, Git)
}

func TestCapTruncatesButGitStillWatched(t *testing.T) {
	old := maxWatchedDirs
	maxWatchedDirs = 6
	t.Cleanup(func() { maxWatchedDirs = old })

	root := makeRepo(t)
	for i := 0; i < 20; i++ {
		write(t, filepath.Join(root, "dir"+string(rune('a'+i)), "file.txt"), "x")
	}
	w, c := start(t, root, nil)

	if !w.Truncated() {
		t.Fatal("Truncated = false past the cap")
	}
	if got := w.WatchedDirs(); got != maxWatchedDirs {
		t.Fatalf("WatchedDirs = %d, want cap %d", got, maxWatchedDirs)
	}
	// Git directories are watched first, so HEAD still reports.
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/topic\n")
	expectKind(t, c, Git)
}
