package mainpage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Advanced Git surfaces, IntelliJ/Rebased shape: Submodules…,
// Worktrees…, Git LFS…, Start Bisect… (with its banner), and
// Reflog… — entered from the Git menu and the Git Operations
// popup. Patches live in advanced_patch.go.
//
// Safety shape, same as the rest of Headlane: opening a repository
// never initialises a submodule or downloads LFS content (the
// load-time summary is read-only); destructive steps (submodule
// remove, worktree remove, LFS/worktree prune) confirm naming the
// consequence, with prune showing a dry-run report first; long
// operations stream progress into their dialog and run through
// runOp (one at a time, reload after, git's error verbatim in the
// banner and in the dialog's progress line, since the banner sits
// behind the open dialog). Dialogs stay open across their
// operations with a refreshed list, as IntelliJ's do.

// loadAdvanced refreshes the bisect state and the submodule/LFS
// status-bar summaries. Submodule/LFS summary failures are ignored
// (summaries cleared, comment here): they are informational, and a
// failure must not blank a repository that otherwise loaded — the
// dialogs surface the real error when opened. Bisect state is not
// informational — a session the banner does not show would strand
// the user mid-search — so its failure banners.
func (a *App) loadAdvanced(ctx context.Context, repo *git.Repo) {
	if state, err := repo.BisectStatus(ctx); err == nil {
		a.bisectState.Set(state)
	} else {
		a.bisectState.Set(git.BisectState{})
		a.errMsg.Set("Bisect state: " + err.Error())
	}
	if subs, err := repo.Submodules(ctx); err == nil {
		a.setSubmoduleSummary(subs)
	} else {
		a.setSubmoduleSummary(nil)
	}
	if status, err := repo.LFSStatus(ctx); err == nil {
		a.setLFSSummary(status)
	} else {
		a.lfsSummary.Set("")
	}
}

// setSubmoduleSummary records the submodule picture the status bar
// and the Commit panel marker read.
func (a *App) setSubmoduleSummary(subs []git.Submodule) {
	a.submodulePaths = map[string]git.Submodule{}
	attention := 0
	for _, sub := range subs {
		a.submodulePaths[sub.Path] = sub
		if sub.Uninitialized || sub.Dirty || sub.NewCommits {
			attention++
		}
	}
	if len(subs) == 0 {
		a.subSummary.Set("")
		return
	}
	summary := fmt.Sprintf("%d submodule(s)", len(subs))
	if attention > 0 {
		summary += fmt.Sprintf(", %d uninitialized/dirty", attention)
	}
	a.subSummary.Set(summary)
}

func (a *App) setLFSSummary(status git.LFSStatus) {
	if len(status.Patterns) == 0 && len(status.PointerFiles) == 0 {
		a.lfsSummary.Set("")
		return
	}
	summary := "LFS"
	if !status.Installed {
		summary += " (git-lfs not installed)"
	} else if len(status.PointerFiles) > 0 {
		summary += fmt.Sprintf(" (%d pointer file(s) not downloaded)",
			len(status.PointerFiles))
	}
	a.lfsSummary.Set(summary)
}

// clearAdvancedState resets every advanced surface on a project
// switch; resetRepoState also closes the dialogs.
func (a *App) clearAdvancedState() {
	a.subList.Set(nil)
	a.subSelected.Set("")
	a.subRecursive.Set(false)
	a.subProgress.Set("")
	a.subAddURL.Set("")
	a.subAddPath.Set("")
	a.subRemovePath = ""
	a.subSummary.Set("")
	a.submodulePaths = nil
	a.wtList.Set(nil)
	a.wtSelected.Set("")
	a.wtAddPath.Set("")
	a.wtAddMode.Set("new")
	a.wtAddBranch.Set("")
	a.wtAddStart.Set("")
	a.wtRemoveForce.Set(false)
	a.wtRemoveNote.Set("")
	a.wtRemoveTarget = git.Worktree{}
	a.wtLockReason.Set("")
	a.wtPruneReport.Set("")
	a.wtPruneReady.Set(false)
	a.wtProgress.Set("")
	a.lfsInstalled.Set(false)
	a.lfsVersion.Set("")
	a.lfsPatterns.Set(nil)
	a.lfsPointers.Set(nil)
	a.lfsProgress.Set("")
	a.lfsPruneReport.Set("")
	a.lfsPruneReady.Set(false)
	a.lfsSummary.Set("")
	a.lfsTrackPattern.Set("")
	a.lfsLockPath.Set("")
	a.lfsLocks.Set(nil)
	a.lfsLocksNote.Set("")
	a.lfsUnlockTarget = ""
	a.lfsContentTitle.Set("")
	a.lfsContentNote.Set("")
	a.lfsPointerText.Set("")
	a.lfsRealText.Set("")
	a.bisectState.Set(git.BisectState{})
	a.bisectBad.Set("HEAD")
	a.bisectGood.Set("")
	a.reflogRef.Set("HEAD")
	a.reflogList.Set(nil)
	a.reflogSelected.Set("")
	a.reflogExpiry.Set("")
	a.patchText.Set("")
	a.patchNote.Set("")
	a.patchCommits = nil
	a.patchPaths = nil
	a.patchApplyText.Set("")
	a.patchCheckNote.Set("")
	a.patchCheckFiles.Set(nil)
	a.patchChecked.Set(false)
	a.patchApplies.Set(false)
	a.patchThreeWay.Set(false)
	a.patchStage.Set(false)
}

// advancedDialogs registers every advanced dialog; View calls it
// once, the open signals decide what shows.
func (a *App) advancedDialogs() {
	a.submoduleDialogs()
	a.worktreeDialogs()
	a.lfsDialog()
	a.bisectDialog()
	a.reflogDialog()
	a.patchDialogs()
}

// advProgress is the streaming-progress sink for a dialog's
// progress line: the operation goroutine posts back to the UI
// thread like clone does; headless it sets inline.
func (a *App) advProgress(sig *ui.Signal[string]) func(string) {
	return func(line string) {
		if a.post != nil {
			a.post(func() { sig.Set(line) })
		} else {
			sig.Set(line)
		}
	}
}

// --- Submodules

// submoduleState is the row's state label. The engine folds a
// gitlink merge conflict into Dirty, so there is no separate
// "conflict" label to show honestly.
func submoduleState(sub git.Submodule) string {
	var parts []string
	if sub.Uninitialized {
		parts = append(parts, "uninitialized")
	}
	if sub.Dirty {
		parts = append(parts, "dirty")
	}
	if sub.NewCommits {
		parts = append(parts, "new commits")
	}
	if len(parts) == 0 {
		return "clean"
	}
	return strings.Join(parts, ", ")
}

func (a *App) openSubmodules() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.subProgress.Set("")
	a.refreshSubmodules()
	a.subOpen.Set(true)
}

// refreshSubmodules re-reads the list into the dialog (and the
// status-bar summary), keeping the selection when it survives.
func (a *App) refreshSubmodules() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	subs, err := a.repo.Submodules(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		a.subProgress.Set(err.Error())
		return
	}
	a.subList.Set(subs)
	a.setSubmoduleSummary(subs)
	if _, ok := a.selectedSubmodule(); !ok {
		if len(subs) > 0 {
			a.subSelected.Set(subs[0].Path)
		} else {
			a.subSelected.Set("")
		}
	}
}

// selectedSubmodule reads with Get, not Peek: dialog Disabled and
// Text funcs call it reactively and must recompute when the
// selection changes.
func (a *App) selectedSubmodule() (git.Submodule, bool) {
	for _, sub := range a.subList.Get() {
		if sub.Path == a.subSelected.Get() {
			return sub, true
		}
	}
	return git.Submodule{}, false
}

