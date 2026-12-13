package mainpage

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// The remaining IntelliJ/Rebased surfaces: graph parent/child
// navigation, Push All up to Here, Show Repository at Revision,
// Undo Last Commit, the merge queue (Apply Non-Conflicting
// Changes, Revert Resolution, auto-advance to the next conflict),
// the CRLF renormalize warning in the Commit panel, Directory
// History and History for Lines (selection history), and
// window/layout/session state persistence.
//
// Navigation selection follows Go to Hash (everyday.go): clear
// filters, page the Log until the commit is loaded, then set the
// selection. MyGo's Table exposes no scroll position, so — as
// with Go to Hash — selection is what moves; there is no scroll
// call to make.

// --- graph parent/child navigation (Alt+Up / Alt+Down)

// childOf is the first commit in display order (newest first)
// whose parents contain hash — the child IntelliJ's graph
// navigation lands on. Stash rows are not children: their single
// parent is their base, and landing on a stash entry while
// walking the graph would be a surprise.
func childOf(commits []git.Commit, hash string) (git.Commit, bool) {
	for _, c := range commits {
		if c.StashRef == "" && slices.Contains(c.Parents, hash) {
			return c, true
		}
	}
	return git.Commit{}, false
}

func commitByHash(commits []git.Commit, hash string) (git.Commit, bool) {
	for _, c := range commits {
		if c.Hash == hash {
			return c, true
		}
	}
	return git.Commit{}, false
}

// selectCommitInLog is the shared landing: clear filters, page
// until hash is loaded, select it. False when history ran out
// without it (a commit on no branch/tag).
func (a *App) selectCommitInLog(hash string) bool {
	a.clearLogFilter()
	for !slices.ContainsFunc(a.commits.Peek(), func(c git.Commit) bool {
		return c.Hash == hash
	}) && a.logHasMore.Peek() {
		before := len(a.rawCommits)
		a.loadMoreLog()
		if len(a.rawCommits) == before {
			break
		}
	}
	if !slices.ContainsFunc(a.commits.Peek(), func(c git.Commit) bool {
		return c.Hash == hash
	}) {
		return false
	}
	a.selected.Set(hash)
	a.selectedMany.Replace(hash)
	return true
}

// goToParent selects the selected commit's first parent, paging
// the Log until it is loaded.
func (a *App) goToParent() {
	if a.repo == nil || !a.opened.Peek() {
		return
	}
	cur := a.current()
	if cur.Hash == "" {
		a.opStatus.Set("Select a commit first — Go to Parent walks from the selection")
		return
	}
	if len(cur.Parents) == 0 {
		a.opStatus.Set(cur.Short + " is a root commit — it has no parent")
		return
	}
	parent := cur.Parents[0]
	if !a.selectCommitInLog(parent) {
		a.opStatus.Set(fmt.Sprintf(
			"Parent %s of %s is not in the Log's branches/tags history",
			shortHash(parent), cur.Short))
		return
	}
	if p, ok := commitByHash(a.commits.Peek(), parent); ok {
		a.opStatus.Set("Parent: " + p.Short + " '" + p.Subject + "'")
	}
}

// goToChild selects a loaded commit whose parents contain the
// selected commit. Children are newer than the selection, so if
// one is on a branch/tag it is already in the loaded page; not
// finding one means HEAD (or a tip whose child lives outside the
// Log's history), and the status line says so.
func (a *App) goToChild() {
	if a.repo == nil || !a.opened.Peek() {
		return
	}
	cur := a.current()
	if cur.Hash == "" {
		a.opStatus.Set("Select a commit first — Go to Child walks from the selection")
		return
	}
	child, ok := childOf(a.commits.Peek(), cur.Hash)
	if !ok {
		a.opStatus.Set("No child of " + cur.Short +
			" in the loaded Log — it is a branch tip, or its child is outside the Log's history")
		return
	}
	a.clearLogFilter()
	a.selected.Set(child.Hash)
	a.selectedMany.Replace(child.Hash)
	a.opStatus.Set("Child: " + child.Short + " '" + child.Subject + "'")
}

