package mainpage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// The last IntelliJ/Rebased surfaces: three-pane compare
// (HEAD/Index/Working Tree), folder compare with one-file copy,
// presentation settings (compact refs, branch sort, date/author
// format, main-menu language), Extract Changes from This Commit
// (split HEAD), stash-vs-working-tree preview, and Local History.
//
// Honest limits, stated in the dialogs themselves: the HEAD pane
// is read-only, the Index/Working Tree panes edit-and-save
// (deepen5.go), and per-hunk stage/unstage buttons sit under the
// panes beside whole-file Stage/Unstage All (line-level staging
// stays in the Changes diff); folder compare copies one file at a time behind
// a confirm and never deletes (no sync); Local History is
// recorded only while Headlane runs; the language setting covers
// the main menus and key items, not every dialog.

const (
	branchSortRecentLabel = "Recent first"
	branchSortIntelliLbl  = "IntelliSort"
	branchSortNameLabel   = "Name"

	dateAbsoluteLabel = "Absolute"
	dateRelativeLabel = "Relative"

	authorNameLabel      = "Name"
	authorEmailLabel     = "Email"
	authorNameEmailLabel = "Name <email>"

	languageENLabel = "English"
	languageZhLabel = "中文（main menus)"
)

var (
	branchSortOptions    = []string{branchSortRecentLabel, branchSortIntelliLbl, branchSortNameLabel}
	dateFormatOptions    = []string{dateAbsoluteLabel, dateRelativeLabel}
	authorDisplayOptions = []string{authorNameLabel, authorEmailLabel, authorNameEmailLabel}
	languageOptions      = []string{languageENLabel, languageZhLabel}
)

// --- presentation settings: display label <-> stored value ---

func branchSortLabel(mode string) string {
	switch mode {
	case config.BranchSortIntelliSort:
		return branchSortIntelliLbl
	case config.BranchSortName:
		return branchSortNameLabel
	default:
		return branchSortRecentLabel
	}
}

func branchSortMode(label string) string {
	switch label {
	case branchSortIntelliLbl:
		return config.BranchSortIntelliSort
	case branchSortNameLabel:
		return config.BranchSortName
	default:
		return ""
	}
}

func dateFormatLabel(mode string) string {
	if mode == config.DateRelative {
		return dateRelativeLabel
	}
	return dateAbsoluteLabel
}

func dateFormatMode(label string) string {
	if label == dateRelativeLabel {
		return config.DateRelative
	}
	return ""
}

func authorDisplayLabel(mode string) string {
	switch mode {
	case config.AuthorEmail:
		return authorEmailLabel
	case config.AuthorNameEmail:
		return authorNameEmailLabel
	default:
		return authorNameLabel
	}
}

func authorDisplayMode(label string) string {
	switch label {
	case authorEmailLabel:
		return config.AuthorEmail
	case authorNameEmailLabel:
		return config.AuthorNameEmail
	default:
		return ""
	}
}

func languageLabel(lang string) string {
	if lang == config.LanguageZhCN {
		return languageZhLabel
	}
	return languageENLabel
}

func languageMode(label string) string {
	if label == languageZhLabel {
		return config.LanguageZhCN
	}
	return config.LanguageEN
}

// writePresentationSignals loads the persisted presentation
// settings into the Settings dialog controls.
func (a *App) writePresentationSignals() {
	a.settingsCompactRefs.Set(a.settings.CompactRefs)
	a.settingsBranchSort.Set(branchSortLabel(a.settings.BranchSort))
	a.settingsDateFormat.Set(dateFormatLabel(a.settings.DateFormat))
	a.settingsAuthorDisplay.Set(authorDisplayLabel(a.settings.AuthorDisplay))
	a.settingsLanguage.Set(languageLabel(a.settings.Language))
}

// readPresentationSignals copies the Settings dialog controls
// back into the persisted settings.
func (a *App) readPresentationSignals() {
	a.settings.CompactRefs = a.settingsCompactRefs.Peek()
	a.settings.BranchSort = branchSortMode(a.settingsBranchSort.Peek())
	a.settings.DateFormat = dateFormatMode(a.settingsDateFormat.Peek())
	a.settings.AuthorDisplay = authorDisplayMode(a.settingsAuthorDisplay.Peek())
	a.settings.Language = languageMode(a.settingsLanguage.Peek())
}

// applyPresentation makes a saved presentation change visible:
// reactive Log cells re-render (presRev), the native menu is
// rebuilt (language), and the repository reloads so branch/ref
// rendering picks the new values up.
func (a *App) applyPresentation() {
	a.presRev.Set(a.presRev.Peek() + 1)
	a.menuState = "" // force notifyMenu past its fingerprint
	a.notifyMenu()
	if a.repo != nil {
		a.load()
	}
}

