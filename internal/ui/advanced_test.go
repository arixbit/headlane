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

// cleanRepo is a one-commit repository with a clean tree — the
// starting point the advanced surfaces (bisect especially) want.
func cleanRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	writeFile(t, dir, "a.txt", "one\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "first commit")
	return dir
}

func commitFile(t *testing.T, dir, name, content, message string) {
	t.Helper()
	writeFile(t, dir, name, content)
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", message)
}

func advHash(t *testing.T, dir, rev string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", rev)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("rev-parse %s: %v", rev, err)
	}
	return strings.TrimSpace(string(out))
}

func readFileStr(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// waitFor pumps frames until cond holds — for the async native
// picker paths (patch save / load-from-file run off the UI thread).
func waitFor(t *testing.T, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v; texts=%q", label, err, tt.Texts())
	}
	tt.Frame()
}

func TestSubmodulesDialogUpdateOpenRemove(t *testing.T) {
	ownConfig(t)
	// Local-path submodule clones need protocol.file.allow; the
	// engine never sets it, so the test process permits it via
	// the environment, as the engine tests do.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")

	sub := cleanRepo(t)
	writeFile(t, sub, "f.txt", "sub one\n")
	runGit(t, sub, "add", ".")
	runGit(t, sub, "commit", "-m", "sub first")

	super := cleanRepo(t)
	runGit(t, super, "submodule", "add", sub, "libs/sub")
	runGit(t, super, "commit", "-m", "add submodule")
	runGit(t, super, "submodule", "deinit", "-f", "--", "libs/sub")

	a := NewApp(super)
	tt := ui.NewTester(a.View, 1642, 1015)
	if got := a.subSummary.Peek(); !strings.Contains(got, "1 submodule(s)") ||
		!strings.Contains(got, "1 uninitialized/dirty") {
		t.Fatalf("subSummary = %q", got)
	}
	if !tt.HasText("1 submodule(s), 1 uninitialized/dirty") {
		t.Errorf("status bar submodule summary missing; texts=%q", tt.Texts())
	}

	a.openSubmodules()
	tt.Frame()
	for _, want := range []string{"Submodules", "libs/sub", "uninitialized",
		"not checked out", "Update All", "Recursive"} {
		if !tt.HasText(want) {
			t.Errorf("submodules dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	// Open as Project is disabled while uninitialized; Update
	// clones and checks out the recorded commit.
	click(t, tt, "Update submodule")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("submodule update error: %s", a.errMsg.Peek())
	}
	if got, ok := a.selectedSubmodule(); !ok || got.Uninitialized ||
		got.CheckedOut == "" {
		t.Fatalf("after update selected = %+v, %v", got, ok)
	}
	if _, err := os.Stat(filepath.Join(super, "libs", "sub", "f.txt")); err != nil {
		t.Fatalf("submodule checkout missing: %v", err)
	}

	// A dirty submodule is marked as one in the Commit panel.
	writeFile(t, filepath.Join(super, "libs", "sub"), "f.txt", "edited\n")
	a.load()
	tt.Frame()
	if !tt.HasText("libs/sub (submodule, dirty)") {
		t.Errorf("commit panel submodule marker missing; texts=%q", tt.Texts())
	}
	runGit(t, filepath.Join(super, "libs", "sub"), "checkout", "--", "f.txt")
	a.load()
	tt.Frame()
	click(t, tt, "Open submodule as project")
	tt.Frame()
	if !strings.HasSuffix(a.repo.Root, filepath.Join("libs", "sub")) {
		t.Fatalf("open as project landed on %s", a.repo.Root)
	}
	// A submodule checkout is a detached HEAD at the recorded
	// commit; that is the honest label.
	if !strings.Contains(a.branchLabel.Peek(), "detached") {
		t.Fatalf("submodule branch label = %q", a.branchLabel.Peek())
	}

	a.switchRepo(super)
	a.openSubmodules()
	tt.Frame()
	click(t, tt, "Remove submodule")
	if !tt.HasText(".git/modules") || !tt.HasText("staged for your next") {
		t.Fatalf("remove confirm missing consequences; texts=%q", tt.Texts())
	}
	click(t, tt, "Remove Submodule")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("submodule remove error: %s", a.errMsg.Peek())
	}
	if len(a.subList.Peek()) != 0 {
		t.Fatalf("submodules remain after remove: %+v", a.subList.Peek())
	}
	if !tt.HasText("No submodules in this repository. Add… clones one in.") {
		t.Errorf("empty state missing; texts=%q", tt.Texts())
	}
	if a.subSummary.Peek() != "" {
		t.Errorf("subSummary after remove = %q, want empty", a.subSummary.Peek())
	}
}

func TestWorktreesDialogAddOpenLockRemoveDirty(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)

	a.openWorktrees()
	tt.Frame()
	if !tt.HasText("Worktrees") || !tt.HasText("main worktree") {
		t.Fatalf("worktrees dialog incomplete; texts=%q", tt.Texts())
	}
	click(t, tt, "Add worktree")
	wtPath := filepath.Join(t.TempDir(), "wt-feature")
	a.wtAddPath.Set(wtPath)
	a.wtAddBranch.Set("feature")
	tt.Frame()
	click(t, tt, "Add Worktree")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("worktree add error: %s", a.errMsg.Peek())
	}
	if len(a.wtList.Peek()) != 2 {
		t.Fatalf("worktrees = %+v, want 2", a.wtList.Peek())
	}
	var feature string
	for _, tree := range a.wtList.Peek() {
		if tree.Branch == "feature" {
			feature = tree.Path
		}
	}
	if feature == "" {
		t.Fatalf("feature worktree missing: %+v", a.wtList.Peek())
	}
	a.wtSelected.Set(feature)
	tt.Frame()
	click(t, tt, "Open worktree")
	tt.Frame()
	if a.branchLabel.Peek() != "feature" {
		t.Fatalf("branch after open = %q, want feature", a.branchLabel.Peek())
	}

	a.switchRepo(dir)
	a.openWorktrees()
	tt.Frame()
	a.wtSelected.Set(feature)
	tt.Frame()
	// Lock with a reason, then unlock.
	click(t, tt, "Lock worktree")
	a.wtLockReason.Set("on removable media")
	tt.Frame()
	click(t, tt, "Lock")
	waitIdle(t, tt, a)
	if tree, ok := a.selectedWorktree(); !ok || !tree.Locked ||
		tree.LockReason != "on removable media" {
		t.Fatalf("after lock selected = %+v, %v", tree, ok)
	}
	click(t, tt, "Unlock worktree")
	waitIdle(t, tt, a)
	if tree, _ := a.selectedWorktree(); tree.Locked {
		t.Fatalf("worktree still locked: %+v", tree)
	}

	// Dirty removal demands the explicit Force box.
	writeFile(t, feature, "dirty.txt", "uncommitted\n")
	click(t, tt, "Remove worktree")
	if !tt.HasText("uncommitted changes") {
		t.Fatalf("remove confirm does not name dirty state; texts=%q", tt.Texts())
	}
	if !a.wtRemoveNeedsForce() || a.wtRemoveForce.Peek() {
		t.Fatal("dirty remove should require force, unchecked by default")
	}
	a.confirmWorktreeRemove() // refused without force
	if len(a.wtList.Peek()) != 2 {
		t.Fatal("dirty worktree removed without force")
	}
	click(t, tt, "Force remove worktree")
	click(t, tt, "Remove Worktree")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("worktree remove error: %s", a.errMsg.Peek())
	}
	if len(a.wtList.Peek()) != 1 {
		t.Fatalf("worktrees after remove = %+v", a.wtList.Peek())
	}
	// Prune preview is honest about having nothing to do.
	click(t, tt, "Preview worktree prune")
	if !tt.HasText("Nothing to prune") {
		t.Errorf("prune preview missing; texts=%q", tt.Texts())
	}
	// Detached mode, path via the injected folder picker.
	detached := filepath.Join(t.TempDir(), "wt-detached")
	a.pickFolder = func(title string) (string, error) { return detached, nil }
	click(t, tt, "Add worktree")
	click(t, tt, "Browse for worktree path")
	waitFor(t, tt, "browse path", func() bool {
		return a.wtAddPath.Peek() == detached
	})
	a.wtAddMode.Set("detached")
	tt.Frame()
	click(t, tt, "Add Worktree")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("detached worktree add error: %s", a.errMsg.Peek())
	}
	found := false
	for _, tree := range a.wtList.Peek() {
		if tree.Detached && tree.Branch == "" {
			found = true
			a.wtSelected.Set(tree.Path)
		}
	}
	if !found {
		t.Fatalf("detached worktree missing: %+v", a.wtList.Peek())
	}
	tt.Frame()
	click(t, tt, "Remove worktree")
	if a.wtRemoveNeedsForce() {
		t.Fatal("clean detached worktree should not need force")
	}
	click(t, tt, "Remove Worktree")
	waitIdle(t, tt, a)
	if len(a.wtList.Peek()) != 1 {
		t.Fatalf("worktrees after detached remove = %+v", a.wtList.Peek())
	}
}

