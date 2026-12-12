package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// dirtyBranchRepo: main/feature diverge on README.md; on main
// with README dirty, so checkout is blocked.
func dirtyBranchRepo(t *testing.T) string {
	t.Helper()
	dir := makeBranchRepo(t)
	runGit(t, dir, "switch", "feature")
	writeFile(t, dir, "README.md", "# feature\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "feature readme")
	runGit(t, dir, "switch", "main")
	writeFile(t, dir, "README.md", "# demo\n\ndirty main\n")
	return dir
}

func TestSmartCheckoutDialogAndRestore(t *testing.T) {
	dir := makeBranchRepo(t)
	// Block via untracked file identical to feature's, plus a
	// dirty non-conflicting change to restore.
	writeFile(t, dir, "feature.txt", "feature\n")
	writeFile(t, dir, "notes.txt", "keep\n")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.doCheckout("feature")
	tt.Frame()
	if !a.smartOpen.Peek() {
		t.Fatalf("smart checkout dialog should open; err=%q", a.errMsg.Peek())
	}
	for _, want := range []string{
		"Checkout feature", "feature.txt", "Smart Checkout", "Force Checkout…",
	} {
		if !tt.HasText(want) {
			t.Errorf("dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Smart Checkout"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("smart checkout error: %s", a.errMsg.Peek())
	}
	if a.branchLabel.Peek() != "feature" {
		t.Errorf("branch = %q, want feature", a.branchLabel.Peek())
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(data) != "keep\n" {
		t.Errorf("notes.txt = %q, untracked change lost", data)
	}
	if a.stashCount.Peek() != 0 {
		t.Errorf("stashCount = %d, want entry dropped after clean restore", a.stashCount.Peek())
	}
}

func TestSmartCheckoutCancelAndForce(t *testing.T) {
	dir := dirtyBranchRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.doCheckout("feature")
	tt.Frame()
	if !a.smartOpen.Peek() {
		t.Fatal("dialog should open for dirty README")
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.branchLabel.Peek() != "main" {
		t.Errorf("branch = %q after cancel, want main", a.branchLabel.Peek())
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "README.md")); !strings.Contains(string(data), "dirty main") {
		t.Errorf("README = %q, cancel must not touch changes", data)
	}

	// Force: second confirm names the file, then discards.
	a.doCheckout("feature")
	tt.Frame()
	if err := tt.Click("Force Checkout…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Force checkout 'feature'?") {
		t.Fatalf("force confirm missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Force Checkout"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.branchLabel.Peek() != "feature" {
		t.Errorf("branch = %q, want feature after force", a.branchLabel.Peek())
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "README.md")); strings.Contains(string(data), "dirty") {
		t.Errorf("README = %q, dirty change should be discarded", data)
	}
}

func TestSmartCheckoutConflictKeepsStashBanner(t *testing.T) {
	dir := makeBranchRepo(t)
	// README differs? makeBranchRepo: feature adds feature.txt,
	// README same. Diverge README on feature first via git, then
	// dirty it on main so smart reapply conflicts.
	runGit(t, dir, "switch", "feature")
	writeFile(t, dir, "README.md", "# feature\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "feature readme")
	runGit(t, dir, "switch", "main")
	writeFile(t, dir, "README.md", "# dirty main\n")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.doCheckout("feature")
	tt.Frame()
	if !a.smartOpen.Peek() {
		t.Fatal("dialog should open")
	}
	a.doSmartCheckout()
	waitIdle(t, tt, a)
	if a.branchLabel.Peek() != "feature" {
		t.Errorf("branch = %q, want feature", a.branchLabel.Peek())
	}
	if !strings.Contains(a.errMsg.Peek(), "stash@{0}") {
		t.Errorf("banner = %q, want kept stash named", a.errMsg.Peek())
	}
	if a.stashCount.Peek() != 1 {
		t.Errorf("stashCount = %d, want kept entry", a.stashCount.Peek())
	}
	if a.conflictCount() == 0 {
		t.Error("conflict should be visible for the merge tool")
	}
}
