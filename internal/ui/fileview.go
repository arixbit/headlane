package mainpage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// File viewer, Annotate (blame) and File History — IntelliJ's
// read-side surfaces as editor tabs (editor.go): clicking a
// project file opens its source as a preview tab replacing the
// Log view, double-click/menu Open pins it, and the working-tree
// source is editable with a guarded Save (a revision view stays
// read-only). Annotate and History are modes of the same tab,
// retitled in the strip.
//
// Entry points follow IntelliJ: the tree and Changes row context
// menus carry Open / Annotate / File History; the Log's Changed
// Files header annotates the selected file at the selected
// revision. Annotate shows the gutter annotation IntelliJ puts
// beside the code — author, date, short hash, grouped by commit
// with age shading, uncommitted lines labelled — as a line list,
// because MyGo beta.11's editor gutter has marks and backgrounds
// but no text column; the plain viewer keeps the editor (and its
// syntax highlighting). Clicking an annotation selects that
// commit in the Log and names it in the header.
//
// Loads are async with cancellation: switching files cancels the
// in-flight blame/history and a generation counter drops stale
// completions. The watcher refreshes an open worktree view when
// the file changes on disk (loadStatus calls refreshFileView).

const (
	fvViewer = iota
	fvBlame
	fvHistory
)

const historyPageSize = 200

func (a *App) openFile(path string) { a.openFileView(path, "", fvViewer) }

// openFilePreview is the project-tree single click: a preview
// source tab the next preview replaces.
func (a *App) openFilePreview(path string) {
	if a.repo == nil || path == "" {
		return
	}
	a.openEditorTab(editorTab{kind: tabFile, path: path,
		mode: fvViewer, preview: true})
}
func (a *App) openBlame(path, rev string) {
	a.openFileView(path, rev, fvBlame)
}
func (a *App) openHistory(path, rev string) {
	a.openFileView(path, rev, fvHistory)
}

// openFileView opens a pinned file tab (menu Open / Annotate /
// File History, double-click).
func (a *App) openFileView(path, rev string, mode int) {
	if a.repo == nil || path == "" {
		return
	}
	a.openEditorTab(editorTab{kind: tabFile, path: path, rev: rev, mode: mode})
}

// loadFileViewFor drives the file panel behind a tab.
func (a *App) loadFileViewFor(path, rev string, mode int) {
	if a.fvPath.Peek() != path || a.fvRev.Peek() != rev {
		a.fhSelected.Set("")
		a.fhCompare.Set("")
		a.fhCompareLocal.Set(false)
		a.fhLimit = historyPageSize
	}
	a.fvPath.Set(path)
	a.fvRev.Set(rev)
	a.fvMode.Set(mode)
	a.fvDetail.Set("")
	a.loadFileView()
}

// closeFileView closes the file tab; clearFileView only clears
// the panel state behind it.
func (a *App) closeFileView() {
	id := "file:" + a.fvPath.Peek() + "@" + a.fvRev.Peek()
	if _, ok := a.tabByID(id); ok {
		a.closeEditorTab(id)
		return
	}
	a.clearFileView()
}

func (a *App) clearFileView() {
	a.fvGen++
	if a.fvCancel != nil {
		a.fvCancel()
		a.fvCancel = nil
	}
	a.fvPath.Set("")
	a.fvLines.Set(nil)
	a.fvHistory.Set(nil)
	a.fvLoading.Set(false)
}

// refreshFileView reloads the open view after a status refresh
// (watcher external edit, our own operation). A revision view is
// immutable and stays; a worktree view and history follow disk.
func (a *App) refreshFileView() {
	if a.fvPath.Peek() == "" {
		return
	}
	if a.fvMode.Peek() == fvViewer && a.fvRev.Peek() == "" &&
		a.fvEditor.Buffer.Modified() {
		// Unsaved source edit: never clobber it on refresh.
		a.fvNote.Set(a.fvPath.Peek() + " — unsaved edit; Save before refreshing")
		return
	}
	if a.fvRev.Peek() != "" && a.fvMode.Peek() != fvHistory {
		return
	}
	a.loadFileView()
}

