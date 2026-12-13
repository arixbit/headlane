package mainpage

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestDiffOptionsSplitAndWhitespaceGuard(t *testing.T) {
	a := NewApp(makeChangesRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("a.txt")
	tt.Frame()
	if !tt.HasText("Unified") {
		t.Fatalf("diff options bar missing; texts=%q", tt.Texts())
	}
	// Side-by-side toggle applies to all three surfaces.
	a.diffSplit.Set(true)
	a.applyDiffOptions(false)
	for name, state := range map[string]*editor.DiffState{
		"main": a.diff, "working": a.wdEditor, "history": a.fhEditor,
	} {
		if state.Layout != editor.DiffSplit {
			t.Errorf("%s layout = %v, want split", name, state.Layout)
		}
		if state.Inline != editor.DiffInlineWord {
			t.Errorf("%s inline = %v, want word", name, state.Inline)
		}
	}
	a.diffInline.Set("Char")
	a.applyDiffOptions(false)
	if a.wdEditor.Inline != editor.DiffInlineChar {
		t.Errorf("inline = %v, want char", a.wdEditor.Inline)
	}
	// Whitespace-ignored diff: partial staging refuses.
	a.diffWS.Set("IgnoreAll")
	a.applyDiffOptions(false)
	tt.Frame()
	if !tt.HasText("partial staging is disabled") {
		t.Errorf("whitespace guard note missing; texts=%q", tt.Texts())
	}
	if a.wdEditor.Editable {
		t.Error("working side editable under whitespace-ignored diff")
	}
	a.stageHunk(a.wdHunks.Peek()[0])
	if !strings.Contains(a.errMsg.Peek(), "Partial staging is disabled") {
		t.Errorf("stageHunk under -w: errMsg=%q", a.errMsg.Peek())
	}
	a.diffWS.Set("Show")
	a.applyDiffOptions(false)
	if !a.wdEditor.Editable {
		t.Error("unstaged working side should be editable with whitespace shown")
	}
}

func TestDiffChangeNavigation(t *testing.T) {
	a := NewApp(makeChangesRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("a.txt")
	tt.Frame()
	if got := len(a.wdEditor.Hunks()); got != 2 {
		t.Fatalf("hunks = %d, want 2", got)
	}
	a.gotoChange(surfWorking, 1)
	tt.Frame()
	cur, _ := a.wdEditor.CurrentHunk()
	if cur != 0 && cur != 1 {
		t.Errorf("current hunk after next = %d", cur)
	}
	a.gotoChange(surfWorking, -1)
	tt.Frame()
}

func TestEditableWorkingSideSave(t *testing.T) {
	dir := makeChangesRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("a.txt")
	tt.Frame()
	if !a.wdEditor.Editable {
		t.Fatal("working side not editable")
	}
	edited := strings.Replace(a.wdEditor.New.String(), "changed 2", "edited in diff", 1)
	a.wdEditor.New.Set(edited)
	if !a.wdEditor.New.Modified() {
		t.Fatal("buffer not modified after Set")
	}
	tt.Frame()
	if !tt.HasText("Save") {
		t.Errorf("Save button missing for unsaved edit; texts=%q", tt.Texts())
	}
	// Watcher refresh must not clobber the unsaved edit.
	a.refreshWorkingDiff()
	if !strings.Contains(a.wdEditor.New.String(), "edited in diff") {
		t.Fatal("refresh clobbered unsaved edit")
	}
	a.saveWorkingEdit()
	tt.Frame()
	data, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "edited in diff") {
		t.Errorf("saved file missing edit: %q", data)
	}
	if a.wdEditor.New.Modified() {
		t.Error("still modified after save")
	}
}

func TestImageDiffWorkingTree(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	makePNG := func(c color.RGBA) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 4, 3))
		for y := 0; y < 3; y++ {
			for x := 0; x < 4; x++ {
				img.Set(x, y, c)
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), makePNG(color.RGBA{R: 255, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "add pic")
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), makePNG(color.RGBA{G: 255, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("pic.png")
	tt.Frame()
	if a.wdContent.image == nil {
		t.Fatal("image diff not detected")
	}
	if !tt.HasText("Side by side") || !tt.HasText("4×3") {
		t.Errorf("image diff labels missing; texts=%q", tt.Texts())
	}
	a.diffImgMode.Set("Onion")
	tt.Frame()
	a.diffImgMode.Set("Swipe")
	tt.Frame()
}

// Regression (Mac check 2026-12-13): switching the working diff to
// side-by-side left the old pane blank. DiffView decides its
// structure at mount, so a layout toggle must remount it.
func TestDiffSplitToggleRemountsOldSide(t *testing.T) {
	a := NewApp(makeChangesRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openWorkingDiff("a.txt")
	tt.Frame()
	if _, ok := tt.Find("New text"); !ok {
		t.Fatalf("unified diff new side missing; texts=%q", tt.Texts())
	}
	a.diffSplit.Set(true)
	a.applyDiffOptions(false)
	tt.Frame()
	oldRect, ok := tt.Find("Old text")
	if !ok || oldRect.W < 100 {
		t.Errorf("split diff old side blank: rect=%+v ok=%v; texts=%q", oldRect, ok, tt.Texts())
	}
	newRect, ok := tt.Find("New text")
	if !ok || newRect.W < 100 {
		t.Errorf("split diff new side missing: rect=%+v ok=%v", newRect, ok)
	}
	a.diffSplit.Set(false)
	a.applyDiffOptions(false)
	tt.Frame()
	if _, ok := tt.Find("New text"); !ok {
		t.Errorf("back to unified: new side missing; texts=%q", tt.Texts())
	}
}
