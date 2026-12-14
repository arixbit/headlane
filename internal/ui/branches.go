package mainpage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The Branches popup, Rebased/IntelliJ shape: the top-bar branch
// button opens it, a search field filters, Favourites / Recent /
// Local Branches / Remote Branches sections list branches (locals
// optionally grouped by prefix; see branches_gaps.go), and each branch carries
// its operations as a submenu — Checkout, New Branch from…,
// Compare with Current, Show Diff with Working Tree, Rename…,
// Delete…, Merge into Current, Rebase Current onto…. The two
// comparisons are read-only editor tabs (logops.go): tip
// against the current tip, or against the
// working tree with uncommitted changes included. Remote checkout
// creates the tracking local branch. Nothing here stashes, discards
// or forces silently: a dirty-tree refusal is git's error in the
// banner, an unmerged delete asks again before forcing, and a
// conflicting merge/rebase stays in progress under a Continue/Abort
// banner until the user decides.

// branchesMenu builds the popup. It runs when the menu opens and
// again as the signals it reads change, so typing in the search
// field filters the branches below it live.
func (a *App) branchesMenu(m *ui.Menu) {
	m.MaxWidth(440)
	// Favourite/grouping toggles live in plain settings fields;
	// this subscription rebuilds the popup when they flip.
	_ = a.branchGaps().version.Get()
	_ = a.presRev.Get() // presentation settings (branch sort) rebuild too
	query := strings.ToLower(strings.TrimSpace(a.branchQuery.Get()))
	match := func(name string) bool {
		return query == "" || strings.Contains(strings.ToLower(name), query)
	}
	list := a.branchList.Get()
	current := a.currentBranch()

	m.Item("Search branches").ID("branch-search").Content(func(ui.MenuItemContent) {
		ui.SearchField(a.branchQuery).Placeholder("Search branches").
			Label("Search branches").Style(s.Width(340), s.Height(30), s.Shrink(1), s.MinWidth(160))
	})
	m.Item("Commit…").ID("branch-commit").Disabled(a.repo == nil || a.busy.Peek()).OnClick(a.focusCommitMessage)
	m.Separator()
	m.Item("New Branch…").ID("branch-new").OnClick(func() { a.openNewBranch("") })
	m.Item("Fetch").ID("branch-fetch").
		Disabled(a.repo == nil || a.busy.Peek()).
		Tooltip("Fetch all remotes (remote-tracking refs only)").
		OnClick(a.doFetch)
	m.Separator()
	m.Item("Group by Prefix").ID("branch-group-prefix").
		Checked(a.settings.BranchGroupByPrefix).
		Tooltip("Group local branches under feature/, bugfix/, …").
		OnClick(a.toggleGroupByPrefix)
	m.Item("Delete Merged Branches…").ID("branch-delete-merged").
		Disabled(a.repo == nil || a.busy.Peek()).
		Tooltip("Delete local branches fully merged into the current branch").
		OnClick(a.openDeleteMerged)

	var favourites []git.Branch
	for _, b := range favouriteBranches(list, a.settings.Favourites(a.repoRoot())) {
		if match(b.Name) {
			favourites = append(favourites, b)
		}
	}
	if len(favourites) > 0 {
		m.Separator()
		m.Item("Favourites").ID("hdr-favourites").Disabled(true)
		for _, b := range favourites {
			a.localBranchItem(m, b, current, "fav:")
		}
	}

	var recent []string
	for _, name := range list.Recent {
		if match(name) {
			recent = append(recent, name)
		}
	}
	if len(recent) > 0 {
		m.Separator()
		m.Item("Recent").ID("hdr-recent").Disabled(true)
		for _, name := range recent {
			if b, ok := findLocal(list, name); ok {
				a.localBranchItem(m, b, current, "recent:")
			}
		}
	}

	var locals []git.Branch
	for _, b := range list.Local {
		if match(b.Name) {
			locals = append(locals, b)
		}
	}
	// Presentation setting: order the local list (Recent keeps
	// git's recent-first order; see config.SortBranchNames).
	if a.settings.BranchSort != "" {
		names := make([]string, len(locals))
		byName := make(map[string]git.Branch, len(locals))
		for i, b := range locals {
			names[i] = b.Name
			byName[b.Name] = b
		}
		locals = locals[:0]
		for _, name := range config.SortBranchNames(names, a.settings.BranchSort) {
			locals = append(locals, byName[name])
		}
	}
	if len(locals) > 0 {
		m.Separator()
		m.Item("Local Branches").ID("hdr-local").Disabled(true)
		if a.settings.BranchGroupByPrefix {
			for _, group := range groupBranches(locals) {
				if group.Prefix != "" {
					m.Item(group.Prefix + "/").
						ID("hdr-local-" + group.Prefix).Disabled(true)
				}
				for _, b := range group.Branches {
					a.localBranchItem(m, b, current, "local:")
				}
			}
		} else {
			for _, b := range locals {
				a.localBranchItem(m, b, current, "local:")
			}
		}
	}

	var remotes []git.RemoteBranch
	for _, rb := range list.Remote {
		if match(rb.Name) {
			remotes = append(remotes, rb)
		}
	}
	if len(remotes) > 0 {
		m.Separator()
		m.Item("Remote Branches").ID("hdr-remote").Disabled(true)
		remote := ""
		for _, rb := range remotes {
			if rb.Remote != remote {
				remote = rb.Remote
				m.Item(remote).ID("hdr-remote-" + remote).Disabled(true)
			}
			a.remoteBranchItem(m, rb, current)
		}
	}
	if len(favourites)+len(recent)+len(locals)+len(remotes) == 0 {
		m.Separator()
		m.Item("No branches match").ID("branch-none").Disabled(true)
	}
}

