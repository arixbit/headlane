package mainpage

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/arixbit/headlane/internal/watch"
	"github.com/egoist/mygo/ui"
)

// makeManyCommits builds a repo with n commits, subjects "commit i",
// the oldest carrying a unique searchable word.
func makeManyCommits(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	for i := 0; i < n; i++ {
		writeFile(t, dir, "f.txt", fmt.Sprintf("content %d\n", i))
		runGit(t, dir, "add", ".")
		subject := fmt.Sprintf("commit %d", i)
		if i == 0 {
			subject = "commit 0 zebra-unicorn"
		}
		runGit(t, dir, "commit", "-m", subject)
	}
	return dir
}

func TestLogPagination(t *testing.T) {
	old := logPageSize
	logPageSize = 5
	defer func() { logPageSize = old }()

	dir := makeManyCommits(t, 12)
	a := NewApp(dir)
	if len(a.rawCommits) != 5 || a.logTotal.Peek() != 12 || !a.logHasMore.Peek() {
		t.Fatalf("first page: loaded=%d total=%d hasMore=%v",
			len(a.rawCommits), a.logTotal.Peek(), a.logHasMore.Peek())
	}
	head := a.selected.Peek()
	a.loadMoreLog()
	if len(a.rawCommits) != 10 || !a.logHasMore.Peek() {
		t.Fatalf("second page: loaded=%d hasMore=%v", len(a.rawCommits), a.logHasMore.Peek())
	}
	a.loadMoreLog()
	if len(a.rawCommits) != 12 || a.logHasMore.Peek() {
		t.Fatalf("last page: loaded=%d hasMore=%v", len(a.rawCommits), a.logHasMore.Peek())
	}
	// No duplicates, order preserved, selection untouched.
	seen := map[string]bool{}
	for _, c := range a.rawCommits {
		if seen[c.Hash] {
			t.Fatalf("duplicate commit %s", c.Hash)
		}
		seen[c.Hash] = true
	}
	if a.selected.Peek() != head {
		t.Fatalf("selection moved: %s -> %s", head, a.selected.Peek())
	}
	if !a.graphLayout.Valid {
		t.Fatal("graph invalid after paging")
	}
	// A refresh keeps the paged depth.
	a.load()
	if len(a.rawCommits) != 12 {
		t.Fatalf("refresh shrank paged log to %d", len(a.rawCommits))
	}
}

func TestFilterSearchesFullHistory(t *testing.T) {
	old := logPageSize
	logPageSize = 5
	defer func() { logPageSize = old }()

	dir := makeManyCommits(t, 12)
	a := NewApp(dir)
	// The zebra commit is older than the loaded page.
	a.logQuery.Set("zebra-unicorn")
	a.runFilterSearch()
	got := a.filtered()
	if len(got) != 1 || !strings.Contains(got[0].Subject, "zebra") {
		t.Fatalf("full-history search: %+v", got)
	}
	a.clearLogFilter()
	if len(a.filtered()) != 5 {
		t.Fatalf("after clear: %d rows, want loaded page", len(a.filtered()))
	}
}

func TestWatcherQueueWhileDialogOpen(t *testing.T) {
	dir := makeRepo(t)
	a := NewApp(dir)
	before := len(a.commits.Peek())

	// External commit while the merge dialog is "open": queued.
	writeFile(t, dir, "external.txt", "from terminal\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "external commit")
	a.mergeOpen.Set(true)
	a.queueRefresh(watch.Git)
	if len(a.commits.Peek()) != before {
		t.Fatal("refresh landed while dialog open")
	}
	a.mergeOpen.Set(false)
	a.checkPendingRefresh()
	if len(a.commits.Peek()) != before+1 {
		t.Fatalf("queued refresh did not land: %d -> %d",
			before, len(a.commits.Peek()))
	}
	if a.commits.Peek()[0].Subject != "external commit" {
		t.Fatalf("newest commit = %q", a.commits.Peek()[0].Subject)
	}
}

// requireWatcher skips when the OS file-notification facility is
// unavailable (inotify init fails on some CI runners). The
// product degrades to a status-bar note + manual refresh in that
// case — startWatcher leaves a.watcher nil and sets watchNote —
// so the test asserts that degraded state instead of hard-failing
// on the environment.
func requireWatcher(t *testing.T, a *App) {
	t.Helper()
	if a.watcher != nil {
		return
	}
	note := a.watchNote.Peek()
	if strings.HasPrefix(note, "Auto-refresh off:") {
		t.Skipf("file watcher unavailable in this environment: %s", note)
	}
	t.Fatalf("watcher did not start and no degraded note: %q", note)
}

func TestWatcherExternalWorktreeChange(t *testing.T) {
	dir := makeRepo(t)
	a := NewApp(dir)
	// Emulate the UI thread: posted work runs here, not on the
	// watcher goroutine (direct execution races signal access).
	posted := make(chan func(), 16)
	a.post = func(f func()) { posted <- f }
	a.startWatcher()
	requireWatcher(t, a)
	defer a.watcher.Close()

	writeFile(t, dir, "README.md", "# demo\n\nexternally edited\n")
	writeFile(t, dir, "brand-new.txt", "hello\n")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case f := <-posted:
			f()
		case <-time.After(50 * time.Millisecond):
		}
		found := false
		for _, c := range a.untracked.Peek() {
			if c.Path == "brand-new.txt" {
				found = true
			}
		}
		if found {
			return
		}
	}
	t.Fatalf("external change never refreshed; untracked=%v note=%q",
		a.untracked.Peek(), a.watchNote.Peek())
}

func TestWatcherPreservesDraftAndSelection(t *testing.T) {
	dir := makeRepo(t)
	a := NewApp(dir)
	a.msg.Set("draft message")
	sel := a.selected.Peek()
	writeFile(t, dir, "x.txt", "x\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "another")
	a.queueRefresh(watch.Git)
	if a.msg.Peek() != "draft message" {
		t.Fatalf("draft lost: %q", a.msg.Peek())
	}
	if a.selected.Peek() != sel {
		t.Fatalf("selection moved on external commit: %s -> %s", sel, a.selected.Peek())
	}
}

func TestWatcherRefreshKeepsOperationError(t *testing.T) {
	dir := makeRepo(t)
	a := NewApp(dir)
	a.errMsg.Set("git branch: already exists")
	a.queueRefresh(watch.Git)
	if a.errMsg.Peek() != "git branch: already exists" {
		t.Fatalf("auto-refresh cleared operation error: %q", a.errMsg.Peek())
	}
}

// Regression: path-arg launch (NewApp(dir)) loads before the UI
// mounts, so the watcher must arm at View() time — external changes
// then refresh without a manual ↻ first.
func TestWatcherArmsOnViewMount(t *testing.T) {
	dir := makeRepo(t)
	a := NewApp(dir)
	if a.watcher != nil {
		t.Fatal("watcher armed before UI mount; test premise broken")
	}
	tt := ui.NewTester(a.View, 1642, 1015)
	requireWatcher(t, a)
	defer a.watcher.Close()
	writeFile(t, dir, "mounted-new.txt", "hello\n")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		for _, c := range a.untracked.Peek() {
			if c.Path == "mounted-new.txt" {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("external change never refreshed after mount; untracked=%v note=%q",
		a.untracked.Peek(), a.watchNote.Peek())
}