// fvResult is one async load's outcome, applied on the UI thread.
type fvResult struct {
	content string
	lines   []git.BlameLine
	history []git.FileHistoryEntry
	hasMore bool
	note    string
	err     error
}

func (a *App) loadFileView() {
	path, rev, mode := a.fvPath.Peek(), a.fvRev.Peek(), a.fvMode.Peek()
	if path == "" || a.repo == nil {
		return
	}
	a.fvGen++
	gen := a.fvGen
	if a.fvCancel != nil {
		a.fvCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	a.fvCancel = cancel
	a.fvLoading.Set(true)
	repo := a.repo
	ignoreWS := a.fvIgnoreWS.Peek()
	limit := a.fhLimit
	if limit <= 0 {
		limit = historyPageSize
	}
	run := func() {
		defer cancel()
		var res fvResult
		switch mode {
		case fvBlame:
			res.lines, res.err = repo.BlameWithOptions(ctx, rev, path,
				git.BlameDisplayOptions{
					IgnoreWhitespace: ignoreWS,
					DetectMoves:      a.d4s().blameMoves.Peek(),
					DetectCopies:     a.d4s().blameCopies.Peek(),
				})
			if res.err == nil {
				var b strings.Builder
				for _, l := range res.lines {
					b.WriteString(l.Content)
					b.WriteByte('\n')
				}
				res.content = b.String()
				res.note = blameNote(res.lines, rev)
			}
		case fvHistory:
			res.history, res.hasMore, res.err = repo.FileHistory(ctx, rev, path, limit)
			if res.err == nil {
				res.note = fmt.Sprintf("%d version(s), following renames", len(res.history))
				if res.hasMore {
					res.note += " — older versions available"
				}
			}
		default:
			res.content, res.err = readForViewer(ctx, repo, rev, path)
			if res.err == nil {
				if rev == "" {
					res.note = "Working tree · editable, Save writes the file"
				} else {
					res.note = "At " + shortHash(rev) + " · read-only"
				}
			}
		}
		finish := func() {
			if gen != a.fvGen {
				return // superseded by a newer open/refresh
			}
			a.fvLoading.Set(false)
			if res.err != nil {
				a.fvNote.Set(res.err.Error())
				a.fvLines.Set(nil)
				a.fvHistory.Set(nil)
				a.fvEditor.Buffer.Reset("")
				return
			}
			a.fvNote.Set(res.note)
			a.fvLines.Set(res.lines)
			a.fvHistory.Set(res.history)
			a.fhHasMore.Set(res.hasMore)
			a.fvLoadedText = res.content
			a.fvEditor.Buffer.Reset(res.content)
			a.fvEditor.Buffer.SetLanguage(editor.LanguageForText(path, res.content))
			a.fvEditor.ReadOnly = !(mode == fvViewer && rev == "")
			if mode == fvHistory {
				if !slices.ContainsFunc(res.history, func(e git.FileHistoryEntry) bool {
					return e.Commit.Hash == a.fhSelected.Peek()
				}) {
					if len(res.history) > 0 {
						a.fhSelected.Set(res.history[0].Commit.Hash)
					} else {
						a.fhSelected.Set("")
					}
				}
				a.loadHistoryDiff()
			}
		}
		if a.post != nil {
			a.post(finish)
		} else {
			finish()
		}
	}
	if a.post != nil {
		go run()
	} else {
		run()
	}
}

func readForViewer(ctx context.Context, repo *git.Repo, rev, path string) (string, error) {
	var content string
	if rev == "" {
		c, ok, err := repo.WorktreeFile(path)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("%s does not exist in the working tree", path)
		}
		content = c
	} else {
		c, ok, err := repo.FileAt(ctx, rev, path)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("%s does not exist at %s", path, shortHash(rev))
		}
		content = c
	}
	if len(content) > 4<<20 {
		return "", fmt.Errorf("%s: %w", path, git.ErrFileTooLarge)
	}
	if !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 {
		return "", fmt.Errorf("%s: %w", path, git.ErrBinaryFile)
	}
	return content, nil
}