// gitOnlyPath returns a PATH containing only git itself (a
// symlink in a temp dir). PATH=git's own directory does not hide
// git-lfs on CI runners, where both live in /usr/bin.
func gitOnlyPath(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	if err := os.Symlink(git, filepath.Join(dir, "git")); err != nil {
		t.Skipf("cannot symlink git for PATH isolation: %v", err)
	}
	probe := exec.Command(filepath.Join(dir, "git"), "lfs", "version")
	probe.Env = append(os.Environ(), "PATH="+dir)
	if out, err := probe.CombinedOutput(); err == nil {
		t.Skipf("git-lfs reachable via git exec dir despite PATH isolation: %s", out)
	}
	return dir
}

// neutralizeLFSFilter pins the repo's lfs filter driver to a
// pass-through, overriding any system/global git-lfs install
// (CI runners ship one). Otherwise git operations invoke the
// real filter-process — or the fake stand-in, which does not
// speak the protocol — and fail for environment reasons.
func neutralizeLFSFilter(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "config", "filter.lfs.clean", "cat")
	runGit(t, dir, "config", "filter.lfs.smudge", "cat")
	runGit(t, dir, "config", "filter.lfs.process", "")
	runGit(t, dir, "config", "filter.lfs.required", "false")
}

const advLFSPointer = "version https://git-lfs.github.com/spec/v1\n" +
	"oid sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n" +
	"size 12345\n"

