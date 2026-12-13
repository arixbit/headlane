package mainpage

import (
	"context"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Stash Changes… and Unstash Changes…, IntelliJ/Rebased shape,
// entered from the Commit panel header (IntelliJ puts them under
// Git | Uncommitted Changes and the Commit tool window; Headlane
// has no Git menu yet, so the Commit panel — where the changes
// being stashed are listed — carries both).
//
// Stash Changes…: message, Keep index, Include untracked files,
// tracked changes only by default. Unstash Changes…: the stash
// stack with branch and date, the selected stash's files, Pop
// stash and Reinstate index options, As new branch, Drop… and
// Clear… behind confirms. A conflicting apply/pop keeps its stash
// entry and says so in the banner; nothing is dropped silently.

// stashState is whether Stash Changes… can run, and the reason
// shown in the dialog either way.
func (a *App) stashState() (bool, string) {
	tracked, untracked := len(a.tracked.Get()), len(a.untracked.Get())
	switch {
	case !a.opened.Get():
		return false, "Open a repository first"
	case a.busy.Get():
		return false, a.opStatus.Get()
	case a.opState.Get() != "":
		return false, fmt.Sprintf("A %s is in progress — Continue or Abort it first",
			a.opState.Get())
	case a.conflictCount() > 0:
		return false, "Resolve conflicts first"
	case tracked == 0 && untracked == 0:
		return false, "Nothing to stash: the working tree is clean"
	case tracked == 0 && !a.stashUntracked.Get():
		return false, fmt.Sprintf(
			"Only %d untracked file(s) — check Include untracked files to stash them",
			untracked)
	default:
		note := fmt.Sprintf("%d tracked change(s)", tracked)
		if untracked > 0 {
			note += fmt.Sprintf(", %d untracked file(s)", untracked)
			if !a.stashUntracked.Get() {
				note += " (untracked stay)"
			}
		}
		return true, note
	}
}

func (a *App) openStash() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.stashMsg.Set("")
	a.stashKeepIndex.Set(false)
	a.stashUntracked.Set(false)
	a.stashOpen.Set(true)
}

func (a *App) confirmStash() {
	if ok, _ := a.stashState(); !ok {
		return
	}
	repo := a.repo
	message := a.stashMsg.Peek()
	untracked, keepIndex := a.stashUntracked.Peek(), a.stashKeepIndex.Peek()
	a.stashOpen.Set(false)
	a.runOp("Stashing", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.StashPush(ctx, message, untracked, keepIndex); err != nil {
			return opResult{}, err
		}
		status := "Stashed changes"
		if strings.TrimSpace(message) != "" {
			status = "Stashed: " + strings.TrimSpace(message)
		}
		return opResult{status: status}, nil
	})
}

// openUnstash loads the stack and opens the dialog on the newest
// entry, as IntelliJ does.
func (a *App) openUnstash() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.stashVsWorking.Set(false)
	a.refreshStashList()
	a.stashPop.Set(false)
	a.stashReinstate.Set(false)
	a.stashBranchName.Set("")
	a.unstashOpen.Set(true)
}

// refreshStashList re-reads the stack into the dialog, keeping the
// selection when the entry still exists (refs renumber after a
// drop, so selection is by hash).
func (a *App) refreshStashList() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	stashes, err := a.repo.Stashes(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	selectedHash := ""
	if cur := a.selectedStash(); cur.Hash != "" {
		selectedHash = cur.Hash
	}
	a.stashList.Set(stashes)
	a.stashCount.Set(len(stashes))
	found := false
	for _, st := range stashes {
		if st.Hash == selectedHash {
			a.stashSelected.Set(st.Ref)
			found = true
			break
		}
	}
	if !found {
		if len(stashes) > 0 {
			a.stashSelected.Set(stashes[0].Ref)
		} else {
			a.stashSelected.Set("")
		}
	}
	a.loadStashFiles()
}

func (a *App) selectedStash() git.Stash {
	ref := a.stashSelected.Peek()
	for _, st := range a.stashList.Peek() {
		if st.Ref == ref {
			return st
		}
	}
	return git.Stash{}
}