// --- three-pane compare: HEAD / Index / Working Tree ---

func paneText(content string, exists, binary bool, side string) string {
	switch {
	case !exists:
		return "(missing — not present in " + side + ")"
	case binary && content == "":
		// The engine empties only the binary side; text sides
		// beside it still show.
		return "(binary side — no text to show)"
	default:
		return content
	}
}

func (a *App) openThreePane(path string) {
	if a.repo == nil || a.busy.Peek() || path == "" {
		return
	}
	if !a.loadThreePane(path) {
		return
	}
	a.tpOpen.Set(true)
}

// loadThreePane (re)reads the three sides into the panes; false
// when the engine refused (the banner carries its error).
func (a *App) loadThreePane(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	tp, err := a.repo.ThreePaneCompare(ctx, path)
	if err != nil {
		a.errMsg.Set(err.Error())
		return false
	}
	a.tpPath = tp.Path
	if a.tpPath == "" {
		a.tpPath = path
	}
	a.tpTitle.Set(fmt.Sprintf(
		a.L("Compare HEAD / Index / Working Tree — %s"), a.tpPath))
	a.d5s().tpBinary = tp.Binary
	a.d5s().tpStagedFP = git.StagedFingerprint(tp.Staged)
	a.d5s().tpWorkingFP = git.StagedFingerprint(tp.Working)
	a.tpStaged.ReadOnly = tp.Binary || !tp.StagedExists
	a.tpWorking.ReadOnly = tp.Binary || !tp.WorkingExists
	a.tpHead.Buffer.Reset(paneText(tp.Head, tp.HeadExists, tp.Binary, "HEAD"))
	a.tpStaged.Buffer.Reset(paneText(tp.Staged, tp.StagedExists, tp.Binary, "the index"))
	a.tpWorking.Buffer.Reset(paneText(tp.Working, tp.WorkingExists, tp.Binary, "the working tree"))
	for _, st := range []*editor.State{a.tpHead, a.tpStaged, a.tpWorking} {
		st.Buffer.SetLanguage(editor.LanguageForText(a.tpPath, st.Buffer.String()))
	}
	var notes []string
	if tp.Binary {
		notes = append(notes, a.L("A binary side shows no text; text sides still show."))
	}
	if !tp.HeadExists {
		notes = append(notes, a.L("Not in HEAD (new file)."))
	}
	if !tp.StagedExists {
		notes = append(notes, a.L("Not in the index (nothing staged)."))
	}
	if !tp.WorkingExists {
		notes = append(notes, a.L("Missing from the working tree (deleted)."))
	}
	notes = append(notes, a.L(
		"Index and Working Tree panes are editable (Save buttons below, "+
			"fingerprint-guarded); HEAD is read-only. Stage hunk moves one "+
			"Index → Working Tree hunk into the index; Unstage hunk removes "+
			"one HEAD → Index hunk from it. Line-level staging stays in "+
			"the Changes diff."))
	a.tpNote.Set(strings.Join(notes, " "))
	return true
}

// tpChange is the live Changes row for the compared file, if it
// is still changed.
func (a *App) tpChange() (git.Change, bool) {
	// Read the signals so Disabled funcs re-evaluate on refresh.
	_ = a.tracked.Get()
	_ = a.untracked.Get()
	return a.changeFor(a.tpPath)
}

func (a *App) tpCanStage() bool {
	c, ok := a.tpChange()
	return ok && !a.busy.Get() && !c.Conflicted() && hasUnstaged(c)
}

func (a *App) tpCanUnstage() bool {
	c, ok := a.tpChange()
	return ok && !a.busy.Get() && hasStaged(c)
}

// tpStageAll stages or unstages the whole compared file, then
// re-reads the panes from git's truth.
func (a *App) tpStageAll(stage bool) {
	c, ok := a.changeFor(a.tpPath)
	if !ok || a.repo == nil || a.busy.Peek() {
		return
	}
	repo, path := a.repo, a.tpPath
	name := "Staging " + path
	if !stage {
		name = "Unstaging " + path
	}
	a.runOp(name, writeTimeout, func(ctx context.Context) (opResult, error) {
		var err error
		if stage {
			err = repo.Stage(ctx, c)
		} else {
			err = repo.Unstage(ctx, c)
		}
		if err != nil {
			return opResult{}, err
		}
		return opResult{
			status: name + " done", statusOnly: true,
			after: func(error) bool {
				if a.tpOpen.Peek() {
					a.loadThreePane(path)
				}
				return false
			},
		}, nil
	})
}

// --- folder compare ---

func (a *App) openFolderCompare() {
	if a.busy.Peek() {
		return
	}
	if strings.TrimSpace(a.fcLeft.Peek()) == "" && a.repo != nil {
		a.fcLeft.Set(a.repo.Root)
	}
	a.fcNote.Set(a.L("Compare two folders, then copy single files across. " +
		"Nothing is deleted — this is not a sync."))
	a.fcOpen.Set(true)
}

