package mainpage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The everyday-gaps bundle: .gitignore management, tag
// management, the Pull dialog, Fetch options with remote-branch
// cleanup, push-rejected recovery, Go to Hash/Ref, and
// Squash/Fixup into a commit — IntelliJ/Rebased shape, same
// safety rules as everywhere: destructive choices confirm naming
// what is lost, nothing is forced or discarded silently, and a
// rejected push offers Update-then-retry, never auto-force.

// --- .gitignore

// openIgnore is Add to .gitignore for an untracked file (or a
// directory of untracked files): the pattern choices IntelliJ
// offers — this file, this name anywhere, this extension, this
// directory — each naming the .gitignore it lands in.
func (a *App) openIgnore(path string, isDir bool) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.ignorePath = path
	a.ignoreChoices = git.IgnoreChoices(path, isDir)
	if len(a.ignoreChoices) > 0 {
		a.ignorePick.Set(a.ignoreChoices[0].Label)
	}
	a.ignoreNote.Set("")
	// Already ignored? Say which rule, so the dialog never adds a
	// redundant pattern blind.
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	if match, err := a.repo.CheckIgnore(ctx, path); err == nil && match.Ignored {
		a.ignoreNote.Set(fmt.Sprintf(
			"Already ignored by %s line %d: %s", match.Source, match.Line, match.Pattern))
	}
	a.ignoreOpen.Set(true)
}

func (a *App) confirmIgnore() {
	var choice git.IgnoreChoice
	found := false
	for _, c := range a.ignoreChoices {
		if c.Label == a.ignorePick.Peek() {
			choice, found = c, true
		}
	}
	if !found || a.repo == nil {
		return
	}
	a.ignoreOpen.Set(false)
	repo := a.repo
	a.runOp("Adding to .gitignore", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.AddToGitignore(ctx, choice); err != nil {
				return opResult{}, err
			}
			return opResult{status: fmt.Sprintf(
				"Added %s to %s", choice.Pattern, choice.Gitignore)}, nil
		})
}

// openIgnoredFiles is the ignored-files view: every ignored
// untracked file, plus a check-ignore explanation for any path
// typed or picked — why is this file not showing up.
func (a *App) openIgnoredFiles() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.refreshIgnored()
	a.ignoredOpen.Set(true)
}

func (a *App) refreshIgnored() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	files, err := a.repo.IgnoredFiles(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.ignoredList.Set(files)
}

func (a *App) explainIgnore(path string) {
	path = strings.TrimSpace(path)
	if path == "" || a.repo == nil {
		return
	}
	a.ignoredCheck.Set(path)
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	match, err := a.repo.CheckIgnore(ctx, path)
	if err != nil {
		a.ignoredExplain.Set(err.Error())
		return
	}
	if match.Ignored {
		a.ignoredExplain.Set(fmt.Sprintf(
			"%s is ignored by %s line %d: %s",
			path, match.Source, match.Line, match.Pattern))
	} else {
		a.ignoredExplain.Set(path + " is not ignored by any .gitignore rule.")
	}
}

// --- Tags

// openTags is Tag management: list (annotated/lightweight, peeled
// commit), checkout, merge, push one tag, delete local or remote.
func (a *App) openTags() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.refreshTags()
	a.tagsOpen.Set(true)
}

func (a *App) refreshTags() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	tags, err := a.repo.Tags(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.tagList.Set(tags)
	if !slices.ContainsFunc(tags, func(t git.Tag) bool {
		return t.Name == a.tagSelected.Peek()
	}) {
		if len(tags) > 0 {
			a.tagSelected.Set(tags[0].Name)
		} else {
			a.tagSelected.Set("")
		}
	}
	if remotes, err := a.repo.Remotes(ctx); err == nil {
		names := make([]string, len(remotes))
		for i, r := range remotes {
			names[i] = r.Name
		}
		a.tagRemoteNames.Set(names)
		if !slices.Contains(names, a.tagRemote.Peek()) {
			a.tagRemote.Set("")
			for _, name := range names {
				if name == "origin" {
					a.tagRemote.Set("origin")
				}
			}
			if a.tagRemote.Peek() == "" && len(names) > 0 {
				a.tagRemote.Set(names[0])
			}
		}
	}
	switch {
	case len(tags) == 0:
		a.tagNote.Set("No tags yet. New Tag… is on a commit's Log context menu.")
	case len(a.tagRemoteNames.Peek()) == 0:
		a.tagNote.Set("No remotes defined — push/delete on a remote is unavailable.")
	default:
		a.tagNote.Set(fmt.Sprintf("%d tag(s), newest first.", len(tags)))
	}
}

