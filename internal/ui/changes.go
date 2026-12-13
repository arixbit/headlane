package mainpage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// The Commit tool window's single-file diff, partial staging and
// Rollback — IntelliJ's local-changes review loop. Selecting a
// changed or unversioned file opens its diff as a preview editor
// tab replacing the Log view (double-click/Diff/⌘D pins it; the
// Log tab stays in the strip). A partially staged file
// has two diffs and the panel says which one is showing: Unstaged
// is Index → Working Tree, Staged is HEAD → Index. Hunks stage,
// unstage and discard individually; gutter line selection
// accumulates ranges on both sides (old-side and new-side drags
// keep each other, ranges are global line numbers and may span
// hunks) and stages, unstages or discards them together, with a
// Clear selection button to start over. A mixed checkbox in
// Changes means partially staged.
//
// Rollback… is on the row context menu, acting on the
// multi-selection when the clicked row is part of one. Its dialog
// lists every file and what happens to it, says the discard is
// irreversible (there is no safety stash), and deletes untracked
// files only behind their own explicit checkbox — never bundled
// silently with tracked rollback. Conflicted files refuse, with
// the reason, and rollback is unavailable mid-merge/rebase.
//
// The watcher keeps the open diff honest: an external edit
// refreshes status, which reloads the diff from git (selection of
// lines clears rather than pointing at moved lines); our own
// operations reload the same way and write nothing on refresh, so
// there is no loop. If the file leaves the status (committed,
// rolled back) the panel closes instead of showing a stale diff.

// changeFor finds a change by path in the current lists.
func (a *App) changeFor(path string) (git.Change, bool) {
	for _, c := range a.tracked.Peek() {
		if c.Path == path {
			return c, true
		}
	}
	for _, c := range a.untracked.Peek() {
		if c.Path == path {
			return c, true
		}
	}
	return git.Change{}, false
}

func hasUnstaged(c git.Change) bool {
	return c.Untracked() || (c.Worktree != ' ' && c.Worktree != 0)
}

func hasStaged(c git.Change) bool { return c.Staged() && !c.Conflicted() }

// openWorkingDiff opens path's local diff as a pinned editor
// tab, defaulting to the unstaged side when there is one (what
// review before staging wants), else the staged side. The
// single-click preview path is the wdSelected watch in View.
func (a *App) openWorkingDiff(path string) {
	c, ok := a.changeFor(path)
	if !ok || a.repo == nil {
		return
	}
	kind := int(git.WorkingUnstaged)
	if !hasUnstaged(c) && hasStaged(c) {
		kind = int(git.WorkingStaged)
	}
	a.openEditorTab(editorTab{kind: tabWorkingDiff, path: path, wdKind: kind})
}

// showSelectedDiff is the Commit toolbar's Diff button and ⌘D:
// the selected changed file's diff, pinned; with no selection,
// the first change. On the Log tab it pins the selected commit
// file's diff instead.
func (a *App) showSelectedDiff() {
	if a.activeTab.Peek() == "log" && a.selectedFile.Peek() != "" {
		a.openCommitDiff(a.selected.Peek(), a.selectedFile.Peek(), false)
		return
	}
	if path := a.wdSelected.Peek(); path != "" &&
		!strings.HasPrefix(path, "cl:") && !strings.HasPrefix(path, "dir:") {
		a.openWorkingDiff(path)
		return
	}
	if tracked := a.tracked.Peek(); len(tracked) > 0 {
		a.openWorkingDiff(tracked[0].Path)
		return
	}
	if untracked := a.untracked.Peek(); len(untracked) > 0 {
		a.openWorkingDiff(untracked[0].Path)
	}
}

// addUnversioned is the Commit toolbar's Add: stage the
// selected unversioned files, or all of them when none are
// selected. Staging is reversible (uncheck), so no confirm.
func (a *App) addUnversioned() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	var targets []git.Change
	selected := a.wdMany.PeekKeys()
	for _, c := range a.untracked.Peek() {
		if len(selected) == 0 || slices.Contains(selected, c.Path) {
			targets = append(targets, c)
		}
	}
	if len(targets) == 0 {
		return
	}
	repo := a.repo
	a.runOp("Adding to VCS", writeTimeout, func(ctx context.Context) (opResult, error) {
		for _, c := range targets {
			if err := repo.Stage(ctx, c); err != nil {
				return opResult{statusOnly: true}, err
			}
		}
		return opResult{statusOnly: true,
			status: fmt.Sprintf("Added %d file(s) to VCS", len(targets))}, nil
	})
}