func TestLFSDialogMissingAndFakeInstalled(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t)
	neutralizeLFSFilter(t, dir)
	writeFile(t, dir, ".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	writeFile(t, dir, "data.bin", advLFSPointer)
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "lfs pointer")
	// A changed pointer in the working tree, for the editable check.
	writeFile(t, dir, "data.bin",
		strings.Replace(advLFSPointer, "size 12345", "size 999", 1))

	gitDir := gitOnlyPath(t)
	t.Setenv("PATH", gitDir) // no git-lfs reachable

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if !strings.Contains(a.lfsSummary.Peek(), "not installed") {
		t.Fatalf("lfsSummary = %q", a.lfsSummary.Peek())
	}
	a.openLFS()
	tt.Frame()
	for _, want := range []string{"Git LFS", "git-lfs is not installed",
		"brew install git-lfs", "*.bin", "data.bin", "LFS pointer"} {
		if !tt.HasText(want) {
			t.Errorf("LFS dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	if a.lfsInstalled.Peek() {
		t.Fatal("git-lfs reported installed with PATH=" + gitDir)
	}
	// The pointer diff is not editable.
	a.openWorkingDiff("data.bin")
	tt.Frame()
	a.loadWorkingDiff()
	if !a.wdCurrent.LFSPointer {
		t.Fatalf("working diff not flagged as LFS pointer: %+v", a.wdCurrent)
	}
	if a.wdEditableNow() {
		t.Fatal("LFS pointer diff reported editable")
	}

	// Fake git-lfs on PATH, as the engine tests do.
	fakeDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  version) echo \"git-lfs/3.5.1 (GitHub; linux amd64; go 1.21)\" ;;\n" +
		"  pull) echo \"pull progress\" ;;\n" +
		"  fetch) echo \"fetch progress\" ;;\n" +
		"  prune) echo \"prune output: $@\" ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "git-lfs"),
		[]byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+":"+gitDir)
	a.refreshLFS()
	tt.Frame()
	if !a.lfsInstalled.Peek() || !tt.HasText("git-lfs 3.5.1 is installed") {
		t.Fatalf("fake git-lfs not picked up; texts=%q", tt.Texts())
	}
	click(t, tt, "LFS Pull")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("LFS pull error: %s", a.errMsg.Peek())
	}
	click(t, tt, "LFS Fetch")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("LFS fetch error: %s", a.errMsg.Peek())
	}
	click(t, tt, "Preview LFS prune")
	if !tt.HasText("prune output: prune --dry-run") {
		t.Fatalf("prune preview missing; texts=%q", tt.Texts())
	}
	click(t, tt, "Prune LFS objects")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("LFS prune error: %s", a.errMsg.Peek())
	}
	if !tt.HasText("prune output: prune") {
		t.Errorf("prune report missing; texts=%q", tt.Texts())
	}
}