func (a *App) selectedTag() (git.Tag, bool) {
	for _, t := range a.tagList.Peek() {
		if t.Name == a.tagSelected.Peek() {
			return t, true
		}
	}
	return git.Tag{}, false
}

// tagOp runs one tag operation and refreshes the dialog list
// afterwards (the dialog stays open, as IntelliJ's does).
func (a *App) tagOp(name, status string, remote bool,
	op func(ctx context.Context, repo *git.Repo, tag git.Tag) error) {
	tag, ok := a.selectedTag()
	if !ok || a.busy.Peek() || a.repo == nil {
		return
	}
	if remote && a.tagRemote.Peek() == "" {
		a.errMsg.Set("No remote selected for the tag operation.")
		return
	}
	repo := a.repo
	timeout := writeTimeout
	if remote {
		timeout = remoteTimeout
	}
	a.runOp(name, timeout, func(ctx context.Context) (opResult, error) {
		if err := op(ctx, repo, tag); err != nil {
			return opResult{}, err
		}
		return opResult{status: status, after: func(error) bool {
			a.refreshTags()
			return false
		}}, nil
	})
}

func (a *App) checkoutSelectedTag() {
	tag, ok := a.selectedTag()
	if !ok || a.busy.Peek() || a.repo == nil {
		return
	}
	a.tagsOpen.Set(false)
	// Detached HEAD, dirty tree carried or refused by git — the
	// same contract as Checkout Revision.
	repo := a.repo
	a.runOp("Checking out tag "+tag.Name, writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.CheckoutTag(ctx, tag.Name); err != nil {
				return opResult{}, err
			}
			return opResult{
				status:     "Checked out tag " + tag.Name + " (detached HEAD)",
				selectHead: true}, nil
		})
}

func (a *App) mergeSelectedTag() {
	tag, ok := a.selectedTag()
	if !ok || a.busy.Peek() || a.repo == nil {
		return
	}
	a.tagsOpen.Set(false)
	repo := a.repo
	a.runOp("Merging tag "+tag.Name, writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.MergeTag(ctx, tag.Name); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Merged tag " + tag.Name, selectHead: true}, nil
		})
}

func (a *App) askDeleteTag(remote bool) {
	if _, ok := a.selectedTag(); !ok {
		return
	}
	a.tagDeleteIsRem = remote
	a.tagDeleteOpen.Set(true)
}

func (a *App) confirmDeleteTag() {
	a.tagDeleteOpen.Set(false)
	remoteName := a.tagRemote.Peek()
	if a.tagDeleteIsRem {
		a.tagOp("Deleting remote tag", "Deleted tag on "+remoteName, true,
			func(ctx context.Context, repo *git.Repo, tag git.Tag) error {
				return repo.DeleteRemoteTag(ctx, remoteName, tag.Name)
			})
		return
	}
	a.tagOp("Deleting tag", "Deleted tag", false,
		func(ctx context.Context, repo *git.Repo, tag git.Tag) error {
			return repo.DeleteTag(ctx, tag.Name)
		})
}

// --- Pull dialog

// openPull is IntelliJ's Pull…: choose remote and branch, merge /
// rebase / fast-forward only, no-commit and squash for merge.
// Update Project… remains the upstream shortcut; Pull is the
// explicit form (another remote, another branch).
func (a *App) openPull() {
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
	names := make([]string, len(info.Remotes))
	for i, r := range info.Remotes {
		names[i] = r.Name
	}
	a.pullRemoteNames.Set(names)
	a.pullRemote.Set(info.DefaultRemote)
	branch := info.DefaultBranch
	if info.HasUpstream() {
		branch = info.UpstreamBranch
	}
	a.pullBranch.Set(branch)
	a.pullMode.Set(string(git.PullMerge))
	a.pullNoCommit.Set(false)
	a.pullSquash.Set(false)
	switch {
	case info.Branch == "":
		a.pullNote.Set("No current branch (detached HEAD or no commits yet) — pull needs a branch to merge into.")
	case len(info.Remotes) == 0:
		a.pullNote.Set("No remotes defined for this repository.")
	default:
		note := fmt.Sprintf("Pull into '%s'.", info.Branch)
		if dirty := len(a.tracked.Peek()) + len(a.untracked.Peek()); dirty > 0 {
			note += fmt.Sprintf(" %d local change(s) stay as they are — "+
				"if the pull would overwrite them, git refuses.", dirty)
		}
		a.pullNote.Set(note)
	}
	a.pullOpen.Set(true)
}

