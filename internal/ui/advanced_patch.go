package mainpage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Create Patch… / Apply Patch…, IntelliJ shape: a patch is made
// from the selected commit(s) or from working-tree changes,
// previewed, then copied or saved; applying takes a file, the
// clipboard, or pasted text, checks what it touches and whether
// it applies, and only then applies — plain (atomic refusal,
// tree left clean), three-way (conflicts land in the merge tool),
// optionally staged. Nothing is applied silently: a check that
// failed needs the three-way box and an "Apply Anyway" label.

// nativePickFile / nativeSaveFile are the system file pickers
// with a patch filter. They block, so callers run them off the UI
// thread and post the result back (like browseInto).
func nativePickFile(title string) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: title,
		Filters: []mygo.FileFilter{
			{Name: "Patch files", Extensions: []string{"patch", "diff"}},
			{Name: "All files", Extensions: []string{"*"}},
		},
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

func nativeSaveFile(title, defaultName string) (string, error) {
	return mygo.Dialog.Save(mygo.SaveDialogOptions{
		Title:       title,
		DefaultPath: defaultName,
		Filters: []mygo.FileFilter{
			{Name: "Patch files", Extensions: []string{"patch", "diff"}},
		},
		CreateDirectories: true,
	})
}

// pickPatchFile runs the file picker and hands the chosen path to
// apply on the UI thread. Headless it runs inline.
func (a *App) pickPatchFile(title string, apply func(path string)) {
	pick := func() {
		path, err := a.pickFile(title)
		done := func() {
			if err != nil {
				a.errMsg.Set("File picker: " + err.Error())
			} else if path != "" {
				apply(path)
			}
		}
		if a.post != nil {
			a.post(done)
		} else {
			done()
		}
	}
	if a.post != nil {
		go pick()
	} else {
		pick()
	}
}

// --- Create Patch

// openCreatePatchFromLog is the Git menu / Log menu entry: the
// given commits (newest first) are the commit source; working
// changes remain switchable in the dialog.
func (a *App) openCreatePatchFromCommits(commits []git.Commit) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.patchCommits = commits
	a.patchPaths = nil
	a.patchSource.Set("commit")
	a.generatePatch()
	a.patchCreateOpen.Set(true)
}

// openCreatePatchFromChanges is the Changes menu entry: the given
// paths are the working-changes source.
func (a *App) openCreatePatchFromChanges(targets []git.Change) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.patchCommits = a.logSelectionCommits()
	a.patchPaths = nil
	for _, c := range targets {
		a.patchPaths = append(a.patchPaths, c.Path)
	}
	a.patchSource.Set("working")
	a.generatePatch()
	a.patchCreateOpen.Set(true)
}

// openCreatePatch is the Git menu entry: the Log selection is the
// commit source when there is one.
func (a *App) openCreatePatch() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	commits := a.logSelectionCommits()
	a.patchCommits = commits
	a.patchPaths = nil
	if len(commits) > 0 {
		a.patchSource.Set("commit")
	} else {
		a.patchSource.Set("working")
	}
	a.generatePatch()
	a.patchCreateOpen.Set(true)
}

// logSelectionCommits is the Log multi-selection (newest first,
// stash rows excluded), else the selected commit.
func (a *App) logSelectionCommits() []git.Commit {
	var commits []git.Commit
	if a.selectedMany.PeekLen() > 1 {
		for _, c := range a.sorted() {
			if a.selectedMany.PeekHas(c.Hash) && c.StashRef == "" {
				commits = append(commits, c)
			}
		}
	}
	if len(commits) == 0 {
		if c := a.current(); c.Hash != "" && c.StashRef == "" {
			commits = []git.Commit{c}
		}
	}
	return commits
}

