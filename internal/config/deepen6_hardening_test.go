package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Batch 6 corrupt-state hardening. The contract under test
// (config.go): settings must never stop the app opening — a
// missing/corrupt/truncated/wrong-typed file loads as defaults
// (or normalized partial values) with a nil error, loading never
// modifies the file (so a corrupt file is still there to inspect
// or hand-fix until an explicit save rewrites it), and only a
// real I/O failure returns an error, still with usable defaults.

func writeSettings(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertFileUnchanged(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("load modified the file:\n got %q\nwant %q", got, want)
	}
}

// Truncated, BOM-prefixed, trailing-garbage and wrong-shaped
// top-level values all load as exact defaults, nil error, file
// untouched. (TestLoadCorruptIsDefaults covers the basic shapes;
// these are the torn-write / hand-edit shapes.)
func TestLoadTornAndWrongShapedFiles(t *testing.T) {
	cases := map[string]string{
		"truncated mid-string":  `{"updateMethod": "reb`,
		"truncated mid-array":   `{"protectedBranches": ["main", "dev"`,
		"truncated after colon": `{"updateMethod":`,
		"only open brace":       `{`,
		"bom prefix":            "\xef\xbb\xbf{\"updateMethod\": \"rebase\"}",
		"trailing garbage":      `{"updateMethod": "rebase"} garbage`,
		"two objects":           `{"updateMethod": "rebase"}{"updateMethod": "merge"}`,
		"top-level null":        `null`,
		"top-level number":      `42`,
		"top-level string":      `"rebase"`,
		"top-level bool":        `true`,
		"whitespace only":       "  \n\t ",
		"nul bytes":             "{\"updateMethod\": \"rebase\"}\x00\x00",
		"invalid utf8":          "{\"updateMethod\": \"\xff\xfe\"}",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := writeSettings(t, content)
			got, err := LoadFrom(path)
			if err != nil {
				t.Fatalf("err = %v, want nil (settings never block opening)", err)
			}
			// Top-level null unmarshals to the zero Settings,
			// which Normalized turns into the defaults; every
			// other shape fails Unmarshal and returns Default.
			// Either way the result is exactly Default().
			if !reflect.DeepEqual(got, Default()) {
				t.Fatalf("got %+v, want defaults %+v", got, Default())
			}
			assertFileUnchanged(t, path, content)
		})
	}
}

