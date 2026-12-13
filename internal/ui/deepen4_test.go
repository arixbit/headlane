package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo/ui"
)

func TestChunkApplyAndAppendDialog(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	// HEAD commit added "func Log() {}" to internal/git/git.go.
	// Revert the working copy to the parent content, then apply.
	writeFile(t, dir, "internal/git/git.go", "package git\n")
	a.openChunkDialog("HEAD", "internal/git/git.go")
	tt.Frame()
	d := a.d4s()
	if !d.chunkOpen.Peek() || len(d.chunkHunks.Peek()) == 0 {
		t.Fatalf("chunk dialog: open=%v hunks=%d note=%q",
			d.chunkOpen.Peek(), len(d.chunkHunks.Peek()), d.chunkNote.Peek())
	}
	a.doApplyChunk(0, git.ChunkApply)
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("apply chunk: %s", a.errMsg.Peek())
	}
	got, _ := os.ReadFile(filepath.Join(dir, "internal/git/git.go"))
	if !strings.Contains(string(got), "func Log()") {
		t.Errorf("chunk not applied: %q", got)
	}
}

func TestStagedEditDialog(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	runGit(t, dir, "add", "README.md")
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openStagedEdit("README.md")
	tt.Frame()
	d := a.d4s()
	if !d.stagedOpen.Peek() {
		t.Fatalf("staged dialog missing: %s", a.errMsg.Peek())
	}
	d.stagedText.Set("# staged edit\n")
	a.doSaveStaged()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("save staged: %s", a.errMsg.Peek())
	}
	work, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if strings.Contains(string(work), "staged edit") {
		t.Errorf("working tree must be untouched: %q", work)
	}
}

func TestProtectedBlockMode(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	_ = ui.NewTester(a.View, 1642, 1015)
	a.settings.ProtectedBranches = []string{"main"}
	if a.protectedBlocked("main") {
		t.Fatal("warn mode must not block")
	}
	a.d4s().settings.ProtectedMode = config.ProtectedBlock
	if !a.protectedBlocked("main") || a.protectedBlocked("feature") {
		t.Fatal("block mode should block protected only")
	}
	a.deleteName = "main"
	a.doDelete()
	if !strings.Contains(a.errMsg.Peek(), "Block") {
		t.Errorf("delete should be refused with reason: %q", a.errMsg.Peek())
	}
}

func TestDeepen4SettingsRoundTrip(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	_ = ui.NewTester(a.View, 1642, 1015)
	d := a.d4s()
	d.protectedMode.Set(string(config.ProtectedBlock))
	d.mergeCmd.Set("code --merge {local} {remote} {base} {merged}")
	d.toolRules.Set("*.png | open {local} {remote} |")
	d.blameHash.Set(false)
	d.indexOptIn.Set(true)
	a.collectDeepen4()
	if !a.saveSettings() {
		t.Fatalf("save: %s", a.errMsg.Peek())
	}
	b := NewApp("")
	b.loadSettings()
	bd := b.d4s()
	if bd.settings.ProtectedMode != config.ProtectedBlock ||
		bd.settings.ExternalMergeCommand == "" ||
		len(bd.settings.ToolRules) != 1 ||
		bd.settings.BlameShowHash || !bd.settings.LogIndexOptIn {
		t.Errorf("deepen4 settings did not round-trip: %+v", bd.settings)
	}
	if rule, ok := b.toolRuleFor("img/logo.png"); !ok || rule.DiffCommand == "" {
		t.Errorf("tool rule match failed: %+v %v", rule, ok)
	}
}

func TestIncomingDialogNoUpstream(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openIncoming()
	tt.Frame()
	// checkIncoming runs in a goroutine; wait for the note.
	for i := 0; i < 200; i++ {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
		if strings.Contains(a.d4s().incomingNote.Peek(), "upstream") {
			return
		}
	}
	t.Errorf("incoming note = %q", a.d4s().incomingNote.Peek())
}

func TestBlameColumnToggles(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	_ = ui.NewTester(a.View, 1642, 1015)
	line := git.BlameLine{Line: 1, Hash: "abcdef1234567", Author: "alice"}
	full := a.annotationLabel(line)
	if !strings.Contains(full, "alice") || !strings.Contains(full, "abcdef1") {
		t.Errorf("full label = %q", full)
	}
	a.d4s().blameAuthor.Set(false)
	a.d4s().blameDate.Set(false)
	if got := a.annotationLabel(line); got != "abcdef1" {
		t.Errorf("hash-only label = %q", got)
	}
}