// --- Push All up to Here…

func (a *App) openPushUpTo(c git.Commit) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	preview, err := a.repo.PreviewPushUpTo(ctx, c.Hash)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.pushUpToTarget = c
	a.pushUpToPreview = preview
	a.pushUpToCommits.Set(preview.Commits)
	a.pushUpToOpen.Set(true)
}

func (a *App) doPushUpTo() {
	c := a.pushUpToTarget
	preview := a.pushUpToPreview
	a.pushUpToOpen.Set(false)
	repo := a.repo
	a.runOp("Pushing up to "+c.Short, remoteTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.PushUpTo(ctx, c.Hash); err != nil {
			return opResult{}, err
		}
		return opResult{status: fmt.Sprintf("Pushed %d commit(s) up to %s to %s/%s",
			len(preview.Commits), c.Short, preview.Remote, preview.Branch)}, nil
	})
}

// --- Show Repository at Revision…

func (a *App) openRepoAtRevision(c git.Commit) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	tree, err := a.repo.TreeAtRevision(ctx, c.Hash)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.repoRevTarget = c
	a.repoRevTree.Set(tree)
	a.repoRevQuery.Set("")
	a.repoRevSelected.Set("")
	a.repoRevNote.Set(fmt.Sprintf("%d entries at %s — click a file to read it",
		len(tree), c.Short))
	a.gapsEditor.Buffer.Reset("")
	a.repoRevOpen.Set(true)
}

// openRepoRevFile reads one file at the dialog's revision into
// the read-only pane (binary/oversize say so, via readForViewer).
func (a *App) openRepoRevFile(path string) {
	if a.repo == nil {
		return
	}
	a.repoRevSelected.Set(path)
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	content, err := readForViewer(ctx, a.repo, a.repoRevTarget.Hash, path)
	if err != nil {
		a.gapsEditor.Buffer.Reset("")
		a.repoRevNote.Set(err.Error())
		return
	}
	a.repoRevNote.Set(path + " @ " + a.repoRevTarget.Short + " · read-only")
	a.gapsEditor.Buffer.Reset(content)
	a.gapsEditor.Buffer.SetLanguage(editor.LanguageForText(path, content))
}

// filterTree is the repository-at-revision search: substring on
// the path, case-insensitive; empty query keeps everything.
func filterTree(tree []git.TreeEntry, query string) []git.TreeEntry {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return tree
	}
	var out []git.TreeEntry
	for _, e := range tree {
		if strings.Contains(strings.ToLower(e.Path), query) {
			out = append(out, e)
		}
	}
	return out
}

// --- Undo Last Commit…

