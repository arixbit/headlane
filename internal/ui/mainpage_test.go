package mainpage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
		"Commit", "Project", "Log", "Changes", "Commit Details",
		"2 commits", "Commit and Push…",
		"main  second commit", // branch label + real subject
		"first commit",
		"1 modified",           // README.md
		"Unversioned Files  1", // notes.txt
		"README.md   M",        // project tree badge
		"git.go",               // Changes outline of selected commit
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
	// Selected commit is HEAD; its diff is loaded.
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