// isDifferentStatus reports whether a folder-compare status is
// anything other than "the same on both sides". The status text
// itself is the engine's and is shown verbatim.
func isDifferentStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "same", "identical", "equal", "unchanged", "":
		return false
	default:
		return true
	}
}

func filterFolderEntries(entries []git.FolderEntry, diffOnly bool) []git.FolderEntry {
	if !diffOnly {
		return entries
	}
	var out []git.FolderEntry
	for _, e := range entries {
		if isDifferentStatus(e.Status) {
			out = append(out, e)
		}
	}
	return out
}

func (a *App) runFolderCompare() {
	left := strings.TrimSpace(a.fcLeft.Peek())
	right := strings.TrimSpace(a.fcRight.Peek())
	if left == "" || right == "" {
		a.fcNote.Set(a.L("Both folders are needed — fill in left and right, then Compare."))
		return
	}
	entries, err := git.CompareFolders(left, right)
	if err != nil {
		a.fcEntries.Set(nil)
		a.fcNote.Set(fmt.Sprintf(a.L("Compare failed: %s"), err.Error()))
		return
	}
	a.fcEntries.Set(entries)
	different := 0
	keep := false
	for _, e := range entries {
		if isDifferentStatus(e.Status) {
			different++
		}
		if e.Rel == a.fcSelected.Peek() {
			keep = true
		}
	}
	if !keep {
		a.fcSelected.Set("")
		if vis := filterFolderEntries(entries, a.fcDiffOnly.Peek()); len(vis) > 0 {
			a.fcSelected.Set(vis[0].Rel)
		}
	}
	a.fcNote.Set(fmt.Sprintf(a.L("%d file(s), %d different. "+
		"Copy moves one file at a time and never deletes."), len(entries), different))
}

func (a *App) selectedFolderEntry() (git.FolderEntry, bool) {
	rel := a.fcSelected.Peek()
	for _, e := range a.fcEntries.Peek() {
		if e.Rel == rel {
			return e, true
		}
	}
	return git.FolderEntry{}, false
}

func fmtSize(n int64) string {
	if n < 0 {
		return "—"
	}
	return fmt.Sprintf("%d B", n)
}

// folderSizes renders an entry's sizes; a missing side (status
// says so — its size is 0) shows as —, not 0 B.
func folderSizes(e git.FolderEntry) string {
	left, right := fmtSize(e.LeftSize), fmtSize(e.RightSize)
	if e.Status == "only-right" {
		left = "—"
	}
	if e.Status == "only-left" {
		right = "—"
	}
	return left + " / " + right
}

// askFolderCopy opens the copy confirm, naming the file, the
// direction and whether the destination would be overwritten.
func (a *App) askFolderCopy(toRight bool) {
	e, ok := a.selectedFolderEntry()
	if !ok || a.busy.Peek() {
		return
	}
	dstRoot := strings.TrimSpace(a.fcLeft.Peek())
	if toRight {
		dstRoot = strings.TrimSpace(a.fcRight.Peek())
	}
	_, err := os.Stat(filepath.Join(dstRoot, filepath.FromSlash(e.Rel)))
	a.fcCopyRel = e.Rel
	a.fcCopyToRight = toRight
	a.fcCopyOverwrite = err == nil
	a.fcCopyOpen.Set(true)
}

func (a *App) folderCopyConfirmText() (title, body string) {
	src, dst := "right", "left"
	if a.fcCopyToRight {
		src, dst = "left", "right"
	}
	title = fmt.Sprintf(a.L("Copy %s from %s to %s?"), a.fcCopyRel, a.L(src), a.L(dst))
	if a.fcCopyOverwrite {
		body = fmt.Sprintf(a.L("The %s copy of %s will be overwritten. "+
			"Nothing else is touched, and nothing is deleted."), a.L(dst), a.fcCopyRel)
	} else {
		body = fmt.Sprintf(a.L("%s does not exist on the %s yet; it will be created. "+
			"Nothing else is touched, and nothing is deleted."), a.fcCopyRel, a.L(dst))
	}
	return title, body
}

func (a *App) doFolderCopy() {
	a.fcCopyOpen.Set(false)
	left := strings.TrimSpace(a.fcLeft.Peek())
	right := strings.TrimSpace(a.fcRight.Peek())
	srcRoot, dstRoot := right, left
	if a.fcCopyToRight {
		srcRoot, dstRoot = left, right
	}
	rel := a.fcCopyRel
	if err := git.CopyFolderFile(srcRoot, dstRoot, rel, a.fcCopyOverwrite); err != nil {
		a.fcNote.Set("Copying " + rel + ": " + err.Error())
		return
	}
	a.runFolderCompare()
	a.fcNote.Set("Copied " + rel + " — " + a.fcNote.Peek())
}