func findLocal(list git.BranchList, name string) (git.Branch, bool) {
	for _, b := range list.Local {
		if b.Name == name {
			return b, true
		}
	}
	return git.Branch{}, false
}

func (a *App) currentBranch() string {
	for _, b := range a.branchList.Peek().Local {
		if b.Current {
			return b.Name
		}
	}
	return ""
}

// trackingLabel is the upstream note beside a local branch:
// "origin/main ↑1 ↓2", "origin/main (gone)", or "".
func trackingLabel(b git.Branch) string {
	if b.Upstream == "" {
		return ""
	}
	if b.UpstreamGone {
		return b.Upstream + " (gone)"
	}
	label := b.Upstream
	if b.Ahead > 0 {
		label += fmt.Sprintf(" ↑%d", b.Ahead)
	}
	if b.Behind > 0 {
		label += fmt.Sprintf(" ↓%d", b.Behind)
	}
	return label
}

// localBranchOps is one local branch's operations, shared by
// the Branches popup submenu and the Log Branches pane context
// menu so both entries offer exactly the same actions.
func (a *App) localBranchOps(sub *ui.Menu, b git.Branch, current, idPrefix string) {
	sub.Item("Checkout").ID(idPrefix + b.Name + ":checkout").
		Disabled(b.Current).
		OnClick(func() { a.doCheckout(b.Name) })
	sub.Item("New Branch from '" + b.Name + "'…").
		ID(idPrefix + b.Name + ":new").
		OnClick(func() { a.openNewBranch(b.Name) })
	sub.Item("Compare with Current").ID(idPrefix + b.Name + ":compare").
		Disabled(b.Current).
		Tooltip(compareCurrentTooltip(b.Current)).
		OnClick(func() {
			a.enterBranchCompare("refs/heads/"+b.Name, b.Name, false)
		})
	sub.Item("Show Diff with Working Tree").
		ID(idPrefix + b.Name + ":diff-worktree").
		OnClick(func() {
			a.enterBranchCompare("refs/heads/"+b.Name, b.Name, true)
		})
	sub.Separator()
	sub.Item(rebaseLabel(b.Name, current)).ID(idPrefix + b.Name + ":rebase").
		Disabled(b.Current || current == "").
		OnClick(func() { a.doRebase(b.Name) })
	sub.Item(mergeLabel(b.Name, current)).ID(idPrefix + b.Name + ":merge").
		Disabled(b.Current || current == "").
		OnClick(func() { a.doMerge(b.Name) })
	sub.Separator()
	sub.Item("Rename…").ID(idPrefix + b.Name + ":rename").
		OnClick(func() { a.openRename(b.Name) })
	sub.Item("Delete…").ID(idPrefix + b.Name + ":delete").Danger().
		Disabled(b.Current).
		Tooltip(deleteTooltip(b.Current)).
		OnClick(func() { a.openDelete(b.Name, false) })
	sub.Separator()
	sub.Item("Update (ff-only)").ID(idPrefix + b.Name + ":update-ff").
		Disabled(b.Current || b.Upstream == "" || b.UpstreamGone).
		Tooltip(updateFFTooltip(b)).
		OnClick(func() { a.doUpdateBranchFF(b) })
	sub.Separator()
	favLabel := "Add to Favourites"
	if isFavourite(a.settings.Favourites(a.repoRoot()), b.Name) {
		favLabel = "Remove from Favourites"
	}
	sub.Item(favLabel).ID(idPrefix + b.Name + ":favourite").
		OnClick(func() { a.toggleFavourite(b.Name) })
}

