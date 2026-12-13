package mainpage

import (
	"runtime"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/config"
	"github.com/egoist/mygo/ui"
)

func TestParseBinding(t *testing.T) {
	b, err := parseBinding("cmd+shift+k")
	if err != nil || b.mods != ui.Cmd|ui.Shift || b.key != ui.KeyK {
		t.Errorf("cmd+shift+k = %+v, %v", b, err)
	}
	if b.accelerator() != "CmdOrCtrl+Shift+K" {
		t.Errorf("accelerator = %q", b.accelerator())
	}
	b, err = parseBinding("alt+`")
	if err != nil || b.key != ui.KeyBackquote || b.accelerator() != "Alt+`" {
		t.Errorf("alt+backquote = %+v, %v, %q", b, err, b.accelerator())
	}
	if b, err = parseBinding("f7"); err != nil || b.mods != 0 || b.key != ui.KeyF7 {
		t.Errorf("f7 = %+v, %v (Next Change default must stay F7)", b, err)
	}
	if b, err = parseBinding("none"); err != nil || !b.none || b.accelerator() != "" {
		t.Errorf("none = %+v, %v", b, err)
	}
	for _, bad := range []string{"", "hyper+k", "cmd+nosuchkey", "cmd+cmd+k", "cmd+"} {
		if _, err := parseBinding(bad); err == nil {
			t.Errorf("parseBinding(%q) accepted", bad)
		}
	}
	// cmd is CmdOrCtrl: on non-mac it IS Ctrl, so the two
	// spellings collide; on macOS they are different keys.
	cmdK, _ := parseBinding("cmd+k")
	ctrlK, _ := parseBinding("ctrl+k")
	if runtime.GOOS == "darwin" && cmdK.mods == ctrlK.mods {
		t.Error("darwin: cmd and ctrl must differ")
	}
	if runtime.GOOS != "darwin" && cmdK.mods != ctrlK.mods {
		t.Error("non-darwin: cmd must resolve to Ctrl")
	}
}

func TestResolveKeymapConflictsAndSwap(t *testing.T) {
	// Duplicate of another action's default: keep default, report.
	effective, problems := resolveKeymap(map[string]string{
		"commit": "cmd+t", // update's default
	})
	if effective["commit"].text != "cmd+k" {
		t.Errorf("conflicting commit = %q, want default cmd+k", effective["commit"].text)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "already") {
		t.Errorf("problems = %v", problems)
	}
	// Two overrides colliding with each other: first (action
	// order) wins, second keeps its default.
	effective, problems = resolveKeymap(map[string]string{
		"commit": "cmd+shift+j", "push": "cmd+shift+j",
	})
	if effective["commit"].text != "cmd+shift+j" ||
		effective["push"].text != "cmd+shift+k" || len(problems) != 1 {
		t.Errorf("colliding overrides: %q %q problems=%v",
			effective["commit"].text, effective["push"].text, problems)
	}
	// Swapping two defaults is allowed.
	effective, problems = resolveKeymap(map[string]string{
		"commit": "cmd+t", "update": "cmd+k",
	})
	if len(problems) != 0 || effective["commit"].text != "cmd+t" ||
		effective["update"].text != "cmd+k" {
		t.Errorf("swap: %q %q problems=%v",
			effective["commit"].text, effective["update"].text, problems)
	}
	// Unbind + unknown action + unparseable.
	effective, problems = resolveKeymap(map[string]string{
		"search": "none", "future-action": "cmd+j", "push": "bogus+",
	})
	if !effective["search"].none {
		t.Error("search not unbound")
	}
	if effective["push"].text != "cmd+shift+k" || len(problems) != 1 {
		t.Errorf("unparseable push: %q problems=%v", effective["push"].text, problems)
	}
	if _, ok := effective["future-action"]; ok {
		t.Error("unknown action resolved")
	}
}

func TestThemeAndAccentLabels(t *testing.T) {
	for value, label := range map[string]string{
		"": themeDefaultLabel, config.ThemeDark: themeDarkLabel,
		config.ThemeLight: themeLightLabel, config.ThemeSystem: themeSystemLabel,
	} {
		if themeLabel(value) != label || themeValue(label) != value {
			t.Errorf("theme %q <-> %q broken", value, label)
		}
	}
	if accentValue(accentLabel("#cf4a32")) != "#cf4a32" {
		t.Error("preset accent round trip broken")
	}
	if accentLabel("#123456") != "Custom #123456" ||
		accentValue("Custom #123456") != "#123456" {
		t.Error("custom accent round trip broken")
	}
	light := themed(ui.LightTheme(), "#cf4a32")
	if light.Dark {
		t.Error("light theme mangled")
	}
	if light.Accent == ui.LightTheme().Accent {
		t.Error("accent override did not reach Accent")
	}
	if light.Selection == ui.LightTheme().Selection {
		t.Error("accent override did not reach Selection")
	}
	dark := themed(ui.DarkTheme(), "")
	if dark.Accent != ui.DarkTheme().Accent {
		t.Error("empty accent changed the theme accent")
	}
}