// --- extract changes from HEAD (split the last commit) ---

func (a *App) openExtract(c git.Commit) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	files, err := a.repo.CommitFiles(ctx, c)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	pushed, _ := a.repo.CommitPushed(ctx, c.Hash)
	a.exTarget = c
	a.exPushed = pushed
	a.exFiles.Set(files)
	a.exChecks = map[string]*ui.Signal[bool]{}
	for _, f := range files {
		a.exChecks[f.Path] = ui.NewSignal(false)
	}
	a.exOpen.Set(true)
}

func (a *App) exCheckFor(path string) *ui.Signal[bool] {
	sig, ok := a.exChecks[path]
	if !ok {
		sig = ui.NewSignal(false)
		a.exChecks[path] = sig
	}
	return sig
}

// extractPaths is the checked files, in commit order.
func (a *App) extractPaths() []string {
	var paths []string
	for _, f := range a.exFiles.Peek() {
		if sig := a.exChecks[f.Path]; sig != nil && sig.Peek() {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

func (a *App) extractNote() string {
	files := a.exFiles.Get()
	checked := 0
	for _, f := range files {
		if sig := a.exChecks[f.Path]; sig != nil && sig.Get() {
			checked++
		}
	}
	note := fmt.Sprintf(a.L("Check the files to extract from %s '%s'. "+
		"The remaining files are recommitted with the same message; "+
		"the extracted files return to the working tree unstaged, "+
		"ready to commit separately. A non-HEAD commit is split via "+
		"interactive-rebase edit; if a later commit touches an extracted "+
		"file the rebase stops for you to resolve or abort. "+
		"%d of %d file(s) checked."),
		a.exTarget.Short, a.exTarget.Subject, checked, len(files))
	if len(a.exTarget.Parents) == 0 {
		note += a.L(" This is a root commit — there is no parent to split against.")
	}
	if dirty := len(a.tracked.Get()) + len(a.untracked.Get()); dirty > 0 {
		note += fmt.Sprintf(a.L(" The working tree must be clean to split a commit "+
			"(%d uncommitted change(s) now) — commit or stash them first."), dirty)
	}
	if len(files) < 2 {
		note += a.L(" This commit touches fewer than two files, so there is nothing to split.")
	} else if checked == len(files) {
		note += a.L(" Extracting every file would leave an empty commit — leave at least one file behind.")
	}
	if a.exPushed {
		note += a.L(" This commit has already been pushed — splitting it rewrites " +
			"published history; the next push will need force-with-lease and " +
			"anyone who pulled it will diverge.")
	}
	return note
}

func (a *App) extractValid() bool {
	files := a.exFiles.Get()
	checked := 0
	for _, f := range files {
		if sig := a.exChecks[f.Path]; sig != nil && sig.Get() {
			checked++
		}
	}
	return !a.busy.Get() && checked > 0 && checked < len(files) &&
		len(a.exTarget.Parents) > 0 &&
		len(a.tracked.Get())+len(a.untracked.Get()) == 0
}

func (a *App) doExtract() {
	paths := a.extractPaths()
	if len(paths) == 0 || a.repo == nil || a.busy.Peek() {
		return
	}
	a.exOpen.Set(false)
	repo := a.repo
	a.runOp("Extracting changes from "+a.exTarget.Short, writeTimeout,
		func(ctx context.Context) (opResult, error) {
			hash, err := repo.ExtractFromCommit(ctx, a.exTarget.Hash, paths)
			if err != nil {
				return opResult{}, err
			}
			status := fmt.Sprintf("Extracted %d file(s) from %s — they are unstaged in the working tree",
				len(paths), a.exTarget.Short)
			if hash != "" {
				status += "; remaining commit is " + shortHash(hash)
			}
			return opResult{status: status, selectHead: true}, nil
		})
}

// --- stash vs working tree ---

// setStashVsWorking switches the Unstash preview between the
// stash against its base (the default) and against the current
// working tree.
func (a *App) setStashVsWorking(on bool) {
	a.stashVsWorking.Set(on)
	a.loadStashFiles()
}

func (a *App) stashPreviewTitle() string {
	st := a.selectedStash()
	if st.Hash == "" {
		return ""
	}
	if a.stashVsWorking.Get() {
		return fmt.Sprintf("%s vs Working Tree  %d file(s)",
			st.Ref, len(a.stashFiles.Get()))
	}
	return fmt.Sprintf("Files in %s  %d", st.Ref, len(a.stashFiles.Get()))
}

// --- Local History ---

func (a *App) openLocalHistory() {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	a.refreshLocalHistory()
	a.lhOpen.Set(true)
}

func (a *App) refreshLocalHistory() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	entries, err := a.repo.ListLocalHistory(ctx, "")
	if err != nil {
		a.lhNote.Set("Local History: " + err.Error())
		return
	}
	a.lhList.Set(entries)
	keep := false
	for _, e := range entries {
		if e.ID == a.lhSelected.Peek() {
			keep = true
			break
		}
	}
	if !keep {
		if len(entries) > 0 {
			a.lhSelected.Set(entries[0].ID)
		} else {
			a.lhSelected.Set("")
		}
	}
	a.loadLocalHistoryContent()
}

func (a *App) selectedLocalHistory() (git.LocalHistoryEntry, bool) {
	id := a.lhSelected.Peek()
	for _, e := range a.lhList.Peek() {
		if e.ID == id {
			return e, true
		}
	}
	return git.LocalHistoryEntry{}, false
}

// loadLocalHistoryContent shows the selected snapshot and how it
// stands against the file as it is now.
func (a *App) loadLocalHistoryContent() {
	e, ok := a.selectedLocalHistory()
	if !ok || a.repo == nil {
		a.lhEditor.Buffer.Reset("")
		if len(a.lhList.Peek()) == 0 {
			a.lhNote.Set("No snapshots yet. Snapshots are taken when you save " +
				"an edit in a diff here, and when the watcher sees an external " +
				"change to a tracked file — only while Headlane runs.")
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	content, err := a.repo.LocalHistoryContent(ctx, e.ID)
	if err != nil {
		a.lhNote.Set("Reading snapshot: " + err.Error())
		return
	}
	a.lhEditor.Buffer.Reset(content)
	a.lhEditor.Buffer.SetLanguage(editor.LanguageForText(e.Path, content))
	vs := "the current file is missing"
	if disk, err := os.ReadFile(filepath.Join(a.repo.Root,
		filepath.FromSlash(e.Path))); err == nil {
		if string(disk) == content {
			vs = "identical to the current file"
		} else {
			vs = "differs from the current file"
		}
	}
	a.lhNote.Set(fmt.Sprintf("%s · %s · %s · %s — %s.",
		e.Path, e.Label, e.Time.Local().Format("2006-01-02 15:04:05"),
		fmtSize(e.Size), vs))
}

func (a *App) selectLocalHistory(id string) {
	a.lhSelected.Set(id)
	a.loadLocalHistoryContent()
}

// snapshotNow records the selected change's current content on
// demand.
func (a *App) snapshotNow() {
	path := a.wdSelected.Peek()
	if path == "" || a.repo == nil {
		a.lhNote.Set("Select a changed file in the Commit panel first, " +
			"then Snapshot Now records its current content.")
		return
	}
	a.snapshotLocalHistory(path, "manual", true)
	a.refreshLocalHistory()
	a.lhNote.Set("Snapshot of " + path + " recorded. " + a.lhNote.Peek())
}

// snapshotLocalHistory records path's current content under
// label, best-effort: every failure is ignored, because Local
// History must never block editing or a refresh. Identical
// content to the last snapshot this session took of the path is
// skipped (unless forced), so the watcher echo of our own save
// does not double-record. Oversized files are skipped.
func (a *App) snapshotLocalHistory(path, label string, force bool) {
	if a.repo == nil || path == "" {
		return
	}
	full := filepath.Join(a.repo.Root, filepath.FromSlash(path))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > 4<<20 {
		return
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if a.lhSeen == nil {
		a.lhSeen = map[string]string{}
	}
	if !force && a.lhSeen[path] == hash {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	if _, err := a.repo.SnapshotLocalHistory(ctx, path, label); err != nil {
		return
	}
	a.lhSeen[path] = hash
}

// snapshotExternalChanges is the watcher hook: after a worktree
// refresh, snapshot tracked files with unstaged modifications,
// bounded so a huge external change (a branch switch in a
// terminal) cannot turn one refresh into thousands of writes.
// Snapshots land under .git/headlane, which the watcher ignores,
// so this cannot retrigger a refresh.
func (a *App) snapshotExternalChanges() {
	const capSnapshots = 20
	n := 0
	for _, c := range a.tracked.Peek() {
		if n >= capSnapshots {
			break
		}
		if c.Worktree != 'M' && c.Worktree != 'A' {
			continue
		}
		a.snapshotLocalHistory(c.Path, "external", false)
		n++
	}
}

func (a *App) askRestoreLocalHistory() {
	if _, ok := a.selectedLocalHistory(); ok && !a.busy.Peek() {
		a.lhRestoreOpen.Set(true)
	}
}

func (a *App) doRestoreLocalHistory() {
	e, ok := a.selectedLocalHistory()
	if !ok || a.repo == nil || a.busy.Peek() {
		return
	}
	a.lhRestoreOpen.Set(false)
	// Keep what is about to be overwritten, so Restore is itself
	// undoable from the same list.
	a.snapshotLocalHistory(e.Path, "before-restore", true)
	repo := a.repo
	a.runOp("Restoring "+e.Path+" from Local History", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.RestoreLocalHistory(ctx, e.ID); err != nil {
				return opResult{}, err
			}
			return opResult{
				status: "Restored " + e.Path + " from Local History (" +
					e.Time.Local().Format("2006-01-02 15:04:05") + ")",
				after: func(error) bool {
					// The restored content is the new baseline;
					// the watcher echo must not re-record it as
					// an external change.
					if data, err := os.ReadFile(filepath.Join(repo.Root,
						filepath.FromSlash(e.Path))); err == nil {
						sum := sha256.Sum256(data)
						if a.lhSeen == nil {
							a.lhSeen = map[string]string{}
						}
						a.lhSeen[e.Path] = hex.EncodeToString(sum[:])
					}
					if a.lhOpen.Peek() {
						a.refreshLocalHistory()
					}
					return false
				},
			}, nil
		})
}

// --- dialogs ---

func (a *App) lastGapsDialogs() {
	// Batch 6 surfaces register here (index-offer banner row +
	// shelf-export overwrite confirm); mainpage.go's dialog
	// list is not grown from the side.
	a.deepen6Dialogs()
	ui.Dialog(a.tpOpen, func(panel ui.Element) {
		panel.Style(s.Width(1080), s.Height(620))
		ui.Text(a.tpTitle).Style(s.FontSize(14), s.FontWeight(s.Bold), oneLine)
		ui.Text(a.tpNote).Style(s.FontSize(11), muted)
		ui.Row().Style(s.Grow(1), s.Width(s.Fill), s.Gap(8),
			s.Align(s.Stretch)).Children(func() {
			a.tpPane("HEAD", a.tpHead, "tp-head")
			a.tpPane("Index", a.tpStaged, "tp-index")
			a.tpPane("Working Tree", a.tpWorking, "tp-working")
		})
		ui.Show(func() bool { return len(a.tpHunkRows()) > 0 }, func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(a.lt("Stage hunk:")).Style(s.FontSize(11), muted, oneLine)
				for _, i := range a.tpHunkRows() {
					i := i
					ui.Button(fmt.Sprintf("%d", i+1)).
						Key(fmt.Sprintf("tp-stage-hunk-%d", i)).
						Label(fmt.Sprintf("Stage hunk %d", i+1)).
						Disabled(func() bool { return a.busy.Get() }).
						OnClick(func() { a.tpStageHunk(i) })
				}
			})
		})
		ui.Show(func() bool { return len(a.tpStagedHunkRows()) > 0 }, func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(a.lt("Unstage hunk:")).Style(s.FontSize(11), muted, oneLine)
				for _, i := range a.tpStagedHunkRows() {
					i := i
					ui.Button(fmt.Sprintf("%d", i+1)).
						Key(fmt.Sprintf("tp-unstage-hunk-%d", i)).
						Label(fmt.Sprintf("Unstage hunk %d", i+1)).
						Disabled(func() bool { return a.busy.Get() }).
						OnClick(func() { a.tpUnstageHunk(i) })
				}
			})
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.lt("Stage All")).Key("tp-stage-all").
				Label("Stage the whole file").
				Disabled(func() bool { return !a.tpCanStage() }).
				OnClick(func() { a.tpStageAll(true) })
			ui.Button(a.lt("Unstage All")).Key("tp-unstage-all").
				Label("Unstage the whole file").
				Disabled(func() bool { return !a.tpCanUnstage() }).
				OnClick(func() { a.tpStageAll(false) })
			ui.Button(a.lt("Save Index Pane")).Key("tp-save-staged").
				Label("Save index pane to the index").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.tpSaveStaged)
			ui.Button(a.lt("Save Working Pane")).Key("tp-save-working").
				Label("Save working tree pane to disk").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.tpSaveWorking)
			ui.Box().Style(s.Grow(1))
			ui.PrimaryButton(a.L("Close")).Key("tp-close").
				Label("Close three-pane compare").
				OnClick(func() { a.tpOpen.Set(false) })
		})
	})

	ui.Dialog(a.fcOpen, func(panel ui.Element) {
		panel.Style(s.Width(780), s.Height(640))
		ui.Text(a.lt("Compare Folders")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Left")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.fcLeft).Placeholder(a.L("Left folder")).
				Label("Left folder").Style(s.Grow(1))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Right")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.fcRight).Placeholder(a.L("Right folder")).
				Label("Right folder").Style(s.Grow(1))
			ui.PrimaryButton(a.lt("Compare")).Key("fc-compare").
				Label("Compare folders").
				OnClick(a.runFolderCompare)
		})
		ui.Checkbox(a.fcDiffOnly, a.L("Different only")).
			Label("Show different files only")
		rows := ui.NewMemoFunc(func() []git.FolderEntry {
			return filterFolderEntries(a.fcEntries.Get(), a.fcDiffOnly.Get())
		}, nil)
		ui.List(rows, func(e git.FolderEntry) string { return e.Rel },
			func(e git.FolderEntry, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Button(e.Rel).Key("fc-row-" + e.Rel).
						Label("Select " + e.Rel).
						Style(s.Grow(1)).
						OnClick(func() { a.fcSelected.Set(e.Rel) })
					ui.Text(e.Status).Style(s.FontSize(11), muted, oneLine)
					ui.Text(fmtSize(e.LeftSize)+" / "+fmtSize(e.RightSize)).
						Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(24).Select(a.fcSelected).
			Label("Folder comparison results").
			Style(s.Height(260), s.Width(s.Fill))
		ui.Text(func() string {
			_ = a.fcSelected.Get()
			_ = a.fcEntries.Get()
			if e, ok := a.selectedFolderEntry(); ok {
				return fmt.Sprintf("%s — %s · left/right %s",
					e.Rel, e.Status, folderSizes(e))
			}
			return a.L("No file selected.")
		}).Style(s.FontSize(12), muted, oneLine)
		ui.Text(a.fcNote).Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.lt("Copy →")).Key("fc-copy-right").
				Label("Copy selected file from left to right").
				Disabled(func() bool {
					_ = a.fcSelected.Get()
					_, ok := a.selectedFolderEntry()
					return !ok || a.busy.Get()
				}).OnClick(func() { a.askFolderCopy(true) })
			ui.Button(a.lt("Copy ←")).Key("fc-copy-left").
				Label("Copy selected file from right to left").
				Disabled(func() bool {
					_ = a.fcSelected.Get()
					_, ok := a.selectedFolderEntry()
					return !ok || a.busy.Get()
				}).OnClick(func() { a.askFolderCopy(false) })
			ui.Button(a.lt("Synchronize…")).Key("fc-sync").
				Label("Synchronize folders with a checked plan").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.openFolderSync)
			ui.Box().Style(s.Grow(1))
			ui.PrimaryButton(a.L("Close")).Key("fc-close").
				Label("Close folder compare").
				OnClick(func() { a.fcOpen.Set(false) })
		})
	})
	ui.AlertDialog(a.fcCopyOpen,
		func() string { title, _ := a.folderCopyConfirmText(); return title },
		func() string { _, body := a.folderCopyConfirmText(); return body },
		ui.AlertButton{Label: a.L("Cancel")},
		ui.AlertButton{Label: a.L("Copy"), OnClick: a.doFolderCopy})

	ui.Dialog(a.exOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.lt("Extract Changes from This Commit")).
			Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string { _ = a.presRev.Get(); return a.extractNote() }).
			Style(s.FontSize(12), muted)
		ui.List(a.exFiles, func(f git.FileChange) string { return f.Path },
			func(f git.FileChange, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Checkbox(a.exCheckFor(f.Path), f.Path).
						Label("Extract " + f.Path)
					ui.Box().Style(s.Grow(1))
					if f.Binary {
						ui.Text(a.lt("binary")).Style(s.FontSize(11), muted, oneLine)
					} else {
						ui.Textf("+%d −%d", f.Added, f.Deleted).
							Style(s.FontSize(11), muted, oneLine)
					}
				})
			}).RowHeight(24).Label("Files in this commit").
			Style(s.Height(240), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("extract-cancel").
				Label("Cancel extract").
				OnClick(func() { a.exOpen.Set(false) })
			ui.Show(func() bool {
				return a.repo != nil && a.exTarget.Hash == a.repo.Head &&
					len(a.extractPaths()) == 1
			}, func() {
				ui.Button(a.lt("Extract Hunks…")).Key("extract-hunks").
					Label("Extract hunks of the checked file").
					OnClick(func() {
						paths := a.extractPaths()
						a.exOpen.Set(false)
						a.openExtractHunks(a.exTarget, paths[0])
					})
			})
			ui.PrimaryButton(a.lt("Extract")).Key("extract-confirm").
				Label("Extract checked files from this commit").
				Disabled(func() bool { return !a.extractValid() }).
				OnClick(a.doExtract)
		})
	})

	ui.Dialog(a.lhOpen, func(panel ui.Element) {
		panel.Style(s.Width(820), s.Height(640))
		ui.Text(a.lt("Local History")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.lt("Snapshots of tracked files, recorded only while Headlane "+
			"runs — edits saved here and external changes the watcher sees. "+
			"This is not a backup and does not replace commits.")).
			Style(s.FontSize(11), muted)
		ui.List(a.lhList, func(e git.LocalHistoryEntry) string { return e.ID },
			func(e git.LocalHistoryEntry, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Button(e.Path).Key("lh-row-" + e.ID).
						Label("Show snapshot of " + e.Path).
						Style(s.Grow(1)).
						OnClick(func() { a.selectLocalHistory(e.ID) })
					ui.Text(e.Label).Style(s.FontSize(11), muted, oneLine)
					ui.Text(e.Time.Local().Format("2006-01-02 15:04:05")).
						Style(s.FontSize(11), muted, oneLine)
					ui.Text(fmtSize(e.Size)).Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(24).Select(a.lhSelected).
			Label("Local History snapshots").
			Style(s.Height(200), s.Width(s.Fill))
		ui.Text(a.lhNote).Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(a.lhLabelText).Placeholder(a.L("Label for selected snapshot")).
				Label("Snapshot label").Style(s.Grow(1))
			ui.Button(a.lt("Set Label")).Key("lh-set-label").
				Label("Set label on selected snapshot").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.doLabelLocalHistory)
			ui.Button(a.lt("Restore Directory at This Time…")).Key("lh-restore-dir").
				Label("Restore directory to selected snapshot time").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.doRestoreLocalHistoryDir)
		})
		editor.View(a.lhEditor).Key("lh-content").
			Label("Snapshot content").
			Style(s.Grow(1), s.Width(s.Fill),
				s.BorderColor(s.Palette.Border), s.BorderWidth(1))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.lt("Snapshot Now")).Key("lh-snapshot-now").
				Label("Snapshot the selected change now").
				Disabled(func() bool {
					return a.busy.Get() || a.wdSelected.Get() == ""
				}).OnClick(a.snapshotNow)
			ui.Button(a.L("Refresh")).Key("lh-refresh").
				Label("Refresh Local History").
				OnClick(a.refreshLocalHistory)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Close")).Key("lh-close").
				Label("Close Local History").
				OnClick(func() { a.lhOpen.Set(false) })
			ui.PrimaryButton(a.lt("Restore…")).Key("lh-restore").
				Label("Restore selected snapshot").
				Disabled(func() bool {
					_ = a.lhSelected.Get()
					_, ok := a.selectedLocalHistory()
					return !ok || a.busy.Get()
				}).OnClick(a.askRestoreLocalHistory)
		})
	})
	ui.AlertDialog(a.lhRestoreOpen,
		func() string {
			e, _ := a.selectedLocalHistory()
			return fmt.Sprintf(a.L("Restore %s from Local History?"), e.Path)
		},
		func() string {
			e, _ := a.selectedLocalHistory()
			return fmt.Sprintf(a.L("The current %s will be overwritten with the %s "+
				"snapshot from %s. The current content is snapshotted first "+
				"(label before-restore, unless it already is the latest "+
				"snapshot), so this restore can itself be undone "+
				"from the same list."),
				e.Path, e.Label, e.Time.Local().Format("2006-01-02 15:04:05"))
		},
		ui.AlertButton{Label: a.L("Cancel")},
		ui.AlertButton{Label: a.L("Restore"), Destructive: true,
			OnClick: a.doRestoreLocalHistory})
}

