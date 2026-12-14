package mainpage

import (
	"context"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The Push… and Update Project… dialogs, Rebased/IntelliJ shape,
// plus Fetch in the top bar where IntelliJ's Git actions put it.
//
// Push… shows the current branch, an editable remote and target
// branch, and the commits the push would send; setting the
// upstream is a visible checkbox (on by default exactly when there
// is no upstream or the target differs from it), Push Tags is
// IntelliJ's None / All / Current Branch choice, and Force Push…
// is its own button behind a warning confirm — --force-with-lease
// only, never the default, never bare --force. Cancel does
// nothing. A rejected push closes the dialog and lands git's error
// in the banner with the local branch untouched; reopening Push…
// recomputes the picture.
//
// Commit and Push… commits first, then opens this same dialog. If
// the push is cancelled or fails, the message says the commit
// landed and is local only — never silence, never a double commit.
//
// Update Project… offers Merge or Rebase (the default from
// Settings, and the last choice persisted back there, as IntelliJ
// does), shows the upstream
// and ahead/behind, and warns about local changes without stashing
// or discarding them: if the update would overwrite them, git
// refuses verbatim. Conflicts land in the existing Continue/Abort
// banner. Fetch updates remote-tracking refs only.

// openPush loads the dialog state from the repository and opens it.
func (a *App) openPush() { a.openPushDialog("") }

// openPushAfterCommit is Commit and Push…'s second half: the commit
// has landed, hash says which, and the dialog decides its push.
func (a *App) openPushAfterCommit(hash string) { a.openPushDialog(hash) }

func (a *App) openPushDialog(committed string) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	info, err := a.repo.PushInfo(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.pushInfo = info
	a.pushCommitted = committed
	a.pushUpstreamTouched = false
	names := make([]string, len(info.Remotes))
	for i, remote := range info.Remotes {
		names[i] = remote.Name
	}
	a.pushRemoteNames.Set(names)
	a.pushRemote.Set(info.DefaultRemote)
	a.pushBranch.Set(info.DefaultBranch)
	a.pushTags.Set(pushTagsDefault(a.d5s().settings.PushTagsDefault))
	a.refreshPushPreview()
	a.pushOpen.Set(true)
}

// refreshPushPreview recomputes the commit list, the note, and the
// set-upstream default for the dialog's current target. It runs on
// open and as the target is edited (a Watch in View); local git
// reads only, never the network.
func (a *App) refreshPushPreview() {
	info := a.pushInfo
	remote, branch := a.pushRemote.Peek(), strings.TrimSpace(a.pushBranch.Peek())
	if !a.pushUpstreamTouched {
		a.pushSetUpstream.Set(a.d5s().settings.PushSetUpstreamDefault ||
			!info.HasUpstream() ||
			remote != info.UpstreamRemote || branch != info.UpstreamBranch)
	}
	a.pushPreviewErr = false
	switch {
	case info.Branch == "" || info.Head == "":
		a.pushCommits.Set(nil)
		a.pushNote.Set("No current branch (detached HEAD or no commits yet) — nothing to push.")
		return
	case len(info.Remotes) == 0:
		a.pushCommits.Set(nil)
		a.pushNote.Set("No remotes defined for this repository.")
		return
	case !validBranchName(branch):
		a.pushCommits.Set(nil)
		a.pushNote.Set("Type a valid remote branch name.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	preview, err := a.repo.PreviewPush(ctx, remote, branch)
	if err != nil {
		a.pushPreviewErr = true
		a.pushCommits.Set(nil)
		a.pushNote.Set(err.Error())
		return
	}
	a.pushPreviewErr = false
	a.pushPreview = preview
	a.pushCommits.Set(preview.Commits)
	target := remote + "/" + branch
	switch {
	case !preview.TargetExists:
		a.pushNote.Set(fmt.Sprintf(
			"New branch on %s — %d commit(s) the remote has not seen.",
			remote, len(preview.Commits)))
	case preview.Behind > 0:
		a.pushNote.Set(fmt.Sprintf(
			"%s has %d commit(s) you don't have — a plain push will likely be rejected. Update first, or Force Push….",
			target, preview.Behind))
	case len(preview.Commits) == 0:
		a.pushNote.Set("Nothing to push: up to date with " + target + ".")
	default:
		a.pushNote.Set(fmt.Sprintf("%d commit(s) to push to %s.",
			len(preview.Commits), target))
	}
}

// pushTargetValid is whether the dialog's Push button can run: a
// branch, a remote, a valid target name, and something to send
// (commits, a new target branch, or tags).
func (a *App) pushTargetValid() bool {
	info := a.pushInfo
	if info.Branch == "" || info.Head == "" || len(info.Remotes) == 0 {
		return false
	}
	if a.pushRemote.Get() == "" || a.pushPreviewErr ||
		!validBranchName(strings.TrimSpace(a.pushBranch.Get())) {
		return false
	}
	if a.pushPreview.TargetExists && len(a.pushCommits.Get()) == 0 &&
		a.pushTags.Get() == string(git.PushTagsNone) {
		return false
	}
	return true
}

// validBranchName mirrors git check-ref-format closely enough to
// disable the button while typing; the engine checks authoritatively
// before anything runs.
func validBranchName(name string) bool {
	if name == "" || name == "@" || strings.HasPrefix(name, "-") ||
		strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") ||
		strings.HasSuffix(name, ".lock") || strings.Contains(name, "..") ||
		strings.Contains(name, "@{") || strings.Contains(name, "//") {
		return false
	}
	for _, c := range name {
		if c <= ' ' || strings.ContainsRune("~^:?*[\\", c) {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

// cancelPush closes the dialog doing nothing — except say so when a
// commit is waiting on it.
func (a *App) cancelPush() {
	a.pushOpen.Set(false)
	a.forceOpen.Set(false)
	if a.pushCommitted != "" {
		a.errMsg.Set(fmt.Sprintf(
			"Committed %s, but push was cancelled — the commit is local only.",
			shortHash(a.pushCommitted)))
		a.pushCommitted = ""
	}
}

// confirmPush runs the dialog's push (force only from the Force
// Push… confirm). The dialog closes and the push runs off the UI
// thread like every write operation; a rejection is git's error in
// the banner, with the committed-but-not-pushed honesty preserved.
func (a *App) confirmPush(force bool) {
	if a.busy.Peek() || a.repo == nil || !a.pushTargetValid() {
		return
	}
	if force && a.protectedBlocked(strings.TrimSpace(a.pushBranch.Peek())) {
		a.errMsg.Set(a.protectedBlockNote(strings.TrimSpace(a.pushBranch.Peek())))
		return
	}
	target := git.PushTarget{
		Remote:         a.pushRemote.Peek(),
		Branch:         strings.TrimSpace(a.pushBranch.Peek()),
		SetUpstream:    a.pushSetUpstream.Peek(),
		ForceWithLease: force,
		Tags:           git.PushTags(a.pushTags.Peek()),
	}
	committed := a.pushCommitted
	a.pushCommitted = ""
	a.pushOpen.Set(false)
	a.forceOpen.Set(false)
	repo := a.repo
	name := "Pushing"
	if force {
		name = "Force pushing"
	}
	a.runOp(name, remoteTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.PushTo(ctx, target); err != nil {
			// Non-fast-forward: IntelliJ offers Update then retry.
			// Never auto-force; the dialog decides.
			if !force && git.IsPushRejected(err) {
				return opResult{selectHead: committed != "",
					after: func(error) bool {
						a.offerPushRejected(target, committed, err)
						return true
					}}, err
			}
			if committed != "" {
				return opResult{selectHead: true}, fmt.Errorf(
					"committed %s, but push failed: %w", shortHash(committed), err)
			}
			return opResult{}, err
		}
		status := "Pushed to " + target.Remote + "/" + target.Branch
		if committed != "" {
			status = "Committed " + shortHash(committed) + " and pushed"
		}
		return opResult{status: status, selectHead: committed != ""}, nil
	})
}

// doCommitAndPush commits, then routes through the Push dialog —
// IntelliJ's behavior. The commit message is spent once the commit
// lands, whatever the dialog then decides.
func (a *App) doCommitAndPush() {
	if ok, _ := a.commitState(); !ok {
		return
	}
	repo, message := a.repo, a.msg.Peek()
	include := a.activePaths()
	activeID := a.clState.ActiveID
	opts := a.commitOptions()
	a.runOp("Committing", writeTimeout, func(ctx context.Context) (opResult, error) {
		hash, err := repo.CommitScopedWithOptions(ctx, message, include, opts)
		if err != nil {
			return opResult{}, err
		}
		return opResult{
			status: "Committed " + shortHash(hash), clearMsg: true,
			selectHead: true, committed: hash,
			after: func(err error) bool {
				if err == nil {
					a.clState.SetMessage(activeID, "")
					a.saveChangelists()
					a.afterCommitLanded()
					a.openPushAfterCommit(hash)
				}
				return err == nil
			},
		}, nil
	})
}

// openUpdate loads the Update dialog state: upstream, ahead/behind,
// and how much local work is in the tree.
func (a *App) openUpdate() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	sync, err := a.repo.Sync(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.updateSync = sync
	branch := a.currentBranch()
	switch {
	case branch == "":
		a.updateNote.Set("No current branch (detached HEAD or no commits yet) — nothing to update.")
	case !sync.HasUpstream():
		a.updateNote.Set(fmt.Sprintf(
			"'%s' has no upstream — push it first (Push… can set the upstream), then update.", branch))
	default:
		note := fmt.Sprintf("'%s' tracks %s (↑%d ↓%d).",
			branch, sync.Upstream, sync.Ahead, sync.Behind)
		if dirty := len(a.tracked.Peek()) + len(a.untracked.Peek()); dirty > 0 {
			note += fmt.Sprintf(
				" %d local change(s) in the working tree: they are not stashed or discarded — if the update would overwrite them, git will refuse.",
				dirty)
		}
		a.updateNote.Set(note)
	}
	a.updateOpen.Set(true)
}

// confirmUpdate runs the chosen update. Conflicts reload into the
// Continue/Abort banner via runOp's unconditional reload.
func (a *App) confirmUpdate() {
	if a.busy.Peek() || a.repo == nil || !a.updateSync.HasUpstream() {
		return
	}
	method := git.UpdateMethod(a.updateMethod.Peek())
	a.updateOpen.Set(false)
	// IntelliJ remembers the last update method; so does Headlane,
	// in Settings rather than only for the session.
	if a.settings.UpdateMethod != string(method) {
		a.settings.UpdateMethod = string(method)
		a.saveSettings()
	}
	repo := a.repo
	a.runOp("Updating", remoteTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.PullWith(ctx, method); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Updated (" + string(method) + ")",
			selectHead: true}, nil
	})
}

// doFetch is the top-bar Fetch: remote-tracking refs only, then the
// usual reload makes Log, branches and ahead/behind current.
func (a *App) doFetch() { a.doFetchWithStatus("Fetched") }

// doFetchWithStatus is doFetch with the completion status named
// by the caller (auto-fetch says "Auto-fetched" so the status
// bar never implies the user pressed Fetch).
func (a *App) doFetchWithStatus(status string) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	repo := a.repo
	a.runOp("Fetching", remoteTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.Fetch(ctx); err != nil {
			return opResult{}, err
		}
		return opResult{status: status, after: func(error) bool {
			a.maybeRefreshCommitGraph()
			return false
		}}, nil
	})
}

// syncDialogs are the Push…, Force Push confirm and Update Project…
// dialogs.
func (a *App) syncDialogs() {
	ui.Dialog(a.pushOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(func() string { return a.L("Push Commits") + " to " + a.project.Get() }).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Show(func() bool { return a.pushCommitted != "" }, func() {
			ui.Text(func() string {
				return "Committed " + shortHash(a.pushCommitted) + ". Push it now?"
			}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				if a.pushInfo.Branch == "" {
					return "(no branch)"
				}
				return a.pushInfo.Branch
			}).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine)
			ui.Text("→").Style(s.FontSize(12), muted)
			ui.Show(func() bool { return len(a.pushInfo.Remotes) == 0 }, func() {
				ui.Button(a.L("Define Remote…")).Key("push-define-remote").
					Label("Define Remote").
					OnClick(func() { a.openDefineRemote(true) })
			}, func() {
				ui.Select(a.pushRemote, func() []string {
					return a.pushRemoteNames.Get()
				}).Label("Remote")
				ui.Text("/").Style(s.FontSize(12), muted)
				ui.TextInput(a.pushBranch).Placeholder("Remote branch").
					Label("Remote branch").Style(s.Grow(1))
			})
		})
		ui.Text(a.pushNote).Style(s.FontSize(12), muted)
		ui.List(a.pushCommits, func(c git.Commit) string { return c.Hash },
			func(c git.Commit, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(c.Short).Style(s.FontSize(11), muted, oneLine)
					ui.Text(c.Subject).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(c.Author).Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(24).Label("Commits to push").
			Style(s.Height(168), s.Width(s.Fill))
		ui.Show(func() bool { return len(a.pushInfo.Remotes) > 0 }, func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Checkbox(a.pushSetUpstream, "").Label("Set upstream").
					OnClick(func() {
						a.pushUpstreamTouched = true
						a.pushSetUpstream.Set(!a.pushSetUpstream.Peek())
					})
				ui.Text(func() string {
					return "Set upstream to " + a.pushRemote.Get() + "/" +
						strings.TrimSpace(a.pushBranch.Get())
				}).Style(s.FontSize(12), oneLine)
			})
		})
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text(a.L("Push tags:")).Style(s.FontSize(12), muted)
			ui.RadioGroup(func() {
				ui.Radio(a.pushTags, string(git.PushTagsNone), "None").
					Label("Push tags none")
				ui.Radio(a.pushTags, string(git.PushTagsAll), "All").
					Label("Push tags all")
				ui.Radio(a.pushTags, string(git.PushTagsCurrent), "Current branch").
					Label("Push tags current branch")
			})
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Cancel")).Key("push-cancel").OnClick(a.cancelPush)
			push := ui.PrimarySplitButton(a.L("Push"))
			push.Button.Key("push-confirm").Label("Push").
				Disabled(func() bool { return a.busy.Get() || !a.pushTargetValid() }).
				OnClick(func() { a.confirmPush(false) })
			push.Arrow.Label("Push options").Disabled(func() bool {
				return a.busy.Get() || len(a.pushInfo.Remotes) == 0 || a.pushInfo.Branch == "" || !validBranchName(strings.TrimSpace(a.pushBranch.Get()))
			}).PopoverMenuButton(func(m *ui.Menu) {
				m.Item(a.L("Force Push…")).ID("push-force").Danger().OnClick(func() {
					if a.d5s().settings.ConfirmForcePush {
						a.forceOpen.Set(true)
					} else {
						a.confirmPush(true)
					}
				})
			}, ui.PopoverMenuButtonOptions{})
		})
	})
	ui.AlertDialog(a.forceOpen,
		func() string {
			return "Force push '" + a.pushInfo.Branch + "' to " +
				a.pushRemote.Get() + "/" + strings.TrimSpace(a.pushBranch.Get()) + "?"
		},
		func() string {
			return a.protectedWarning(strings.TrimSpace(a.pushBranch.Get())) +
				"This overwrites the remote branch's history with yours " +
				"(git push --force-with-lease: it still refuses if the remote " +
				"moved since your last fetch). Commits only on the remote will " +
				"no longer be reachable from that branch."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Force Push", Destructive: true,
			OnClick: func() { a.confirmPush(true) }})
	ui.Dialog(a.updateOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(a.L("Update Project")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.updateNote).Style(s.FontSize(12), muted)
		ui.RadioGroup(func() {
			ui.Radio(a.updateMethod, string(git.UpdateMerge),
				"Merge the incoming changes into the current branch").
				Label("Update by merge")
			ui.Radio(a.updateMethod, string(git.UpdateRebase),
				"Rebase the current branch on top of the incoming changes").
				Label("Update by rebase")
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Check Incoming (no fetch)")).Key("update-incoming").
				Label("Check incoming without fetching").
				OnClick(func() { a.updateOpen.Set(false); a.openIncoming() })
			ui.Text(a.d4s().incomingLabel).Style(s.FontSize(11), muted, oneLine)
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("update-cancel").
				OnClick(func() { a.updateOpen.Set(false) })
			ui.PrimaryButton(a.L("OK")).Key("update-confirm").
				Disabled(func() bool {
					return a.busy.Get() || !a.updateSync.HasUpstream()
				}).OnClick(a.confirmUpdate)
		})
	})
}