// Settings save persists theme/accent/keymap/auto-fetch/git
// path, applies without restart (keymapRev bump = shortcut
// re-registration), and a keymap conflict keeps the dialog open
// with the reason instead of saving.
func TestDeepen3SettingsSaveAndConflict(t *testing.T) {
	cfg := ownConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openSettings()
	tt.Frame()
	for _, want := range []string{"Appearance", "Theme", "Keyboard shortcuts"} {
		if !tt.HasText(want) {
			t.Errorf("settings dialog missing %q", want)
		}
	}
	a.settingsTheme.Set(themeSystemLabel)
	a.settingsAccent.Set(accentLabel("#0d9488"))
	a.settingsAutoFetch.Set("15")
	a.settingsGitPath.Set("/usr/local/bin/git")
	a.settingsKeymap["commit"].Set("cmd+shift+j")
	rev := a.keymapRev.Peek()
	a.confirmSettings()
	if a.settingsOpen.Peek() {
		t.Fatalf("dialog stayed open: note=%q err=%q",
			a.settingsKeymapNote.Peek(), a.errMsg.Peek())
	}
	if a.keymapRev.Peek() == rev {
		t.Error("keymapRev not bumped on save")
	}
	saved, err := config.LoadFrom(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Theme != config.ThemeSystem || saved.Accent != "#0d9488" ||
		saved.AutoFetchMinutes != 15 || saved.GitPath != "/usr/local/bin/git" ||
		saved.Keymap["commit"] != "cmd+shift+j" || len(saved.Keymap) != 1 {
		t.Errorf("saved = %+v", saved)
	}
	if got := a.effectiveBinding("commit").text; got != "cmd+shift+j" {
		t.Errorf("effective commit binding = %q", got)
	}

	// Conflict: push onto commit's new binding. Dialog stays
	// open, note names it, file unchanged.
	a.openSettings()
	a.settingsKeymap["push"].Set("cmd+shift+j")
	a.confirmSettings()
	if !a.settingsOpen.Peek() {
		t.Fatal("conflicting keymap saved and closed the dialog")
	}
	if !strings.Contains(a.settingsKeymapNote.Peek(), "already") {
		t.Errorf("conflict note = %q", a.settingsKeymapNote.Peek())
	}
	saved, _ = config.LoadFrom(cfg)
	if saved.Keymap["push"] != "" {
		t.Errorf("conflicting binding persisted: %v", saved.Keymap)
	}
	// Bad auto-fetch likewise refuses.
	a.settingsKeymap["push"].Set("cmd+shift+k")
	a.settingsAutoFetch.Set("soon")
	a.confirmSettings()
	if !a.settingsOpen.Peek() ||
		!strings.Contains(a.settingsKeymapNote.Peek(), "Auto-fetch") {
		t.Errorf("bad auto-fetch accepted: open=%v note=%q",
			a.settingsOpen.Peek(), a.settingsKeymapNote.Peek())
	}
}

// Auto-fetch tick: no repo / busy ticks are skipped; an idle
// open repo fetches (here: no remote, so git's error surfaces —
// the point is the tick reached the fetch, merge never runs).
func TestAutoFetchTickGuards(t *testing.T) {
	ownConfig(t)
	a := NewApp("")
	a.autoFetchTick() // no repo: must not panic or set busy
	if a.busy.Peek() {
		t.Fatal("tick with no repo set busy")
	}
	b := NewApp(makeRepo(t))
	b.busy.Set(true)
	b.autoFetchTick()
	if b.opStatus.Peek() != "" {
		t.Errorf("busy tick ran: status %q", b.opStatus.Peek())
	}
	b.busy.Set(false)
	b.autoFetchTick() // synchronous headless (post nil): fetch runs
	if b.errMsg.Peek() == "" && b.opStatus.Peek() != "Auto-fetched" {
		t.Errorf("idle tick did nothing: status=%q err=%q",
			b.opStatus.Peek(), b.errMsg.Peek())
	}
	// restartAutoFetch headless (no post) starts no goroutine.
	b.settings.AutoFetchMinutes = 5
	b.restartAutoFetch()
	if b.autoFetchStop != nil {
		t.Error("headless restartAutoFetch started a ticker")
	}
}

// Alt+Down/Up (parent/child bindings) reorder the selected
// interactive-rebase row while the dialog is open.
func TestRebaseKeyboardReorder(t *testing.T) {
	ownConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	// Open interactive rebase from the oldest commit.
	commits := a.commits.Peek()
	if len(commits) < 2 {
		t.Fatalf("commits = %d", len(commits))
	}
	a.openInteractiveRebase(commits[len(commits)-1], false)
	if !a.rebaseOpen.Peek() {
		t.Fatalf("rebase dialog did not open: %q", a.errMsg.Peek())
	}
	rows := a.rebaseRows.Peek()
	if len(rows) < 2 {
		t.Fatalf("rebase rows = %d", len(rows))
	}
	first := rows[0].commit.Hash
	a.selectRebaseRow(first)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyDown)
	tt.Frame()
	rows = a.rebaseRows.Peek()
	if rows[1].commit.Hash != first || a.rebaseSel.Peek() != first {
		t.Errorf("Alt+Down did not move selected row down: order=%v sel=%q",
			[]string{rows[0].commit.Short, rows[1].commit.Short}, a.rebaseSel.Peek())
	}
	tt.Key(ui.Alt, ui.KeyUp)
	tt.Frame()
	if a.rebaseRows.Peek()[0].commit.Hash != first {
		t.Error("Alt+Up did not move the row back up")
	}
}