// commitGroupMenu is the Commit toolbar's Group by menu.
func (a *App) commitGroupMenu(m *ui.Menu) {
	m.Item("Changelist").ID("group-changelist").
		Checked(!a.commitGroupByDir.Peek()).
		OnClick(func() {
			a.commitGroupByDir.Set(false)
			a.rebuildChangeRows()
			a.scheduleWindowSave()
		})
	m.Item("Directory").ID("group-directory").
		Checked(a.commitGroupByDir.Peek()).
		OnClick(func() {
			a.commitGroupByDir.Set(true)
			a.rebuildChangeRows()
			a.scheduleWindowSave()
		})
}

// commitMoreMenu is the Commit toolbar's overflow: the stash /
// shelve / changelist actions IntelliJ keeps off the main
// toolbar row (also in the Git menu).
func (a *App) commitMoreMenu(m *ui.Menu) {
	busy := a.busy.Peek() || !a.opened.Peek()
	changes := len(a.tracked.Peek()) + len(a.untracked.Peek())
	ok, _ := a.stashState()
	m.Item("Stash Changes…").ID("stash-open").
		Disabled(busy || (!ok && changes == 0) ||
			a.opState.Peek() != "" || a.conflictCount() > 0).
		OnClick(a.openStash)
	m.Item("Unstash Changes…").ID("unstash-open").Disabled(busy).
		OnClick(a.openUnstash)
	m.Separator()
	m.Item("Shelve Changes…").ID("shelve-open").
		Disabled(busy || changes == 0 ||
			a.opState.Peek() != "" || a.conflictCount() > 0).
		OnClick(func() {
			a.openShelve(slices.Concat(a.tracked.Peek(), a.untracked.Peek()))
		})
	m.Item("Unshelve Changes…").ID("unshelve-open").Disabled(busy).
		OnClick(a.openUnshelve)
	m.Separator()
	m.Item("New Changelist…").ID("cl-new").Disabled(busy).
		OnClick(a.openNewChangelist)
}

// closeWorkingDiff closes the working-diff tab (returning to
// the previous tab); clearWorkingDiff only clears the panel
// state behind it.
func (a *App) closeWorkingDiff() {
	if path := a.wdSelected.Peek(); path != "" {
		if _, ok := a.tabByID("wd:" + path); ok {
			a.closeEditorTab("wd:" + path)
			return
		}
	}
	a.clearWorkingDiff()
}

func (a *App) clearWorkingDiff() {
	a.suppressTabOpen++
	a.wdSelected.Set("")
	a.suppressTabOpen--
	a.wdHunks.Set(nil)
	a.wdNote.Set("")
	a.clearLineSelection()
}

// refreshWorkingDiff reloads the open diff after a status refresh
// (our own operation, or the watcher seeing an external edit), or
// closes it when the file is no longer changed.
func (a *App) refreshWorkingDiff() {
	path := a.wdSelected.Peek()
	if path == "" {
		return
	}
	if a.wdEditor.New.Modified() {
		// Unsaved edit in the diff: never clobber it with a
		// watcher/operation refresh. Save (or undo) first.
		a.wdNote.Set(path + " — unsaved edit in diff; Save before refreshing")
		return
	}
	c, ok := a.changeFor(path)
	if !ok {
		a.closeWorkingDiff()
		return
	}
	// Keep the side the user is reviewing while it still exists;
	// staging the last unstaged hunk flips to the staged side
	// instead of showing an empty diff.
	if git.WorkingKind(a.wdKind.Peek()) == git.WorkingUnstaged && !hasUnstaged(c) && hasStaged(c) {
		a.wdKind.Set(int(git.WorkingStaged))
	}
	if git.WorkingKind(a.wdKind.Peek()) == git.WorkingStaged && !hasStaged(c) && hasUnstaged(c) {
		a.wdKind.Set(int(git.WorkingUnstaged))
	}
	a.loadWorkingDiff()
}

