package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arixbit/headlane/internal/watch"
)

// buildFileTreeRepo writes files spread over dirs directories
// (dirNNN/fileMMMM.txt) and commits them, returning the repo
// dir. The layout is the monorepo shape the probe measures:
// many directories, not one flat pile.
func buildFileTreeRepo(t *testing.T, files, dirs int) string {
	t.Helper()
	if files > 30_000 {
		return buildFileTreeRepoLarge(t, files, dirs)
	}
	dir := initRepo(t)
	for i := 0; i < files; i++ {
		path := filepath.Join(dir, fmt.Sprintf("dir%04d", i%dirs),
			fmt.Sprintf("file%06d.txt", i))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(fmt.Sprintf("content %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "file tree")
	return dir
}

// buildFileTreeRepoLarge is buildFileTreeRepo for probe sizes:
// the tree is created with git fast-import (no worktree files),
// then checked out in directory chunks. Writing 100k files
// from the test process itself trips per-process file-creation
// limits in some sandboxes (~65k creations), which would
// measure the sandbox, not the engine.
func buildFileTreeRepoLarge(t *testing.T, files, dirs int) string {
	t.Helper()
	dir := initRepo(t)
	var stream strings.Builder
	stream.WriteString("commit refs/heads/main\nmark :1\n")
	stream.WriteString("author probe <probe@example.com> 1700000000 +0000\n")
	stream.WriteString("committer probe <probe@example.com> 1700000000 +0000\n")
	stream.WriteString("data 10\nfile tree\n")
	for i := 0; i < files; i++ {
		content := fmt.Sprintf("content %d\n", i)
		fmt.Fprintf(&stream, "M 100644 inline dir%04d/file%06d.txt\ndata %d\n%s",
			i%dirs, i, len(content), content)
	}
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stream.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git fast-import: %v\n%s", err, out)
	}
	const chunkDirs = 250
	for start := 0; start < dirs; start += chunkDirs {
		args := []string{"checkout", "-q", "-f", "HEAD", "--"}
		for d := start; d < min(start+chunkDirs, dirs); d++ {
			args = append(args, fmt.Sprintf("dir%04d", d))
		}
		runGit(t, dir, args...)
	}
	return dir
}

// TestStatusTreeManyFiles is the always-on small end of the
// monorepo probe: 2,000 files over 40 directories must status,
// list and watch cleanly.
func TestStatusTreeManyFiles(t *testing.T) {
	const files, dirs = 2000, 40
	dir := buildFileTreeRepo(t, files, dirs)
	repo := openRepo(t, dir)
	ctx := context.Background()

	start := time.Now()
	changes, err := repo.Status(ctx)
	if err != nil || len(changes) != 0 {
		t.Fatalf("clean status = %d changes err=%v", len(changes), err)
	}
	t.Logf("Status clean %d files: %v", files, time.Since(start))

	start = time.Now()
	tracked, err := repo.TrackedFiles(ctx)
	if err != nil || len(tracked) != files {
		t.Fatalf("TrackedFiles = %d err=%v, want %d", len(tracked), err, files)
	}
	t.Logf("TrackedFiles %d: %v", files, time.Since(start))

	start = time.Now()
	entries, err := repo.TreeAtRevision(ctx, "")
	if err != nil || len(entries) != files+dirs {
		t.Fatalf("TreeAtRevision = %d entries err=%v, want %d", len(entries), err, files+dirs)
	}
	t.Logf("TreeAtRevision %d entries: %v", len(entries), time.Since(start))

	// Dirty a few files across directories; status finds exactly
	// those, not the whole tree.
	for _, i := range []int{0, 999, 1999} {
		path := filepath.Join(dir, fmt.Sprintf("dir%04d", i%dirs),
			fmt.Sprintf("file%06d.txt", i))
		if err := os.WriteFile(path, []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	start = time.Now()
	changes, err = repo.Status(ctx)
	if err != nil || len(changes) != 3 {
		t.Fatalf("dirty status = %+v err=%v, want 3 changes", changes, err)
	}
	t.Logf("Status 3 dirty of %d: %v", files, time.Since(start))

	watcher, err := watch.Start(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Registered after t.TempDir's cleanup, so (LIFO) the
	// watcher closes before RemoveAll runs — no kqueue fds on
	// the tree during cleanup on macOS.
	t.Cleanup(func() { _ = watcher.Close() })
	if watcher.Truncated() {
		t.Errorf("watcher truncated at %d dirs, want full coverage", dirs)
	}
	if got := watcher.WatchedDirs(); got < dirs {
		t.Errorf("WatchedDirs = %d, want at least %d worktree dirs", got, dirs)
	}
	t.Logf("watcher: %d dirs watched, truncated=%v", watcher.WatchedDirs(), watcher.Truncated())
}

// TestMonorepoProbe measures Status, tree listing and watcher
// behaviour on a synthetic monorepo-sized tree. It is a
// measurement, not an assertion suite, and only runs when
// asked:
//
//	HEADLANE_PROBE=1 go test ./internal/git/ -run TestMonorepoProbe -v
//
// HEADLANE_PROBE_FILES scales the file count (default
// 100,000); HEADLANE_PROBE_DIRS the directory count (default
// files/20, i.e. 5,000 dirs at the default size — past the
// watcher's 4096-dir cap, so truncation is exercised).
func TestMonorepoProbe(t *testing.T) {
	if os.Getenv("HEADLANE_PROBE") != "1" {
		t.Skip("set HEADLANE_PROBE=1 to run the monorepo probe")
	}
	files := 100_000
	if v := os.Getenv("HEADLANE_PROBE_FILES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 100 {
			t.Fatalf("HEADLANE_PROBE_FILES=%q: want integer >= 100", v)
		}
		files = n
	}
	dirs := files / 20
	if v := os.Getenv("HEADLANE_PROBE_DIRS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			t.Fatalf("HEADLANE_PROBE_DIRS=%q: want integer >= 1", v)
		}
		dirs = n
	}

	start := time.Now()
	dir := buildFileTreeRepo(t, files, dirs)
	t.Logf("build %d files / %d dirs: %v", files, dirs, time.Since(start))
	repo := openRepo(t, dir)
	ctx := context.Background()

	measure := func(name string, fn func() (string, error)) {
		t.Helper()
		start := time.Now()
		detail, err := fn()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%-24s %10v  %s", name, time.Since(start), detail)
	}

	measure("Status clean", func() (string, error) {
		changes, err := repo.Status(ctx)
		return fmt.Sprintf("changes=%d", len(changes)), err
	})
	measure("TrackedFiles", func() (string, error) {
		tracked, err := repo.TrackedFiles(ctx)
		if err == nil && len(tracked) != files {
			err = fmt.Errorf("tracked=%d, want %d", len(tracked), files)
		}
		return fmt.Sprintf("files=%d", len(tracked)), err
	})
	// TreeAtRevision caps at 10,000 entries by design; past
	// that the honest outcome is the cap error, measured here
	// rather than hidden.
	start = time.Now()
	entries, err := repo.TreeAtRevision(ctx, "")
	if files+dirs > 10_000 {
		if err == nil || !strings.Contains(err.Error(), "too large") {
			t.Fatalf("TreeAtRevision over cap: entries=%d err=%v, want cap error", len(entries), err)
		}
		t.Logf("%-24s %10v  cap error as designed: %v", "TreeAtRevision", time.Since(start), err)
	} else {
		if err != nil || len(entries) != files+dirs {
			t.Fatalf("TreeAtRevision = %d err=%v", len(entries), err)
		}
		t.Logf("%-24s %10v  entries=%d", "TreeAtRevision", time.Since(start), len(entries))
	}

	for i := 0; i < 10; i++ {
		path := filepath.Join(dir, fmt.Sprintf("dir%04d", i%dirs),
			fmt.Sprintf("file%06d.txt", i))
		if err := os.WriteFile(path, []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	measure("Status 10 dirty", func() (string, error) {
		changes, err := repo.Status(ctx)
		if err == nil && len(changes) != 10 {
			err = fmt.Errorf("changes=%d, want 10", len(changes))
		}
		return fmt.Sprintf("changes=%d", len(changes)), err
	})

	start = time.Now()
	watcher, err := watch.Start(dir, nil, nil, nil)
	if err != nil {
		t.Fatalf("watch.Start: %v", err)
	}
	defer watcher.Close()
	t.Logf("%-24s %10v  watched=%d truncated=%v (cap 4096, tree dirs=%d)",
		"watch.Start", time.Since(start), watcher.WatchedDirs(), watcher.Truncated(), dirs)
	if watcher.WatchedDirs() > 4096 {
		t.Errorf("WatchedDirs = %d, over the 4096 cap", watcher.WatchedDirs())
	}
	if dirs > 4096 && !watcher.Truncated() {
		t.Errorf("watcher not truncated with %d dirs, want cap reported", dirs)
	}
}