func blameNote(lines []git.BlameLine, rev string) string {
	commits := map[string]bool{}
	uncommitted := 0
	for _, l := range lines {
		if l.Uncommitted {
			uncommitted++
		} else {
			commits[l.Hash] = true
		}
	}
	where := "working tree"
	if rev != "" {
		where = "at " + shortHash(rev)
	}
	note := fmt.Sprintf("Annotate %s · %d line(s), %d commit(s)", where, len(lines), len(commits))
	if uncommitted > 0 {
		note += fmt.Sprintf(", %d uncommitted", uncommitted)
	}
	return note
}

// selectBlameCommit is an annotation click: select the commit in
// the Log and name it in the header. The file view stays open —
// it is the editor tab IntelliJ keeps while the Log moves.
func (a *App) selectBlameCommit(l git.BlameLine) {
	if l.Uncommitted {
		a.fvDetail.Set("Not committed yet — this line is only in your working tree")
		return
	}
	a.selected.Set(l.Hash)
	a.selectedMany.Replace(l.Hash)
	detail := fmt.Sprintf("%s · %s · %s — %s", l.Short(), l.Author,
		l.Date.Local().Format("2006-01-02 15:04"), l.Summary)
	if !slices.ContainsFunc(a.commits.Peek(), func(c git.Commit) bool {
		return c.Hash == l.Hash
	}) {
		detail += " (older than the loaded Log page)"
	}
	a.fvDetail.Set(detail)
}

// historyEntry is the selected history row, zero when none.
func (a *App) historyEntry() git.FileHistoryEntry {
	for _, e := range a.fvHistory.Peek() {
		if e.Commit.Hash == a.fhSelected.Peek() {
			return e
		}
	}
	return git.FileHistoryEntry{}
}