func (a *App) pullValid() (bool, string) {
	if a.pullRemote.Get() == "" {
		return false, "Choose a remote."
	}
	if !validBranchName(strings.TrimSpace(a.pullBranch.Get())) {
		return false, "Type a valid remote branch name."
	}
	mode := git.PullMode(a.pullMode.Get())
	if a.pullSquash.Get() && mode != git.PullMerge {
		return false, "Squash is a merge option — choose Merge, or uncheck Squash."
	}
	if a.pullNoCommit.Get() && mode == git.PullRebase {
		return false, "No-commit does not apply to rebase."
	}
	return true, ""
}

func (a *App) confirmPull() {
	if ok, _ := a.pullValid(); !ok || a.busy.Peek() || a.repo == nil {
		return
	}
	opts := git.PullOptions{
		Remote:   a.pullRemote.Peek(),
		Branch:   strings.TrimSpace(a.pullBranch.Peek()),
		Mode:     git.PullMode(a.pullMode.Peek()),
		NoCommit: a.pullNoCommit.Peek(),
		Squash:   a.pullSquash.Peek(),
	}
	a.pullOpen.Set(false)
	repo := a.repo
	a.runOp("Pulling", remoteTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.PullFrom(ctx, opts); err != nil {
			return opResult{}, err
		}
		return opResult{
			status:     fmt.Sprintf("Pulled %s/%s (%s)", opts.Remote, opts.Branch, opts.Mode),
			selectHead: true}, nil
	})
}

// --- Fetch options + remote-branch cleanup

// openFetchOptions is Fetch… with IntelliJ's options (prune stale
// remote-tracking branches, fetch tags) plus the remote cleanup
// view: preview which remote-tracking branches a prune would
// delete, then prune explicitly. The top-bar Fetch stays the
// one-click plain fetch.
func (a *App) openFetchOptions() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	remotes, err := a.repo.Remotes(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	names := make([]string, len(remotes))
	for i, r := range remotes {
		names[i] = r.Name
	}
	a.fetchRemotes.Set(names)
	a.fetchPrune.Set(a.d5s().settings.FetchPruneDefault)
	a.fetchTags.Set(a.d5s().settings.FetchTagsDefault == "all")
	a.staleList.Set(nil)
	a.staleChecked.Set(false)
	a.staleNote.Set("Preview lists remote-tracking branches whose branch " +
		"is gone on the remote. Nothing is deleted by previewing.")
	a.staleRemote.Set("")
	for _, r := range remotes {
		if r.Name == "origin" {
			a.staleRemote.Set("origin")
		}
	}
	if a.staleRemote.Peek() == "" && len(remotes) > 0 {
		a.staleRemote.Set(remotes[0].Name)
	}
	a.fetchOpen.Set(true)
}

func (a *App) staleRemoteOptions() []string {
	return a.fetchRemotes.Get()
}

func (a *App) confirmFetchOptions() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	prune, tags := a.fetchPrune.Peek(), a.fetchTags.Peek()
	a.fetchOpen.Set(false)
	repo := a.repo
	a.runOp("Fetching", remoteTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.FetchWithOptions(ctx, prune, tags); err != nil {
			return opResult{}, err
		}
		status := "Fetched"
		if prune {
			status += " (pruned stale remote-tracking branches)"
		}
		if tags {
			status += " (tags fetched)"
		}
		return opResult{status: status}, nil
	})
}

