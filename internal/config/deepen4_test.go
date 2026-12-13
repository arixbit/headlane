package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDeepen4DefaultsAndMissing(t *testing.T) {
	dir := t.TempDir()
	got, err := LoadDeepen4(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, DefaultDeepen4()) {
		t.Fatalf("missing file = %+v, want defaults %+v", got, DefaultDeepen4())
	}
	if got.ProtectedMode != ProtectedWarn || !got.BlameShowAuthor ||
		!got.BlameShowDate || !got.BlameShowHash || got.LogIndexOptIn {
		t.Fatalf("defaults = %+v", got)
	}
}

func TestDeepen4RoundTripPreservesOtherKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	// A settings.json as Settings.SaveTo plus a future version
	// might have written it: deepen4 must not disturb any of it.
	existing := `{
  "updateMethod": "rebase",
  "protectedBranches": ["main", "release/*"],
  "recentProjects": [{"name": "x", "path": "/tmp/x", "lastOpened": 42}],
  "futureKey": {"nested": [1, 2, 3], "flag": true}
}
`
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	want := DefaultDeepen4()
	want.ProtectedMode = ProtectedBlock
	want.ExternalMergeCommand = "code --merge {local} {remote} {base} {merged}"
	want.ToolRules = []ToolRuleSetting{
		{Pattern: "*.png", DiffCommand: "img-diff {local} {remote}"},
		{Pattern: "*.go", DiffCommand: "go-diff", MergeCommand: "go-merge"},
	}
	want.BlameShowDate = false
	want.BlameIgnoreWhitespace = true
	want.LogIndexOptIn = true
	want.DialogSizes = map[string][2]int{"push": {640, 480}, "merge": {1024, 768}}
	if err := SaveDeepen4(dir, want); err != nil {
		t.Fatal(err)
	}

	got, err := LoadDeepen4(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}

	// Other keys survive with their values intact.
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
		"protectedBranches": `["main","release/*"]`,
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
	if _, ok := raw["deepen4"]; !ok {
		t.Error("deepen4 key missing after save")
	}
	// Settings still loads its own half from the merged file.
	settings, err := LoadFrom(path)
	if err != nil || settings.UpdateMethod != UpdateRebase ||
		len(settings.ProtectedBranches) != 2 {
		t.Fatalf("Settings after deepen4 save = %+v err=%v", settings, err)
	}

	// A second save replaces only the deepen4 section.
	want.ProtectedMode = ProtectedWarn
	if err := SaveDeepen4(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err = LoadDeepen4(dir)
	if err != nil || got.ProtectedMode != ProtectedWarn {
		t.Fatalf("second save = %+v err=%v", got, err)
	}
}

func TestDeepen4CorruptTolerated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	for _, content := range []string{
		"{not json",
		`["an", "array"]`,
		`{"deepen4": "a string"}`,
		`{"deepen4": {"protectedMode": 42}}`,
		`{"updateMethod": "merge"}`, // no deepen4 key at all
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := LoadDeepen4(dir)
		if err != nil {
			t.Fatalf("LoadDeepen4(%s): %v", content, err)
		}
		if !reflect.DeepEqual(got, DefaultDeepen4()) {
			t.Errorf("LoadDeepen4(%s) = %+v, want defaults", content, got)
		}
	}
	// Partial section: absent bool keys keep their true default,
	// an explicit false sticks.
	if err := os.WriteFile(path,
		[]byte(`{"deepen4": {"blameShowHash": false, "logIndexOptIn": true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadDeepen4(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.BlameShowAuthor || !got.BlameShowDate || got.BlameShowHash || !got.LogIndexOptIn {
		t.Fatalf("partial section = %+v", got)
	}
	// Saving over a corrupt file rewrites it cleanly.
	if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveDeepen4(dir, DefaultDeepen4()); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadDeepen4(dir); err != nil || !reflect.DeepEqual(got, DefaultDeepen4()) {
		t.Fatalf("after corrupt rewrite = %+v err=%v", got, err)
	}
}

func TestDeepen4Normalized(t *testing.T) {
	s := Deepen4Settings{
		ProtectedMode:        " BLOCK ",
		ExternalMergeCommand: "  tool {merged}\nrm -rf  ",
		ToolRules: []ToolRuleSetting{
			{Pattern: " *.go ", DiffCommand: " go-diff "},
			{Pattern: "*.GO", DiffCommand: "shadowed duplicate"},
			{Pattern: "", DiffCommand: "dropped"},
			{Pattern: "*.png", MergeCommand: "bad\ncommand"},
		},
		DialogSizes: map[string][2]int{
			"push":   {640, 480},
			"huge":   {999999, 10},
			"zero":   {0, 100},
			"neg":    {-5, 100},
			"  ":     {100, 100},
			" merge": {800, 600},
		},
	}
	got := s.Normalized()
	if got.ProtectedMode != ProtectedBlock {
		t.Errorf("mode = %q, want block", got.ProtectedMode)
	}
	if got.ExternalMergeCommand != "" {
		t.Errorf("newline command = %q, want dropped", got.ExternalMergeCommand)
	}
	if len(got.ToolRules) != 2 || got.ToolRules[0].Pattern != "*.go" ||
		got.ToolRules[0].DiffCommand != "go-diff" ||
		got.ToolRules[1].MergeCommand != "" {
		t.Errorf("rules = %+v", got.ToolRules)
	}
	if len(got.DialogSizes) != 3 || got.DialogSizes["push"] != [2]int{640, 480} ||
		got.DialogSizes["huge"][0] != MaxDialogDimension ||
		got.DialogSizes["merge"] != [2]int{800, 600} {
		t.Errorf("sizes = %+v", got.DialogSizes)
	}
	// Anything that is not "block" is warn.
	for _, mode := range []ProtectedMode{"", "warn", "refuse", "BLOCKED"} {
		if got := (Deepen4Settings{ProtectedMode: mode}).Normalized(); got.ProtectedMode != ProtectedWarn {
			t.Errorf("mode %q normalized to %q, want warn", mode, got.ProtectedMode)
		}
	}
}
