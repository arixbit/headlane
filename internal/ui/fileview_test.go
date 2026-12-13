package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// makeFileViewRepo mirrors the engine blame fixture: alice creates
// old.txt, bob renames/edits to new.txt, one uncommitted line.
func makeFileViewRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	writeFile(t, dir, "old.txt", "one\ntwo\nthree\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "first")
	runGit(t, dir, "mv", "old.txt", "new.txt")
	writeFile(t, dir, "new.txt", "one\nTWO\nthree\nfour\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "second")
	writeFile(t, dir, "new.txt", "one\nTWO\nthree\nfour\nfive uncommitted\n")
	return dir
}

// waitFileView pumps frames until the async file-view load lands.
func waitFileView(t *testing.T, tt *ui.Tester, a *App) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for a.fvLoading.Peek() {
		if time.Now().After(deadline) {
			t.Fatal("file view load never finished")
		}
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
}

func TestAnnotatePanelGroupsAndSelectsCommit(t *testing.T) {
	a := NewApp(makeFileViewRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openBlame("new.txt", "")
	waitFileView(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("blame error: %s", a.errMsg.Peek())
	}
	if len(a.fvLines.Peek()) != 5 {
		t.Fatalf("blame lines = %d, want 5", len(a.fvLines.Peek()))
	}
	for _, want := range []string{
		"new.txt", "Annotate working tree", "1 uncommitted",
		"Not committed yet", "five uncommitted", "TWO",
		"Ignore whitespace (-w)",
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q; texts=%q", want, tt.Texts())
		}
	}
	// Grouping: line 3 shares line 1's commit but is not
	// consecutive, so both carry labels; the label names author
	// and the short hash.
	if got := a.annotationLabel(a.fvLines.Peek()[0]); !strings.Contains(got, a.fvLines.Peek()[0].Short()) {
		t.Errorf("annotation label = %q", got)
	}
	// Clicking an annotation selects its commit in the Log.
	first := a.fvLines.Peek()[0]
	a.selectBlameCommit(first)
	tt.Frame()
	if a.selected.Peek() != first.Hash {
		t.Errorf("selected = %s, want blame commit %s", a.selected.Peek(), first.Hash)
	}
	if !strings.Contains(a.fvDetail.Peek(), "first") {
		t.Errorf("fvDetail = %q, want commit subject", a.fvDetail.Peek())
	}
	if a.fvPath.Peek() != "new.txt" {
		t.Error("file view should stay open after annotation click")
	}
	// Uncommitted annotation explains itself, selection unchanged.
	a.selectBlameCommit(a.fvLines.Peek()[4])
	if a.selected.Peek() != first.Hash ||
		!strings.Contains(a.fvDetail.Peek(), "Not committed yet") {
		t.Errorf("uncommitted click: selected=%s detail=%q",
			a.selected.Peek(), a.fvDetail.Peek())
	}
	// ✕ closes the file tab and returns to the Log.
	if err := tt.Click("Close file view"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.fvPath.Peek() != "" || !tt.HasText("Commit Details") {
		t.Errorf("did not return to Log; fvPath=%q", a.fvPath.Peek())
	}
}

func TestFileHistoryPanelDiffAndRestore(t *testing.T) {
	dir := makeFileViewRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openHistory("new.txt", "")
	waitFileView(t, tt, a)
	if len(a.fvHistory.Peek()) != 2 {
		t.Fatalf("history entries = %d, want 2", len(a.fvHistory.Peek()))
	}
	for _, want := range []string{
		"second", "first", "old.txt → new.txt",
		"Compare with Local", "Get This Version…",
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q; texts=%q", want, tt.Texts())
		}
	}
	// Newest selected by default; its diff is parent -> version.
	if !strings.Contains(a.fhEditor.New.String(), "TWO") ||
		!strings.Contains(a.fhEditor.Old.String(), "two") {
		t.Errorf("history diff old=%q new=%q", a.fhEditor.Old.String(), a.fhEditor.New.String())
	}
	// Select the first version: diff shows it as added.
	first := a.fvHistory.Peek()[1]
	a.fhSelected.Set(first.Commit.Hash)
	waitFileView(t, tt, a)
	tt.Frame()
	if !strings.Contains(a.fhDiffNote.Peek(), "added in") {
		t.Errorf("fhDiffNote = %q, want added-in note", a.fhDiffNote.Peek())
	}
	// Get This Version asks first, naming the loss.
	a.askRestore()
	tt.Frame()
	for _, want := range []string{"Get new.txt from", "will be lost"} {
		if !tt.HasText(want) {
			t.Errorf("restore confirm missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Get Version"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	waitFileView(t, tt, a)
	data, err := os.ReadFile(filepath.Join(dir, "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one\ntwo\nthree\n" {
		t.Errorf("restored file = %q", data)
	}
}

func TestFileViewerAndWatcherRefresh(t *testing.T) {
	dir := makeFileViewRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openFile("new.txt")
	waitFileView(t, tt, a)
	if !strings.Contains(a.fvEditor.Buffer.String(), "five uncommitted") {
		t.Errorf("viewer content = %q", a.fvEditor.Buffer.String())
	}
	if !tt.HasText("Working tree · editable, Save writes the file") {
		t.Errorf("viewer note missing; texts=%q", tt.Texts())
	}
	// External edit + status refresh reloads the open view.
	writeFile(t, dir, "new.txt", "one\nTWO\nthree\nfour\nexternal edit\n")
	a.refreshStatus()
	waitFileView(t, tt, a)
	if !strings.Contains(a.fvEditor.Buffer.String(), "external edit") {
		t.Errorf("viewer did not refresh: %q", a.fvEditor.Buffer.String())
	}
	// Switching to Annotate keeps the file, shows uncommitted.
	a.setHistoryMode(fvBlame)
	waitFileView(t, tt, a)
	if len(a.fvLines.Peek()) != 5 || !a.fvLines.Peek()[4].Uncommitted {
		t.Errorf("blame after switch = %+v", a.fvLines.Peek())
	}
}

func TestAnnotateAtSelectedRevision(t *testing.T) {
	a := NewApp(makeFileViewRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	// HEAD is "second"; annotate new.txt as of HEAD: 4 lines,
	// none uncommitted.
	a.openBlame("new.txt", a.repo.Head)
	waitFileView(t, tt, a)
	if len(a.fvLines.Peek()) != 4 {
		t.Fatalf("revision blame lines = %d, want 4", len(a.fvLines.Peek()))
	}
	if !strings.Contains(a.fvNote.Peek(), "Annotate at ") {
		t.Errorf("fvNote = %q", a.fvNote.Peek())
	}
	// A stale async completion must not overwrite a newer open:
	// open viewer, then immediately blame; final state is blame.
	a.openFile("new.txt")
	a.openBlame("new.txt", "")
	waitFileView(t, tt, a)
	if a.fvMode.Peek() != fvBlame || len(a.fvLines.Peek()) != 5 {
		t.Errorf("stale load won: mode=%d lines=%d", a.fvMode.Peek(), len(a.fvLines.Peek()))
	}
}