func (a *App) previewStale() {
	if a.busy.Peek() || a.repo == nil || a.staleRemote.Peek() == "" {
		return
	}
	remote := a.staleRemote.Peek()
	repo := a.repo
	a.runOp("Checking stale branches", remoteTimeout,
		func(ctx context.Context) (opResult, error) {
			stale, err := repo.StaleRemoteBranches(ctx, remote)
			if err != nil {
				return opResult{}, err
			}
			return opResult{statusOnly: true, after: func(error) bool {
				a.staleList.Set(stale)
				a.staleChecked.Set(true)
				if len(stale) == 0 {
					a.staleNote.Set("No stale remote-tracking branches for " +
						remote + " — nothing to prune.")
				} else {
					a.staleNote.Set(fmt.Sprintf(
						"%d stale remote-tracking branch(es) for %s. "+
							"Pruning deletes only these local tracking refs; "+
							"local branches are untouched.", len(stale), remote))
				}
				return false
			}}, nil
		})
}

func (a *App) confirmPrune() {
	a.pruneOpen.Set(false)
	if a.busy.Peek() || a.repo == nil || a.staleRemote.Peek() == "" {
		return
	}
	remote := a.staleRemote.Peek()
	repo := a.repo
	a.runOp("Pruning "+remote, remoteTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.PruneRemote(ctx, remote); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Pruned stale branches of " + remote,
				after: func(error) bool {
					a.staleList.Set(nil)
					a.staleChecked.Set(false)
					a.staleNote.Set("Pruned. Preview again to re-check " + remote + ".")
					return false
				}}, nil
		})
}

// --- Push-rejected recovery

// offerPushRejected is the IntelliJ flow when a push is rejected
// as non-fast-forward: update (merge or rebase, the remembered
// method) and retry the same push — explicitly, never force.
func (a *App) offerPushRejected(target git.PushTarget, committed string, err error) {
	a.pushRetryTarget = target
	a.pushRetryCommit = committed
	a.pushRejectedErr = err.Error()
	a.pushRejectedOpen.Set(true)
}

func (a *App) confirmUpdateAndRetryPush() {
	a.pushRejectedOpen.Set(false)
	if a.busy.Peek() || a.repo == nil {
		return
	}
	target, committed := a.pushRetryTarget, a.pushRetryCommit
	method := git.UpdateMethod(a.updateMethod.Peek())
	repo := a.repo
	a.runOp("Updating and pushing", remoteTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.PullWith(ctx, method); err != nil {
				return opResult{}, fmt.Errorf(
					"update (%s) failed, push not retried: %w", method, err)
			}
			if err := repo.PushTo(ctx, target); err != nil {
				if git.IsPushRejected(err) {
					return opResult{after: func(error) bool {
						a.offerPushRejected(target, committed, err)
						return true
					}}, err
				}
				return opResult{}, err
			}
			status := "Updated (" + string(method) + ") and pushed to " +
				target.Remote + "/" + target.Branch
			if committed != "" {
				status = "Committed " + shortHash(committed) +
					", updated and pushed"
			}
			return opResult{status: status, selectHead: true}, nil
		})
}

// --- Go to Hash/Ref

func (a *App) openGoTo() {
	if a.repo == nil {
		return
	}
	a.gotoText.Set("")
	a.gotoNote.Set("A hash (or prefix), branch, tag, or ref like HEAD~2 or origin/main.")
	a.gotoOpen.Set(true)
}

// confirmGoTo resolves the text and selects the commit, loading
// Log pages until it is in the list (or history runs out — a
// commit on no branch/tag is reported, not silently selected
// from nowhere).
func (a *App) confirmGoTo() {
	text := strings.TrimSpace(a.gotoText.Peek())
	if text == "" || a.repo == nil || a.busy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	commit, err := a.repo.ResolveCommit(ctx, text)
	if err != nil {
		a.gotoNote.Set(err.Error())
		return
	}
	a.clearLogFilter()
	for !slices.ContainsFunc(a.commits.Peek(), func(c git.Commit) bool {
		return c.Hash == commit.Hash
	}) && a.logHasMore.Peek() {
		before := len(a.rawCommits)
		a.loadMoreLog()
		if len(a.rawCommits) == before {
			break
		}
	}
	if !slices.ContainsFunc(a.commits.Peek(), func(c git.Commit) bool {
		return c.Hash == commit.Hash
	}) {
		a.gotoNote.Set(fmt.Sprintf(
			"%s (%s) resolved, but it is not in the Log's branches/tags history.",
			text, commit.Short))
		return
	}
	a.gotoOpen.Set(false)
	a.selected.Set(commit.Hash)
	a.selectedMany.Replace(commit.Hash)
	a.opStatus.Set("Went to " + commit.Short + " '" + commit.Subject + "'")
}

