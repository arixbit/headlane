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
		"+ New Branch…", "Recent", "Local Branches", "main", "feature",
	} {
		if !tt.HasText(want) {
			t.Errorf("popup missing %q; texts=%q", want, tt.Texts())
		}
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
