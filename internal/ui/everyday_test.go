package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo/ui"
)

func ownEverydayConfig(t *testing.T) {
	t.Helper()
	t.Setenv("HEADLANE_CONFIG", filepath.Join(t.TempDir(), "settings.json"))
}

func TestIgnoreDialogAddsPattern(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t) // notes.txt untracked
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openIgnore("notes.txt", false)
	tt.Frame()
	if !tt.HasText("Add to .gitignore") {
		t.Fatalf("ignore dialog missing; texts=%q", tt.Texts())
	}
	if len(a.ignoreChoices) < 3 {
		t.Fatalf("choices = %+v, want exact/name/extension at least", a.ignoreChoices)
	}
	a.confirmIgnore()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("ignore error: %s", a.errMsg.Peek())
	}
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil || !strings.Contains(string(data), "notes.txt") {
		t.Fatalf(".gitignore = %q, err=%v", data, err)
	}
	for _, c := range a.untracked.Peek() {
		if c.Path == "notes.txt" {
			t.Error("notes.txt should leave Unversioned after ignoring")
		}
	}
	// Ignored view explains the rule.
	a.openIgnoredFiles()
	tt.Frame()
	if !tt.HasText("Ignored Files") {
		t.Fatalf("ignored dialog missing; texts=%q", tt.Texts())
	}
	a.explainIgnore("notes.txt")
	if !strings.Contains(a.ignoredExplain.Peek(), ".gitignore") ||
		!strings.Contains(a.ignoredExplain.Peek(), "line 1") {
		t.Errorf("explain = %q", a.ignoredExplain.Peek())
	}
	a.explainIgnore("README.md")
	if !strings.Contains(a.ignoredExplain.Peek(), "not ignored") {
		t.Errorf("explain tracked = %q", a.ignoredExplain.Peek())
	}
}

func TestTagsDialogPushAndDelete(t *testing.T) {
	ownEverydayConfig(t)
	bare, one := makeRemoteRepo(t)
	runGit(t, one, "tag", "-a", "v1.0", "-m", "release one")
	runGit(t, one, "tag", "light")
	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openTags()
	tt.Frame()
	if !tt.HasText("Tags") || len(a.tagList.Peek()) != 2 {
		t.Fatalf("tags dialog: list=%+v texts=%q", a.tagList.Peek(), tt.Texts())
	}
	a.tagSelected.Set("v1.0")
	tag, ok := a.selectedTag()
	if !ok || !tag.Annotated || tag.Subject != "release one" {
		t.Fatalf("selected tag = %+v ok=%v", tag, ok)
	}
	// Push single tag.
	if err := tt.Click("Push tag"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("push tag error: %s", a.errMsg.Peek())
	}
	if bareHead(t, bare, "refs/tags/v1.0") == "" {
		t.Fatal("v1.0 should be on the remote")
	}
	if bareHead(t, bare, "refs/tags/light") != "" {
		t.Fatal("light should not have been pushed")
	}
	// Delete on remote (confirm), local stays.
	a.askDeleteTag(true)
	tt.Frame()
	a.confirmDeleteTag()
	waitIdle(t, tt, a)
	if bareHead(t, bare, "refs/tags/v1.0") != "" {
		t.Fatal("v1.0 should be deleted on the remote")
	}
	if len(a.tagList.Peek()) != 2 {
		t.Fatalf("local tags after remote delete = %+v", a.tagList.Peek())
	}
	// Delete local.
	a.askDeleteTag(false)
	a.confirmDeleteTag()
	waitIdle(t, tt, a)
	if len(a.tagList.Peek()) != 1 || a.tagList.Peek()[0].Name != "light" {
		t.Fatalf("local tags after delete = %+v", a.tagList.Peek())
	}
	// Checkout the remaining tag: detached HEAD.
	a.tagSelected.Set("light")
	a.checkoutSelectedTag()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("checkout tag error: %s", a.errMsg.Peek())
	}
	if !strings.Contains(a.branchLabel.Peek(), "detached") {
		t.Errorf("branchLabel = %q, want detached", a.branchLabel.Peek())
	}
}