// loadStashFiles fills the dialog's file preview for the selected
// stash: tracked changes against its base, untracked included —
// or, with Compare with Working Tree on, the stash against the
// current working tree, files and diff alike (lastgaps.go).
func (a *App) loadStashFiles() {
	st := a.selectedStash()
	if a.repo == nil || st.Hash == "" {
		a.stashFiles.Set(nil)
		a.stashDiffEd.Buffer.Reset("")
		a.stashDiffNote.Set("")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	if a.stashVsWorking.Peek() {
		files, err := a.repo.StashFilesVsWorking(ctx, st.Ref)
		if err != nil {
			a.errMsg.Set(err.Error())
			a.stashFiles.Set(nil)
			return
		}
		a.stashFiles.Set(files)
		diff, err := a.repo.StashDiffVsWorking(ctx, st.Ref)
		if err != nil {
			a.stashDiffEd.Buffer.Reset("")
			a.stashDiffNote.Set("Diff vs working tree: " + err.Error())
			return
		}
		if strings.TrimSpace(diff) == "" {
			diff = "(no differences between " + st.Ref + " and the working tree)"
		}
		a.stashDiffEd.Buffer.Reset(diff)
		a.stashDiffNote.Set(st.Ref + " vs Working Tree — what applying " +
			"would still change, given the tree as it is now.")
		return
	}
	files, err := a.repo.StashFiles(ctx, st)
	if err != nil {
		a.errMsg.Set(err.Error())
		a.stashFiles.Set(nil)
		return
	}
	a.stashFiles.Set(files)
	a.stashDiffEd.Buffer.Reset("")
	a.stashDiffNote.Set("")
}

// confirmUnstash applies (or pops, or branches from) the selected
// stash. Failure keeps the entry — git guarantees it for pop and
// branch, apply never drops — and the banner says so next to git's
// own error.
func (a *App) confirmUnstash() {
	st := a.selectedStash()
	if a.busy.Peek() || a.repo == nil || st.Hash == "" {
		return
	}
	repo := a.repo
	branch := strings.TrimSpace(a.stashBranchName.Peek())
	pop, reinstate := a.stashPop.Peek(), a.stashReinstate.Peek()
	a.unstashOpen.Set(false)
	kept := func(err error) error {
		if err == nil {
			return nil
		}
		return fmt.Errorf("%w\nThe stash entry %s was kept.", err, st.Ref)
	}
	switch {
	case branch != "":
		a.runOp("Creating branch from stash", writeTimeout,
			func(ctx context.Context) (opResult, error) {
				if err := repo.StashBranch(ctx, branch, st.Ref); err != nil {
					return opResult{}, kept(err)
				}
				return opResult{status: "Branch '" + branch +
					"' created from " + st.Ref, selectHead: true}, nil
			})
	case pop:
		a.runOp("Popping stash", writeTimeout,
			func(ctx context.Context) (opResult, error) {
				if err := repo.StashApply(ctx, st.Ref, true, reinstate); err != nil {
					return opResult{}, kept(err)
				}
				return opResult{status: "Popped " + st.Ref}, nil
			})
	default:
		a.runOp("Applying stash", writeTimeout,
			func(ctx context.Context) (opResult, error) {
				if err := repo.StashApply(ctx, st.Ref, false, reinstate); err != nil {
					return opResult{}, kept(err)
				}
				return opResult{status: "Applied " + st.Ref}, nil
			})
	}
}

// doDropStash / doClearStashes run after their confirms; the dialog
// stays open on the refreshed stack, as IntelliJ's does.
func (a *App) doDropStash() {
	st := a.selectedStash()
	if a.busy.Peek() || a.repo == nil || st.Hash == "" {
		return
	}
	repo := a.repo
	a.runOp("Dropping stash", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.StashDrop(ctx, st.Ref); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Dropped " + st.Ref,
			after: func(error) bool { a.refreshStashList(); return false }}, nil
	})
}

func (a *App) doClearStashes() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	repo := a.repo
	a.runOp("Clearing stashes", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.StashClear(ctx); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Cleared all stashes",
			after: func(error) bool { a.refreshStashList(); return false }}, nil
	})
}

