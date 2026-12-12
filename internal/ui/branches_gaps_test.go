package mainpage

import (
	"reflect"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/git"
)

func TestGroupBranchesByPrefix(t *testing.T) {
	branches := []git.Branch{
		{Name: "main"},
		{Name: "feature/login"},
		{Name: "bugfix/crash"},
		{Name: "feature/logout"},
		{Name: "release/1.0/hotfix"},
		{Name: "dev"},
	}
	groups := groupBranches(branches)
	var got []string
	for _, g := range groups {
		names := make([]string, len(g.Branches))
		for i, b := range g.Branches {
			names[i] = b.Name
		}
		got = append(got, g.Prefix+"="+strings.Join(names, ","))
	}
	want := []string{
		"=main,dev",
		"feature=feature/login,feature/logout",
		"bugfix=bugfix/crash",
		"release=release/1.0/hotfix",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
	if branchPrefix("main") != "" || branchPrefix("a/b/c") != "a" ||
		branchPrefix("/x") != "" {
		t.Fatal("branchPrefix edge cases")
	}
	if groupBranches(nil) != nil {
		t.Fatal("no branches, no groups")
	}
}

func TestFavouriteBranchesResolution(t *testing.T) {
	list := git.BranchList{Local: []git.Branch{
		{Name: "main", Current: true}, {Name: "feature/x"}, {Name: "dev"},
	}}
	got := favouriteBranches(list, []string{"dev", "gone", "main"})
	var names []string
	for _, b := range got {
		names = append(names, b.Name)
	}
	if !reflect.DeepEqual(names, []string{"dev", "main"}) {
		t.Fatalf("favourites = %v, want starred order, missing skipped", names)
	}
	if favouriteBranches(list, nil) != nil {
		t.Fatal("no favourites, no section rows")
	}
	if !isFavourite([]string{"a"}, "a") || isFavourite([]string{"a"}, "b") {
		t.Fatal("isFavourite")
	}
}

func TestMergedRowsAndSelection(t *testing.T) {
	protected := func(name string) bool {
		return name == "main" || strings.HasPrefix(name, "release/")
	}
	rows := mergedRows(
		[]string{" feature/a ", "main", "release/1.0", "feature/a", "", "dev"},
		"main", protected)
	want := []mergedRow{
		{Name: "feature/a"},
		{Name: "release/1.0", Protected: true},
		{Name: "dev"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %+v, want %+v (current excluded, deduped)", rows, want)
	}
	// Protected stays out even if its box somehow reads checked;
	// unchecked rows stay out too.
	checked := map[string]bool{
		"feature/a": true, "release/1.0": true, "dev": false,
	}
	if got := selectedMerged(rows, checked); !reflect.DeepEqual(got, []string{"feature/a"}) {
		t.Fatalf("selected = %v", got)
	}
	if got := selectedMerged(rows, nil); got != nil {
		t.Fatalf("nothing checked selected %v", got)
	}
}

func TestMergedConfirmText(t *testing.T) {
	text := mergedConfirmText([]string{"a", "b"})
	if !strings.Contains(text, "Delete 2 merged branch(es)?") ||
		!strings.Contains(text, "a\nb") {
		t.Fatalf("confirm text = %q", text)
	}
	var many []string
	for i := 0; i < 25; i++ {
		many = append(many, string(rune('a'+i)))
	}
	if text := mergedConfirmText(many); !strings.Contains(text, "…and 5 more") {
		t.Fatalf("capped confirm text = %q", text)
	}
}

func TestUpdateFFTooltip(t *testing.T) {
	cases := []struct {
		branch git.Branch
		want   string
	}{
		{git.Branch{Name: "main", Current: true, Upstream: "origin/main"}, "Update Project"},
		{git.Branch{Name: "dev"}, "No upstream"},
		{git.Branch{Name: "dev", Upstream: "origin/dev", UpstreamGone: true}, "gone"},
		{git.Branch{Name: "dev", Upstream: "origin/dev"}, "fast-forward 'dev' to origin/dev"},
	}
	for _, tc := range cases {
		if got := updateFFTooltip(tc.branch); !strings.Contains(got, tc.want) {
			t.Errorf("tooltip(%+v) = %q, want containing %q", tc.branch, got, tc.want)
		}
	}
}
