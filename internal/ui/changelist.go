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

// Changelists and Shelve/Unshelve, IntelliJ/Rebased shape.
//
// The Commit panel groups tracked changes under changelist
// headers (Default first, active marked); unversioned files stay
// in their own section as IntelliJ shows them, but carry an
// assignment too, so staging one lands it in its list. New
// changes join the active list. Commit takes the active list's
// checked (staged) files only — other lists' staged work stays
// staged (git.CommitScoped). Each list keeps its own
// commit-message draft, persisted in .git/headlane/.
//
// Shelve… parks the selected changes (or all, from the panel
// header) as a patch shelf and clears them from the tree;
// Shelve Silently does it without the dialog. Unshelve… lists
// shelves with a file preview and patch text, applies with a
// three-way merge, optionally into a chosen changelist, and
// deletes shelves behind a confirm. A failed unshelve keeps the
// shelf and says so.

// changeRow is one row of the grouped Changes list: a changelist
// header, a directory header (Group by Directory), or a changed
// file under it.
type changeRow struct {
	header bool
	list   git.Changelist
	dir    string // directory header label, "" for other rows
	count  int    // files in the group, header rows only
	change git.Change
}

func (r changeRow) key() string {
	if r.dir != "" {
		return "dir:" + r.list.ID + ":" + r.dir
	}
	if r.header {
		return "cl:" + r.list.ID
	}
	return r.change.Path
}

// loadChangelists reads the persisted grouping when the open
// repository changes, and puts the active list's draft in the
// message box. A corrupt file banners and starts from Default.
func (a *App) loadChangelists(repo *git.Repo) {
	if a.clLoadedFor == repo.Root {
		return
	}
	a.clLoadedFor = repo.Root
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	state, err := repo.LoadChangelists(ctx)
	a.clState = state
	a.msg.Set(state.Active().Message)
	if err != nil {
		a.errMsg.Set(err.Error())
	}
}

func (a *App) saveChangelists() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	if err := a.repo.SaveChangelists(ctx, a.clState); err != nil {
		a.errMsg.Set(err.Error())
	}
}

// persistDraft stores the message box text as the active list's
// draft. Called on list switch and before operations that reload.
func (a *App) persistDraft() {
	a.clState.SetMessage(a.clState.ActiveID, a.msg.Peek())
	a.saveChangelists()
}

// rebuildChangeRows regroups the tracked changes under their
// changelist headers. Empty lists still show (IntelliJ shows the
// group), except a lone empty Default over a clean tree, which
// would be noise.
func (a *App) rebuildChangeRows() {
	tracked := a.tracked.Peek()
	lists := a.clState.SortedLists()
	var rows []changeRow
	for _, list := range lists {
		var files []git.Change
		for _, c := range tracked {
			if a.clState.ListOf(c.Path) == list.ID {
				files = append(files, c)
			}
		}
		if len(files) == 0 && len(lists) == 1 {
			continue
		}
		rows = append(rows, changeRow{header: true, list: list, count: len(files)})
		if a.commitGroupByDir != nil && a.commitGroupByDir.Peek() {
			// Group by Directory: directory sub-headers inside
			// each changelist, files sorted under them.
			dirs := map[string][]git.Change{}
			var order []string
			for _, c := range files {
				dir := "."
				if i := strings.LastIndex(c.Path, "/"); i >= 0 {
					dir = c.Path[:i]
				}
				if _, ok := dirs[dir]; !ok {
					order = append(order, dir)
				}
				dirs[dir] = append(dirs[dir], c)
			}
			slices.Sort(order)
			for _, dir := range order {
				rows = append(rows, changeRow{list: list, dir: dir,
					count: len(dirs[dir])})
				for _, c := range dirs[dir] {
					rows = append(rows, changeRow{change: c})
				}
			}
			continue
		}
		for _, c := range files {
			rows = append(rows, changeRow{change: c})
		}
	}
	a.clRows.Set(rows)
}

// activePaths is the tracked paths in the active changelist —
// the commit scope.
func (a *App) activePaths() []string {
	return a.clState.PathsIn(a.clState.ActiveID, a.tracked.Peek())
}

