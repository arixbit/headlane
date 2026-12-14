package mainpage

import (
	"github.com/arixbit/headlane/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The Rebased-structure flows (2026-12-13): Log is the permanent
// default editor tab; clicking a changed file replaces the Log
// view with a full-area diff preview tab while the Log tab
// stays; switching back and closing return to Log; the left
// rail switches one tool window at a time.

// clickCommitMore opens the Commit tool window's overflow menu
// and clicks one item (Stash/Unstash/Shelve/Unshelve/New
// Changelist live there now, IntelliJ toolbar order).
func clickCommitMore(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click("More commit actions"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

func TestDefaultFrameIsLogTabCommitToolWindow(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	if a.activeTab.Peek() != "log" {
		t.Fatalf("activeTab = %q, want log", a.activeTab.Peek())
	}
	if a.leftTool.Peek() != "commit" {
		t.Fatalf("leftTool = %q, want commit", a.leftTool.Peek())
	}
	for _, want := range []string{
		"Log", "Branches", "Changed Files", "Commit Details",
		"Commit", "Changes", "Unversioned Files  1",
		"main  second commit", "git.go", "with a body",
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q; texts=%q", want, tt.Texts())
		}
	}
	// Project tree is not stacked under Commit any more.
	if tt.HasText("Project files") {
		t.Errorf("project tree visible beside Commit; texts=%q", tt.Texts())
	}
	// Selecting a commit does not auto-open a diff tab.
	if len(a.tabs.Peek()) != 1 {
		t.Errorf("tabs = %v, want Log only", a.tabs.Peek())
	}
}

func TestClickChangedFileOpensDiffPreviewTabReplacingLog(t *testing.T) {
	a := NewApp(makeRepo(t)) // README.md modified, notes.txt untracked
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	// Single click on the changed file row (selection).
	a.wdSelected.Set("README.md")
	tt.Frame()
	tab := a.activeEditorTab()
	if tab.kind != tabWorkingDiff || tab.path != "README.md" || !tab.preview {
		t.Fatalf("active tab = %+v, want README.md diff preview", tab)
	}
	// Log view replaced full-area; Log tab still in the strip.
	if tt.HasText("Commit Details") || tt.HasText("Branches") {
		t.Errorf("Log still visible beside diff; texts=%q", tt.Texts())
	}
	if !tt.HasText("README.md (diff)") {
		t.Errorf("diff tab title missing; texts=%q", tt.Texts())
	}
	if !tt.HasText("Log") {
		t.Errorf("Log tab missing from strip; texts=%q", tt.Texts())
	}
	if got := a.wdEditor.New.String(); !strings.Contains(got, "changed") {
		t.Errorf("diff new side = %q, want working tree content", got)
	}
	// Clicking another changed file replaces the preview.
	a.wdSelected.Set("notes.txt")
	tt.Frame()
	if len(a.tabs.Peek()) != 2 {
		t.Fatalf("tabs = %v, want Log + one preview", a.tabs.Peek())
	}
	if tab := a.activeEditorTab(); tab.path != "notes.txt" || !tab.preview {
		t.Fatalf("active tab = %+v, want notes.txt preview", tab)
	}
	// Back to Log via its tab; selection/scroll state intact.
	if err := tt.Click("Editor tab Log"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeTab.Peek() != "log" || !tt.HasText("Commit Details") {
		t.Errorf("did not return to Log; active=%q", a.activeTab.Peek())
	}
	// Close the preview tab: back to Log, strip is Log only.
	a.activateEditorTab("wd:notes.txt")
	tt.Frame()
	if err := tt.Click("Close tab notes.txt (diff)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.tabs.Peek()) != 1 || a.activeTab.Peek() != "log" {
		t.Errorf("after close tabs=%v active=%q, want Log only",
			a.tabs.Peek(), a.activeTab.Peek())
	}
}

func TestDoubleClickPinsAndCommitSelectionKeepsDiffTab(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	a.openWorkingDiff("README.md") // double-click / Diff / ⌘D path
	tt.Frame()
	if tab := a.activeEditorTab(); tab.preview {
		t.Fatalf("openWorkingDiff tab is preview, want pinned: %+v", tab)
	}
	// A preview of another file does not replace the pinned tab.
	a.wdSelected.Set("notes.txt")
	tt.Frame()
	if len(a.tabs.Peek()) != 3 {
		t.Fatalf("tabs = %v, want Log + pinned + preview", a.tabs.Peek())
	}
	// Selecting a Log commit updates details only; diff tabs stay.
	a.showLogTab()
	commits := a.commits.Peek()
	a.selected.Set(commits[1].Hash)
	tt.Frame()
	if len(a.tabs.Peek()) != 3 {
		t.Errorf("commit selection closed tabs: %v", a.tabs.Peek())
	}
	if len(a.commitFiles) != 2 {
		t.Errorf("commitFiles = %+v, want first commit's 2 files", a.commitFiles)
	}
	if a.selectedFile.Peek() != "" {
		t.Errorf("selectedFile = %q, want none auto-selected", a.selectedFile.Peek())
	}
}

func TestClickCommitFileOpensCommitDiffTab(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	// HEAD changed internal/git/git.go; click it in Changed Files.
	a.selectedFile.Set("internal/git/git.go")
	tt.Frame()
	tab := a.activeEditorTab()
	if tab.kind != tabCommitDiff || tab.path != "internal/git/git.go" || !tab.preview {
		t.Fatalf("active tab = %+v, want commit diff preview", tab)
	}
	if got := a.diff.New.String(); !strings.Contains(got, "func Log()") {
		t.Errorf("commit diff new side = %q", got)
	}
	if tt.HasText("Changed Files") {
		t.Errorf("Log right column still visible; texts=%q", tt.Texts())
	}
	a.closeEditorTab(tab.id())
	tt.Frame()
	if a.activeTab.Peek() != "log" || !tt.HasText("Changed Files") {
		t.Errorf("close did not return to Log; active=%q", a.activeTab.Peek())
	}
}

func TestRailSwitchesToolWindowAndCollapses(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	if err := tt.Click("Project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.leftTool.Peek() != "project" {
		t.Fatalf("leftTool = %q, want project", a.leftTool.Peek())
	}
	if !tt.HasText("README.md   M") {
		t.Errorf("project tree badge missing; texts=%q", tt.Texts())
	}
	if tt.HasText("Unversioned Files  1") {
		t.Errorf("Commit panel still visible beside Project")
	}
	// Clicking the open tool window collapses the left side.
	if err := tt.Click("Project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.leftTool.Peek() != "" {
		t.Fatalf("leftTool = %q, want collapsed", a.leftTool.Peek())
	}
	if err := tt.Click("Commit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.leftTool.Peek() != "commit" || !tt.HasText("Unversioned Files  1") {
		t.Errorf("Commit tool window did not reopen; leftTool=%q", a.leftTool.Peek())
	}
	// Rail Log returns the editor area to the Log tab.
	a.openWorkingDiff("README.md")
	tt.Frame()
	if err := tt.Click("Log"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeTab.Peek() != "log" {
		t.Errorf("rail Log did not activate Log tab; active=%q", a.activeTab.Peek())
	}
}

func TestClickProjectFileOpensSourceTabAndSave(t *testing.T) {
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.showLeftTool("project")
	tt.Frame()
	a.leaf.Set("README.md")
	tt.Frame()
	tab := a.activeEditorTab()
	if tab.kind != tabFile || tab.path != "README.md" || !tab.preview {
		t.Fatalf("active tab = %+v, want README.md source preview", tab)
	}
	waitIdle(t, tt, a)
	tt.Frame()
	if got := a.fvEditor.Buffer.String(); !strings.Contains(got, "changed") {
		t.Fatalf("source content = %q", got)
	}
	if a.fvEditor.ReadOnly {
		t.Error("working-tree source tab is read-only, want editable")
	}
	// Edit + Save writes the file.
	a.fvEditor.Buffer.Set("# demo\n\nchanged\n\nedited in tab\n")
	tt.Frame()
	if err := tt.Click("Save edited file"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	data, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "edited in tab") {
		t.Errorf("saved file = %q", data)
	}
	if a.fvEditor.Buffer.Modified() {
		t.Error("buffer still modified after Save")
	}
}

func TestBranchesPaneFilterAndHide(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	if a.branchesPane.Peek() {
		t.Fatal("Branches should start collapsed")
	}
	if err := tt.Click("Show Branches pane"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Local") || !tt.HasText("main ✓") {
		t.Errorf("branches pane missing local main; texts=%q", tt.Texts())
	}
	if err := tt.Click("Filter log to main ✓"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.logBranch.Peek() != "main" {
		t.Errorf("logBranch = %q, want main", a.logBranch.Peek())
	}
	if err := tt.Click("Hide Branches pane"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.branchesPane.Peek() {
		t.Error("branches pane still shown after hide")
	}
	if err := tt.Click("Show Branches pane"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.branchesPane.Peek() {
		t.Error("branches pane did not reopen")
	}
}

func TestCompareOpensTabAndLogOutlineUntouched(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	commits := a.commits.Peek()
	a.enterCompare(commits[1]) // first commit vs working tree
	tt.Frame()
	if tab := a.activeEditorTab(); tab.kind != tabCompare {
		t.Fatalf("active tab = %+v, want compare", tab)
	}
	if !tt.HasText("Changes vs Local") {
		t.Errorf("compare tab title missing; texts=%q", tt.Texts())
	}
	// Log tab behind it still shows HEAD's Changed Files.
	a.showLogTab()
	tt.Frame()
	if !tt.HasText("git.go") {
		t.Errorf("Log Changed Files disturbed by compare; texts=%q", tt.Texts())
	}
	a.exitCompare()
	tt.Frame()
	for _, tab := range a.tabs.Peek() {
		if tab.kind == tabCompare {
			t.Errorf("compare tab survived exit: %v", a.tabs.Peek())
		}
	}
}

func TestTabRestorePrunesStaleAndKeepsPreview(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	a.restoreEditorTabs(tabStatesForTest(), "wd:README.md")
	tt.Frame()
	// notes.txt working diff is valid (untracked), gone.txt is
	// pruned, README preview restored and active.
	var ids []string
	for _, tab := range a.tabs.Peek() {
		ids = append(ids, tab.id())
	}
	want := []string{"log", "wd:README.md", "file:README.md@"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("restored tabs = %v, want %v", ids, want)
	}
	if a.activeTab.Peek() != "wd:README.md" {
		t.Errorf("active = %q, want wd:README.md", a.activeTab.Peek())
	}
	if tab, _ := a.tabByID("wd:README.md"); !tab.preview {
		t.Error("restored preview tab lost its preview flag")
	}
}

func tabStatesForTest() []config.EditorTabState {
	return []config.EditorTabState{
		{Kind: "working-diff", Path: "README.md", Preview: true},
		{Kind: "working-diff", Path: "gone.txt"},
		{Kind: "file", Path: "README.md"},
		{Kind: "merge", Path: "README.md"},
	}
}
