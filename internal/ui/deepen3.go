package mainpage

import (
	"fmt"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/arixbit/headlane/internal/config"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Deepen batch 3, UI/config half: theme (dark/light/system) +
// accent, keymap customisation, auto-fetch, and the Settings
// surface for them (plus the persisted git path).
//
// Theme: MyGo beta.11 has ui.LightTheme/DarkTheme and, better,
// Context.SetThemes(light, dark) which follows the OS
// appearance — so "system" is real, not a dark fallback. The
// accent override recolours Accent/Hover/Pressed/Selection/
// Focus from one hex value. Applying on Save works because
// SetTheme/SetThemes retint the live window; the context is
// captured in View (ui.Current panics outside a window, and
// headless tests confirm settings without one).
//
// Keymap: bindings are stored as "cmd+shift+k" text
// (config.NormalizeBinding canonicalises; "cmd" is CmdOrCtrl —
// ⌘ on macOS, Ctrl elsewhere, matching the IntelliJ macOS
// keymap; "ctrl" is the literal Ctrl key, "super" the
// Command/Windows key). registerShortcuts runs inside a Watch
// on keymapRev, so saving a new keymap replaces the window's
// shortcuts without a restart (Watch disposes what the previous
// apply made, which is exactly the old Shortcut set). A
// duplicate or unparseable binding keeps the action's default
// and is surfaced in the Settings dialog, which stays open
// until it is fixed — silently dropping a user's binding would
// be worse than refusing the save.
//
// Auto-fetch: a ticker that only fetches (remote-tracking refs)
// while a repository is open and nothing else is running; it
// never merges, updates, or touches the working tree.

// --- theme ----------------------------------------------------

const (
	themeDefaultLabel = "Default (Dark)"
	themeDarkLabel    = "Dark"
	themeLightLabel   = "Light"
	themeSystemLabel  = "System"
)

var themeOptions = []string{
	themeDefaultLabel, themeDarkLabel, themeLightLabel, themeSystemLabel,
}

func themeLabel(theme string) string {
	switch theme {
	case config.ThemeDark:
		return themeDarkLabel
	case config.ThemeLight:
		return themeLightLabel
	case config.ThemeSystem:
		return themeSystemLabel
	default:
		return themeDefaultLabel
	}
}

func themeValue(label string) string {
	switch label {
	case themeDarkLabel:
		return config.ThemeDark
	case themeLightLabel:
		return config.ThemeLight
	case themeSystemLabel:
		return config.ThemeSystem
	default:
		return ""
	}
}

// accentPresets are the Settings accent choices; "" is the
// theme's own accent. A hand-edited custom hex in settings.json
// shows as an extra "Custom #rrggbb" option so saving Settings
// never silently resets it.
var accentPresets = []struct{ label, hex string }{
	{"Theme default", ""},
	{"Blue #2563eb", "#2563eb"},
	{"Headlane red #cf4a32", "#cf4a32"},
	{"Green #16a34a", "#16a34a"},
	{"Teal #0d9488", "#0d9488"},
	{"Purple #7c3aed", "#7c3aed"},
	{"Orange #ea580c", "#ea580c"},
}

func accentLabel(hex string) string {
	for _, p := range accentPresets {
		if p.hex == hex {
			return p.label
		}
	}
	return "Custom " + hex
}

func accentValue(label string) string {
	for _, p := range accentPresets {
		if p.label == label {
			return p.hex
		}
	}
	if strings.HasPrefix(label, "Custom ") {
		return config.NormalizeAccent(strings.TrimPrefix(label, "Custom "))
	}
	return ""
}

func (a *App) accentOptions() []string {
	options := make([]string, 0, len(accentPresets)+1)
	for _, p := range accentPresets {
		options = append(options, p.label)
	}
	if hex := a.settings.Accent; hex != "" &&
		accentValue(accentLabel(hex)) == hex &&
		strings.HasPrefix(accentLabel(hex), "Custom ") {
		options = append(options, accentLabel(hex))
	}
	return options
}

// themed returns base with the accent override applied (a copy;
// the MyGo theme constructors already return fresh values, but
// copying keeps this safe for any base).
func themed(base *ui.Theme, accent string) *ui.Theme {
	t := *base
	if hex := config.NormalizeAccent(accent); hex != "" {
		c := s.Hex(hex)
		t.Accent = c
		if t.Dark {
			t.AccentHover = c.Mix(s.Hex("#ffffff"), 0.18)
			t.AccentPressed = c.Mix(s.Hex("#000000"), 0.18)
		} else {
			t.AccentHover = c.Mix(s.Hex("#000000"), 0.12)
			t.AccentPressed = c.Mix(s.Hex("#000000"), 0.24)
		}
		t.Selection = c.Alpha(0.35)
		t.Focus = c.Alpha(0.6)
	}
	return &t
}

// applyTheme pushes the persisted theme/accent into the live
// window. No-op before View captured the context (headless).
func (a *App) applyTheme() {
	if a.uiCtx == nil {
		return
	}
	switch a.settings.Theme {
	case config.ThemeLight:
		a.uiCtx.SetTheme(themed(ui.LightTheme(), a.settings.Accent))
	case config.ThemeSystem:
		// SetThemes follows the OS appearance with these two.
		a.uiCtx.SetThemes(
			themed(ui.LightTheme(), a.settings.Accent),
			themed(ui.DarkTheme(), a.settings.Accent))
	default: // "" and dark: the historical default
		a.uiCtx.SetTheme(themed(ui.DarkTheme(), a.settings.Accent))
	}
}

// --- keymap ---------------------------------------------------

// keyAction is one customisable shortcut: stable id (the
// settings.json key), Settings label, IntelliJ default binding.
type keyAction struct {
	id, label, def string
}

func keymapActions() []keyAction {
	settings := "cmd+alt+s"
	if runtime.GOOS == "darwin" {
		settings = "cmd+,"
	}
	return []keyAction{
		{"commit", "Focus Commit Message", "cmd+k"},
		{"commit-push", "Commit and Push…", "cmd+alt+k"},
		{"update", "Update Project…", "cmd+t"},
		{"push", "Push…", "cmd+shift+k"},
		{"rollback", "Rollback…", "cmd+alt+z"},
		{"gitops", "Git Operations Popup…", "alt+`"},
		{"search", "Search Commits", "cmd+f"},
		{"log", "Show Log", "alt+9"},
		{"commitpanel", "Show Commit Window", "alt+0"},
		{"projectpanel", "Show Project Window", "alt+1"},
		{"diff", "Show Diff", "cmd+d"},
		{"close-tab", "Close Editor Tab", "cmd+w"},
		{"next-tab", "Next Editor Tab", "cmd+alt+right"},
		{"prev-tab", "Previous Editor Tab", "cmd+alt+left"},
		{"save", "Save", "cmd+s"},
		{"open", "Open…", "cmd+o"},
		{"settings", "Settings…", settings},
		{"next-change", "Next Change (diff)", "f7"},
		{"prev-change", "Previous Change (diff)", "shift+f7"},
		{"parent", "Go to Parent Commit / move rebase step up", "alt+up"},
		{"child", "Go to Child Commit / move rebase step down", "alt+down"},
		{"cl-next", "Move Changes to Next Changelist", "alt+shift+down"},
		{"cl-prev", "Move Changes to Previous Changelist", "alt+shift+up"},
		{"new-window", "New Window", "cmd+shift+n"},
	}
}

// binding is a parsed shortcut. none is an explicit unbind.
type binding struct {
	mods ui.Modifiers
	key  ui.Key
	none bool
	text string // canonical config form
}

var keyByName = func() map[string]ui.Key {
	m := map[string]ui.Key{
		"enter": ui.KeyEnter, "return": ui.KeyEnter,
		"escape": ui.KeyEscape, "esc": ui.KeyEscape,
		"backspace": ui.KeyBackspace, "tab": ui.KeyTab,
		"space": ui.KeySpace, "delete": ui.KeyDelete,
		"insert": ui.KeyInsert, "home": ui.KeyHome, "end": ui.KeyEnd,
		"pageup": ui.KeyPageUp, "pagedown": ui.KeyPageDown,
		"left": ui.KeyLeft, "right": ui.KeyRight,
		"up": ui.KeyUp, "down": ui.KeyDown,
		"-": ui.KeyMinus, "minus": ui.KeyMinus,
		"=": ui.KeyEqual, "equal": ui.KeyEqual,
		",": ui.KeyComma, "comma": ui.KeyComma,
		".": ui.KeyPeriod, "period": ui.KeyPeriod,
		"/": ui.KeySlash, "slash": ui.KeySlash,
		";": ui.KeySemicolon, "semicolon": ui.KeySemicolon,
		"'": ui.KeyQuote, "quote": ui.KeyQuote,
		"[": ui.KeyBracketLeft, "bracketleft": ui.KeyBracketLeft,
		"]": ui.KeyBracketRight, "bracketright": ui.KeyBracketRight,
		`\`: ui.KeyBackslash, "backslash": ui.KeyBackslash,
		"`": ui.KeyBackquote, "backquote": ui.KeyBackquote,
	}
	for i := 0; i < 26; i++ {
		m[string(rune('a'+i))] = ui.KeyA + ui.Key(i)
	}
	for i := 0; i < 10; i++ {
		m[strconv.Itoa(i)] = ui.Key0 + ui.Key(i)
	}
	for i := 1; i <= 12; i++ {
		m["f"+strconv.Itoa(i)] = ui.KeyF1 + ui.Key(i-1)
	}
	return m
}()

// parseBinding parses config-form binding text. "cmd" resolves
// to ui.Cmd (⌘/Ctrl per platform), so on Linux/Windows cmd+k
// and ctrl+k are the same binding and conflict detection sees
// that; on macOS they are distinct keys.
func parseBinding(text string) (binding, error) {
	canonical := config.NormalizeBinding(text)
	if canonical == "" {
		return binding{}, fmt.Errorf("not a binding: %q", text)
	}
	if canonical == "none" {
		return binding{none: true, text: "none"}, nil
	}
	parts := strings.Split(canonical, "+")
	key, ok := keyByName[parts[len(parts)-1]]
	if !ok {
		return binding{}, fmt.Errorf("unknown key %q in %q", parts[len(parts)-1], text)
	}
	var mods ui.Modifiers
	for _, part := range parts[:len(parts)-1] {
		switch part {
		case "cmd":
			mods |= ui.Cmd
		case "ctrl":
			mods |= ui.Ctrl
		case "alt":
			mods |= ui.Alt
		case "shift":
			mods |= ui.Shift
		case "super":
			mods |= ui.Super
		}
	}
	return binding{mods: mods, key: key, text: canonical}, nil
}

// resolveKeymap computes every action's effective binding from
// the defaults plus overrides. An override that does not parse,
// or that collides with another action's effective binding,
// keeps that action's default and is reported in problems
// (action label + reason) — the Settings dialog surfaces them
// and refuses to save until fixed. Swapping two actions'
// bindings works: overridden actions vacate their defaults
// before collisions are checked. Unknown action ids are
// ignored (config keeps them for forward compatibility).
func resolveKeymap(overrides map[string]string) (map[string]binding, []string) {
	actions := keymapActions()
	effective := make(map[string]binding, len(actions))
	labels := make(map[string]string, len(actions))
	for _, act := range actions {
		labels[act.id] = act.label
		def, err := parseBinding(act.def)
		if err != nil {
			panic("headlane: bad default binding " + act.def)
		}
		effective[act.id] = def
	}
	type pending struct {
		act keyAction
		b   binding
	}
	var pend []pending
	var problems []string
	overridden := map[string]bool{}
	for _, act := range actions {
		text, ok := overrides[act.id]
		if !ok || strings.TrimSpace(text) == "" {
			continue
		}
		b, err := parseBinding(text)
		if err != nil {
			problems = append(problems,
				fmt.Sprintf("%s: %v — keeping %s", act.label, err, act.def))
			continue
		}
		pend = append(pend, pending{act, b})
		overridden[act.id] = true
	}
	// Occupied = defaults of actions nobody overrode.
	occupied := map[binding]string{} // binding minus text
	keyOf := func(b binding) binding { return binding{mods: b.mods, key: b.key} }
	for _, act := range actions {
		if !overridden[act.id] {
			occupied[keyOf(effective[act.id])] = act.id
		}
	}
	for _, p := range pend {
		if p.b.none {
			effective[p.act.id] = p.b
			continue
		}
		if other, clash := occupied[keyOf(p.b)]; clash {
			problems = append(problems, fmt.Sprintf(
				"%s: %s is already %s — keeping %s",
				p.act.label, p.b.text, labels[other], p.act.def))
			continue
		}
		occupied[keyOf(p.b)] = p.act.id
		effective[p.act.id] = p.b
	}
	sort.Strings(problems)
	return effective, problems
}

// effectiveBinding is one action's current binding, for menu
// accelerators and the shortcuts help.
func (a *App) effectiveBinding(action string) binding {
	effective, _ := resolveKeymap(a.settings.Keymap)
	return effective[action]
}

// accelerator renders a binding as a native-menu accelerator
// ("CmdOrCtrl+Shift+K"), "" when unbound.
func (b binding) accelerator() string {
	if b.none || b.key == ui.KeyUnknown {
		return ""
	}
	parts := strings.Split(b.text, "+")
	for i, part := range parts[:len(parts)-1] {
		switch part {
		case "cmd":
			parts[i] = "CmdOrCtrl"
		case "ctrl":
			parts[i] = "Ctrl"
		case "alt":
			parts[i] = "Alt"
		case "shift":
			parts[i] = "Shift"
		case "super":
			parts[i] = "Super"
		}
	}
	key := parts[len(parts)-1]
	// Punctuation stays literal ("Alt+`", "CmdOrCtrl+,") — the
	// spellings the menu accelerators have always used.
	if len(key) > 1 || (key >= "a" && key <= "z") {
		key = strings.ToUpper(key[:1]) + key[1:]
	}
	parts[len(parts)-1] = key
	return strings.Join(parts, "+")
}

// display renders a binding for humans: ⌘ on macOS for cmd,
// Ctrl elsewhere (the IntelliJ documentation convention).
func (b binding) display() string {
	if b.none {
		return "(unbound)"
	}
	parts := strings.Split(b.text, "+")
	for i, part := range parts {
		switch part {
		case "cmd":
			if runtime.GOOS == "darwin" {
				parts[i] = "⌘"
			} else {
				parts[i] = "Ctrl"
			}
		case "ctrl":
			parts[i] = "Ctrl"
		case "alt":
			parts[i] = "Alt"
		case "shift":
			parts[i] = "Shift"
		case "super":
			parts[i] = "Super"
		default:
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, "+")
}

// --- Settings surface -----------------------------------------

// writeDeepen3Signals loads theme/accent/keymap/auto-fetch/git
// path into the Settings dialog controls.
func (a *App) writeDeepen3Signals() {
	a.settingsTheme.Set(themeLabel(a.settings.Theme))
	a.settingsAccent.Set(accentLabel(a.settings.Accent))
	a.settingsAutoFetch.Set(strconv.Itoa(a.settings.AutoFetchMinutes))
	a.settingsGitPath.Set(a.settings.GitPath)
	a.settingsKeymapNote.Set("")
	for _, act := range keymapActions() {
		text := act.def
		if override, ok := a.settings.Keymap[act.id]; ok {
			text = override
		}
		if sig := a.settingsKeymap[act.id]; sig != nil {
			sig.Set(text)
		}
	}
}

// deepen3Draft is the validated Settings-dialog state.
type deepen3Draft struct {
	theme, accent, gitPath string
	keymap                 map[string]string
	autoFetch              int
}

// validateDeepen3 reads the dialog controls without mutating
// settings; problems keep the dialog open (see file comment).
func (a *App) validateDeepen3() (deepen3Draft, []string) {
	var problems []string
	draft := deepen3Draft{
		theme:   themeValue(a.settingsTheme.Peek()),
		accent:  accentValue(a.settingsAccent.Peek()),
		gitPath: strings.TrimSpace(a.settingsGitPath.Peek()),
	}
	if strings.ContainsAny(draft.gitPath, "\n\r") {
		problems = append(problems, "Git executable path must be one line.")
	}
	minutes, err := strconv.Atoi(strings.TrimSpace(a.settingsAutoFetch.Peek()))
	if err != nil || minutes < 0 {
		problems = append(problems,
			"Auto-fetch minutes must be a whole number (0 = off).")
	} else {
		draft.autoFetch = minutes // Normalized clamps the top end
	}
	overrides := map[string]string{}
	for _, act := range keymapActions() {
		sig := a.settingsKeymap[act.id]
		if sig == nil {
			continue
		}
		text := config.NormalizeBinding(sig.Peek())
		if strings.TrimSpace(sig.Peek()) == "" {
			text = act.def // blank field = back to the default
		}
		if text != act.def {
			// Keep the raw text when it does not canonicalise,
			// so resolveKeymap reports it instead of dropping it.
			if text == "" {
				text = strings.TrimSpace(sig.Peek())
			}
			overrides[act.id] = text
		}
	}
	// Preserve unknown-action overrides from the file.
	for id, text := range a.settings.Keymap {
		if _, known := a.settingsKeymap[id]; !known {
			overrides[id] = text
		}
	}
	if _, keyProblems := resolveKeymap(overrides); len(keyProblems) > 0 {
		problems = append(problems, keyProblems...)
	}
	if len(overrides) > 0 {
		draft.keymap = overrides
	}
	return draft, problems
}

func (a *App) applyDeepen3(draft deepen3Draft) {
	a.settings.Theme = draft.theme
	a.settings.Accent = draft.accent
	a.settings.GitPath = draft.gitPath
	a.settings.Keymap = draft.keymap
	a.settings.AutoFetchMinutes = draft.autoFetch
}

// deepen3SettingsSection is the Settings dialog's theme /
// keymap / auto-fetch block (settings.go hosts it).
func (a *App) deepen3SettingsSection() {
	ui.Text(a.lt("Appearance")).Style(s.FontSize(12), s.FontWeight(s.Bold))
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(a.lt("Theme")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.settingsTheme, themeOptions).Label("Theme")
		ui.Text(a.lt("Accent")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.settingsAccent, a.accentOptions).Label("Accent colour")
	})
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(a.lt("Auto-fetch (minutes, 0 = off)")).
			Style(s.FontSize(12), muted, oneLine)
		ui.TextInput(a.settingsAutoFetch).Placeholder("0").
			Label("Auto-fetch minutes").Style(s.Width(64))
		ui.Text(a.lt("Git executable")).Style(s.FontSize(12), muted, oneLine)
		ui.TextInput(a.settingsGitPath).
			Placeholder("git (from PATH)").
			Label("Git executable path").Style(s.Grow(1))
	})
	ui.Text(a.lt("Auto-fetch only fetches remote-tracking refs; it never merges or updates the working tree.")).
		Style(s.FontSize(11), muted)
	ui.Text(a.lt("Keyboard shortcuts")).Style(s.FontSize(12), s.FontWeight(s.Bold))
	ui.Text(a.lt("cmd is ⌘ on macOS, Ctrl elsewhere; ctrl is the literal Ctrl key. Blank restores the default, none unbinds.")).
		Style(s.FontSize(11), muted)
	actions := keymapActions()
	for i := 0; i < len(actions); i += 2 {
		i := i
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			for _, act := range actions[i:min(i+2, len(actions))] {
				act := act
				ui.Text(a.lt(act.label)).Style(s.FontSize(11), muted, oneLine, s.Width(150))
				ui.TextInput(a.settingsKeymap[act.id]).
					Placeholder(act.def).
					Label("Shortcut for " + act.label).
					Style(s.Width(110))
			}
		})
	}
	ui.Show(func() bool { return a.settingsKeymapNote.Get() != "" }, func() {
		ui.Text(a.settingsKeymapNote).
			Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
	})
}

// --- auto-fetch -----------------------------------------------

// restartAutoFetch (re)starts the auto-fetch ticker from the
// persisted interval. Called from View (a.post exists by then)
// and after Settings saves. Headless, post is nil and no
// goroutine starts — tests drive autoFetchTick directly.
func (a *App) restartAutoFetch() {
	if a.autoFetchStop != nil {
		close(a.autoFetchStop)
		a.autoFetchStop = nil
	}
	minutes := a.settings.AutoFetchMinutes
	if minutes <= 0 || a.post == nil {
		return
	}
	stop := make(chan struct{})
	a.autoFetchStop = stop
	post := a.post
	go func() {
		ticker := time.NewTicker(time.Duration(minutes) * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				post(a.autoFetchTick)
			}
		}
	}()
}

// autoFetchTick is one auto-fetch firing, on the UI thread:
// fetch only, and only with a repository open and nothing else
// running — a busy tick is skipped, not queued.
func (a *App) autoFetchTick() {
	if a.repo == nil || !a.opened.Peek() || a.busy.Peek() ||
		a.cloneBusy.Peek() {
		return
	}
	a.doFetchWithStatus("Auto-fetched")
}