// --- Squash/Fixup into a commit

// openSquashInto is the Log's Fixup/Squash into this commit:
// staged changes become a fixup!/squash! commit, then an
// autosquash rebase folds it in. The dialog says exactly that
// before anything runs.
func (a *App) openSquashInto(c git.Commit, mode git.FixupMode) {
	a.squashTarget = c
	a.squashMode.Set(string(mode))
	a.squashOpen.Set(true)
}

func (a *App) squashState() (bool, string) {
	staged := 0
	for _, c := range a.tracked.Get() {
		if c.Staged() && !c.Conflicted() {
			staged++
		}
	}
	unstaged := 0
	for _, c := range a.tracked.Get() {
		if hasUnstaged(c) && !c.Conflicted() {
			unstaged++
		}
	}
	switch {
	case a.opState.Get() != "":
		return false, "Finish the " + a.opState.Get() + " first."
	case a.conflictCount() > 0:
		return false, "Resolve conflicts first."
	case staged == 0:
		return false, "Stage the changes to fold in first (check files in the Commit panel)."
	case unstaged > 0:
		return false, fmt.Sprintf(
			"%d unstaged tracked change(s) would block the rebase — stage or stash them first; nothing is stashed for you.",
			unstaged)
	default:
		return true, fmt.Sprintf("%d staged file(s) will be folded into %s '%s'.",
			staged, a.squashTarget.Short, a.squashTarget.Subject)
	}
}

func (a *App) confirmSquashInto() {
	if ok, _ := a.squashState(); !ok || a.busy.Peek() || a.repo == nil {
		return
	}
	target := a.squashTarget
	mode := git.FixupMode(a.squashMode.Peek())
	a.squashOpen.Set(false)
	repo := a.repo
	name := "Fixing up into " + target.Short
	status := "Folded staged changes into " + target.Short
	if mode == git.SquashInto {
		name = "Squashing into " + target.Short
	}
	a.runOp(name, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.SquashIntoCommit(ctx, target.Hash, mode); err != nil {
			return opResult{}, err
		}
		if op, err := repo.OperationState(ctx); err == nil && op == git.OpRebase {
			return opResult{status: "Rebase in progress — Continue or Abort",
				selectHead: true}, nil
		}
		return opResult{status: status, selectHead: true}, nil
	})
}

// --- Stash Silently

func (a *App) doStashSilently() {
	if a.busy.Peek() || a.repo == nil || a.opState.Peek() != "" ||
		a.conflictCount() > 0 ||
		len(a.tracked.Peek())+len(a.untracked.Peek()) == 0 {
		return
	}
	repo := a.repo
	a.runOp("Stashing silently", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.StashSilently(ctx); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Stashed silently (tracked + untracked)"}, nil
		})
}

// --- External diff