// subOp runs one submodule operation; the dialog stays open and
// its list refreshes after, error or not.
func (a *App) subOp(name, status string,
	op func(ctx context.Context, repo *git.Repo, progress func(string)) error) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	repo := a.repo
	a.subProgress.Set(name + "…")
	a.runOp(name, remoteTimeout, func(ctx context.Context) (opResult, error) {
		err := op(ctx, repo, a.advProgress(a.subProgress))
		return opResult{status: status, after: func(err error) bool {
			a.refreshSubmodules()
			if err != nil {
				a.subProgress.Set(err.Error())
			} else {
				a.subProgress.Set(status)
			}
			return false
		}}, err
	})
}

func (a *App) doSubmoduleInit() {
	sub, ok := a.selectedSubmodule()
	if !ok {
		return
	}
	recursive := a.subRecursive.Peek()
	a.subOp("Initialising submodule "+sub.Path,
		"Initialised submodule "+sub.Path+" (registered; Update clones it)",
		func(ctx context.Context, repo *git.Repo, progress func(string)) error {
			return repo.SubmoduleInit(ctx, sub.Path, recursive, progress)
		})
}

func (a *App) doSubmoduleUpdate(path string) {
	recursive := a.subRecursive.Peek()
	name := "Updating submodule " + path
	status := "Updated submodule " + path
	if path == "" {
		name, status = "Updating all submodules", "Updated all submodules"
	}
	a.subOp(name, status,
		func(ctx context.Context, repo *git.Repo, progress func(string)) error {
			return repo.SubmoduleUpdate(ctx, path, recursive, progress)
		})
}

func (a *App) doSubmoduleSync() {
	sub, ok := a.selectedSubmodule()
	if !ok {
		return
	}
	recursive := a.subRecursive.Peek()
	a.subOp("Syncing submodule "+sub.Path, "Synced submodule "+sub.Path,
		func(ctx context.Context, repo *git.Repo, _ func(string)) error {
			return repo.SubmoduleSync(ctx, sub.Path, recursive)
		})
}

// openSubmoduleAsProject switches the window to the submodule's
// own repository (full per-repo reset via switchRepo).
func (a *App) openSubmoduleAsProject() {
	sub, ok := a.selectedSubmodule()
	if !ok || sub.Uninitialized || a.repo == nil {
		return
	}
	dir := filepath.Join(a.repo.Root, filepath.FromSlash(sub.Path))
	a.subOpen.Set(false)
	a.switchRepo(dir)
}

func (a *App) confirmSubmoduleAdd() {
	url := strings.TrimSpace(a.subAddURL.Peek())
	path := strings.TrimSpace(a.subAddPath.Peek())
	if url == "" || path == "" || a.busy.Peek() || a.repo == nil {
		return
	}
	repo := a.repo
	a.subProgress.Set("Adding submodule " + path + "…")
	a.runOp("Adding submodule "+path, remoteTimeout,
		func(ctx context.Context) (opResult, error) {
			err := repo.SubmoduleAdd(ctx, url, path, a.advProgress(a.subProgress))
			return opResult{
				status: "Added submodule " + path + " (staged; commit to record it)",
				after: func(err error) bool {
					a.refreshSubmodules()
					if err != nil {
						// The Add form stays open with git's
						// refusal in the progress line, so the
						// typed URL/path can be fixed.
						a.subProgress.Set(err.Error())
						return true
					}
					a.subAddOpen.Set(false)
					a.subSelected.Set(path)
					a.subProgress.Set("Added submodule " + path +
						" (staged; commit to record it)")
					return false
				}}, err
		})
}

func (a *App) openSubmoduleRemove() {
	sub, ok := a.selectedSubmodule()
	if !ok {
		return
	}
	a.subRemovePath = sub.Path
	a.subRemoveOpen.Set(true)
}

func (a *App) confirmSubmoduleRemove() {
	path := a.subRemovePath
	a.subRemoveOpen.Set(false)
	a.subOp("Removing submodule "+path,
		"Removed submodule "+path+" (staged; commit to record it)",
		func(ctx context.Context, repo *git.Repo, _ func(string)) error {
			return repo.SubmoduleRemove(ctx, path)
		})
}

func (a *App) submoduleDialogs() {
	ui.Dialog(a.subOpen, func(panel ui.Element) {
		panel.Style(s.Width(780))
		ui.Text(a.L("Submodules")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Opening this repository never initialises a submodule; "+
			"Init registers it, Update clones and checks out the recorded commit.").
			Style(s.FontSize(11), muted)
		ui.Show(func() bool { return len(a.subList.Get()) == 0 }, func() {
			ui.Text(a.lt("No submodules in this repository. Add… clones one in.")).
				Style(s.FontSize(12), muted)
		})
		ui.List(a.subList, func(sub git.Submodule) string { return sub.Path },
			func(sub git.Submodule, _ ui.ListRow) {
				ui.Row().Style(s.Height(30), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if a.subSelected.Get() == sub.Path {
							return "▸"
						}
						return " "
					}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
					ui.Button(sub.Path).Key("sub-row-" + sub.Path).
						Label("Select submodule " + sub.Path).
						OnClick(func() { a.subSelected.Set(sub.Path) })
					ui.Text(submoduleState(sub)).
						Style(s.FontSize(11), s.TextColor(s.Palette.Accent), oneLine)
					ui.Text(func() string {
						recorded := shortHash(sub.Head)
						if recorded == "" {
							recorded = "—"
						}
						checked := shortHash(sub.CheckedOut)
						if checked == "" {
							checked = "not checked out"
						}
						return "recorded " + recorded + " · checked out " + checked
					}).Style(s.FontSize(11), muted, oneLine)
					ui.Text(sub.URL).Style(s.FontSize(11), muted, oneLine, s.Grow(1))
				})
			}).RowHeight(30).Label("Submodules").
			Style(s.Height(150), s.Width(s.Fill))
		ui.Checkbox(a.subRecursive, "Recursive (nested submodules too)").
			Label("Recursive")
		ui.Text(a.subProgress).Style(s.FontSize(11), muted)
		selected := func() bool {
			_, ok := a.selectedSubmodule()
			return ok && !a.busy.Get()
		}
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Init")).Key("sub-init").Label("Init submodule").
				Disabled(func() bool { return !selected() }).
				OnClick(a.doSubmoduleInit)
			ui.Button(a.L("Update")).Key("sub-update").Label("Update submodule").
				Disabled(func() bool { return !selected() }).
				OnClick(func() {
					if sub, ok := a.selectedSubmodule(); ok {
						a.doSubmoduleUpdate(sub.Path)
					}
				})
			ui.Button(a.L("Sync")).Key("sub-sync").Label("Sync submodule").
				Disabled(func() bool { return !selected() }).
				OnClick(a.doSubmoduleSync)
			ui.Button(a.L("Open as Project")).Key("sub-open").
				Label("Open submodule as project").
				Disabled(func() bool {
					sub, ok := a.selectedSubmodule()
					return !ok || sub.Uninitialized || a.busy.Get()
				}).OnClick(a.openSubmoduleAsProject)
			ui.Button(a.L("Update All")).Key("sub-update-all").
				Label("Update all submodules").
				Disabled(func() bool {
					return a.busy.Get() || len(a.subList.Get()) == 0
				}).OnClick(func() { a.doSubmoduleUpdate("") })
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Add…")).Key("sub-add").Label("Add submodule").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() {
					a.subAddURL.Set("")
					a.subAddPath.Set("")
					a.subAddOpen.Set(true)
				})
			ui.Button(a.L("Remove…")).Key("sub-remove").Label("Remove submodule").
				Disabled(func() bool { return !selected() }).
				OnClick(a.openSubmoduleRemove)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Close")).Key("sub-close").
				OnClick(func() { a.subOpen.Set(false) })
		})
		ui.Show(func() bool {
			sub, ok := a.selectedSubmodule()
			return ok && sub.Uninitialized
		}, func() {
			ui.Text("The selected submodule is uninitialized — Update clones "+
				"it before it can be opened as a project.").
				Style(s.FontSize(11), muted)
		})
	})
	ui.Dialog(a.subAddOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(a.L("Add Submodule")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Clones the URL into the path and stages .gitmodules plus "+
			"the gitlink; commit afterwards to record it.").
			Style(s.FontSize(11), muted)
		ui.TextInput(a.subAddURL).Placeholder("Repository URL").
			Label("Submodule URL")
		ui.TextInput(a.subAddPath).Placeholder("Path inside this repository").
			Label("Submodule path")
		ui.Text(a.subProgress).Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("sub-add-cancel").
				OnClick(func() { a.subAddOpen.Set(false) })
			ui.PrimaryButton(a.L("Add Submodule")).Key("sub-add-confirm").
				Disabled(func() bool {
					return a.busy.Get() ||
						strings.TrimSpace(a.subAddURL.Get()) == "" ||
						strings.TrimSpace(a.subAddPath.Get()) == ""
				}).OnClick(a.confirmSubmoduleAdd)
		})
	})
	ui.Dialog(a.subRemoveOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(func() string {
			return "Remove submodule '" + a.subRemovePath + "'?"
		}).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Its working tree, the index gitlink and the .gitmodules "+
			"entry are removed, and the removal is staged for your next "+
			"commit. The submodule's repository data under .git/modules "+
			"is retained, so re-adding it can recover it. Uncommitted "+
			"changes inside the submodule are lost.").
			Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("sub-remove-cancel").
				OnClick(func() { a.subRemoveOpen.Set(false) })
			ui.PrimaryButton("Remove Submodule").Key("sub-remove-confirm").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.confirmSubmoduleRemove)
		})
	})
}

