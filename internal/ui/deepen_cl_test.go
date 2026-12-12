package mainpage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Batch check/uncheck per changelist, commit-list (stage all),
// partial unshelve with unstaged arrival, shelf rename.
func TestChangelistBatchAndPartialUnshelve(t *testing.T) {
	dir := makeRepo(t) // README.md modified, notes.txt untracked
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()

	list := a.clState.Active()
	a.batchCheck(list, true)
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("batch check: %s", a.errMsg.Peek())
	}
	if a.stagedCount() != 2 {
		t.Fatalf("staged = %d, want 2 (tracked+untracked in list)", a.stagedCount())
	}
	a.batchCheck(list, false)
	waitIdle(t, tt, a)
	if a.stagedCount() != 0 {
		t.Fatalf("staged after uncheck = %d", a.stagedCount())
	}

	// Commit list with a draft: stages all and commits.
	a.msg.Set("commit the list")
	a.commitChangelist(list)
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("commit list: %s", a.errMsg.Peek())
	}
	if len(a.tracked.Peek()) != 0 || len(a.untracked.Peek()) != 0 {
		t.Fatalf("tree not clean after commit list: %+v %+v",
			a.tracked.Peek(), a.untracked.Peek())
	}

	// Shelve two files, unshelve one unstaged.
	writeFile(t, dir, "README.md", "# changed again\n")
	writeFile(t, dir, "extra.txt", "extra\n")
	a.refreshStatus()
	tt.Frame()
	a.shelveSilently(append(a.tracked.Peek(), a.untracked.Peek()...))
	waitIdle(t, tt, a)
	a.openUnshelve()
	tt.Frame()
	if len(a.shelfList.Peek()) != 1 {
		t.Fatalf("shelves = %+v", a.shelfList.Peek())
	}
	a.shelfPicked.Replace("README.md")
	a.shelfUnstaged.Set(true)
	tt.Frame()
	if !tt.HasText("Partial unshelve: 1 of 2 files") {
		t.Fatalf("partial note missing; texts=%q", tt.Texts())
	}
	a.confirmUnshelve()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("partial unshelve: %s", a.errMsg.Peek())
	}
	if a.stagedCount() != 0 {
		t.Fatalf("arrived staged: %d", a.stagedCount())
	}
	if _, err := os.Stat(filepath.Join(dir, "extra.txt")); !os.IsNotExist(err) {
		t.Fatal("extra.txt should stay shelved")
	}
	// Rename the shelf holding the remainder.
	a.openUnshelve()
	tt.Frame()
	a.shelfRenameName.Set("remainder")
	a.confirmRenameShelf()
	waitIdle(t, tt, a)
	a.refreshShelfList()
	if got := a.selectedShelf().Name; got != "remainder" {
		t.Fatalf("shelf name = %q", got)
	}
}
