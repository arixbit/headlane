package mainpage

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// twoHunkRepo builds a repo whose README.md has two staged hunks
// far enough apart to stay separate, working tree matching index.
func twoHunkRepo(t *testing.T) string {
	t.Helper()
	dir := makeRepo(t)
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	writeFile(t, dir, "README.md", strings.Join(lines, "\n")+"\n")
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "thirty lines")
	lines[1] = "line 2 staged"
	lines[27] = "line 28 staged"
	writeFile(t, dir, "README.md", strings.Join(lines, "\n")+"\n")
	runGit(t, dir, "add", "README.md")
	return dir
}

func TestThreePaneUnstageHunk(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(twoHunkRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openThreePane("README.md")
	tt.Frame()
	if !a.tpOpen.Peek() {
		t.Fatalf("three-pane dialog missing; err=%s", a.errMsg.Peek())
	}
	if got := a.tpStagedHunkRows(); len(got) != 2 {
		t.Fatalf("staged hunk rows = %v, want 2 hunks", got)
	}
	if got := a.tpHunkRows(); len(got) != 0 {
		t.Fatalf("unstaged hunk rows = %v, want none (all staged)", got)
	}
	if !tt.HasText("Unstage hunk:") {
		t.Errorf("unstage hunk row missing; texts=%q", tt.Texts())
	}

	// Unstage the first hunk only: the index keeps the second,
	// the working tree keeps both, panes reload from git truth.
	a.tpUnstageHunk(0)
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("unstage hunk error: %s", a.errMsg.Peek())
	}
	index := a.tpStaged.Buffer.String()
	if strings.Contains(index, "line 2 staged") ||
		!strings.Contains(index, "line 28 staged") {
		t.Errorf("index pane after unstage hunk 1:\n%s", index)
	}
	working := a.tpWorking.Buffer.String()
	if !strings.Contains(working, "line 2 staged") ||
		!strings.Contains(working, "line 28 staged") {
		t.Errorf("working pane must be untouched by unstage:\n%s", working)
	}
	if got := a.tpStagedHunkRows(); len(got) != 1 {
		t.Errorf("staged hunk rows after unstage = %v, want 1", got)
	}
	if got := a.tpHunkRows(); len(got) != 1 {
		t.Errorf("unstaged hunk rows after unstage = %v, want 1", got)
	}
	if !a.tpOpen.Peek() {
		t.Error("three-pane dialog should stay open after unstage hunk")
	}

	// Stage it back through the stage-hunk button path (the
	// per-hunk fingerprint, not the whole patch's).
	a.tpStageHunk(0)
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stage hunk error: %s", a.errMsg.Peek())
	}
	if !strings.Contains(a.tpStaged.Buffer.String(), "line 2 staged") {
		t.Errorf("index pane after re-stage:\n%s", a.tpStaged.Buffer.String())
	}
	if got := a.tpStagedHunkRows(); len(got) != 2 {
		t.Errorf("staged hunk rows after re-stage = %v, want 2", got)
	}
}

// A stale fingerprint (the staged diff moved since the buttons
// were drawn) refuses and leaves the index exactly as it was.
func TestThreePaneUnstageHunkStaleFingerprint(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(twoHunkRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openThreePane("README.md")
	tt.Frame()
	if got := a.tpStagedHunkRows(); len(got) != 2 {
		t.Fatalf("staged hunk rows = %v, want 2", got)
	}
	a.d6s().tpStagedDiff.Hunks[0].Fingerprint = "stale"
	a.tpUnstageHunk(0)
	waitIdle(t, tt, a)
	if !strings.Contains(a.errMsg.Peek(), "changed since this diff") {
		t.Fatalf("err = %q, want fingerprint refusal", a.errMsg.Peek())
	}
	if !strings.Contains(a.tpStaged.Buffer.String(), "line 2 staged") {
		t.Errorf("index pane changed despite refusal:\n%s",
			a.tpStaged.Buffer.String())
	}
	// Out-of-range indices are a no-op, not a panic or an op.
	a.errMsg.Set("")
	a.tpUnstageHunk(99)
	a.tpStageHunk(-1)
	tt.Frame()
	if a.busy.Peek() || a.errMsg.Peek() != "" {
		t.Errorf("out-of-range hunk index ran something: busy=%v err=%q",
			a.busy.Peek(), a.errMsg.Peek())
	}
}

func TestShouldOfferIndex(t *testing.T) {
	cases := []struct {
		total     int
		hasIndex  bool
		dismissed bool
		want      bool
	}{
		{0, false, false, false},
		{indexOfferThreshold - 1, false, false, false},
		{indexOfferThreshold, false, false, true},
		{50000, false, false, true},
		{50000, true, false, false},  // already built (fresh or stale)
		{50000, false, true, false},  // dismissed
		{300000, false, false, true}, // engine cap, inclusive
		{300001, false, false, false},
	}
	for _, c := range cases {
		if got := shouldOfferIndex(c.total, c.hasIndex, c.dismissed); got != c.want {
			t.Errorf("shouldOfferIndex(%d, %v, %v) = %v, want %v",
				c.total, c.hasIndex, c.dismissed, got, c.want)
		}
	}
}

func TestIndexOfferDismissalPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "index-offer-dismissed.json")
	if got := loadIndexOfferDismissed(path); len(got) != 0 {
		t.Errorf("missing file = %v, want empty", got)
	}
	dismissed := map[string]bool{"/repo/a": true, "/repo/b": true}
	if err := saveIndexOfferDismissed(path, dismissed); err != nil {
		t.Fatal(err)
	}
	got := loadIndexOfferDismissed(path)
	if !got["/repo/a"] || !got["/repo/b"] || len(got) != 2 {
		t.Errorf("roundtrip = %v", got)
	}
	if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadIndexOfferDismissed(path); len(got) != 0 {
		t.Errorf("corrupt file = %v, want empty (ask again)", got)
	}
	if err := saveIndexOfferDismissed("", dismissed); err != nil {
		t.Errorf("empty path save = %v, want nil (session only)", err)
	}
}

