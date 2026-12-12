package mainpage

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// makeRebaseRepo: base, a, b, c — one file each, clean tree.
func makeRebaseRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	writeFile(t, dir, "base.txt", "base\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "base")
	for _, name := range []string{"a", "b", "c"} {
		writeFile(t, dir, name+".txt", name+"\n")
		runGit(t, dir, "add", ".")
		runGit(t, dir, "commit", "-m", name)
	}
	return dir
}

func headSubjects(t *testing.T, dir string) []string {
	t.Helper()
	cmd := exec.Command("git", "log", "--reverse", "--format=%s", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func commitBySubject(a *App, subject string) (hash string) {
	for _, c := range a.commits.Peek() {
		if c.Subject == subject {
			return c.Hash
		}
	}
	return ""
}

func TestInteractiveRebaseDialogReorderSquash(t *testing.T) {
	dir := makeRebaseRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.RightClick("a"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tt.Menu(), "Interactively Rebase from Here…") {
		t.Fatalf("menu %q missing interactive rebase", tt.Menu())
	}
	if err := tt.ChooseMenuItem("Interactively Rebase from Here…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Interactive Rebase") || !tt.HasText("oldest first") {
		t.Fatalf("dialog missing; texts=%q", tt.Texts())
	}
	rows := a.rebaseRows.Peek()
	if len(rows) != 3 || rows[0].commit.Subject != "a" || rows[2].commit.Subject != "c" {
		t.Fatalf("rows not oldest-first a..c: %+v", rows)
	}
	// Reorder a below b, squash a into b with an edited message.
	if err := tt.Click("Move down a"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	rows = a.rebaseRows.Peek()
	if rows[0].commit.Subject != "b" || rows[1].commit.Subject != "a" {
		t.Fatalf("reorder failed: %s,%s", rows[0].commit.Subject, rows[1].commit.Subject)
	}
	rows[1].action.Set("Squash")
	a.selectRebaseRow(rows[1].commit.Hash)
	tt.Frame()
	if !tt.HasText("Combined message for the squash group") {
		t.Errorf("squash message editor missing; texts=%q", tt.Texts())
	}
	a.rebaseMsg.Set("b and a")
	tt.Frame()
	if err := tt.Click("Start Rebasing"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("rebase error: %s", a.errMsg.Peek())
	}
	if got := headSubjects(t, dir); strings.Join(got, ",") != "base,b and a,c" {
		t.Errorf("subjects = %v, want [base b and a c]", got)
	}
	if a.opStatus.Peek() != "Interactive rebase finished" {
		t.Errorf("opStatus = %q", a.opStatus.Peek())
	}
}

func TestInteractiveRebaseValidationAndDirtyRefusal(t *testing.T) {
	dir := makeRebaseRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openInteractiveRebase(a.commits.Peek()[2], false) // a
	tt.Frame()
	rows := a.rebaseRows.Peek()
	rows[0].action.Set("Squash")
	tt.Frame()
	if !tt.HasText("into nothing") {
		t.Errorf("first-squash reason missing; texts=%q", tt.Texts())
	}
	_ = tt.Click("Start Rebasing")
	tt.Frame()
	if !a.rebaseOpen.Peek() {
		t.Error("Start should be disabled with first commit squashing")
	}
	for _, row := range rows {
		row.action.Set("Drop")
	}
	tt.Frame()
	if !tt.HasText("drop every commit") {
		t.Errorf("drop-all reason missing; texts=%q", tt.Texts())
	}
	a.rebaseOpen.Set(false)
	// Dirty tracked tree: dialog opens, Start refuses with reason.
	writeFile(t, dir, "a.txt", "dirty\n")
	a.load()
	a.openInteractiveRebase(a.commits.Peek()[2], false)
	tt.Frame()
	if !tt.HasText("nothing is stashed for you") {
		t.Errorf("dirty reason missing; texts=%q", tt.Texts())
	}
	_ = tt.Click("Start Rebasing")
	tt.Frame()
	if !a.rebaseOpen.Peek() {
		t.Error("Start should be disabled on a dirty tree")
	}
}

func TestEditCommitMessageNonHeadRoutesToRebase(t *testing.T) {
	dir := makeRebaseRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.RightClick("a"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Edit Commit Message…"); err != nil {
		t.Fatalf("Edit Commit Message on non-HEAD should route to rebase: %v", err)
	}
	tt.Frame()
	if !a.rebaseOpen.Peek() {
		t.Fatal("interactive rebase dialog did not open")
	}
	rows := a.rebaseRows.Peek()
	if rows[0].action.Peek() != "Reword" {
		t.Errorf("a action = %q, want Reword preset", rows[0].action.Peek())
	}
	if a.rebaseMsg.Peek() != "a" {
		t.Errorf("editor = %q, want original message", a.rebaseMsg.Peek())
	}
	a.rebaseMsg.Set("a renamed")
	tt.Frame()
	if err := tt.Click("Start Rebasing"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if got := headSubjects(t, dir); strings.Join(got, ",") != "base,a renamed,b,c" {
		t.Errorf("subjects = %v", got)
	}
}

func TestInteractiveRebasePushedWarning(t *testing.T) {
	dir := makeRebaseRepo(t)
	bare := filepath.Join(t.TempDir(), "remote.git")
	runGit(t, dir, "init", "--bare", bare)
	runGit(t, dir, "remote", "add", "origin", bare)
	runGit(t, dir, "push", "-u", "origin", "main")
	writeFile(t, dir, "local.txt", "local\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "local")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	base := a.commits.Peek()[len(a.commits.Peek())-1]
	a.openInteractiveRebase(base, false)
	tt.Frame()
	if !tt.HasText("already pushed") || !tt.HasText("force push") {
		t.Errorf("pushed warning missing; texts=%q", tt.Texts())
	}
	if !tt.HasText("pushed") {
		t.Errorf("pushed row tag missing; texts=%q", tt.Texts())
	}
}

func TestInteractiveRebaseEditStopBannerContinue(t *testing.T) {
	dir := makeRebaseRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openInteractiveRebase(a.commits.Peek()[2], false) // a
	tt.Frame()
	a.rebaseRows.Peek()[0].action.Set("Edit")
	if err := tt.Click("Start Rebasing"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("edit stop error: %s", a.errMsg.Peek())
	}
	if !tt.HasText("stopped for editing at 'a'") {
		t.Fatalf("edit banner missing; texts=%q", tt.Texts())
	}
	writeFile(t, dir, "a.txt", "a edited\n")
	runGit(t, dir, "add", "a.txt")
	if err := tt.Click("Continue"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("continue error: %s", a.errMsg.Peek())
	}
	if got := headSubjects(t, dir); strings.Join(got, ",") != "base,a,b,c" {
		t.Errorf("subjects = %v", got)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "a edited\n" {
		t.Errorf("a.txt = %q, want edited", data)
	}
	if tt.HasText("stopped for editing") {
		t.Error("edit banner still shown after finish")
	}
}

func TestInteractiveRebaseConflictBannerAbort(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	writeFile(t, dir, "a.txt", "1\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "base")
	writeFile(t, dir, "a.txt", "2\n")
	runGit(t, dir, "commit", "-qam", "two")
	writeFile(t, dir, "a.txt", "3\n")
	runGit(t, dir, "commit", "-qam", "three")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	origHead := a.repo.Head
	two := commitBySubject(a, "two")
	for _, c := range a.commits.Peek() {
		if c.Hash == two {
			a.openInteractiveRebase(c, false)
		}
	}
	tt.Frame()
	a.rebaseRows.Peek()[0].action.Set("Drop")
	if err := tt.Click("Start Rebasing"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() == "" {
		t.Error("conflict should surface git's error")
	}
	if !tt.HasText("Rebase in progress") || !tt.HasText("conflicted file") {
		t.Fatalf("conflict banner missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Abort"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.repo.Head != origHead {
		t.Errorf("HEAD after abort = %s, want %s", a.repo.Head, origHead)
	}
	if got := headSubjects(t, dir); strings.Join(got, ",") != "base,two,three" {
		t.Errorf("subjects after abort = %v", got)
	}
}

func TestInteractiveRebaseMergeRangeRefusedInDialog(t *testing.T) {
	dir := makeRebaseRepo(t)
	runGit(t, dir, "switch", "-c", "feature", "HEAD~2")
	writeFile(t, dir, "f.txt", "f\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "feature")
	runGit(t, dir, "switch", "main")
	runGit(t, dir, "merge", "--no-edit", "feature")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	base := a.commits.Peek()[len(a.commits.Peek())-1]
	a.openInteractiveRebase(base, false)
	tt.Frame()
	if !tt.HasText("refuses merges rather than flattening") {
		t.Errorf("merge refusal missing; texts=%q", tt.Texts())
	}
	_ = tt.Click("Start Rebasing")
	tt.Frame()
	if !a.rebaseOpen.Peek() {
		t.Error("Start should be disabled with a merge in range")
	}
}
