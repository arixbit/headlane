package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDeepen5DefaultsAndMissing(t *testing.T) {
	dir := t.TempDir()
	got, err := LoadDeepen5(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, DefaultDeepen5()) {
		t.Fatalf("missing file = %+v, want defaults %+v", got, DefaultDeepen5())
	}
	if !got.ConfirmForcePush || !got.ConfirmDeleteBranch ||
		!got.ConfirmRollback || !got.ConfirmDropStash ||
		!got.LogShowGraph || !got.LogShowAuthor || !got.LogShowDate {
		t.Fatalf("bool defaults = %+v", got)
	}
	if got.DiffTabWidth != 4 || got.UIFontSize != 12 || got.GraphLaneWidth != 14 {
		t.Fatalf("numeric defaults = %+v", got)
	}
	if got.FetchPruneDefault || got.PushSetUpstreamDefault ||
		got.SearchIndexAutoRefresh || got.FetchTagsDefault != "" ||
		got.PushTagsDefault != "" || got.CommitCleanup != "" ||
		got.GraphColorTheme != "" || got.RefLabelStyle != "" ||
		got.RowDensity != "" || got.RepoLayouts != nil {
		t.Fatalf("zero defaults = %+v", got)
	}
}

func TestDeepen5RoundTripPreservesOtherKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	// A settings.json as Settings, deepen4 and a future version
	// might have written it: deepen5 must not disturb any of it.
	existing := `{
  "updateMethod": "rebase",
  "protectedBranches": ["main"],
  "deepen4": {"protectedMode": "block", "blameShowAuthor": true, "blameShowDate": false, "blameShowHash": true, "logIndexOptIn": true},
  "futureKey": {"nested": [1, 2, 3], "flag": true}
}
`
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	want := DefaultDeepen5()
	want.ConfirmForcePush = false
	want.ConfirmDropStash = false
	want.FetchPruneDefault = true
	want.FetchTagsDefault = "all"
	want.PushTagsDefault = "current"
	want.PushSetUpstreamDefault = true
	want.CommitCleanup = "strip"
	want.DiffTabWidth = 2
	want.UIFontSize = 14
	want.GraphLaneWidth = 20
	want.GraphColorTheme = "colorblind"
	want.RefLabelStyle = "bracket"
	want.LogShowAuthor = false
	want.RowDensity = "compact"
	want.SearchIndexAutoRefresh = true
	want.RepoLayouts = map[string]RepoLayout{
		"/tmp/repo-a": {Tab: "log", LeftSplit: 25, RightPct: 30, DetailPct: 70, SelectedCommit: "abc123"},
		"/tmp/repo-b": {Tab: "commit"},
	}
	if err := SaveDeepen5(dir, want); err != nil {
		t.Fatal(err)
	}

	got, err := LoadDeepen5(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
	// Explicit false confirms/columns survive the round trip.
	if got.ConfirmForcePush || got.ConfirmDropStash || got.LogShowAuthor {
		t.Fatalf("explicit falses lost: %+v", got)
	}
	if !got.ConfirmDeleteBranch || !got.LogShowGraph {
		t.Fatalf("untouched trues lost: %+v", got)
	}

	// Other keys survive with their values intact, deepen4
	// included, and deepen4 still loads its own half.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for key, wantJSON := range map[string]string{
		"updateMethod":      `"rebase"`,
		"protectedBranches": `["main"]`,
		"futureKey":         `{"nested":[1,2,3],"flag":true}`,
	} {
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw[key]); err != nil {
			t.Fatalf("key %s: %v", key, err)
		}
		if compact.String() != wantJSON {
			t.Errorf("key %s = %s, want %s", key, compact.String(), wantJSON)
		}
	}
	if _, ok := raw["deepen5"]; !ok {
		t.Error("deepen5 key missing after save")
	}
	d4, err := LoadDeepen4(dir)
	if err != nil || d4.ProtectedMode != ProtectedBlock || d4.BlameShowDate || !d4.LogIndexOptIn {
		t.Fatalf("deepen4 after deepen5 save = %+v err=%v", d4, err)
	}
	settings, err := LoadFrom(path)
	if err != nil || settings.UpdateMethod != UpdateRebase {
		t.Fatalf("Settings after deepen5 save = %+v err=%v", settings, err)
	}

	// The reverse order also preserves: a deepen4 save keeps
	// the deepen5 section.
	if err := SaveDeepen4(dir, d4); err != nil {
		t.Fatal(err)
	}
	got, err = LoadDeepen5(dir)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("deepen5 after deepen4 save = %+v err=%v", got, err)
	}

	// A second deepen5 save replaces only the deepen5 section.
	want.RowDensity = "comfortable"
	if err := SaveDeepen5(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err = LoadDeepen5(dir)
	if err != nil || got.RowDensity != "comfortable" {
		t.Fatalf("second save = %+v err=%v", got, err)
	}
}

