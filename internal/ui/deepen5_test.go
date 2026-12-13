package mainpage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDeepen5SettingsCollectAndPersist(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	_ = ui.NewTester(a.View, 1642, 1015)
	a.openSettings()
	d := a.d5s()
	d.confirmForce.Set(false)
	d.fetchPrune.Set(true)
	d.pushTags.Set("All")
	d.cleanup.Set("Verbatim")
	d.graphTheme.Set("Colorblind")
	d.refStyle.Set("Bracket")
	d.showAuthor.Set(false)
	d.density.Set("Compact")
	d.tabWidth.Set("2")
	a.confirmSettings()
	st := a.d5s().settings
	if st.ConfirmForcePush || !st.FetchPruneDefault ||
		st.PushTagsDefault != "all" || st.CommitCleanup != "verbatim" ||
		st.GraphColorTheme != "colorblind" || st.RefLabelStyle != "bracket" ||
		st.LogShowAuthor || st.RowDensity != "compact" || st.DiffTabWidth != 2 {
		t.Fatalf("collected settings: %+v", st)
	}
	if got := st.RefLabel("refs/heads/main"); got != "[main]" {
		t.Errorf("RefLabel = %q", got)
	}
	// Persisted: a fresh app on the same config reads them back,
	// and deepen4's block survives alongside.
	b := NewApp(a.dir)
	if b.d5s().settings.ConfirmForcePush ||
		b.d5s().settings.GraphColorTheme != "colorblind" {
		t.Errorf("deepen5 not persisted: %+v", b.d5s().settings)
	}
	if b.d4s().settings.ProtectedMode == "" {
		t.Error("deepen4 block lost")
	}
}

func TestDeepen5ConfirmTogglesAndLayout(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	runGit(t, dir, "branch", "feature")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	// Delete confirmation off: safe delete runs immediately.
	a.d5s().settings.ConfirmDeleteBranch = false
	a.openDelete("feature", false)
	waitIdle(t, tt, a)
	if a.deleteOpen.Peek() {
		t.Fatal("delete dialog should be skipped")
	}
	if out := gitOut(t, dir, "branch", "--list", "feature"); strings.TrimSpace(out) != "" {
		t.Errorf("feature branch still exists: %q", out)
	}
	// Per-repo layout: save outgoing, restore incoming.
	a.leftSplit.Set(33)
	a.rememberRepoLayout("/elsewhere")
	if got := a.d5s().settings.RepoLayouts[a.repo.Root].LeftSplit; got != 33 {
		t.Errorf("layout not remembered: %v", got)
	}
	a.leftSplit.Set(54)
	a.rememberRepoLayout(a.repo.Root)
	if a.leftSplit.Peek() != 33 {
		t.Errorf("layout not restored: %v", a.leftSplit.Peek())
	}
}

func TestDeepen5ThreePaneEditAndRebasePreview(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	runGit(t, dir, "add", "README.md")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openThreePane("README.md")
	tt.Frame()
	if !a.tpOpen.Peek() || a.tpWorking.ReadOnly {
		t.Fatalf("three-pane: open=%v workingReadOnly=%v err=%s",
			a.tpOpen.Peek(), a.tpWorking.ReadOnly, a.errMsg.Peek())
	}
	a.tpWorking.Buffer.Reset("# edited in pane\n")
	a.tpSaveWorking()
	waitIdle(t, tt, a)
	got, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(got) != "# edited in pane\n" {
		t.Errorf("working pane save: %q err=%s", got, a.errMsg.Peek())
	}
	// Rebase preview renders resulting order with drop/fold marks.
	var head string
	for _, c := range a.commits.Peek() {
		if c.Subject == "second commit" {
			head = c.Hash
		}
	}
	var first string
	for _, c := range a.commits.Peek() {
		if c.Subject == "first commit" {
			first = c.Hash
		}
	}
	for _, c := range a.commits.Peek() {
		if c.Hash == first {
			a.openInteractiveRebase(c, false)
		}
	}
	tt.Frame()
	preview := a.rebasePreviewText()
	if !strings.Contains(preview, "first commit") ||
		!strings.Contains(preview, "second commit") {
		t.Errorf("preview: %q (head %s)", preview, head)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}