func TestBisectDialogBannerMarksAndReset(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t) // c1 "first commit"
	good := advHash(t, dir, "HEAD")
	var badHash string
	for i := 2; i <= 5; i++ {
		commitFile(t, dir, "a.txt", strings.Repeat("x", i)+"\n",
			"commit "+string(rune('0'+i)))
		if i == 4 {
			badHash = advHash(t, dir, "HEAD")
		}
	}
	head := advHash(t, dir, "HEAD")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openBisectStart(good)
	tt.Frame()
	if !tt.HasText("Start Bisect") || a.bisectBad.Peek() != "HEAD" ||
		a.bisectGood.Peek() != good {
		t.Fatalf("bisect dialog not prefilled; texts=%q", tt.Texts())
	}
	click(t, tt, "Start Bisect")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("bisect start error: %s", a.errMsg.Peek())
	}
	if !a.bisectState.Peek().Active {
		t.Fatal("bisect not active after start")
	}
	if !tt.HasText("Bisecting — at") || !tt.HasText("Reset Bisect") {
		t.Fatalf("bisect banner missing; texts=%q", tt.Texts())
	}
	if item := a.Menu().ItemByID("git:bisect"); item == nil || !item.Disabled {
		t.Error("Start Bisect menu item should disable while active")
	}
	// c4 introduced the bug: commits 2-3 good, 4-5 bad.
	for i := 0; i < 8 && !a.bisectState.Peek().Done; i++ {
		subject := a.bisectState.Peek().Subject
		if subject == "first commit" || subject == "commit 2" ||
			subject == "commit 3" {
			click(t, tt, "Bisect Mark Good")
		} else {
			click(t, tt, "Bisect Mark Bad")
		}
		waitIdle(t, tt, a)
		if a.errMsg.Peek() != "" {
			t.Fatalf("bisect mark error: %s", a.errMsg.Peek())
		}
	}
	state := a.bisectState.Peek()
	if !state.Done || state.FirstBad != badHash {
		t.Fatalf("bisect state = %+v, want first bad %s", state, badHash)
	}
	if !tt.HasText("First bad commit") {
		t.Errorf("first-bad banner missing; texts=%q", tt.Texts())
	}
	click(t, tt, "Reset Bisect")
	waitIdle(t, tt, a)
	if a.bisectState.Peek().Active {
		t.Fatal("bisect still active after reset")
	}
	if a.branchLabel.Peek() != "main" || advHash(t, dir, "HEAD") != head {
		t.Fatalf("after reset branch=%q HEAD=%s, want main at %s",
			a.branchLabel.Peek(), advHash(t, dir, "HEAD"), head)
	}
}