func (a *App) localBranchItem(m *ui.Menu, b git.Branch, current, idPrefix string) {
	item := m.Submenu(b.Name, func(sub *ui.Menu) {
		a.localBranchOps(sub, b, current, idPrefix)
	})
	item.ID(idPrefix + b.Name).Checked(b.Current)
	label := trackingLabel(b)
	if isFavourite(a.settings.Favourites(a.repoRoot()), b.Name) {
		if label != "" {
			label = "★ " + label
		} else {
			label = "★"
		}
	}
	if label != "" {
		item.Trailing(label)
	}
}

// remoteBranchOps is one remote branch's operations, shared by
// the popup and the Branches pane.
func (a *App) remoteBranchOps(sub *ui.Menu, rb git.RemoteBranch, current string) {
	sub.Item("Checkout").ID("remote:" + rb.Name + ":checkout").
		Tooltip("Creates local branch '" + rb.Short + "' tracking " + rb.Name).
		OnClick(func() { a.doCheckoutRemote(rb) })
	sub.Item("New Branch from '" + rb.Name + "'…").
		ID("remote:" + rb.Name + ":new").
		OnClick(func() { a.openNewBranch(rb.Name) })
	sub.Item("Compare with Current").ID("remote:" + rb.Name + ":compare").
		OnClick(func() {
			a.enterBranchCompare("refs/remotes/"+rb.Name, rb.Name, false)
		})
	sub.Item("Show Diff with Working Tree").
		ID("remote:" + rb.Name + ":diff-worktree").
		OnClick(func() {
			a.enterBranchCompare("refs/remotes/"+rb.Name, rb.Name, true)
		})
	sub.Separator()
	sub.Item(mergeLabel(rb.Name, current)).ID("remote:" + rb.Name + ":merge").
		Disabled(current == "").
		OnClick(func() { a.doMerge(rb.Name) })
	sub.Item(rebaseLabel(rb.Name, current)).ID("remote:" + rb.Name + ":rebase").
		Disabled(current == "").
		OnClick(func() { a.doRebase(rb.Name) })
	sub.Separator()
	sub.Item("Delete Remote Branch…").ID("remote:" + rb.Name + ":delete-remote").
		Danger().Tooltip("Deletes '" + rb.Short + "' on '" + rb.Remote + "' itself").
		OnClick(func() { a.openDeleteRemote(rb) })
}

func (a *App) remoteBranchItem(m *ui.Menu, rb git.RemoteBranch, current string) {
	m.Submenu(rb.Name, func(sub *ui.Menu) {
		a.remoteBranchOps(sub, rb, current)
	}).ID("remote:" + rb.Name)
}

func compareCurrentTooltip(current bool) string {
	if current {
		return "This is the current branch"
	}
	return ""
}

func deleteTooltip(current bool) string {
	if current {
		return "The current branch cannot be deleted"
	}
	return ""
}

func mergeLabel(name, current string) string {
	if current == "" {
		return "Merge '" + name + "' into Current"
	}
	return "Merge '" + name + "' into '" + current + "'"
}

func rebaseLabel(name, current string) string {
	if current == "" {
		return "Rebase Current onto '" + name + "'"
	}
	return "Rebase '" + current + "' onto '" + name + "'"
}

// --- operations: every one reloads the whole repository and lands
// selection on HEAD, success or failure (runOp's contract).

func (a *App) doCheckout(name string) {
	a.attemptCheckout(git.CheckoutTarget{
		Kind: git.CheckoutLocalBranch, Name: name}, "")
}