// patchSpec is the CreatePatch operand for the commit source and
// the honest note about what the range covers. Targets are newest
// first (Log order); a multi-selection becomes oldest^..newest so
// the oldest selected commit is included — and every commit
// between, selected or not, which the note says.
func (a *App) patchSpec() (string, string) {
	commits := a.patchCommits
	switch {
	case len(commits) == 0:
		return "", "No commit selected in the Log."
	case len(commits) == 1:
		c := commits[0]
		return c.Hash, fmt.Sprintf("Commit %s '%s' (format-patch, email headers included).",
			c.Short, c.Subject)
	default:
		newest, oldest := commits[0], commits[len(commits)-1]
		if len(oldest.Parents) == 0 {
			return oldest.Hash + ".." + newest.Hash,
				fmt.Sprintf("%d commits selected, but the oldest is the root "+
					"commit and a range cannot include it; the patch covers "+
					"the commits after %s up to %s.", len(commits),
					oldest.Short, newest.Short)
		}
		return oldest.Hash + "^.." + newest.Hash,
			fmt.Sprintf("Range %s^..%s: every commit from %s to %s, "+
				"including any between them that were not selected.",
				oldest.Short, newest.Short, oldest.Short, newest.Short)
	}
}

// generatePatch renders the chosen source into patchText (the full
// patch; the dialog preview truncates for display only). A
// failure clears the patch and puts git's error in the note —
// Copy/Save stay disabled rather than saving an empty file.
func (a *App) generatePatch() {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	var patch, note string
	var err error
	if a.patchSource.Peek() == "working" {
		patch, err = a.repo.WorkingPatch(ctx, a.patchPaths)
		if len(a.patchPaths) == 0 {
			note = "All working-tree changes (staged, unstaged and untracked)."
		} else {
			note = fmt.Sprintf("Working-tree changes in %d selected file(s): %s.",
				len(a.patchPaths), strings.Join(a.patchPaths, ", "))
		}
	} else {
		var spec string
		spec, note = a.patchSpec()
		if spec == "" {
			a.patchText.Set("")
			a.patchNote.Set(note)
			return
		}
		patch, err = a.repo.CreatePatch(ctx, spec)
	}
	if err != nil {
		a.patchText.Set("")
		a.patchNote.Set(err.Error())
		return
	}
	a.patchText.Set(patch)
	a.patchNote.Set(note)
}

func (a *App) copyPatch() {
	patch := a.patchText.Peek()
	if patch == "" {
		return
	}
	if a.writeClipboard == nil {
		a.errMsg.Set("Clipboard unavailable; use Save to File… instead.")
		return
	}
	a.writeClipboard(patch, func(err error) {
		if err != nil {
			a.errMsg.Set("Copy failed (" + err.Error() + ")")
			return
		}
		a.opStatus.Set(fmt.Sprintf("Copied patch (%d bytes) to the clipboard",
			len(patch)))
		a.patchNote.Set("Copied to the clipboard.")
	})
}

// savePatchToFile writes the full patch to the picker's choice.
// Overwrite happens only where the native save dialog itself
// confirmed it.
func (a *App) savePatchToFile() {
	patch := a.patchText.Peek()
	if patch == "" {
		return
	}
	name := "headlane.patch"
	if a.patchSource.Peek() == "commit" && len(a.patchCommits) > 0 {
		name = a.patchCommits[0].Short + ".patch"
	}
	save := func() {
		path, err := a.saveFile("Save Patch", name)
		done := func() {
			switch {
			case err != nil:
				a.errMsg.Set("Save dialog: " + err.Error())
			case path == "":
				// Cancelled; nothing written, nothing claimed.
			default:
				if err := os.WriteFile(path, []byte(patch), 0o644); err != nil {
					a.errMsg.Set("Saving patch: " + err.Error())
					return
				}
				a.opStatus.Set("Saved patch to " + path)
				a.patchNote.Set("Saved to " + path + ".")
			}
		}
		if a.post != nil {
			a.post(done)
		} else {
			done()
		}
	}
	if a.post != nil {
		go save()
	} else {
		save()
	}
}

// --- Apply Patch

func (a *App) openApplyPatch() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.patchApplyText.Set("")
	a.clearPatchCheck()
	a.patchThreeWay.Set(false)
	a.patchStage.Set(false)
	a.patchApplyOpen.Set(true)
}

func (a *App) clearPatchCheck() {
	a.patchChecked.Set(false)
	a.patchApplies.Set(false)
	a.patchCheckFiles.Set(nil)
	a.patchCheckNote.Set("")
}