func TestDeepen5CorruptTolerated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	for _, content := range []string{
		"{not json",
		`["an", "array"]`,
		`{"deepen5": "a string"}`,
		`{"deepen5": {"diffTabWidth": "wide"}}`,
		`{"updateMethod": "merge"}`, // no deepen5 key at all
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := LoadDeepen5(dir)
		if err != nil {
			t.Fatalf("%q: err=%v", content, err)
		}
		if !reflect.DeepEqual(got, DefaultDeepen5()) {
			t.Fatalf("%q = %+v, want defaults", content, got)
		}
	}
	// A partially valid section keeps its valid fields and
	// defaults the rest, explicit falses included.
	partial := `{"deepen5": {"confirmRollback": false, "logShowDate": false, "rowDensity": "compact"}}`
	if err := os.WriteFile(path, []byte(partial), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadDeepen5(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfirmRollback || got.LogShowDate || got.RowDensity != "compact" {
		t.Fatalf("partial = %+v", got)
	}
	if !got.ConfirmForcePush || !got.LogShowGraph || got.DiffTabWidth != 4 {
		t.Fatalf("partial defaults = %+v", got)
	}
	// Saving over a corrupt file rewrites it cleanly.
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveDeepen5To(path, DefaultDeepen5()); err != nil {
		t.Fatal(err)
	}
	got, err = LoadDeepen5From(path)
	if err != nil || !reflect.DeepEqual(got, DefaultDeepen5()) {
		t.Fatalf("after corrupt rewrite = %+v err=%v", got, err)
	}
}

func TestDeepen5Normalized(t *testing.T) {
	s := DefaultDeepen5()
	s.FetchTagsDefault = " ALL "
	s.PushTagsDefault = "Current"
	s.CommitCleanup = "verbatim"
	s.GraphColorTheme = "Vivid"
	s.RefLabelStyle = " plain"
	s.RowDensity = "COMPACT"
	s.DiffTabWidth = 99
	s.UIFontSize = 1
	s.GraphLaneWidth = -3
	n := s.Normalized()
	if n.FetchTagsDefault != "all" || n.PushTagsDefault != "current" ||
		n.CommitCleanup != "verbatim" || n.GraphColorTheme != "vivid" ||
		n.RefLabelStyle != "plain" || n.RowDensity != "compact" {
		t.Fatalf("enums = %+v", n)
	}
	if n.DiffTabWidth != 8 || n.UIFontSize != 10 || n.GraphLaneWidth != 8 {
		t.Fatalf("clamps = %+v", n)
	}

	// Invalid enums become "", 0 numerics become defaults, and
	// in-range values pass through.
	s = DefaultDeepen5()
	s.FetchTagsDefault = "current" // valid for push, not fetch
	s.PushTagsDefault = "sometimes"
	s.CommitCleanup = "tidy"
	s.GraphColorTheme = "neon"
	s.RefLabelStyle = "badge"
	s.RowDensity = "cozy"
	s.DiffTabWidth, s.UIFontSize, s.GraphLaneWidth = 0, 0, 0
	n = s.Normalized()
	if n.FetchTagsDefault != "" || n.PushTagsDefault != "" ||
		n.CommitCleanup != "" || n.GraphColorTheme != "" ||
		n.RefLabelStyle != "" || n.RowDensity != "" {
		t.Fatalf("invalid enums = %+v", n)
	}
	if n.DiffTabWidth != 4 || n.UIFontSize != 12 || n.GraphLaneWidth != 14 {
		t.Fatalf("zero numerics = %+v", n)
	}
	s.DiffTabWidth, s.UIFontSize, s.GraphLaneWidth = 3, 20, 28
	if n = s.Normalized(); n.DiffTabWidth != 3 || n.UIFontSize != 20 || n.GraphLaneWidth != 28 {
		t.Fatalf("in-range numerics = %+v", n)
	}
	s.UIFontSize, s.GraphLaneWidth = 21, 29
	if n = s.Normalized(); n.UIFontSize != 20 || n.GraphLaneWidth != 28 {
		t.Fatalf("high clamps = %+v", n)
	}
}

func TestDeepen5NormalizedRepoLayouts(t *testing.T) {
	s := DefaultDeepen5()
	s.RepoLayouts = map[string]RepoLayout{
		"  /tmp/a  ": {Tab: " log ", LeftSplit: -5, RightPct: 0, DetailPct: 250, SelectedCommit: " abc123 "},
		"":           {Tab: "log"},
		"   ":        {Tab: "log"},
		"/tmp/b":     {SelectedCommit: "not-a-hash!"},
		"/tmp/c":     {SelectedCommit: strings.Repeat("a", 100)},
	}
	n := s.Normalized()
	if len(n.RepoLayouts) != 3 {
		t.Fatalf("layouts = %+v", n.RepoLayouts)
	}
	a := n.RepoLayouts["/tmp/a"]
	if a.Tab != "log" || a.LeftSplit != 0 || a.RightPct != 0 ||
		a.DetailPct != 100 || a.SelectedCommit != "abc123" {
		t.Fatalf("layout a = %+v", a)
	}
	if got := n.RepoLayouts["/tmp/b"].SelectedCommit; got != "" {
		t.Fatalf("non-hex commit kept: %q", got)
	}
	if got := n.RepoLayouts["/tmp/c"].SelectedCommit; got != strings.Repeat("a", 64) {
		t.Fatalf("long commit = %q", got)
	}

	// The cap keeps the first MaxRepoLayouts keys in sorted
	// order, deterministically.
	s.RepoLayouts = map[string]RepoLayout{}
	for i := 0; i < MaxRepoLayouts+10; i++ {
		s.RepoLayouts[fmt.Sprintf("/tmp/repo-%03d", i)] = RepoLayout{Tab: "log"}
	}
	n = s.Normalized()
	if len(n.RepoLayouts) != MaxRepoLayouts {
		t.Fatalf("capped layouts = %d", len(n.RepoLayouts))
	}
	if _, ok := n.RepoLayouts["/tmp/repo-000"]; !ok {
		t.Fatal("first sorted key dropped by cap")
	}
	if _, ok := n.RepoLayouts[fmt.Sprintf("/tmp/repo-%03d", MaxRepoLayouts)]; ok {
		t.Fatal("key past cap kept")
	}
	if again := s.Normalized(); !reflect.DeepEqual(again.RepoLayouts, n.RepoLayouts) {
		t.Fatal("cap not deterministic")
	}

	// All-empty layouts normalize to nil.
	s.RepoLayouts = map[string]RepoLayout{"": {}, "  ": {}}
	if n = s.Normalized(); n.RepoLayouts != nil {
		t.Fatalf("empty layouts = %+v", n.RepoLayouts)
	}
}

func TestDeepen5GraphColors(t *testing.T) {
	themes := []string{"", "default", "colorblind", "muted", "vivid", "neon"}
	palettes := map[string][]string{}
	for _, theme := range themes {
		colors := Deepen5Settings{GraphColorTheme: theme}.GraphColors()
		if len(colors) == 0 {
			t.Fatalf("theme %q: empty palette", theme)
		}
		for _, c := range colors {
			if len(c) != 7 || c[0] != '#' {
				t.Fatalf("theme %q: colour %q is not #rrggbb", theme, c)
			}
			for _, r := range c[1:] {
				if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
					t.Fatalf("theme %q: colour %q is not hex", theme, c)
				}
			}
		}
		palettes[theme] = colors
	}
	// "" and unrecognised themes use the default palette; the
	// named themes are pairwise distinct.
	if !reflect.DeepEqual(palettes[""], palettes["default"]) ||
		!reflect.DeepEqual(palettes["neon"], palettes["default"]) {
		t.Fatal("empty/invalid theme is not the default palette")
	}
	named := []string{"default", "colorblind", "muted", "vivid"}
	for i, a := range named {
		for _, b := range named[i+1:] {
			if reflect.DeepEqual(palettes[a], palettes[b]) {
				t.Fatalf("palettes %q and %q are identical", a, b)
			}
		}
	}
	// Mutating a returned palette does not leak into the next.
	palettes["default"][0] = "#000000"
	if got := DefaultDeepen5().GraphColors()[0]; got == "#000000" {
		t.Fatal("GraphColors returns shared backing")
	}
}

