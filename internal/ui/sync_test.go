package mainpage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// makeRemoteRepo: a bare remote and a clone ("one") whose main
// tracks origin/main, one commit pushed, clean tree.
func makeRemoteRepo(t *testing.T) (bare, one string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := t.TempDir()
	bare = filepath.Join(base, "remote.git")
	one = filepath.Join(base, "one")
	runGit(t, base, "init", "--bare", "-b", "main", bare)
	runGit(t, base, "clone", bare, one)
	runGit(t, one, "config", "user.name", "alice")
	runGit(t, one, "config", "user.email", "alice@example.com")
	writeFile(t, one, "a.txt", "one\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "first commit")
	runGit(t, one, "push", "-u", "origin", "main")
	return bare, one
}

func cloneTwo(t *testing.T, bare string) string {
	t.Helper()
	two := filepath.Join(filepath.Dir(bare), "two")
	runGit(t, filepath.Dir(bare), "clone", bare, two)
	runGit(t, two, "config", "user.name", "bob")
	runGit(t, two, "config", "user.email", "bob@example.com")
	return two
}

func bareHead(t *testing.T, bare, ref string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", ref)
	cmd.Dir = bare
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func TestPushDialogCancelThenConfirm(t *testing.T) {
	bare, one := makeRemoteRepo(t)
	writeFile(t, one, "b.txt", "two\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "second commit")
	remoteBefore := bareHead(t, bare, "refs/heads/main")

	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Push"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Push Commits", "second commit", "1 commit(s) to push to origin/main",
		"Set upstream to origin/main", "Push tags:",
	} {
		if !tt.HasText(want) {
			t.Errorf("push dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	if a.pushSetUpstream.Peek() {
		t.Error("set-upstream should default off when target is the upstream")
	}
	// Cancel does nothing.
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.pushOpen.Peek() {
		t.Error("dialog should close on Cancel")
	}
	if bareHead(t, bare, "refs/heads/main") != remoteBefore {
		t.Fatal("cancel pushed something")
	}
	// Confirm pushes.
	if err := tt.Click("Push"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Push"); err != nil { // dialog's Push, on top layer
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("push error: %s", a.errMsg.Peek())
	}
	if bareHead(t, bare, "refs/heads/main") != a.repo.Head {
		t.Error("remote main should be at local HEAD after push")
	}
	if !strings.Contains(a.opStatus.Peek(), "Pushed to origin/main") {
		t.Errorf("opStatus = %q", a.opStatus.Peek())
	}
	if !strings.Contains(a.syncLabel.Peek(), "↑0") {
		t.Errorf("syncLabel = %q, want ahead 0", a.syncLabel.Peek())
	}
}

func TestPushDialogNewBranchSetsUpstream(t *testing.T) {
	bare, one := makeRemoteRepo(t)
	runGit(t, one, "switch", "-c", "feature")
	writeFile(t, one, "f.txt", "feature\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "feature commit")

	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openPush()
	tt.Frame()
	if !tt.HasText("New branch on origin") {
		t.Errorf("dialog should say new branch; texts=%q", tt.Texts())
	}
	if !a.pushSetUpstream.Peek() {
		t.Error("set-upstream should default on for a branch with no upstream")
	}
	a.confirmPush(false)
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("push error: %s", a.errMsg.Peek())
	}
	if bareHead(t, bare, "refs/heads/feature") != a.repo.Head {
		t.Error("feature should be on the remote")
	}
	if !strings.Contains(a.syncLabel.Peek(), "origin/feature") {
		t.Errorf("syncLabel = %q, want origin/feature upstream", a.syncLabel.Peek())
	}
}

func TestCommitAndPushDialogCancelKeepsCommit(t *testing.T) {
	bare, one := makeRemoteRepo(t)
	remoteBefore := bareHead(t, bare, "refs/heads/main")
	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	writeFile(t, one, "a.txt", "changed\n")
	a.load()
	tt.Frame()
	if err := tt.Click("Stage a.txt"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	a.msg.Set("second commit")
	tt.Frame()
	if err := tt.Click("Commit and Push…"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	// Commit landed, Push dialog is open on top of it.
	if !a.pushOpen.Peek() {
		t.Fatal("push dialog should open after commit")
	}
	tt.Frame()
	if !tt.HasText("second commit") || !tt.HasText("Push it now?") {
		t.Errorf("dialog should name the commit; texts=%q", tt.Texts())
	}
	if len(a.commits.Peek()) != 2 {
		t.Fatalf("commits = %d, want commit landed", len(a.commits.Peek()))
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(a.errMsg.Peek(), "push was cancelled") ||
		!strings.Contains(a.errMsg.Peek(), "local only") {
		t.Fatalf("errMsg = %q, want committed-but-cancelled honesty", a.errMsg.Peek())
	}
	if bareHead(t, bare, "refs/heads/main") != remoteBefore {
		t.Fatal("cancelled push reached the remote")
	}
	if a.msg.Peek() != "" {
		t.Error("message should be spent: the commit landed")
	}
	// Push… again and confirm: now it goes.
	a.openPush()
	a.confirmPush(false)
	waitIdle(t, tt, a)
	if bareHead(t, bare, "refs/heads/main") != a.repo.Head {
		t.Error("second push should land")
	}
}

func TestPushRejectedThenForceWithLease(t *testing.T) {
	bare, one := makeRemoteRepo(t)
	two := cloneTwo(t, bare)
	writeFile(t, two, "b.txt", "from two\n")
	runGit(t, two, "add", ".")
	runGit(t, two, "commit", "-m", "two commit")
	runGit(t, two, "push")
	writeFile(t, one, "c.txt", "from one\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "one divergent")

	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	// Fetch first so the dialog can warn and the lease is current.
	// Fetch lives in the Branches popup (top bar is Update/Push).
	if err := tt.Click("Branch main"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Fetch"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if !strings.Contains(a.syncLabel.Peek(), "↓1") {
		t.Fatalf("syncLabel = %q, want behind 1 after fetch", a.syncLabel.Peek())
	}
	a.openPush()
	tt.Frame()
	if !tt.HasText("will likely be rejected") {
		t.Errorf("dialog should warn about behind; texts=%q", tt.Texts())
	}
	a.confirmPush(false)
	waitIdle(t, tt, a)
	// A non-fast-forward rejection opens the Update-and-retry
	// dialog (never auto-force); Not Now puts git's rejection in
	// the banner.
	if !a.pushRejectedOpen.Peek() {
		t.Fatalf("push-rejected dialog should open; errMsg=%q", a.errMsg.Peek())
	}
	tt.Frame()
	if err := tt.Click("Not Now"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(a.errMsg.Peek(), "rejected") {
		t.Fatalf("errMsg = %q, want git's rejection", a.errMsg.Peek())
	}
	if a.pushOpen.Peek() {
		t.Error("dialog should be closed after a rejected push")
	}
	// Force Push… is in the split button menu. Cancelling the confirmation does nothing.
	a.openPush()
	tt.Frame()
	if _, visible := tt.Find("Force Push…"); visible {
		t.Fatal("force push exposed outside the menu")
	}
	if err := tt.Click("Push options"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Force Push…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("overwrites the remote branch's history") {
		t.Errorf("force confirm warning missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.forceOpen.Peek() || !a.pushOpen.Peek() {
		t.Error("cancelling force ask should return to the push dialog")
	}
	if bareHead(t, bare, "refs/heads/main") == a.repo.Head {
		t.Fatal("cancelled force push overwrote the remote")
	}
	// Confirming force-with-lease overwrites, explicitly.
	if err := tt.Click("Push options"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Force Push…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Force Push"); err != nil { // alert's button, top layer
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("force push error: %s", a.errMsg.Peek())
	}
	if bareHead(t, bare, "refs/heads/main") != a.repo.Head {
		t.Error("remote should be at local HEAD after force-with-lease")
	}
}

func TestUpdateDialogMergeRebaseRemembered(t *testing.T) {
	// Confirming an update persists the method; keep that write in
	// this test's own settings file, not the shared TestMain one.
	t.Setenv("HEADLANE_CONFIG", filepath.Join(t.TempDir(), "settings.json"))
	bare, one := makeRemoteRepo(t)
	two := cloneTwo(t, bare)
	writeFile(t, two, "b.txt", "from two\n")
	runGit(t, two, "add", ".")
	runGit(t, two, "commit", "-m", "second commit")
	runGit(t, two, "push")
	writeFile(t, one, "c.txt", "from one\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "one local")

	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.Click("Update Project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{
		"Update Project", "tracks origin/main",
		"Merge the incoming changes into the current branch",
		"Rebase the current branch on top of the incoming changes",
	} {
		if !tt.HasText(want) {
			t.Errorf("update dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	if a.updateMethod.Peek() != "merge" {
		t.Fatalf("default method = %q, want merge", a.updateMethod.Peek())
	}
	// Choose rebase, cancel, reopen: remembered.
	if err := tt.Click("Update by rebase"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	a.openUpdate()
	tt.Frame()
	if a.updateMethod.Peek() != "rebase" {
		t.Fatalf("method after reopen = %q, want remembered rebase", a.updateMethod.Peek())
	}
	if err := tt.Click("OK"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("update error: %s", a.errMsg.Peek())
	}
	commits := a.commits.Peek()
	if len(commits) != 3 || commits[0].Subject != "one local" ||
		len(commits[0].Parents) != 1 || commits[1].Subject != "second commit" {
		t.Fatalf("rebase update shape wrong: %+v", commits)
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); err != nil {
		t.Fatal("incoming file missing after update")
	}
	// The choice persisted: a fresh App defaults to rebase now.
	if b := NewApp(one); b.updateMethod.Peek() != "rebase" {
		t.Errorf("persisted update method = %q, want rebase", b.updateMethod.Peek())
	}
}

func TestUpdateConflictLandsInBannerAbort(t *testing.T) {
	bare, one := makeRemoteRepo(t)
	two := cloneTwo(t, bare)
	writeFile(t, two, "a.txt", "two version\n")
	runGit(t, two, "commit", "-am", "two edits a")
	runGit(t, two, "push")
	writeFile(t, one, "a.txt", "one version\n")
	runGit(t, one, "commit", "-am", "one edits a")

	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openUpdate()
	tt.Frame()
	if err := tt.Click("OK"); err != nil { // merge default
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.opState.Peek() != "merge" || a.conflictCount() != 1 {
		t.Fatalf("opState=%q conflicts=%d, want merge conflict in banner",
			a.opState.Peek(), a.conflictCount())
	}
	tt.Frame()
	if !tt.HasText("Abort") {
		t.Errorf("Continue/Abort banner missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("Abort"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.opState.Peek() != "" {
		t.Fatalf("opState=%q after abort", a.opState.Peek())
	}
	data, _ := os.ReadFile(filepath.Join(one, "a.txt"))
	if string(data) != "one version\n" {
		t.Errorf("a.txt = %q after abort", data)
	}
}

func TestFetchButtonUpdatesLogAndBehind(t *testing.T) {
	bare, one := makeRemoteRepo(t)
	two := cloneTwo(t, bare)
	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	writeFile(t, two, "b.txt", "from two\n")
	runGit(t, two, "add", ".")
	runGit(t, two, "commit", "-m", "fetched commit")
	runGit(t, two, "push")
	if tt.HasText("fetched commit") {
		t.Fatal("commit visible before fetch")
	}
	// Fetch lives in the Branches popup (top bar is Update/Push).
	if err := tt.Click("Branch main"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Fetch"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("fetch error: %s", a.errMsg.Peek())
	}
	tt.Frame()
	if !tt.HasText("fetched commit") {
		t.Errorf("log should show fetched commit; texts=%q", tt.Texts())
	}
	if !strings.Contains(a.syncLabel.Peek(), "↓1") {
		t.Errorf("syncLabel = %q, want behind 1", a.syncLabel.Peek())
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); !os.IsNotExist(err) {
		t.Error("fetch must not touch the working tree")
	}
}

func TestPushUpdateDialogsNoRemoteNoUpstream(t *testing.T) {
	a := NewApp(makeRepo(t)) // no remote
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openPush()
	tt.Frame()
	if !tt.HasText("No remotes defined") {
		t.Errorf("push dialog should say no remotes; texts=%q", tt.Texts())
	}
	if a.pushTargetValid() {
		t.Error("push should be disabled with no remotes")
	}
	a.cancelPush()
	a.openUpdate()
	tt.Frame()
	if !tt.HasText("has no upstream") {
		t.Errorf("update dialog should say no upstream; texts=%q", tt.Texts())
	}
	if a.updateSync.HasUpstream() {
		t.Error("update should be disabled with no upstream")
	}
}