// setApplyPatchText loads patch text from a source and clears any
// stale check — the check must describe the text being applied.
func (a *App) setApplyPatchText(text, source string) {
	a.patchApplyText.Set(text)
	a.clearPatchCheck()
	a.patchCheckNote.Set(source)
}

func (a *App) applyPatchFromFile() {
	a.pickPatchFile("Apply Patch from File", func(path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			a.patchCheckNote.Set("Reading " + path + ": " + err.Error())
			return
		}
		if len(data) > 32<<20 {
			a.patchCheckNote.Set(fmt.Sprintf(
				"%s is %d bytes; refusing a patch over 32 MiB.", path, len(data)))
			return
		}
		a.setApplyPatchText(string(data),
			"Loaded "+filepath.Base(path)+" — Check Patch previews it.")
	})
}

func (a *App) applyPatchFromClipboard() {
	if a.readClipboard == nil {
		a.patchCheckNote.Set("Clipboard unavailable; paste the patch below.")
		return
	}
	text := a.readClipboard()
	if strings.TrimSpace(text) == "" {
		a.patchCheckNote.Set("The clipboard holds no text.")
		return
	}
	a.setApplyPatchText(text, "Loaded from the clipboard — Check Patch previews it.")
}

// checkApplyPatch is the preview: files touched, applies or not,
// git's complaint verbatim. Read-only; nothing is touched.
func (a *App) checkApplyPatch() {
	if a.repo == nil || strings.TrimSpace(a.patchApplyText.Peek()) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	check, err := a.repo.CheckPatch(ctx, a.patchApplyText.Peek())
	if err != nil {
		a.clearPatchCheck()
		a.patchCheckNote.Set(err.Error())
		return
	}
	a.patchChecked.Set(true)
	a.patchApplies.Set(check.Applies)
	a.patchCheckFiles.Set(check.Files)
	if check.Applies {
		a.patchCheckNote.Set(fmt.Sprintf(
			"Applies cleanly to %d file(s).", len(check.Files)))
	} else {
		a.patchCheckNote.Set("Does not apply cleanly:\n" + check.Detail)
	}
}

// patchApplyState is whether Apply can run, and the button label:
// a failed check blocks a plain apply, but three-way may still
// merge it — labelled as the gamble it is.
func (a *App) patchApplyState() (bool, string) {
	switch {
	case a.busy.Get():
		return false, "Apply Patch"
	case strings.TrimSpace(a.patchApplyText.Get()) == "":
		return false, "Apply Patch"
	case a.opState.Get() != "":
		return false, "Apply Patch"
	case a.patchChecked.Get() && !a.patchApplies.Get() && !a.patchThreeWay.Get():
		return false, "Apply Patch"
	case a.patchChecked.Get() && !a.patchApplies.Get():
		return true, "Apply Anyway (three-way)"
	default:
		return true, "Apply Patch"
	}
}

func (a *App) confirmApplyPatch() {
	if ok, _ := a.patchApplyState(); !ok || a.repo == nil {
		return
	}
	patch := a.patchApplyText.Peek()
	threeWay, stage := a.patchThreeWay.Peek(), a.patchStage.Peek()
	repo := a.repo
	status := "Patch applied"
	if stage {
		status = "Patch applied and staged"
	}
	a.runOp("Applying patch", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			err := repo.ApplyPatch(ctx, patch, threeWay, stage)
			return opResult{status: status, after: func(err error) bool {
				if err == nil {
					a.patchApplyOpen.Set(false)
					return false
				}
				if a.conflictCount() > 0 {
					// A three-way conflict: the banner carries
					// git's error and the merge tool opens on
					// the conflicts, as after a merge.
					a.patchApplyOpen.Set(false)
					a.openConflicts()
				} else {
					a.patchCheckNote.Set(err.Error())
				}
				return false
			}}, err
		})
}

