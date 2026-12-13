package mainpage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=alice", "GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=alice", "GIT_COMMITTER_EMAIL=alice@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// makeRepo builds a real repository: two commits, one modified tracked
// file, one untracked file. Returns its directory.
func makeRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	// Local identity: engine commits use the repo's own config.
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	writeFile(t, dir, "internal/git/git.go", "package git\n")
	writeFile(t, dir, "README.md", "# demo\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "first commit")
	writeFile(t, dir, "internal/git/git.go", "package git\n\nfunc Log() {}\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "second commit", "-m", "with a body")
	writeFile(t, dir, "README.md", "# demo\n\nchanged\n")
	writeFile(t, dir, "notes.txt", "untracked\n")
	return dir
}

func TestMainPageShowsRealRepo(t *testing.T) {
	a := NewApp(makeRepo(t))
	if a.errMsg.Peek() != "" {
		t.Fatalf("unexpected error: %s", a.errMsg.Peek())
	}
	tt := ui.NewTester(a.View, 1642, 1015)
	for _, want := range []string{
		"Commit", "Project", "Log", "Branches", "Commits",
		"Changed Files", "Commit Details",
		"2 commits", "Commit and Push…",
		"main  second commit", // branch label + real subject
		"first commit",
		"1 modified",           // README.md
		"Unversioned Files  1", // notes.txt
		"git.go",               // Changed Files of selected commit
		"+2 −0",                // its line counts
		"with a body",          // commit body in details
	} {
		if !tt.HasText(want) {
			t.Errorf("missing text %q; texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText("fake data") {
		t.Errorf("fake-data marker still shown")
	}
	// Selected commit is HEAD; no file is auto-selected and no
	// diff tab opens until a Changed File is clicked.
	if a.selectedFile.Peek() != "" || len(a.tabs.Peek()) != 1 {
		t.Errorf("selectedFile=%q tabs=%v, want none/Log only",
			a.selectedFile.Peek(), a.tabs.Peek())
	}
	a.selectedFile.Set("internal/git/git.go")
	tt.Frame()
	if got := a.diff.New.String(); !strings.Contains(got, "func Log()") {
		t.Errorf("diff new side = %q, want second commit content", got)
	}
	if got := a.diff.Old.String(); strings.Contains(got, "func Log()") {
		t.Errorf("diff old side = %q, want first commit content", got)
	}
}

func TestLogKeyboardSelectionLoadsCommit(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("main  second commit"); err != nil {
		t.Logf("click first row failed (%v); trying Down key directly", err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	commits := a.commits.Peek()
	if a.selected.Peek() != commits[1].Hash {
		t.Fatalf("Down did not select first commit: selected=%s", a.selected.Peek())
	}
	// First commit added both files; outline and diff follow.
	if len(a.commitFiles) != 2 {
		t.Fatalf("commitFiles = %+v, want 2 files", a.commitFiles)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if a.selected.Peek() != commits[0].Hash {
		t.Fatalf("Up did not move selection back: selected=%s", a.selected.Peek())
	}
}

func TestNotARepoShowsError(t *testing.T) {
	a := NewApp(t.TempDir())
	if a.errMsg.Peek() == "" {
		t.Fatal("expected an error message for a non-repository")
	}
	tt := ui.NewTester(a.View, 1642, 1015)
	if !tt.HasText("Retry") {
		t.Errorf("error banner with Retry missing; texts=%q", tt.Texts())
	}
	if len(a.commits.Peek()) != 0 {
		t.Errorf("commits = %v, want none (no fake fallback)", a.commits.Peek())
	}
}

func TestEmptyRepoShowsNoCommits(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	writeFile(t, dir, "a.txt", "hi\n")
	a := NewApp(dir)
	if a.errMsg.Peek() != "" {
		t.Fatalf("unexpected error: %s", a.errMsg.Peek())
	}
	tt := ui.NewTester(a.View, 1642, 1015)
	for _, want := range []string{"No commits yet", "0 commits", "Unversioned Files  1"} {
		if !tt.HasText(want) {
			t.Errorf("missing text %q; texts=%q", want, tt.Texts())
		}
	}
}

func TestSortReorders(t *testing.T) {
	a := NewApp(makeRepo(t))
	a.sort.Set(ui.SortOrder{Column: "Description"})
	rows := a.sorted()
	if rows[0].Subject != "first commit" || rows[1].Subject != "second commit" {
		t.Fatalf("rows not sorted by subject: %q, %q", rows[0].Subject, rows[1].Subject)
	}
	a.sort.Set(ui.SortOrder{Column: "Date", Descending: true})
	rows = a.sorted()
	if rows[0].Subject != "second commit" {
		t.Fatalf("descending date should put newest first: %q", rows[0].Subject)
	}
}

func TestBuildTreeAndOutline(t *testing.T) {
	roots := buildTree("demo",
		[]string{"b.txt", "internal/git/git.go", "internal/ui/main.go", "a.txt"}, nil)
	if len(roots) != 1 || roots[0].name != "demo" {
		t.Fatalf("roots = %+v", roots)
	}
	kids := roots[0].kids
	if len(kids) != 3 || kids[0].name != "internal" || kids[1].name != "a.txt" {
		t.Fatalf("kids not dirs-first sorted: %+v", kids)
	}
	if got := kids[0].kids[0].kids[0].path; got != "internal/git/git.go" {
		t.Fatalf("nested path = %q", got)
	}
}

// waitIdle pumps frames until the running write operation finishes
// and its completion has been applied on the UI thread.
func waitIdle(t *testing.T, tt *ui.Tester, a *App) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for a.busy.Peek() {
		if time.Now().After(deadline) {
			t.Fatal("operation never finished")
		}
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
}

func TestCheckboxStagesAndUnstages(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	if !tt.HasText("Check files to commit") {
		t.Errorf("commit hint missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Stage README.md"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stage error: %s", a.errMsg.Peek())
	}
	if a.checkedSignal("README.md").Peek() != ui.CheckOn {
		t.Error("README.md box should be checked after staging")
	}
	if got := a.stagedCount(); got != 1 {
		t.Errorf("stagedCount = %d, want 1", got)
	}
	if !tt.HasText("Write a commit message") {
		t.Errorf("hint should now ask for a message; texts=%q", tt.Texts())
	}
	if err := tt.Click("Stage README.md"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.checkedSignal("README.md").Peek() != ui.CheckOff || a.stagedCount() != 0 {
		t.Error("README.md should be unstaged after second click")
	}
}

func TestUntrackedCheckboxAdds(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Stage notes.txt"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if len(a.untracked.Peek()) != 0 {
		t.Errorf("untracked = %+v, want none after adding notes.txt", a.untracked.Peek())
	}
	found := false
	for _, c := range a.tracked.Peek() {
		if c.Path == "notes.txt" && c.Index == 'A' {
			found = true
		}
	}
	if !found {
		t.Errorf("tracked = %+v, want notes.txt as staged addition", a.tracked.Peek())
	}
}

func TestCommitFlow(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Stage README.md"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	a.msg.Set("third commit")
	tt.Frame()
	if ok, _ := a.commitState(); !ok {
		t.Fatal("commit should be enabled with a checked file and a message")
	}
	a.doCommit()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("commit error: %s", a.errMsg.Peek())
	}
	commits := a.commits.Peek()
	if len(commits) != 3 || commits[0].Subject != "third commit" {
		t.Fatalf("commits = %+v, want third commit on top", commits)
	}
	if a.selected.Peek() != commits[0].Hash {
		t.Error("new commit should be selected in the Log")
	}
	if a.msg.Peek() != "" {
		t.Error("message should clear after a successful commit")
	}
	if len(a.tracked.Peek()) != 0 || len(a.untracked.Peek()) != 1 {
		t.Errorf("tracked=%+v untracked=%+v, want only untracked notes.txt left",
			a.tracked.Peek(), a.untracked.Peek())
	}
	if !strings.Contains(a.opStatus.Peek(), "Committed") {
		t.Errorf("opStatus = %q, want a committed note", a.opStatus.Peek())
	}
}

func TestCommitAndPushNoRemoteCancelKeepsCommit(t *testing.T) {
	a := NewApp(makeRepo(t)) // no remote: dialog opens, push impossible
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Stage README.md"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	a.msg.Set("third commit")
	tt.Frame()
	if err := tt.Click("Commit and Push…"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	// The commit landed and the Push dialog says there is nowhere
	// to push it; cancelling must say the commit is local only.
	if !a.pushOpen.Peek() {
		t.Fatal("push dialog should open after commit")
	}
	tt.Frame()
	if !tt.HasText("No remotes defined") {
		t.Errorf("dialog should say no remotes; texts=%q", tt.Texts())
	}
	if len(a.commits.Peek()) != 3 {
		t.Errorf("commits = %+v, want the commit to have landed", a.commits.Peek())
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(a.errMsg.Peek(), "push was cancelled") {
		t.Fatalf("errMsg = %q, want committed-but-cancelled honesty", a.errMsg.Peek())
	}
	if a.msg.Peek() != "" {
		t.Error("message should clear: the commit landed even though push did not")
	}
	if !tt.HasText("Retry") {
		t.Error("error banner should be visible")
	}
}

func TestPushAndUpdateDialogsWithoutUpstream(t *testing.T) {
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	if !tt.HasText("no upstream") {
		t.Errorf("status bar should say no upstream; texts=%q", tt.Texts())
	}
	if err := tt.Click("Push"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Push Commits") || !tt.HasText("No remotes defined") {
		t.Errorf("push dialog should explain; texts=%q", tt.Texts())
	}
	if a.pushTargetValid() {
		t.Error("push confirm should be disabled with no remotes")
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Update Project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("has no upstream") {
		t.Errorf("update dialog should explain; texts=%q", tt.Texts())
	}
	if a.updateSync.HasUpstream() {
		t.Error("update confirm should be disabled with no upstream")
	}
}