// tpPane is one labelled pane of the three-pane compare.
func (a *App) tpPane(title string, state *editor.State, key string) {
	ui.Column().Style(s.Grow(1), s.Height(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(a.lt(title)).Style(s.FontSize(11), s.FontWeight(s.Bold), muted, oneLine)
		editor.View(state).Key(key).Label(title+" content").
			Style(s.Grow(1), s.Width(s.Fill),
				s.BorderColor(s.Palette.Border), s.BorderWidth(1))
	})
}

// presentationSettingsSection is the Settings dialog's
// presentation block (settings.go hosts it).
func (a *App) presentationSettingsSection() {
	ui.Text(a.lt("Presentation")).Style(s.FontSize(12), s.FontWeight(s.Bold))
	ui.Checkbox(a.settingsCompactRefs, a.L("Compact ref labels")).
		Label("Compact ref labels")
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(a.lt("Branch sort")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.settingsBranchSort, branchSortOptions).
			Label("Branch sort")
		ui.Text(a.lt("Date format")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.settingsDateFormat, dateFormatOptions).
			Label("Date format")
	})
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(a.lt("Author")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.settingsAuthorDisplay, authorDisplayOptions).
			Label("Author display")
		ui.Text(a.lt("Language")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.settingsLanguage, languageOptions).
			Label("Language")
	})
	ui.Text(a.lt("Branch sort orders the Branches popup's local list; date/author/compact refs shape the Log; language covers the main menus and key items, not every dialog.")).
		Style(s.FontSize(11), muted)
}