// stagedInActive counts checked files Commit would take;
// stagedElsewhere counts staged files it would leave staged.
func (a *App) stagedInActive() (active, elsewhere int) {
	for _, c := range a.tracked.Peek() {
		if !c.Staged() || c.Conflicted() {
			continue
		}
		if a.clState.ListOf(c.Path) == a.clState.ActiveID {
			active++
		} else {
			elsewhere++
		}
	}
	return active, elsewhere
}

func (a *App) setActiveChangelist(id string) {
	if a.busy.Peek() || id == a.clState.ActiveID {
		return
	}
	a.persistDraft()
	if err := a.clState.SetActive(id); err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.msg.Set(a.clState.Active().Message)
	a.saveChangelists()
	a.rebuildChangeRows()
	a.opStatus.Set("Active changelist: " + a.clState.Active().Name)
}

func (a *App) openNewChangelist() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.clNewName.Set("")
	a.clNewActive.Set(false)
	a.clNewOpen.Set(true)
}

func (a *App) confirmNewChangelist() {
	name := strings.TrimSpace(a.clNewName.Peek())
	list, err := a.clState.Create(name)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.clNewOpen.Set(false)
	if a.clNewActive.Peek() {
		// persistDraft inside setActiveChangelist saves too.
		a.setActiveChangelist(list.ID)
		return
	}
	a.saveChangelists()
	a.rebuildChangeRows()
	a.opStatus.Set("Changelist '" + list.Name + "' created")
}

func (a *App) openRenameChangelist(list git.Changelist) {
	a.clRenameID = list.ID
	a.clRenameName.Set(list.Name)
	a.clRenameOpen.Set(true)
}

func (a *App) confirmRenameChangelist() {
	if err := a.clState.Rename(a.clRenameID, a.clRenameName.Peek()); err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.clRenameOpen.Set(false)
	a.saveChangelists()
	a.rebuildChangeRows()
}

func (a *App) openDeleteChangelist(list git.Changelist) {
	a.clDeleteID = list.ID
	a.clDeleteOpen.Set(true)
}

func (a *App) confirmDeleteChangelist() {
	wasActive := a.clState.ActiveID == a.clDeleteID
	if wasActive {
		a.persistDraft()
	}
	if err := a.clState.Delete(a.clDeleteID); err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.clDeleteOpen.Set(false)
	if wasActive {
		a.msg.Set(a.clState.Active().Message)
	}
	a.saveChangelists()
	a.rebuildChangeRows()
	a.opStatus.Set("Changelist deleted; its files moved to Default")
}

// moveToChangelist moves the menu's targets (multi-selection when
// the clicked row is part of one) to a list.
func (a *App) moveToChangelist(targets []git.Change, id string) {
	paths := make([]string, len(targets))
	for i, c := range targets {
		paths[i] = c.Path
	}
	if err := a.clState.Assign(paths, id); err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.saveChangelists()
	a.rebuildChangeRows()
	if list, ok := a.clState.List(id); ok {
		a.opStatus.Set(fmt.Sprintf("Moved %d file(s) to '%s'", len(paths), list.Name))
	}
}

// changesInList is every change (tracked + unversioned) assigned
// to a list.
func (a *App) changesInList(id string) []git.Change {
	var out []git.Change
	for _, c := range slices.Concat(a.tracked.Peek(), a.untracked.Peek()) {
		if a.clState.ListOf(c.Path) == id && !c.Conflicted() {
			out = append(out, c)
		}
	}
	return out
}

// batchCheck stages or unstages every file in a list at once
// (IntelliJ's group checkbox), one git call.
func (a *App) batchCheck(list git.Changelist, stage bool) {
	changes := a.changesInList(list.ID)
	if a.busy.Peek() || a.repo == nil || len(changes) == 0 {
		return
	}
	repo := a.repo
	name := "Staging changelist"
	if !stage {
		name = "Unstaging changelist"
	}
	a.runOp(name, writeTimeout, func(ctx context.Context) (opResult, error) {
		var err error
		if stage {
			err = repo.StageChanges(ctx, changes)
		} else {
			err = repo.UnstageChanges(ctx, changes)
		}
		return opResult{statusOnly: true,
			status: fmt.Sprintf("%s '%s': %d file(s)", name, list.Name, len(changes))}, err
	})
}

