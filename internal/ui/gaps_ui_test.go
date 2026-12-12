package mainpage

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo/ui"
)

func TestChildOfAndNextConflict(t *testing.T) {
	commits := []git.Commit{
		{Hash: "c3", Parents: []string{"c2"}},
		{Hash: "stash", Parents: []string{"c2"}, StashRef: "stash@{0}"},
		{Hash: "c2", Parents: []string{"c1"}},
		{Hash: "c1"},
	}
	if child, ok := childOf(commits, "c2"); !ok || child.Hash != "c3" {
		t.Errorf("childOf(c2) = %+v, %v; want c3 (stash skipped)", child, ok)
	}
	if _, ok := childOf(commits, "c3"); ok {
		t.Error("childOf(c3) should find nothing")
	}
	remaining := []string{"a.txt", "c.txt"}
	if got := nextConflictPath(remaining, "b.txt"); got != "c.txt" {
		t.Errorf("next after b.txt = %q, want c.txt", got)
	}
	if got := nextConflictPath(remaining, "c.txt"); got != "a.txt" {
		t.Errorf("next after c.txt = %q, want wrap to a.txt", got)
	}
	if got := nextConflictPath([]string{"a.txt"}, "a.txt"); got != "" {
		t.Errorf("next with only itself = %q, want empty", got)
	}
	if got := nextConflictPath(nil, "a.txt"); got != "" {
		t.Errorf("next with none = %q, want empty", got)
	}
}

func TestCRLFBannerTextAndFilterTree(t *testing.T) {
	if got := crlfBannerText(git.CRLFReport{}); got != "" {
		t.Errorf("empty report banner = %q", got)
	}
	got := crlfBannerText(git.CRLFReport{
		AutoCRLF: "true", Files: []string{"a.txt", "b.txt"}})
	if !strings.Contains(got, "2 file(s)") ||
		!strings.Contains(got, "core.autocrlf=true") ||
		!strings.Contains(got, "core.eol=unset") {
		t.Errorf("banner = %q", got)
	}
	tree := []git.TreeEntry{
		{Path: "internal", Dir: true},
		{Path: "internal/git/git.go", Size: 12},
		{Path: "README.md", Size: 9},
	}
	if got := filterTree(tree, "INTERNAL"); len(got) != 2 {
		t.Errorf("filterTree(INTERNAL) = %+v, want dir + file", got)
	}
	if got := filterTree(tree, ""); len(got) != 3 {
		t.Errorf("filterTree(empty) = %+v", got)
	}
}

func TestGraphParentChildNavigation(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	commits := a.commits.Peek()
	if a.selected.Peek() != commits[0].Hash {
		t.Fatalf("selection = %s, want HEAD", a.selected.Peek())
	}
	a.goToParent()
	tt.Frame()
	if a.selected.Peek() != commits[1].Hash {
		t.Fatalf("goToParent selected %s, want first commit", a.selected.Peek())
	}
	a.goToParent() // root: stays, with a note
	if a.selected.Peek() != commits[1].Hash ||
		!strings.Contains(a.opStatus.Peek(), "root commit") {
		t.Errorf("root parent: selected=%s status=%q",
			a.selected.Peek(), a.opStatus.Peek())
	}
	a.goToChild()
	tt.Frame()
	if a.selected.Peek() != commits[0].Hash {
		t.Fatalf("goToChild selected %s, want HEAD", a.selected.Peek())
	}
	a.goToChild() // tip: stays, with a note
	if !strings.Contains(a.opStatus.Peek(), "No child") {
		t.Errorf("tip child status = %q", a.opStatus.Peek())
	}
}

func TestUndoLastCommitDialog(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	head := a.commits.Peek()[0]
	a.openUndoLastCommit(head)
	tt.Frame()
	if !tt.HasText("Undo Last Commit") {
		t.Fatalf("undo dialog missing; texts=%q", tt.Texts())
	}
	a.doUndoLastCommit()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("undo error: %s", a.errMsg.Peek())
	}
	if !strings.Contains(a.msg.Peek(), "second commit") {
		t.Errorf("message draft = %q, want the undone commit's message", a.msg.Peek())
	}
	if len(a.commits.Peek()) != 1 {
		t.Errorf("commits after undo = %d, want 1", len(a.commits.Peek()))
	}
}