func (a *App) loadWorkingDiff() {
	path := a.wdSelected.Peek()
	if path == "" || a.repo == nil {
		return
	}
	c, ok := a.changeFor(path)
	if !ok {
		a.closeWorkingDiff()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	wd, err := a.repo.WorkingDiff(ctx, c, git.WorkingKind(a.wdKind.Peek()))
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.wdCurrent = wd
	a.wdWholeOnly.Set(wd.WholeOnly != "")
	a.wdHunks.Set(wd.Hunks)
	a.clearLineSelection()
	if wd.TooLarge {
		a.setDiffContent(surfWorking, wd.Path, "", wd.Note+"\n")
	} else {
		// Binary sides render as image diff when decodable,
		// else the binary placeholder (diffbar.go).
		a.setDiffContent(surfWorking, wd.Path, wd.OldText, wd.NewText)
	}
	note := fmt.Sprintf("%s → %s", wd.OldLabel, wd.NewLabel)
	if c.PartiallyStaged() {
		note += "  ·  partially staged"
	}
	if wd.WholeOnly != "" {
		note += "  ·  " + wd.WholeOnly
	} else if len(wd.Hunks) > 0 {
		note += fmt.Sprintf("  ·  %d hunk(s)", len(wd.Hunks))
	}
	a.wdNote.Set(note)
}

func (a *App) setWorkingKind(kind git.WorkingKind) {
	if a.wdKind.Peek() == int(kind) {
		return
	}
	if a.wdEditor.New.Modified() {
		a.errMsg.Set("Save the edited working-tree side before switching diff sides.")
		return
	}
	a.wdKind.Set(int(kind))
	a.loadWorkingDiff()
}

// hunkAction runs one hunk operation through runOp; the status
// reload afterwards refreshes the diff from git's truth.
func (a *App) hunkAction(name string, op func(ctx context.Context, repo *git.Repo, c git.Change) error) {
	if a.wsMode() != git.WhitespaceNone {
		a.errMsg.Set("Partial staging is disabled while whitespace is ignored — show whitespace first.")
		return
	}
	if a.wdEditor.New.Modified() {
		a.errMsg.Set("Save the edited working-tree side before staging hunks or lines.")
		return
	}
	c, ok := a.changeFor(a.wdSelected.Peek())
	if !ok || a.repo == nil || a.busy.Peek() {
		return
	}
	repo := a.repo
	a.runOp(name, writeTimeout, func(ctx context.Context) (opResult, error) {
		return opResult{statusOnly: true, status: name + " done"}, op(ctx, repo, c)
	})
}

func (a *App) stageHunk(h git.Hunk) {
	a.hunkAction("Staging hunk", func(ctx context.Context, repo *git.Repo, c git.Change) error {
		return repo.StageHunk(ctx, c, h.Index, h.Fingerprint)
	})
}

func (a *App) unstageHunk(h git.Hunk) {
	a.hunkAction("Unstaging hunk", func(ctx context.Context, repo *git.Repo, c git.Change) error {
		return repo.UnstageHunk(ctx, c, h.Index, h.Fingerprint)
	})
}

// askDiscardHunk confirms before the irreversible discard.
func (a *App) askDiscardHunk(h git.Hunk) {
	a.discardHunk = h
	a.discardHunkOpen.Set(true)
}

func (a *App) doDiscardHunk() {
	h := a.discardHunk
	a.hunkAction("Discarding hunk", func(ctx context.Context, repo *git.Repo, c git.Change) error {
		return repo.DiscardHunk(ctx, c, h.Index, h.Fingerprint)
	})
}

// onLineSelection accumulates gutter drags into one mixed
// selection. The editor reports its current range on every
// click and drag movement, and holds only that latest range;
// finished ranges are committed here and painted back through
// SetExtraSelectedLines, so selecting old lines and then new
// lines (or a second range on the same side) keeps both. A
// report that shares an end with the latest range on the same
// side is that drag extending or shrinking, and replaces it; a
// report elsewhere commits the latest range and starts a new
// one. Clicking the single selected line clears the editor's
// range, which drops just the latest range, keeping the rest.
func (a *App) onLineSelection(r editor.DiffLineRange) {
	if _, ok := a.wdEditor.SelectedLines(); !ok {
		a.wdSelLatestOK = false
		a.syncLineSelection()
		return
	}
	latest := a.wdSelLatest
	sameDrag := a.wdSelLatestOK && r.Side == latest.Side &&
		(r.Start == latest.Start || r.Start == latest.End ||
			r.End == latest.Start || r.End == latest.End)
	if !sameDrag && a.wdSelLatestOK {
		a.wdSelCommitted = appendRange(a.wdSelCommitted, latest)
	}
	a.wdSelLatest, a.wdSelLatestOK = r, true
	a.syncLineSelection()
}

func appendRange(sel git.LineSelection, r editor.DiffLineRange) git.LineSelection {
	if r.Side == editor.DiffOld {
		sel.Old = append(sel.Old, [2]int{r.Start, r.End})
	} else {
		sel.New = append(sel.New, [2]int{r.Start, r.End})
	}
	return sel
}

// syncLineSelection publishes the normalized total (committed
// ranges plus the latest) and repaints the committed ranges as
// extra selections beside the editor's own latest range.
func (a *App) syncLineSelection() {
	total := a.wdSelCommitted
	if a.wdSelLatestOK {
		total = appendRange(total, a.wdSelLatest)
	}
	if normalized, err := total.Normalized(); err == nil {
		total = normalized
	}
	a.wdSelection.Set(total)
	var extras []editor.DiffLineRange
	for _, r := range a.wdSelCommitted.Old {
		extras = append(extras, editor.DiffLineRange{
			Side: editor.DiffOld, Start: r[0], End: r[1]})
	}
	for _, r := range a.wdSelCommitted.New {
		extras = append(extras, editor.DiffLineRange{
			Side: editor.DiffNew, Start: r[0], End: r[1]})
	}
	a.wdEditor.SetExtraSelectedLines(extras)
}

// clearLineSelection drops every accumulated range, editor
// painting included. Diff reloads clear it rather than pointing
// at moved lines.
func (a *App) clearLineSelection() {
	a.wdSelCommitted = git.LineSelection{}
	a.wdSelLatestOK = false
	a.wdSelection.Set(git.LineSelection{})
	a.wdEditor.SetSelectedLines(editor.DiffLineRange{}, false)
	a.wdEditor.SetExtraSelectedLines(nil)
}

// lineSelection is the accumulated selection as engine
// arguments; ok is false when nothing is selected.
func (a *App) lineSelection() (git.LineSelection, bool) {
	sel := a.wdSelection.Peek()
	return sel, !sel.Empty()
}

// selectionSummary names the selected ranges on both sides,
// 1-based as shown in the gutter.
func selectionSummary(sel git.LineSelection) string {
	format := func(side string, ranges [][2]int) string {
		if len(ranges) == 0 {
			return ""
		}
		parts := make([]string, len(ranges))
		for i, r := range ranges {
			parts[i] = fmt.Sprintf("%d–%d", r[0]+1, r[1]+1)
		}
		return side + " lines " + strings.Join(parts, ", ")
	}
	oldPart, newPart := format("old", sel.Old), format("new", sel.New)
	switch {
	case oldPart != "" && newPart != "":
		return oldPart + " and " + newPart
	case oldPart != "":
		return oldPart
	default:
		return newPart
	}
}

func (a *App) stageSelectedLines() {
	sel, ok := a.lineSelection()
	if !ok {
		return
	}
	fp := a.wdCurrent.Fingerprint
	a.hunkAction("Staging lines", func(ctx context.Context, repo *git.Repo, c git.Change) error {
		return repo.StageLinesSelection(ctx, c, sel, fp)
	})
}

func (a *App) unstageSelectedLines() {
	sel, ok := a.lineSelection()
	if !ok {
		return
	}
	fp := a.wdCurrent.Fingerprint
	a.hunkAction("Unstaging lines", func(ctx context.Context, repo *git.Repo, c git.Change) error {
		return repo.UnstageLinesSelection(ctx, c, sel, fp)
	})
}

// askDiscardSelectedLines confirms before the irreversible
// line discard, capturing the selection and fingerprint it was
// asked with so a refresh under the dialog cannot retarget it
// (a changed diff then refuses on the fingerprint).
func (a *App) askDiscardSelectedLines() {
	sel, ok := a.lineSelection()
	if !ok {
		return
	}
	a.discardLinesSel = sel
	a.discardLinesFP = a.wdCurrent.Fingerprint
	a.discardLinesOpen.Set(true)
}

func (a *App) doDiscardSelectedLines() {
	sel, fp := a.discardLinesSel, a.discardLinesFP
	a.hunkAction("Discarding lines", func(ctx context.Context, repo *git.Repo, c git.Change) error {
		return repo.DiscardLinesSelection(ctx, c, sel, fp)
	})
}

// rollbackTargetsFor is what a row menu acts on: the
// multi-selection when the clicked row is part of one (tracked and
// unversioned together), else the clicked file alone.
func (a *App) rollbackTargetsFor(clicked git.Change) []git.Change {
	if a.wdMany.PeekLen() > 1 && a.wdMany.PeekHas(clicked.Path) {
		var targets []git.Change
		for _, c := range slices.Concat(a.tracked.Peek(), a.untracked.Peek()) {
			if a.wdMany.PeekHas(c.Path) {
				targets = append(targets, c)
			}
		}
		if len(targets) > 1 {
			return targets
		}
	}
	return []git.Change{clicked}
}

// changeMenu is the Changes/Unversioned row context menu.
func (a *App) changeMenu(clicked git.Change) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		targets := a.rollbackTargetsFor(clicked)
		busy := a.busy.Peek()
		m.Item("Show Diff").Disabled(busy).
			OnClick(func() { a.openWorkingDiff(clicked.Path) })
		if len(targets) == 1 {
			m.Item("Compare HEAD/Staged/Local…").ID("change-three-pane").
				Disabled(busy).
				OnClick(func() { a.openThreePane(clicked.Path) })
		}
		if len(targets) == 1 {
			deleted := clicked.Worktree == 'D'
			m.Item("Open File").ID("change-open").Disabled(busy || deleted).
				OnClick(func() { a.openFile(clicked.Path) })
			m.Item("Annotate").ID("change-annotate").Disabled(busy || deleted).
				OnClick(func() { a.openBlame(clicked.Path, "") })
			m.Item("File History").ID("change-history").Disabled(busy).
				OnClick(func() { a.openHistory(clicked.Path, "") })
		}
		if len(targets) == 1 && clicked.Untracked() {
			m.Item("Add to .gitignore…").ID("change-ignore").Disabled(busy).
				OnClick(func() { a.openIgnore(clicked.Path, false) })
		}
		m.Item("Ignored Files…").ID("change-ignored").Disabled(busy).
			OnClick(a.openIgnoredFiles)
		m.Separator()
		// Move to Changelist (IntelliJ): the multi-selection when
		// the clicked row is part of one.
		m.Submenu("Move to Changelist", func(m *ui.Menu) {
			for _, list := range a.clState.SortedLists() {
				list := list
				item := m.Item(list.Name)
				if len(targets) == 1 && a.clState.ListOf(clicked.Path) == list.ID {
					item.Disabled(true).Subtitle("Current changelist")
				} else {
					item.Disabled(busy).OnClick(func() {
						a.moveToChangelist(targets, list.ID)
					})
				}
			}
			m.Separator()
			m.Item("New Changelist…").Disabled(busy).OnClick(a.openNewChangelist)
		})
		shelveLabel := "Shelve Changes…"
		if len(targets) > 1 {
			shelveLabel = fmt.Sprintf("Shelve %d Files…", len(targets))
		}
		shelveItem := m.Item(shelveLabel)
		switch {
		case busy:
			shelveItem.Disabled(true)
		case a.opState.Peek() != "":
			shelveItem.Disabled(true).
				Subtitle("Finish the " + a.opState.Peek() + " first")
		case slices.ContainsFunc(targets, func(c git.Change) bool { return c.Conflicted() }):
			shelveItem.Disabled(true).Subtitle("Conflicted files cannot be shelved")
		default:
			shelveItem.OnClick(func() { a.openShelve(targets) })
		}
		silentItem := m.Item("Shelve Silently")
		if busy || a.opState.Peek() != "" ||
			slices.ContainsFunc(targets, func(c git.Change) bool { return c.Conflicted() }) {
			silentItem.Disabled(true)
		} else {
			silentItem.OnClick(func() { a.shelveSilently(targets) })
		}
		m.Separator()
		patchLabel := "Create Patch…"
		if len(targets) > 1 {
			patchLabel = fmt.Sprintf("Create Patch from %d Files…", len(targets))
		}
		m.Item(patchLabel).ID("change-create-patch").Disabled(busy).
			OnClick(func() { a.openCreatePatchFromChanges(targets) })
		if len(targets) == 1 && !clicked.Conflicted() {
			if clicked.Staged() && !clicked.PartiallyStaged() {
				m.Item("Unstage").Disabled(busy).
					OnClick(func() { a.toggleStage(clicked) })
			} else {
				m.Item("Stage").Disabled(busy).
					OnClick(func() { a.toggleStage(clicked) })
			}
		}
		label := "Rollback…"
		if allUntracked(targets) {
			label = "Delete…"
		}
		if len(targets) > 1 {
			label = fmt.Sprintf("Rollback %d Files…", len(targets))
			if allUntracked(targets) {
				label = fmt.Sprintf("Delete %d Files…", len(targets))
			}
		}
		item := m.Item(label).Danger()
		switch {
		case busy:
			item.Disabled(true)
		case a.opState.Peek() != "":
			item.Disabled(true).
				Subtitle("Finish the " + a.opState.Peek() + " first")
		case slices.ContainsFunc(targets, func(c git.Change) bool { return c.Conflicted() }):
			item.Disabled(true).Subtitle("Conflicted files cannot be rolled back")
		default:
			item.OnClick(func() { a.openRollback(targets) })
		}
	}
}

