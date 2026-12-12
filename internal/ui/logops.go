package mainpage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// The Log commit context menu, Rebased/IntelliJ shape: right-click a
// commit (MyGo Table.CellMenu; a right-click on an unchosen row
// chooses it first, and Cmd/Shift-click multi-selects via
// SelectMany) for Checkout Revision…, New Branch…, New Tag…,
// Cherry-Pick, Revert Commit, Reset Current Branch to Here…,
// Compare with Local, Edit Commit Message…, Interactively Rebase
// from Here… and Copy Revision
// Number. Cherry-pick/revert act on the whole multi-selection in
// application order; the rest are single-commit operations and say
// so when disabled. While a merge/rebase/cherry-pick/revert is in
// progress every mutating item is disabled with the reason — the
// Continue/Abort banner owns the repository until it finishes.
// Destructive choices (hard reset, detached checkout) confirm with
// what will be lost named; nothing discards silently.

// menuTargets is what the context menu acts on: the multi-selection
// when the clicked row is part of one, else the clicked commit
// alone. Order is Log display order (newest first).
func (a *App) menuTargets(clicked git.Commit) []git.Commit {
	if a.selectedMany.PeekLen() > 1 && a.selectedMany.PeekHas(clicked.Hash) {
		var targets []git.Commit
		for _, c := range a.sorted() {
			if a.selectedMany.PeekHas(c.Hash) {
				targets = append(targets, c)
			}
		}
		if len(targets) > 1 {
			return targets
		}
	}
	return []git.Commit{clicked}
}

// logMenu builds the commit context menu for the clicked row.
func (a *App) logMenu(m *ui.Menu, item logRow, _ int) {
	targets := a.menuTargets(item.commit)
	single := len(targets) == 1
	c := targets[0]
	op := a.opState.Peek()
	busy := a.busy.Peek()
	// mutating is why a write operation cannot run, "" when it can.
	mutating := ""
	switch {
	case busy:
		mutating = a.opStatus.Peek()
	case op != "":
		mutating = fmt.Sprintf("A %s is in progress — Continue or Abort it first", op)
	}
	singleOnly := ""
	if !single {
		singleOnly = "Select a single commit for this operation"
	}
	// A stash entry in the Log gets IntelliJ's stash actions, not
	// commit operations: applying/popping/dropping the entry, plus
	// compare and copy. Cherry-picking or resetting to a stash
	// commit is not offered.
	if single && c.StashRef != "" {
		dis, tip := mutating != "", mutating
		m.Item("Apply Stash").ID("log-stash-apply").Disabled(dis).Tooltip(tip).
			OnClick(func() { a.applyStashFromLog(c, false) })
		m.Item("Pop Stash").ID("log-stash-pop").Disabled(dis).Tooltip(tip).
			OnClick(func() { a.applyStashFromLog(c, true) })
		m.Item("Drop Stash…").ID("log-stash-drop").Danger().
			Disabled(dis).Tooltip(tip).
			OnClick(func() { a.openDropStashFromLog(c) })
		m.Separator()
		m.Item("Compare with Local").ID("log-compare").
			OnClick(func() { a.enterCompare(c) })
		m.Item("Copy Revision Number").ID("log-copy").
			OnClick(func() { a.copyRevisions(targets) })
		return
	}
	hasStash := slices.ContainsFunc(targets, func(t git.Commit) bool {
		return t.StashRef != ""
	})
	blocked := func(extra string) (bool, string) {
		if mutating != "" {
			return true, mutating
		}
		if hasStash {
			return true, "Selection includes a stash entry — apply, pop or drop it on its own"
		}
		if extra != "" {
			return true, extra
		}
		return false, ""
	}
	hasMerge := slices.ContainsFunc(targets, func(t git.Commit) bool {
		return len(t.Parents) > 1
	})
	mergeMulti := ""
	if hasMerge && !single {
		mergeMulti = "A merge commit must be picked on its own, to choose its parent"
	}

	dis, tip := blocked(singleOnly)
	m.Item("Checkout Revision…").ID("log-checkout").Disabled(dis).Tooltip(tip).
		OnClick(func() { a.openCheckoutRevision(c) })
	m.Item("New Branch…").ID("log-new-branch").Disabled(dis).Tooltip(tip).
		OnClick(func() { a.openNewBranchFromCommit(c) })
	m.Item("New Tag…").ID("log-new-tag").Disabled(dis).Tooltip(tip).
		OnClick(func() { a.openNewTag(c) })
	m.Separator()

	pickLabel := "Cherry-Pick"
	revertLabel := "Revert Commit"
	if !single {
		pickLabel = fmt.Sprintf("Cherry-Pick %d Commits", len(targets))
		revertLabel = fmt.Sprintf("Revert %d Commits", len(targets))
	}
	dis, tip = blocked(mergeMulti)
	m.Item(pickLabel).ID("log-cherry-pick").Disabled(dis).Tooltip(tip).
		OnClick(func() { a.startPick("cherry-pick", targets) })
	m.Item(revertLabel).ID("log-revert").Disabled(dis).Tooltip(tip).
		OnClick(func() { a.startPick("revert", targets) })

	dis, tip = blocked(singleOnly)
	m.Item("Reset Current Branch to Here…").ID("log-reset").Disabled(dis).Tooltip(tip).
		Danger().OnClick(func() { a.openReset(c) })
	m.Separator()

	m.Item("Compare with Local").ID("log-compare").
		Disabled(!single).Tooltip(singleOnly).
		OnClick(func() { a.enterCompare(c) })

	// Edit Commit Message: HEAD amends directly; an older commit in
	// the branch's own history routes into interactive rebase with
	// that row preset to Reword, as IntelliJ does.
	amendTip := singleOnly
	ancestor := single && a.isAncestorOfHead(c.Hash)
	if single && !ancestor {
		amendTip = "Only commits in the current branch's history can be reworded"
	}
	dis, tip = blocked(amendTip)
	m.Item("Edit Commit Message…").ID("log-amend").Disabled(dis).Tooltip(tip).
		OnClick(func() {
			if a.repo != nil && c.Hash == a.repo.Head {
				a.openAmend(c)
			} else {
				a.openInteractiveRebase(c, true)
			}
		})

	rebaseTip := singleOnly
	if single && !ancestor {
		rebaseTip = "Interactive rebase rewrites the current branch from a commit in its own history"
	}
	dis, tip = blocked(rebaseTip)
	m.Item("Interactively Rebase from Here…").ID("log-irebase").
		Disabled(dis).Tooltip(tip).
		OnClick(func() { a.openInteractiveRebase(c, false) })

	copyLabel := "Copy Revision Number"
	if !single {
		copyLabel = fmt.Sprintf("Copy %d Revision Numbers", len(targets))
	}
	m.Item(copyLabel).ID("log-copy").OnClick(func() { a.copyRevisions(targets) })
}

