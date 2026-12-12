package mainpage

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestFakeCommits10k(t *testing.T) {
	start := time.Now()
	commits := fakeCommits(10000)
	elapsed := time.Since(start)
	t.Logf("fakeCommits(10000) took %s", elapsed)
	if len(commits) != 10000 {
		t.Fatalf("len = %d, want 10000", len(commits))
	}
	if elapsed > time.Second {
		t.Fatalf("constructing 10k commits took %s, want < 1s", elapsed)
	}
}

func TestMainPageElements(t *testing.T) {
	a := NewApp()
	start := time.Now()
	tt := ui.NewTester(a.View, 1642, 1015)
	t.Logf("first headless frame (1642x1015, 10k-row table) took %s, built texts=%d", time.Since(start), len(tt.Texts()))
	start = time.Now()
	tt.Frame()
	t.Logf("warm headless frame took %s", time.Since(start))
	for _, want := range []string{
		"Commit", "Project", "Log", "Changes", "Commit Details",
		"10000 commits", "Commit and Push…", "main.go   M", "README.md   M↓",
	} {
		if !tt.HasText(want) {
			t.Errorf("missing text %q; texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText(a.commits[9999].subject) {
		t.Errorf("last of 10k rows was built; table is not virtualizing")
	}
}

func TestLogKeyboardSelection(t *testing.T) {
	a := NewApp()
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("main  " + a.commits[0].subject); err != nil {
		t.Logf("click first row failed (%v); trying Down key directly", err)
	}
	before := a.selected.Peek()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	t.Logf("selected before=%d after Down=%d", before, a.selected.Peek())
	if a.selected.Peek() != before+1 {
		t.Fatalf("Down did not move selection: before=%d after=%d", before, a.selected.Peek())
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if a.selected.Peek() != before {
		t.Fatalf("Up did not move selection back: got %d want %d", a.selected.Peek(), before)
	}
}

func TestSortReorders(t *testing.T) {
	a := NewApp()
	a.sort.Set(ui.SortOrder{Column: "Author"})
	rows := a.sorted()
	for i := 1; i < len(rows); i++ {
		if rows[i-1].author > rows[i].author {
			t.Fatalf("rows not sorted by author at %d", i)
		}
	}
}