func (a *App) doCheckoutRemote(rb git.RemoteBranch) {
	a.attemptCheckout(git.CheckoutTarget{
		Kind: git.CheckoutRemoteBranch, Remote: rb}, "")
}

func (a *App) openNewBranch(from string) {
	a.newBranchFrom = from
	a.newBranchFromLabel = ""
	a.newBranchName.Set("")
	a.newBranchOut.Set(true)
	a.newBranchOpen.Set(true)
}

func (a *App) doNewBranch() {
	name := strings.TrimSpace(a.newBranchName.Peek())
	if name == "" {
		return
	}
	from, checkout := a.newBranchFrom, a.newBranchOut.Peek()
	a.newBranchOpen.Set(false)
	if checkout {
		a.attemptCheckout(git.CheckoutTarget{
			Kind: git.CheckoutNewBranch, Name: name, StartPoint: from}, "")
		return
	}
	repo := a.repo
	a.runOp("Creating branch "+name, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.NewBranch(ctx, name, from, checkout); err != nil {
			return opResult{}, err
		}
		status := "Created branch " + name
		if checkout {
			status = "Checked out new branch " + name
		}
		return opResult{status: status, selectHead: true}, nil
	})
}

func (a *App) openRename(name string) {
	a.renameFrom = name
	a.renameUnset.Set(false)
	a.renameName.Set(name)
	a.renameOpen.Set(true)
}

func (a *App) doRename() {
	name := strings.TrimSpace(a.renameName.Peek())
	unset := a.renameUnset.Peek()
	if name == "" || (name == a.renameFrom && !unset) {
		a.renameOpen.Set(false)
		return
	}
	from := a.renameFrom
	a.renameOpen.Set(false)
	repo := a.repo
	a.runOp("Renaming branch", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.RenameBranchWithUpstream(ctx, from, name, unset); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Renamed " + from + " to " + name, selectHead: true,
			after: func(error) bool { a.renameFavourite(from, name); return false }}, nil
	})
}

func (a *App) openDelete(name string, force bool) {
	a.deleteName = name
	a.deleteForce = force
	// Confirmation off in Settings: safe delete runs at once.
	// A force delete (unmerged) still confirms — that ask is
	// about data loss git refused, not routine confirmation.
	if !force && !a.d5s().settings.ConfirmDeleteBranch {
		a.doDelete()
		return
	}
	a.deleteOpen.Set(true)
}

// doDelete runs the confirmed delete. A safe delete refused for an
// unmerged branch reopens the confirm as the force-delete ask —
// never a silent -D.
func (a *App) doDelete() {
	name, force := a.deleteName, a.deleteForce
	if a.protectedBlocked(name) {
		a.errMsg.Set(a.protectedBlockNote(name))
		return
	}
	repo := a.repo
	a.runOp("Deleting branch "+name, writeTimeout, func(ctx context.Context) (opResult, error) {
		err := repo.DeleteBranch(ctx, name, force)
		if err != nil {
			return opResult{after: func(err error) bool {
				if errors.Is(err, git.ErrBranchNotMerged) {
					a.openDelete(name, true)
					return true
				}
				return false
			}}, err
		}
		return opResult{status: "Deleted branch " + name, selectHead: true,
			after: func(error) bool { a.dropFavourites([]string{name}); return false }}, nil
	})
}

func (a *App) doMerge(name string) {
	repo := a.repo
	a.runOp("Merging "+name, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.MergeBranch(ctx, name); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Merged " + name, selectHead: true}, nil
	})
}

func (a *App) doRebase(name string) {
	repo := a.repo
	a.runOp("Rebasing onto "+name, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.RebaseOnto(ctx, name); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Rebased onto " + name, selectHead: true}, nil
	})
}

func (a *App) doAbortOperation() {
	repo := a.repo
	a.runOp("Aborting", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.AbortOperation(ctx); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Aborted", selectHead: true}, nil
	})
}

func (a *App) doContinueOperation() {
	repo := a.repo
	a.runOp("Continuing", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.ContinueOperation(ctx); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Continued", selectHead: true}, nil
	})
}