func TestPullDialogModes(t *testing.T) {
	ownEverydayConfig(t)
	bare, one := makeRemoteRepo(t)
	two := cloneTwo(t, bare)
	writeFile(t, two, "b.txt", "two\n")
	runGit(t, two, "add", ".")
	runGit(t, two, "commit", "-m", "second commit")
	runGit(t, two, "push")

	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openPull()
	tt.Frame()
	if !tt.HasText("Pull") || a.pullRemote.Peek() != "origin" ||
		a.pullBranch.Peek() != "main" {
		t.Fatalf("pull dialog state: remote=%q branch=%q texts=%q",
			a.pullRemote.Peek(), a.pullBranch.Peek(), tt.Texts())
	}
	// Invalid combo is refused with the reason.
	a.pullMode.Set(string(git.PullRebase))
	a.pullSquash.Set(true)
	if ok, reason := a.pullValid(); ok || !strings.Contains(reason, "Squash") {
		t.Fatalf("pullValid squash+rebase = %v %q", ok, reason)
	}
	a.pullSquash.Set(false)
	a.pullMode.Set(string(git.PullFFOnly))
	a.confirmPull()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("pull error: %s", a.errMsg.Peek())
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); err != nil {
		t.Errorf("b.txt should exist after ff-only pull: %v", err)
	}
	if !strings.Contains(a.opStatus.Peek(), "Pulled origin/main") {
		t.Errorf("opStatus = %q", a.opStatus.Peek())
	}
}

func TestPushRejectedOffersUpdateAndRetry(t *testing.T) {
	ownEverydayConfig(t)
	bare, one := makeRemoteRepo(t)
	two := cloneTwo(t, bare)
	writeFile(t, two, "b.txt", "two\n")
	runGit(t, two, "add", ".")
	runGit(t, two, "commit", "-m", "their commit")
	runGit(t, two, "push")
	writeFile(t, one, "c.txt", "mine\n")
	runGit(t, one, "add", ".")
	runGit(t, one, "commit", "-m", "my commit")

	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openPush()
	tt.Frame()
	a.confirmPush(false)
	waitIdle(t, tt, a)
	if !a.pushRejectedOpen.Peek() {
		t.Fatalf("push-rejected dialog should open; err=%q status=%q",
			a.errMsg.Peek(), a.opStatus.Peek())
	}
	tt.Frame()
	if !tt.HasText("Push Rejected") || !tt.HasText("Update and Push Again") {
		t.Fatalf("rejected dialog texts=%q", tt.Texts())
	}
	if a.errMsg.Peek() != "" {
		t.Errorf("banner should stay clear while dialog decides: %q", a.errMsg.Peek())
	}
	a.confirmUpdateAndRetryPush()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("update+retry error: %s", a.errMsg.Peek())
	}
	if bareHead(t, bare, "refs/heads/main") != a.repo.Head {
		t.Error("remote main should be at local HEAD after update+retry")
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); err != nil {
		t.Errorf("their file should be merged in: %v", err)
	}
}

func TestFetchOptionsStalePreviewAndPrune(t *testing.T) {
	ownEverydayConfig(t)
	bare, one := makeRemoteRepo(t)
	two := cloneTwo(t, bare)
	runGit(t, two, "switch", "-c", "gone")
	writeFile(t, two, "g.txt", "gone\n")
	runGit(t, two, "add", ".")
	runGit(t, two, "commit", "-m", "gone commit")
	runGit(t, two, "push", "-u", "origin", "gone")
	runGit(t, one, "fetch", "--all")
	runGit(t, two, "switch", "main")
	runGit(t, two, "push", "origin", "--delete", "gone")

	a := NewApp(one)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openFetchOptions()
	tt.Frame()
	if !tt.HasText("Fetch") || !tt.HasText("Remote branch cleanup") {
		t.Fatalf("fetch dialog texts=%q", tt.Texts())
	}
	a.previewStale()
	waitIdle(t, tt, a)
	if len(a.staleList.Peek()) != 1 ||
		!strings.Contains(a.staleList.Peek()[0], "gone") {
		t.Fatalf("stale list = %v err=%q", a.staleList.Peek(), a.errMsg.Peek())
	}
	a.confirmPrune()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("prune error: %s", a.errMsg.Peek())
	}
	found := false
	for _, rb := range a.branchList.Peek().Remote {
		if strings.Contains(rb.Name, "gone") {
			found = true
		}
	}
	if found {
		t.Error("origin/gone tracking ref should be pruned")
	}
	_ = bare
}