// One wrong-typed field poisons the whole Settings load: valid
// sibling fields are NOT partially recovered. That is the
// current (documented as "corrupt = defaults") behaviour; this
// test pins it so a future partial-recovery change is a
// deliberate, reviewed difference, and pins that the file itself
// survives the load for hand-repair.
func TestLoadOneWrongTypedFieldDefaultsEverything(t *testing.T) {
	cases := map[string]string{
		"string field is number":   `{"updateMethod": 42, "protectedBranches": ["main"], "language": "zh-CN"}`,
		"bool field is string":     `{"commitSignOff": "yes", "protectedBranches": ["main"]}`,
		"slice field is object":    `{"protectedBranches": {"main": true}, "language": "zh-CN"}`,
		"nested element wrong":     `{"recentProjects": ["oops"], "language": "zh-CN"}`,
		"nested field wrong":       `{"recentProjects": [{"name": "x", "path": "/r", "lastOpened": "yesterday"}], "language": "zh-CN"}`,
		"map value wrong":          `{"favouriteBranches": {"/r": "main"}, "language": "zh-CN"}`,
		"keymap value wrong":       `{"keymap": {"commit": 7}, "language": "zh-CN"}`,
		"window field wrong":       `{"windowState": {"width": "wide"}, "language": "zh-CN"}`,
		"int overflow":             `{"autoFetchMinutes": 99999999999999999999999, "language": "zh-CN"}`,
		"float for int":            `{"autoFetchMinutes": 1.5, "language": "zh-CN"}`,
		"deepen4 wrong type alone": `{"deepen4": "oops", "language": "zh-CN"}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := writeSettings(t, content)
			got, err := LoadFrom(path)
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if name == "deepen4 wrong type alone" {
				// The deepen4 key is not a Settings field:
				// Settings load ignores it entirely, valid
				// siblings survive. Only LoadDeepen4 sees it.
				if got.Language != LanguageZhCN {
					t.Fatalf("language = %q, want zh-CN preserved", got.Language)
				}
			} else if !reflect.DeepEqual(got, Default()) {
				t.Fatalf("got %+v, want whole-file defaults %+v", got, Default())
			}
			assertFileUnchanged(t, path, content)
		})
	}
}

// Nulls and out-of-range-but-well-typed values normalize instead
// of defaulting: the partial-recovery half of the contract.
func TestLoadNullsAndOutOfRangeNormalize(t *testing.T) {
	content := `{
		"updateMethod": null,
		"protectedBranches": null,
		"recentProjects": null,
		"favouriteBranches": null,
		"keymap": null,
		"windowState": {"width": -50, "height": 999999, "leftSplit": 250, "rightPct": -3, "tab": " log "},
		"autoFetchMinutes": 99999,
		"language": "ZH-cn",
		"theme": "solarized",
		"accent": "red",
		"gitPath": "/usr/bin/git\nrm -rf /"
	}`
	path := writeSettings(t, content)
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.UpdateMethod != UpdateMerge || got.ProtectedBranches == nil ||
		len(got.ProtectedBranches) != 0 || got.RecentProjects == nil {
		t.Errorf("null fields = %+v, want merge + non-nil empties", got)
	}
	if got.AutoFetchMinutes != MaxAutoFetchMinutes {
		t.Errorf("autoFetchMinutes = %d, want clamped %d", got.AutoFetchMinutes, MaxAutoFetchMinutes)
	}
	if got.Language != LanguageZhCN || got.Theme != "" || got.Accent != "" {
		t.Errorf("language/theme/accent = %q/%q/%q, want zh-CN/\"\"/\"\"",
			got.Language, got.Theme, got.Accent)
	}
	if got.GitPath != "" {
		t.Errorf("gitPath with newline kept: %q, want dropped", got.GitPath)
	}
	if got.Window == nil || got.Window.Width != 0 || got.Window.Height != 20000 ||
		got.Window.LeftSplit != 95 || got.Window.RightPct != 0 || got.Window.Tab != "log" {
		t.Errorf("window = %+v, want clamped (0/20000/95/0/log)", got.Window)
	}
	assertFileUnchanged(t, path, content)

	// Negative auto-fetch clamps to disabled, not to a ticker.
	path = writeSettings(t, `{"autoFetchMinutes": -30}`)
	got, err = LoadFrom(path)
	if err != nil || got.AutoFetchMinutes != 0 {
		t.Errorf("negative autoFetch = %d, %v; want 0, nil", got.AutoFetchMinutes, err)
	}
}

// A directory where the file should be is a real I/O failure:
// error naming the read, defaults alongside, no panic.
func TestLoadDirectoryIsNamedIOError(t *testing.T) {
	dir := t.TempDir()
	got, err := LoadFrom(dir)
	if err == nil || !strings.Contains(err.Error(), "config: read") {
		t.Fatalf("err = %v, want named config: read error", err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatalf("got %+v, want defaults alongside the error", got)
	}
	for _, load := range []func(string) error{
		func(p string) error { _, err := LoadDeepen4From(p); return err },
		func(p string) error { _, err := LoadDeepen5From(p); return err },
	} {
		if err := load(dir); err == nil || !strings.Contains(err.Error(), "config: read") {
			t.Errorf("deepen load err = %v, want named config: read error", err)
		}
	}
}

// Section isolation: a corrupt deepen4 section defaults only
// deepen4 — Settings and deepen5 in the same file still load —
// and vice versa. This is the no-data-loss-beyond-the-corrupt-
// section property the raw-merge design exists for.
func TestCorruptSectionDoesNotPoisonSiblings(t *testing.T) {
	content := `{
		"updateMethod": "rebase",
		"language": "zh-CN",
		"deepen4": {"protectedMode": 42, "blameShowAuthor": "yes"},
		"deepen5": {"confirmForcePush": false, "diffTabWidth": 2}
	}`
	path := writeSettings(t, content)

	settings, err := LoadFrom(path)
	if err != nil || settings.UpdateMethod != UpdateRebase || settings.Language != LanguageZhCN {
		t.Errorf("settings = %+v, %v; want rebase/zh-CN intact", settings, err)
	}
	d4, err := LoadDeepen4From(path)
	if err != nil || !reflect.DeepEqual(d4, DefaultDeepen4()) {
		t.Errorf("deepen4 = %+v, %v; want defaults, nil", d4, err)
	}
	d5, err := LoadDeepen5From(path)
	if err != nil || d5.ConfirmForcePush || d5.DiffTabWidth != 2 {
		t.Errorf("deepen5 = %+v, %v; want confirmForcePush=false tabWidth=2 intact", d5, err)
	}
	assertFileUnchanged(t, path, content)

	// Mirror image: corrupt deepen5, healthy deepen4.
	content = `{
		"deepen4": {"protectedMode": "block", "blameShowDate": false},
		"deepen5": [1, 2, 3]
	}`
	path = writeSettings(t, content)
	d4, err = LoadDeepen4From(path)
	if err != nil || d4.ProtectedMode != ProtectedBlock || d4.BlameShowDate {
		t.Errorf("deepen4 = %+v, %v; want block/blameShowDate=false intact", d4, err)
	}
	d5, err = LoadDeepen5From(path)
	if err != nil || !reflect.DeepEqual(d5, DefaultDeepen5()) {
		t.Errorf("deepen5 = %+v, %v; want defaults, nil", d5, err)
	}
	assertFileUnchanged(t, path, content)
}

// Truncated/wrong-shaped deepen sections, including a section
// that is valid JSON of the wrong type and a whole file that is
// not an object.
func TestLoadDeepenSectionsTorn(t *testing.T) {
	cases := map[string]string{
		"truncated file":     `{"deepen4": {"protectedMode": "blo`,
		"section is string":  `{"deepen4": "block", "deepen5": "x"}`,
		"section is array":   `{"deepen4": [], "deepen5": []}`,
		"section is number":  `{"deepen4": 7, "deepen5": 7}`,
		"file is array":      `[{"deepen4": {}}]`,
		"file is null":       `null`,
		"section null":       `{"deepen4": null, "deepen5": null}`,
		"nested wrong types": `{"deepen4": {"toolRules": "x"}, "deepen5": {"repoLayouts": []}}`,
		"dialog size wrong":  `{"deepen4": {"dialogSizes": {"push": "big"}}}`,
		"layout field wrong": `{"deepen5": {"repoLayouts": {"/r": {"leftSplit": "half"}}}}`,
		"bool as string d5":  `{"deepen5": {"confirmRollback": "no"}}`,
		"int overflow d5":    `{"deepen5": {"diffTabWidth": 99999999999999999999}}`,
		"trailing garbage":   `{"deepen4": {"protectedMode": "block"}} xyz`,
		"bom":                "\xef\xbb\xbf{\"deepen4\": {\"protectedMode\": \"block\"}}",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := writeSettings(t, content)
			d4, err := LoadDeepen4From(path)
			if err != nil {
				t.Fatalf("deepen4 err = %v, want nil", err)
			}
			if !reflect.DeepEqual(d4, DefaultDeepen4()) {
				t.Errorf("deepen4 = %+v, want defaults %+v", d4, DefaultDeepen4())
			}
			d5, err := LoadDeepen5From(path)
			if err != nil {
				t.Fatalf("deepen5 err = %v, want nil", err)
			}
			if !reflect.DeepEqual(d5, DefaultDeepen5()) {
				t.Errorf("deepen5 = %+v, want defaults %+v", d5, DefaultDeepen5())
			}
			assertFileUnchanged(t, path, content)
		})
	}
}