// loadHistoryDiff fills the history diff: selected version against
// its parent by default, against the marked compare base, or
// against the working tree (Compare with Local).
func (a *App) loadHistoryDiff() {
	entry := a.historyEntry()
	if entry.Commit.Hash == "" || a.repo == nil {
		a.fhEditor.Old.Reset("")
		a.fhEditor.New.Reset("")
		a.fhDiffNote.Set("")
		return
	}
	a.fvGen++
	gen := a.fvGen
	if a.fvCancel != nil {
		a.fvCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	a.fvCancel = cancel
	a.fvLoading.Set(true)
	repo := a.repo
	compareHash := a.fhCompare.Peek()
	compareLocal := a.fhCompareLocal.Peek()
	run := func() {
		defer cancel()
		var oldText, newText, note string
		var err error
		newText, _, err = repo.FileAt(ctx, entry.Commit.Hash, entry.Path)
		if err == nil {
			switch {
			case compareLocal:
				var ok bool
				oldText = newText
				newText, ok, err = repo.WorktreeFile(a.fvPath.Peek())
				if err == nil && !ok {
					newText = ""
				}
				note = fmt.Sprintf("%s (%s) → Working Tree", entry.Path, entry.Commit.Short)
			case compareHash != "" && compareHash != entry.Commit.Hash:
				var base git.FileHistoryEntry
				for _, e := range a.fvHistory.Peek() {
					if e.Commit.Hash == compareHash {
						base = e
					}
				}
				if base.Commit.Hash != "" {
					oldText, _, err = repo.FileAt(ctx, base.Commit.Hash, base.Path)
					note = fmt.Sprintf("%s (%s) → %s (%s)", base.Path, base.Commit.Short,
						entry.Path, entry.Commit.Short)
				}
			case len(entry.Commit.Parents) > 0:
				oldPath := entry.Path
				if entry.OrigPath != "" {
					oldPath = entry.OrigPath
				}
				oldText, _, err = repo.FileAt(ctx, entry.Commit.Parents[0], oldPath)
				note = fmt.Sprintf("%s in %s — %s", entry.Path, entry.Commit.Short, entry.Commit.Subject)
			default:
				note = fmt.Sprintf("%s added in %s — %s", entry.Path, entry.Commit.Short, entry.Commit.Subject)
			}
		}
		finish := func() {
			if gen != a.fvGen {
				return
			}
			a.fvLoading.Set(false)
			if err != nil {
				a.fhDiffNote.Set(err.Error())
				return
			}
			if len(oldText) > 4<<20 || len(newText) > 4<<20 {
				a.setDiffContent(surfHistory, entry.Path, "", "File too large for a text diff.\n")
			} else {
				a.setDiffContent(surfHistory, entry.Path, oldText, newText)
			}
			a.fhDiffNote.Set(note)
		}
		if a.post != nil {
			a.post(finish)
		} else {
			finish()
		}
	}
	if a.post != nil {
		go run()
	} else {
		run()
	}
}

func (a *App) setHistoryMode(mode int) {
	if a.fvMode.Peek() == mode {
		return
	}
	if a.fvMode.Peek() == fvViewer && a.fvRev.Peek() == "" &&
		a.fvEditor.Buffer.Modified() {
		a.errMsg.Set("Unsaved edit in " + a.fvPath.Peek() +
			" — Save it (or undo) before switching to Annotate/History.")
		return
	}
	a.fvMode.Set(mode)
	a.fvDetail.Set("")
	// The tab retitles with its mode (annotate/history).
	tabs := slices.Clone(a.tabs.Peek())
	for i := range tabs {
		if tabs[i].kind == tabFile && tabs[i].path == a.fvPath.Peek() &&
			tabs[i].rev == a.fvRev.Peek() {
			tabs[i].mode = mode
		}
	}
	a.setTabs(tabs)
	a.loadFileView()
}

// saveSourceEdit writes the edited working-tree source tab back,
// refusing when the file changed on disk since load — the same
// guard as the diff's Save (diffbar.go).
func (a *App) saveSourceEdit() {
	path := a.fvPath.Peek()
	if path == "" || a.repo == nil || a.fvRev.Peek() != "" ||
		a.fvMode.Peek() != fvViewer || !a.fvEditor.Buffer.Modified() {
		return
	}
	full := filepath.Join(a.repo.Root, filepath.FromSlash(path))
	if info, err := os.Lstat(full); err == nil &&
		info.Mode()&os.ModeSymlink != 0 {
		a.errMsg.Set(path + " is a symlink — edit its target instead; " +
			"saving here would replace the link with a regular file.")
		return
	}
	disk, err := os.ReadFile(full)
	if err != nil {
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	if string(disk) != a.fvLoadedText {
		a.errMsg.Set(path + " changed on disk since this tab loaded — " +
			"your edit is kept in the tab; copy it out, refresh, and reapply.")
		return
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(full); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), ".headlane-*.tmp")
	if err != nil {
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(a.fvEditor.Buffer.String()); err != nil {
		tmp.Close()
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	if err := os.Rename(tmpName, full); err != nil {
		a.errMsg.Set("Saving " + path + ": " + err.Error())
		return
	}
	a.fvEditor.Buffer.MarkSaved()
	a.fvLoadedText = a.fvEditor.Buffer.String()
	a.snapshotLocalHistory(path, "edit", false)
	a.opStatus.Set("Saved " + path)
	a.refreshStatus()
}

// askRestore confirms Get This Version: replacing the working
// tree file is destructive to uncommitted changes.
func (a *App) askRestore() {
	entry := a.historyEntry()
	if entry.Commit.Hash == "" || a.busy.Peek() {
		return
	}
	a.restoreEntry = entry
	a.restoreOpen.Set(true)
}

func (a *App) doRestore() {
	entry := a.restoreEntry
	dest := a.fvPath.Peek()
	if entry.Commit.Hash == "" || dest == "" || a.repo == nil {
		return
	}
	a.restoreOpen.Set(false)
	repo := a.repo
	a.runOp("Getting version", writeTimeout, func(ctx context.Context) (opResult, error) {
		err := repo.RestoreFile(ctx, entry.Commit.Hash, entry.Path, dest)
		return opResult{statusOnly: true,
			status: fmt.Sprintf("Got %s from %s", dest, entry.Commit.Short)}, err
	})
}

// fileMenu is the project-tree / Changes file context menu.
func (a *App) fileMenu(path string, deleted bool) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		busy := a.busy.Peek()
		open := m.Item("Open File").ID("file-open").Disabled(busy || deleted)
		if deleted {
			open.Subtitle("Deleted in the working tree")
		} else {
			open.OnClick(func() { a.openFile(path) })
		}
		ann := m.Item("Annotate").ID("file-annotate").Disabled(busy || deleted)
		if deleted {
			ann.Subtitle("Deleted in the working tree")
		} else {
			ann.OnClick(func() { a.openBlame(path, "") })
		}
		m.Item("File History").ID("file-history").Disabled(busy).
			OnClick(func() { a.openHistory(path, "") })
		m.Separator()
		m.Item("Rename / Delete / New…").ID("file-ops").Disabled(busy).
			OnClick(func() { a.openTreeOps(path, false) })
		m.Item("Open in External Editor").ID("file-editor").Disabled(busy || deleted).
			OnClick(func() {
				a.toPath, a.toIsDir = path, false
				a.doOpenExternalEditor()
			})
	}
}

// annotationLabel is the gutter text for a blame line: full on a
// group's first line, blank on continuation lines (IntelliJ
// groups consecutive lines from one commit).
func (a *App) annotationLabel(l git.BlameLine) string {
	if l.Uncommitted {
		if l.Line > 1 {
			if lines := a.fvLines.Peek(); l.Line-2 < len(lines) && lines[l.Line-2].Uncommitted {
				return ""
			}
		}
		return "Not committed yet"
	}
	if l.Line > 1 {
		if lines := a.fvLines.Peek(); l.Line-2 < len(lines) && lines[l.Line-2].Hash == l.Hash {
			return ""
		}
	}
	d := a.d4s()
	var parts []string
	if d.blameAuthor.Peek() {
		parts = append(parts, l.Author)
	}
	if d.blameDate.Peek() {
		parts = append(parts, l.Date.Local().Format("2006-01-02"))
	}
	if d.blameHash.Peek() {
		parts = append(parts, l.Short())
	}
	if len(parts) == 0 {
		return l.Short()
	}
	return strings.Join(parts, " ")
}

// ageColor shades an annotation by commit age, newest strongest —
// IntelliJ's annotate age coloring, kept subtle on dark.
func ageColor(l git.BlameLine) s.Color {
	if l.Uncommitted {
		return s.RGBA(0xd2, 0x99, 0x22, 0.30)
	}
	days := time.Since(l.Date).Hours() / 24
	switch {
	case days < 7:
		return s.RGBA(0x57, 0xab, 0x5a, 0.38)
	case days < 30:
		return s.RGBA(0x57, 0xab, 0x5a, 0.24)
	case days < 180:
		return s.RGBA(0x6c, 0xb6, 0xff, 0.16)
	default:
		return s.RGBA(0x6c, 0xb6, 0xff, 0.07)
	}
}

// fileViewPanel is the file editor tab (source/annotate/history).
func (a *App) fileViewPanel() {
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 8), s.Gap(4), s.Align(s.Center), barWrap,
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(func() string {
				title := a.fvPath.Get()
				if rev := a.fvRev.Get(); rev != "" {
					title += " @ " + shortHash(rev)
				}
				return title
			}).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, s.Grow(1), s.Shrink(1), s.MinWidth(0))
			for _, tab := range []struct {
				label string
				mode  int
			}{{"View", fvViewer}, {"Annotate", fvBlame}, {"History", fvHistory}} {
				mode := tab.mode
				ui.Button(tab.label).Key("fv-"+strings.ToLower(tab.label)).Style(s.Shrink(1), s.MinWidth(0), s.Padding(0, 6)).
					Label(tab.label + " " + a.fvPath.Peek()).
					Disabled(func() bool { return a.fvMode.Get() == mode }).
					OnClick(func() { a.setHistoryMode(mode) })
			}
			ui.Button(a.L("Lines…")).Key("fv-selection-history").Style(s.Shrink(1), s.MinWidth(0), s.Padding(0, 6)).
				Label("History for lines of " + a.fvPath.Peek()).
				OnClick(a.openSelectionHistory)
			// Always shown for a working-tree source tab: buffer
			// edits are not a reactive signal the Show could follow,
			// and Save no-ops when unmodified (⌘S likewise).
			ui.Show(func() bool {
				return a.fvMode.Get() == fvViewer && a.fvRev.Get() == ""
			}, func() {
				ui.PrimaryButton(a.L("Save")).Key("fv-save").Style(shrinky).
					Label("Save edited file").
					OnClick(a.saveSourceEdit)
			})
			ui.Button("↻").Key("fv-refresh").Style(s.Shrink(0)).Label("Refresh file view").
				OnClick(a.loadFileView)
			ui.Button("✕").Key("fv-exit").Style(s.Shrink(0)).Label("Close file view").
				OnClick(a.closeFileView)
		})
		ui.Text(func() string {
			if a.fvLoading.Get() {
				return "Loading…"
			}
			note := a.fvNote.Get()
			if detail := a.fvDetail.Get(); detail != "" {
				note += "  ·  " + detail
			}
			return note
		}).Style(s.FontSize(11), muted, oneLine, s.Padding(4, 8))
		ui.Show(func() bool { return a.fvMode.Get() == fvViewer }, func() {
			editor.View(a.fvEditor).Key("fv-editor").Label("File content").
				Style(s.Grow(1), s.Width(s.Fill))
		})
		ui.Show(func() bool { return a.fvMode.Get() == fvBlame }, a.blamePanel)
		ui.Show(func() bool { return a.fvMode.Get() == fvHistory }, a.historyPanel)
	})
}

