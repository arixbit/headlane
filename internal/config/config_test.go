package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDefault(t *testing.T) {
	got := Default()
	if got.UpdateMethod != UpdateMerge {
		t.Fatalf("Default().UpdateMethod = %q, want %q", got.UpdateMethod, UpdateMerge)
	}
	if got.ProtectedBranches == nil || len(got.ProtectedBranches) != 0 {
		t.Fatalf("Default().ProtectedBranches = %v, want empty non-nil", got.ProtectedBranches)
	}
}

func TestPath(t *testing.T) {
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "headlane", "settings.json")
	if path != want {
		t.Fatalf("Path() = %q, want %q", path, want)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	want := Settings{
		UpdateMethod:      UpdateRebase,
		ProtectedBranches: []string{"main", "release/*"},
	}
	if err := want.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

func TestLoadMissingIsDefaults(t *testing.T) {
	got, err := LoadFrom(filepath.Join(t.TempDir(), "nope", "settings.json"))
	if err != nil {
		t.Fatalf("missing file error = %v, want nil", err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatalf("missing file = %+v, want defaults %+v", got, Default())
	}
}

func TestLoadCorruptIsDefaults(t *testing.T) {
	for name, content := range map[string]string{
		"not json":      "{oops",
		"empty":         "",
		"wrong types":   `{"updateMethod": 42, "protectedBranches": "main"}`,
		"top-level arr": `["main"]`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := LoadFrom(path)
			if err != nil {
				t.Fatalf("corrupt file error = %v, want nil", err)
			}
			if !reflect.DeepEqual(got, Default()) {
				t.Fatalf("corrupt file = %+v, want defaults %+v", got, Default())
			}
		})
	}
}

func TestLoadInvalidValuesNormalized(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	content := `{"updateMethod": "squash", "protectedBranches": [" main ", "", "main", "dev"]}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{UpdateMethod: UpdateMerge, ProtectedBranches: []string{"main", "dev"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("invalid values = %+v, want %+v", got, want)
	}

	// Case and surrounding space in a valid method still count.
	content = `{"updateMethod": " Rebase "}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.UpdateMethod != UpdateRebase {
		t.Fatalf("updateMethod = %q, want %q", got.UpdateMethod, UpdateRebase)
	}
	if got.ProtectedBranches == nil {
		t.Fatal("ProtectedBranches nil after load, want empty slice")
	}
}

func TestSaveCreatesDirsAndIsAtomic(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b", "headlane")
	path := filepath.Join(dir, "settings.json")

	// Unnormalized input is cleaned on the way out.
	in := Settings{
		UpdateMethod:      "bogus",
		ProtectedBranches: []string{" main ", "main", "", "  "},
	}
	if err := in.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{UpdateMethod: UpdateMerge, ProtectedBranches: []string{"main"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("saved = %+v, want %+v", got, want)
	}

	// No temp file is left behind, and overwriting works.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("dir contents = %v, want only settings.json", names)
	}
	if err := Default().SaveTo(path); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"protectedBranches": []`) {
		t.Fatalf("saved JSON = %s, want empty array not null", data)
	}
}

func TestIsProtected(t *testing.T) {
	s := Settings{ProtectedBranches: []string{"main", "release/*", "hotfix-?", "weird["}}
	for branch, want := range map[string]bool{
		"main":          true,  // exact
		"main-2":        false, // exact is not a prefix
		"release/1.0":   true,  // glob *
		"release/1.0/x": false, // * does not cross /
		"hotfix-1":      true,  // glob ?
		"hotfix-12":     false, // ? is one character
		"feature/x":     false, // no match
		"weird[":        true,  // invalid glob still matches exactly
		"":              false,
	} {
		if got := s.IsProtected(branch); got != want {
			t.Errorf("IsProtected(%q) = %v, want %v", branch, got, want)
		}
	}
	if Default().IsProtected("main") {
		t.Error("defaults protect nothing")
	}
}