func (a *App) openUndoLastCommit(c git.Commit) {
	if a.repo == nil || a.busy.Peek() || c.Hash != a.repo.Head {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	pushed, _ := a.repo.HeadPushed(ctx)
	a.undoTarget = c
	a.undoPushed = pushed
	a.undoOpen.Set(true)
}

// undoNote is the confirm's consequence line: where the changes
// and the message go, the pushed warning, and a draft that would
// be replaced.
func (a *App) undoNote() string {
	note := fmt.Sprintf("The commit is undone; its changes return to the working tree "+
		"and its message becomes the commit draft in changelist '%s'.",
		a.clState.Active().Name)
	if a.undoPushed {
		note += " This commit has already been pushed — undoing it rewrites " +
			"published history; the next push will need force-with-lease and " +
			"anyone who pulled it will diverge."
	}
	if draft := strings.TrimSpace(a.msg.Get()); draft != "" &&
		draft != strings.TrimSpace(a.undoTarget.Subject) {
		note += " The current message draft will be replaced."
	}
	return note
}

func (a *App) doUndoLastCommit() {
	c := a.undoTarget
	a.undoOpen.Set(false)
	repo := a.repo
	activeID := a.clState.ActiveID
	var result git.UndoResult
	a.runOp("Undoing "+c.Short, writeTimeout, func(ctx context.Context) (opResult, error) {
		var err error
		result, err = repo.UndoLastCommit(ctx, "")
		if err != nil {
			return opResult{}, err
		}
		return opResult{
			status: fmt.Sprintf("Undid %s — %d file(s) back in the working tree",
				shortHash(result.Hash), len(result.Files)),
			selectHead: true,
			after: func(err error) bool {
				if err == nil && result.Message != "" {
					// The message draft appears in the Commit
					// panel, persisted as the active list's draft.
					a.msg.Set(result.Message)
					a.clState.SetMessage(activeID, result.Message)
					a.saveChangelists()
				}
				return false
			},
		}, nil
	})
}

// --- CRLF renormalize warning

// crlfBannerText is the Commit-panel warning: how many files
// would change under the current line-ending configuration.
func crlfBannerText(r git.CRLFReport) string {
	if len(r.Files) == 0 {
		return ""
	}
	auto := r.AutoCRLF
	if auto == "" {
		auto = "unset"
	}
	eol := r.EOL
	if eol == "" {
		eol = "unset"
	}
	return fmt.Sprintf("Line endings: %d file(s) do not match "+
		"core.autocrlf=%s / core.eol=%s and would change if renormalized.",
		len(r.Files), auto, eol)
}

// loadCRLF refreshes the report with the status. A failure is
// non-fatal (the banner just stays away) — line-ending advice
// must never block the repository from opening.
func (a *App) loadCRLF(ctx context.Context, repo *git.Repo) {
	report, err := repo.CRLFReport(ctx)
	if err != nil {
		a.crlfReport.Set(git.CRLFReport{})
		return
	}
	a.crlfReport.Set(report)
}

// crlfBanner is the warning row above the Changes list, with the
// Fix… entry IntelliJ puts beside its line-ending warning.
func (a *App) crlfBanner() {
	ui.Show(func() bool { return len(a.crlfReport.Get().Files) > 0 }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(8), s.Align(s.Center), barWrap,
			s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border),
			s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(func() string { return crlfBannerText(a.crlfReport.Get()) }).
				Style(s.FontSize(11), s.TextColor(s.Palette.Accent), s.Grow(1), shrinky)
			ui.Button(a.L("Fix…")).Key("crlf-fix").Label("Fix line endings by renormalizing").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() { a.crlfFixOpen.Set(true) })
		})
	})
}

func (a *App) doRenormalize() {
	a.crlfFixOpen.Set(false)
	repo := a.repo
	a.runOp("Renormalizing line endings", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.Renormalize(ctx); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Renormalized — review the staged line-ending changes before committing"}, nil
	})
}

// --- Directory History… / History for Lines…

// dirMenu is the project-tree directory context menu.
func (a *App) dirMenu(dir string) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		m.Item("Directory History…").ID("dir-history").
			Disabled(a.busy.Peek()).
			OnClick(func() { a.openDirHistory(dir) })
		m.Item("Rename / Delete / New…").ID("dir-ops").
			Disabled(a.busy.Peek()).
			OnClick(func() { a.openTreeOps(dir, true) })
	}
}

func (a *App) openDirHistory(dir string) {
	if a.repo == nil {
		return
	}
	a.histKind.Set("dir")
	a.histPath = dir
	a.histRev = ""
	a.histLimit = historyPageSize
	title := "Directory History: " + dir
	if dir == "" {
		title = "Directory History: repository root"
	}
	a.histTitle.Set(title)
	a.histOpen.Set(true)
	a.runHistory()
}