func (a *App) blamePanel() {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 8), s.Gap(8), s.Align(s.Center), barWrap).Children(func() {
			ui.Checkbox(a.fvIgnoreWS, "Ignore whitespace (-w)").
				Label("Ignore whitespace in annotate").
				OnClick(func() {
					a.fvIgnoreWS.Set(!a.fvIgnoreWS.Peek())
					a.loadFileView()
				})
			ui.Text(a.lt("Click an annotation to select its commit in the Log")).
				Style(s.FontSize(11), muted, oneLine, shrinky)
		})
		ui.List(a.fvLines, func(l git.BlameLine) int { return l.Line },
			func(l git.BlameLine, _ ui.ListRow) {
				ui.Row().Style(s.Height(18), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Button(func() string { return a.annotationLabel(l) }).
						Key(fmt.Sprintf("blame-%d", l.Line)).
						Label(fmt.Sprintf("Annotation line %d: %s %s", l.Line, l.Author, l.Summary)).
						Style(s.Width(240), s.Height(18), s.FontSize(11),
							s.Background(ageColor(l))).
						OnClick(func() { a.selectBlameCommit(l) })
					ui.Text(fmt.Sprintf("%4d", l.Line)).
						Style(s.FontSize(11), muted, oneLine)
					ui.Text(l.Content).Style(s.FontSize(12), oneLine, s.Grow(1))
				})
			}).RowHeight(18).Label("Annotated lines").
			Style(s.Grow(1), s.Width(s.Fill))
	})
}