func TestRepoAtRevisionAndHistories(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	head := a.commits.Peek()[0]
	a.openRepoAtRevision(head)
	tt.Frame()
	if !tt.HasText("Repository at " + head.Short) {
		t.Fatalf("repo-at-revision dialog missing; texts=%q", tt.Texts())
	}
	found := false
	for _, e := range a.repoRevTree.Peek() {
		if e.Path == "README.md" && !e.Dir {
			found = true
		}
	}
	if !found {
		t.Fatalf("tree = %+v, want README.md", a.repoRevTree.Peek())
	}
	a.openRepoRevFile("README.md")
	if !strings.Contains(a.gapsEditor.Buffer.String(), "# demo") {
		t.Errorf("content at revision = %q", a.gapsEditor.Buffer.String())
	}
	a.repoRevOpen.Set(false)

	a.openDirHistory("internal")
	tt.Frame()
	if len(a.histList.Peek()) != 2 {
		t.Errorf("dir history = %+v, want both commits", a.histList.Peek())
	}
	a.histOpen.Set(false)

	a.openFile("README.md")
	tt.Frame()
	a.openSelectionHistory()
	a.selStart.Set("1")
	a.selEnd.Set("1")
	a.runHistory()
	tt.Frame()
	if len(a.histList.Peek()) == 0 {
		t.Errorf("selection history empty; note=%q", a.histNote.Peek())
	}
	a.selStart.Set("9")
	a.selEnd.Set("2")
	a.runHistory()
	if !strings.Contains(a.histNote.Peek(), "line range") {
		t.Errorf("bad range note = %q", a.histNote.Peek())
	}
}

func TestPushAllUpToHere(t *testing.T) {
	ownEverydayConfig(t)
	bare, one := makeRemoteRepo(t)
	writeFile(t, one, "b.txt", "two\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "second commit")
	writeFile(t, one, "c.txt", "three\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "third commit")
	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	second := a.commits.Peek()[1]
	a.openPushUpTo(second)
	tt.Frame()
	if !tt.HasText("Push All up to Here") {
		t.Fatalf("push-up-to dialog missing; texts=%q", tt.Texts())
	}
	if len(a.pushUpToCommits.Peek()) != 1 {
		t.Fatalf("preview = %+v, want just the second commit",
			a.pushUpToCommits.Peek())
	}
	a.doPushUpTo()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("push up to error: %s", a.errMsg.Peek())
	}
	if got := bareHead(t, bare, "refs/heads/main"); got != second.Hash {
		t.Errorf("remote main = %s, want %s (third stays local)", got, second.Hash)
	}
}

func TestMergeQueueResolvedAndRevert(t *testing.T) {
	ownEverydayConfig(t)
	_, a, tt := mergeConflictApp(t)
	a.openConflicts()
	tt.Frame()
	if !tt.HasText("Apply Non-Conflicting Changes") {
		t.Fatalf("conflicts dialog missing apply-non-conflicting; texts=%q", tt.Texts())
	}
	a.doApplyNonConflicting()
	waitIdle(t, tt, a)
	if a.conflictCount() != 1 {
		t.Fatalf("conflicts after apply-non-conflicting = %d, want 1", a.conflictCount())
	}
	a.conflictsOpen.Set(false)
	a.askAcceptSide("README.md", git.SideOurs)
	a.doAcceptSide()
	waitIdle(t, tt, a)
	if a.conflictCount() != 0 {
		t.Fatalf("conflicts after accept = %d", a.conflictCount())
	}
	if len(a.resolvedList.Peek()) != 1 || a.resolvedList.Peek()[0] != "README.md" {
		t.Fatalf("resolved list = %v", a.resolvedList.Peek())
	}
	a.openConflicts()
	tt.Frame()
	if !tt.HasText("Revert Resolution…") {
		t.Fatalf("resolved section missing; texts=%q", tt.Texts())
	}
	a.askRevertResolution("README.md")
	a.doRevertResolution()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("revert resolution error: %s", a.errMsg.Peek())
	}
	if a.conflictCount() != 1 {
		t.Errorf("conflicts after revert = %d, want 1", a.conflictCount())
	}
	if len(a.resolvedList.Peek()) != 0 {
		t.Errorf("resolved list after revert = %v", a.resolvedList.Peek())
	}
}

func TestWindowStateRoundTrip(t *testing.T) {
	t.Setenv("HEADLANE_CONFIG", filepath.Join(t.TempDir(), "settings.json"))
	dir := makeRepo(t)
	a := NewApp(dir)
	first := a.commits.Peek()[1]
	a.leftW.Set(512)
	a.leftSplit.Set(40)
	a.rightPct.Set(55)
	a.detailPct.Set(65)
	a.leaf.Set("README.md")
	a.selected.Set(first.Hash)
	a.NoteWindowSize(1400, 900)
	a.SaveWindowState()

	b := NewApp(dir)
	if b.leftW.Peek() != 512 || b.leftSplit.Peek() != 40 ||
		b.rightPct.Peek() != 55 || b.detailPct.Peek() != 65 {
		t.Errorf("layout restored = %v/%v/%v/%v",
			b.leftW.Peek(), b.leftSplit.Peek(), b.rightPct.Peek(), b.detailPct.Peek())
	}
	if b.leaf.Peek() != "README.md" {
		t.Errorf("leaf restored = %q", b.leaf.Peek())
	}
	if b.selected.Peek() != first.Hash {
		t.Errorf("selected restored = %s, want %s", b.selected.Peek(), first.Hash)
	}
	if w, h := b.WindowSize(); w != 1400 || h != 900 {
		t.Errorf("window size restored = %dx%d", w, h)
	}
}