// --- Worktrees

func (a *App) openWorktrees() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.wtPruneReport.Set("")
	a.wtPruneReady.Set(false)
	a.wtProgress.Set("")
	a.refreshWorktrees()
	a.wtOpen.Set(true)
}

func (a *App) refreshWorktrees() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	trees, err := a.repo.Worktrees(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.wtList.Set(trees)
	if _, ok := a.selectedWorktree(); !ok {
		if len(trees) > 0 {
			a.wtSelected.Set(trees[0].Path)
		} else {
			a.wtSelected.Set("")
		}
	}
}

func (a *App) selectedWorktree() (git.Worktree, bool) {
	for _, tree := range a.wtList.Get() {
		if tree.Path == a.wtSelected.Get() {
			return tree, true
		}
	}
	return git.Worktree{}, false
}

// worktreeLabel is the row's branch/state text with its markers.
func worktreeLabel(tree git.Worktree) string {
	var parts []string
	switch {
	case tree.Bare:
		parts = append(parts, "bare")
	case tree.Branch != "":
		parts = append(parts, tree.Branch)
	case tree.Detached:
		parts = append(parts, "detached HEAD")
	}
	if tree.Head != "" {
		parts = append(parts, shortHash(tree.Head))
	}
	if tree.Main {
		parts = append(parts, "main worktree")
	}
	if tree.Current {
		parts = append(parts, "open here")
	}
	if tree.Locked {
		lock := "locked"
		if tree.LockReason != "" {
			lock += " (" + tree.LockReason + ")"
		}
		parts = append(parts, lock)
	}
	if tree.Prunable != "" {
		parts = append(parts, "prunable: "+tree.Prunable)
	}
	return strings.Join(parts, " · ")
}

// wtOp runs one worktree operation; the dialog stays open with a
// refreshed list, error or not.
func (a *App) wtOp(name, status string,
	op func(ctx context.Context, repo *git.Repo) error) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	repo := a.repo
	a.runOp(name, writeTimeout, func(ctx context.Context) (opResult, error) {
		err := op(ctx, repo)
		return opResult{status: status, after: func(err error) bool {
			a.refreshWorktrees()
			if err != nil {
				a.wtProgress.Set(err.Error())
			} else {
				a.wtProgress.Set(status)
			}
			return false
		}}, err
	})
}

func (a *App) openWorktreeAdd() {
	a.wtAddPath.Set("")
	a.wtAddMode.Set("new")
	a.wtAddBranch.Set("")
	a.wtAddStart.Set("")
	a.wtAddOpen.Set(true)
}

// wtAddValid is whether the Add form can run, and why not.
func (a *App) wtAddValid() (bool, string) {
	if strings.TrimSpace(a.wtAddPath.Get()) == "" {
		return false, "Enter the new worktree's path (Browse… picks a folder; git creates it)."
	}
	switch a.wtAddMode.Get() {
	case "existing":
		if strings.TrimSpace(a.wtAddBranch.Get()) == "" {
			return false, "Enter the existing branch to check out there."
		}
	case "new":
		if strings.TrimSpace(a.wtAddBranch.Get()) == "" {
			return false, "Enter the new branch name."
		}
	}
	return true, ""
}

func (a *App) confirmWorktreeAdd() {
	if ok, _ := a.wtAddValid(); !ok || a.busy.Peek() || a.repo == nil {
		return
	}
	path := strings.TrimSpace(a.wtAddPath.Peek())
	branch := strings.TrimSpace(a.wtAddBranch.Peek())
	start := strings.TrimSpace(a.wtAddStart.Peek())
	mode := a.wtAddMode.Peek()
	repo := a.repo
	a.runOp("Adding worktree "+path, writeTimeout,
		func(ctx context.Context) (opResult, error) {
			var err error
			switch mode {
			case "existing":
				err = repo.WorktreeAdd(ctx, path, branch, false, "")
			case "new":
				err = repo.WorktreeAdd(ctx, path, branch, true, start)
			default: // detached
				err = repo.WorktreeAdd(ctx, path, "", false, start)
			}
			return opResult{status: "Added worktree " + path,
				after: func(err error) bool {
					a.refreshWorktrees()
					if err != nil {
						a.wtProgress.Set(err.Error())
						return true
					}
					a.wtAddOpen.Set(false)
					a.wtSelected.Set(path)
					a.wtProgress.Set("Added worktree " + path)
					return false
				}}, err
		})
}

// openSelectedWorktree switches the window to the selected
// worktree (full reset; changelists/shelves are per-worktree).
func (a *App) openSelectedWorktree() {
	tree, ok := a.selectedWorktree()
	if !ok || tree.Current || tree.Bare || tree.Prunable != "" {
		return
	}
	a.wtOpen.Set(false)
	a.switchRepo(tree.Path)
}