// Saving one section over a file whose other sections are
// healthy preserves their values (raw merge; MarshalIndent
// reflows whitespace, so preservation is semantic, not literal
// bytes), including keys no current struct knows (a future
// version's). Saving
// over a wholly corrupt file rewrites it holding only the saved
// section — the stated contract, pinned here so the data-loss
// boundary is explicit: corruption already loaded as defaults,
// and only an explicit save discards the torn bytes.
func TestSaveDeepenPreservesSiblingsAndUnknownKeys(t *testing.T) {
	content := `{"updateMethod":"rebase","futureKey":{"x":1},"deepen5":{"confirmForcePush":false}}`
	path := writeSettings(t, content)
	d4 := DefaultDeepen4()
	d4.ProtectedMode = ProtectedBlock
	if err := SaveDeepen4To(path, d4); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"updateMethod": "rebase"`, `"futureKey": {`, `"x": 1`, `"confirmForcePush": false`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("saved file lost %s:\n%s", want, data)
		}
	}
	if got, _ := LoadDeepen4From(path); got.ProtectedMode != ProtectedBlock {
		t.Errorf("deepen4 after save = %+v, want block", got)
	}

	// Wholly corrupt: explicit save is the only discard.
	path = writeSettings(t, `{"updateMethod": "reb`)
	if err := SaveDeepen5To(path, DefaultDeepen5()); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "updateMethod") {
		t.Errorf("corrupt file not rewritten cleanly:\n%s", data)
	}
	if got, err := LoadDeepen5From(path); err != nil || !reflect.DeepEqual(got, DefaultDeepen5()) {
		t.Errorf("deepen5 after corrupt rewrite = %+v, %v", got, err)
	}
}

// Duplicate keys: JSON last-wins, no error, no panic — pinned
// because hand-edited files do this and the loader's answer
// should be known, not accidental.
func TestLoadDuplicateKeysLastWins(t *testing.T) {
	path := writeSettings(t, `{"updateMethod": "rebase", "updateMethod": "merge", "language": "en", "language": "zh-CN"}`)
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.UpdateMethod != UpdateMerge || got.Language != LanguageZhCN {
		t.Errorf("got method=%q language=%q, want last values merge/zh-CN",
			got.UpdateMethod, got.Language)
	}
}
