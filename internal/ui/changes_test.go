package mainpage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/git"
	"github.com/arixbit/headlane/internal/watch"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// makeChangesRepo: a 20-line tracked file with two unstaged hunks
// and one untracked file, on top of one commit.
func makeChangesRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	writeFile(t, dir, "a.txt", b.String())
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "first commit")
	content := strings.Replace(b.String(), "line 2\n", "changed 2\n", 1)
	content = strings.Replace(content, "line 18\n", "changed 18\n", 1)
	writeFile(t, dir, "a.txt", content)
	writeFile(t, dir, "loose.txt", "loose\n")
	return dir
}

func TestWorkingDiffPanelAndStageHunk(t *testing.T) {
	a := NewApp(makeChangesRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("a.txt")
	tt.Frame()
	for _, want := range []string{
		"a.txt", "Index → Working Tree", "2 hunk(s)",
		"Stage hunk", "Discard hunk…", "Drag line numbers to select lines",
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q; texts=%q", want, tt.Texts())
		}
	}
	if got := a.wdEditor.New.String(); !strings.Contains(got, "changed 18") {
		t.Errorf("diff new side missing change: %q", got)
	}

	// Stage the first hunk: mixed checkbox, one hunk left, and the
	// note says partially staged.
	if err := tt.Click("Stage hunk"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stage hunk error: %s", a.errMsg.Peek())
	}
	if got := a.checkedSignal("a.txt").Peek(); got != ui.CheckMixed {
		t.Errorf("checkbox = %v, want mixed (partially staged)", got)
	}
	if len(a.wdHunks.Peek()) != 1 {
		t.Errorf("unstaged hunks left = %d, want 1", len(a.wdHunks.Peek()))
	}
	if !strings.Contains(a.wdNote.Peek(), "partially staged") {
		t.Errorf("wdNote = %q, want partially staged", a.wdNote.Peek())
	}
	tt.Frame()
	if !tt.HasText("a.txt  ◐") {
		t.Errorf("partial indicator missing; texts=%q", tt.Texts())
	}

	// The Staged side is labelled HEAD → Index and unstages hunks.
	if err := tt.Click("Staged diff, HEAD to Index"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(a.wdNote.Peek(), "HEAD → Index") {
		t.Errorf("wdNote = %q, want HEAD → Index", a.wdNote.Peek())
	}
	if !tt.HasText("Unstage hunk") {
		t.Errorf("unstage hunk action missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Unstage hunk"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if got := a.checkedSignal("a.txt").Peek(); got != ui.CheckOff {
		t.Errorf("checkbox = %v, want off after unstaging the only staged hunk", got)
	}
	// Nothing staged left: the panel flips back to Unstaged.
	if a.wdKind.Peek() != int(git.WorkingUnstaged) || len(a.wdHunks.Peek()) != 2 {
		t.Errorf("kind = %d hunks = %d, want unstaged with 2 hunks",
			a.wdKind.Peek(), len(a.wdHunks.Peek()))
	}

	// ✕ closes the diff tab and returns to the Log tab.
	if err := tt.Click("✕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.wdSelected.Peek() != "" || !tt.HasText("Commit Details") {
		t.Errorf("did not return to Log; wdSelected=%q active=%q", a.wdSelected.Peek(), a.activeTab.Peek())
	}
}

func TestStageSelectedLinesFromPanel(t *testing.T) {
	a := NewApp(makeChangesRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("a.txt")
	tt.Frame()
	// Gutter drag is a real-device gesture; headless, drive the
	// callback the drag would fire: new-side line 2 (zero-based
	// 1, "changed 2").
	gutterSelect(a, editor.DiffNew, 1, 1)
	tt.Frame()
	if !tt.HasText("Selected new lines 2–2") {
		t.Errorf("selection label missing; texts=%q", tt.Texts())
	}
	a.stageSelectedLines()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stage lines error: %s", a.errMsg.Peek())
	}
	if got := a.checkedSignal("a.txt").Peek(); got != ui.CheckMixed {
		t.Errorf("checkbox = %v, want mixed after staging one line", got)
	}
	if !a.wdSelection.Peek().Empty() {
		t.Error("line selection should clear after the diff reloads")
	}
}

// gutterSelect simulates one gutter click/drag report: the
// editor holds the range, then OnLineSelection fires.
func gutterSelect(a *App, side editor.DiffSide, start, end int) {
	r := editor.DiffLineRange{Side: side, Start: start, End: end}
	a.wdEditor.SetSelectedLines(r, true)
	a.onLineSelection(r)
}

func TestLineSelectionAccumulatesAndDiscards(t *testing.T) {
	dir := makeChangesRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("a.txt")
	tt.Frame()

	// A drag extending its own range replaces it, not accumulates.
	gutterSelect(a, editor.DiffNew, 1, 1)
	gutterSelect(a, editor.DiffNew, 1, 3)
	tt.Frame()
	if !tt.HasText("Selected new lines 2–4") {
		t.Errorf("drag-extend label wrong; texts=%q", tt.Texts())
	}
	// Clear selection drops everything.
	if err := tt.Click("Clear line selection"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.wdSelection.Peek().Empty() ||
		!tt.HasText("old and new accumulate") {
		t.Errorf("selection not cleared; sel=%+v texts=%q",
			a.wdSelection.Peek(), tt.Texts())
	}

	// Old side then new side: both kept, shown together, and a
	// second disjoint new range accumulates too.
	gutterSelect(a, editor.DiffOld, 1, 1)
	gutterSelect(a, editor.DiffNew, 1, 1)
	gutterSelect(a, editor.DiffNew, 17, 17)
	tt.Frame()
	if !tt.HasText("Selected old lines 2–2 and new lines 2–2, 18–18") {
		t.Errorf("accumulated label wrong; texts=%q", tt.Texts())
	}
	if !tt.HasText("global lines, can span hunks") {
		t.Errorf("global-range note missing; texts=%q", tt.Texts())
	}
	// Stage the mixed selection minus the line-18 addition:
	// clear and reselect just line 2 on both sides.
	a.clearLineSelection()
	gutterSelect(a, editor.DiffOld, 1, 1)
	gutterSelect(a, editor.DiffNew, 1, 1)
	if err := tt.Click("Stage selected lines"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stage mixed lines error: %s", a.errMsg.Peek())
	}
	if got := a.checkedSignal("a.txt").Peek(); got != ui.CheckMixed {
		t.Errorf("checkbox = %v, want mixed (line 18 still unstaged)", got)
	}

	// Discard the remaining line-18 change by lines: confirm
	// names irreversibility, the staged line-2 change stays.
	gutterSelect(a, editor.DiffOld, 17, 17)
	gutterSelect(a, editor.DiffNew, 17, 17)
	tt.Frame()
	if err := tt.Click("Discard selected lines"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Discard selected lines of a.txt?",
		"old lines 18–18 and new lines 18–18",
		"cannot be undone",
	} {
		if !tt.HasText(want) {
			t.Errorf("discard confirm missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Discard Lines"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("discard lines error: %s", a.errMsg.Peek())
	}
	content, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "changed 2") ||
		strings.Contains(string(content), "changed 18") {
		t.Errorf("worktree after line discard = %q", content)
	}
	if got := a.checkedSignal("a.txt").Peek(); got != ui.CheckOn {
		t.Errorf("checkbox = %v, want on (staged part kept, rest discarded)", got)
	}
}

func TestRollbackDialogKeepsUntrackedUnlessChecked(t *testing.T) {
	dir := makeChangesRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)

	targets := a.rollbackTargetsFor(a.tracked.Peek()[0])
	if len(targets) != 1 {
		t.Fatalf("single targets = %+v", targets)
	}
	a.wdMany.Replace("a.txt", "loose.txt")
	targets = a.rollbackTargetsFor(a.tracked.Peek()[0])
	if len(targets) != 2 {
		t.Fatalf("multi targets = %+v, want tracked + untracked", targets)
	}
	a.openRollback(targets)
	tt.Frame()
	for _, want := range []string{
		"Rollback 2 File(s)?", "cannot be undone",
		"a.txt — staged and unstaged changes discarded",
		"loose.txt — untracked; deleted only if you check the box below",
		"Also delete the untracked files listed above",
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q; texts=%q", want, tt.Texts())
		}
	}
	if a.rollbackDeleteUntracked.Peek() {
		t.Error("untracked deletion must never be pre-checked")
	}
	// Confirm without the checkbox: tracked restored, untracked kept.
	if err := tt.Click("Rollback"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("rollback error: %s", a.errMsg.Peek())
	}
	content, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "changed") {
		t.Errorf("a.txt not rolled back: %q", content)
	}
	if _, err := os.Stat(filepath.Join(dir, "loose.txt")); err != nil {
		t.Errorf("loose.txt should be kept: %v", err)
	}
	if !strings.Contains(a.opStatus.Peek(), "kept 1 untracked") {
		t.Errorf("opStatus = %q, want kept-untracked honesty", a.opStatus.Peek())
	}

	// Untracked alone: confirm stays disabled until the explicit
	// checkbox, then the file is deleted.
	a.openRollback(a.untracked.Peek())
	tt.Frame()
	if ok, reason := a.rollbackState(); ok || !strings.Contains(reason, "Check the box") {
		t.Fatalf("rollbackState = %v %q, want disabled pending checkbox", ok, reason)
	}
	a.rollbackDeleteUntracked.Set(true)
	if ok, _ := a.rollbackState(); !ok {
		t.Fatal("rollback should enable once deletion is explicitly checked")
	}
	a.doRollback()
	waitIdle(t, tt, a)
	if _, err := os.Stat(filepath.Join(dir, "loose.txt")); !os.IsNotExist(err) {
		t.Errorf("loose.txt should be deleted, stat err = %v", err)
	}
}

func TestRollbackRefusedForConflictedAndMidOperation(t *testing.T) {
	a := NewApp(makeChangesRepo(t))
	_ = ui.NewTester(a.View, 1642, 1015)
	a.rollbackTargets = []git.Change{{Index: 'U', Worktree: 'U', Path: "a.txt"}}
	if ok, reason := a.rollbackState(); ok || !strings.Contains(reason, "Conflicted") {
		t.Errorf("rollbackState = %v %q, want conflicted refusal", ok, reason)
	}
	a.rollbackTargets = a.tracked.Peek()
	a.opState.Set("merge")
	if ok, reason := a.rollbackState(); ok || !strings.Contains(reason, "merge") {
		t.Errorf("rollbackState = %v %q, want mid-operation refusal", ok, reason)
	}
}

func TestWorkingDiffRefreshesOnExternalEditAndClosesWhenClean(t *testing.T) {
	dir := makeChangesRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("a.txt")
	tt.Frame()
	if strings.Contains(a.wdCurrent.NewText, "external edit") {
		t.Fatal("precondition: no external edit yet")
	}
	// External edit, delivered the way the watcher delivers it.
	content, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "a.txt", strings.Replace(string(content),
		"line 10\n", "external edit\n", 1))
	a.queueRefresh(watch.Worktree)
	tt.Frame()
	if !strings.Contains(a.wdCurrent.NewText, "external edit") {
		t.Errorf("open diff did not refresh on external edit; new side %q",
			a.wdCurrent.NewText)
	}
	if len(a.wdHunks.Peek()) != 3 {
		t.Errorf("hunks = %d, want 3 after external edit", len(a.wdHunks.Peek()))
	}
	// Rolling the file back (here: restoring it externally) closes
	// the panel instead of leaving a stale diff.
	runGit(t, dir, "checkout", "--", "a.txt")
	a.queueRefresh(watch.Worktree)
	tt.Frame()
	if a.wdSelected.Peek() != "" {
		t.Errorf("wdSelected = %q, want panel closed when file is clean", a.wdSelected.Peek())
	}
}

func TestSelectingCommitKeepsWorkingDiffTab(t *testing.T) {
	dir := makeRepo(t) // two commits
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("README.md")
	tt.Frame()
	if a.wdSelected.Peek() != "README.md" {
		t.Fatal("working diff did not open")
	}
	commits := a.commits.Peek()
	a.showLogTab()
	a.selected.Set(commits[1].Hash)
	tt.Frame()
	// Selecting a commit updates Changed Files + Details only;
	// the pinned diff tab stays.
	if a.wdSelected.Peek() != "README.md" {
		t.Errorf("wdSelected = %q, want diff tab kept", a.wdSelected.Peek())
	}
	if _, ok := a.tabByID("wd:README.md"); !ok {
		t.Errorf("working diff tab closed by commit selection: %v", a.tabs.Peek())
	}
}