// openWorktreeRemove prepares the confirm: dirty/locked state is
// read now so the confirm can name it and demand the Force box.
func (a *App) openWorktreeRemove() {
	tree, ok := a.selectedWorktree()
	if !ok || tree.Main || tree.Current || a.repo == nil {
		return
	}
	a.wtRemoveTarget = tree
	a.wtRemoveForce.Set(false)
	note := "The worktree directory and its administrative entry are removed. " +
		"Its branch and commits stay in the repository."
	if tree.Prunable != "" {
		note = "Its directory is already gone (" + tree.Prunable +
			"); removing drops the administrative entry. Prune does the same for every such entry."
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		dirty, err := a.repo.WorktreeDirty(ctx, tree.Path)
		cancel()
		switch {
		case err != nil:
			note += " Its dirty state could not be read: " + err.Error()
		case dirty:
			note += " It has uncommitted changes — removing it discards them, " +
				"so the Force box below is required."
		}
	}
	if tree.Locked {
		note += " It is locked"
		if tree.LockReason != "" {
			note += " (" + tree.LockReason + ")"
		}
		note += " — the Force box below is required."
	}
	a.wtRemoveNote.Set(note)
	a.wtRemoveOpen.Set(true)
}

// wtRemoveNeedsForce mirrors the confirm's gate.
func (a *App) wtRemoveNeedsForce() bool {
	return strings.Contains(a.wtRemoveNote.Get(), "Force box")
}

func (a *App) confirmWorktreeRemove() {
	tree := a.wtRemoveTarget
	force := a.wtRemoveForce.Peek()
	if a.wtRemoveNeedsForce() && !force {
		return
	}
	a.wtRemoveOpen.Set(false)
	a.wtOp("Removing worktree "+tree.Path, "Removed worktree "+tree.Path,
		func(ctx context.Context, repo *git.Repo) error {
			return repo.WorktreeRemove(ctx, tree.Path, force)
		})
}

func (a *App) confirmWorktreeLock() {
	tree, ok := a.selectedWorktree()
	if !ok {
		return
	}
	reason := strings.TrimSpace(a.wtLockReason.Peek())
	a.wtLockOpen.Set(false)
	a.wtOp("Locking worktree "+tree.Path, "Locked worktree "+tree.Path,
		func(ctx context.Context, repo *git.Repo) error {
			return repo.WorktreeLock(ctx, tree.Path, reason)
		})
}

func (a *App) doWorktreeUnlock() {
	tree, ok := a.selectedWorktree()
	if !ok || !tree.Locked {
		return
	}
	a.wtOp("Unlocking worktree "+tree.Path, "Unlocked worktree "+tree.Path,
		func(ctx context.Context, repo *git.Repo) error {
			return repo.WorktreeUnlock(ctx, tree.Path)
		})
}

// previewWorktreePrune is the dry run: git's report verbatim, and
// only then does the executing Prune button enable.
func (a *App) previewWorktreePrune() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	report, err := a.repo.WorktreePrune(ctx, true)
	if err != nil {
		a.errMsg.Set(err.Error())
		a.wtPruneReport.Set(err.Error())
		a.wtPruneReady.Set(false)
		return
	}
	if strings.TrimSpace(report) == "" {
		report = "Nothing to prune: every worktree directory is present."
	}
	a.wtPruneReport.Set("Prune preview (nothing removed yet):\n" + report)
	a.wtPruneReady.Set(true)
}

func (a *App) confirmWorktreePrune() {
	if !a.wtPruneReady.Peek() || a.busy.Peek() || a.repo == nil {
		return
	}
	repo := a.repo
	var report string
	a.runOp("Pruning worktrees", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			var err error
			report, err = repo.WorktreePrune(ctx, false)
			return opResult{status: "Pruned stale worktree entries",
				after: func(err error) bool {
					a.refreshWorktrees()
					a.wtPruneReady.Set(false)
					if err != nil {
						a.wtPruneReport.Set(err.Error())
					} else {
						if strings.TrimSpace(report) == "" {
							report = "Nothing was pruned."
						}
						a.wtPruneReport.Set(report)
					}
					return false
				}}, err
		})
}

func (a *App) worktreeDialogs() {
	ui.Dialog(a.wtOpen, func(panel ui.Element) {
		panel.Style(s.Width(780))
		ui.Text(a.L("Worktrees")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Linked working trees of this repository. Open switches "+
			"Headlane to that worktree; changelists and shelves are per-worktree.").
			Style(s.FontSize(11), muted)
		ui.List(a.wtList, func(tree git.Worktree) string { return tree.Path },
			func(tree git.Worktree, _ ui.ListRow) {
				ui.Row().Style(s.Height(30), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if a.wtSelected.Get() == tree.Path {
							return "▸"
						}
						return " "
					}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
					ui.Button(tree.Path).Key("wt-row-" + tree.Path).
						Label("Select worktree " + tree.Path).
						OnClick(func() { a.wtSelected.Set(tree.Path) })
					ui.Text(worktreeLabel(tree)).
						Style(s.FontSize(11), muted, oneLine, s.Grow(1))
				})
			}).RowHeight(30).Label("Worktrees").
			Style(s.Height(150), s.Width(s.Fill))
		ui.Text(func() string {
			tree, ok := a.selectedWorktree()
			if !ok {
				return ""
			}
			switch {
			case tree.Current:
				return "This is the worktree Headlane has open; it cannot be removed here."
			case tree.Main:
				return "The main worktree cannot be removed."
			case tree.Bare:
				return "A bare worktree has no working tree to open."
			case tree.Prunable != "":
				return "Its directory is gone; Prune drops the entry."
			}
			return ""
		}).Style(s.FontSize(11), muted)
		ui.Text(a.wtProgress).Style(s.FontSize(11), muted)
		ui.Show(func() bool { return a.wtPruneReport.Get() != "" }, func() {
			ui.Text(a.wtPruneReport).Style(s.FontSize(11), muted, s.Height(64))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Add…")).Key("wt-add").Label("Add worktree").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.openWorktreeAdd)
			ui.Button(a.L("Open")).Key("wt-open").Label("Open worktree").
				Disabled(func() bool {
					tree, ok := a.selectedWorktree()
					return !ok || tree.Current || tree.Bare ||
						tree.Prunable != "" || a.busy.Get()
				}).OnClick(a.openSelectedWorktree)
			ui.Button(a.L("Remove…")).Key("wt-remove").Label("Remove worktree").
				Disabled(func() bool {
					tree, ok := a.selectedWorktree()
					return !ok || tree.Main || tree.Current || a.busy.Get()
				}).OnClick(a.openWorktreeRemove)
			ui.Button(a.L("Lock…")).Key("wt-lock").Label("Lock worktree").
				Disabled(func() bool {
					tree, ok := a.selectedWorktree()
					return !ok || tree.Locked || tree.Bare ||
						tree.Prunable != "" || a.busy.Get()
				}).OnClick(func() {
				a.wtLockReason.Set("")
				a.wtLockOpen.Set(true)
			})
			ui.Button(a.L("Unlock")).Key("wt-unlock").Label("Unlock worktree").
				Disabled(func() bool {
					tree, ok := a.selectedWorktree()
					return !ok || !tree.Locked || a.busy.Get()
				}).OnClick(a.doWorktreeUnlock)
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Prune…")).Key("wt-prune-preview").
				Label("Preview worktree prune").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.previewWorktreePrune)
			ui.Button(a.L("Prune")).Key("wt-prune").Label("Prune worktrees").
				Disabled(func() bool {
					return a.busy.Get() || !a.wtPruneReady.Get()
				}).OnClick(a.confirmWorktreePrune)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Close")).Key("wt-close").
				OnClick(func() { a.wtOpen.Set(false) })
		})
	})
	ui.Dialog(a.wtAddOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.L("Add Worktree")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Path:")).Style(s.FontSize(12), muted)
			ui.TextInput(a.wtAddPath).
				Placeholder("New worktree directory").
				Label("Worktree path").Style(s.Grow(1))
			ui.Button(a.L("Browse…")).Key("wt-add-browse").
				Label("Browse for worktree path").
				OnClick(func() {
					a.browseInto("Choose worktree folder", a.wtAddPath)
				})
		})
		ui.RadioGroup(func() {
			ui.Radio(a.wtAddMode, "new",
				"New branch — create it and check it out there").
				Label("New branch")
			ui.Radio(a.wtAddMode, "existing",
				"Existing branch — check it out there").
				Label("Existing branch")
			ui.Radio(a.wtAddMode, "detached",
				"Detached HEAD — no branch").
				Label("Detached HEAD")
		}).Label("Worktree checkout")
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Branch:")).Style(s.FontSize(12), muted)
			ui.TextInput(a.wtAddBranch).Placeholder("Branch name").
				Label("Worktree branch").Style(s.Grow(1))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Start point:")).Style(s.FontSize(12), muted)
			ui.TextInput(a.wtAddStart).
				Placeholder("Commit or ref (empty = HEAD)").
				Label("Worktree start point").Style(s.Grow(1))
		})
		ui.Text(a.wtProgress).Style(s.FontSize(11), muted)
		ui.Text(func() string {
			if a.wtAddMode.Get() == "existing" {
				return "The start point does not apply to an existing branch and is ignored."
			}
			_, reason := a.wtAddValid()
			return reason
		}).Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("wt-add-cancel").
				OnClick(func() { a.wtAddOpen.Set(false) })
			ui.PrimaryButton(a.L("Add Worktree")).Key("wt-add-confirm").
				Disabled(func() bool {
					ok, _ := a.wtAddValid()
					return !ok || a.busy.Get()
				}).OnClick(a.confirmWorktreeAdd)
		})
	})
	ui.Dialog(a.wtRemoveOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(func() string {
			return "Remove worktree '" + a.wtRemoveTarget.Path + "'?"
		}).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.wtRemoveNote).Style(s.FontSize(12), muted)
		ui.Show(func() bool {
			return a.wtRemoveNeedsForce() || a.wtRemoveTarget.Prunable != ""
		}, func() {
			ui.Checkbox(a.wtRemoveForce,
				"Force — discard its uncommitted changes / override its lock").
				Label("Force remove worktree")
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("wt-remove-cancel").
				OnClick(func() { a.wtRemoveOpen.Set(false) })
			ui.PrimaryButton("Remove Worktree").Key("wt-remove-confirm").
				Disabled(func() bool {
					return a.busy.Get() ||
						(a.wtRemoveNeedsForce() && !a.wtRemoveForce.Get())
				}).OnClick(a.confirmWorktreeRemove)
		})
	})
	ui.Dialog(a.wtLockOpen, func(panel ui.Element) {
		panel.Style(s.Width(480))
		ui.Text(a.lt("Lock Worktree")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			tree, _ := a.selectedWorktree()
			return "Lock '" + tree.Path + "' against prune and remove " +
				"(for a worktree on removable media, say)."
		}).Style(s.FontSize(12), muted)
		ui.TextInput(a.wtLockReason).Placeholder("Reason (optional)").
			Label("Lock reason")
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("wt-lock-cancel").
				OnClick(func() { a.wtLockOpen.Set(false) })
			ui.PrimaryButton(a.L("Lock")).Key("wt-lock-confirm").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.confirmWorktreeLock)
		})
	})
}