func allUntracked(changes []git.Change) bool {
	return len(changes) > 0 && !slices.ContainsFunc(changes,
		func(c git.Change) bool { return !c.Untracked() })
}

// rollbackLine says what rollback does to one file, for the dialog.
func rollbackLine(c git.Change) string {
	switch {
	case c.Untracked():
		return c.Path + " — untracked; deleted only if you check the box below"
	case c.OrigPath != "":
		return fmt.Sprintf("%s — restore %s from HEAD, delete %s", c.Path, c.OrigPath, c.Path)
	case c.Index == 'A':
		return c.Path + " — staged new file; deleted from index and working tree"
	case c.Index == 'D' || c.Worktree == 'D':
		return c.Path + " — deleted file restored from HEAD"
	default:
		return c.Path + " — staged and unstaged changes discarded, restored to HEAD"
	}
}

func (a *App) openRollback(targets []git.Change) {
	if a.busy.Peek() || len(targets) == 0 {
		return
	}
	a.rollbackTargets = targets
	a.rollbackList.Set(targets)
	// Never pre-checked: deleting untracked files is its own
	// explicit choice every time.
	a.rollbackDeleteUntracked.Set(false)
	// Confirmation off: tracked rollback runs at once; any
	// untracked target keeps the dialog (its delete checkbox
	// is a per-operation choice, never a remembered default).
	if !a.d5s().settings.ConfirmRollback &&
		!slices.ContainsFunc(targets, func(c git.Change) bool { return c.Untracked() }) {
		a.doRollback()
		return
	}
	a.rollbackOpen.Set(true)
}