func (a *App) historyPanel() {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
		ui.List(a.fvHistory, func(e git.FileHistoryEntry) string { return e.Commit.Hash },
			func(e git.FileHistoryEntry, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						label := fmt.Sprintf("%s  %s", e.Commit.Short, e.Commit.Subject)
						if e.OrigPath != "" {
							label += fmt.Sprintf("  (%s → %s)", e.OrigPath, e.Path)
						} else if e.Path != a.fvPath.Peek() {
							label += "  (" + e.Path + ")"
						}
						if a.fhCompare.Get() == e.Commit.Hash {
							label += "  [compare base]"
						}
						return label
					}).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(e.Commit.Author).Style(s.FontSize(11), muted, oneLine)
					ui.Text(e.Commit.Date.Local().Format("2006-01-02")).
						Style(s.FontSize(11), muted, oneLine)
					if e.Binary {
						ui.Text(a.lt("binary")).Style(s.FontSize(11), muted, oneLine)
					} else {
						ui.Textf("+%d −%d", e.Added, e.Deleted).
							Style(s.FontSize(11), muted, oneLine)
					}
				})
			}).RowHeight(24).Select(a.fhSelected).
			Label("File history versions").
			Style(s.Height(168), s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(6), s.Align(s.Center), barWrap).Children(func() {
			ui.Button(a.L("Compare with Local")).Key("fh-compare-local").Style(shrinky).
				Label("Compare selected version with local").
				Disabled(func() bool { return a.fhSelected.Get() == "" }).
				OnClick(func() {
					a.fhCompare.Set("")
					a.fhCompareLocal.Set(true)
					a.loadHistoryDiff()
				})
			ui.Button(a.L("Mark Compare Base")).Key("fh-mark-base").Style(shrinky).
				Label("Mark selected version as compare base").
				Disabled(func() bool { return a.fhSelected.Get() == "" }).
				OnClick(func() {
					a.fhCompareLocal.Set(false)
					a.fhCompare.Set(a.fhSelected.Peek())
					a.fhDiffNote.Set("Compare base marked — select another version to diff against it")
				})
			ui.Show(func() bool { return a.fhCompare.Get() != "" || a.fhCompareLocal.Get() }, func() {
				ui.Button(a.L("Clear Compare")).Key("fh-clear-compare").
					Label("Clear compare").
					OnClick(func() {
						a.fhCompare.Set("")
						a.fhCompareLocal.Set(false)
						a.loadHistoryDiff()
					})
			})
			ui.Button(a.L("Get This Version…")).Key("fh-restore").
				Label("Get this version, replacing the working tree file").
				Disabled(func() bool {
					return a.busy.Get() || a.fhSelected.Get() == ""
				}).OnClick(a.askRestore)
			ui.Show(func() bool { return a.fhHasMore.Get() }, func() {
				ui.Button(a.L("Load more versions")).Key("fh-more").
					Label("Load more versions").
					OnClick(func() {
						a.fhLimit += historyPageSize
						a.loadFileView()
					})
			})
		})
		ui.Text(a.fhDiffNote).Style(s.FontSize(11), muted, oneLine, s.Padding(0, 8))
		a.diffOptionsBar(surfHistory)
		a.diffBody(surfHistory, "File history diff")
	})
}

// fileViewDialogs hosts the Get This Version confirm.
func (a *App) fileViewDialogs() {
	ui.AlertDialog(a.restoreOpen,
		func() string {
			return fmt.Sprintf("Get %s from %s?", a.fvPath.Peek(), a.restoreEntry.Commit.Short)
		},
		func() string {
			return fmt.Sprintf("The working tree file %s will be replaced with %s as of %s (%s). "+
				"Uncommitted changes to it will be lost. This cannot be undone.",
				a.fvPath.Peek(), a.restoreEntry.Path,
				a.restoreEntry.Commit.Short, a.restoreEntry.Commit.Subject)
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Get Version", Destructive: true, OnClick: a.doRestore})
}