// --- Git LFS

func (a *App) openLFS() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.lfsProgress.Set("")
	a.lfsPruneReport.Set("")
	a.lfsPruneReady.Set(false)
	a.refreshLFS()
	a.lfsOpen.Set(true)
}

func (a *App) refreshLFS() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	status, err := a.repo.LFSStatus(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		a.lfsProgress.Set(err.Error())
		return
	}
	a.lfsInstalled.Set(status.Installed)
	a.lfsVersion.Set(status.Version)
	a.lfsPatterns.Set(status.Patterns)
	a.lfsPointers.Set(status.PointerFiles)
	a.setLFSSummary(status)
	a.refreshLFSLocks(ctx, status.Installed)
}

// refreshLFSLocks reads the server locks for the dialog. A
// failure (no locking on the remote, auth) is a note in the
// dialog, never a banner and never an empty list pretending
// nobody holds a lock.
func (a *App) refreshLFSLocks(ctx context.Context, installed bool) {
	if !installed {
		a.lfsLocks.Set(nil)
		a.lfsLocksNote.Set("Locks unavailable: git-lfs is not installed.")
		return
	}
	locks, err := a.repo.LFSLocks(ctx)
	if err != nil {
		a.lfsLocks.Set(nil)
		a.lfsLocksNote.Set("Locks unavailable: " + err.Error())
		return
	}
	a.lfsLocks.Set(locks)
	if len(locks) == 0 {
		a.lfsLocksNote.Set("No locks held on the LFS server.")
	} else {
		a.lfsLocksNote.Set("")
	}
}

// lfsSimpleOp runs a track/untrack/lock/unlock through lfsOp,
// surfacing git-lfs's own output in the progress line.
func (a *App) lfsSimpleOp(name, status string,
	op func(ctx context.Context, repo *git.Repo) (string, error)) {
	a.lfsOp(name, status,
		func(ctx context.Context, repo *git.Repo, _ func(string)) error {
			out, err := op(ctx, repo)
			if err == nil && strings.TrimSpace(out) != "" &&
				a.post == nil {
				a.lfsProgress.Set(strings.TrimSpace(out))
			}
			return err
		})
}

func (a *App) doLFSTrack(untrack bool) {
	pattern := strings.TrimSpace(a.lfsTrackPattern.Peek())
	if pattern == "" {
		return
	}
	if untrack {
		a.lfsSimpleOp("Untracking LFS pattern "+pattern,
			"Untracked "+pattern+" (.gitattributes changed — commit it)",
			func(ctx context.Context, repo *git.Repo) (string, error) {
				return repo.LFSUntrack(ctx, pattern)
			})
		return
	}
	a.lfsSimpleOp("Tracking LFS pattern "+pattern,
		"Tracking "+pattern+" (.gitattributes changed — commit it; "+
			"already-committed files are not converted)",
		func(ctx context.Context, repo *git.Repo) (string, error) {
			return repo.LFSTrack(ctx, pattern)
		})
}

func (a *App) doLFSLock() {
	path := strings.TrimSpace(a.lfsLockPath.Peek())
	if path == "" {
		return
	}
	a.lfsSimpleOp("Locking "+path, "Locked "+path,
		func(ctx context.Context, repo *git.Repo) (string, error) {
			return repo.LFSLock(ctx, path)
		})
}

func (a *App) doLFSUnlock(path string, force bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	status := "Unlocked " + path
	if force {
		status = "Force-unlocked " + path
	}
	a.lfsSimpleOp("Unlocking "+path, status,
		func(ctx context.Context, repo *git.Repo) (string, error) {
			return repo.LFSUnlock(ctx, path, force)
		})
}

// openLFSContent shows pointer vs real content for one file in
// its own two-pane dialog.
func (a *App) openLFSContent(path string) {
	if a.repo == nil || strings.TrimSpace(path) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	content, err := a.repo.LFSContentDiff(ctx, path)
	if err != nil {
		a.lfsProgress.Set(err.Error())
		a.errMsg.Set(err.Error())
		return
	}
	a.lfsContentTitle.Set("LFS pointer vs content — " + content.Path)
	note := "Pointer from the " + content.PointerFrom + "."
	if content.Note != "" {
		note += " " + content.Note
	}
	a.lfsContentNote.Set(note)
	a.lfsPointerText.Set(content.Pointer)
	real := content.Real
	if real == "" {
		real = "(no real content to show — see the note above)"
	}
	a.lfsRealText.Set(real)
	a.lfsContentOpen.Set(true)
}