// commitChangelist is the explicit IntelliJ-semantics action:
// stage everything in the list, make it active, and commit it
// with the list's draft message. Without a draft it stages and
// activates only, saying so — never invents a message. This is
// opt-in per click; plain Commit still takes checked files only.
func (a *App) commitChangelist(list git.Changelist) {
	changes := a.changesInList(list.ID)
	if a.busy.Peek() || a.repo == nil || len(changes) == 0 {
		return
	}
	a.persistDraft()
	if list.ID != a.clState.ActiveID {
		if err := a.clState.SetActive(list.ID); err != nil {
			a.errMsg.Set(err.Error())
			return
		}
		a.msg.Set(a.clState.Active().Message)
		a.saveChangelists()
		a.rebuildChangeRows()
	}
	repo := a.repo
	message := strings.TrimSpace(a.msg.Peek())
	include := a.activePaths()
	for _, c := range changes {
		if !slices.Contains(include, c.Path) {
			include = append(include, c.Path)
		}
	}
	opts := a.commitOptions()
	activeID := list.ID
	a.runOp("Committing changelist", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.StageChanges(ctx, changes); err != nil {
			return opResult{statusOnly: true}, err
		}
		if message == "" {
			return opResult{statusOnly: true, status: fmt.Sprintf(
				"Staged all %d file(s) in '%s' — write a message, then Commit",
				len(changes), list.Name)}, nil
		}
		hash, err := repo.CommitScopedWithOptions(ctx, message, include, opts)
		if err != nil {
			return opResult{statusOnly: true}, err
		}
		return opResult{status: "Committed " + shortHash(hash), clearMsg: true, selectHead: true,
			after: func(error) bool {
				a.clState.SetMessage(activeID, "")
				a.saveChangelists()
				a.afterCommitLanded()
				return false
			}}, nil
	})
}

// changelistHeaderMenu is a group header's context menu.
func (a *App) changelistHeaderMenu(list git.Changelist) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		busy := a.busy.Peek()
		if list.ID != a.clState.ActiveID {
			m.Item("Set Active").Disabled(busy).
				OnClick(func() { a.setActiveChangelist(list.ID) })
		}
		n := len(a.changesInList(list.ID))
		m.Item("Check All Files").ID("cl-check-all").Disabled(busy || n == 0).
			OnClick(func() { a.batchCheck(list, true) })
		m.Item("Uncheck All Files").ID("cl-uncheck-all").Disabled(busy || n == 0).
			OnClick(func() { a.batchCheck(list, false) })
		m.Item("Commit Changelist (stage all)…").ID("cl-commit-list").
			Disabled(busy || n == 0).
			Subtitle("Stages every file in the list, then commits with its draft").
			OnClick(func() { a.commitChangelist(list) })
		m.Separator()
		m.Item("New Changelist…").Disabled(busy).OnClick(a.openNewChangelist)
		m.Item("Rename…").Disabled(busy).
			OnClick(func() { a.openRenameChangelist(list) })
		del := m.Item("Delete Changelist…").Danger()
		if list.ID == git.DefaultChangelistID {
			del.Disabled(true).Subtitle("Default cannot be deleted")
		} else {
			del.Disabled(busy).OnClick(func() { a.openDeleteChangelist(list) })
		}
	}
}

// --- Shelve / Unshelve ---

// shelveTargetsFor is what Shelve acts on from a row menu: the
// multi-selection, else the clicked file. From the panel header
// it is every change.
func (a *App) openShelve(targets []git.Change) {
	if a.busy.Peek() || a.repo == nil || len(targets) == 0 {
		return
	}
	a.shelveTargets = targets
	a.shelveList.Set(targets)
	a.shelveName.Set("")
	a.shelveOpen.Set(true)
}

