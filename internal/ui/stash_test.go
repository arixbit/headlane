package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestStashDialogCreatesAndUnstashPops(t *testing.T) {
	dir := makeRepo(t) // README.md modified, notes.txt untracked
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)

	if err := tt.Click("Stash Changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Stash Changes", "On branch main", "Keep index",
		"Include untracked files", "1 tracked change(s), 1 untracked file(s) (untracked stay)",
	} {
		if !tt.HasText(want) {
			t.Errorf("stash dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	a.stashMsg.Set("wip readme")
	tt.Frame()
	if err := tt.Click("Create Stash"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stash error: %s", a.errMsg.Peek())
	}
	if len(a.tracked.Peek()) != 0 {
		t.Errorf("tracked changes remain after stash: %+v", a.tracked.Peek())
	}
	if len(a.untracked.Peek()) != 1 {
		t.Errorf("untracked should stay by default: %+v", a.untracked.Peek())
	}
	if a.stashCount.Peek() != 1 || !tt.HasText("1 stash(es)") {
		t.Errorf("stash count = %d, want 1 in status bar", a.stashCount.Peek())
	}
	// Clean tracked tree: Stash is disabled with its reason.
	if ok, reason := a.stashState(); ok || !strings.Contains(reason, "untracked") {
		t.Errorf("stashState after stash = %v, %q", ok, reason)
	}

	// Unstash: list, files preview, pop.
	if err := tt.Click("Unstash Changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Unstash Changes", "stash@{0}", "wip readme", "main",
		"Files in stash@{0}  1", "README.md", "Pop stash",
		"Reinstate index", "As new branch:", "Apply Stash",
	} {
		if !tt.HasText(want) {
			t.Errorf("unstash dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Pop stash"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.stashPop.Peek() {
		t.Fatal("Pop stash checkbox did not toggle")
	}
	if err := tt.Click("Pop Stash"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("pop error: %s", a.errMsg.Peek())
	}
	if len(a.tracked.Peek()) != 1 || a.stashCount.Peek() != 0 {
		t.Errorf("after pop tracked=%+v stashCount=%d",
			a.tracked.Peek(), a.stashCount.Peek())
	}
}

func TestUnstashDropClearAndBranch(t *testing.T) {
	dir := makeRepo(t)
	runGit(t, dir, "stash", "push", "-m", "first stash")
	writeFile(t, dir, "README.md", "# demo\n\nagain\n")
	runGit(t, dir, "stash", "push", "-m", "second stash")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if a.stashCount.Peek() != 2 {
		t.Fatalf("stashCount = %d, want 2", a.stashCount.Peek())
	}
	if err := tt.Click("Unstash Changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("second stash") || !tt.HasText("first stash") {
		t.Fatalf("stash list incomplete; texts=%q", tt.Texts())
	}
	// Drop asks first; Cancel keeps it.
	if err := tt.Click("Drop stash"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Drop stash@{0}?") {
		t.Fatalf("drop confirm missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.stashList.Peek()) != 2 {
		t.Fatal("cancel dropped a stash")
	}
	if err := tt.Click("Drop stash"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Drop"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if len(a.stashList.Peek()) != 1 || a.stashList.Peek()[0].Message != "first stash" {
		t.Fatalf("after drop list = %+v", a.stashList.Peek())
	}
	if !a.unstashOpen.Peek() {
		t.Error("dialog should stay open after drop")
	}
	// Branch from the remaining stash.
	a.stashBranchName.Set("stash-topic")
	tt.Frame()
	if err := tt.Click("Create Branch"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("branch from stash error: %s", a.errMsg.Peek())
	}
	if a.branchLabel.Peek() != "stash-topic" {
		t.Errorf("branchLabel = %q, want stash-topic", a.branchLabel.Peek())
	}
	if a.stashCount.Peek() != 0 {
		t.Errorf("stashCount = %d, want 0 after branch", a.stashCount.Peek())
	}
	if len(a.tracked.Peek()) != 1 {
		t.Errorf("stashed change should be back: %+v", a.tracked.Peek())
	}
}

func TestUnstashClearAndEmpty(t *testing.T) {
	dir := makeRepo(t)
	runGit(t, dir, "stash", "push", "-m", "only stash")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Unstash Changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Clear stashes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Clear all 1 stash(es)?") {
		t.Fatalf("clear confirm missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Clear"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if len(a.stashList.Peek()) != 0 || !tt.HasText("No stashes") {
		t.Errorf("after clear list=%+v texts=%q", a.stashList.Peek(), tt.Texts())
	}
}

func TestPopConflictBannerSaysStashKept(t *testing.T) {
	dir := makeRepo(t)
	runGit(t, dir, "stash", "push", "-m", "conflicty")
	writeFile(t, dir, "README.md", "# demo\n\ncommitted meanwhile\n")
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "move on")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Unstash Changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.stashPop.Set(true)
	tt.Frame()
	if err := tt.Click("Pop Stash"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if !strings.Contains(a.errMsg.Peek(), "was kept") {
		t.Fatalf("banner should say stash kept: %q", a.errMsg.Peek())
	}
	if a.stashCount.Peek() != 1 {
		t.Errorf("conflicting pop lost the stash, count=%d", a.stashCount.Peek())
	}
	if a.conflictCount() == 0 {
		t.Error("conflict should be visible in Changes")
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
}