func TestReflogDialogCheckoutAndCherryPick(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t)
	commitFile(t, dir, "b.txt", "second\n", "second commit")
	second := advHash(t, dir, "HEAD")
	runGit(t, dir, "reset", "--hard", "HEAD~1")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openReflog()
	tt.Frame()
	for _, want := range []string{"Reflog", "HEAD@{0}", "reset",
		"expire after 90 days"} {
		if !tt.HasText(want) {
			t.Errorf("reflog dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	selectEntry := func(hash string) {
		t.Helper()
		for _, entry := range a.reflogList.Peek() {
			if entry.Hash == hash {
				a.reflogSelected.Set(reflogKey(entry))
				tt.Frame()
				return
			}
		}
		t.Fatalf("reflog entry %s not listed: %+v", hash, a.reflogList.Peek())
	}
	selectEntry(second)
	click(t, tt, "Checkout reflog revision")
	if !tt.HasText("Checkout Revision") {
		t.Fatalf("checkout confirm missing; texts=%q", tt.Texts())
	}
	click(t, tt, "Checkout")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("reflog checkout error: %s", a.errMsg.Peek())
	}
	if !strings.Contains(a.branchLabel.Peek(), "detached") ||
		advHash(t, dir, "HEAD") != second {
		t.Fatalf("after reflog checkout branch=%q HEAD=%s",
			a.branchLabel.Peek(), advHash(t, dir, "HEAD"))
	}

	// Back on main, the same entry cherry-picks; the reset dialog
	// also opens from it (cancelled here).
	runGit(t, dir, "checkout", "main")
	a.load()
	tt.Frame()
	a.openReflog()
	tt.Frame()
	selectEntry(second)
	click(t, tt, "Reset current branch to reflog entry")
	if !tt.HasText("Reset Current Branch to Here") {
		t.Fatalf("reset dialog missing; texts=%q", tt.Texts())
	}
	click(t, tt, "Cancel")
	a.openReflog()
	tt.Frame()
	selectEntry(second)
	click(t, tt, "Cherry-pick reflog entry")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("reflog cherry-pick error: %s", a.errMsg.Peek())
	}
	if a.branchLabel.Peek() != "main" ||
		readFileStr(t, filepath.Join(dir, "b.txt")) != "second\n" {
		t.Fatalf("after pick branch=%q, b.txt not restored", a.branchLabel.Peek())
	}
}

func TestPatchCreateCopySaveAndApply(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t)
	writeFile(t, dir, "a.txt", "two\n")
	writeFile(t, dir, "b.txt", "new file\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "second commit")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	var clipboard string
	a.writeClipboard = func(text string, done func(error)) {
		clipboard = text
		done(nil)
	}
	a.readClipboard = func() string { return clipboard }
	saved := filepath.Join(t.TempDir(), "change.patch")
	a.saveFile = func(title, defaultName string) (string, error) {
		return saved, nil
	}
	a.pickFile = func(title string) (string, error) { return saved, nil }

	a.openCreatePatchFromCommits(a.commits.Peek()[:1])
	tt.Frame()
	if !tt.HasText("Create Patch") ||
		!strings.Contains(a.patchText.Peek(), "Subject:") ||
		!strings.Contains(a.patchText.Peek(), "+two") {
		t.Fatalf("create patch preview wrong; note=%q patch=%q",
			a.patchNote.Peek(), a.patchText.Peek())
	}
	click(t, tt, "Copy patch to clipboard")
	if clipboard != a.patchText.Peek() || clipboard == "" {
		t.Fatal("clipboard did not receive the full patch")
	}
	click(t, tt, "Save patch to file")
	waitFor(t, tt, "saved patch file", func() bool {
		_, err := os.Stat(saved)
		return err == nil
	})
	if got := readFileStr(t, saved); got != clipboard {
		t.Fatalf("saved patch differs from clipboard patch")
	}
	click(t, tt, "Close")

	// Apply it back onto the parent commit.
	runGit(t, dir, "reset", "--hard", "HEAD~1")
	a.load()
	tt.Frame()
	a.openApplyPatch()
	tt.Frame()
	click(t, tt, "Load patch from clipboard")
	click(t, tt, "Check patch")
	if !a.patchChecked.Peek() || !a.patchApplies.Peek() ||
		!tt.HasText("Applies cleanly") {
		t.Fatalf("patch check = checked %v applies %v note %q",
			a.patchChecked.Peek(), a.patchApplies.Peek(),
			a.patchCheckNote.Peek())
	}
	click(t, tt, "Apply Patch")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("apply patch error: %s", a.errMsg.Peek())
	}
	if a.patchApplyOpen.Peek() {
		t.Fatal("apply dialog stayed open after success")
	}
	if readFileStr(t, filepath.Join(dir, "a.txt")) != "two\n" ||
		readFileStr(t, filepath.Join(dir, "b.txt")) != "new file\n" {
		t.Fatal("applied patch did not land")
	}

	// Working-changes source.
	writeFile(t, dir, "a.txt", "two\nmore\n")
	a.load()
	tt.Frame()
	a.openCreatePatch()
	tt.Frame()
	click(t, tt, "Patch from working changes")
	if !strings.Contains(a.patchText.Peek(), "+more") {
		t.Fatalf("working patch = %q", a.patchText.Peek())
	}
	click(t, tt, "Close")

}

