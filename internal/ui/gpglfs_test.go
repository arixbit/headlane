package mainpage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo/ui"
)

func TestCommitOptionsSigningKeyPicker(t *testing.T) {
	t.Setenv("HEADLANE_CONFIG", filepath.Join(t.TempDir(), "settings.json"))
	// Empty HOME: no real ~/.ssh or keyring leaks into the list.
	t.Setenv("HOME", t.TempDir())
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openCommitOptions()
	tt.Frame()
	for _, want := range []string{"Signing key:", "git config default"} {
		if !tt.HasText(want) {
			t.Errorf("dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	if a.selectedSigningKey() != "" {
		t.Fatalf("default picker = %q, want git config", a.selectedSigningKey())
	}
	// Inject a listed key (the engine list is tested in
	// internal/git) and pick it.
	key := git.SigningKey{ID: "ABCDEF0123456789",
		UID: "Alice <alice@example.com>", Format: "openpgp"}
	a.optKeys = []git.SigningKey{key}
	a.optSign.Set(true)
	a.optSignTouched = true
	a.optKeyPick.Set(key.Label())
	tt.Frame()
	if got := a.commitOptions().SigningKey; got != key.ID {
		t.Fatalf("commitOptions key = %q, want %q", got, key.ID)
	}
	a.closeCommitOptions()
	data, err := os.ReadFile(os.Getenv("HEADLANE_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "commitSigningKey") ||
		!strings.Contains(string(data), key.ID) {
		t.Errorf("settings = %s, want key override persisted", data)
	}
	// Back to git config default: the override clears.
	a.openCommitOptions()
	a.optKeys = []git.SigningKey{key}
	a.optKeyPick.Set(gitConfigDefaultKey)
	a.closeCommitOptions()
	data, _ = os.ReadFile(os.Getenv("HEADLANE_CONFIG"))
	if strings.Contains(string(data), "commitSigningKey") {
		t.Errorf("settings = %s, want override cleared", data)
	}
	if a.commitOptions().SigningKey != "" {
		t.Error("default must not carry a key")
	}
}

func TestLogSignatureBadgeInAuthorCell(t *testing.T) {
	ownConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	commits := a.commits.Peek()
	if len(commits) == 0 {
		t.Fatal("no commits loaded")
	}
	commits[0].Signature = "G"
	commits[0].Signer = "Alice <alice@example.com>"
	a.commits.Set(commits)
	a.rawCommits = commits
	tt.Frame()
	found := false
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "✓ ") {
			found = true
		}
	}
	if !found {
		t.Errorf("no ✓ badge in author cell; texts=%q", tt.Texts())
	}
}

func TestLFSDialogTrackLocksContent(t *testing.T) {
	ownConfig(t)
	dir := cleanRepo(t)
	writeFile(t, dir, ".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	writeFile(t, dir, "data.bin", advLFSPointer)
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "lfs pointer")

	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	fakeDir := t.TempDir()
	logFile := filepath.Join(fakeDir, "argv.log")
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> \"$LFS_FAKE_LOG\"\n" +
		"case \"$1\" in\n" +
		"  version) echo \"git-lfs/3.5.1 (GitHub; linux amd64; go 1.21)\" ;;\n" +
		"  locks) echo '[{\"id\":\"42\",\"path\":\"data.bin\"," +
		"\"owner\":{\"name\":\"alice\"}}]' ;;\n" +
		"  track) echo \"Tracking $2\" ;;\n" +
		"  untrack) echo \"Untracking $2\" ;;\n" +
		"  lock) echo \"Locked $2\" ;;\n" +
		"  unlock) echo \"Unlocked $*\" ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "git-lfs"),
		[]byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LFS_FAKE_LOG", logFile)
	t.Setenv("PATH", fakeDir+":"+filepath.Dir(gitPath))

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openLFS()
	tt.Frame()
	for _, want := range []string{"File locks", "alice · ID 42",
		"Track", "Lock", "Pointer vs content"} {
		if !tt.HasText(want) {
			t.Errorf("LFS dialog missing %q; texts=%q", want, tt.Texts())
		}
	}
	// Track a pattern.
	a.lfsTrackPattern.Set("*.psd")
	tt.Frame()
	click(t, tt, "Track LFS pattern")
	waitIdle(t, tt, a)
	// Lock a file, then force-unlock the listed lock (confirm).
	a.lfsLockPath.Set("data.bin")
	tt.Frame()
	click(t, tt, "Lock LFS file")
	waitIdle(t, tt, a)
	click(t, tt, "Force unlock LFS file data.bin")
	tt.Frame()
	if !tt.HasText("Force-unlock 'data.bin'?") {
		t.Fatalf("force-unlock confirm missing; texts=%q", tt.Texts())
	}
	click(t, tt, "Force Unlock")
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("LFS op error: %s", a.errMsg.Peek())
	}
	logged, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"track *.psd", "lock data.bin",
		"unlock --force data.bin"} {
		if !strings.Contains(string(logged), want) {
			t.Errorf("argv log %q lacks %q", logged, want)
		}
	}
	// Pointer vs content: working tree holds the pointer, so the
	// real pane says so honestly.
	a.openLFSContent("data.bin")
	tt.Frame()
	if !a.lfsContentOpen.Peek() ||
		!strings.Contains(a.lfsPointerText.Peek(), "oid sha256:") ||
		!strings.Contains(a.lfsContentNote.Peek(), "not downloaded") {
		t.Fatalf("content dialog: open=%v pointer=%q note=%q",
			a.lfsContentOpen.Peek(), a.lfsPointerText.Peek(),
			a.lfsContentNote.Peek())
	}
	if !tt.HasText("Pointer (what git stores)") {
		t.Errorf("content panes missing; texts=%q", tt.Texts())
	}
}