// rollbackState is whether the dialog's confirm can run, and why
// not when it cannot.
func (a *App) rollbackState() (bool, string) {
	switch {
	case a.busy.Get():
		return false, a.opStatus.Get()
	case a.opState.Get() != "":
		return false, "Finish the " + a.opState.Get() + " with Continue or Abort first"
	case slices.ContainsFunc(a.rollbackTargets, func(c git.Change) bool { return c.Conflicted() }):
		return false, "Conflicted files cannot be rolled back — resolve them first"
	case allUntracked(a.rollbackTargets) && !a.rollbackDeleteUntracked.Get():
		return false, "Check the box to delete these untracked files"
	default:
		return true, ""
	}
}

func (a *App) doRollback() {
	if ok, _ := a.rollbackState(); !ok || a.repo == nil {
		return
	}
	targets := a.rollbackTargets
	deleteUntracked := a.rollbackDeleteUntracked.Peek()
	repo := a.repo
	a.rollbackOpen.Set(false)
	a.runOp("Rolling back", writeTimeout, func(ctx context.Context) (opResult, error) {
		result, err := repo.Rollback(ctx, targets, deleteUntracked)
		if err != nil {
			return opResult{statusOnly: true}, err
		}
		status := fmt.Sprintf("Rolled back %d file(s)", len(result.RolledBack))
		if len(result.Deleted) > 0 {
			status += fmt.Sprintf(", deleted %d", len(result.Deleted))
		}
		if len(result.LeftUntracked) > 0 {
			status += fmt.Sprintf(", kept %d untracked", len(result.LeftUntracked))
		}
		return opResult{statusOnly: true, status: status}, nil
	})
}