// openSelectionHistory is History for Lines… from the file view:
// the file and revision on screen, line range prefilled to the
// whole file for the user to narrow.
func (a *App) openSelectionHistory() {
	path := a.fvPath.Peek()
	if a.repo == nil || path == "" {
		return
	}
	a.histKind.Set("selection")
	a.histPath = path
	a.histRev = a.fvRev.Peek()
	a.histLimit = historyPageSize
	lines := len(a.fvLines.Peek())
	if lines == 0 {
		lines = strings.Count(a.fvEditor.Buffer.String(), "\n") + 1
	}
	a.selStart.Set("1")
	a.selEnd.Set(strconv.Itoa(max(1, lines)))
	a.histTitle.Set("History for Lines: " + path)
	a.histOpen.Set(true)
	a.runHistory()
}

// runHistory (re)loads the history dialog's list from the
// engine, validating the line range for selection history.
func (a *App) runHistory() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	var (
		entries []git.FileHistoryEntry
		hasMore bool
		err     error
	)
	switch a.histKind.Peek() {
	case "selection":
		start, serr := strconv.Atoi(strings.TrimSpace(a.selStart.Peek()))
		end, eerr := strconv.Atoi(strings.TrimSpace(a.selEnd.Peek()))
		if serr != nil || eerr != nil || start < 1 || end < start {
			a.histNote.Set("Enter a line range like 10 to 25 (start at least 1, end not before start).")
			a.histList.Set(nil)
			a.histHasMore.Set(false)
			return
		}
		entries, hasMore, err = a.repo.SelectionHistory(ctx, a.histRev, a.histPath,
			start, end, a.histLimit)
		if err == nil {
			a.histNote.Set(fmt.Sprintf("%d commit(s) touched lines %d–%d of %s",
				len(entries), start, end, a.histPath))
		}
	default: // dir
		entries, hasMore, err = a.repo.DirHistory(ctx, a.histRev, a.histPath, a.histLimit)
		if err == nil {
			where := a.histPath
			if where == "" {
				where = "the repository root"
			}
			a.histNote.Set(fmt.Sprintf("%d commit(s) touched %s", len(entries), where))
		}
	}
	if err != nil {
		a.histNote.Set(err.Error())
		a.histList.Set(nil)
		a.histHasMore.Set(false)
		return
	}
	if hasMore {
		a.histNote.Set(a.histNote.Peek() + " — older commits available")
	}
	a.histList.Set(entries)
	a.histHasMore.Set(hasMore)
}

// --- merge queue: next conflict, resolved tracking, revert

// conflictPaths is the currently conflicted paths, in Changes
// order.
func (a *App) conflictPaths() []string {
	var out []string
	for _, c := range a.tracked.Get() {
		if c.Conflicted() {
			out = append(out, c.Path)
		}
	}
	return out
}

// nextConflictPath is the queue step after resolving current:
// the next remaining conflict after it in list order, wrapping
// to the first other one; "" when none remain.
func nextConflictPath(remaining []string, current string) string {
	for _, p := range remaining {
		if p > current {
			return p
		}
	}
	for _, p := range remaining {
		if p != current {
			return p
		}
	}
	return ""
}

// recordResolved remembers files resolved in this session so the
// Conflicts dialog can offer Revert Resolution for them. The
// list is session state only — git has no "resolved in this
// operation" marker to read back.
func (a *App) recordResolved(paths ...string) {
	kept := a.resolvedList.Peek()
	for _, p := range paths {
		if p != "" && !slices.Contains(kept, p) {
			kept = append(kept, p)
		}
	}
	a.resolvedList.Set(kept)
}

// pruneResolved drops remembered resolutions that no longer hold:
// the operation ended, or the path is conflicted again / gone.
func (a *App) pruneResolved() {
	if a.opState.Peek() == "" {
		a.resolvedList.Set(nil)
		return
	}
	var kept []string
	for _, p := range a.resolvedList.Peek() {
		// A resolution can leave the status entirely (accepting
		// ours when ours is HEAD's version) — absence from
		// Changes is still resolved; only conflicted-again drops.
		if c, ok := a.changeFor(p); !ok || !c.Conflicted() {
			kept = append(kept, p)
		}
	}
	a.resolvedList.Set(kept)
}

