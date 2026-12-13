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
	if item := m.ItemByID("git:commit"); item == nil ||
		item.Accelerator != "CmdOrCtrl+K" {
		t.Errorf("Commit accelerator = %+v, want CmdOrCtrl+K", item)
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
