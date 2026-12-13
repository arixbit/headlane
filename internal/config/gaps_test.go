package config

import (
	"math"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFavouriteToggle(t *testing.T) {
	var s Settings
	if s.ToggleFavourite("", "main") || s.ToggleFavourite("/repo", " ") {
		t.Fatal("empty repo/name must be a no-op")
	}
	if !s.ToggleFavourite("/repo", " feature/x ") {
		t.Fatal("first toggle should star")
	}
	if !s.ToggleFavourite("/repo", "main") {
		t.Fatal("second branch should star")
	}
	if !s.ToggleFavourite("/other", "main") {
		t.Fatal("same name in another repo is independent")
	}
	if got := s.Favourites("/repo"); !reflect.DeepEqual(got, []string{"feature/x", "main"}) {
		t.Fatalf("Favourites = %v, want star order kept", got)
	}
	// The returned slice is a copy.
	got := s.Favourites("/repo")
	got[0] = "mutated"
	if s.Favourites("/repo")[0] != "feature/x" {
		t.Fatal("Favourites must return a copy")
	}
	if s.ToggleFavourite("/repo", "feature/x") {
		t.Fatal("toggling a starred branch should unstar it")
	}
	if got := s.Favourites("/repo"); !reflect.DeepEqual(got, []string{"main"}) {
		t.Fatalf("after unstar Favourites = %v", got)
	}
	s.ToggleFavourite("/repo", "main")
	if _, ok := s.FavouriteBranches["/repo"]; ok {
		t.Fatal("unstarring the last favourite drops the repo entry")
	}
	if s.Favourites("/nope") != nil {
		t.Fatal("unknown repo has no favourites")
	}
	s.ToggleFavourite("/other", "main")
	if s.FavouriteBranches != nil {
		t.Fatal("no favourites anywhere leaves the map nil (omitted from JSON)")
	}
}

func TestNormalizedFavourites(t *testing.T) {
	s := Settings{FavouriteBranches: map[string][]string{
		" /repo ": {" main ", "", "main", "feature/x", " feature/x"},
		"":        {"main"},
		"/empty":  {"", "  "},
	}}.Normalized()
	want := map[string][]string{"/repo": {"main", "feature/x"}}
	if !reflect.DeepEqual(s.FavouriteBranches, want) {
		t.Fatalf("Normalized favourites = %v, want %v", s.FavouriteBranches, want)
	}
	if got := (Settings{}).Normalized().FavouriteBranches; got != nil {
		t.Fatalf("empty favourites normalize to %v, want nil", got)
	}
}

func TestNormalizedWindowClamp(t *testing.T) {
	s := Settings{Window: &WindowState{
		Width: 10, Height: 99999, LeftWidth: 1, LeftSplit: 100,
		RightPct: -3, DetailPct: float32(math.NaN()),
		Tab: " log ", SelectedCommit: " abc ", RepoPath: " /repo ",
	}}.Normalized()
	w := s.Window
	if w == nil {
		t.Fatal("window state dropped")
	}
	if w.Width != 480 || w.Height != 20000 || w.LeftWidth != 160 ||
		w.LeftSplit != 95 || w.RightPct != 0 || w.DetailPct != 0 {
		t.Fatalf("clamped window = %+v", w)
	}
	if w.Tab != "log" || w.SelectedCommit != "abc" || w.RepoPath != "/repo" {
		t.Fatalf("trimmed window = %+v", w)
	}
	// Sane values pass through untouched; zeros stay unset.
	sane := &WindowState{Width: 1642, Height: 1015, LeftWidth: 430,
		LeftSplit: 54, RightPct: 60, DetailPct: 70}
	if got := (Settings{Window: sane}).Normalized().Window; !reflect.DeepEqual(got, sane) {
		t.Fatalf("sane window = %+v, want %+v", got, sane)
	}
	// Wholly empty (or only-invalid) state is dropped.
	for _, in := range []*WindowState{
		nil, {}, {Width: -5, LeftSplit: float32(math.Inf(1)), Tab: " "},
	} {
		if got := (Settings{Window: in}).Normalized().Window; got != nil {
			t.Fatalf("window %+v normalized to %+v, want nil", in, got)
		}
	}
}

func TestGapsSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	want := Default()
	want.FavouriteBranches = map[string][]string{"/repo": {"main", "feature/x"}}
	want.BranchGroupByPrefix = true
	want.Window = &WindowState{Width: 1400, Height: 900, LeftWidth: 430,
		LeftSplit: 54, RightPct: 60, DetailPct: 70, Tab: "log",
		SelectedCommit: "abc123", RepoPath: "/repo"}
	if err := want.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want.Normalized()) {
		t.Fatalf("round trip = %+v, want %+v", got, want.Normalized())
	}
}

func TestCleanEditorTabsAndLeftTool(t *testing.T) {
	in := []EditorTabState{
		{Kind: "log"},
		{Kind: "working-diff", Path: " a.go ", Preview: true},
		{Kind: "file", Path: "b.go", Mode: 1, Preview: true},
		{Kind: "bogus", Path: "c.go"},
		{Kind: "commit-diff", Path: "d.go"}, // no hash: dropped
		{Kind: "merge", Path: "e.go"},
	}
	out := CleanEditorTabs(in)
	if len(out) != 4 {
		t.Fatalf("CleanEditorTabs = %+v, want 4", out)
	}
	if out[1].Path != "a.go" || !out[1].Preview {
		t.Errorf("second = %+v, want trimmed preview a.go", out[1])
	}
	if out[2].Preview {
		t.Errorf("second preview kept: %+v", out[2])
	}
	if CleanLeftTool("project") != "project" ||
		CleanLeftTool("none") != "none" ||
		CleanLeftTool("terminal") != "" {
		t.Error("CleanLeftTool wrong")
	}
	ws := (&WindowState{Width: 1400, Height: 900, LeftTool: "bogus",
		BranchesPane: "maybe", BranchesWidth: 9999,
		EditorTabs: in}).normalized()
	if ws.LeftTool != "" || ws.BranchesPane != "" || ws.BranchesWidth != 420 {
		t.Errorf("normalized frame fields = %+v", ws)
	}
	if len(ws.EditorTabs) != 4 {
		t.Errorf("normalized tabs = %+v", ws.EditorTabs)
	}
}