func (a *App) shelveState() (bool, string) {
	switch {
	case !a.opened.Get():
		return false, a.L("Open a repository first")
	case a.busy.Get():
		return false, a.opStatus.Get()
	case a.opState.Get() != "":
		return false, fmt.Sprintf(a.L("A %s is in progress — Continue or Abort it first"), a.opState.Get())
	case slices.ContainsFunc(a.shelveTargets, func(c git.Change) bool { return c.Conflicted() }):
		return false, a.L("Conflicted files cannot be shelved — resolve them first")
	case len(a.shelveTargets) == 0:
		return false, a.L("Nothing selected to shelve")
	default:
		return true, fmt.Sprintf(a.L("%d file(s) will be shelved and removed from the working tree"),
			len(a.shelveTargets))
	}
}

func (a *App) confirmShelve() {
	if ok, _ := a.shelveState(); !ok {
		return
	}
	a.shelveOpen.Set(false)
	a.doShelve(a.shelveName.Peek(), a.shelveTargets)
}

// shelveSilently shelves without the dialog, IntelliJ's Shelve
// Silently: default name, same removal, status line says where
// the work went.
func (a *App) shelveSilently(targets []git.Change) {
	if a.busy.Peek() || a.repo == nil || len(targets) == 0 ||
		a.opState.Peek() != "" ||
		slices.ContainsFunc(targets, func(c git.Change) bool { return c.Conflicted() }) {
		return
	}
	a.doShelve("", targets)
}

func (a *App) doShelve(name string, targets []git.Change) {
	repo := a.repo
	a.runOp("Shelving", writeTimeout, func(ctx context.Context) (opResult, error) {
		shelf, err := repo.Shelve(ctx, name, targets)
		if err != nil {
			return opResult{statusOnly: true}, err
		}
		return opResult{statusOnly: true,
			status: fmt.Sprintf("Shelved %d file(s): %s", len(targets), shelf.Name)}, nil
	})
}

func (a *App) openUnshelve() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.refreshShelfList()
	a.shelfRemove.Set(false)
	a.shelfTarget.Set(a.clState.Active().Name)
	a.unshelveOpen.Set(true)
}

func (a *App) refreshShelfList() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	shelves, err := a.repo.ListShelves(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	selected := a.shelfSelected.Peek()
	a.shelfList.Set(shelves)
	if !slices.ContainsFunc(shelves, func(s git.Shelf) bool { return s.ID == selected }) {
		if len(shelves) > 0 {
			a.shelfSelected.Set(shelves[0].ID)
		} else {
			a.shelfSelected.Set("")
		}
	}
	a.loadShelfPreview()
}

func (a *App) selectedShelf() git.Shelf {
	id := a.shelfSelected.Peek()
	for _, sh := range a.shelfList.Peek() {
		if sh.ID == id {
			return sh
		}
	}
	return git.Shelf{}
}

func (a *App) loadShelfPreview() {
	sh := a.selectedShelf()
	if a.repo == nil || sh.ID == "" {
		a.shelfFiles.Set(nil)
		a.shelfPatch.Set("")
		return
	}
	files := slices.Clone(sh.Files)
	for _, f := range sh.Untracked {
		files = append(files, git.FileChange{Path: f.Path})
	}
	a.shelfFiles.Set(files)
	a.shelfPicked.Replace(sh.Paths()...)
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	patch, err := a.repo.ShelfPatch(ctx, sh.ID)
	if err != nil {
		a.errMsg.Set(err.Error())
		patch = ""
	}
	if len(patch) > 64<<10 {
		patch = patch[:64<<10] + "\n… (patch preview truncated)\n"
	}
	a.shelfPatch.Set(patch)
}

func (a *App) changelistNames() []string {
	lists := a.clState.SortedLists()
	names := make([]string, len(lists))
	for i, l := range lists {
		names[i] = l.Name
	}
	return names
}

