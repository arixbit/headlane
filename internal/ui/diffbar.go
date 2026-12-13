package mainpage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// The shared diff viewer options — IntelliJ's diff toolbar,
// applied to every diff surface (commit/compare inspector,
// Commit-panel local diff, file-history diff) so the whole class
// behaves one way: side-by-side/unified, intra-line highlight
// granularity (MyGo editor Inline), whitespace mode (git -w/-b
// semantics via git.NormalizeDiffPair), soft wrap, unchanged
// context collapse/expand, next/previous change (F7/Shift+F7).
// Options persist in settings, as IntelliJ remembers them.
//
// Safety rules that come with the options:
//   - A whitespace-ignored diff is display-only. Partial staging
//     (hunk/line stage, unstage, discard) is disabled while it
//     shows, because its line numbers do not describe the file.
//   - The working-tree side is editable only in the unstaged
//     diff with whitespace shown; saving refuses when the file
//     changed on disk since the diff loaded, and an unsaved edit
//     is never clobbered by the watcher or an operation refresh.
//   - Image diffs (PNG/JPEG/GIF, what MyGo decodes) show
//     side-by-side, swipe or onion with dimensions and sizes;
//     other binaries keep the honest placeholder.

type diffSurface int

const (
	surfMain diffSurface = iota
	surfWorking
	surfHistory
)

type imageDiff struct {
	oldBmp, newBmp   *ui.Bitmap
	oldInfo, newInfo git.ImageInfo
	hasOld, hasNew   bool
}

type diffContent struct {
	old, new, path string
	image          *imageDiff
}

func (a *App) diffState(surface diffSurface) *editor.DiffState {
	switch surface {
	case surfWorking:
		return a.wdEditor
	case surfHistory:
		return a.fhEditor
	default:
		return a.diff
	}
}

func (a *App) contentOf(surface diffSurface) *diffContent {
	switch surface {
	case surfWorking:
		return &a.wdContent
	case surfHistory:
		return &a.fhContent
	default:
		return &a.mainContent
	}
}

func (a *App) wsMode() git.WhitespaceMode {
	switch a.diffWS.Peek() {
	case "IgnoreAll":
		return git.WhitespaceIgnoreAll
	case "IgnoreBlank":
		return git.WhitespaceIgnoreBlank
	default:
		return git.WhitespaceNone
	}
}

// applyDiffOptions pushes the option signals into all three
// DiffStates and re-renders cached contents (whitespace mode
// changes the buffers). persist=false during settings load.
func (a *App) applyDiffOptions(persist bool) {
	layout := editor.DiffUnified
	if a.diffSplit.Peek() {
		layout = editor.DiffSplit
	}
	inline := editor.DiffInlineWord
	switch a.diffInline.Peek() {
	case "Char":
		inline = editor.DiffInlineChar
	case "None":
		inline = editor.DiffInlineNone
	}
	for _, state := range []*editor.DiffState{a.diff, a.wdEditor, a.fhEditor} {
		if state == nil {
			continue
		}
		state.Layout = layout
		state.Inline = inline
		state.Wrap = a.diffWrap.Peek()
		state.ExpandUnchanged = a.diffExpand.Peek()
		state.ContextLines = 3
		state.Connectors = a.diffSplit.Peek()
		state.Refresh()
	}
	a.refreshEditable()
	for _, surface := range []diffSurface{surfMain, surfWorking, surfHistory} {
		c := a.contentOf(surface)
		if c.path != "" || c.old != "" || c.new != "" {
			a.renderDiffContent(surface)
		}
	}
	a.diffRev.Set(a.diffRev.Peek() + 1)
	if persist {
		a.settings.DiffSplit = a.diffSplit.Peek()
		a.settings.DiffInline = strings.ToLower(a.diffInline.Peek())
		switch a.wsMode() {
		case git.WhitespaceIgnoreAll:
			a.settings.DiffWhitespace = "ignore-all"
		case git.WhitespaceIgnoreBlank:
			a.settings.DiffWhitespace = "ignore-blank"
		default:
			a.settings.DiffWhitespace = ""
		}
		a.settings.DiffWrap = a.diffWrap.Peek()
		a.settings.DiffWrapSet = true
		a.settings.DiffExpandAll = a.diffExpand.Peek()
		a.saveSettings()
	}
}