// lfsOp runs Pull/Fetch with streamed progress; the dialog stays
// open with a refreshed status.
func (a *App) lfsOp(name, status string,
	op func(ctx context.Context, repo *git.Repo, progress func(string)) error) {
	if a.busy.Peek() || a.repo == nil || !a.lfsInstalled.Peek() {
		return
	}
	repo := a.repo
	a.lfsProgress.Set(name + "…")
	a.runOp(name, remoteTimeout, func(ctx context.Context) (opResult, error) {
		err := op(ctx, repo, a.advProgress(a.lfsProgress))
		return opResult{status: status, after: func(err error) bool {
			a.refreshLFS()
			if err != nil {
				a.lfsProgress.Set(err.Error())
			} else {
				a.lfsProgress.Set(status)
			}
			return false
		}}, err
	})
}

func (a *App) previewLFSPrune() {
	if a.busy.Peek() || a.repo == nil || !a.lfsInstalled.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	report, err := a.repo.LFSPrune(ctx, true)
	if err != nil {
		a.errMsg.Set(err.Error())
		a.lfsPruneReport.Set(err.Error())
		a.lfsPruneReady.Set(false)
		return
	}
	if strings.TrimSpace(report) == "" {
		report = "Nothing to prune."
	}
	a.lfsPruneReport.Set("Prune preview (nothing deleted yet):\n" + report)
	a.lfsPruneReady.Set(true)
}

func (a *App) confirmLFSPrune() {
	if !a.lfsPruneReady.Peek() || a.busy.Peek() || a.repo == nil {
		return
	}
	repo := a.repo
	var report string
	a.runOp("Pruning LFS objects", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			var err error
			report, err = repo.LFSPrune(ctx, false)
			return opResult{status: "Pruned LFS objects",
				after: func(err error) bool {
					a.refreshLFS()
					a.lfsPruneReady.Set(false)
					if err == nil {
						if strings.TrimSpace(report) == "" {
							report = "Nothing was pruned."
						}
						a.lfsPruneReport.Set(report)
					}
					return false
				}}, err
		})
}

func (a *App) lfsDialog() {
	ui.Dialog(a.lfsOpen, func(panel ui.Element) {
		panel.Style(s.Width(720))
		ui.Text(a.lt("Git LFS")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			if a.lfsInstalled.Get() {
				return "git-lfs " + a.lfsVersion.Get() + " is installed."
			}
			return "git-lfs is not installed — LFS content cannot be " +
				"downloaded on this machine. Install Git LFS " +
				"(https://git-lfs.com, or `brew install git-lfs`), run " +
				"`git lfs install`, then reopen this dialog."
		}).Style(s.FontSize(12), muted)
		ui.Text(func() string {
			return fmt.Sprintf("Tracking patterns (.gitattributes)  %d",
				len(a.lfsPatterns.Get()))
		}).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Show(func() bool { return len(a.lfsPatterns.Get()) == 0 }, func() {
			ui.Text(a.lt("No LFS tracking patterns declared yet.")).
				Style(s.FontSize(11), muted)
		})
		ui.List(a.lfsPatterns, func(p string) string { return p },
			func(p string, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(p).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Button(a.L("Untrack")).Key("lfs-untrack-" + p).
						Label("Untrack LFS pattern " + p).
						Disabled(func() bool {
							return a.busy.Get() || !a.lfsInstalled.Get()
						}).OnClick(func() {
						a.lfsTrackPattern.Set(p)
						a.doLFSTrack(true)
					})
				})
			}).RowHeight(24).Label("LFS tracking patterns").
			Style(s.Height(48), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(a.lfsTrackPattern).
				Placeholder("Pattern, e.g. *.bin or assets/**").
				Label("LFS track pattern").Style(s.Grow(1))
			ui.Button(a.L("Track")).Key("lfs-track").Label("Track LFS pattern").
				Disabled(func() bool {
					return a.busy.Get() || !a.lfsInstalled.Get() ||
						strings.TrimSpace(a.lfsTrackPattern.Get()) == ""
				}).OnClick(func() { a.doLFSTrack(false) })
			ui.Button(a.L("Untrack")).Key("lfs-untrack").
				Label("Untrack LFS pattern").
				Disabled(func() bool {
					return a.busy.Get() || !a.lfsInstalled.Get() ||
						strings.TrimSpace(a.lfsTrackPattern.Get()) == ""
				}).OnClick(func() { a.doLFSTrack(true) })
		})
		ui.Text("Track/Untrack edit .gitattributes through git-lfs — "+
			"commit that change. Already-committed files are not "+
			"converted (no history-rewriting migrate).").
			Style(s.FontSize(11), muted)
		ui.Text(func() string {
			return fmt.Sprintf("Pointer files (content not downloaded)  %d",
				len(a.lfsPointers.Get()))
		}).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Show(func() bool { return len(a.lfsPointers.Get()) == 0 }, func() {
			ui.Text(a.lt("No pointer files — every LFS file here holds its real content.")).
				Style(s.FontSize(11), muted)
		})
		ui.List(a.lfsPointers, func(p string) string { return p },
			func(p string, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(p).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(a.lt("LFS pointer")).Style(s.FontSize(11),
						s.TextColor(s.Palette.Accent), oneLine)
					ui.Button(a.L("Pointer vs content")).
						Key("lfs-content-" + p).
						Label("Show LFS pointer vs content for " + p).
						OnClick(func() { a.openLFSContent(p) })
				})
			}).RowHeight(24).Label("LFS pointer files").
			Style(s.Height(48), s.Width(s.Fill))
		ui.Text("A pointer file's diff shows the pointer text, not the real "+
			"content, and it is not editable in the diff — Pull downloads "+
			"the content first.").Style(s.FontSize(11), muted)
		ui.Text(func() string {
			return fmt.Sprintf("File locks  %d", len(a.lfsLocks.Get()))
		}).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Show(func() bool { return a.lfsLocksNote.Get() != "" }, func() {
			ui.Text(a.lfsLocksNote).Style(s.FontSize(11), muted)
		})
		ui.List(a.lfsLocks, func(l git.LFSLockEntry) string {
			return l.Path + "\x00" + l.ID
		}, func(l git.LFSLockEntry, _ ui.ListRow) {
			ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(8),
				s.Align(s.Center)).Children(func() {
				ui.Text(l.Path).Style(s.FontSize(12), oneLine, s.Grow(1))
				ui.Text(func() string {
					owner := l.Owner
					if owner == "" {
						owner = "unknown owner"
					}
					if l.ID != "" {
						owner += " · ID " + l.ID
					}
					return owner
				}).Style(s.FontSize(11), muted, oneLine)
				ui.Button(a.L("Unlock")).Key("lfs-unlock-" + l.Path).
					Label("Unlock LFS file " + l.Path).
					Disabled(func() bool {
						return a.busy.Get() || !a.lfsInstalled.Get()
					}).OnClick(func() { a.doLFSUnlock(l.Path, false) })
				ui.Button(a.L("Force Unlock…")).Key("lfs-force-unlock-" + l.Path).
					Label("Force unlock LFS file " + l.Path).
					Disabled(func() bool {
						return a.busy.Get() || !a.lfsInstalled.Get()
					}).OnClick(func() {
					a.lfsUnlockTarget = l.Path
					a.lfsUnlockOpen.Set(true)
				})
			})
		}).RowHeight(24).Label("LFS locks").
			Style(s.Height(48), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(a.lfsLockPath).
				Placeholder("File path to lock / unlock / compare").
				Label("LFS lock file path").Style(s.Grow(1))
			ui.Button(a.L("Lock")).Key("lfs-lock").Label("Lock LFS file").
				Disabled(func() bool {
					return a.busy.Get() || !a.lfsInstalled.Get() ||
						strings.TrimSpace(a.lfsLockPath.Get()) == ""
				}).OnClick(a.doLFSLock)
			ui.Button(a.L("Unlock")).Key("lfs-unlock").Label("Unlock LFS file").
				Disabled(func() bool {
					return a.busy.Get() || !a.lfsInstalled.Get() ||
						strings.TrimSpace(a.lfsLockPath.Get()) == ""
				}).OnClick(func() {
				a.doLFSUnlock(a.lfsLockPath.Peek(), false)
			})
			ui.Button(a.L("Pointer vs content")).Key("lfs-content-path").
				Label("Show LFS pointer vs content for path").
				Disabled(func() bool {
					return strings.TrimSpace(a.lfsLockPath.Get()) == ""
				}).OnClick(func() { a.openLFSContent(a.lfsLockPath.Peek()) })
		})
		ui.Text(a.lfsProgress).Style(s.FontSize(11), muted)
		ui.Show(func() bool { return a.lfsPruneReport.Get() != "" }, func() {
			ui.Text(a.lfsPruneReport).Style(s.FontSize(11), muted, s.Height(64))
		})
		disabled := func() bool { return a.busy.Get() || !a.lfsInstalled.Get() }
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Pull")).Key("lfs-pull").Label("LFS Pull").
				Disabled(disabled).
				OnClick(func() {
					a.lfsOp("Pulling LFS objects", "Pulled LFS objects",
						func(ctx context.Context, repo *git.Repo, progress func(string)) error {
							return repo.LFSPull(ctx, progress)
						})
				})
			ui.Button(a.L("Fetch")).Key("lfs-fetch").Label("LFS Fetch").
				Disabled(disabled).
				OnClick(func() {
					a.lfsOp("Fetching LFS objects", "Fetched LFS objects",
						func(ctx context.Context, repo *git.Repo, progress func(string)) error {
							return repo.LFSFetch(ctx, progress)
						})
				})
			ui.Button(a.L("Prune…")).Key("lfs-prune-preview").
				Label("Preview LFS prune").
				Disabled(disabled).OnClick(a.previewLFSPrune)
			ui.Button(a.L("Prune")).Key("lfs-prune").Label("Prune LFS objects").
				Disabled(func() bool {
					return disabled() || !a.lfsPruneReady.Get()
				}).OnClick(a.confirmLFSPrune)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Close")).Key("lfs-close").
				OnClick(func() { a.lfsOpen.Set(false) })
		})
	})
	ui.Dialog(a.lfsUnlockOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(func() string {
			return "Force-unlock '" + a.lfsUnlockTarget + "'?"
		}).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Force-unlocking releases the lock even when somebody "+
			"else holds it. They may still be editing the file; their "+
			"next push can then conflict or overwrite yours. Only do "+
			"this when you know the lock is stale.").
			Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("lfs-force-unlock-cancel").
				OnClick(func() { a.lfsUnlockOpen.Set(false) })
			ui.PrimaryButton("Force Unlock").Key("lfs-force-unlock-confirm").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() {
					a.lfsUnlockOpen.Set(false)
					a.doLFSUnlock(a.lfsUnlockTarget, true)
				})
		})
	})
	ui.Dialog(a.lfsContentOpen, func(panel ui.Element) {
		panel.Style(s.Width(860))
		ui.Text(a.lfsContentTitle).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.lfsContentNote).Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(a.lt("Pointer (what git stores)")).
					Style(s.FontSize(12), s.FontWeight(s.Bold))
				ui.TextArea(a.lfsPointerText).Label("LFS pointer text").
					Style(s.Height(300), s.Width(s.Fill))
			})
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(a.lt("Real content (working tree)")).
					Style(s.FontSize(12), s.FontWeight(s.Bold))
				ui.TextArea(a.lfsRealText).Label("LFS real content").
					Style(s.Height(300), s.Width(s.Fill))
			})
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Close")).Key("lfs-content-close").
				OnClick(func() { a.lfsContentOpen.Set(false) })
		})
	})
}