// operationBanner is the never-trapped surface: while a merge,
// rebase, cherry-pick or revert is in progress it says so, counts
// the conflicts, and offers Continue (once resolved) and Abort.
func (a *App) operationBanner() {
	ui.Show(func() bool { return a.opState.Get() != "" }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center), barWrap,
			s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border),
			s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(func() string {
				op := a.opState.Get()
				name := map[string]string{
					"merge": "Merge", "rebase": "Rebase",
					"cherry-pick": "Cherry-pick", "revert": "Revert",
				}[op]
				if name == "" {
					name = op
				}
				label := name + " in progress"
				if n := a.conflictCount(); n > 0 {
					return fmt.Sprintf("%s — %d conflicted file(s); Resolve Conflicts… opens the merge tool, then Continue, or Abort", label, n)
				}
				if detail := a.opDetail.Get(); strings.HasPrefix(detail, "edit\x00") {
					return fmt.Sprintf(
						"Rebase stopped for editing at '%s' — make your changes, check (stage) them, then Continue to amend and proceed, or Abort",
						strings.TrimPrefix(detail, "edit\x00"))
				}
				if a.opDetail.Get() == "break\x00" {
					return "Rebase stopped to apply a message edit — Continue to proceed, or Abort"
				}
				return label + " — conflicts resolved; Continue to finish, or Abort"
			}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
			ui.Box().Style(s.Grow(1))
			ui.Show(func() bool { return a.conflictCount() > 0 }, func() {
				ui.PrimaryButton(a.lt("Resolve Conflicts…")).Key("op-resolve").
					Disabled(func() bool { return a.busy.Get() }).
					OnClick(a.openConflicts)
			})
			ui.Button(a.lt("Continue")).Key("op-continue").
				Disabled(func() bool { return a.busy.Get() || a.conflictCount() > 0 }).
				OnClick(a.doContinueOperation)
			ui.Button(a.lt("Abort")).Key("op-abort").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.doAbortOperation)
		})
	})
}

// branchDialogs are the New Branch and Rename dialogs (IntelliJ's:
// name field, checkout checkbox on New) and the Delete confirm.
func (a *App) branchDialogs() {
	ui.Dialog(a.newBranchOpen, func(panel ui.Element) {
		panel.Style(s.Width(380))
		ui.Text(a.L("New Branch")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			if a.newBranchFromLabel != "" {
				return a.newBranchFromLabel
			}
			if a.newBranchFrom == "" {
				return "From current HEAD (" + a.branchLabel.Get() + ")"
			}
			return "From '" + a.newBranchFrom + "'"
		}).Style(s.FontSize(12), muted)
		ui.TextInput(a.newBranchName).Placeholder("Branch name").
			OnSubmit(a.doNewBranch).Label("Branch name")
		ui.Checkbox(a.newBranchOut, a.L("Checkout branch")).Label("Checkout branch")
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("new-branch-cancel").
				OnClick(func() { a.newBranchOpen.Set(false) })
			ui.PrimaryButton(a.L("Create")).Key("new-branch-create").
				Disabled(func() bool {
					return strings.TrimSpace(a.newBranchName.Get()) == ""
				}).OnClick(a.doNewBranch)
		})
	})
	ui.Dialog(a.renameOpen, func(panel ui.Element) {
		panel.Style(s.Width(380))
		ui.Text(a.L("Rename Branch")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.TextInput(a.renameName).Placeholder("Branch name").
			OnSubmit(a.doRename).Label("New branch name")
		ui.Checkbox(a.renameUnset, a.L("Unset upstream")).Label("Unset upstream")
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("rename-cancel").
				OnClick(func() { a.renameOpen.Set(false) })
			ui.PrimaryButton(a.L("Rename")).Key("rename-ok").
				Disabled(func() bool {
					return strings.TrimSpace(a.renameName.Get()) == ""
				}).OnClick(a.doRename)
		})
	})
	ui.AlertDialog(a.deleteOpen,
		func() string {
			if a.deleteForce {
				return "Delete unmerged branch '" + a.deleteName + "'?"
			}
			return "Delete branch '" + a.deleteName + "'?"
		},
		func() string {
			warning := a.protectedWarning(a.deleteName)
			if a.deleteForce {
				return warning + "It is not fully merged. Its commits will no longer be reachable from any branch."
			}
			return warning
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Delete", Destructive: true, OnClick: a.doDelete})
	a.mergedDeleteDialogs()
}
