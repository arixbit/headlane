package mainpage

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo/ui"
)

func TestLogContextMenuItemsAndCheckoutRevision(t *testing.T) {
	a := NewApp(makeBranchRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	// Right-click the first commit: it becomes the selection and the
	// menu is the IntelliJ Log context menu subset.
	if err := tt.RightClick("first commit"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	for _, want := range []string{
		"Checkout Revision…", "New Branch…", "New Tag…", "Cherry-Pick",
		"Revert Commit", "Reset Current Branch to Here…",
		"Compare with Local", "Edit Commit Message…",
		"Interactively Rebase from Here…", "Copy Revision Number",
	} {
		if !slices.Contains(menu, want) {
			t.Errorf("menu %q missing %q", menu, want)
		}
	}
	// Edit Commit Message on a non-HEAD commit routes into
	// interactive rebase (covered in rebase_test.go); close that
	// dialog and reopen the menu for the checkout flow.
	if err := tt.ChooseMenuItem("Edit Commit Message…"); err != nil {
		t.Fatalf("edit message on non-HEAD should open interactive rebase: %v", err)
	}
	tt.Frame()
	if !a.rebaseOpen.Peek() {
		t.Fatal("interactive rebase dialog did not open from Edit Commit Message")
	}
	a.rebaseOpen.Set(false)
	tt.Frame()
	if err := tt.RightClick("first commit"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Checkout Revision…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Checkout Revision") || !tt.HasText("HEAD will be detached") {
		t.Fatalf("checkout confirm missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Checkout"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("checkout error: %s", a.errMsg.Peek())
	}
	if !strings.Contains(a.branchLabel.Peek(), "(detached)") {
		t.Errorf("branchLabel = %q, want detached", a.branchLabel.Peek())
	}
	if a.current().Subject != "first commit" {
		t.Errorf("selected = %q, want first commit (new HEAD)", a.current().Subject)
	}
}

func TestNewTagAndBranchFromCommit(t *testing.T) {
	dir := makeBranchRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	var first = a.commits.Peek()[len(a.commits.Peek())-1]
	a.openNewTag(first)
	tt.Frame()
	if !tt.HasText("New Tag") {
		t.Fatalf("tag dialog missing; texts=%q", tt.Texts())
	}
	a.tagName.Set("v1.0")
	a.tagMsg.Set("first release")
	if err := tt.Click("Create Tag"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("tag error: %s", a.errMsg.Peek())
	}
	if !strings.Contains(a.opStatus.Peek(), "Created tag v1.0") {
		t.Errorf("opStatus = %q", a.opStatus.Peek())
	}
	// The Log decoration now shows the tag.
	found := false
	for _, c := range a.commits.Peek() {
		if strings.Contains(c.Refs, "tag: v1.0") {
			found = true
		}
	}
	if !found {
		t.Error("tag decoration missing from Log after reload")
	}

	// New Branch from the same commit, without checkout.
	a.openNewBranchFromCommit(first)
	tt.Frame()
	if !tt.HasText("From commit " + first.Short + " 'first commit'") {
		t.Errorf("new branch dialog source line wrong; texts=%q", tt.Texts())
	}
	a.newBranchName.Set("from-first")
	a.newBranchOut.Set(false)
	a.doNewBranch()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" || a.branchLabel.Peek() != "main" {
		t.Errorf("err=%q branch=%q, want created without checkout",
			a.errMsg.Peek(), a.branchLabel.Peek())
	}
}

func TestResetDialogHardWarnsAndDiscards(t *testing.T) {
	dir := makeBranchRepo(t)
	// A tracked local change the hard reset must name and discard.
	writeFile(t, dir, "README.md", "# dirty\n")
	writeFile(t, dir, "untracked.txt", "keep me\n")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	var first = a.commits.Peek()[len(a.commits.Peek())-1]
	a.openReset(first)
	tt.Frame()
	for _, want := range []string{
		"Reset Current Branch to Here", "Soft —", "Mixed —", "Hard —", "Keep —",
	} {
		if !tt.HasText(want) {
			t.Errorf("reset dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	a.resetMode.Set("hard")
	tt.Frame()
	if !tt.HasText("1 tracked local change(s) will be discarded") {
		t.Errorf("hard warning missing count; texts=%q", tt.Texts())
	}
	if err := tt.Click("Reset and Discard Changes"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("reset error: %s", a.errMsg.Peek())
	}
	if a.current().Subject != "first commit" || a.branchLabel.Peek() != "main" {
		t.Errorf("after reset selected=%q branch=%q, want main at first",
			a.current().Subject, a.branchLabel.Peek())
	}
	data, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(data) == "# dirty\n" {
		t.Error("hard reset kept the dirty tracked change")
	}
	if _, err := os.Stat(filepath.Join(dir, "untracked.txt")); err != nil {
		t.Error("hard reset deleted the untracked file")
	}
}

func TestAmendHeadMessageOnly(t *testing.T) {
	a := NewApp(makeBranchRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	head := a.current()
	a.openAmend(head)
	tt.Frame()
	if !tt.HasText("Edit Commit Message") {
		t.Fatalf("amend dialog missing; texts=%q", tt.Texts())
	}
	a.amendMsg.Set("second commit, reworded")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("amend error: %s", a.errMsg.Peek())
	}
	if a.current().Subject != "second commit, reworded" {
		t.Errorf("HEAD subject = %q, want reworded", a.current().Subject)
	}
	if a.current().Hash == head.Hash {
		t.Error("amend should produce a new hash")
	}
}

func TestMultiSelectCherryPickOrder(t *testing.T) {
	dir := makeBranchRepo(t)
	// Second feature commit so the pick has an order to get right.
	runGit(t, dir, "switch", "feature")
	writeFile(t, dir, "feature2.txt", "two\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "feature two")
	runGit(t, dir, "switch", "main")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	var hashes []string
	for _, c := range a.commits.Peek() {
		if strings.HasPrefix(c.Subject, "feature") {
			hashes = append(hashes, c.Hash)
		}
	}
	if len(hashes) != 2 {
		t.Fatalf("feature commits = %v", hashes)
	}
	a.selectedMany.Replace(hashes...)
	a.selected.Set(hashes[0])
	tt.Frame()
	if err := tt.RightClick("feature commit"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	if !slices.Contains(menu, "Cherry-Pick 2 Commits") ||
		!slices.Contains(menu, "Revert 2 Commits") {
		t.Fatalf("multi menu = %q, want counted pick/revert", menu)
	}
	if err := tt.ChooseMenuItem("Checkout Revision…"); err == nil {
		t.Error("checkout should be disabled for a multi-selection")
	}
	if err := tt.ChooseMenuItem("Cherry-Pick 2 Commits"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("cherry-pick error: %s", a.errMsg.Peek())
	}
	if a.current().Subject != "feature two" {
		t.Errorf("HEAD = %q, want feature two applied last", a.current().Subject)
	}
	for _, f := range []string{"feature.txt", "feature2.txt"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s missing after multi cherry-pick", f)
		}
	}
}

func TestCherryPickConflictBannerAndMenuGuards(t *testing.T) {
	dir := makeBranchRepo(t)
	runGit(t, dir, "switch", "feature")
	writeFile(t, dir, "README.md", "# feature\n")
	runGit(t, dir, "commit", "-am", "feature readme")
	runGit(t, dir, "switch", "main")
	writeFile(t, dir, "README.md", "# main\n")
	runGit(t, dir, "commit", "-am", "main readme")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	var feature = a.commits.Peek()[0]
	for _, c := range a.commits.Peek() {
		if c.Subject == "feature readme" {
			feature = c
		}
	}
	a.doPick("cherry-pick", []git.Commit{feature}, 0)
	waitIdle(t, tt, a)
	if a.opState.Peek() != "cherry-pick" {
		t.Fatalf("opState = %q, want cherry-pick (err=%q)", a.opState.Peek(), a.errMsg.Peek())
	}
	tt.Frame()
	if !tt.HasText("Cherry-pick in progress") || !tt.HasText("Abort") {
		t.Errorf("banner missing; texts=%q", tt.Texts())
	}
	if ok, reason := a.commitState(); ok || !strings.Contains(reason, "cherry-pick") {
		t.Errorf("commitState = %v %q, want blocked by cherry-pick", ok, reason)
	}
	// Mutating menu items are disabled mid-operation; Copy is not.
	if err := tt.RightClick("main readme"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Reset Current Branch to Here…"); err == nil {
		t.Error("reset should be disabled during cherry-pick")
	}
	if err := tt.ChooseMenuItem("Copy Revision Number"); err != nil {
		t.Errorf("copy should stay enabled during cherry-pick: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Abort"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.opState.Peek() != "" || a.conflictCount() != 0 {
		t.Errorf("after abort op=%q conflicts=%d", a.opState.Peek(), a.conflictCount())
	}
	data, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(data) != "# main\n" {
		t.Errorf("README = %q after abort, want main", data)
	}
}

func TestCompareWithLocalAndCopy(t *testing.T) {
	dir := makeRepo(t) // README modified, notes.txt untracked
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	first := a.commits.Peek()[1]
	a.enterCompare(first)
	tt.Frame()
	if !tt.HasText("Changes vs Local") ||
		!tt.HasText("Compare "+first.Short+" with Local") {
		t.Fatalf("compare header missing; texts=%q", tt.Texts())
	}
	paths := map[string]bool{}
	for _, f := range a.compareFiles {
		paths[f.Path] = true
	}
	if !paths["README.md"] || !paths["notes.txt"] {
		t.Errorf("compare files = %+v, want modified README + untracked notes", a.compareFiles)
	}
	// Selecting another commit in the Log does not disturb the
	// compare tab; ✕ Compare closes it.
	a.showLogTab()
	a.selected.Set(a.commits.Peek()[0].Hash)
	tt.Frame()
	if a.compareHash.Peek() == "" {
		t.Error("selecting another commit disturbed compare tab")
	}
	a.exitCompare()
	tt.Frame()
	if a.compareHash.Peek() != "" || a.activeTab.Peek() != "log" {
		t.Error("exitCompare did not close tab back to Log")
	}

	// Copy puts the full hash on the clipboard and says so.
	a.copyRevisions(a.commits.Peek()[:1])
	tt.Frame()
	if !strings.Contains(a.opStatus.Peek(), "Copied revision "+a.commits.Peek()[0].Hash) {
		t.Errorf("opStatus = %q, want copied full hash", a.opStatus.Peek())
	}
}