// --- Bisect

// openBisectStart opens Start Bisect… prefilled; good is "" for
// the menu entry, a commit hash from the Log menu.
func (a *App) openBisectStart(good string) {
	if a.busy.Peek() || a.repo == nil || a.bisectState.Peek().Active {
		return
	}
	a.bisectBad.Set("HEAD")
	a.bisectGood.Set(good)
	a.bisectOpen.Set(true)
}

func (a *App) confirmBisectStart() {
	good := strings.TrimSpace(a.bisectGood.Peek())
	bad := strings.TrimSpace(a.bisectBad.Peek())
	if good == "" || a.busy.Peek() || a.repo == nil {
		return
	}
	a.bisectOpen.Set(false)
	repo := a.repo
	a.runOp("Starting bisect", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			state, err := repo.BisectStart(ctx, bad, good)
			if err != nil {
				return opResult{}, err
			}
			return opResult{status: bisectStatusLine(state), selectHead: true}, nil
		})
}

// bisectStatusLine is the one-line session summary the banner and
// the status bar share.
func bisectStatusLine(state git.BisectState) string {
	if state.Done {
		line := "First bad commit " + shortHash(state.FirstBad)
		if state.Current == state.FirstBad && state.Subject != "" {
			line += " '" + state.Subject + "'"
		}
		return line
	}
	return fmt.Sprintf("Bisecting — at %s '%s', ~%d candidate(s), ~%d step(s) left",
		shortHash(state.Current), state.Subject, state.Remaining, state.Steps)
}

func (a *App) doBisectMark(mark string) {
	if a.busy.Peek() || a.repo == nil || !a.bisectState.Peek().Active ||
		a.bisectState.Peek().Done {
		return
	}
	repo := a.repo
	a.runOp("Marking bisect "+mark, writeTimeout,
		func(ctx context.Context) (opResult, error) {
			state, err := repo.BisectMark(ctx, mark)
			if err != nil {
				return opResult{}, err
			}
			status := "Marked " + mark
			if state.Done {
				status = bisectStatusLine(state)
			}
			return opResult{status: status, selectHead: true}, nil
		})
}

// doBisectReset ends the session. No confirm: reset is the safe
// exit — it returns HEAD to where the session started and drops
// only the bisect marks.
func (a *App) doBisectReset() {
	if a.busy.Peek() || a.repo == nil || !a.bisectState.Peek().Active {
		return
	}
	repo := a.repo
	a.runOp("Resetting bisect", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.BisectReset(ctx); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Bisect reset — back where the session started",
				selectHead: true}, nil
		})
}