func TestPatchApplyConflictThreeWayOpensConflicts(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t)
	writeFile(t, dir, "f.txt", "l1\nl2\nl3\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "base")
	writeFile(t, dir, "f.txt", "l1\nL2\nl3\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "second")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	var clipboard string
	a.writeClipboard = func(text string, done func(error)) {
		clipboard = text
		done(nil)
	}
	a.readClipboard = func() string { return clipboard }
	a.openCreatePatchFromCommits(a.commits.Peek()[:1])
	tt.Frame()
	click(t, tt, "Copy patch to clipboard")
	click(t, tt, "Close")

	// A conflicting change committed on the parent: the patch no
	// longer applies plainly, and three-way must merge-conflict.
	runGit(t, dir, "reset", "--hard", "HEAD~1")
	writeFile(t, dir, "f.txt", "l1\nC2\nl3\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "conflicting change")
	a.load()
	tt.Frame()

	a.openApplyPatch()
	tt.Frame()
	click(t, tt, "Load patch from clipboard")
	click(t, tt, "Check patch")
	if !a.patchChecked.Peek() || a.patchApplies.Peek() {
		t.Fatalf("conflicting patch check applies=%v note=%q",
			a.patchApplies.Peek(), a.patchCheckNote.Peek())
	}
	if ok, _ := a.patchApplyState(); ok {
		t.Fatal("plain apply enabled after a failed check")
	}
	a.confirmApplyPatch() // refused: no force, no silent apply
	if got := readFileStr(t, filepath.Join(dir, "f.txt")); got != "l1\nC2\nl3\n" {
		t.Fatalf("refused plain apply touched the tree: %q", got)
	}
	click(t, tt, "Three-way merge")
	if ok, label := a.patchApplyState(); !ok ||
		!strings.Contains(label, "Apply Anyway") {
		t.Fatalf("three-way apply state = %v %q", ok, label)
	}
	click(t, tt, "Apply Anyway (three-way)")
	waitIdle(t, tt, a)
	if a.conflictCount() == 0 {
		t.Fatalf("three-way conflict left no conflicts; err=%q", a.errMsg.Peek())
	}
	if !a.conflictsOpen.Peek() {
		t.Fatal("conflicts dialog did not open after three-way apply")
	}
	if !strings.Contains(readFileStr(t, filepath.Join(dir, "f.txt")), "<<<<<<<") {
		t.Fatal("conflict markers missing in f.txt")
	}
}

func TestAdvancedMenuOpsWatcherAndSwitchReset(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t)
	other := cleanRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)

	m := a.Menu()
	for _, id := range []string{"git:submodules", "git:worktrees", "git:lfs",
		"git:bisect", "git:reflog", "git:create-patch", "git:apply-patch"} {
		if item := m.ItemByID(id); item == nil || item.Disabled {
			t.Errorf("menu item %s missing or disabled: %+v", id, item)
		}
	}
	a.opsOpen.Set(true)
	tt.Frame()
	for _, want := range []string{"Submodules…", "Worktrees…", "Git LFS…",
		"Start Bisect…", "Reflog…", "Create Patch…", "Apply Patch…"} {
		if !tt.HasText(want) {
			t.Errorf("ops popup missing %q; texts=%q", want, tt.Texts())
		}
	}
	a.opsOpen.Set(false)

	// Every advanced dialog (and the changelist ones) blocks the
	// watcher refresh.
	for name, open := range map[string]*ui.Signal[bool]{
		"submodules": a.subOpen, "worktrees": a.wtOpen, "lfs": a.lfsOpen,
		"bisect": a.bisectOpen, "reflog": a.reflogOpen,
		"patchCreate": a.patchCreateOpen, "patchApply": a.patchApplyOpen,
		"clNew": a.clNewOpen, "shelve": a.shelveOpen,
		"unshelve": a.unshelveOpen,
	} {
		open.Set(true)
		if !a.refreshBlocked() {
			t.Errorf("%s dialog does not block watcher refresh", name)
		}
		open.Set(false)
	}

	// Switching projects closes and clears everything advanced.
	a.subOpen.Set(true)
	a.patchApplyText.Set("stale patch")
	a.patchApplyOpen.Set(true)
	a.switchRepo(other)
	tt.Frame()
	if a.subOpen.Peek() || a.patchApplyOpen.Peek() ||
		a.patchApplyText.Peek() != "" || a.bisectState.Peek().Active {
		t.Fatal("advanced state survived a project switch")
	}
}