// pumpOffer frames until the banner shows or the deadline
// passes; the eligibility check runs off the UI thread.
func pumpOffer(t *testing.T, tt *ui.Tester, a *App, want bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if a.d6s().offerVisible.Peek() == want {
			// A few more frames so a late async result that
			// would flip it back gets its chance.
			for i := 0; i < 5; i++ {
				tt.Frame()
				time.Sleep(10 * time.Millisecond)
			}
			if a.d6s().offerVisible.Peek() == want {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("offer visible = %v, want %v", a.d6s().offerVisible.Peek(), want)
}

// bigRepo builds a repository just over the engine's
// large-history threshold via fast-import (20k empty-ish
// commits in about a second).
func bigRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	var b strings.Builder
	b.WriteString("blob\nmark :1\ndata 3\nhi\n")
	for i := 1; i <= 20001; i++ {
		msg := fmt.Sprintf("commit %d\n", i)
		fmt.Fprintf(&b, "commit refs/heads/main\nmark :%d\n"+
			"author alice <alice@example.com> 1700000000 +0000\n"+
			"committer alice <alice@example.com> 1700000000 +0000\n"+
			"data %d\n%s", i+1, len(msg), msg)
		if i == 1 {
			b.WriteString("M 100644 :1 README.md\n")
		}
		b.WriteString("\n")
	}
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(b.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fast-import: %v\n%s", err, out)
	}
	return dir
}

func TestIndexOfferBannerBuildAndDismiss(t *testing.T) {
	ownEverydayConfig(t)
	small := NewApp(makeRepo(t)) // 2 commits: below the threshold
	ts := ui.NewTester(small.View, 1642, 1015)
	ts.Frame()
	if small.d6s().offerVisible.Peek() {
		t.Fatal("offer shown for a 2-commit repository")
	}

	// A large history with no index offers the build on open.
	dir := bigRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	pumpOffer(t, tt, a, true)
	if !tt.HasText("Build search index") ||
		!tt.HasText("Don't ask again for this repository") {
		t.Errorf("offer banner buttons missing; texts=%q", tt.Texts())
	}
	if a.d6s().offerTotal < indexOfferThreshold {
		t.Errorf("offer total = %d, want >= %d",
			a.d6s().offerTotal, indexOfferThreshold)
	}

	// Building from the banner records the opt-in and builds.
	a.buildIndexFromOffer()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("build from offer: %s", a.errMsg.Peek())
	}
	if !a.d4s().settings.LogIndexOptIn {
		t.Error("build from offer did not record the index opt-in")
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	stats, fresh, err := a.repo.SearchIndexStatus(ctx)
	cancel()
	if err != nil || !fresh || stats.Commits == 0 {
		t.Fatalf("index status after build: %+v fresh=%v err=%v",
			stats, fresh, err)
	}
	// With a fresh index, reopening does not offer again.
	b := NewApp(dir)
	tb := ui.NewTester(b.View, 1642, 1015)
	pumpOffer(t, tb, b, false)

	// Delete the index: the offer returns, and "Don't ask
	// again" persists per repository across apps.
	ctx, cancel = context.WithTimeout(context.Background(), loadTimeout)
	if err := b.repo.DeleteSearchIndex(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	c := NewApp(dir)
	tc := ui.NewTester(c.View, 1642, 1015)
	pumpOffer(t, tc, c, true)
	c.dismissIndexOfferForever()
	if c.d6s().offerVisible.Peek() {
		t.Fatal("banner still visible after dismiss-forever")
	}
	if !loadIndexOfferDismissed(indexOfferDismissedPath())[c.repo.Root] {
		t.Fatal("dismissal not persisted for the repository root")
	}
	d := NewApp(dir)
	td := ui.NewTester(d.View, 1642, 1015)
	pumpOffer(t, td, d, false)

	// "Not now" hides for the session only and does not
	// persist: with the dismissal file removed the offer
	// returns for a fresh app, and Not now leaves no record.
	if err := os.Remove(indexOfferDismissedPath()); err != nil {
		t.Fatal(err)
	}
	e := NewApp(dir)
	te := ui.NewTester(e.View, 1642, 1015)
	pumpOffer(t, te, e, true)
	e.dismissIndexOfferSession()
	if e.d6s().offerVisible.Peek() {
		t.Fatal("banner still visible after Not now")
	}
	if loadIndexOfferDismissed(indexOfferDismissedPath())[e.repo.Root] {
		t.Error("Not now must not persist the dismissal")
	}
}

// The Unshelve dialog carries Export…/Import…, and exporting
// onto an existing file asks before writing anything.
func TestShelfExportImportButtonsAndOverwriteConfirm(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openUnshelve()
	tt.Frame()
	if !tt.HasText("Export…") || !tt.HasText("Import…") {
		t.Fatalf("export/import buttons missing; texts=%q", tt.Texts())
	}
	existing := filepath.Join(t.TempDir(), "old.shelf")
	if err := os.WriteFile(existing, []byte("earlier export"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.confirmExportShelf(existing, "shelf-id", "my shelf")
	tt.Frame()
	if !a.d6s().exportConfirmOpen.Peek() {
		t.Fatal("overwrite confirmation did not open")
	}
	if data, _ := os.ReadFile(existing); string(data) != "earlier export" {
		t.Errorf("existing export touched before confirmation: %q", data)
	}
	a.d6s().exportConfirmOpen.Set(false)

	// Real roundtrip through the injected pickers: shelve the
	// modified README, export it, import it back as a second
	// shelf, selected in the still-open dialog.
	a.openShelve(a.tracked.Peek())
	a.shelveName.Set("parked export")
	a.confirmShelve()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("shelve: %s", a.errMsg.Peek())
	}
	a.openUnshelve()
	tt.Frame()
	if len(a.shelfList.Peek()) != 1 {
		t.Fatalf("shelves = %+v, want 1", a.shelfList.Peek())
	}
	archive := filepath.Join(t.TempDir(), "parked.headlane-shelf.zip")
	a.saveFile = func(title, defaultName string) (string, error) {
		if !strings.HasSuffix(defaultName, ".headlane-shelf.zip") {
			t.Errorf("export default name = %q", defaultName)
		}
		return archive, nil
	}
	a.exportSelectedShelf()
	// The save picker runs off the UI thread and posts back, so
	// busy alone does not cover the whole export; wait for the
	// archive itself, then for the op to settle.
	deadline := time.Now().Add(30 * time.Second)
	for {
		tt.Frame()
		if _, err := os.Stat(archive); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("export never wrote %s (err=%s)", archive, a.errMsg.Peek())
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("export: %s", a.errMsg.Peek())
	}
	if info, err := os.Stat(archive); err != nil || info.Size() == 0 {
		t.Fatalf("archive missing/empty: %v", err)
	}
	a.pickFile = func(title string) (string, error) { return archive, nil }
	a.importShelf()
	deadline = time.Now().Add(30 * time.Second)
	for len(a.shelfList.Peek()) != 2 {
		tt.Frame()
		if time.Now().After(deadline) {
			t.Fatalf("import never landed (err=%s shelves=%+v)",
				a.errMsg.Peek(), a.shelfList.Peek())
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("import: %s", a.errMsg.Peek())
	}
	if len(a.shelfList.Peek()) != 2 {
		t.Fatalf("shelves after import = %+v, want 2", a.shelfList.Peek())
	}
	if a.selectedShelf().Name != "parked export" {
		t.Errorf("selected shelf after import = %q", a.selectedShelf().Name)
	}
}
