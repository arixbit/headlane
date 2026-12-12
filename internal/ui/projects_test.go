package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/config"
	"github.com/egoist/mygo/ui"
)

// ownConfig points HEADLANE_CONFIG at a fresh file for one test.
func ownConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("HEADLANE_CONFIG", path)
	return path
}

func TestWelcomeScreenAndRecents(t *testing.T) {
	cfg := ownConfig(t)
	repo := makeRepo(t)

	a := NewApp(repo)
	if !a.opened.Peek() {
		t.Fatalf("repo did not open: %s", a.errMsg.Peek())
	}
	// Opening recorded the recent, persisted.
	saved, err := config.LoadFrom(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.RecentProjects) != 1 ||
		saved.RecentProjects[0].Path != a.repo.Root {
		t.Fatalf("persisted recents = %+v", saved.RecentProjects)
	}

	// No-arg launch: welcome screen listing the recent.
	b := NewApp("")
	if b.opened.Peek() {
		t.Fatal("welcome app claims a repository is open")
	}
	tt := ui.NewTester(b.View, 1642, 1015)
	for _, want := range []string{
		"Headlane", "Recent Projects", "Open…", "Clone…",
		filepath.Base(repo),
	} {
		if !tt.HasText(want) {
			t.Errorf("welcome missing %q; texts=%q", want, tt.Texts())
		}
	}
	// Clicking the recent opens it.
	if err := tt.Click("Open recent project " + filepath.Base(repo)); err != nil {
		t.Fatal(err)
	}
	if !b.opened.Peek() || b.repo == nil || b.repo.Root != a.repo.Root {
		t.Fatalf("recent click did not open: opened=%v err=%s",
			b.opened.Peek(), b.errMsg.Peek())
	}
}

func TestRecentMissingAndRemove(t *testing.T) {
	cfg := ownConfig(t)
	gone := filepath.Join(t.TempDir(), "gone")
	s := config.Default()
	s.TouchRecent(gone, "gone", 1)
	if err := s.SaveTo(cfg); err != nil {
		t.Fatal(err)
	}
	a := NewApp("")
	tt := ui.NewTester(a.View, 1642, 1015)
	if !tt.HasText("gone  (missing)") {
		t.Fatalf("missing recent not marked; texts=%q", tt.Texts())
	}
	if err := tt.Click("Remove gone from recent projects"); err != nil {
		t.Fatal(err)
	}
	if len(a.recents.Peek()) != 0 {
		t.Fatalf("recents after remove = %+v", a.recents.Peek())
	}
	saved, _ := config.LoadFrom(cfg)
	if len(saved.RecentProjects) != 0 {
		t.Fatalf("remove not persisted: %+v", saved.RecentProjects)
	}
}

func TestSwitchRepoIsolation(t *testing.T) {
	ownConfig(t)
	one := makeRepo(t)
	two := makeRepo(t)
	writeFile(t, two, "only-in-two.txt", "x\n")
	runGit(t, two, "add", ".")
	runGit(t, two, "commit", "-m", "two only")

	a := NewApp(one)
	a.msg.Set("draft for one")
	a.logQuery.Set("first")
	a.selectedMany.Replace(a.selected.Peek())
	a.switchRepo(two)
	if !a.opened.Peek() {
		t.Fatalf("switch failed: %s", a.errMsg.Peek())
	}
	if a.msg.Peek() != "" || a.logQuery.Peek() != "" {
		t.Fatalf("draft/filter leaked: msg=%q query=%q",
			a.msg.Peek(), a.logQuery.Peek())
	}
	found := false
	for _, c := range a.commits.Peek() {
		if c.Subject == "two only" {
			found = true
		}
	}
	if !found {
		t.Fatal("second repo's commits not loaded")
	}
	// Recents: two first, one second.
	recents := a.recents.Peek()
	if len(recents) != 2 || recents[0].Path != a.repo.Root {
		t.Fatalf("recents after switch = %+v", recents)
	}
}

func TestOpenPlainFolderOffersInit(t *testing.T) {
	ownConfig(t)
	plain := t.TempDir()
	writeFile(t, plain, "hello.txt", "hi\n")
	a := NewApp("")
	a.openProjectPath(plain)
	if a.opened.Peek() {
		t.Fatal("plain folder opened as repository")
	}
	if !a.initOpen.Peek() {
		t.Fatalf("init not offered; err=%s", a.errMsg.Peek())
	}
	a.confirmInit()
	if !a.opened.Peek() || a.repo == nil {
		t.Fatalf("init+open failed: %s", a.errMsg.Peek())
	}
	if _, err := os.Stat(filepath.Join(plain, ".git")); err != nil {
		t.Fatalf("no .git after init: %v", err)
	}
	// Existing file is unversioned, nothing committed for them.
	if len(a.untracked.Peek()) != 1 {
		t.Fatalf("untracked = %+v", a.untracked.Peek())
	}
}

func TestOpenMissingPath(t *testing.T) {
	ownConfig(t)
	a := NewApp("")
	a.openProjectPath(filepath.Join(t.TempDir(), "nope"))
	if a.opened.Peek() || a.initOpen.Peek() {
		t.Fatal("missing path opened or offered init")
	}
	if !strings.Contains(a.errMsg.Peek(), "Cannot open") {
		t.Fatalf("errMsg = %q", a.errMsg.Peek())
	}
}

func TestCloneDialogFromBare(t *testing.T) {
	ownConfig(t)
	src := makeRepo(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, src, "clone", "--bare", src, bare)
	parent := t.TempDir()

	a := NewApp("")
	a.openCloneDialog()
	a.cloneURL.Set(bare)
	a.cloneDir.Set(parent)
	if !a.cloneValid() {
		t.Fatal("clone dialog invalid for bare source")
	}
	a.confirmClone() // headless: synchronous
	if !a.opened.Peek() || a.repo == nil {
		t.Fatalf("clone did not open: progress=%q err=%s",
			a.cloneProgress.Peek(), a.errMsg.Peek())
	}
	if want := filepath.Join(parent, "origin"); a.repo.Root != want {
		t.Fatalf("cloned root = %q, want %q", a.repo.Root, want)
	}
	if a.cloneOpen.Peek() {
		t.Fatal("clone dialog still open after success")
	}
}

func TestCloneFailureKeepsDialog(t *testing.T) {
	ownConfig(t)
	a := NewApp("")
	a.openCloneDialog()
	a.cloneURL.Set(filepath.Join(t.TempDir(), "missing.git"))
	a.cloneDir.Set(t.TempDir())
	a.confirmClone()
	if a.opened.Peek() {
		t.Fatal("failed clone opened a repository")
	}
	if !a.cloneOpen.Peek() {
		t.Fatal("clone dialog closed on failure")
	}
	if a.cloneProgress.Peek() == "" {
		t.Fatal("clone failure showed no git error")
	}
	// Flag-like URL never validates.
	a.cloneURL.Set("--upload-pack=evil")
	if a.cloneValid() {
		t.Fatal("flag-like clone URL validated")
	}
}

func TestBrowseInjection(t *testing.T) {
	ownConfig(t)
	repo := makeRepo(t)
	a := NewApp("")
	a.pickFolder = func(title string) (string, error) { return repo, nil }
	a.openOpenDialog()
	a.browseInto("Open Repository", a.openPath)
	if a.openPath.Peek() != repo {
		t.Fatalf("browse set openPath = %q, want %q", a.openPath.Peek(), repo)
	}
}
