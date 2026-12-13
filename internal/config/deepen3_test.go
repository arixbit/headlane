package config

import (
	"path/filepath"
	"testing"
)

func TestDeepen3ThemeAccentAutoFetchGitPath(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "dark": "dark", " Light ": "light",
		"SYSTEM": "system", "solarized": "", "auto": "",
	} {
		if got := (Settings{Theme: in}).Normalized().Theme; got != want {
			t.Errorf("Theme %q -> %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"": "", "#CF4A32": "#cf4a32", "#abc": "#aabbcc",
		" #2563EB ": "#2563eb", "red": "", "#12345": "",
		"#12345678": "", "#gggggg": "", "2563eb": "",
	} {
		if got := NormalizeAccent(in); got != want {
			t.Errorf("NormalizeAccent(%q) = %q, want %q", in, got, want)
		}
		if got := (Settings{Accent: in}).Normalized().Accent; got != want {
			t.Errorf("Normalized Accent %q -> %q, want %q", in, got, want)
		}
	}
	for in, want := range map[int]int{
		0: 0, -5: 0, 1: 1, 30: 30, 1440: 1440, 99999: MaxAutoFetchMinutes,
	} {
		if got := (Settings{AutoFetchMinutes: in}).Normalized().AutoFetchMinutes; got != want {
			t.Errorf("AutoFetchMinutes %d -> %d, want %d", in, got, want)
		}
	}
	if got := (Settings{GitPath: "  /opt/git/bin/git "}).Normalized().GitPath; got != "/opt/git/bin/git" {
		t.Errorf("GitPath = %q", got)
	}
	if got := (Settings{GitPath: "/bin/git\nrm"}).Normalized().GitPath; got != "" {
		t.Errorf("GitPath with newline kept: %q", got)
	}
}

func TestDeepen3KeymapNormalization(t *testing.T) {
	got := (Settings{Keymap: map[string]string{
		" Commit ":     "Shift+Cmd+K",
		"push":         "cmdorctrl+alt+p",
		"search":       "none",
		"bad-mod":      "hyper+k",
		"dup-mod":      "cmd+cmd+k",
		"empty":        "",
		"no-key":       "cmd+",
		"future-thing": "ctrl+f9",
	}}).Normalized().Keymap
	want := map[string]string{
		"commit": "cmd+shift+k", "push": "cmd+alt+p",
		"search": "none", "future-thing": "ctrl+f9",
	}
	if len(got) != len(want) {
		t.Fatalf("Keymap = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("Keymap[%q] = %q, want %q", k, got[k], v)
		}
	}
	if (Settings{}).Normalized().Keymap != nil {
		t.Error("empty keymap should stay nil (omitted from JSON)")
	}
	for in, want := range map[string]string{
		"f7": "f7", "shift+f7": "shift+f7", "alt+`": "alt+`",
		"option+up": "alt+up", "meta+,": "super+,",
		"cmd+shift+": "", "+k": "", "cmd++k": "", "cmd+kkkkkkkkkkkkkkkkk": "",
	} {
		if got := NormalizeBinding(in); got != want {
			t.Errorf("NormalizeBinding(%q) = %q, want %q", in, got, want)
		}
	}
}

// The deepen3 fields round-trip through the file, and the two
// fields Normalized used to drop (commit-graph opt-in, external
// editor) survive a save now.
func TestDeepen3SettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	in := Default()
	in.Theme = ThemeSystem
	in.Accent = "#0D9488"
	in.Keymap = map[string]string{"commit": "cmd+shift+k"}
	in.AutoFetchMinutes = 15
	in.GitPath = "/usr/local/bin/git"
	in.CommitGraphOptIn = true
	in.ExternalEditorCommand = "code {file}"
	if err := in.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Theme != ThemeSystem || got.Accent != "#0d9488" ||
		got.Keymap["commit"] != "cmd+shift+k" ||
		got.AutoFetchMinutes != 15 || got.GitPath != "/usr/local/bin/git" ||
		!got.CommitGraphOptIn || got.ExternalEditorCommand != "code {file}" {
		t.Errorf("round trip = %+v", got)
	}
}