// --- checkout revision

func (a *App) openCheckoutRevision(c git.Commit) {
	a.checkoutTarget = c
	a.checkoutOpen.Set(true)
}

func (a *App) doCheckoutRevision() {
	c := a.checkoutTarget
	a.checkoutOpen.Set(false)
	repo := a.repo
	a.runOp("Checking out "+c.Short, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.CheckoutRevision(ctx, c.Hash); err != nil {
			return opResult{}, err
		}
		return opResult{
			status:     "Checked out " + c.Short + " (detached HEAD)",
			selectHead: true,
		}, nil
	})
}

// --- new branch / tag from a commit

func (a *App) openNewBranchFromCommit(c git.Commit) {
	a.newBranchFrom = c.Hash
	a.newBranchFromLabel = fmt.Sprintf("From commit %s '%s'", c.Short, c.Subject)
	a.newBranchName.Set("")
	a.newBranchOut.Set(true)
	a.newBranchOpen.Set(true)
}

func (a *App) openNewTag(c git.Commit) {
	a.tagTarget = c
	a.tagName.Set("")
	a.tagMsg.Set("")
	a.tagOpen.Set(true)
}

func (a *App) doNewTag() {
	name := strings.TrimSpace(a.tagName.Peek())
	if name == "" {
		return
	}
	c, message := a.tagTarget, a.tagMsg.Peek()
	a.tagOpen.Set(false)
	repo := a.repo
	a.runOp("Creating tag "+name, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.CreateTag(ctx, name, c.Hash, message); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Created tag " + name + " at " + c.Short}, nil
	})
}

// --- cherry-pick / revert

// startPick runs a cherry-pick/revert, asking for the mainline
// parent first when the single target is a merge commit, as
// IntelliJ does. Multi-selections apply oldest-first for
// cherry-pick and newest-first for revert.
func (a *App) startPick(kind string, targets []git.Commit) {
	if len(targets) == 1 && len(targets[0].Parents) > 1 {
		a.parentKind = kind
		a.parentTarget = targets[0]
		a.parentChoice.Set(1)
		a.parentOpen.Set(true)
		return
	}
	a.doPick(kind, targets, 0)
}

