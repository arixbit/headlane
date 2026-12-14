package mainpage

import (
	"github.com/arixbit/headlane/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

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

func selectThenActivate(t *testing.T, tt *ui.Tester, a *App, label string, selection *ui.Signal[string], path string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing row %q", label)
	}
	tt.ClickCount(r.Center(), 1)
	if selection.Peek() != path || a.activeTab.Peek() != "log" || len(a.tabs.Peek()) != 1 {
		t.Fatalf("single click %q selected %q tabs=%v", label, selection.Peek(), a.tabs.Peek())
	}
	tt.ClickCount(r.Center(), 2)
}

func TestChangedFileSelectionAndActivation(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	selectThenActivate(t, tt, a, "README.md", a.changeSelection, "README.md")
	tab := a.activeEditorTab()
	if tab.kind != tabWorkingDiff || tab.path != "README.md" || tab.preview {
		t.Fatalf("unexpected tab %+v", tab)
	}
	// Log view replaced full-area; Log tab still in the strip.
	if tt.HasText("Commit Details") || tt.HasText("Branches") {
		t.Errorf("Log still visible beside diff; texts=%q", tt.Texts())
	}
	if !tt.HasText("Commit: README.md") {
		t.Errorf("diff tab title missing; texts=%q", tt.Texts())
	}
	if !tt.HasText("Log") {
		t.Errorf("Log tab missing from strip; texts=%q", tt.Texts())
	}
	if got := a.wdEditor.New.String(); !strings.Contains(got, "changed") {
		t.Errorf("diff new side = %q, want working tree content", got)
	}
	// Selecting a different row must not redirect the active editor.
	if err := tt.Click("notes.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.changeSelection.Peek() != "notes.txt" || a.wdSelected.Peek() != "README.md" || a.activeEditorTab() != tab {
		t.Fatal("single click changed the open diff")
	}
	// Back to Log via its tab; selection/scroll state intact.
	if err := tt.Click("Editor tab Log"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeTab.Peek() != "log" || !tt.HasText("Commit Details") {
		t.Errorf("did not return to Log; active=%q", a.activeTab.Peek())
	}
	a.activateEditorTab("wd:README.md")
	tt.Frame()
	tt.KeyPress(ui.Cmd, ui.KeyW)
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
	a.openWorkingDiff("notes.txt")
	tt.Frame()
	if len(a.tabs.Peek()) != 3 {
		t.Fatalf("tabs = %v, want Log and two open diffs", a.tabs.Peek())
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
	selectThenActivate(t, tt, a, "git.go", a.selectedFile, "internal/git/git.go")
	tt.Frame()
	tab := a.activeEditorTab()
	if tab.kind != tabCommitDiff || tab.path != "internal/git/git.go" || tab.preview {
		t.Fatalf("active tab = %+v, want repository diff", tab)
	}
	if !tt.HasText("Repository Diff: git.go") {
		t.Error("missing repository diff title")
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

func TestIndependentToolWindows(t *testing.T) {
	t.Setenv("HEADLANE_CONFIG", filepath.Join(t.TempDir(), "settings.json"))
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	tt.Frame()
	for _, step := range []struct {
		tool, state     string
		commit, project bool
	}{
		{"Project", "both", true, true}, {"Commit", "project", false, true}, {"Project", "", false, false}, {"Commit", "commit", true, false}, {"Project", "both", true, true},
	} {
		if err := tt.Click(step.tool); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if a.leftTool.Peek() != step.state || tt.HasText("Unversioned Files  1") != step.commit || tt.HasText("Project files") != step.project {
			t.Fatalf("after %s got %q, want %+v", step.tool, a.leftTool.Peek(), step)
		}
	}
	a.SaveWindowState()
	b := NewApp(dir)
	if b.leftTool.Peek() != "both" {
		t.Fatalf("restored %q", b.leftTool.Peek())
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
	selectThenActivate(t, tt, a, "≡ README.md   M", a.leaf, "README.md")
	tt.Frame()
	tab := a.activeEditorTab()
	if tab.kind != tabFile || tab.path != "README.md" || tab.preview {
		t.Fatalf("active tab = %+v, want README.md source tab", tab)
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

func TestBranchesRequireClickAfterRestore(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("HEADLANE_CONFIG", cfg)
	dir := makeRepo(t)
	runGit(t, dir, "branch", "other-hidden")
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	settings := config.Default()
	settings.Window = &config.WindowState{RepoPath: root, BranchesPane: "show", BranchesWidth: 240}
	if err := settings.SaveTo(cfg); err != nil {
		t.Fatal(err)
	}
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1440, 900)
	tt.Frame()
	if a.branchesPane.Peek() || tt.HasText("other-hidden") || a.branchesW.Peek() != 240 {
		t.Errorf("old window state exposed branches or lost width")
	}
	if !a.branchesPane.Peek() {
		if err := tt.Click("Show Branches pane"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if !tt.HasText("Filter log to other-hidden") {
		t.Fatal("branch not available after click")
	}
	a.load()
	tt.Frame()
	if !a.branchesPane.Peek() {
		t.Fatal("refresh collapsed the open pane")
	}
	a.switchRepo(makeRepo(t))
	tt.Frame()
	if a.branchesPane.Peek() {
		t.Error("new repository inherited an open pane")
	}
	a.d5s().settings.RepoLayouts[root] = config.RepoLayout{BranchesPane: "show", BranchesWidth: 250}
	a.switchRepo(dir)
	tt.Frame()
	if a.branchesPane.Peek() || tt.HasText("other-hidden") || a.branchesW.Peek() != 250 {
		t.Error("repository layout exposed branches or lost width")
	}
	if err := tt.Click("Branch main"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("other-hidden") {
		t.Error("branch missing from top bar popup")
	}
}
