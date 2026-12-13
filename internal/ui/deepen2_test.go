package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestRepoMaintWriteCommitGraph(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openRepoMaint()
	tt.Frame()
	if !a.rmOpen.Peek() || !strings.Contains(a.rmNote.Peek(), "Commit-graph") {
		t.Fatalf("maint dialog missing; note=%q texts=%q", a.rmNote.Peek(), tt.Texts())
	}
	if !strings.Contains(a.rmNote.Peek(), "never writes it without") &&
		!strings.Contains(a.rmNote.Peek(), "present") {
		t.Errorf("note should state opt-in stance: %q", a.rmNote.Peek())
	}
	a.doWriteCommitGraph()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("write graph: %s", a.errMsg.Peek())
	}
	if !strings.Contains(a.rmNote.Peek(), "present") {
		t.Errorf("after write note = %q", a.rmNote.Peek())
	}
	if len(a.authorIndex) == 0 {
		t.Error("author index not loaded")
	}
}

func TestTreeOpsRenameAndNewFile(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openTreeOps("README.md", false)
	tt.Frame()
	if !a.toOpen.Peek() {
		t.Fatal("tree ops dialog missing")
	}
	a.toRename.Set("RENAMED.md")
	a.doTreeRename()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("rename: %s", a.errMsg.Peek())
	}
	if _, err := os.Stat(filepath.Join(dir, "RENAMED.md")); err != nil {
		t.Errorf("renamed file missing: %v", err)
	}
	a.openTreeOps("", true)
	a.toNewName.Set("notes.txt")
	a.doTreeNew(false)
	waitIdle(t, tt, a)
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Errorf("new file missing: %v (err=%s)", err, a.errMsg.Peek())
	}
}

func TestLogRangeAndPathFilter(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	_ = tt
	a.logRange.Set("HEAD~1..HEAD")
	if !a.logFilterActive() {
		t.Fatal("range should activate filter")
	}
	a.runFilterSearch()
	for i := 0; i < 100 && len(a.filterResults.Peek()) == 0; i++ {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if a.errMsg.Peek() != "" {
		t.Fatalf("range search: %s", a.errMsg.Peek())
	}
	if got := a.filterResults.Peek(); len(got) != 1 {
		t.Errorf("range results = %d, want 1", len(got))
	}
	a.clearLogFilter()
	a.logPath.Set("README.md")
	a.runFilterSearch()
	for i := 0; i < 100 && len(a.filterResults.Peek()) == 0; i++ {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if a.errMsg.Peek() != "" {
		t.Fatalf("path search: %s", a.errMsg.Peek())
	}
	if len(a.filterResults.Peek()) == 0 {
		t.Error("path filter found nothing")
	}
	a.clearLogFilter()
	if a.logRange.Peek() != "" || a.logPath.Peek() != "" {
		t.Error("clear should reset range/path")
	}
}

func TestFolderSyncDialogApply(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	left, right := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(left, "a.txt"), []byte("left\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.fcLeft.Set(left)
	a.fcRight.Set(right)
	a.openFolderSync()
	tt.Frame()
	if !a.fsOpen.Peek() || len(a.fsPlan.Actions) == 0 {
		t.Fatalf("sync dialog/plan missing: %+v", a.fsPlan)
	}
	if len(a.fsDeleteList()) != 0 {
		t.Errorf("deletes pre-checked: %v", a.fsDeleteList())
	}
	a.doFolderSync()
	if _, err := os.Stat(filepath.Join(right, "a.txt")); err != nil {
		t.Errorf("sync copy missing: %v", err)
	}
}

func TestBatchBranchesDialogAndExtractOlder(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openBatchBranches()
	tt.Frame()
	if !a.bbOpen.Peek() {
		t.Fatal("batch branches dialog missing")
	}
	a.bbOpen.Set(false)
	// Extract dialog opens for a non-HEAD commit now.
	commits := a.commits.Peek()
	if len(commits) < 2 {
		t.Skip("need 2 commits")
	}
	a.openExtract(commits[len(commits)-1])
	tt.Frame()
	if !a.exOpen.Peek() {
		t.Errorf("extract dialog for older commit missing; err=%s", a.errMsg.Peek())
	}
}