func (a *App) doPick(kind string, targets []git.Commit, mainline int) {
	ordered := slices.Clone(targets)
	if kind == "cherry-pick" {
		slices.Reverse(ordered) // display is newest-first; apply oldest first
	}
	repo := a.repo
	name := "Cherry-picking"
	status := "Cherry-picked"
	if kind == "revert" {
		name, status = "Reverting", "Reverted"
	}
	if len(ordered) == 1 {
		name += " " + ordered[0].Short
		status += " " + ordered[0].Short
	} else {
		name += fmt.Sprintf(" %d commits", len(ordered))
		status += fmt.Sprintf(" %d commits", len(ordered))
	}
	a.runOp(name, writeTimeout, func(ctx context.Context) (opResult, error) {
		var err error
		if kind == "revert" {
			err = repo.Revert(ctx, ordered, mainline)
		} else {
			err = repo.CherryPick(ctx, ordered, mainline)
		}
		if err != nil {
			return opResult{}, err
		}
		return opResult{status: status, selectHead: true}, nil
	})
}

// --- reset

func (a *App) openReset(c git.Commit) {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	preview, err := a.repo.ResetPreview(ctx, c.Hash)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.resetTarget = c
	a.resetPreview = preview
	a.resetMode.Set(string(git.ResetMixed))
	a.resetOpen.Set(true)
}

func (a *App) doReset() {
	c := a.resetTarget
	mode := git.ResetMode(a.resetMode.Peek())
	a.resetOpen.Set(false)
	repo := a.repo
	a.runOp("Resetting to "+c.Short, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.ResetTo(ctx, c.Hash, mode); err != nil {
			return opResult{}, err
		}
		return opResult{
			status:     fmt.Sprintf("Reset (%s) to %s", mode, c.Short),
			selectHead: true,
		}, nil
	})
}

// resetWarning is the dialog's consequence line for the chosen mode,
// naming what leaves the branch and, for Hard, what is discarded.
func (a *App) resetWarning() string {
	p := a.resetPreview
	var parts []string
	if p.CommitsLeaving > 0 {
		parts = append(parts, fmt.Sprintf(
			"%d commit(s) will leave the current branch (still in the reflog)",
			p.CommitsLeaving))
	}
	if !p.Ancestor {
		parts = append(parts, "the target is not an ancestor of HEAD; the branch will move to it")
	}
	if git.ResetMode(a.resetMode.Get()) == git.ResetHard {
		if warning := a.protectedWarning(a.currentBranch()); warning != "" {
			parts = append([]string{strings.TrimSuffix(warning, ". ")}, parts...)
		}
	}
	switch git.ResetMode(a.resetMode.Get()) {
	case git.ResetHard:
		parts = append(parts, fmt.Sprintf(
			"%d tracked local change(s) will be discarded; untracked files are kept",
			p.TrackedChanges))
	case git.ResetKeep:
		parts = append(parts,
			"index and working tree are kept; git refuses if a local change would be overwritten")
	}
	if len(parts) == 0 {
		return "Nothing will be lost."
	}
	return strings.Join(parts, "; ") + "."
}

// --- edit commit message (HEAD amend)

func (a *App) openAmend(c git.Commit) {
	message := c.Subject
	if c.Body != "" {
		message += "\n\n" + c.Body
	}
	a.amendMsg.Set(message)
	a.amendOpen.Set(true)
}

func (a *App) doAmend() {
	message := a.amendMsg.Peek()
	if strings.TrimSpace(message) == "" {
		return
	}
	a.amendOpen.Set(false)
	repo := a.repo
	a.runOp("Editing commit message", writeTimeout, func(ctx context.Context) (opResult, error) {
		hash, err := repo.AmendMessage(ctx, message)
		if err != nil {
			return opResult{}, err
		}
		return opResult{
			status: "Edited message of " + shortHash(hash), selectHead: true,
		}, nil
	})
}

// --- copy revision number

func (a *App) copyRevisions(targets []git.Commit) {
	var hashes []string
	for _, c := range targets {
		hashes = append(hashes, c.Hash)
	}
	text := strings.Join(hashes, "\n")
	if a.writeClipboard == nil {
		a.errMsg.Set("Clipboard unavailable; revision is " + text)
		return
	}
	a.writeClipboard(text, func(err error) {
		if err != nil {
			a.errMsg.Set("Copy failed (" + err.Error() + "); revision is " + text)
			return
		}
		if len(targets) == 1 {
			a.opStatus.Set("Copied revision " + targets[0].Hash)
		} else {
			a.opStatus.Set(fmt.Sprintf("Copied %d revision numbers", len(targets)))
		}
	})
}