func (a *App) confirmUnshelve() {
	sh := a.selectedShelf()
	if a.busy.Peek() || a.repo == nil || sh.ID == "" {
		return
	}
	repo := a.repo
	remove := a.shelfRemove.Peek()
	targetName := a.shelfTarget.Peek()
	picked := a.shelfPicked.PeekKeys()
	opts := git.UnshelveOptions{RemoveAfter: remove, Unstaged: a.shelfUnstaged.Peek()}
	if len(picked) < len(sh.Paths()) {
		opts.Paths = picked
		opts.RemoveAfter = false // partial: shelf keeps the rest
	}
	a.unshelveOpen.Set(false)
	a.runOp("Unshelving", writeTimeout, func(ctx context.Context) (opResult, error) {
		shelf, err := repo.UnshelveWithOptions(ctx, sh.ID, opts)
		if err != nil {
			// Conflicts land in Changes for the merge tool; the
			// shelf is kept either way (engine guarantees it).
			return opResult{statusOnly: true}, err
		}
		return opResult{statusOnly: true,
			status: "Unshelved: " + shelf.Name,
			after: func(error) bool {
				// Land the restored files in the chosen list.
				for _, list := range a.clState.SortedLists() {
					if list.Name == targetName {
						_ = a.clState.Assign(shelf.Paths(), list.ID)
						a.saveChangelists()
						a.rebuildChangeRows()
						break
					}
				}
				return false
			}}, nil
	})
}

func (a *App) confirmRenameShelf() {
	sh := a.selectedShelf()
	if a.busy.Peek() || a.repo == nil || sh.ID == "" {
		return
	}
	repo := a.repo
	name := a.shelfRenameName.Peek()
	a.shelfRenameOpen.Set(false)
	a.runOp("Renaming shelf", writeTimeout, func(ctx context.Context) (opResult, error) {
		shelf, err := repo.RenameShelf(ctx, sh.ID, name)
		if err != nil {
			return opResult{}, err
		}
		return opResult{status: "Renamed shelf: " + shelf.Name,
			after: func(error) bool { a.refreshShelfList(); return false }}, nil
	})
}

func (a *App) doDeleteShelf() {
	sh := a.selectedShelf()
	if a.busy.Peek() || a.repo == nil || sh.ID == "" {
		return
	}
	repo := a.repo
	a.runOp("Deleting shelf", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.DeleteShelf(ctx, sh.ID); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Deleted shelf: " + sh.Name,
			after: func(error) bool { a.refreshShelfList(); return false }}, nil
	})
}

