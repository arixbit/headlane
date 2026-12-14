package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/config"
	"github.com/egoist/mygo/ui"
)

// Settings persist: save in the dialog, a fresh App reads them
// back, and the Update dialog default follows.
func TestSettingsPersistAndProtectedWarning(t *testing.T) {
	dir := makeRepo(t)
	cfg := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("HEADLANE_CONFIG", cfg)

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen.Peek() {
		t.Fatal("gear should open a menu before Settings")
	}
	if err := tt.Click("Settings…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Settings", "Update Project default", "Protected branches",
		"alice <alice@example.com>", "No remotes defined",
	} {
		if !tt.HasText(want) {
			t.Errorf("settings dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	a.settingsMethod.Set("rebase")
	a.settingsProtected.Set("main\nrelease/*\n")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen.Peek() {
		t.Fatal("settings dialog stayed open after Save")
	}
	saved, err := config.LoadFrom(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if saved.UpdateMethod != "rebase" ||
		!saved.IsProtected("main") || !saved.IsProtected("release/1.0") ||
		saved.IsProtected("feature") {
		t.Errorf("saved settings = %+v", saved)
	}

	// A fresh App picks the persisted defaults up.
	b := NewApp(dir)
	if b.updateMethod.Peek() != "rebase" {
		t.Errorf("updateMethod = %q, want persisted rebase", b.updateMethod.Peek())
	}
	if warning := b.protectedWarning("main"); !strings.Contains(warning, "protected branch") {
		t.Errorf("protectedWarning(main) = %q", warning)
	}
	if warning := b.protectedWarning("feature"); warning != "" {
		t.Errorf("protectedWarning(feature) = %q, want empty", warning)
	}

	// Corrupt settings file: defaults, no crash, app still opens.
	if err := os.WriteFile(cfg, []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewApp(dir)
	if c.updateMethod.Peek() != "merge" || len(c.settings.ProtectedBranches) != 0 {
		t.Errorf("corrupt config gave %+v, want defaults", c.settings)
	}
	if c.errMsg.Peek() != "" {
		t.Errorf("corrupt config surfaced as repo error: %s", c.errMsg.Peek())
	}
}

// Define Remote from the Push dialog's no-remote state: define,
// fetch, and the Push dialog reopens against the new remote.
func TestDefineRemoteFromPushDialog(t *testing.T) {
	bare, _ := makeRemoteRepo(t)
	dir := makeRepo(t) // no remotes
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openPush()
	tt.Frame()
	if !tt.HasText("No remotes defined for this repository.") {
		t.Fatalf("push dialog no-remote note missing; texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Remote branch"); ok || tt.HasText("Set upstream to /") {
		t.Fatal("no-remote state should offer Define Remote instead of a target field")
	}
	if err := tt.Click("Define Remote"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Define Remote") || !a.remoteOpen.Peek() {
		t.Fatalf("define remote dialog missing; texts=%q", tt.Texts())
	}
	a.remoteName.Set("origin")
	a.remoteURL.Set(bare)
	if err := tt.Click("Define"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("define remote error: %s", a.errMsg.Peek())
	}
	if !a.pushOpen.Peek() {
		t.Error("push dialog did not reopen after defining the remote")
	}
	if a.pushRemote.Peek() != "origin" {
		t.Errorf("pushRemote = %q, want origin", a.pushRemote.Peek())
	}
	// Fetched: origin/main is now a remote branch in the Log data.
	found := false
	for _, rb := range a.branchList.Peek().Remote {
		if rb.Name == "origin/main" {
			found = true
		}
	}
	if !found {
		t.Error("origin/main missing after define+fetch")
	}

	// Duplicate name: git's error verbatim in the banner.
	a.openDefineRemote(false)
	tt.Frame()
	a.remoteName.Set("origin")
	a.remoteURL.Set(bare)
	a.confirmDefineRemote()
	waitIdle(t, tt, a)
	if !strings.Contains(a.errMsg.Peek(), "already exists") {
		t.Errorf("duplicate remote error = %q, want git's verbatim", a.errMsg.Peek())
	}
}

// Delete Remote Branch from the Branches popup submenu, with the
// protected warning when the branch is protected.
func TestDeleteRemoteBranchFromPopup(t *testing.T) {
	bare, one := makeRemoteRepo(t)
	runGit(t, one, "switch", "-c", "topic")
	writeFile(t, one, "topic.txt", "topic\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "topic commit")
	runGit(t, one, "push", "origin", "topic")
	runGit(t, one, "switch", "main")

	a := NewApp(one)
	a.settings.ProtectedBranches = []string{"topic"}
	tt := ui.NewTester(a.View, 1642, 1015)
	var topic struct{ found bool }
	for _, rb := range a.branchList.Peek().Remote {
		if rb.Name == "origin/topic" {
			topic.found = true
			a.openDeleteRemote(rb)
		}
	}
	if !topic.found {
		t.Fatal("origin/topic missing from branch list")
	}
	tt.Frame()
	for _, want := range []string{
		"Delete branch 'topic' on remote 'origin'?",
		"'topic' is a protected branch",
	} {
		if !tt.HasText(want) {
			t.Errorf("delete remote confirm missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Delete on Remote"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("delete remote error: %s", a.errMsg.Peek())
	}
	if bareHead(t, bare, "refs/heads/topic") != "" {
		t.Error("topic still exists on the bare remote")
	}
	for _, rb := range a.branchList.Peek().Remote {
		if rb.Name == "origin/topic" {
			t.Error("origin/topic still listed after delete")
		}
	}
	// Local topic branch is untouched.
	foundLocal := false
	for _, b := range a.branchList.Peek().Local {
		if b.Name == "topic" {
			foundLocal = true
		}
	}
	if !foundLocal {
		t.Error("local topic branch was deleted too")
	}
}