// advanceAfterResolve is the merge queue: after Apply / Accept
// side lands, open the next conflicted file, or say the queue is
// empty. Runs after the reload, so tracked is git's truth.
func (a *App) advanceAfterResolve(resolved string) {
	a.recordResolved(resolved)
	remaining := a.conflictPaths()
	next := nextConflictPath(remaining, resolved)
	if next == "" {
		if len(remaining) == 0 {
			a.opStatus.Set("All conflicts resolved — Continue the " +
				a.opState.Peek() + " from the banner, or review in Changes")
		}
		return
	}
	a.openMerge(next)
	a.opStatus.Set(fmt.Sprintf("Resolved %s — next conflict: %s (%d remaining)",
		resolved, next, len(remaining)))
}

// openNextConflictFile is the merge editor's Next Conflict File:
// jump to the next conflicted file without resolving this one.
func (a *App) openNextConflictFile() {
	next := nextConflictPath(a.conflictPaths(), a.mergeDetail.Path)
	if next == "" {
		a.opStatus.Set("No other conflicted files")
		return
	}
	a.openMerge(next)
}

// doApplyNonConflicting is the Conflicts dialog's Apply
// Non-Conflicting Changes: everything that merges cleanly is
// applied and staged, the dialog refreshes in place.
func (a *App) doApplyNonConflicting() {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	repo := a.repo
	var applied []string
	a.runOp("Applying non-conflicting changes", writeTimeout, func(ctx context.Context) (opResult, error) {
		var err error
		applied, err = repo.ApplyNonConflicting(ctx)
		if err != nil {
			return opResult{}, err
		}
		return opResult{
			status: fmt.Sprintf("Applied %d non-conflicting file(s)", len(applied)),
			after: func(err error) bool {
				if err == nil {
					a.recordResolved(applied...)
					a.refreshConflictList()
				}
				return false
			},
		}, nil
	})
}

// refreshConflictList reloads the Conflicts dialog's list from
// the engine after an operation changed it under the dialog.
func (a *App) refreshConflictList() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	if conflicts, err := a.repo.Conflicts(ctx); err == nil {
		a.conflictList.Set(conflicts)
	}
	a.pruneResolved()
}

func (a *App) askRevertResolution(path string) {
	if a.busy.Peek() {
		return
	}
	a.revertPath = path
	a.revertOpen.Set(true)
}

func (a *App) doRevertResolution() {
	path := a.revertPath
	a.revertOpen.Set(false)
	repo := a.repo
	a.runOp("Reverting resolution of "+path, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.RevertResolution(ctx, path); err != nil {
			return opResult{}, err
		}
		return opResult{
			status: path + " is conflicted again",
			after: func(err error) bool {
				if err == nil {
					a.resolvedList.Set(slices.DeleteFunc(
						slices.Clone(a.resolvedList.Peek()),
						func(p string) bool { return p == path }))
					a.refreshConflictList()
				}
				return false
			},
		}, nil
	})
}

// --- window / layout / session state persistence

// applyWindowState restores the remembered layout at launch:
// split signals now, the selected commit and editor tabs once
// their repository loads (pending*, applied in load — tabs
// restore only for the repository they were remembered in),
// the tree leaf, and the window size for main to open with. A
// pre-structure settings file (no LeftTool recorded) keeps its
// splits but not its 480px stacked left column: the tool
// window starts at the Rebased width.
func (a *App) applyWindowState() {
	ws := a.settings.Window
	if ws == nil {
		return
	}
	if ws.Width > 0 && ws.Height > 0 {
		a.winW, a.winH = ws.Width, ws.Height
	}
	if ws.LeftWidth > 0 && !(ws.LeftTool == "" && ws.LeftWidth > 420) {
		a.leftW.Set(ws.LeftWidth)
	}
	if ws.LeftSplit > 0 {
		a.leftSplit.Set(ws.LeftSplit)
	}
	if ws.RightPct > 0 {
		a.rightPct.Set(ws.RightPct)
	}
	if ws.DetailPct > 0 {
		a.detailPct.Set(ws.DetailPct)
	}
	if ws.Tab != "" {
		a.leaf.Set(ws.Tab)
	}
	a.pendingRestoreHash = ws.SelectedCommit
	a.pendingRestoreRepo = ws.RepoPath
	if ws.RepoPath != "" {
		a.pendingTabs = ws.EditorTabs
		if a.pendingTabs == nil {
			a.pendingTabs = []config.EditorTabState{}
		}
		a.pendingActiveTab = ws.ActiveTab
		a.pendingTabsRepo = ws.RepoPath
		a.pendingLeftTool = ws.LeftTool
		a.pendingBranchesPane = ws.BranchesPane
		a.pendingCommitGroupDir = ws.CommitGroupByDir
	}
	if ws.BranchesWidth >= 150 && ws.BranchesWidth <= 420 {
		a.branchesW.Set(ws.BranchesWidth)
	}
}

