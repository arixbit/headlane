package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// mergeConflictApp builds main vs feature conflicting on README.md
// and merges, leaving the app mid-merge with one conflict.
func mergeConflictApp(t *testing.T) (string, *App, *ui.Tester) {
	t.Helper()
	dir := makeBranchRepo(t)
	runGit(t, dir, "switch", "feature")
	writeFile(t, dir, "README.md", "# feature\n")
	runGit(t, dir, "commit", "-am", "feature readme")
	runGit(t, dir, "switch", "main")
	writeFile(t, dir, "README.md", "# main\n")
	runGit(t, dir, "commit", "-am", "main readme")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.doMerge("feature")
	waitIdle(t, tt, a)
	if a.opState.Peek() != "merge" || a.conflictCount() != 1 {
		t.Fatalf("setup: opState=%q conflicts=%d err=%q",
			a.opState.Peek(), a.conflictCount(), a.errMsg.Peek())
	}
	return dir, a, tt
}

func TestMergeToolResolveApplyContinue(t *testing.T) {
	dir, a, tt := mergeConflictApp(t)
	tt.Frame()
	if !tt.HasText("Resolve Conflicts…") {
		t.Fatalf("banner merge-tool entry missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Resolve Conflicts…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"Conflicts", "README.md", "content",
		"Accept Yours", "Accept Theirs", "Merge…"} {
		if !tt.HasText(want) {
			t.Errorf("conflicts dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Merge README.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.mergeOpen.Peek() {
		t.Fatal("merge editor did not open")
	}
	for _, want := range []string{"Merge: README.md", "1 unresolved conflict(s)",
		"Result (editable)", "Accept Left Chunk", "Accept Both",
		"Accept Right Chunk", "Apply"} {
		if !tt.HasText(want) {
			t.Errorf("merge editor missing %q; texts=%q", want, tt.Texts())
		}
	}
	if !strings.Contains(a.mergeDetail.OursLabel, "main") ||
		!strings.Contains(a.mergeDetail.TheirsLabel, "feature") {
		t.Errorf("pane labels = %q / %q", a.mergeDetail.OursLabel, a.mergeDetail.TheirsLabel)
	}
	if a.mergeLeft.Buffer.String() != "# main\n" ||
		a.mergeRight.Buffer.String() != "# feature\n" {
		t.Errorf("panes = %q / %q", a.mergeLeft.Buffer.String(), a.mergeRight.Buffer.String())
	}
	// Accept both sides of the chunk, then Apply.
	if err := tt.Click("Accept Both"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.unresolved() != 0 {
		t.Fatalf("unresolved = %d after accept both; center=%q",
			a.unresolved(), a.mergeCenter.Buffer.String())
	}
	if err := tt.Click("Apply"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" && !strings.Contains(a.errMsg.Peek(), "CONFLICT") {
		t.Fatalf("apply error: %s", a.errMsg.Peek())
	}
	if a.conflictCount() != 0 {
		t.Fatalf("conflicts=%d after apply", a.conflictCount())
	}
	data, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(data) != "# main\n# feature\n" {
		t.Errorf("README after apply = %q", data)
	}
	// Banner now offers Continue as the obvious next step.
	tt.Frame()
	if !tt.HasText("conflicts resolved; Continue to finish") {
		t.Errorf("banner after resolve missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Continue"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.opState.Peek() != "" {
		t.Errorf("opState=%q after continue", a.opState.Peek())
	}
}

func TestMergeToolCancelLeavesFileUntouched(t *testing.T) {
	dir, a, tt := mergeConflictApp(t)
	before, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	a.openMerge("README.md")
	tt.Frame()
	// Edit the center, then Cancel: disk must not change.
	a.mergeCenter.Buffer.Set("hand edit that must not land\n")
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	after, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(before) != string(after) {
		t.Errorf("cancel changed the file: %q -> %q", before, after)
	}
	if a.conflictCount() != 1 {
		t.Errorf("conflicts=%d after cancel, want still 1", a.conflictCount())
	}
}

func TestMergeToolApplyWithMarkersAsks(t *testing.T) {
	dir, a, tt := mergeConflictApp(t)
	a.openMerge("README.md")
	tt.Frame()
	if err := tt.Click("Apply"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.mergeApplyOpen.Peek() {
		t.Fatal("apply with markers should ask first")
	}
	if !tt.HasText("Apply with 1 unresolved conflict(s)?") {
		t.Errorf("confirm missing; texts=%q", tt.Texts())
	}
	// Cancel the confirm: still conflicted, file still has markers.
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	data, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if !strings.Contains(string(data), "<<<<<<<") || a.conflictCount() != 1 {
		t.Errorf("after confirm-cancel: data=%q conflicts=%d", data, a.conflictCount())
	}
}

func TestMergeToolAcceptTheirsWholeFile(t *testing.T) {
	dir, a, tt := mergeConflictApp(t)
	a.openConflicts()
	tt.Frame()
	if err := tt.Click("Accept Theirs README.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.acceptOpen.Peek() {
		t.Fatal("accept-side confirm did not open")
	}
	// The confirm names the winning and discarded sides.
	found := false
	for _, text := range tt.Texts() {
		if strings.Contains(text, "feature") && strings.Contains(text, "README.md") {
			found = true
		}
	}
	if !found {
		t.Errorf("confirm does not name the side; texts=%q", tt.Texts())
	}
	if err := tt.Click("Accept"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	data, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(data) != "# feature\n" {
		t.Errorf("README after accept theirs = %q", data)
	}
	if a.conflictCount() != 0 {
		t.Errorf("conflicts=%d after accept theirs", a.conflictCount())
	}
}

func TestMergeToolChangesRowEntry(t *testing.T) {
	_, a, tt := mergeConflictApp(t)
	tt.Frame()
	if err := tt.Click("Resolve conflict README.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.mergeOpen.Peek() || a.mergeDetail.Path != "README.md" {
		t.Errorf("Changes-row Resolve… did not open the editor: open=%v path=%q",
			a.mergeOpen.Peek(), a.mergeDetail.Path)
	}
}