// --- compare with local

// enterCompare hosts IntelliJ's Compare with Local in the inspector:
// the Changes outline lists commit-vs-working-tree files and the
// diff's new side is the file on disk. Selecting another commit or
// the header's ✕ leaves compare mode.
func (a *App) enterCompare(c git.Commit) {
	a.compareHash.Set(c.Hash)
	a.selected.Set(c.Hash)
	a.refreshCompare()
}

func (a *App) exitCompare() {
	if a.compareHash.Peek() == "" {
		return
	}
	a.compareHash.Set("")
	a.compareFiles = nil
	a.loadCommitFiles(a.selected.Peek())
}

// refreshCompare reloads the compare file list (the working tree is
// mutable, unlike a commit's files), keeping the selected file when
// it still differs.
func (a *App) refreshCompare() {
	hash := a.compareHash.Peek()
	if hash == "" || a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	files, err := a.repo.CompareFiles(ctx, hash)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.compareFiles = files
	a.outline.Set(buildOutline(files))
	var dirs []string
	for _, f := range files {
		parts := strings.Split(f.Path, "/")
		for depth := 1; depth < len(parts); depth++ {
			dirs = append(dirs, strings.Join(parts[:depth], "/"))
		}
	}
	a.outlineOpen.Replace(dirs...)
	if !slices.ContainsFunc(files, func(f git.FileChange) bool {
		return f.Path == a.selectedFile.Peek()
	}) {
		if len(files) > 0 {
			a.selectedFile.Set(files[0].Path)
		} else {
			a.selectedFile.Set("")
		}
	}
	a.loadDiff()
}

