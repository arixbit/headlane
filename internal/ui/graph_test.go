package mainpage

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// makeBranchedRepo: main with a merged feature branch and an
// unmerged side tip, so the Log spans branches and needs lanes.
func makeBranchedRepo(t *testing.T) string {
	t.Helper()
	dir := makeRepo(t) // main: first, second; README modified
	runGit(t, dir, "checkout", "-b", "feature", "HEAD~1")
	writeFile(t, dir, "feature.txt", "f\n")
	runGit(t, dir, "add", "feature.txt")
	runGit(t, dir, "commit", "-m", "feature work")
	runGit(t, dir, "checkout", "main")
	runGit(t, dir, "merge", "--no-ff", "-m", "merge feature", "feature")
	runGit(t, dir, "checkout", "-b", "side")
	writeFile(t, dir, "side.txt", "s\n")
	runGit(t, dir, "add", "side.txt")
	runGit(t, dir, "commit", "-m", "side work")
	runGit(t, dir, "checkout", "main")
	return dir
}

func TestGraphLanesInLog(t *testing.T) {
	a := NewApp(makeBranchedRepo(t))
	if a.errMsg.Peek() != "" {
		t.Fatalf("unexpected error: %s", a.errMsg.Peek())
	}
	// Log spans all branches: side tip and feature work are in.
	subjects := map[string]bool{}
	for _, c := range a.commits.Peek() {
		subjects[c.Subject] = true
	}
	for _, want := range []string{
		"first commit", "second commit", "feature work",
		"merge feature", "side work",
	} {
		if !subjects[want] {
			t.Errorf("log missing %q; got %v", want, subjects)
		}
	}
	if !a.graphLayout.Valid || a.graphLayout.Lanes < 2 {
		t.Fatalf("layout valid=%v lanes=%d, want valid multi-lane",
			a.graphLayout.Valid, a.graphLayout.Lanes)
	}
	// HEAD (merge commit) is selected by default, in lane 0.
	if a.selected.Peek() != a.repo.Head {
		t.Errorf("selected = %s, want HEAD %s", a.selected.Peek(), a.repo.Head)
	}
	rows := a.displayRows()
	for _, r := range rows {
		if r.commit.Hash == a.repo.Head && (r.row.Node != 0 || !r.row.Head) {
			t.Errorf("HEAD row node=%d head=%v, want lane 0 marked",
				r.row.Node, r.row.Head)
		}
		if len(r.commit.Parents) > 1 && len(r.row.Segs) < 2 {
			t.Errorf("merge row segs = %+v, want edges to both parents", r.row.Segs)
		}
	}
	tt := ui.NewTester(a.View, 1642, 1015)
	if !tt.HasText("Graph") || !tt.HasText("merge feature") {
		t.Errorf("log graph header/merge missing; texts=%q", tt.Texts())
	}
	if tt.HasText("●─") {
		t.Error("character placeholder still shown")
	}
	// Column auto-fits lanes: wider than the linear minimum.
	if w := a.tableLayout.Peek().Widths["Graph"]; w != graphColumnWidth(a.graphLayout.Lanes) || w <= 36 {
		t.Errorf("graph column width = %v for %d lanes", w, a.graphLayout.Lanes)
	}
}

func TestGraphSortValidity(t *testing.T) {
	a := NewApp(makeBranchedRepo(t))
	// Default and date-descending keep edges.
	for _, order := range []ui.SortOrder{
		{}, {Column: "Date", Descending: true},
	} {
		a.sort.Set(order)
		for _, r := range a.displayRows() {
			if !r.valid {
				t.Errorf("sort %+v should keep graph valid", order)
				break
			}
		}
	}
	// A sort that puts a parent above its child (here Description;
	// date-ascending does the same once dates differ): nodes only.
	a.sort.Set(ui.SortOrder{Column: "Description"})
	for _, r := range a.displayRows() {
		if r.valid {
			t.Fatal("parent-above-child sort must invalidate graph edges")
		}
	}
}

func TestGraphColumnWidthBounds(t *testing.T) {
	if w := graphColumnWidth(1); w != 36 {
		t.Errorf("1 lane width = %v, want 36", w)
	}
	if w := graphColumnWidth(4); w != 66 {
		t.Errorf("4 lanes width = %v, want 66", w)
	}
	if w := graphColumnWidth(100); w != 240 {
		t.Errorf("100 lanes width = %v, want capped 240", w)
	}
}