// WindowSize is the size main opens the window at: the
// remembered size, or the default frame.
func (a *App) WindowSize() (int, int) {
	if a.winW > 0 && a.winH > 0 {
		return a.winW, a.winH
	}
	return 1642, 1015
}

// NoteWindowSize records a window resize (main's OnResize) and
// schedules the save.
func (a *App) NoteWindowSize(width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	a.winW, a.winH = width, height
	a.scheduleWindowSave()
}

// scheduleWindowSave debounces layout/selection/resize changes
// into one settings write. Before the view exists (headless) it
// saves immediately, so state is never only in a timer.
func (a *App) scheduleWindowSave() {
	if a.post == nil {
		a.SaveWindowState()
		return
	}
	if a.winSaveTimer != nil {
		a.winSaveTimer.Stop()
	}
	a.winSaveTimer = time.AfterFunc(600*time.Millisecond, func() {
		a.post(a.SaveWindowState)
	})
}

// SaveWindowState persists the current frame immediately (main's
// OnClose, and the debounce above). A failed write is silent:
// this is remembered shape, not user data, and a banner on every
// split drag would be worse than a forgotten layout.
func (a *App) SaveWindowState() {
	if a.winSaveTimer != nil {
		a.winSaveTimer.Stop()
		a.winSaveTimer = nil
	}
	leftTool := a.leftTool.Peek()
	if leftTool == "" {
		leftTool = "none"
	}
	branchesPane := "hide"
	if a.branchesPane.Peek() {
		branchesPane = "show"
	}
	ws := &config.WindowState{
		Width: a.winW, Height: a.winH,
		LeftWidth: a.leftW.Peek(), LeftSplit: a.leftSplit.Peek(),
		RightPct: a.rightPct.Peek(), DetailPct: a.detailPct.Peek(),
		Tab: a.leaf.Peek(), SelectedCommit: a.selected.Peek(),
		LeftTool: leftTool, EditorTabs: a.tabStates(),
		ActiveTab: a.activeTab.Peek(), BranchesPane: branchesPane,
		BranchesWidth:    a.branchesW.Peek(),
		CommitGroupByDir: a.commitGroupByDir.Peek(),
	}
	if a.opened.Peek() && a.rootPath.Peek() != "" {
		ws.RepoPath = a.rootPath.Peek()
	} else if a.settings.Window != nil {
		// No repository open (welcome): keep the remembered
		// session for its repository instead of overwriting it
		// with the welcome screen's empty strip.
		old := a.settings.Window
		ws.RepoPath = old.RepoPath
		ws.EditorTabs, ws.ActiveTab = old.EditorTabs, old.ActiveTab
		ws.LeftTool, ws.BranchesPane = old.LeftTool, old.BranchesPane
		ws.CommitGroupByDir = old.CommitGroupByDir
		if ws.SelectedCommit == "" {
			ws.SelectedCommit = old.SelectedCommit
		}
	}
	a.settings.Window = ws
	if file := settingsFile(); file != "" {
		_ = a.settings.SaveTo(file)
		a.saveDeepen4()
		a.saveDeepen5()
	}
}