func TestGoToHashAndRefAndRegexFilter(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	runGit(t, dir, "tag", "v1")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	first := a.commits.Peek()[1]
	a.openGoTo()
	a.gotoText.Set(first.Short)
	a.confirmGoTo()
	if a.selected.Peek() != first.Hash || a.gotoOpen.Peek() {
		t.Fatalf("go to hash: selected=%q open=%v note=%q",
			a.selected.Peek(), a.gotoOpen.Peek(), a.gotoNote.Peek())
	}
	a.openGoTo()
	a.gotoText.Set("v1")
	a.confirmGoTo()
	if a.selected.Peek() != a.repo.Head {
		t.Errorf("go to tag should select HEAD commit, selected=%q", a.selected.Peek())
	}
	a.openGoTo()
	a.gotoText.Set("no-such-ref-xyz")
	a.confirmGoTo()
	if !a.gotoOpen.Peek() || a.gotoNote.Peek() == "" {
		t.Errorf("bad ref should keep dialog with reason, note=%q", a.gotoNote.Peek())
	}
	a.gotoOpen.Set(false)

	// Regex filter over full history.
	a.logRegex.Set(true)
	a.logQuery.Set("^first|second commit$")
	a.runFilterSearch()
	tt.Frame()
	if len(a.filtered()) != 2 {
		t.Errorf("regex filter = %d commits, want 2", len(a.filtered()))
	}
	a.logCase.Set(true)
	a.logQuery.Set("^FIRST")
	a.runFilterSearch()
	tt.Frame()
	if len(a.filtered()) != 0 {
		t.Errorf("case-sensitive regex = %d, want 0", len(a.filtered()))
	}
	a.clearLogFilter()
	if a.logRegex.Peek() || a.logCase.Peek() {
		t.Error("clear should reset regex/case toggles")
	}
}

func TestStashSilentlyUI(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t) // modified README + untracked notes.txt
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.doStashSilently()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stash silently error: %s", a.errMsg.Peek())
	}
	if len(a.tracked.Peek())+len(a.untracked.Peek()) != 0 {
		t.Errorf("tree should be clean, tracked=%v untracked=%v",
			a.tracked.Peek(), a.untracked.Peek())
	}
	if a.stashCount.Peek() != 1 {
		t.Errorf("stashCount = %d, want 1", a.stashCount.Peek())
	}
}

func TestSquashIntoCommitUI(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	// Clean the fixture's changes, then stage a fix for commit 1's file.
	runGit(t, dir, "checkout", "--", "README.md")
	if err := os.Remove(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "README.md", "# demo fixed\n")
	runGit(t, dir, "add", "README.md")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	var first git.Commit
	for _, c := range a.commits.Peek() {
		if c.Subject == "first commit" {
			first = c
		}
	}
	a.openSquashInto(first, git.FixupInto)
	tt.Frame()
	if !tt.HasText("Fixup into Commit") {
		t.Fatalf("squash dialog texts=%q", tt.Texts())
	}
	if ok, reason := a.squashState(); !ok {
		t.Fatalf("squashState = %v %q", ok, reason)
	}
	a.confirmSquashInto()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("squash into error: %s", a.errMsg.Peek())
	}
	if len(a.rawCommits) != 2 {
		t.Fatalf("history = %d commits, want 2 (fixup folded)", len(a.rawCommits))
	}
	data, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil || string(data) != "# demo fixed\n" {
		t.Errorf("README = %q err=%v", data, err)
	}
}

func TestRebaseOptionsInDialog(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	runGit(t, dir, "checkout", "--", "README.md")
	if err := os.Remove(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openInteractiveRebase(a.commits.Peek()[1], false)
	tt.Frame()
	for _, want := range []string{"Autosquash", "Update stacked branches", "Keep empty"} {
		if !tt.HasText(want) {
			t.Errorf("rebase dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	a.rebaseOnto.Set("-bad")
	if ok, _ := a.rebaseState(); ok {
		t.Error("flag-shaped onto should refuse")
	}
	a.rebaseOnto.Set("")
	a.rebaseAutosquash.Set(true)
	a.doInteractiveRebase()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("rebase error: %s", a.errMsg.Peek())
	}
}

func TestExternalDiffUI(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	// Show a commit diff first (clicking its file opens the tab).
	a.selectedFile.Set("internal/git/git.go")
	tt.Frame()
	// No command configured: pointer to Settings, no launch.
	a.openExternalDiff(surfMain)
	if !strings.Contains(a.errMsg.Peek(), "Settings") {
		t.Fatalf("errMsg = %q, want Settings pointer", a.errMsg.Peek())
	}
	// Configured script receives both sides.
	marker := filepath.Join(dir, "extdiff-marker.txt")
	script := filepath.Join(dir, "extdiff.sh")
	writeFile(t, dir, "extdiff.sh",
		"#!/bin/sh\ncat \"$1\" \"$2\" > "+marker+"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	a.settings.ExternalDiffCommand = script + " {local} {remote}"
	a.errMsg.Set("")
	a.openExternalDiff(surfMain)
	if a.errMsg.Peek() != "" {
		t.Fatalf("external diff error: %s", a.errMsg.Peek())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(marker)
		if err == nil && len(data) > 0 {
			if !strings.Contains(string(data), "func Log()") {
				t.Errorf("marker = %q, want diff sides", data)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("external diff script never ran")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