func (a *App) changelistDialogs() {
	ui.Dialog(a.clNewOpen, func(panel ui.Element) {
		panel.Style(s.Width(420))
		ui.Text(a.L("New Changelist")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.TextInput(a.clNewName).Placeholder("Name").
			OnSubmit(a.confirmNewChangelist).Label("Changelist name")
		ui.Checkbox(a.clNewActive, "Set active").Label("Set active")
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("cl-new-cancel").
				OnClick(func() { a.clNewOpen.Set(false) })
			ui.PrimaryButton(a.L("Create")).Key("cl-new-confirm").
				Disabled(func() bool { return strings.TrimSpace(a.clNewName.Get()) == "" }).
				OnClick(a.confirmNewChangelist)
		})
	})
	ui.Dialog(a.clRenameOpen, func(panel ui.Element) {
		panel.Style(s.Width(420))
		ui.Text(a.lt("Rename Changelist")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.TextInput(a.clRenameName).Placeholder("Name").
			OnSubmit(a.confirmRenameChangelist).Label("Changelist name")
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("cl-rename-cancel").
				OnClick(func() { a.clRenameOpen.Set(false) })
			ui.PrimaryButton(a.L("Rename")).Key("cl-rename-confirm").
				Disabled(func() bool { return strings.TrimSpace(a.clRenameName.Get()) == "" }).
				OnClick(a.confirmRenameChangelist)
		})
	})
	ui.AlertDialog(a.clDeleteOpen,
		func() string {
			if list, ok := a.clState.List(a.clDeleteID); ok {
				return "Delete changelist '" + list.Name + "'?"
			}
			return "Delete changelist?"
		},
		func() string {
			return "Its files move to the Default changelist. No changes are discarded."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Delete", Destructive: true, OnClick: a.confirmDeleteChangelist})

	ui.Dialog(a.shelveOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(a.L("Shelve Changes")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			_ = a.presRev.Get()
			return fmt.Sprintf(a.L("On branch %s"), a.branchLabel.Get())
		}).Style(s.FontSize(12), muted, oneLine)
		ui.TextInput(a.shelveName).Placeholder(a.L("Name (optional)")).
			OnSubmit(a.confirmShelve).Label("Shelf name")
		ui.List(a.shelveList, func(c git.Change) string { return c.Path },
			func(c git.Change, _ ui.ListRow) {
				ui.Row().Style(s.Height(22), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(c.Path).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(string(c.Code())).Style(s.FontSize(11),
						s.FontWeight(s.Bold), muted)
				})
			}).RowHeight(22).Label("Files to shelve").
			Style(s.Height(110), s.Width(s.Fill))
		ui.Text(func() string { _ = a.presRev.Get(); _, reason := a.shelveState(); return reason }).
			Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("shelve-cancel").
				OnClick(func() { a.shelveOpen.Set(false) })
			ui.PrimaryButton(a.L("Shelve Changes")).Key("shelve-confirm").
				Disabled(func() bool { ok, _ := a.shelveState(); return !ok }).
				OnClick(a.confirmShelve)
		})
	})

	ui.Dialog(a.unshelveOpen, func(panel ui.Element) {
		panel.Style(s.Width(620))
		ui.Text(a.L("Unshelve Changes")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			_ = a.presRev.Get()
			return fmt.Sprintf(a.L("Apply to branch %s"), a.branchLabel.Get())
		}).Style(s.FontSize(12), muted, oneLine)
		ui.Show(func() bool { return len(a.shelfList.Get()) == 0 }, func() {
			ui.Text(a.lt("No shelves")).Style(s.FontSize(12), muted)
		})
		ui.List(a.shelfList, func(sh git.Shelf) string { return sh.ID },
			func(sh git.Shelf, _ ui.ListRow) {
				ui.Row().Style(s.Height(26), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if a.shelfSelected.Get() == sh.ID {
							return "▸"
						}
						return " "
					}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
					ui.Button(sh.Name).Key("shelf-row-" + sh.ID).
						Label("Select shelf " + sh.Name).
						OnClick(func() {
							a.shelfSelected.Set(sh.ID)
							a.loadShelfPreview()
						})
					ui.Text(sh.Branch).Style(s.FontSize(11), muted, oneLine)
					ui.Text(sh.Created.Local().Format("2006-01-02 15:04")).
						Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(26).Label("Shelves").
			Style(s.Height(110), s.Width(s.Fill))
		ui.Text(func() string {
			_ = a.presRev.Get()
			if sh := a.selectedShelf(); sh.ID != "" {
				return fmt.Sprintf(a.L("Files in shelf  %d"), len(a.shelfFiles.Get()))
			}
			return ""
		}).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.List(a.shelfFiles, func(f git.FileChange) string { return f.Path },
			func(f git.FileChange, _ ui.ListRow) {
				ui.Row().Style(s.Height(22), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Button(func() string {
						if a.shelfPicked.Has(f.Path) {
							return "☑"
						}
						return "☐"
					}).Key("shelf-pick-" + f.Path).
						Label("Include " + f.Path + " in unshelve").
						OnClick(func() {
							a.shelfPicked.Toggle(f.Path)
						})
					ui.Button(f.Path).Key("shelf-diff-" + f.Path).
						Label("Show shelf diff for " + f.Path).
						Style(s.Grow(1)).
						OnClick(func() { a.openShelfFileDiff(f.Path) })
					if f.Binary {
						ui.Text(a.lt("binary")).Style(s.FontSize(11), muted, oneLine)
					} else if f.Added != 0 || f.Deleted != 0 {
						ui.Textf("+%d −%d", f.Added, f.Deleted).
							Style(s.FontSize(11), muted, oneLine)
					}
				})
			}).RowHeight(22).Label("Files in selected shelf").
			Style(s.Height(88), s.Width(s.Fill))
		ui.Text(a.shelfPatch).Style(s.FontSize(11), muted, s.Height(88))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Unshelve to changelist:")).Style(s.FontSize(12), muted)
			ui.Select(a.shelfTarget, a.changelistNames).Label("Unshelve to changelist")
		})
		ui.Checkbox(a.shelfUnstaged, a.L("Arrive unstaged (unchecked)")).
			Label("Unshelve arriving unstaged")
		ui.Text(func() string {
			_ = a.presRev.Get()
			picked := a.shelfPicked.Len()
			total := len(a.shelfFiles.Get())
			if picked < total {
				return fmt.Sprintf(a.L("Partial unshelve: %d of %d files — the shelf keeps the rest"), picked, total)
			}
			return ""
		}).Style(s.FontSize(12), muted)
		ui.Checkbox(a.shelfRemove, a.L("Remove shelf after successful unshelve")).
			Label("Remove shelf after successful unshelve")
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Rename…")).Key("shelf-rename").Label("Rename shelf").
				Disabled(func() bool {
					return a.busy.Get() || len(a.shelfList.Get()) == 0
				}).OnClick(func() {
				a.shelfRenameName.Set(a.selectedShelf().Name)
				a.shelfRenameOpen.Set(true)
			})
			ui.Button(a.L("Delete…")).Key("shelf-delete").Label("Delete shelf").
				Disabled(func() bool {
					return a.busy.Get() || len(a.shelfList.Get()) == 0
				}).OnClick(func() { a.deleteShelfOpen.Set(true) })
			ui.Button(a.lt("Export…")).Key("shelf-export").Label("Export shelf to a file").
				Disabled(func() bool {
					return a.busy.Get() || len(a.shelfList.Get()) == 0
				}).OnClick(a.exportSelectedShelf)
			ui.Button(a.lt("Import…")).Key("shelf-import").Label("Import shelf from a file").
				Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
				OnClick(a.importShelf)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Cancel")).Key("unshelve-cancel").
				OnClick(func() { a.unshelveOpen.Set(false) })
			ui.PrimaryButton(a.L("Unshelve Changes")).Key("unshelve-confirm").
				Disabled(func() bool {
					return a.busy.Get() || len(a.shelfList.Get()) == 0 ||
						a.opState.Get() != "" || a.shelfPicked.Len() == 0
				}).OnClick(a.confirmUnshelve)
		})
		ui.Show(func() bool { return a.opState.Get() != "" }, func() {
			ui.Text(func() string {
				_ = a.presRev.Get()
				return fmt.Sprintf(a.L("A %s is in progress — Continue or Abort it before unshelving."),
					a.opState.Get())
			}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		})
	})
	ui.Dialog(a.shelfRenameOpen, func(panel ui.Element) {
		panel.Style(s.Width(420))
		ui.Text(a.lt("Rename Shelf")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.TextInput(a.shelfRenameName).Placeholder(a.L("Name")).
			OnSubmit(a.confirmRenameShelf).Label("Shelf name")
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("shelf-rename-cancel").
				OnClick(func() { a.shelfRenameOpen.Set(false) })
			ui.PrimaryButton(a.L("Rename")).Key("shelf-rename-confirm").
				Disabled(func() bool { return strings.TrimSpace(a.shelfRenameName.Get()) == "" }).
				OnClick(a.confirmRenameShelf)
		})
	})
	ui.AlertDialog(a.deleteShelfOpen,
		func() string {
			return fmt.Sprintf(a.L("Delete shelf '%s'?"), a.selectedShelf().Name)
		},
		func() string {
			return a.L("The shelved changes will be permanently deleted. Unlike a stash, a shelf has no reflog behind it.")
		},
		ui.AlertButton{Label: a.L("Cancel")},
		ui.AlertButton{Label: a.L("Delete"), Destructive: true, OnClick: a.doDeleteShelf})
}