// workingDiffPanel is the local-changes diff editor tab while a change is
// selected: side toggle, hunk actions, line-selection action, and
// the diff itself.
func (a *App) workingDiffPanel() {
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 8), s.Gap(4), s.Align(s.Center), barWrap,
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(func() string { return a.wdSelected.Get() + " — HEAD vs Working Tree" }).
				Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, s.Grow(1), s.Shrink(1), s.MinWidth(0))
			ui.Button(a.L("Unstaged")).Key("wd-unstaged").Style(s.Shrink(1), s.MinWidth(0), s.Padding(0, 6)).Label("Unstaged diff, Index to Working Tree").
				Disabled(func() bool {
					_ = a.tracked.Get() // re-evaluate as staging changes
					_ = a.untracked.Get()
					c, ok := a.changeFor(a.wdSelected.Get())
					return !ok || !hasUnstaged(c) ||
						a.wdKind.Get() == int(git.WorkingUnstaged)
				}).OnClick(func() { a.setWorkingKind(git.WorkingUnstaged) })
			ui.Button(a.L("Staged")).Key("wd-staged").Style(s.Shrink(1), s.MinWidth(0), s.Padding(0, 6)).Label("Staged diff, HEAD to Index").
				Disabled(func() bool {
					_ = a.tracked.Get()
					_ = a.untracked.Get()
					c, ok := a.changeFor(a.wdSelected.Get())
					return !ok || !hasStaged(c) ||
						a.wdKind.Get() == int(git.WorkingStaged)
				}).OnClick(func() { a.setWorkingKind(git.WorkingStaged) })
			ui.Button(a.L("Annotate")).Key("wd-annotate").Style(s.Shrink(1), s.MinWidth(0), s.Padding(0, 6)).
				Label("Annotate this file").
				OnClick(func() { a.openBlame(a.wdSelected.Peek(), "") })
			ui.Button(a.L("History")).Key("wd-history").Style(s.Shrink(1), s.MinWidth(0), s.Padding(0, 6)).
				Label("File history of this file").
				OnClick(func() { a.openHistory(a.wdSelected.Peek(), "") })
			ui.Button("✕").Key("wd-exit").Style(s.Shrink(0)).Label("Close local changes diff").
				OnClick(a.closeWorkingDiff)
		})
		ui.Text(a.wdNote).Style(s.FontSize(11), muted, oneLine, s.Padding(4, 8))
		ui.Show(func() bool { return len(a.wdHunks.Get()) > 0 && !a.wdWholeOnly.Get() }, func() {
			ui.List(a.wdHunks, func(h git.Hunk) string {
				return fmt.Sprintf("%d-%s", h.Index, h.Fingerprint)
			}, func(h git.Hunk, _ ui.ListRow) {
				ui.Row().Style(s.Height(26), s.Padding(0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("Hunk %d  +%d −%d  %s", h.Index+1,
							h.Added, h.Deleted, hunkContext(h.Header))
					}).Style(s.FontSize(11), oneLine, s.Grow(1))
					ui.Show(func() bool {
						return a.wdKind.Get() == int(git.WorkingUnstaged)
					}, func() {
						ui.Button(a.L("Stage hunk")).Key(fmt.Sprintf("hunk-stage-%d", h.Index)).
							Label(fmt.Sprintf("Stage hunk %d of %s", h.Index+1, a.wdSelected.Peek())).
							Disabled(func() bool { return a.busy.Get() || a.diffWS.Get() != "Show" }).
							OnClick(func() { a.stageHunk(h) })
						ui.Button(a.L("Discard hunk…")).Key(fmt.Sprintf("hunk-discard-%d", h.Index)).
							Label(fmt.Sprintf("Discard hunk %d of %s", h.Index+1, a.wdSelected.Peek())).
							Disabled(func() bool { return a.busy.Get() || a.diffWS.Get() != "Show" }).
							OnClick(func() { a.askDiscardHunk(h) })
					})
					ui.Show(func() bool {
						return a.wdKind.Get() == int(git.WorkingStaged)
					}, func() {
						ui.Button(a.L("Unstage hunk")).Key(fmt.Sprintf("hunk-unstage-%d", h.Index)).
							Label(fmt.Sprintf("Unstage hunk %d of %s", h.Index+1, a.wdSelected.Peek())).
							Disabled(func() bool { return a.busy.Get() || a.diffWS.Get() != "Show" }).
							OnClick(func() { a.unstageHunk(h) })
					})
				})
			}).RowHeight(26).Label("Hunks").Style(s.Height(104), s.Width(s.Fill))
			ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(8), s.Align(s.Center), barWrap).Children(func() {
				ui.Text(func() string {
					sel := a.wdSelection.Get()
					if sel.Empty() {
						return "Drag line numbers to select lines — old and new accumulate, ranges are global and can span hunks"
					}
					return "Selected " + selectionSummary(sel) +
						" · global lines, can span hunks"
				}).Style(s.FontSize(11), muted, oneLine, s.Grow(1), shrinky)
				ui.Button(a.L("Clear")).Key("wd-clear-lines").Style(shrinky).
					Label("Clear line selection").
					Disabled(func() bool {
						return a.busy.Get() || a.wdSelection.Get().Empty()
					}).
					OnClick(a.clearLineSelection)
				ui.Show(func() bool {
					return a.wdKind.Get() == int(git.WorkingUnstaged)
				}, func() {
					ui.Button(a.L("Stage lines")).Key("wd-stage-lines").
						Label("Stage selected lines").
						Disabled(func() bool {
							return a.busy.Get() || a.wdSelection.Get().Empty() || a.diffWS.Get() != "Show"
						}).
						OnClick(a.stageSelectedLines)
					ui.Button(a.L("Discard lines…")).Key("wd-discard-lines").
						Label("Discard selected lines").
						Disabled(func() bool {
							return a.busy.Get() || a.wdSelection.Get().Empty() || a.diffWS.Get() != "Show"
						}).
						OnClick(a.askDiscardSelectedLines)
				})
				ui.Show(func() bool {
					return a.wdKind.Get() == int(git.WorkingStaged)
				}, func() {
					ui.Button(a.L("Unstage lines")).Key("wd-unstage-lines").
						Label("Unstage selected lines").
						Disabled(func() bool {
							return a.busy.Get() || a.wdSelection.Get().Empty() || a.diffWS.Get() != "Show"
						}).
						OnClick(a.unstageSelectedLines)
				})
			})
		})
		a.diffOptionsBar(surfWorking)
		a.diffBody(surfWorking, "Local changes diff")
	})
}

