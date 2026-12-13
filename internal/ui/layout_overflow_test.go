package mainpage

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestToolbarsReachableAtDefaultWidth is the Mac-check
// 2026-12-13 regression: at the default three-pane widths the
// Log toolbar's range input was half cut and its path filter
// invisible, and the side-by-side diff toolbar ran ~470px past
// the inspector. Every toolbar control must lie inside the
// window (wrapped onto a second row is fine, clipped is not).
func TestToolbarsReachableAtDefaultWidth(t *testing.T) {
	for _, size := range [][2]float32{{1642, 1015}, {1180, 820}} {
		a := NewApp(makeChangesRepo(t))
		tt := ui.NewTester(a.View, size[0], size[1])
		tt.Frame()
		logLabels := []string{
			"Branch filter", "User filter", "Date filter",
			"Regex search", "Case-sensitive search",
			"Revision range filter", "Path filter",
			"Go to hash or ref",
			"Commit", "Stash Changes", "Unstash Changes",
			"Shelve Changes", "Unshelve Changes",
			"Refresh changes", "New Changelist",
			"Commit and Push…", "Commit options",
		}
		for _, label := range logLabels {
			assertReachable(t, tt, label, size[0])
		}
		// Side-by-side diff in the inspector (the narrow pane).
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