// bisectBanner is the never-trapped bisect surface, shaped like
// operationBanner: where the search stands, Good/Bad/Skip for the
// checked-out commit, and Reset Bisect always reachable.
func (a *App) bisectBanner() {
	ui.Show(func() bool { return a.bisectState.Get().Active }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), barWrap,
			s.Align(s.Center), s.Background(s.Palette.Surface),
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).
			Children(func() {
				ui.Text(func() string {
					state := a.bisectState.Get()
					if state.Done {
						return bisectStatusLine(state) +
							" — Reset Bisect returns to your branch"
					}
					return bisectStatusLine(state) +
						" — test this commit, then mark it"
				}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
				ui.Box().Style(s.Grow(1))
				markDisabled := func() bool {
					return a.busy.Get() || a.bisectState.Get().Done
				}
				ui.Button(a.L("Good")).Key("bisect-good").Label("Bisect Mark Good").
					Disabled(markDisabled).
					OnClick(func() { a.doBisectMark("good") })
				ui.Button(a.L("Bad")).Key("bisect-bad").Label("Bisect Mark Bad").
					Disabled(markDisabled).
					OnClick(func() { a.doBisectMark("bad") })
				ui.Button(a.L("Skip")).Key("bisect-skip").Label("Bisect Skip").
					Disabled(markDisabled).
					OnClick(func() { a.doBisectMark("skip") })
				ui.Button(a.L("Reset Bisect")).Key("bisect-reset").
					Label("Reset Bisect").
					Disabled(func() bool { return a.busy.Get() }).
					OnClick(a.doBisectReset)
			})
	})
}

func (a *App) bisectDialog() {
	ui.Dialog(a.bisectOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(a.L("Start Bisect")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Binary-searches history for the commit that introduced a "+
			"bug: git checks out a commit halfway between the bad and good "+
			"revisions, you test it and mark it Good or Bad in the banner, "+
			"and the range halves each time. Reset Bisect returns HEAD to "+
			"where you started. Tracked local changes must be committed or "+
			"stashed first.").Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Bad revision:")).Style(s.FontSize(12), muted)
			ui.TextInput(a.bisectBad).Placeholder("HEAD").
				Label("Bad revision").Style(s.Grow(1))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Good revision:")).Style(s.FontSize(12), muted)
			ui.TextInput(a.bisectGood).
				Placeholder("Known-good commit, tag or branch").
				Label("Good revision").Style(s.Grow(1))
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("bisect-cancel").
				OnClick(func() { a.bisectOpen.Set(false) })
			ui.PrimaryButton(a.L("Start Bisect")).Key("bisect-confirm").
				Disabled(func() bool {
					return a.busy.Get() ||
						strings.TrimSpace(a.bisectGood.Get()) == ""
				}).OnClick(a.confirmBisectStart)
		})
	})
}

// --- Reflog

func (a *App) openReflog() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.reflogRef.Set("HEAD")
	a.refreshReflog()
	a.reflogOpen.Set(true)
}

// reflogRefOptions is HEAD plus the local branch names.
func (a *App) reflogRefOptions() []string {
	options := []string{"HEAD"}
	for _, branch := range a.branchList.Peek().Local {
		options = append(options, branch.Name)
	}
	return options
}

func reflogKey(entry git.ReflogEntry) string {
	return entry.Selector + "\x00" + entry.Hash
}

func (a *App) refreshReflog() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	entries, err := a.repo.Reflog(ctx, a.reflogRef.Peek(), 200)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.reflogList.Set(entries)
	a.reflogExpiry.Set(a.repo.ReflogExpiry(ctx))
	if _, ok := a.selectedReflog(); !ok {
		if len(entries) > 0 {
			a.reflogSelected.Set(reflogKey(entries[0]))
		} else {
			a.reflogSelected.Set("")
		}
	}
}

func (a *App) selectedReflog() (git.ReflogEntry, bool) {
	for _, entry := range a.reflogList.Get() {
		if reflogKey(entry) == a.reflogSelected.Get() {
			return entry, true
		}
	}
	return git.ReflogEntry{}, false
}

// reflogCommit is the selected entry as the commit the existing
// checkout/reset/cherry-pick flows act on.
func (a *App) reflogCommit() (git.Commit, bool) {
	entry, ok := a.selectedReflog()
	if !ok {
		return git.Commit{}, false
	}
	return git.Commit{Hash: entry.Hash, Short: entry.Short,
		Subject: entry.Subject}, true
}

func (a *App) reflogDialog() {
	ui.Dialog(a.reflogOpen, func(panel ui.Element) {
		panel.Style(s.Width(780))
		ui.Text(a.lt("Reflog")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Where the ref has been, newest first (200 entries shown). "+
			"Recovering is a checkout, reset or cherry-pick of the entry.").
			Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Ref:")).Style(s.FontSize(12), muted)
			ui.Select(a.reflogRef, a.reflogRefOptions).Label("Reflog ref")
			ui.Text(a.reflogExpiry).Style(s.FontSize(11), muted, s.Grow(1))
		})
		ui.Show(func() bool { return len(a.reflogList.Get()) == 0 }, func() {
			ui.Text(a.lt("No reflog entries for this ref.")).
				Style(s.FontSize(12), muted)
		})
		ui.List(a.reflogList, reflogKey,
			func(entry git.ReflogEntry, _ ui.ListRow) {
				ui.Row().Style(s.Height(26), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if a.reflogSelected.Get() == reflogKey(entry) {
							return "▸"
						}
						return " "
					}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
					ui.Button(entry.Selector).Key("reflog-row-" + reflogKey(entry)).
						Label("Select reflog entry " + entry.Selector).
						OnClick(func() { a.reflogSelected.Set(reflogKey(entry)) })
					ui.Text(entry.Short).Style(s.FontSize(11), muted, oneLine)
					ui.Text(entry.Action).Style(s.FontSize(11),
						s.TextColor(s.Palette.Accent), oneLine)
					ui.Text(entry.Subject).
						Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(entry.Date.Local().Format("2006-01-02 15:04")).
						Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(26).Label("Reflog entries").
			Style(s.Height(220), s.Width(s.Fill))
		ui.Show(func() bool { return a.opState.Get() != "" }, func() {
			ui.Text(func() string {
				return "A " + a.opState.Get() + " is in progress — Continue " +
					"or Abort it before recovering from the reflog."
			}).Style(s.FontSize(11), s.TextColor(s.Palette.Accent))
		})
		mutating := func() bool {
			_, ok := a.selectedReflog()
			return !ok || a.busy.Get() || a.opState.Get() != ""
		}
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Checkout Revision…")).Key("reflog-checkout").
				Label("Checkout reflog revision").
				Disabled(mutating).
				OnClick(func() {
					if c, ok := a.reflogCommit(); ok {
						a.reflogOpen.Set(false)
						a.openCheckoutRevision(c)
					}
				})
			ui.Button(a.L("Reset Current Branch to Here…")).Key("reflog-reset").
				Label("Reset current branch to reflog entry").
				Disabled(mutating).
				OnClick(func() {
					if c, ok := a.reflogCommit(); ok {
						a.reflogOpen.Set(false)
						a.openReset(c)
					}
				})
			ui.Button(a.L("Cherry-Pick")).Key("reflog-pick").
				Label("Cherry-pick reflog entry").
				Disabled(mutating).
				OnClick(func() {
					if c, ok := a.reflogCommit(); ok {
						a.reflogOpen.Set(false)
						a.startPick("cherry-pick", []git.Commit{c})
					}
				})
			ui.Button(a.L("Copy Hash")).Key("reflog-copy").
				Label("Copy reflog hash").
				Disabled(func() bool {
					_, ok := a.selectedReflog()
					return !ok
				}).OnClick(func() {
				if c, ok := a.reflogCommit(); ok {
					a.copyRevisions([]git.Commit{c})
				}
			})
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Close")).Key("reflog-close").
				OnClick(func() { a.reflogOpen.Set(false) })
		})
	})
}