func (a *App) patchDialogs() {
	ui.Dialog(a.patchCreateOpen, func(panel ui.Element) {
		panel.Style(s.Width(680))
		ui.Text(a.lt("Create Patch")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Selected Commit(s)")).Key("patch-src-commit").
				Label("Patch from selected commits").
				Disabled(func() bool { return len(a.patchCommits) == 0 }).
				OnClick(func() {
					a.patchSource.Set("commit")
					a.generatePatch()
				})
			ui.Button(a.L("Working Changes")).Key("patch-src-working").
				Label("Patch from working changes").
				OnClick(func() {
					a.patchSource.Set("working")
					a.generatePatch()
				})
			ui.Text(func() string {
				if a.patchSource.Get() == "working" {
					return "Source: working changes"
				}
				return "Source: selected commit(s)"
			}).Style(s.FontSize(11), muted, oneLine)
		})
		ui.Text(a.patchNote).Style(s.FontSize(11), muted)
		ui.Text(func() string {
			patch := a.patchText.Get()
			const previewLimit = 20000
			if len(patch) > previewLimit {
				return patch[:previewLimit] + fmt.Sprintf(
					"\n… preview truncated; the full patch is %d bytes.",
					len(patch))
			}
			return patch
		}).Style(s.FontSize(11), muted, s.Height(220))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Copy to Clipboard")).Key("patch-copy").
				Label("Copy patch to clipboard").
				Disabled(func() bool { return a.patchText.Get() == "" }).
				OnClick(a.copyPatch)
			ui.Button(a.L("Save to File…")).Key("patch-save").
				Label("Save patch to file").
				Disabled(func() bool { return a.patchText.Get() == "" }).
				OnClick(a.savePatchToFile)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Close")).Key("patch-create-close").
				OnClick(func() { a.patchCreateOpen.Set(false) })
		})
	})
	ui.Dialog(a.patchApplyOpen, func(panel ui.Element) {
		panel.Style(s.Width(680))
		ui.Text(a.lt("Apply Patch")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("From File…")).Key("patch-apply-file").
				Label("Load patch from file").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.applyPatchFromFile)
			ui.Button(a.L("From Clipboard")).Key("patch-apply-clipboard").
				Label("Load patch from clipboard").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.applyPatchFromClipboard)
		})
		ui.TextArea(a.patchApplyText).
			Placeholder("…or paste a patch here").
			Label("Patch text").Style(s.Height(160), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Check Patch")).Key("patch-check").
				Label("Check patch").
				Disabled(func() bool {
					return a.busy.Get() ||
						strings.TrimSpace(a.patchApplyText.Get()) == ""
				}).OnClick(a.checkApplyPatch)
			ui.Text(func() string {
				if !a.patchChecked.Get() {
					return ""
				}
				return "Files: " + strings.Join(a.patchCheckFiles.Get(), ", ")
			}).Style(s.FontSize(11), muted, s.Grow(1))
		})
		ui.Text(a.patchCheckNote).Style(s.FontSize(11), muted)
		ui.Checkbox(a.patchThreeWay,
			"Three-way merge (fall back to merging; conflicts open the merge tool)").
			Label("Three-way merge")
		ui.Checkbox(a.patchStage, "Stage applied changes").
			Label("Stage applied changes")
		ui.Show(func() bool { return a.opState.Get() != "" }, func() {
			ui.Text(func() string {
				return "A " + a.opState.Get() + " is in progress — Continue " +
					"or Abort it before applying a patch."
			}).Style(s.FontSize(11), s.TextColor(s.Palette.Accent))
		})
		ui.Show(func() bool {
			return a.patchChecked.Get() && !a.patchApplies.Get() &&
				!a.patchThreeWay.Get()
		}, func() {
			ui.Text("The check failed, so a plain apply is refused. Check "+
				"Three-way merge to attempt a merge instead.").
				Style(s.FontSize(11), s.TextColor(s.Palette.Accent))
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("patch-apply-cancel").
				OnClick(func() { a.patchApplyOpen.Set(false) })
			ui.PrimaryButton(func() string {
				_, label := a.patchApplyState()
				return label
			}).Key("patch-apply-confirm").
				Disabled(func() bool {
					ok, _ := a.patchApplyState()
					return !ok
				}).OnClick(a.confirmApplyPatch)
		})
	})
}