// --- dialogs

func (a *App) gapsDialogs() {
	ui.Dialog(a.pushUpToOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		c := a.pushUpToTarget
		preview := a.pushUpToPreview
		ui.Text(a.lt("Push All up to Here")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			if len(a.pushUpToCommits.Get()) == 0 {
				return fmt.Sprintf("Nothing to push: %s is already on %s/%s.",
					c.Short, preview.Remote, preview.Branch)
			}
			return fmt.Sprintf("Push %d commit(s) up to %s '%s' to %s/%s? "+
				"Commits after it stay local.",
				len(a.pushUpToCommits.Get()), c.Short, c.Subject,
				preview.Remote, preview.Branch)
		}).Style(s.FontSize(12), muted)
		ui.List(a.pushUpToCommits, func(cm git.Commit) string { return cm.Hash },
			func(cm git.Commit, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(cm.Short).Style(s.FontSize(12), muted, oneLine)
					ui.Text(cm.Subject).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(cm.Author).Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(24).Label("Commits to push").
			Style(s.Height(192), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("push-up-to-cancel").
				OnClick(func() { a.pushUpToOpen.Set(false) })
			ui.PrimaryButton(a.L("Push")).Key("push-up-to-confirm").
				Disabled(func() bool { return len(a.pushUpToCommits.Get()) == 0 }).
				OnClick(a.doPushUpTo)
		})
	})

	ui.Dialog(a.repoRevOpen, func(panel ui.Element) {
		panel.Style(s.Width(760), s.Height(640))
		c := a.repoRevTarget
		ui.Text(fmt.Sprintf("Repository at %s '%s'", c.Short, c.Subject)).
			Style(s.FontSize(14), s.FontWeight(s.Bold), oneLine)
		ui.TextInput(a.repoRevQuery).Placeholder("Filter paths").
			Label("Filter paths")
		ui.Text(a.repoRevNote).Style(s.FontSize(11), muted, oneLine)
		rows := ui.NewMemoFunc(func() []git.TreeEntry {
			return filterTree(a.repoRevTree.Get(), a.repoRevQuery.Get())
		}, nil)
		ui.List(rows, func(e git.TreeEntry) string { return e.Path },
			func(e git.TreeEntry, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8), s.Align(s.Center)).Children(func() {
					if e.Dir {
						ui.Text(e.Path+"/").Style(s.FontSize(12), muted, oneLine, s.Grow(1))
					} else {
						ui.Button(e.Path).Key("repo-rev-" + e.Path).
							Label("Read " + e.Path + " at " + c.Short).
							Style(s.Grow(1)).
							OnClick(func() { a.openRepoRevFile(e.Path) })
						ui.Text(fmt.Sprintf("%d B", e.Size)).
							Style(s.FontSize(11), muted, oneLine)
					}
				})
			}).RowHeight(24).Select(a.repoRevSelected).
			Label("Files at revision").Style(s.Height(240), s.Width(s.Fill))
		editor.View(a.gapsEditor).Key("repo-rev-content").
			Label("File content at revision").
			Style(s.Grow(1), s.Width(s.Fill),
				s.BorderColor(s.Palette.Border), s.BorderWidth(1))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.PrimaryButton(a.L("Close")).Key("repo-rev-close").
				OnClick(func() { a.repoRevOpen.Set(false) })
		})
	})

	ui.Dialog(a.undoOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		c := a.undoTarget
		ui.Text(a.lt("Undo Last Commit")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(fmt.Sprintf("Undo %s '%s'?", c.Short, c.Subject)).
			Style(s.FontSize(12), muted)
		ui.Text(func() string { return a.undoNote() }).
			Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("undo-cancel").
				OnClick(func() { a.undoOpen.Set(false) })
			ui.PrimaryButton("Undo Commit").Key("undo-confirm").
				OnClick(a.doUndoLastCommit)
		})
	})

	ui.Dialog(a.crlfFixOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.lt("Fix Line Endings")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			return crlfBannerText(a.crlfReport.Get()) +
				" Renormalizing rewrites and stages those files with the " +
				"configured line endings; review the staged change before committing."
		}).Style(s.FontSize(12), muted)
		ui.List(a.crlfReportFiles(), func(p string) string { return p },
			func(p string, _ ui.ListRow) {
				ui.Text(p).Style(s.FontSize(12), oneLine)
			}).RowHeight(22).Label("Files to renormalize").
			Style(s.Height(176), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("crlf-cancel").
				OnClick(func() { a.crlfFixOpen.Set(false) })
			ui.PrimaryButton("Renormalize").Key("crlf-confirm").
				OnClick(a.doRenormalize)
		})
	})

	ui.Dialog(a.histOpen, func(panel ui.Element) {
		panel.Style(s.Width(680))
		ui.Text(a.histTitle).Style(s.FontSize(14), s.FontWeight(s.Bold), oneLine)
		ui.Show(func() bool { return a.histKind.Get() == "selection" }, func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(a.lt("Lines")).Style(s.FontSize(12), muted, oneLine)
				ui.TextInput(a.selStart).Label("Start line").Style(s.Width(72))
				ui.Text(a.lt("to")).Style(s.FontSize(12), muted, oneLine)
				ui.TextInput(a.selEnd).Label("End line").Style(s.Width(72))
				ui.Button(a.L("Search")).Key("hist-search").
					Label("Search history for lines").
					OnClick(func() {
						a.histLimit = historyPageSize
						a.runHistory()
					})
			})
		})
		ui.Text(a.histNote).Style(s.FontSize(11), muted, oneLine)
		ui.List(a.histList, func(e git.FileHistoryEntry) string { return e.Commit.Hash },
			func(e git.FileHistoryEntry, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(fmt.Sprintf("%s  %s", e.Commit.Short, e.Commit.Subject)).
						Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(e.Commit.Author).Style(s.FontSize(11), muted, oneLine)
					ui.Text(e.Commit.Date.Local().Format("2006-01-02")).
						Style(s.FontSize(11), muted, oneLine)
					if e.Binary {
						ui.Text(a.lt("binary")).Style(s.FontSize(11), muted, oneLine)
					} else {
						ui.Textf("+%d −%d", e.Added, e.Deleted).
							Style(s.FontSize(11), muted, oneLine)
					}
					ui.Button(a.L("Select")).Key("hist-select-" + e.Commit.Hash).
						Label("Select commit " + e.Commit.Short + " in the Log").
						OnClick(func() {
							a.histOpen.Set(false)
							if !a.selectCommitInLog(e.Commit.Hash) {
								a.opStatus.Set(e.Commit.Short +
									" is not in the Log's branches/tags history")
							}
						})
				})
			}).RowHeight(24).Label("History commits").
			Style(s.Height(288), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Show(a.histHasMore.Get, func() {
				ui.Button(a.L("Load more")).Key("hist-more").
					Label("Load more history").
					OnClick(func() {
						a.histLimit += historyPageSize
						a.runHistory()
					})
			})
			ui.Box().Style(s.Grow(1))
			ui.PrimaryButton(a.L("Close")).Key("hist-close").
				OnClick(func() { a.histOpen.Set(false) })
		})
	})

	ui.AlertDialog(a.revertOpen,
		func() string { return "Revert resolution of " + a.revertPath + "?" },
		func() string {
			return "The file becomes conflicted again, as the operation left it; " +
				"the resolution you applied is discarded. Other resolved files are untouched."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Revert Resolution", Destructive: true,
			OnClick: a.doRevertResolution})
}

// crlfReportFiles is the Fix dialog's file list as a memo over
// the report signal.
func (a *App) crlfReportFiles() *ui.Memo[[]string] {
	return ui.NewMemoFunc(func() []string { return a.crlfReport.Get().Files }, nil)
}