func TestDeepen5RowHeightAndRefLabel(t *testing.T) {
	if got := (Deepen5Settings{RowDensity: "compact"}).RowHeight(); got != 20 {
		t.Fatalf("compact row height = %d", got)
	}
	for _, density := range []string{"", "comfortable", "cozy"} {
		if got := (Deepen5Settings{RowDensity: density}).RowHeight(); got != 26 {
			t.Fatalf("density %q row height = %d", density, got)
		}
	}

	cases := []struct{ style, ref, want string }{
		{"", "refs/heads/main", "refs/heads/main"},
		{"pill", "main", "main"},
		{"pill", "refs/heads/main", "refs/heads/main"},
		{"plain", "refs/heads/main", "main"},
		{"plain", "refs/remotes/origin/main", "origin/main"},
		{"plain", "refs/tags/v1.0", "v1.0"},
		{"plain", "refs/stash", "refs/stash"},
		{"plain", "main", "main"},
		{"bracket", "main", "[main]"},
		{"bracket", "refs/heads/main", "[main]"},
		{"bracket", "refs/remotes/origin/main", "[origin/main]"},
		{"badge", "main", "main"},
		{"plain", "", ""},
		{"bracket", "  ", ""},
	}
	for _, c := range cases {
		if got := (Deepen5Settings{RefLabelStyle: c.style}).RefLabel(c.ref); got != c.want {
			t.Errorf("RefLabel(%q, %q) = %q, want %q", c.style, c.ref, got, c.want)
		}
	}
}
