package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo/ui"
)

// Two changelists, files staged in both: Commit takes only the
// active list's checked files, the other list stays staged, and
// each list keeps its own message draft across switches and
// across an app restart (persisted in .git/headlane).
func TestChangelistGroupingDraftsAndScopedCommit(t *testing.T) {
	dir := makeRepo(t) // README.md modified, notes.txt untracked
	writeFile(t, dir, "internal/git/git.go", "package git\n\nfunc Log() {}\n\nfunc More() {}\n")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if !tt.HasText("Default (active)  2 file(s)") {
		t.Fatalf("Default group header missing; texts=%q", tt.Texts())
	}

	// Create a feature list and make it active via the dialog.
	if err := tt.Click("New Changelist"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.clNewName.Set("feature")
	a.clNewActive.Set(true)
	tt.Frame()
	if err := tt.Click("Create"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.clState.Active().Name != "feature" {
		t.Fatalf("active = %q, want feature", a.clState.Active().Name)
	}
	// Existing changes stayed in Default; move git.go to feature.
	feature := a.clState.Active()
	var gitChange git.Change
	for _, c := range a.tracked.Peek() {
		if c.Path == "internal/git/git.go" {
			gitChange = c
		}
	}
	a.moveToChangelist([]git.Change{gitChange}, feature.ID)
	tt.Frame()
	if !tt.HasText("feature (active)  1 file(s)") ||
		!tt.HasText("Default  1 file(s)") {
		t.Fatalf("group headers wrong; texts=%q", tt.Texts())
	}

	// Stage both files; draft a message per list.
	for _, c := range a.tracked.Peek() {
		a.toggleStage(c)
		waitIdle(t, tt, a)
	}
	a.msg.Set("feature work")
	a.setActiveChangelist(git.DefaultChangelistID)
	tt.Frame()
	if a.msg.Peek() != "" {
		t.Fatalf("Default draft = %q, want empty", a.msg.Peek())
	}
	a.msg.Set("default work")
	a.setActiveChangelist(feature.ID)
	tt.Frame()
	if a.msg.Peek() != "feature work" {
		t.Fatalf("feature draft = %q, want restored", a.msg.Peek())
	}
	if ok, reason := a.commitState(); !ok ||
		!strings.Contains(reason, "1 checked in 'feature'") {
		t.Fatalf("commitState = %v, %q", ok, reason)
	}

	// Commit: only git.go lands; README stays staged in Default.
	a.doCommit() // "Commit" label also matches the panel title
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("commit error: %s", a.errMsg.Peek())
	}
	if len(a.tracked.Peek()) != 1 || a.tracked.Peek()[0].Path != "README.md" ||
		!a.tracked.Peek()[0].Staged() {
		t.Fatalf("after scoped commit tracked = %+v status=%q head=%q, want README staged", a.tracked.Peek(), a.opStatus.Peek(), a.commits.Peek()[0].Subject)
	}
	if a.msg.Peek() != "" {
		t.Fatalf("message not spent: %q", a.msg.Peek())
	}

	// Restart: grouping, active list and Default draft persist.
	a2 := NewApp(dir)
	if a2.clState.Active().Name != "feature" {
		t.Fatalf("after restart active = %q", a2.clState.Active().Name)
	}
	if got := a2.clState.ListOf("README.md"); got != git.DefaultChangelistID {
		t.Fatalf("README in %s after restart, want Default", got)
	}
	a2.setActiveChangelist(git.DefaultChangelistID)
	if a2.msg.Peek() != "default work" {
		t.Fatalf("Default draft after restart = %q", a2.msg.Peek())
	}
}

// Shelve from the panel, unshelve back into a chosen changelist;
// shelve silently from the row-menu path.
func TestShelveUnshelveDialogs(t *testing.T) {
	dir := makeRepo(t) // README.md modified, notes.txt untracked
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)

	if err := tt.Click("Shelve Changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Shelve Changes", "README.md", "notes.txt",
		"2 file(s) will be shelved",
	} {
		if !tt.HasText(want) {
			t.Errorf("shelve dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	a.shelveName.Set("parked")
	tt.Frame()
	// The confirm button shares its label with the opener; click
	// by key through the dialog state instead.
	a.confirmShelve()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("shelve error: %s", a.errMsg.Peek())
	}
	if len(a.tracked.Peek()) != 0 || len(a.untracked.Peek()) != 0 {
		t.Fatalf("tree not cleared: tracked=%+v untracked=%+v",
			a.tracked.Peek(), a.untracked.Peek())
	}
	if !strings.Contains(a.opStatus.Peek(), "parked") {
		t.Fatalf("status = %q", a.opStatus.Peek())
	}

	if err := tt.Click("Unshelve Changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Unshelve Changes", "parked", "Files in shelf  2",
		"Unshelve to changelist:", "Remove shelf after successful unshelve",
	} {
		if !tt.HasText(want) {
			t.Errorf("unshelve dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	a.shelfRemove.Set(true)
	a.confirmUnshelve()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("unshelve error: %s", a.errMsg.Peek())
	}
	if len(a.tracked.Peek()) != 1 || len(a.untracked.Peek()) != 1 {
		t.Fatalf("after unshelve tracked=%+v untracked=%+v",
			a.tracked.Peek(), a.untracked.Peek())
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(data) != "untracked\n" {
		t.Fatalf("notes.txt = %q", data)
	}

	// Shelve silently: no dialog, default name, tree cleared.
	a.shelveSilently(a.tracked.Peek())
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("shelve silently error: %s", a.errMsg.Peek())
	}
	if len(a.tracked.Peek()) != 0 {
		t.Fatalf("tracked remains after silent shelve: %+v", a.tracked.Peek())
	}
	a.openUnshelve()
	tt.Frame()
	if len(a.shelfList.Peek()) != 1 {
		t.Fatalf("shelves = %+v, want the silent one", a.shelfList.Peek())
	}
	// Delete it behind the confirm.
	a.deleteShelfOpen.Set(true)
	tt.Frame()
	a.doDeleteShelf()
	waitIdle(t, tt, a)
	if len(a.shelfList.Peek()) != 0 {
		t.Fatalf("shelf not deleted: %+v", a.shelfList.Peek())
	}
}
