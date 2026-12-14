package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// makeBranchRepo: main (2 commits) + feature (own commit), on main,
// clean tree.
func makeBranchRepo(t *testing.T) string {
	t.Helper()
	dir := makeRepo(t)
	// makeRepo leaves a modified README and untracked notes; clean
	// them so checkout is unobstructed.
	runGit(t, dir, "checkout", "--", "README.md")
	if err := os.Remove(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "switch", "-c", "feature")
	writeFile(t, dir, "feature.txt", "feature\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "feature commit")
	runGit(t, dir, "switch", "main")
	return dir
}

func TestBranchesPopupListsAndCheckouts(t *testing.T) {
	a := NewApp(makeBranchRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Branch main"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Commit…", "New Branch…", "Recent", "Local Branches", "main", "feature",
	} {
		if !tt.HasText(want) {
			t.Errorf("popup missing %q; texts=%q", want, tt.Texts())
		}
	}
	if r, ok := tt.Find("Search branches"); !ok || r.H > 48 {
		t.Fatalf("branch search should occupy one row: %+v", r)
	}
	// Filter narrows the list.
	a.branchQuery.Set("feat")
	tt.Frame()
	if tt.HasText("Local Branches") && !tt.HasText("feature") {
		t.Errorf("filter lost feature; texts=%q", tt.Texts())
	}
	a.branchQuery.Set("")
	tt.Frame()

	if err := tt.Click("feature"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Checkout", "New Branch from 'feature'…", "Rename…", "Delete…",
		"Merge 'feature' into 'main'", "Rebase 'main' onto 'feature'",
	} {
		if !tt.HasText(want) {
			t.Errorf("submenu missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Checkout"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("checkout error: %s", a.errMsg.Peek())
	}
	if a.branchLabel.Peek() != "feature" {
		t.Errorf("branchLabel = %q, want feature after checkout", a.branchLabel.Peek())
	}
	if a.selected.Peek() != a.repo.Head {
		t.Error("selection should land on HEAD after checkout")
	}
}

func TestNewBranchDialogCreatesAndCheckouts(t *testing.T) {
	a := NewApp(makeBranchRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openNewBranch("feature")
	tt.Frame()
	if !tt.HasText("New Branch") || !tt.HasText("From 'feature'") {
		t.Fatalf("dialog missing; texts=%q", tt.Texts())
	}
	a.newBranchName.Set("topic")
	tt.Frame()
	if err := tt.Click("Create"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("new branch error: %s", a.errMsg.Peek())
	}
	if a.branchLabel.Peek() != "topic" {
		t.Errorf("branchLabel = %q, want topic (checkout checkbox on)", a.branchLabel.Peek())
	}
	// Duplicate name surfaces git's error, branch unchanged.
	a.openNewBranch("")
	a.newBranchName.Set("topic")
	a.doNewBranch()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() == "" || a.branchLabel.Peek() != "topic" {
		t.Errorf("errMsg=%q branch=%q, want duplicate error on topic",
			a.errMsg.Peek(), a.branchLabel.Peek())
	}
}

func TestDeleteUnmergedAsksBeforeForce(t *testing.T) {
	a := NewApp(makeBranchRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	// feature is unmerged: first confirm is the plain ask, safe
	// delete refuses, second confirm is the force ask.
	a.openDelete("feature", false)
	tt.Frame()
	if !tt.HasText("Delete branch 'feature'?") {
		t.Fatalf("delete confirm missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Errorf("unmerged refusal should open force ask, not banner: %s", a.errMsg.Peek())
	}
	if !a.deleteOpen.Peek() || !a.deleteForce {
		t.Fatal("force-delete confirm should be open")
	}
	tt.Frame()
	if !tt.HasText("Delete unmerged branch 'feature'?") {
		t.Errorf("force ask missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	for _, b := range a.branchList.Peek().Local {
		if b.Name == "feature" {
			t.Error("feature should be deleted after force confirm")
		}
	}
	if !strings.Contains(a.opStatus.Peek(), "Deleted") {
		t.Errorf("opStatus = %q, want deleted note", a.opStatus.Peek())
	}
}

func TestMergeConflictBannerAbort(t *testing.T) {
	dir := makeBranchRepo(t)
	// Conflicting edits to README on both branches.
	runGit(t, dir, "switch", "feature")
	writeFile(t, dir, "README.md", "# feature\n")
	runGit(t, dir, "commit", "-am", "feature readme")
	runGit(t, dir, "switch", "main")
	writeFile(t, dir, "README.md", "# main\n")
	runGit(t, dir, "commit", "-am", "main readme")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.doMerge("feature")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() == "" {
		t.Error("conflicting merge should surface git's error")
	}
	if a.opState.Peek() != "merge" {
		t.Fatalf("opState = %q, want merge", a.opState.Peek())
	}
	tt.Frame()
	if !tt.HasText("Abort") || !tt.HasText("Continue") {
		t.Errorf("operation banner missing; texts=%q", tt.Texts())
	}
	if ok, reason := a.commitState(); ok || !strings.Contains(reason, "conflict") {
		t.Errorf("commitState = %v %q, want blocked by conflicts", ok, reason)
	}
	if err := tt.Click("Abort"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.opState.Peek() != "" || a.conflictCount() != 0 {
		t.Errorf("after abort opState=%q conflicts=%d, want clean",
			a.opState.Peek(), a.conflictCount())
	}
	data, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(data) != "# main\n" {
		t.Errorf("README = %q after abort, want main version", data)
	}
}

func TestRenameCurrentBranch(t *testing.T) {
	a := NewApp(makeBranchRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openRename("main")
	a.renameName.Set("trunk")
	a.doRename()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("rename error: %s", a.errMsg.Peek())
	}
	if a.branchLabel.Peek() != "trunk" {
		t.Errorf("branchLabel = %q, want trunk", a.branchLabel.Peek())
	}
}

func TestMergeConflictResolveMarkContinue(t *testing.T) {
	dir := makeBranchRepo(t)
	runGit(t, dir, "switch", "feature")
	writeFile(t, dir, "README.md", "# feature\n")
	runGit(t, dir, "commit", "-am", "feature readme")
	runGit(t, dir, "switch", "main")
	writeFile(t, dir, "README.md", "# main\n")
	runGit(t, dir, "commit", "-am", "main readme")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.doMerge("feature")
	waitIdle(t, tt, a)
	if a.opState.Peek() != "merge" || a.conflictCount() != 1 {
		t.Fatalf("opState=%q conflicts=%d, want merge with 1 conflict",
			a.opState.Peek(), a.conflictCount())
	}
	// Resolve by hand, Mark as Resolved via the checkbox, Continue.
	writeFile(t, dir, "README.md", "# resolved\n")
	if err := tt.Click("Mark resolved README.md"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.conflictCount() != 0 {
		t.Fatalf("conflicts=%d after mark resolved, want 0", a.conflictCount())
	}
	if err := tt.Click("Continue"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("continue error: %s", a.errMsg.Peek())
	}
	if a.opState.Peek() != "" {
		t.Errorf("opState=%q after continue, want none", a.opState.Peek())
	}
	if len(a.commits.Peek()) == 0 || len(a.commits.Peek()[0].Parents) != 2 {
		t.Errorf("HEAD should be the merge commit; commits=%+v", a.commits.Peek())
	}
}

// Compare with Current from the Branches popup: diverged branches
// list tip-against-tip files in a compare editor tab with
// divergence counts, the diff's old side is the branch and the
// new side the current branch, and ✕ Compare closes the tab.
// Selecting another commit in the Log does not disturb it.
func TestCompareWithCurrentFromPopup(t *testing.T) {
	dir := makeBranchRepo(t) // feature: +feature.txt, on main
	writeFile(t, dir, "main.txt", "main\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "main commit")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Branch main"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("feature"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Compare with Current", "Show Diff with Working Tree",
	} {
		if !tt.HasText(want) {
			t.Fatalf("submenu missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Compare with Current"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.errMsg.Peek() != "" {
		t.Fatalf("compare error: %s", a.errMsg.Peek())
	}
	for _, want := range []string{
		"Compare 'feature' with 'main'",
		"1 commit(s) only in 'feature' · 1 only in 'main'",
		"feature.txt", "main.txt",
	} {
		if !tt.HasText(want) {
			t.Errorf("compare tab missing %q; texts=%q", want, tt.Texts())
		}
	}
	if a.compareKind != "branch" || a.selected.Peek() != a.repo.Head {
		t.Errorf("kind=%q selected=%q, want branch compare anchored on HEAD",
			a.compareKind, a.selected.Peek())
	}
	// feature.txt exists on feature (old) and not on main (new).
	if a.compareSelectedFile.Peek() != "feature.txt" {
		t.Fatalf("compareSelectedFile = %q, want feature.txt", a.compareSelectedFile.Peek())
	}
	if got := a.diff.Old.String(); got != "feature\n" {
		t.Errorf("diff old = %q, want feature side", got)
	}
	if got := a.diff.New.String(); got != "" {
		t.Errorf("diff new = %q, want absent on main", got)
	}
	if !strings.Contains(a.detailLine.Peek(), "(vs 'main')") {
		t.Errorf("detailLine = %q, want vs-main suffix", a.detailLine.Peek())
	}
	// main.txt is the mirror image.
	a.compareSelectedFile.Set("main.txt")
	tt.Frame()
	if a.diff.Old.String() != "" || a.diff.New.String() != "main\n" {
		t.Errorf("main.txt diff = %q -> %q, want added on main",
			a.diff.Old.String(), a.diff.New.String())
	}

	// ✕ closes the compare tab and returns to the Log.
	if err := tt.Click("✕ Compare"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.compareKind != "" || a.compareTitle.Peek() != "" {
		t.Errorf("after ✕ kind=%q title=%q, want compare cleared",
			a.compareKind, a.compareTitle.Peek())
	}
	if a.activeTab.Peek() != "log" {
		t.Errorf("activeTab = %q after exit, want log", a.activeTab.Peek())
	}

	// Re-enter, then selecting another commit in the Log leaves
	// the compare tab untouched (separate outline/selection).
	a.enterBranchCompare("refs/heads/feature", "feature", false)
	tt.Frame()
	if a.compareKind != "branch" {
		t.Fatal("re-entering compare failed")
	}
	a.showLogTab()
	for _, c := range a.commits.Peek() {
		if c.Hash != a.repo.Head {
			a.selected.Set(c.Hash)
			break
		}
	}
	tt.Frame()
	if a.compareKind != "branch" {
		t.Error("selecting another commit disturbed the compare tab")
	}
	a.exitCompare()
}

// Show Diff with Working Tree includes uncommitted and untracked
// files; Compare with Current on identical tips is an explicit
// empty state, not a blank diff.
func TestShowDiffWithWorkingTreeAndIdentical(t *testing.T) {
	dir := makeBranchRepo(t)
	writeFile(t, dir, "README.md", "# demo\n\ndirty\n")
	writeFile(t, dir, "scratch.txt", "scratch\n")
	runGit(t, dir, "branch", "twin", "main")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.enterBranchCompare("refs/heads/feature", "feature", true)
	tt.Frame()
	if a.errMsg.Peek() != "" {
		t.Fatalf("worktree diff error: %s", a.errMsg.Peek())
	}
	paths := map[string]bool{}
	for _, f := range a.compareFiles {
		paths[f.Path] = true
	}
	for _, want := range []string{"feature.txt", "README.md", "scratch.txt"} {
		if !paths[want] {
			t.Errorf("worktree diff files = %+v, want %s", a.compareFiles, want)
		}
	}
	if !tt.HasText("'feature' vs Working Tree") {
		t.Errorf("title missing; texts=%q", tt.Texts())
	}
	a.compareSelectedFile.Set("README.md")
	tt.Frame()
	if !strings.Contains(a.diff.New.String(), "dirty") {
		t.Errorf("diff new = %q, want dirty working-tree content", a.diff.New.String())
	}
	if !strings.Contains(a.detailLine.Peek(), "(vs working tree)") {
		t.Errorf("detailLine = %q, want working-tree suffix", a.detailLine.Peek())
	}
	// Read-only: dirty and untracked files are exactly as they were.
	data, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(data) != "# demo\n\ndirty\n" {
		t.Errorf("README = %q after compare, want untouched dirty content", data)
	}

	a.enterBranchCompare("refs/heads/twin", "twin", false)
	tt.Frame()
	if len(a.compareFiles) != 0 {
		t.Errorf("identical compare files = %+v, want none", a.compareFiles)
	}
	if !tt.HasText("Compare 'twin' with 'main'") ||
		!tt.HasText("0 commit(s) only in 'twin' · 0 only in 'main'") {
		t.Errorf("identical compare header missing; texts=%q", tt.Texts())
	}
	if !strings.Contains(a.detailLine.Peek(), "No file differences") {
		t.Errorf("detailLine = %q, want explicit empty state", a.detailLine.Peek())
	}
}

// A remote branch compares from its submenu the same way, by its
// remote-tracking ref.
func TestCompareRemoteBranchFromPopup(t *testing.T) {
	dir := makeBranchRepo(t)
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "-b", "main")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "push", "origin", "main", "feature")
	runGit(t, dir, "branch", "-D", "feature")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Branch main"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("origin/feature"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Compare with Current") ||
		!tt.HasText("Show Diff with Working Tree") ||
		!tt.HasText("Delete Remote Branch…") {
		t.Fatalf("remote submenu incomplete; texts=%q", tt.Texts())
	}
	if err := tt.Click("Compare with Current"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.errMsg.Peek() != "" {
		t.Fatalf("remote compare error: %s", a.errMsg.Peek())
	}
	if !tt.HasText("Compare 'origin/feature' with 'main'") ||
		!tt.HasText("1 commit(s) only in 'origin/feature' · 0 only in 'main'") {
		t.Errorf("remote compare header missing; texts=%q", tt.Texts())
	}
	paths := map[string]bool{}
	for _, f := range a.compareFiles {
		paths[f.Path] = true
	}
	if !paths["feature.txt"] {
		t.Errorf("remote compare files = %+v, want feature.txt", a.compareFiles)
	}
}

// Deleting the branch being compared ends the compare quietly on
// the reload — no error banner for a state the user just chose.
func TestDeletingComparedBranchEndsCompare(t *testing.T) {
	dir := makeBranchRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.enterBranchCompare("refs/heads/feature", "feature", false)
	tt.Frame()
	if a.compareKind != "branch" {
		t.Fatal("compare not entered")
	}
	a.openDelete("feature", false)
	a.doDelete()
	waitIdle(t, tt, a)
	if !a.deleteForce {
		t.Fatal("unmerged feature should ask before force delete")
	}
	a.doDelete()
	waitIdle(t, tt, a)
	tt.Frame()
	if a.compareKind != "" {
		t.Errorf("compareKind = %q after deleting compared branch, want ended",
			a.compareKind)
	}
	if a.errMsg.Peek() != "" {
		t.Errorf("errMsg = %q, want no banner", a.errMsg.Peek())
	}
}

func TestBranchCommitFocusesToolWindow(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1440, 900)
	for _, label := range []string{"Project", "Branch main", "Commit…"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	tt.Frame()
	if a.commitOpen.Peek() || a.leftTool.Peek() != "both" || !tt.Focused("Commit message") {
		t.Fatalf("branch Commit should focus the message field, dialog=%v tool=%q focused=%v", a.commitOpen.Peek(), a.leftTool.Peek(), tt.Focused("Commit message"))
	}
}