// loadCompareDiff is loadDiff's compare-mode half: old side at the
// compared commit, new side from the working tree.
func (a *App) loadCompareDiff(file *git.FileChange) {
	hash := a.compareHash.Peek()
	if file.Binary {
		a.diff.Old.Reset("")
		a.diff.New.Reset("Binary file — no text diff.\n")
		a.detailLine.Set(file.Path + "  binary")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	oldPath := file.Path
	if file.OrigPath != "" {
		oldPath = file.OrigPath
	}
	oldText, _, err := a.repo.FileAt(ctx, hash, oldPath)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	newText, _, err := a.repo.WorktreeFile(file.Path)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	if len(oldText) > 4<<20 || len(newText) > 4<<20 {
		a.diff.Old.Reset("")
		a.diff.New.Reset("File too large for a text diff.\n")
		a.detailLine.Set(file.Path + "  too large")
		return
	}
	if !utf8.ValidString(oldText) || !utf8.ValidString(newText) ||
		strings.ContainsRune(oldText, 0) || strings.ContainsRune(newText, 0) {
		a.diff.Old.Reset("")
		a.diff.New.Reset("Binary file — no text diff.\n")
		a.detailLine.Set(file.Path + "  binary")
		return
	}
	a.diff.Old.Reset(oldText)
	a.diff.New.Reset(newText)
	if lang := editor.LanguageForText(file.Path, newText); lang != nil {
		a.diff.Old.SetLanguage(lang)
		a.diff.New.SetLanguage(lang)
	}
	a.detailLine.Set(fmt.Sprintf("%s  +%d −%d  (vs local)", file.Path, file.Added, file.Deleted))
}

// --- dialogs

func (a *App) logDialogs() {
	ui.Dialog(a.checkoutOpen, func(panel ui.Element) {
		panel.Style(s.Width(460))
		c := a.checkoutTarget
		ui.Text("Checkout Revision").Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(fmt.Sprintf("Check out %s '%s'? HEAD will be detached — "+
			"you will not be on any branch, and commits made here belong to no branch "+
			"until you create one.", c.Short, c.Subject)).
			Style(s.FontSize(12), muted)
		ui.Show(func() bool {
			return len(a.tracked.Get())+len(a.untracked.Get()) > 0
		}, func() {
			ui.Text(func() string {
				return fmt.Sprintf("%d local change(s) will be carried over; "+
					"if they conflict with the checkout, git refuses and nothing changes.",
					len(a.tracked.Get())+len(a.untracked.Get()))
			}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("Cancel").Key("checkout-cancel").
				OnClick(func() { a.checkoutOpen.Set(false) })
			ui.PrimaryButton("Checkout").Key("checkout-confirm").
				OnClick(a.doCheckoutRevision)
		})
	})
	ui.Dialog(a.tagOpen, func(panel ui.Element) {
		panel.Style(s.Width(420))
		ui.Text("New Tag").Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(fmt.Sprintf("Tag commit %s '%s'",
			a.tagTarget.Short, a.tagTarget.Subject)).Style(s.FontSize(12), muted)
		ui.TextInput(a.tagName).Placeholder("Tag name").Label("Tag name")
		ui.TextArea(a.tagMsg).Placeholder("Tag message (optional)").
			Label("Tag message").Style(s.Height(64), s.Width(s.Fill))
		ui.Text("With a message the tag is annotated; without one it is "+
			"lightweight. Push it from the Push… dialog.").
			Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("Cancel").Key("tag-cancel").
				OnClick(func() { a.tagOpen.Set(false) })
			ui.PrimaryButton("Create Tag").Key("tag-create").
				Disabled(func() bool {
					return strings.TrimSpace(a.tagName.Get()) == ""
				}).OnClick(a.doNewTag)
		})
	})
	ui.Dialog(a.resetOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		c := a.resetTarget
		branch := a.currentBranch()
		if branch == "" {
			branch = "detached HEAD"
		}
		ui.Text("Reset Current Branch to Here").Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(fmt.Sprintf("Reset '%s' to %s '%s'?", branch, c.Short, c.Subject)).
			Style(s.FontSize(12), muted)
		ui.RadioGroup(func() {
			ui.Radio(a.resetMode, string(git.ResetSoft),
				"Soft — move the branch only; changes since then stay staged").
				Label("Reset soft")
			ui.Radio(a.resetMode, string(git.ResetMixed),
				"Mixed — move the branch and unstage; working-tree files untouched").
				Label("Reset mixed")
			ui.Radio(a.resetMode, string(git.ResetHard),
				"Hard — move the branch and discard local changes to tracked files").
				Label("Reset hard")
			ui.Radio(a.resetMode, string(git.ResetKeep),
				"Keep — move the branch, keep index and working tree").
				Label("Reset keep")
		}).Label("Reset mode")
		ui.Text(func() string { return a.resetWarning() }).
			Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("Cancel").Key("reset-cancel").
				OnClick(func() { a.resetOpen.Set(false) })
			ui.PrimaryButton(func() string {
				if git.ResetMode(a.resetMode.Get()) == git.ResetHard {
					return "Reset and Discard Changes"
				}
				return "Reset"
			}).Key("reset-confirm").OnClick(a.doReset)
		})
	})
	ui.Dialog(a.amendOpen, func(panel ui.Element) {
		panel.Style(s.Width(480))
		ui.Text("Edit Commit Message").Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("Rewrites the latest commit (HEAD). Staged changes stay "+
			"staged — only the message changes.").
			Style(s.FontSize(12), muted)
		ui.TextArea(a.amendMsg).Placeholder("Commit message").
			Label("Commit message").Style(s.Height(96), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("Cancel").Key("amend-cancel").
				OnClick(func() { a.amendOpen.Set(false) })
			ui.PrimaryButton("Save").Key("amend-save").
				Disabled(func() bool {
					return strings.TrimSpace(a.amendMsg.Get()) == ""
				}).OnClick(a.doAmend)
		})
	})
	ui.Dialog(a.parentOpen, func(panel ui.Element) {
		panel.Style(s.Width(460))
		c := a.parentTarget
		verb := "Cherry-Pick"
		if a.parentKind == "revert" {
			verb = "Revert"
		}
		ui.Text(verb+" Merge Commit").Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(fmt.Sprintf("'%s' is a merge commit. Which parent is it relative to?",
			c.Subject)).Style(s.FontSize(12), muted)
		ui.RadioGroup(func() {
			for i, parent := range c.Parents {
				label := fmt.Sprintf("Parent %d (%s)", i+1, shortHash(parent))
				if i == 0 {
					label += " — the branch it was merged into"
				}
				ui.Radio(a.parentChoice, i+1, label).
					Label(fmt.Sprintf("Parent %d", i+1))
			}
		}).Label("Mainline parent")
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("Cancel").Key("parent-cancel").
				OnClick(func() { a.parentOpen.Set(false) })
			ui.PrimaryButton(verb).Key("parent-confirm").OnClick(func() {
				a.parentOpen.Set(false)
				a.doPick(a.parentKind, []git.Commit{c}, a.parentChoice.Peek())
			})
		})
	})
}