// hunkContext is the @@ header's trailing context (the enclosing
// function git names), "" when there is none.
func hunkContext(header string) string {
	parts := strings.SplitN(header, "@@", 3)
	if len(parts) < 3 {
		return ""
	}
	return strings.TrimSpace(parts[2])
}

// changesDialogs hosts the Rollback dialog and the discard-hunk
// confirm.
func (a *App) changesDialogs() {
	ui.Dialog(a.rollbackOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(func() string {
			if allUntracked(a.rollbackTargets) {
				return fmt.Sprintf("Delete %d Untracked File(s)?", len(a.rollbackTargets))
			}
			return fmt.Sprintf("Rollback %d File(s)?", len(a.rollbackTargets))
		}).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.lt("These uncommitted changes will be discarded. This cannot be undone — there is no safety stash.")).
			Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		ui.List(a.rollbackList, func(c git.Change) string { return c.Path },
			func(c git.Change, _ ui.ListRow) {
				ui.Text(rollbackLine(c)).Style(s.FontSize(12), oneLine)
			}).RowHeight(22).Label("Files to roll back").
			Style(s.Height(132), s.Width(s.Fill))
		ui.Show(func() bool {
			_ = a.rollbackOpen.Get()
			return slices.ContainsFunc(a.rollbackTargets,
				func(c git.Change) bool { return c.Untracked() })
		}, func() {
			ui.Checkbox(a.rollbackDeleteUntracked,
				"Also delete the untracked files listed above").
				Label("Also delete untracked files")
		})
		ui.Text(func() string { _, reason := a.rollbackState(); return reason }).
			Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("rollback-cancel").
				OnClick(func() { a.rollbackOpen.Set(false) })
			ui.PrimaryButton(func() string {
				if allUntracked(a.rollbackTargets) {
					return "Delete"
				}
				return "Rollback"
			}).Key("rollback-confirm").Label("Confirm rollback").
				Disabled(func() bool { ok, _ := a.rollbackState(); return !ok }).
				OnClick(a.doRollback)
		})
	})
	ui.AlertDialog(a.discardLinesOpen,
		func() string {
			return fmt.Sprintf("Discard selected lines of %s?", a.wdSelected.Peek())
		},
		func() string {
			return fmt.Sprintf("The selected %s will be discarded from the working tree. "+
				"The index is untouched, so staged changes stay staged. This cannot be undone.",
				selectionSummary(a.discardLinesSel))
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Discard Lines", Destructive: true, OnClick: a.doDiscardSelectedLines})
	ui.AlertDialog(a.discardHunkOpen,
		func() string {
			return fmt.Sprintf("Discard hunk %d of %s?", a.discardHunk.Index+1, a.wdSelected.Peek())
		},
		func() string {
			return "This hunk's working-tree changes will be discarded. " +
				"The index is untouched, so staged changes stay staged. This cannot be undone."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Discard Hunk", Destructive: true, OnClick: a.doDiscardHunk})
}
