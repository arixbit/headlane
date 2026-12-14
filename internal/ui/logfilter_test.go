package mainpage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo/ui"
)

// TestMain keeps every UI test out of the developer's real
// settings file: HEADLANE_CONFIG points at a throwaway path.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "headlane-ui-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("HEADLANE_CONFIG", filepath.Join(dir, "settings.json"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func subjects(commits []git.Commit) []string {
	var out []string
	for _, c := range commits {
		out = append(out, c.Subject)
	}
	return out
}

func TestFilterCommitsTextBranchAuthorDate(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	commits := []git.Commit{
		{Hash: "c3", Short: "c3", Subject: "feature work", Author: "bob",
			Date: now, Parents: []string{"c1"}},
		{Hash: "c2", Short: "c2", Subject: "main work", Body: "needle in body",
			Author: "alice", Date: now.AddDate(0, 0, -40), Parents: []string{"c1"}},
		{Hash: "c1", Short: "c1", Subject: "first", Author: "alice",
			Date: now.AddDate(0, 0, -100)},
		{Hash: "s1", Short: "s1", Subject: "WIP stash", Author: "alice",
			Date: now, Parents: []string{"c2"}, StashRef: "stash@{0}"},
	}
	branches := git.BranchList{Local: []git.Branch{
		{Name: "main", Head: "c2"}, {Name: "feature", Head: "c3"},
	}}
	cases := []struct {
		name string
		f    logFilter
		want []string
	}{
		{"text subject", logFilter{query: "FEATURE"}, []string{"feature work"}},
		{"text body", logFilter{query: "needle"}, []string{"main work"}},
		{"text hash", logFilter{query: "c1"}, []string{"first"}},
		{"text stash ref", logFilter{query: "stash@{0}"}, []string{"WIP stash"}},
		{"branch main keeps stash on its base", logFilter{branch: "main"},
			[]string{"main work", "first", "WIP stash"}},
		{"branch feature", logFilter{branch: "feature"},
			[]string{"feature work", "first"}},
		{"author", logFilter{author: "bob"}, []string{"feature work"}},
		{"date 30d", logFilter{date: "Last 30 days"},
			[]string{"feature work", "WIP stash"}},
		{"combined", logFilter{branch: "main", author: "alice", query: "work"},
			[]string{"main work"}},
		{"vanished branch matches nothing", logFilter{branch: "gone"}, nil},
	}
	for _, tc := range cases {
		got := subjects(filterCommits(commits, branches, tc.f, now))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The toolbar filters the real Log, counts results, draws graph
// nodes only while filtered, and clearing restores everything.
func TestLogToolbarFiltersRealRepo(t *testing.T) {
	a := NewApp(makeBranchRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	// No Branch:/User:/Date: text labels: they pushed the toolbar
	// past the Log pane width at the default frame (Mac check
	// 2026-12-13); the selects carry accessible labels instead.
	if !tt.HasText("Regex") || !tt.HasText("Case") || !tt.HasText("Go to hash or ref") {
		t.Fatalf("filter toolbar missing; texts=%q", tt.Texts())
	}
	for _, label := range []string{"Regex search", "Case-sensitive search"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if !a.logRegex.Peek() || !a.logCase.Peek() {
		t.Fatal("Log search modes did not toggle")
	}
	a.clearLogFilter()
	tt.Frame()
	total := len(a.commits.Peek())

	a.logQuery.Set("feature")
	tt.Frame()
	if got := subjects(a.filtered()); !slices.Equal(got, []string{"feature commit"}) {
		t.Fatalf("text filter = %v", got)
	}
	if !tt.HasText("1 matches in full history") && total == 3 {
		t.Errorf("result count missing; texts=%q", tt.Texts())
	}
	for _, row := range a.displayRows() {
		if row.valid {
			t.Error("filtered graph row claims valid lanes; want nodes only")
		}
	}

	a.clearLogFilter()
	a.logBranch.Set("main")
	tt.Frame()
	if got := subjects(a.filtered()); slices.Contains(got, "feature commit") {
		t.Errorf("branch filter kept feature-only commit: %v", got)
	}
	if !slices.Contains(subjects(a.filtered()), "second commit") {
		t.Errorf("branch filter lost main commit: %v", subjects(a.filtered()))
	}

	a.clearLogFilter()
	tt.Frame()
	if len(a.filtered()) != total {
		t.Errorf("clearing filters kept %d of %d", len(a.filtered()), total)
	}
	for _, row := range a.displayRows() {
		if !row.valid {
			t.Error("unfiltered graph should carry lanes again")
		}
	}
}

// A stash entry appears in the Log with its ref, selects into the
// Changed Files, and its context menu is Apply/Pop/Drop — and Pop from
// there actually pops.
func TestStashEntryInLogAndPopFromMenu(t *testing.T) {
	dir := makeBranchRepo(t)
	writeFile(t, dir, "README.md", "# demo\n\nstashed change\n")
	runGit(t, dir, "stash", "push", "-m", "log stash")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)

	var stashRow git.Commit
	for _, c := range a.commits.Peek() {
		if c.StashRef != "" {
			stashRow = c
		}
	}
	if stashRow.Hash == "" {
		t.Fatalf("no stash row in Log; commits=%v", subjects(a.commits.Peek()))
	}
	if len(stashRow.Parents) != 1 {
		t.Errorf("stash parents = %v, want only the base", stashRow.Parents)
	}
	if !tt.HasText("stash@{0}") {
		t.Errorf("stash label missing; texts=%q", tt.Texts())
	}
	// Selecting it loads its files into Changed Files.
	a.selected.Set(stashRow.Hash)
	tt.Frame()
	found := false
	for _, f := range a.commitFiles {
		if f.Path == "README.md" {
			found = true
		}
	}
	if !found {
		t.Errorf("stash Changed Files = %+v, want README.md", a.commitFiles)
	}

	if err := tt.RightClick("log stash"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	for _, want := range []string{"Apply Stash", "Pop Stash", "Drop Stash…"} {
		if !slices.Contains(menu, want) {
			t.Errorf("stash menu %q missing %q", menu, want)
		}
	}
	if slices.Contains(menu, "Cherry-Pick") {
		t.Errorf("stash menu offers commit operations: %q", menu)
	}
	if err := tt.ChooseMenuItem("Pop Stash"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("pop error: %s", a.errMsg.Peek())
	}
	if a.stashCount.Peek() != 0 {
		t.Errorf("stashCount = %d after pop, want 0", a.stashCount.Peek())
	}
	for _, c := range a.commits.Peek() {
		if c.StashRef != "" {
			t.Error("stash row still in Log after pop")
		}
	}
}