func (a *App) stashDialogs() {
	ui.Dialog(a.stashOpen, func(panel ui.Element) {
		panel.Style(s.Width(480))
		ui.Text(a.L("Stash Changes")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			return "On branch " + a.branchLabel.Get()
		}).Style(s.FontSize(12), muted, oneLine)
		ui.TextInput(a.stashMsg).Placeholder("Message").
			OnSubmit(a.confirmStash).Label("Stash message")
		ui.Checkbox(a.stashKeepIndex, a.L("Keep index")).Label("Keep index")
		ui.Checkbox(a.stashUntracked, a.L("Include untracked files")).
			Label("Include untracked files")
		ui.Text(func() string { _, reason := a.stashState(); return reason }).
			Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("stash-cancel").
				OnClick(func() { a.stashOpen.Set(false) })
			ui.PrimaryButton(a.L("Create Stash")).Key("stash-confirm").
				Disabled(func() bool { ok, _ := a.stashState(); return !ok }).
				OnClick(a.confirmStash)
		})
	})
	ui.Dialog(a.unstashOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.L("Unstash Changes")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			return "Apply to branch " + a.branchLabel.Get()
		}).Style(s.FontSize(12), muted, oneLine)
		ui.Show(func() bool { return len(a.stashList.Get()) == 0 }, func() {
			ui.Text(a.L("No stashes")).Style(s.FontSize(12), muted)
		})
		ui.List(a.stashList, func(st git.Stash) string { return st.Hash },
			func(st git.Stash, _ ui.ListRow) {
				ui.Row().Style(s.Height(26), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if a.stashSelected.Get() == st.Ref {
							return "▸"
						}
						return " "
					}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
					ui.Button(st.Ref).Key("stash-row-" + st.Hash).
						Label("Select " + st.Ref + " " + st.Message).
						OnClick(func() {
							a.stashSelected.Set(st.Ref)
							a.loadStashFiles()
						})
					ui.Text(st.Message).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(st.Branch).Style(s.FontSize(11), muted, oneLine)
					ui.Text(st.Date.Local().Format("2006-01-02 15:04")).
						Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(26).Label("Stashes").
			Style(s.Height(130), s.Width(s.Fill))
		ui.Text(func() string {
			_ = a.stashVsWorking.Get()
			_ = a.stashFiles.Get()
			_ = a.stashSelected.Get()
			return a.stashPreviewTitle()
		}).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(func() string {
				if a.stashVsWorking.Get() {
					return "Compare with Base"
				}
				return "Compare with Working Tree"
			}).Key("unstash-vs-working").
				Label("Toggle stash preview against the working tree").
				Disabled(func() bool {
					return a.busy.Get() || len(a.stashList.Get()) == 0
				}).OnClick(func() {
				a.setStashVsWorking(!a.stashVsWorking.Peek())
			})
			ui.Text(a.stashDiffNote).Style(s.FontSize(11), muted, oneLine)
		})
		ui.List(a.stashFiles, func(f git.FileChange) string { return f.Path },
			func(f git.FileChange, _ ui.ListRow) {
				ui.Row().Style(s.Height(22), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(f.Path).Style(s.FontSize(12), oneLine, s.Grow(1))
					if f.Binary {
						ui.Text(a.lt("binary")).Style(s.FontSize(11), muted, oneLine)
					} else {
						ui.Textf("+%d −%d", f.Added, f.Deleted).
							Style(s.FontSize(11), muted, oneLine)
					}
				})
			}).RowHeight(22).Label("Files in selected stash").
			Style(s.Height(110), s.Width(s.Fill))
		ui.Show(a.stashVsWorking.Get, func() {
			editor.View(a.stashDiffEd).Key("unstash-diff").
				Label("Stash diff against working tree").
				Style(s.Height(160), s.Width(s.Fill),
					s.BorderColor(s.Palette.Border), s.BorderWidth(1))
		})
		// As new branch replaces apply/pop (the entry is dropped on
		// success either way) and git stash branch has no --index,
		// so both options disable while a branch name is typed
		// rather than being silently ignored.
		branchTyped := func() bool {
			return strings.TrimSpace(a.stashBranchName.Get()) != ""
		}
		ui.Checkbox(a.stashPop, "Pop stash").Label("Pop stash").
			Disabled(branchTyped)
		ui.Checkbox(a.stashReinstate, a.L("Reinstate index")).Label("Reinstate index").
			Disabled(branchTyped)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("As new branch:")).Style(s.FontSize(12), muted)
			ui.TextInput(a.stashBranchName).Placeholder("Branch name (optional)").
				Label("As new branch").Style(s.Grow(1))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Drop…")).Key("unstash-drop").Label("Drop stash").
				Disabled(func() bool {
					return a.busy.Get() || len(a.stashList.Get()) == 0
				}).OnClick(func() { a.askDropStash() })
			ui.Button(a.L("Clear…")).Key("unstash-clear").Label("Clear stashes").
				Disabled(func() bool {
					return a.busy.Get() || len(a.stashList.Get()) == 0
				}).OnClick(func() { a.clearStashOpen.Set(true) })
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Cancel")).Key("unstash-cancel").
				OnClick(func() { a.unstashOpen.Set(false) })
			ui.PrimaryButton(func() string {
				if strings.TrimSpace(a.stashBranchName.Get()) != "" {
					return "Create Branch"
				}
				if a.stashPop.Get() {
					return "Pop Stash"
				}
				return "Apply Stash"
			}).Key("unstash-confirm").
				Disabled(func() bool {
					return a.busy.Get() || len(a.stashList.Get()) == 0 ||
						a.opState.Get() != ""
				}).OnClick(a.confirmUnstash)
		})
		ui.Show(func() bool { return a.opState.Get() != "" }, func() {
			ui.Text(func() string {
				return fmt.Sprintf("A %s is in progress — Continue or Abort it before unstashing.",
					a.opState.Get())
			}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		})
	})
	ui.AlertDialog(a.dropStashOpen,
		func() string {
			st := a.selectedStash()
			return "Drop " + st.Ref + "?"
		},
		func() string {
			st := a.selectedStash()
			return "'" + st.Message + "' will be removed from the stash stack. " +
				"It stays reachable through the reflog only until git gc."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Drop", Destructive: true, OnClick: a.doDropStash})
	ui.AlertDialog(a.clearStashOpen,
		func() string {
			return fmt.Sprintf("Clear all %d stash(es)?", len(a.stashList.Get()))
		},
		func() string {
			return "Every entry will be removed from the stash stack. " +
				"They stay reachable through the reflog only until git gc."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Clear", Destructive: true, OnClick: a.doClearStashes})
}

// applyStashFromLog is Apply/Pop on a stash entry in the Log. The
// ref is re-resolved by hash first: stash refs renumber whenever
// the stack changes, and applying stash@{1} when the user clicked
// what is now stash@{2} would apply the wrong changes.
func (a *App) applyStashFromLog(c git.Commit, pop bool) {
	ref, ok := a.resolveStashRef(c)
	if !ok {
		return
	}
	repo := a.repo
	verb, status := "Applying", "Applied"
	if pop {
		verb, status = "Popping", "Popped"
	}
	a.runOp(verb+" stash", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.StashApply(ctx, ref, pop, false); err != nil {
			return opResult{}, fmt.Errorf("%w\nThe stash entry %s was kept.", err, ref)
		}
		return opResult{status: status + " " + ref}, nil
	})
}

// openDropStashFromLog routes the Log's Drop through the same
// confirm as Unstash's, with the clicked entry selected.
func (a *App) openDropStashFromLog(c git.Commit) {
	ref, ok := a.resolveStashRef(c)
	if !ok {
		return
	}
	a.stashSelected.Set(ref)
	a.askDropStash()
}

// resolveStashRef maps a Log stash row back to its current ref by
// hash, refreshing the stack list the drop confirm reads.
func (a *App) resolveStashRef(c git.Commit) (string, bool) {
	if a.busy.Peek() || a.repo == nil {
		return "", false
	}
	a.refreshStashList()
	for _, st := range a.stashList.Peek() {
		if st.Hash == c.Hash {
			return st.Ref, true
		}
	}
	a.errMsg.Set("That stash entry is gone (the stack changed); the Log has been refreshed.")
	a.load()
	return "", false
}