// wdEditableNow: the local side may be edited only where it is
// the working tree itself, shown truthfully.
func (a *App) wdEditableNow() bool {
	if a.repo != nil && a.wdSelected.Peek() != "" {
		// A symlink's diff side is its target text; editing it
		// here would replace the link with a regular file.
		full := filepath.Join(a.repo.Root, filepath.FromSlash(a.wdSelected.Peek()))
		if info, err := os.Lstat(full); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return a.wdSelected.Peek() != "" &&
		git.WorkingKind(a.wdKind.Peek()) == git.WorkingUnstaged &&
		a.wsMode() == git.WhitespaceNone &&
		!a.wdCurrent.Binary && !a.wdCurrent.TooLarge &&
		!a.wdCurrent.LFSPointer &&
		a.wdContent.image == nil
}

func (a *App) refreshEditable() {
	if a.wdEditor != nil {
		a.wdEditor.Editable = a.wdEditableNow()
		// Hunk Revert/Keep act on the editable buffer (unsaved
		// until Save), IntelliJ's apply-chunk in local form.
		a.wdEditor.HunkActions = a.wdEditor.Editable
	}
}

// setDiffContent caches raw sides and renders them under the
// current options. It reports image/binary so callers can label
// the detail line; placeholder text is rendered here.
func (a *App) setDiffContent(surface diffSurface, path, oldText, newText string) (isImage, isBinary bool) {
	c := a.contentOf(surface)
	*c = diffContent{old: oldText, new: newText, path: path}
	return a.renderDiffContent(surface)
}

func (a *App) renderDiffContent(surface diffSurface) (isImage, isBinary bool) {
	c := a.contentOf(surface)
	state := a.diffState(surface)
	c.image = nil
	oldInfo, oldIsImg := git.DetectImage([]byte(c.old))
	newInfo, newIsImg := git.DetectImage([]byte(c.new))
	if (oldIsImg || newIsImg) && (c.old == "" || oldIsImg) && (c.new == "" || newIsImg) {
		img := &imageDiff{oldInfo: oldInfo, newInfo: newInfo, hasOld: oldIsImg, hasNew: newIsImg}
		if oldIsImg {
			img.oldBmp, _ = ui.DecodeBitmap([]byte(c.old))
		}
		if newIsImg {
			img.newBmp, _ = ui.DecodeBitmap([]byte(c.new))
		}
		if (oldIsImg && img.oldBmp == nil) || (newIsImg && img.newBmp == nil) {
			// Detected but undecodable: honest placeholder.
			state.Old.Reset("")
			state.New.Reset("Image file — could not decode for display.\n")
			return false, true
		}
		c.image = img
		state.Old.Reset("")
		state.New.Reset("")
		a.diffRev.Set(a.diffRev.Peek() + 1)
		return true, false
	}
	if !utf8.ValidString(c.old) || !utf8.ValidString(c.new) ||
		strings.ContainsRune(c.old, 0) || strings.ContainsRune(c.new, 0) {
		state.Old.Reset("")
		note := "Binary file — no text diff.\n"
		if git.IsImagePath(c.path) {
			note = "Image file in a format Headlane cannot decode " +
				"(PNG/JPEG/GIF only) — no image diff.\n"
		}
		state.New.Reset(note)
		return false, true
	}
	oldShown, newShown := git.NormalizeDiffPair(c.old, c.new, a.wsMode())
	// Never clobber an unsaved working-tree edit by re-rendering.
	if surface == surfWorking && state.New.Modified() && a.wdEditableNow() {
		return false, false
	}
	state.Old.Reset(oldShown)
	state.New.Reset(newShown)
	if lang := editor.LanguageForText(c.path, c.new); lang != nil {
		state.Old.SetLanguage(lang)
		state.New.SetLanguage(lang)
	}
	if surface == surfWorking {
		a.refreshEditable()
	}
	return false, false
}

// gotoChange steps to the next/previous change chunk, wrapping
// at the ends as IntelliJ does.
func (a *App) gotoChange(surface diffSurface, dir int) {
	state := a.diffState(surface)
	hunks := state.Hunks()
	if len(hunks) == 0 {
		return
	}
	cur, inside := state.CurrentHunk()
	next := cur + dir
	if !inside {
		if dir > 0 {
			next = cur + 1
		} else {
			next = cur
		}
	}
	if next >= len(hunks) {
		next = 0
	}
	if next < 0 {
		next = len(hunks) - 1
	}
	state.GoToHunk(next)
	state.Focus()
	a.diffRev.Set(a.diffRev.Peek() + 1)
}

// activeDiffSurface is where F7 acts: the working diff when
// open, else file history when showing, else the inspector.
func (a *App) activeDiffSurface() diffSurface {
	if a.wdSelected.Peek() != "" {
		return surfWorking
	}
	if a.fvPath.Peek() != "" && a.fvMode.Peek() == fvHistory {
		return surfHistory
	}
	return surfMain
}

// saveWorkingEdit writes the edited working-tree side back,
// refusing when the file changed on disk since load (the watcher
// would have refreshed a clean buffer; a dirty one was kept, so
// disk may have moved under it).
func (a *App) saveWorkingEdit() {
	if !a.wdEditableNow() || a.repo == nil {
		if a.wdEditor.New.Modified() {
			if a.wdCurrent.LFSPointer {
				a.errMsg.Set("This file is a Git LFS pointer — its real " +
					"content is not downloaded, so the pointer text is not " +
					"editable. Pull it from Git > Git LFS… first.")
			} else {
				a.errMsg.Set("This side is not editable now (whitespace ignored, staged side, or symlink) — " +
					"show whitespace on the unstaged diff to save your edit.")
			}
		}
		return
	}
	path := a.wdSelected.Peek()
	full := filepath.Join(a.repo.Root, filepath.FromSlash(path))
	disk, err := os.ReadFile(full)
	if err != nil && !os.IsNotExist(err) {
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	if string(disk) != a.wdContent.new {
		a.errMsg.Set(path + " changed on disk since this diff loaded — " +
			"your edit is kept in the diff; copy it out, refresh, and reapply.")
		return
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(full); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), ".headlane-*.tmp")
	if err != nil {
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(a.wdEditor.New.String()); err != nil {
		tmp.Close()
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	if err := os.Rename(tmpName, full); err != nil {
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	a.wdEditor.New.MarkSaved()
	a.wdContent.new = a.wdEditor.New.String()
	// Local History: the saved content is a snapshot (lastgaps.go).
	a.snapshotLocalHistory(path, "edit", false)
	a.opStatus.Set("Saved " + path)
	a.refreshStatus()
}

// diffOptionsBar is the shared toolbar row above a diff.
func (a *App) diffOptionsBar(surface diffSurface) {
	key := fmt.Sprintf("diffbar-%d-", surface)
	ui.Row().Style(s.Width(s.Fill), s.Padding(2, 8), s.Gap(4), s.Align(s.Center), barWrap,
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Button(func() string {
			if a.diffSplit.Get() {
				return "Side-by-side"
			}
			return "Unified"
		}).Key(key+"layout").Label("Toggle side-by-side diff").Style(shrinky, s.Padding(0, 6)).
			OnClick(func() {
				a.diffSplit.Set(!a.diffSplit.Peek())
				a.applyDiffOptions(true)
			})
		ui.Select(a.diffInline, []string{"Word", "Char", "None"}).
			Label("Intra-line highlight").Style(s.Basis(110), s.Shrink(1), s.MinWidth(72))
		ui.Select(a.diffWS, []string{"Show", "IgnoreAll", "IgnoreBlank"}).
			Label("Whitespace mode").Style(s.Basis(110), s.Shrink(1), s.MinWidth(72))
		ui.Checkbox(a.diffWrap, "Wrap").Label("Soft wrap").Style(s.Shrink(0))
		ui.Checkbox(a.diffExpand, "All context").Label("Expand unchanged regions").Style(s.Shrink(0))
		ui.Box().Style(s.Grow(1), s.Basis(0), shrinky)
		ui.Text(func() string {
			_ = a.diffRev.Get()
			state := a.diffState(surface)
			hunks := state.Hunks()
			if len(hunks) == 0 {
				return "no changes"
			}
			cur, _ := state.CurrentHunk()
			return fmt.Sprintf("change %d of %d", cur+1, len(hunks))
		}).Style(s.FontSize(11), muted, oneLine, shrinky)
		ui.Button(a.L("↑ Change")).Key(key+"prev").Label("Previous change (Shift+F7)").Style(shrinky, s.Padding(0, 6)).
			OnClick(func() { a.gotoChange(surface, -1) })
		ui.Button(a.L("↓ Change")).Key(key+"next").Label("Next change (F7)").Style(shrinky, s.Padding(0, 6)).
			OnClick(func() { a.gotoChange(surface, 1) })
		ui.Button(a.L("External")).Key(key+"external").
			Label("Open in external diff tool").Style(shrinky, s.Padding(0, 6)).
			OnClick(func() { a.openExternalDiff(surface) })
		if surface == surfWorking {
			ui.Show(func() bool {
				_ = a.wdEditor.Hunks() // reactive: edits move hunks
				return a.wdEditor.New.Modified()
			}, func() {
				ui.PrimaryButton(a.L("Save")).Key(key + "save").
					Label("Save edited working tree file").
					OnClick(a.saveWorkingEdit)
			})
		}
	})
	// Option edits apply immediately (Select/Checkbox write the
	// signals). One watch, registered by the main surface which
	// is always built; applyDiffOptions covers all surfaces.
	if surface != surfMain {
		if surface == surfWorking {
			ui.Show(func() bool { return a.diffWS.Get() != "Show" }, func() {
				ui.Text("Whitespace ignored — display only; partial staging is disabled "+
					"until whitespace is shown.").Style(s.FontSize(11),
					s.TextColor(s.Palette.Accent), s.Padding(2, 8))
			})
		}
		return
	}
	ui.Watch(func() string {
		return a.diffInline.Get() + "\x00" + a.diffWS.Get() + "\x00" +
			fmt.Sprint(a.diffWrap.Get(), a.diffExpand.Get())
	}, func(_, prev string) {
		if prev != "" {
			a.applyDiffOptions(true)
		}
	})
}

// diffBody renders the diff or, for images, the image diff.
func (a *App) diffBody(surface diffSurface, label string) {
	ui.Show(func() bool {
		_ = a.diffRev.Get()
		return a.contentOf(surface).image != nil
	}, func() { a.imageDiffPanel(surface) })
	ui.Show(func() bool {
		_ = a.diffRev.Get()
		return a.contentOf(surface).image == nil
	}, func() {
		// DiffView builds its structure (unified: new editor only;
		// split: both editors + bridge + divider) at mount from
		// state.Layout, and Refresh() does not rebuild it. Remount
		// on layout toggle or the old side stays unmounted — a
		// blank left pane (Mac check 2026-12-13).
		ui.DynamicOn(a.diffSplit.Get, func(split bool) {
			// The remount fires on the signal write, before
			// applyDiffOptions updates Layout; set it here so
			// DiffView mounts the structure being switched to.
			state := a.diffState(surface)
			if split {
				state.Layout = editor.DiffSplit
			} else {
				state.Layout = editor.DiffUnified
			}
			state.Connectors = split
			editor.DiffView(state).Label(label).
				Style(s.Grow(1), s.Width(s.Fill))
		})
	})
}

func imageLabel(side string, info git.ImageInfo, has bool) string {
	if !has {
		return side + ": (none)"
	}
	return fmt.Sprintf("%s: %s %d×%d, %d bytes", side, info.Format, info.Width, info.Height, info.Bytes)
}

func (a *App) imageDiffPanel(surface diffSurface) {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Padding(8), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), barWrap).Children(func() {
			ui.Select(a.diffImgMode, []string{"Side by side", "Swipe", "Onion"}).
				Label("Image diff mode").Style(s.Basis(130), s.Shrink(1), s.MinWidth(84))
			ui.Show(func() bool { return a.diffImgMode.Get() != "Side by side" }, func() {
				ui.Slider(a.diffBlend, 0, 100).Label("Image blend").
					Style(s.Basis(160), s.Shrink(1), s.MinWidth(80))
			})
			ui.Text(func() string {
				_ = a.diffRev.Get()
				img := a.contentOf(surface).image
				if img == nil {
					return ""
				}
				return imageLabel("Old", img.oldInfo, img.hasOld) + "  ·  " +
					imageLabel("New", img.newInfo, img.hasNew)
			}).Style(s.FontSize(11), muted, oneLine, shrinky)
		})
		ui.Show(func() bool { return a.diffImgMode.Get() == "Side by side" }, func() {
			ui.Row().Style(s.Grow(1), s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
				a.imageSide(surface, true)
				a.imageSide(surface, false)
			})
		})
		ui.Show(func() bool { return a.diffImgMode.Get() != "Side by side" }, func() {
			ui.ZStack().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
				a.imageSide(surface, true)
				// New over old: onion fades it, swipe clips it.
				ui.Box().Style(s.Position(s.Absolute),
					func() s.Attr {
						blend := a.diffBlend.Get()
						if a.diffImgMode.Get() == "Onion" {
							return s.Opacity(float32(blend / 100))
						}
						return s.ClipInset(s.Inset{Right: float32(100 - blend), Percent: true})
					}()).Children(func() {
					a.imageSide(surface, false)
				})
			})
		})
	})
}

func (a *App) imageSide(surface diffSurface, old bool) {
	img := a.contentOf(surface).image
	if img == nil {
		return
	}
	bmp := img.newBmp
	if old {
		bmp = img.oldBmp
	}
	if bmp == nil {
		ui.Text(a.lt("(no image on this side)")).Style(s.FontSize(12), muted)
		return
	}
	ui.Image(bmp).Style(s.MaxWidth(560), s.MaxHeight(420))
}