func TestSubmoduleAddDialog(t *testing.T) {
	ownConfig(t)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")
	sub := cleanRepo(t)
	super := cleanRepo(t)
	a := NewApp(super)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openSubmodules()
	tt.Frame()
	if !tt.HasText("No submodules in this repository. Add… clones one in.") {
		t.Fatalf("empty state missing; texts=%q", tt.Texts())
	}
	click(t, tt, "Add submodule")
	a.subAddURL.Set(sub)
	a.subAddPath.Set("vendor/sub")
	tt.Frame()
	click(t, tt, "Add Submodule")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("submodule add error: %s", a.errMsg.Peek())
	}
	if a.subAddOpen.Peek() {
		t.Fatal("add dialog stayed open after success")
	}
	if len(a.subList.Peek()) != 1 || a.subList.Peek()[0].Path != "vendor/sub" {
		t.Fatalf("submodules after add = %+v", a.subList.Peek())
	}
	if !strings.Contains(a.subProgress.Peek(), "staged; commit to record it") {
		t.Errorf("add progress = %q", a.subProgress.Peek())
	}
	// Init on the selected submodule is a no-op success path.
	click(t, tt, "Init submodule")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("submodule init error: %s", a.errMsg.Peek())
	}
	click(t, tt, "Sync submodule")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("submodule sync error: %s", a.errMsg.Peek())
	}
}

func TestAdvancedLogAndChangesMenuEntries(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t)
	commitFile(t, dir, "a.txt", "two\n", "second commit")
	first := advHash(t, dir, "HEAD~1")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	if err := tt.RightClick("first commit"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	for _, want := range []string{"Create Patch…",
		"Start Bisect (this commit good)…"} {
		found := false
		for _, item := range menu {
			if item == want {
				found = true
			}
		}
		if !found {
			t.Errorf("log menu %q missing %q", menu, want)
		}
	}
	if err := tt.ChooseMenuItem("Start Bisect (this commit good)…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.bisectOpen.Peek() || a.bisectGood.Peek() != first ||
		a.bisectBad.Peek() != "HEAD" {
		t.Fatalf("bisect dialog prefill: open=%v good=%q bad=%q",
			a.bisectOpen.Peek(), a.bisectGood.Peek(), a.bisectBad.Peek())
	}
	click(t, tt, "Cancel")

	// Changes-menu handler: patch from the selected changed file.
	writeFile(t, dir, "a.txt", "two\nmore\n")
	a.load()
	tt.Frame()
	a.openCreatePatchFromChanges(a.tracked.Peek())
	tt.Frame()
	if !strings.Contains(a.patchNote.Peek(), "1 selected file(s): a.txt") ||
		!strings.Contains(a.patchText.Peek(), "+more") {
		t.Fatalf("changes patch note=%q patch=%q",
			a.patchNote.Peek(), a.patchText.Peek())
	}
}
