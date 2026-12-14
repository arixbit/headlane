package mainpage

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestToolbarsReachableAtDefaultWidth is the Mac-check
// 2026-12-13 regression: at the default widths the Log
// toolbar's range input was half cut and its path filter
// invisible, and the side-by-side diff toolbar ran ~470px past
// its pane. Every toolbar control must lie inside the window
// (wrapped onto a second row is fine, clipped is not). The
// Rebased frame keeps barWrap/shrinky on every toolbar.
func TestToolbarsReachableAtDefaultWidth(t *testing.T) {
	for _, size := range [][2]float32{{1642, 1015}, {1440, 900}, {1180, 820}, {960, 700}, {800, 600}} {
		a := NewApp(makeChangesRepo(t))
		tt := ui.NewTester(a.View, size[0], size[1])
		tt.Frame()
		logLabels := []string{
			"Branch filter", "User filter", "Date filter",
			"Regex search", "Case-sensitive search",
			"Revision range filter", "Path filter",
			"Go to hash or ref",
			"Commit", "Show Diff", "Add to VCS", "Rollback",
			"Stash Silently", "Group changes by",
			"More commit actions", "Refresh changes",
			"Commit and Push…", "Commit options",
			"Editor tab Log", "Show Branches pane", "Changed Files", "Commit Details", "Commit log",
		}
		for _, label := range logLabels {
			assertReachable(t, tt, label, size[0])
		}
		diff, _ := tt.Find("Show Diff")
		more, _ := tt.Find("More commit actions")
		if diff.Y != more.Y {
			t.Errorf("Commit toolbar wrapped at %v", size)
		}
		push, _ := tt.Find("Commit and Push…")
		gear, _ := tt.Find("Commit options")
		if gear.Y >= push.Y+push.H {
			t.Errorf("Commit footer wrapped at %v", size)
		}
		file, ok := tt.Find("Stage a.txt")
		untracked, _ := tt.Find("Unversioned Files  1")
		if !ok || file.Y+file.H > untracked.Y {
			t.Errorf("First change clipped at %v: %+v, unversioned %+v", size, file, untracked)
		}
		if size[0] == 1440 {
			branch, _ := tt.Find("Branch filter")
			refresh, _ := tt.Find("Refresh log")
			if refresh.Y >= branch.Y+branch.H {
				t.Error("Log filters wrapped at 1440")
			}

			msg, _ := tt.Find("Commit message")
			if msg.H < 226 || msg.H > 230 || msg.W < 425 {
				t.Errorf("Commit message bounds at %v: %+v", size, msg)
			}
		}
		if err := tt.Click("Show Branches pane"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		for _, label := range []string{"Hide Branches pane", "Commit log", "Changed Files", "Commit Details", "Path filter", "Refresh log"} {
			assertReachable(t, tt, label, size[0])
		}
		if err := tt.Click("Hide Branches pane"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		a.toggleLeftTool("project")
		tt.Frame()
		file, ok = tt.Find("Stage a.txt")
		untracked, _ = tt.Find("Unversioned Files  1")
		if !ok || file.Y+file.H > untracked.Y {
			t.Errorf("Stacked Commit clipped at %v: %+v, unversioned %+v", size, file, untracked)
		}
		a.toggleLeftTool("project")
		tt.Frame()
		// Overflow menu items reachable too.
		if err := tt.Click("More commit actions"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		for _, label := range []string{
			"Stash Changes…", "Unstash Changes…",
			"Shelve Changes…", "Unshelve Changes…", "New Changelist…",
		} {
			assertReachable(t, tt, label, size[0])
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		// Side-by-side diff as a full-area editor tab.
		a.openWorkingDiff("a.txt")
		a.diffSplit.Set(true)
		a.applyDiffOptions(false)
		tt.Frame()
		for _, label := range []string{
			"Toggle side-by-side diff", "Intra-line highlight",
			"Whitespace mode", "Soft wrap",
			"Expand unchanged regions",
			"Previous change (Shift+F7)", "Next change (F7)",
			"Open in external diff tool",
			"Unstaged diff, Index to Working Tree",
			"Staged diff, HEAD to Index",
			"Annotate this file", "File history of this file",
			"Close local changes diff",
		} {
			assertReachable(t, tt, label, size[0])
		}
		// Soft wrap defaults on so long lines stay readable in
		// the split pane instead of running off it.
		if !a.diffWrap.Peek() || !a.wdEditor.Wrap {
			t.Errorf("size %v: soft wrap default off (signal=%v editor=%v)",
				size, a.diffWrap.Peek(), a.wdEditor.Wrap)
		}
	}
}

func assertReachable(t *testing.T, tt *ui.Tester, label string, width float32) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Errorf("%q not found", label)
		return
	}
	if r.X < 0 || r.X+r.W > width+0.5 || r.W <= 0 {
		t.Errorf("%q clipped at window width %.0f: rect=%+v", label, width, r)
	}
}