// openExternalDiff launches the configured external diff tool on
// one diff surface's two sides. No command configured is a
// pointer to Settings, not a guess at a tool.
func (a *App) openExternalDiff(surface diffSurface) {
	if a.repo == nil {
		return
	}
	command := strings.TrimSpace(a.settings.ExternalDiffCommand)
	if rule, ok := a.toolRuleFor(a.contentOf(surface).path); ok &&
		strings.TrimSpace(rule.DiffCommand) != "" {
		command = strings.TrimSpace(rule.DiffCommand)
	}
	if command == "" {
		a.errMsg.Set("No external diff tool configured — set one in " +
			"Settings (External diff command, e.g. \"code --diff {local} {remote}\").")
		return
	}
	content := a.contentOf(surface)
	if content.path == "" && content.old == "" && content.new == "" {
		a.errMsg.Set("No diff is showing to open externally.")
		return
	}
	label := content.path
	if label == "" {
		label = "diff"
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	if err := a.repo.LaunchExternalDiff(ctx, command,
		label, content.old, label, content.new); err != nil {
		a.errMsg.Set("External diff: " + err.Error())
		return
	}
	a.opStatus.Set("Opened external diff for " + label)
}

// --- dialogs

func (a *App) everydayDialogs() {
	ui.Dialog(a.ignoreOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.L("Add to .gitignore")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string { return a.ignorePath }).
			Style(s.FontSize(12), muted, oneLine)
		ui.Show(func() bool { return a.ignoreNote.Get() != "" }, func() {
			ui.Text(a.ignoreNote).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		})
		labels := make([]string, len(a.ignoreChoices))
		for i, c := range a.ignoreChoices {
			labels[i] = c.Label
		}
		ui.RadioGroup(func() {
			for _, label := range labels {
				ui.Radio(a.ignorePick, label, label).Label(label)
			}
		}).Label("Ignore pattern")
		ui.Text("The pattern is appended to the named .gitignore; "+
			"the file itself is not deleted.").Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("ignore-cancel").
				OnClick(func() { a.ignoreOpen.Set(false) })
			ui.PrimaryButton(a.L("Add to .gitignore")).Key("ignore-confirm").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.confirmIgnore)
		})
	})

	ui.Dialog(a.ignoredOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.lt("Ignored Files")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			return fmt.Sprintf("%d ignored untracked file(s). Click one to see which rule ignores it.",
				len(a.ignoredList.Get()))
		}).Style(s.FontSize(12), muted)
		ui.List(a.ignoredList, func(p string) string { return p },
			func(p string, _ ui.ListRow) {
				ui.Button(p).Key("ignored-" + p).Label("Explain " + p).
					OnClick(func() { a.explainIgnore(p) })
			}).RowHeight(24).Label("Ignored files").
			Style(s.Height(216), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(a.ignoredCheck).Placeholder("Path to check, e.g. build/out.o").
				OnSubmit(func() { a.explainIgnore(a.ignoredCheck.Peek()) }).
				Label("Path to check").Style(s.Grow(1))
			ui.Button(a.L("Why ignored?")).Key("ignored-explain").
				Label("Why ignored").OnClick(func() {
				a.explainIgnore(a.ignoredCheck.Peek())
			})
		})
		ui.Show(func() bool { return a.ignoredExplain.Get() != "" }, func() {
			ui.Text(a.ignoredExplain).Style(s.FontSize(12),
				s.TextColor(s.Palette.Accent))
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Refresh")).Key("ignored-refresh").OnClick(a.refreshIgnored)
			ui.PrimaryButton(a.L("Close")).Key("ignored-close").
				OnClick(func() { a.ignoredOpen.Set(false) })
		})
	})

	ui.Dialog(a.tagsOpen, func(panel ui.Element) {
		panel.Style(s.Width(620))
		ui.Text(a.lt("Tags")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.tagNote).Style(s.FontSize(12), muted)
		ui.List(a.tagList, func(t git.Tag) string { return t.Name },
			func(t git.Tag, _ ui.ListRow) {
				kind := "lightweight"
				if t.Annotated {
					kind = "annotated"
				}
				label := fmt.Sprintf("%s  %s  %s", t.Name, shortHash(t.Hash), kind)
				if t.Subject != "" {
					label += "  " + t.Subject
				}
				ui.Row().Style(s.Height(26), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if a.tagSelected.Get() == t.Name {
							return "▸"
						}
						return " "
					}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
					ui.Button(label).Key("tag-row-" + t.Name).
						Label("Select tag " + t.Name).
						OnClick(func() { a.tagSelected.Set(t.Name) })
					ui.Text(t.Date.Local().Format("2006-01-02")).
						Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(26).Label("Tags").Style(s.Height(234), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Remote:")).Style(s.FontSize(12), muted)
			ui.Select(a.tagRemote, func() []string {
				return a.tagRemoteNames.Get()
			}).Label("Tag remote")
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Checkout…")).Key("tag-checkout").Label("Checkout tag").
				Disabled(func() bool {
					_, ok := a.selectedTag()
					return a.busy.Get() || !ok || a.opState.Get() != ""
				}).OnClick(a.checkoutSelectedTag)
			ui.Button(a.L("Merge…")).Key("tag-merge").Label("Merge tag").
				Disabled(func() bool {
					_, ok := a.selectedTag()
					return a.busy.Get() || !ok || a.opState.Get() != ""
				}).OnClick(a.mergeSelectedTag)
			ui.Button(a.L("Push Tag")).Key("tag-push").Label("Push tag").
				Disabled(func() bool {
					_, ok := a.selectedTag()
					return a.busy.Get() || !ok || a.tagRemote.Get() == ""
				}).OnClick(func() {
				remote := a.tagRemote.Peek()
				a.tagOp("Pushing tag", "Pushed tag to "+remote, true,
					func(ctx context.Context, repo *git.Repo, tag git.Tag) error {
						return repo.PushTag(ctx, remote, tag.Name)
					})
			})
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Delete…")).Key("tag-delete").Label("Delete tag").
				Disabled(func() bool {
					_, ok := a.selectedTag()
					return a.busy.Get() || !ok
				}).OnClick(func() { a.askDeleteTag(false) })
			ui.Button(a.L("Delete on Remote…")).Key("tag-delete-remote").
				Label("Delete tag on remote").
				Disabled(func() bool {
					_, ok := a.selectedTag()
					return a.busy.Get() || !ok || a.tagRemote.Get() == ""
				}).OnClick(func() { a.askDeleteTag(true) })
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Refresh")).Key("tags-refresh").OnClick(a.refreshTags)
			ui.PrimaryButton(a.L("Close")).Key("tags-close").
				OnClick(func() { a.tagsOpen.Set(false) })
		})
	})
	ui.AlertDialog(a.tagDeleteOpen,
		func() string {
			tag, _ := a.selectedTag()
			if a.tagDeleteIsRem {
				return "Delete tag '" + tag.Name + "' on " + a.tagRemote.Get() + "?"
			}
			return "Delete tag '" + tag.Name + "'?"
		},
		func() string {
			if a.tagDeleteIsRem {
				return "The tag is deleted on the remote for everyone. " +
					"Your local tag stays."
			}
			return "The local tag is deleted. The commit it pointed at " +
				"stays, and a tag already pushed stays on the remote."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Delete Tag", Destructive: true,
			OnClick: a.confirmDeleteTag})

	ui.Dialog(a.pullOpen, func(panel ui.Element) {
		panel.Style(s.Width(540))
		ui.Text(a.L("Pull")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.pullNote).Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Select(a.pullRemote, func() []string {
				return a.pullRemoteNames.Get()
			}).Label("Pull remote")
			ui.Text("/").Style(s.FontSize(12), muted)
			ui.TextInput(a.pullBranch).Placeholder("Remote branch").
				Label("Pull branch").Style(s.Grow(1))
		})
		ui.RadioGroup(func() {
			ui.Radio(a.pullMode, string(git.PullMerge),
				"Merge the incoming changes into the current branch").
				Label("Pull by merge")
			ui.Radio(a.pullMode, string(git.PullRebase),
				"Rebase the current branch on top of the incoming changes").
				Label("Pull by rebase")
			ui.Radio(a.pullMode, string(git.PullFFOnly),
				"Fast-forward only — refuse if the branches have diverged").
				Label("Pull fast-forward only")
		}).Label("Pull mode")
		ui.Checkbox(a.pullNoCommit, "No commit (merge, leave uncommitted)").
			Label("Pull no commit")
		ui.Checkbox(a.pullSquash, "Squash (one uncommitted change set)").
			Label("Pull squash")
		ui.Text(func() string {
			if ok, reason := a.pullValid(); !ok {
				return reason
			}
			return "Conflicts, if any, land in the Continue/Abort banner."
		}).Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("pull-cancel").
				OnClick(func() { a.pullOpen.Set(false) })
			ui.PrimaryButton(a.L("Pull")).Key("pull-confirm").
				Disabled(func() bool {
					ok, _ := a.pullValid()
					return a.busy.Get() || !ok
				}).OnClick(a.confirmPull)
		})
	})

	ui.Dialog(a.fetchOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.L("Fetch")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Fetch updates remote-tracking refs only; no local branch "+
			"or working tree changes.").Style(s.FontSize(12), muted)
		ui.Checkbox(a.fetchPrune,
			"Prune stale remote-tracking branches (--prune)").
			Label("Fetch prune")
		ui.Checkbox(a.fetchTags, "Fetch tags (--tags)").Label("Fetch tags")
		ui.Text(a.lt("Remote branch cleanup")).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Select(a.staleRemote, a.staleRemoteOptions).Label("Cleanup remote")
			ui.Button(a.L("Preview stale branches")).Key("fetch-preview-stale").
				Label("Preview stale branches").
				Disabled(func() bool {
					return a.busy.Get() || a.staleRemote.Get() == ""
				}).OnClick(a.previewStale)
			ui.Button(a.L("Prune…")).Key("fetch-prune-stale").Label("Prune stale branches").
				Disabled(func() bool {
					return a.busy.Get() || !a.staleChecked.Get() ||
						len(a.staleList.Get()) == 0
				}).OnClick(func() { a.pruneOpen.Set(true) })
		})
		ui.Text(a.staleNote).Style(s.FontSize(12), muted)
		ui.List(a.staleList, func(p string) string { return p },
			func(p string, _ ui.ListRow) {
				ui.Text(p).Style(s.FontSize(12), oneLine)
			}).RowHeight(22).Label("Stale remote branches").
			Style(s.Height(110), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("fetch-cancel").
				OnClick(func() { a.fetchOpen.Set(false) })
			ui.PrimaryButton(a.L("Fetch")).Key("fetch-confirm").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.confirmFetchOptions)
		})
	})
	ui.AlertDialog(a.pruneOpen,
		func() string {
			return fmt.Sprintf("Prune %d stale branch(es) of %s?",
				len(a.staleList.Get()), a.staleRemote.Get())
		},
		func() string {
			return "Deletes only the local remote-tracking refs listed: " +
				strings.Join(a.staleList.Get(), ", ") +
				". Local branches are untouched."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Prune", Destructive: true,
			OnClick: a.confirmPrune})

	ui.Dialog(a.pushRejectedOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.lt("Push Rejected")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			return fmt.Sprintf(
				"%s/%s has commits you don't have, so the push was rejected "+
					"(non-fast-forward). Nothing was forced and your commits are intact.",
				a.pushRetryTarget.Remote, a.pushRetryTarget.Branch)
		}).Style(s.FontSize(12), muted)
		ui.Text(func() string { return a.pushRejectedErr }).
			Style(s.FontSize(11), muted)
		ui.Text(func() string {
			return "Update by " + a.updateMethod.Get() +
				" (Update Project's remembered method), then retry the same push?"
		}).Style(s.FontSize(12))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Not Now")).Key("push-rejected-cancel").
				OnClick(func() {
					a.pushRejectedOpen.Set(false)
					a.errMsg.Set(a.pushRejectedErr)
				})
			ui.PrimaryButton("Update and Push Again").Key("push-rejected-retry").
				Label("Update and push again").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.confirmUpdateAndRetryPush)
		})
	})

	ui.Dialog(a.gotoOpen, func(panel ui.Element) {
		panel.Style(s.Width(460))
		ui.Text(a.lt("Go to Hash/Ref")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.TextInput(a.gotoText).Placeholder("Hash, branch, tag, HEAD~2…").
			OnSubmit(a.confirmGoTo).Label("Hash or ref")
		ui.Text(a.gotoNote).Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("goto-cancel").
				OnClick(func() { a.gotoOpen.Set(false) })
			ui.PrimaryButton("Go").Key("goto-confirm").
				Disabled(func() bool {
					return a.busy.Get() || strings.TrimSpace(a.gotoText.Get()) == ""
				}).OnClick(a.confirmGoTo)
		})
	})

	ui.Dialog(a.squashOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(func() string {
			if git.FixupMode(a.squashMode.Get()) == git.SquashInto {
				return "Squash into Commit"
			}
			return "Fixup into Commit"
		}).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			_, reason := a.squashState()
			return reason
		}).Style(s.FontSize(12), muted)
		ui.Text("Staged changes become a fixup!/squash! commit, then an "+
			"autosquash rebase folds it into the target and rewrites the "+
			"commits after it. Fixup keeps the target's message; Squash "+
			"combines messages. Pushed commits in between will need a "+
			"force push afterwards.").Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("squash-cancel").
				OnClick(func() { a.squashOpen.Set(false) })
			ui.PrimaryButton("Fold In").Key("squash-confirm").
				Disabled(func() bool {
					ok, _ := a.squashState()
					return a.busy.Get() || !ok
				}).OnClick(a.confirmSquashInto)
		})
	})
}
