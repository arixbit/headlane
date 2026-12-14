package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestCommitOptionsDialogAmendAuthorSignOff(t *testing.T) {
	t.Setenv("HEADLANE_CONFIG", filepath.Join(t.TempDir(), "settings.json"))
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)

	a.msg.Set("draft before amend")
	for _, want := range []string{"second commit", "draft before amend"} {
		if err := tt.Click("Amend last commit"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !strings.Contains(a.msg.Peek(), want) {
			t.Fatalf("panel amend message = %q, want %q", a.msg.Peek(), want)
		}
	}
	a.openCommitOptions()
	tt.Frame()
	for _, want := range []string{
		"Commit Options", "Amend commit", "Sign-off", "Sign commit",
		"Skip commit hooks (--no-verify)", "commit.gpgsign is off",
	} {
		if !tt.HasText(want) {
			t.Errorf("dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	// Amend prefills HEAD's message; author + sign-off set.
	a.msg.Set("my draft")
	a.toggleAmend()
	if !strings.Contains(a.msg.Peek(), "second commit") {
		t.Errorf("msg = %q, want HEAD message prefilled", a.msg.Peek())
	}
	a.toggleAmend()
	if a.msg.Peek() != "my draft" {
		t.Errorf("msg = %q, want draft restored on uncheck", a.msg.Peek())
	}
	a.toggleAmend()
	a.optAuthorName.Set("Bob")
	a.optAuthorEmail.Set("bob@example.com")
	a.optSignOff.Set(true)
	a.closeCommitOptions()
	tt.Frame()

	// Stage README and amend it into HEAD.
	for _, c := range a.tracked.Peek() {
		if c.Path == "README.md" {
			a.toggleStage(c)
		}
	}
	waitIdle(t, tt, a)
	if ok, reason := a.commitState(); !ok {
		t.Fatalf("commitState = %q, want amend ready", reason)
	}
	a.doCommit()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("amend error: %s", a.errMsg.Peek())
	}
	if a.optAmend.Peek() {
		t.Error("amend must reset after commit")
	}
	commits := a.commits.Peek()
	if len(commits) == 0 || commits[0].Subject != "second commit" {
		t.Fatalf("HEAD = %+v, want amended second commit", commits)
	}
	if commits[0].Author != "Bob" {
		t.Errorf("author = %q, want Bob", commits[0].Author)
	}
	if !strings.Contains(commits[0].Body, "Signed-off-by: alice <alice@example.com>") {
		t.Errorf("body = %q, want sign-off trailer", commits[0].Body)
	}
	// Author/sign-off persisted; amend/no-verify not in the file.
	data, err := os.ReadFile(os.Getenv("HEADLANE_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "bob@example.com") ||
		!strings.Contains(string(data), "commitSignOff") {
		t.Errorf("settings = %s, want author+sign-off persisted", data)
	}
	if strings.Contains(string(data), "amend") || strings.Contains(string(data), "noVerify") {
		t.Errorf("settings = %s, amend/no-verify must not persist", data)
	}
}

func TestCommitOptionsAuthorValidationBlocks(t *testing.T) {
	t.Setenv("HEADLANE_CONFIG", filepath.Join(t.TempDir(), "settings.json"))
	a := NewApp(makeRepo(t))
	_ = ui.NewTester(a.View, 1642, 1015)
	a.optAuthorName.Set("Bob")
	if ok, reason := a.commitState(); ok ||
		!strings.Contains(reason, "both a name and an email") {
		t.Errorf("commitState ok=%v reason=%q, want author validation", ok, reason)
	}
}

func TestCommitMessageHistoryUse(t *testing.T) {
	t.Setenv("HEADLANE_CONFIG", filepath.Join(t.TempDir(), "settings.json"))
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openCommitOptions()
	tt.Frame()
	if len(a.optHistory.Peek()) == 0 {
		t.Fatal("history should list recent messages")
	}
	a.optHistoryPick.Set("first commit")
	tt.Frame()
	if err := tt.Click("Use"); err != nil {
		t.Fatal(err)
	}
	if a.msg.Peek() != "first commit" {
		t.Errorf("msg = %q, want history message", a.msg.Peek())
	}
}
