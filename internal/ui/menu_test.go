package mainpage

import (
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func menuLabels(m *mygo.Menu) []string {
	var labels []string
	for _, item := range m.Items() {
		labels = append(labels, item.Label)
	}
	return labels
}

func TestMenuStructureAndDisabledStates(t *testing.T) {
	ownConfig(t)
	// Welcome state: Git operations disabled, File open/clone on.
	a := NewApp("")
	m := a.Menu()
	labels := strings.Join(menuLabels(m), "|")
	for _, want := range []string{"File", "Git", "View", "Help"} {
		if !strings.Contains(labels, want) {
			t.Errorf("menu bar missing %q: %s", want, labels)
		}
	}
	if item := m.ItemByID("file:open"); item == nil || item.Disabled {
		t.Errorf("Open… should be enabled on welcome: %+v", item)
	}
	if item := m.ItemByID("git:push"); item == nil || !item.Disabled {
		t.Errorf("Push… should be disabled with no repo: %+v", item)
	}
	if item := m.ItemByID("file:close-window"); item == nil || item.Accelerator != "" || item.Role == mygo.RoleClose {
		t.Fatal("native Close Window must not claim the editor tab shortcut")
	}
	if item := m.ItemByID("git:commit"); item == nil ||
		item.Accelerator != "" {
		t.Errorf("Commit dialog must not intercept the panel shortcut: %+v", item)
	}
	if item := m.ItemByID("git:ops"); item == nil ||
		item.Accelerator != "Alt+`" {
		t.Errorf("Ops popup accelerator = %+v, want Alt+`", item)
	}

	// Open repo: operations enable; Commit and Push follows the
	// commit guards (nothing staged/message yet in makeRepo's
	// state: README modified unstaged, message empty).
	b := NewApp(makeRepo(t))
	m = b.Menu()
	if item := m.ItemByID("git:push"); item.Disabled {
		t.Error("Push… disabled with repo open")
	}
	if item := m.ItemByID("git:commit-push"); !item.Disabled {
		t.Error("Commit and Push… enabled without staged files/message")
	}
	if item := m.ItemByID("recent:" + b.repo.Root); item == nil {
		t.Error("Open Recent lacks the open project")
	}
}

func TestMenuDispatchOpensDialogs(t *testing.T) {
	ownConfig(t)
	a := NewApp(makeRepo(t))
	m := a.Menu()
	click := func(id string) {
		t.Helper()
		item := m.ItemByID(id)
		if item == nil || item.Click == nil {
			t.Fatalf("menu item %s missing or unwired", id)
		}
		item.Click(item, nil)
	}
	click("git:push")
	if !a.pushOpen.Peek() {
		t.Fatal("Git > Push… did not open the Push dialog")
	}
	a.pushOpen.Set(false)
	click("file:clone")
	if !a.cloneOpen.Peek() {
		t.Fatal("File > Clone… did not open the Clone dialog")
	}
	a.cloneOpen.Set(false)
	click("help:shortcuts")
	if !a.shortcutsOpen.Peek() {
		t.Fatal("Help > Keyboard Shortcuts… did not open")
	}
}

func TestShortcutsHelpAndOpsPopupRender(t *testing.T) {
	ownConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.shortcutsOpen.Set(true)
	tt.Frame()
	for _, want := range []string{
		"Keyboard Shortcuts", "Commit and Push…", a.effectiveBinding("push").display(),
		"Git Operations Popup…",
	} {
		if !tt.HasText(want) {
			t.Errorf("shortcuts help missing %q; texts=%q", want, tt.Texts())
		}
	}
	a.shortcutsOpen.Set(false)
	a.opsOpen.Set(true)
	tt.Frame()
	if !tt.HasText("Git Operations") {
		t.Fatalf("ops popup missing; texts=%q", tt.Texts())
	}
}

func TestCommitShortcutFocusesMessage(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1440, 900)
	tt.Frame()
	a.toggleLeftTool("commit")
	a.showLeftTool("project")
	tt.Frame()
	for range 2 {
		tt.KeyPress(ui.Cmd, ui.KeyK)
		tt.Frame()
		tt.Frame()
		if a.commitOpen.Peek() || a.leftTool.Peek() != "both" || !tt.Focused("Commit message") {
			t.Fatal("Cmd+K must focus Commit without hiding Project or opening a dialog")
		}
	}
}

// The menu dialog shares the panel state.
func TestCommitDialogCommits(t *testing.T) {
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openCommitDialog()
	tt.Frame()
	if !a.commitOpen.Peek() {
		t.Fatal("commit dialog did not open")
	}
	if !tt.HasText("Commit Changes") {
		t.Fatalf("dialog title missing; texts=%q", tt.Texts())
	}
	// Cancel closes without committing.
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.commitOpen.Peek() {
		t.Fatal("dialog still open after Cancel")
	}
	// Reopen, include README.md, write message, commit from dialog.
	a.openCommitDialog()
	tt.Frame()
	if err := tt.Click("Include README.md in commit"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	a.msg.Set("dialog commit")
	tt.Frame()
	if err := tt.Click("Commit"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.commitOpen.Peek() {
		t.Error("dialog still open after Commit")
	}
	if a.errMsg.Peek() != "" {
		t.Fatalf("commit error: %s", a.errMsg.Peek())
	}
	found := false
	for _, c := range a.commits.Peek() {
		if c.Subject == "dialog commit" {
			found = true
		}
	}
	if !found {
		t.Errorf("dialog commit not in log; commits=%v", a.commits.Peek())
	}
}
