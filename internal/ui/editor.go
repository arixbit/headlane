package mainpage

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/arixbit/headlane/internal/config"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The Rebased window structure (2026-12-13 pass). Rebased is the
// IntelliJ platform with the Git Log moved into the main editor
// area: the Log is an editor tab, and a diff or a source file is
// another editor tab that replaces it full-area while the Log tab
// stays in the strip. The left side is one tool window at a time
// (Project or Commit), switched from the rail. This file owns
// that frame: the tab model, the rail, the tab strip, the editor
// area, and the Log tab's Branches | Commits | Changed Files +
// Commit Details layout.
//
// Click semantics (documented choice): YiYi's "点" is a
// single-click preview, IntelliJ's preview-tab behaviour —
// clicking a changed file, a commit's file or a project file
// opens a preview tab (italic title) that the next preview
// replaces. Double-click/Enter, the Diff toolbar button, ⌘D and
// context-menu Open/Show Diff pin the tab. The Log tab is
// permanent (Rebased's default; it cannot be closed, the rail's
// Log button and ⌘9/Alt+9 return to it).
//
// The diff/file/merge panels underneath are singletons (one
// working diff, one file view, one merge), so a tab stores its
// parameters and activating it re-drives the singleton loader.
// Switching away from an unsaved working-diff edit or merge
// result is refused with the reason instead of clobbering it.

type editorTabKind int

const (
	tabLog editorTabKind = iota
	tabWorkingDiff
	tabCommitDiff
	tabCompare
	tabFile
	tabMerge
)

// editorTab is one tab in the strip. ID is deterministic from
// the parameters, so reopening the same thing activates the
// existing tab instead of duplicating it.
type editorTab struct {
	kind    editorTabKind
	path    string // working/commit/file/merge
	hash    string // commit-diff commit; compare local hash
	rev     string // file revision, "" = working tree
	ref     string // compare branch ref
	name    string // compare branch display name
	ckind   string // compare kind: local/branch/branch-worktree
	mode    int    // file view mode (fvViewer/fvBlame/fvHistory)
	wdKind  int    // working diff side (git.WorkingKind)
	preview bool
}

func (t editorTab) id() string {
	switch t.kind {
	case tabWorkingDiff:
		return "wd:" + t.path
	case tabCommitDiff:
		return "cd:" + t.hash + ":" + t.path
	case tabCompare:
		return "cmp:" + t.ckind + ":" + t.ref + ":" + t.hash
	case tabFile:
		return "file:" + t.path + "@" + t.rev
	case tabMerge:
		return "merge:" + t.path
	}
	return "log"
}

// title is the tab strip label: file name, with a (diff) /
// (merge) / mode suffix so a source tab and its diff are
// distinguishable; the full path is the tooltip.
func (t editorTab) title() string {
	switch t.kind {
	case tabWorkingDiff, tabCommitDiff:
		return path.Base(t.path) + " (diff)"
	case tabCompare:
		return t.name
	case tabFile:
		title := path.Base(t.path)
		switch t.mode {
		case fvBlame:
			title += " (annotate)"
		case fvHistory:
			title += " (history)"
		}
		if t.rev != "" {
			title += " @ " + shortHash(t.rev)
		}
		return title
	case tabMerge:
		return path.Base(t.path) + " (merge)"
	}
	return "Log"
}

func (t editorTab) tooltip() string {
	switch t.kind {
	case tabWorkingDiff:
		return t.path + " — local changes diff"
	case tabCommitDiff:
		return t.path + " — diff in " + shortHash(t.hash)
	case tabCompare:
		return t.name
	case tabFile, tabMerge:
		return t.path
	}
	return "Git Log"
}

func (t editorTab) state() config.EditorTabState {
	kind := "log"
	switch t.kind {
	case tabWorkingDiff:
		kind = "working-diff"
	case tabCommitDiff:
		kind = "commit-diff"
	case tabCompare:
		kind = "compare"
	case tabFile:
		kind = "file"
	case tabMerge:
		kind = "merge"
	}
	st := config.EditorTabState{
		Kind: kind, Path: t.path, Hash: t.hash, Rev: t.rev,
		Ref: t.ref, Name: t.name, Preview: t.preview,
	}
	if t.kind == tabFile {
		st.Mode = t.mode
	}
	if t.kind == tabWorkingDiff {
		st.Mode = t.wdKind
	}
	if t.kind == tabCompare {
		st.Rev = t.ckind
	}
	return st
}

func tabFromState(st config.EditorTabState) (editorTab, bool) {
	t := editorTab{path: st.Path, hash: st.Hash, rev: st.Rev,
		ref: st.Ref, name: st.Name, preview: st.Preview}
	switch st.Kind {
	case "log":
		t.kind, t.preview = tabLog, false
	case "working-diff":
		t.kind, t.wdKind = tabWorkingDiff, st.Mode
	case "commit-diff":
		t.kind = tabCommitDiff
	case "compare":
		t.kind, t.ckind, t.rev = tabCompare, st.Rev, ""
		if t.ckind == "" {
			t.ckind = "local"
		}
	case "file":
		t.kind, t.mode = tabFile, st.Mode
	case "merge":
		t.kind = tabMerge
	default:
		return editorTab{}, false
	}
	return t, true
}

// --- tab strip state helpers ---

func (a *App) tabByID(id string) (editorTab, bool) {
	for _, t := range a.tabs.Peek() {
		if t.id() == id {
			return t, true
		}
	}
	return editorTab{}, false
}

func (a *App) activeEditorTab() editorTab {
	if t, ok := a.tabByID(a.activeTab.Peek()); ok {
		return t
	}
	return editorTab{kind: tabLog}
}

// setTabs replaces the strip and schedules the layout save.
func (a *App) setTabs(tabs []editorTab) {
	a.tabs.Set(tabs)
	a.scheduleWindowSave()
}

// openEditorTab opens (or activates) t. A preview open replaces
// the existing preview tab in place; a pinned open pins an
// existing preview of the same thing. Activating re-drives the
// singleton panel for the tab's parameters.
func (a *App) openEditorTab(t editorTab) {
	if t.kind == tabLog {
		a.activateEditorTab("log")
		return
	}
	if !a.guardTabSwitch(t) {
		return
	}
	tabs := slices.Clone(a.tabs.Peek())
	for i, existing := range tabs {
		if existing.id() == t.id() {
			// Same tab, possibly a new mode (View -> Annotate):
			// adopt the parameters, keep pinned-ness.
			wasPreview := tabs[i].preview
			tabs[i] = t
			tabs[i].preview = wasPreview && t.preview
			a.setTabs(tabs)
			a.activateEditorTab(t.id())
			return
		}
	}
	if t.preview {
		for i, existing := range tabs {
			if existing.preview {
				if (existing.kind == tabFile && a.fvPath.Peek() == existing.path &&
					a.fvEditor.Buffer.Modified()) ||
					(existing.kind == tabWorkingDiff &&
						a.wdSelected.Peek() == existing.path &&
						a.wdEditor.New.Modified()) {
					a.errMsg.Set("Unsaved edit in " + existing.path +
						" — Save it (or undo) before opening another preview.")
					return
				}
				tabs[i] = t
				a.setTabs(tabs)
				a.activateEditorTab(t.id())
				return
			}
		}
	}
	a.setTabs(append(tabs, t))
	a.activateEditorTab(t.id())
}

// guardTabSwitch refuses to leave an unsaved working-diff edit
// or merge result for a different file: the singleton panel
// would reload and the edit would be gone. Saving (diff) or
// Apply/Cancel (merge) is the way out, named in the banner.
func (a *App) guardTabSwitch(next editorTab) bool {
	cur := a.activeEditorTab()
	if cur.id() == next.id() {
		return true
	}
	if cur.kind == tabWorkingDiff && next.id() != cur.id() &&
		a.wdEditor != nil && a.wdEditor.New.Modified() {
		a.errMsg.Set("Unsaved edit in the diff of " + cur.path +
			" — Save it (or undo) before opening another tab.")
		return false
	}
	if cur.kind == tabMerge && next.kind == tabMerge &&
		a.mergeCenter.Buffer.Modified() {
		a.errMsg.Set("Unsaved merge result for " + cur.path +
			" — Apply or Cancel it before merging another file.")
		return false
	}
	if cur.kind == tabFile && cur.mode == fvViewer && cur.rev == "" &&
		next.id() != cur.id() && a.fvEditor.Buffer.Modified() {
		a.errMsg.Set("Unsaved edit in " + cur.path +
			" — Save it (or undo) before opening another tab.")
		return false
	}
	return true
}

// activateEditorTab makes id the active tab and re-drives its
// panel. The MRU history is what closing a tab returns to.
func (a *App) activateEditorTab(id string) {
	t, ok := a.tabByID(id)
	if !ok {
		id, t = "log", editorTab{kind: tabLog}
	}
	if a.activeTab.Peek() != id && !a.guardTabSwitch(t) {
		return
	}
	// Drive before activating: the panel builds on the activeTab
	// change and reads panel state (fvPath, wdSelected) at build.
	a.driveTab(t)
	a.activeTab.Set(id)
	if t.kind == tabCompare || t.kind == tabCommitDiff {
		// loadDiff keys off the active tab, which driveTab ran
		// before; reload now that this tab is active.
		a.loadDiff()
	}
	a.tabHistory = slices.DeleteFunc(a.tabHistory,
		func(h string) bool { return h == id })
	a.tabHistory = append(a.tabHistory, id)
	a.scheduleWindowSave()
}

// driveTab loads the singleton panel behind t. Programmatic
// selection writes are suppressed so they do not open preview
// tabs of their own.
func (a *App) driveTab(t editorTab) {
	if a.repo == nil {
		return
	}
	a.suppressTabOpen++
	defer func() { a.suppressTabOpen-- }()
	switch t.kind {
	case tabWorkingDiff:
		if a.wdSelected.Peek() != t.path {
			a.wdKind.Set(t.wdKind)
			a.wdSelected.Set(t.path)
		}
		a.loadWorkingDiff()
	case tabCommitDiff:
		if a.selected.Peek() != t.hash {
			a.selected.Set(t.hash)
		}
		a.loadCommitFiles(t.hash)
		a.selectedFile.Set(t.path)
		a.loadDiff()
	case tabCompare:
		if a.compareKind != t.ckind ||
			(t.ckind == "local" && a.compareHash.Peek() != t.hash) ||
			(t.ckind != "local" && a.compareRef != t.ref) {
			a.enterCompareTab(t)
		} else {
			a.refreshCompare()
		}
	case tabFile:
		if a.fvPath.Peek() != t.path || a.fvRev.Peek() != t.rev ||
			a.fvMode.Peek() != t.mode {
			a.loadFileViewFor(t.path, t.rev, t.mode)
		}
	case tabMerge:
		if a.mergeDetail.Path != t.path || !a.mergeOpen.Peek() {
			a.loadMerge(t.path)
		}
	case tabLog:
	}
}

// closeEditorTab closes id (never the Log tab) and returns to
// the most recently used remaining tab. Closing the active
// working-diff/file/compare/merge tab also clears its singleton
// so no stale panel state leaks into the next open.
func (a *App) closeEditorTab(id string) {
	t, ok := a.tabByID(id)
	if !ok || t.kind == tabLog {
		return
	}
	if t.kind == tabWorkingDiff && a.wdEditor.New.Modified() &&
		a.wdSelected.Peek() == t.path {
		a.errMsg.Set("Unsaved edit in the diff of " + t.path +
			" — Save it (or undo) before closing the tab.")
		return
	}
	if t.kind == tabFile && t.mode == fvViewer && t.rev == "" &&
		a.fvPath.Peek() == t.path && a.fvEditor.Buffer.Modified() {
		a.errMsg.Set("Unsaved edit in " + t.path +
			" — Save it (or undo) before closing the tab.")
		return
	}
	wasActive := a.activeTab.Peek() == id
	tabs := slices.DeleteFunc(slices.Clone(a.tabs.Peek()),
		func(x editorTab) bool { return x.id() == id })
	a.setTabs(tabs)
	// The singleton behind a closed tab clears even when the tab
	// was inactive (exitCompare from the Log, Close Others).
	if !wasActive {
		switch t.kind {
		case tabWorkingDiff:
			if a.wdSelected.Peek() == t.path {
				a.clearWorkingDiff()
			}
		case tabFile:
			if a.fvPath.Peek() == t.path && a.fvRev.Peek() == t.rev {
				a.clearFileView()
			}
		case tabCompare:
			a.clearCompare()
		case tabMerge:
			if a.mergeDetail.Path == t.path {
				a.mergeOpen.Set(false)
			}
		}
	}
	a.tabHistory = slices.DeleteFunc(a.tabHistory,
		func(h string) bool { return h == id })
	if wasActive {
		switch t.kind {
		case tabWorkingDiff:
			a.clearWorkingDiff()
		case tabFile:
			a.clearFileView()
		case tabCompare:
			a.clearCompare()
			a.loadCommitFiles(a.selected.Peek())
		case tabMerge:
			a.mergeOpen.Set(false)
		}
		next := "log"
		for i := len(a.tabHistory) - 1; i >= 0; i-- {
			if _, ok := a.tabByID(a.tabHistory[i]); ok {
				next = a.tabHistory[i]
				break
			}
		}
		a.activateEditorTab(next)
	}
	a.scheduleWindowSave()
}

// closeOtherTabs / closeAllTabs are the tab context menu's bulk
// closes; the Log tab always survives.
func (a *App) closeOtherTabs(id string) {
	for _, t := range slices.Clone(a.tabs.Peek()) {
		if t.kind != tabLog && t.id() != id {
			a.closeEditorTab(t.id())
		}
	}
}

func (a *App) closeAllTabs() {
	for _, t := range slices.Clone(a.tabs.Peek()) {
		if t.kind != tabLog {
			a.closeEditorTab(t.id())
		}
	}
}

// pinEditorTab pins a preview tab (context menu / double-click
// equivalents: Diff button, ⌘D, OnActivate).
func (a *App) pinEditorTab(id string) {
	tabs := slices.Clone(a.tabs.Peek())
	for i := range tabs {
		if tabs[i].id() == id {
			tabs[i].preview = false
		}
	}
	a.setTabs(tabs)
}

// showLogTab is the rail Log button / Show Log: back to the Log
// tab, selection and scroll untouched.
func (a *App) showLogTab() { a.activateEditorTab("log") }

// cycleTab is Next/Previous Editor Tab.
func (a *App) cycleTab(dir int) {
	tabs := a.tabs.Peek()
	if len(tabs) < 2 {
		return
	}
	idx := slices.IndexFunc(tabs,
		func(t editorTab) bool { return t.id() == a.activeTab.Peek() })
	if idx < 0 {
		idx = 0
	}
	next := tabs[(idx+dir+len(tabs))%len(tabs)]
	a.activateEditorTab(next.id())
}

// resetEditorTabs is the project-switch reset: Log only.
func (a *App) resetEditorTabs() {
	a.tabs.Set([]editorTab{{kind: tabLog}})
	a.activeTab.Set("log")
	a.tabHistory = []string{"log"}
}

// restoreEditorTabs applies remembered tabs for the repository
// that just opened, pruning ones whose subject is gone (a
// working diff whose file is clean, a merge whose conflict is
// resolved). File/commit/compare tabs restore as-is; their
// panels say so if the content moved.
func (a *App) restoreEditorTabs(states []config.EditorTabState, active string) {
	tabs := []editorTab{{kind: tabLog}}
	for _, st := range states {
		t, ok := tabFromState(st)
		if !ok || t.kind == tabLog {
			continue
		}
		if slices.ContainsFunc(tabs,
			func(x editorTab) bool { return x.id() == t.id() }) {
			continue
		}
		switch t.kind {
		case tabWorkingDiff:
			if _, ok := a.changeFor(t.path); !ok {
				continue
			}
		case tabMerge:
			if !slices.Contains(a.conflictPaths(), t.path) {
				continue
			}
		}
		tabs = append(tabs, t)
	}
	a.tabs.Set(tabs)
	a.tabHistory = []string{"log"}
	if _, ok := a.tabByID(active); ok && active != "" {
		a.activateEditorTab(active)
	} else {
		a.activeTab.Set("log")
	}
}

// tabStates is the persisted form of the strip (Log omitted).
func (a *App) tabStates() []config.EditorTabState {
	var out []config.EditorTabState
	for _, t := range a.tabs.Peek() {
		if t.kind != tabLog {
			out = append(out, t.state())
		}
	}
	return out
}

// --- frame: rail, left tool window, tab strip, editor area ---

// activityRail is Rebased's tool-window rail: Project and
// Commit on top (one left tool window at a time; clicking the
// open one collapses the left side), Log at the bottom
// returning the editor area to the Log tab. The old rail's
// dead Git/Terminal buttons are gone — Git operations live in
// the Git menu / operations popup, and there is no terminal.
func (a *App) activityRail() {
	ui.Column().Style(s.Width(38), s.Height(s.Fill), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 1, 0, 0)).Children(func() {
		railButton := func(icon, label, tool string) {
			iconButton(icon).Key("rail-"+strings.ToLower(label)).
				Label(label).Tooltip(label+" tool window").
				Style(s.Width(37), s.Height(40), s.When(func() bool { return a.leftTool.Get() == tool }, s.TextColor(s.Palette.Accent), s.Background(s.Palette.Background))).
				Disabled(func() bool { return !a.opened.Get() }).
				OnClick(func() { a.toggleLeftTool(tool) })
		}
		railButton("M1 8h4M11 8h4M11 8a3 3 0 1 1-6 0a3 3 0 1 1 6 0", "Commit", "commit")
		ui.Box().Style(s.Height(11))
		railButton("M1.5 3h5l2 2h6v8h-13z", "Project", "project")
		ui.Box().Style(s.Grow(1))
		iconButton("M4 5v6M4 10c0-3 8-1 8-5M6 3a2 2 0 1 1-4 0a2 2 0 1 1 4 0M14 3a2 2 0 1 1-4 0a2 2 0 1 1 4 0M6 13a2 2 0 1 1-4 0a2 2 0 1 1 4 0").Key("rail-log").Label("Log").
			Tooltip("Show Log (editor tab)").
			Style(s.Width(37), s.Height(40)).
			Disabled(func() bool { return !a.opened.Get() }).
			OnClick(a.showLogTab)
	})
}

// toggleLeftTool switches the left tool window; clicking the
// open one collapses the left side (editor area widens).
func (a *App) toggleLeftTool(tool string) {
	if a.leftTool.Peek() == tool {
		a.leftTool.Set("")
	} else {
		a.leftTool.Set(tool)
	}
	a.scheduleWindowSave()
}

// showLeftTool opens a left tool window (menus/shortcuts).
func (a *App) showLeftTool(tool string) {
	a.leftTool.Set(tool)
	a.scheduleWindowSave()
}

// leftToolWindow hosts the one open left tool window.
func (a *App) leftToolWindow() {
	ui.Show(func() bool { return a.leftTool.Get() == "commit" }, a.commitPanel)
	ui.Show(func() bool { return a.leftTool.Get() == "project" }, a.projectTree)
}

// editorArea is the tab strip plus the active tab full-area:
// Log, diff, source, compare and merge mutually replace each
// other here, never squeeze side by side.
func (a *App) editorArea() {
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		a.tabStrip()
		ui.DynamicOn(a.activeTab.Get, func(id string) {
			t, _ := a.tabByID(id)
			switch t.kind {
			case tabWorkingDiff:
				a.workingDiffPanel()
			case tabCommitDiff:
				a.commitDiffPanel()
			case tabCompare:
				a.comparePanel()
			case tabFile:
				a.fileViewPanel()
			case tabMerge:
				a.mergePanel()
			default:
				a.logTab()
			}
		})
	})
}

// tabStrip renders the editor tabs. Preview titles are italic;
// every tab but Log carries a ✕; the context menu pins and
// bulk-closes.
func (a *App) tabStrip() {
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(34), s.Padding(2, 6), s.Gap(2),
		s.Align(s.Center), barWrap,
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border),
		s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Dynamic(func() {
			active := a.activeTab.Get()
			titles := map[string]int{}
			for _, t := range a.tabs.Get() {
				titles[t.title()]++
			}
			for _, t := range a.tabs.Get() {
				t := t
				id := t.id()
				title := t.title()
				if titles[title] > 1 && t.path != "" {
					if dir := path.Dir(t.path); dir != "." {
						title += " — " + dir
					}
				}
				style := s.Of(shrinky, s.Padding(4, 8), s.FontSize(12))
				if t.preview {
					style = s.Of(style, s.Italic(true))
				}
				if id == active {
					style = s.Of(style, s.FontWeight(s.Bold),
						s.Background(s.Palette.Background),
						s.BorderColor(s.Palette.Accent), s.BorderWidth(0, 0, 2, 0))
				}
				btn := ui.Button(title).Key("tab-" + id).
					Label("Editor tab " + title).
					Tooltip(t.tooltip()).Style(style).
					OnClick(func() { a.activateEditorTab(id) })
				btn.ContextMenu(func(m *ui.Menu) {
					if t.preview {
						m.Item("Pin Tab").ID("tab-pin").
							OnClick(func() { a.pinEditorTab(id) })
					}
					if t.kind != tabLog {
						m.Item("Close Tab").ID("tab-close").
							OnClick(func() { a.closeEditorTab(id) })
					}
					m.Item("Close Other Tabs").ID("tab-close-others").
						OnClick(func() { a.closeOtherTabs(id) })
					m.Item("Close All Tabs").ID("tab-close-all").
						OnClick(a.closeAllTabs)
				})
				if t.kind != tabLog {
					ui.Button("✕").Key("tab-close-"+id).
						Label("Close tab "+t.title()).
						Style(s.Shrink(0), s.Padding(2, 4), s.FontSize(11)).
						OnClick(func() { a.closeEditorTab(id) })
				}
			}
		})
	})
}

// commitDiffPanel is a commit file's diff as a full-area editor
// tab (the commit vs its first parent), with Annotate/History
// entries for that file at that revision.
func (a *App) commitDiffPanel() {
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 8), s.Gap(4),
			s.Align(s.Center), barWrap,
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(func() string {
				t := a.activeEditorTab()
				subject := ""
				if c := a.current(); c.Hash == t.hash {
					subject = " — " + c.Subject
				}
				return t.path + " @ " + shortHash(t.hash) + subject
			}).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, s.Grow(1), shrinky)
			ui.Button(a.L("Annotate")).Key("cd-annotate").Style(shrinky).
				Label("Annotate this file at this revision").
				OnClick(func() {
					t := a.activeEditorTab()
					a.openBlame(t.path, t.hash)
				})
			ui.Button(a.L("History")).Key("cd-history").Style(shrinky).
				Label("File history of this file").
				OnClick(func() {
					t := a.activeEditorTab()
					a.openHistory(t.path, t.hash)
				})
			ui.Button("✕").Key("cd-exit").Style(s.Shrink(0)).
				Label("Close commit diff tab").
				OnClick(func() { a.closeEditorTab(a.activeTab.Peek()) })
		})
		ui.Text(a.detailLine).Style(s.FontSize(11), muted, oneLine, s.Padding(4, 8))
		a.diffOptionsBar(surfMain)
		a.diffBody(surfMain, "Commit diff")
	})
}

// comparePanel is a comparison as a full-area editor tab: the
// differing-files outline beside the selected file's diff, with
// the compare title/note and its exit. It no longer hijacks the
// Log tab's Changed Files.
func (a *App) comparePanel() {
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 8), s.Gap(4),
			s.Align(s.Center), barWrap,
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(a.compareTitle).Style(s.FontSize(12), s.FontWeight(s.Bold),
				oneLine, s.Grow(1), shrinky)
			ui.Text(a.compareNote).Style(s.FontSize(11), muted, oneLine, shrinky)
			ui.Button(a.L("✕ Compare")).Key("compare-exit").Style(shrinky).
				Label("Exit compare").
				OnClick(a.exitCompare)
		})
		ui.SplitPercent(a.comparePct, a.compareOutline, func() {
			ui.Column().Style(fill).Children(func() {
				ui.Text(a.detailLine).Style(s.FontSize(11), muted, oneLine, s.Padding(4, 8))
				a.diffOptionsBar(surfMain)
				a.diffBody(surfMain, "Compare diff")
			})
		}).Limits(ui.SplitLimits{FirstMin: 220, SecondMin: 320}).Style(fill)
	})
}

// compareOutline is the compare tab's differing-files tree.
func (a *App) compareOutline() {
	a.outlinePane("Changed Files", a.compareOutlineRows, a.compareSelectedFile, false)
}

// logTab is the Log editor tab: Branches pane | Commits graph |
// Changed Files over Commit Details. Selecting a commit updates
// only the right column; clicking a changed file opens its diff
// tab (see the selectedFile watch in View).
func (a *App) logTab() {
	commitsAndRight := func() {
		ui.SplitPercent(a.rightPct, a.logPanel, func() {
			ui.SplitVerticalPercent(a.detailPct, a.changedFilesPane, a.commitDetailsPane).
				Style(fill)
		}).Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 150}).Style(fill)
	}
	ui.Show(a.branchesPane.Get, func() {
		ui.Split(a.branchesW, a.branchesPaneView, commitsAndRight).
			Limits(ui.SplitLimits{FirstMin: 150, FirstMax: 420, SecondMin: 330}).Style(fill)
	}, func() {
		ui.Row().Style(fill).Children(func() {
			ui.Box().Style(s.Width(38), s.Height(s.Fill), s.Background(s.Palette.Surface)).Children(func() {
				ui.Button(a.L("Branches")).Key("branches-show").Label("Show Branches pane").
					Style(s.Width(108), s.Height(38), s.Rotate(-90), s.X(-35), s.Y(35), s.BorderWidth(0), s.Background(s.Palette.Surface)).
					OnClick(func() { a.branchesPane.Set(true); a.scheduleWindowSave() })
			})
			ui.Column().Style(s.Grow(1), s.Basis(0), s.Height(s.Fill), shrinky).Children(commitsAndRight)
		})
	})
}

// branchesPaneView is the Log's Branches pane: Local / Remote /
// Tags. Clicking a branch filters the Log to it (clicking again,
// or All, clears); the context menu carries the same branch
// operations as the Branches popup. Clicking a tag selects its
// commit in the Log.
func (a *App) branchesPaneView() {
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 8), s.Gap(4),
			s.Align(s.Center), barWrap,
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(a.L("Branches")).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, shrinky)
			ui.Box().Style(s.Grow(1))
			ui.Button("+").Key("branches-new").Label("New Branch").Style(shrinky).
				Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
				OnClick(func() { a.openNewBranch("") })
			ui.Button("⟨").Key("branches-hide").Label("Hide Branches pane").Style(shrinky).
				OnClick(func() {
					a.branchesPane.Set(false)
					a.scheduleWindowSave()
				})
		})
		ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				a.branchesPaneRows()
			})
		})
	})
}

// branchesPaneRows is the scrollable Local/Remote/Tags list.
func (a *App) branchesPaneRows() {
	ui.Dynamic(func() {
		list := a.branchList.Get()
		filter := a.logBranch.Get()
		current := a.currentBranch()
		row := func(label, name string, menu func(m *ui.Menu)) {
			text := label
			if name == filter {
				text = "▸ " + label
			}
			btn := ui.Button(text).Key("bp-"+label).
				Label("Filter log to "+label).
				Style(s.Width(s.Fill), s.Padding(3, 8), s.FontSize(12),
					shrinky).
				OnClick(func() {
					if a.logBranch.Peek() == name {
						a.logBranch.Set(allBranches)
					} else {
						a.logBranch.Set(name)
					}
				})
			if menu != nil {
				btn.ContextMenu(menu)
			}
		}
		section := func(title string) {
			ui.Text(title).Style(s.FontSize(11), s.FontWeight(s.Bold), muted,
				s.Padding(6, 8, 2, 8), oneLine)
		}
		row("All branches", allBranches, nil)
		section("Local")
		for _, b := range list.Local {
			b := b
			label := b.Name
			if b.Current {
				label += " ✓"
			}
			if track := trackingLabel(b); track != "" {
				label += "  " + track
			}
			row(label, b.Name, func(m *ui.Menu) {
				a.localBranchOps(m, b, current, "pane:")
			})
		}
		if len(list.Remote) > 0 {
			section("Remote")
			for _, rb := range list.Remote {
				rb := rb
				row(rb.Name, rb.Name, func(m *ui.Menu) {
					a.remoteBranchOps(m, rb, current)
				})
			}
		}
		section("Tags")
		tags := a.paneTags.Get()
		if len(tags) == 0 {
			ui.Text(a.lt("No tags")).Style(s.FontSize(11), muted, s.Padding(2, 8))
		}
		for _, tag := range tags {
			tag := tag
			ui.Button(tag.Name).Key("bp-tag-"+tag.Name).
				Label("Select commit tagged "+tag.Name).
				Style(s.Width(s.Fill), s.Padding(3, 8), s.FontSize(12),
					shrinky).
				OnClick(func() { a.selectCommitInLog(tag.Hash) })
		}
		ui.Button(a.L("Manage Tags…")).Key("bp-tags-manage").
			Label("Manage Tags").Style(shrinky, s.Padding(3, 8)).
			Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
			OnClick(a.openTags)
	})
}

// changedFilesPane is the Log tab's right-top: the selected
// commit's Changed Files. Single-click opens the file's diff as
// a preview tab; double-click pins it.
func (a *App) changedFilesPane() {
	a.outlinePane("Changed Files", a.outline, a.selectedFile, true)
}

// outlinePane renders one changed-files tree (commit or
// compare). annotate adds the Annotate/History header entries
// for the selected file at the selected revision.
func (a *App) outlinePane(title string, rows *ui.Signal[[]outlineNode],
	selected *ui.Signal[string], annotate bool) {
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 0, 1)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 8), s.Gap(4),
			s.Align(s.Center), barWrap,
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(a.L(title)).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, s.Grow(1), shrinky)
			if annotate {
				ui.Show(func() bool { return selected.Get() != "" }, func() {
					ui.Button(a.L("Annotate")).Key("outline-annotate").Style(shrinky).
						Label("Annotate selected file at selected revision").
						OnClick(func() {
							a.openBlame(selected.Peek(), a.selected.Peek())
						})
					ui.Button(a.L("History")).Key("outline-history").Style(shrinky).
						Label("File history of selected file").
						OnClick(func() {
							a.openHistory(selected.Peek(), a.selected.Peek())
						})
				})
			}
		})
		cols := []ui.TableColumn{{Title: "Name"}, {Title: "±", Width: 70, Align: s.End}}
		ui.OutlineTable(rows, func(n outlineNode) string { return n.path },
			func(n outlineNode) []outlineNode { return n.kids }, cols,
			func(n outlineNode, col int) {
				if col == 0 {
					ui.Text(n.name).Style(s.FontSize(12), oneLine)
				} else if n.file != nil {
					if n.file.Binary {
						ui.Text(a.lt("binary")).Style(s.FontSize(11), muted, oneLine)
					} else {
						ui.Textf("+%d −%d", n.file.Added, n.file.Deleted).
							Style(s.FontSize(11), muted, oneLine)
					}
				}
			}).Select(selected).
			OnActivate(func(n outlineNode) {
				if n.file != nil && annotate {
					a.openCommitDiff(a.selected.Peek(), n.file.Path, false)
				}
			}).
			Expanded(a.outlineOpen).
			Label(title).Style(s.Grow(1), s.Width(s.Fill))
	})
}

// commitDetailsPane is the Log tab's right-bottom: the selected
// commit's subject, author/date, body and file counts. The diff
// itself lives in its own editor tab now.
func (a *App) commitDetailsPane() {
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 1)).Children(func() {
		panelHeader("Commit Details")
		ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(3)).Children(func() {
			ui.Text(func() string {
				if c := a.current(); c.Hash != "" {
					return c.Subject
				}
				return "Select a commit to view Changed Files"
			}).Style(s.FontSize(13), s.FontWeight(s.Bold))
			ui.Text(func() string {
				c := a.current()
				if c.Hash == "" {
					return ""
				}
				_ = a.presRev.Get()
				return c.Short + "  ·  " +
					config.FormatAuthor(c.Author, c.AuthorEmail, a.settings.AuthorDisplay)
			}).Style(s.FontSize(11), muted, oneLine)
			ui.Text(func() string {
				c := a.current()
				if c.Hash == "" {
					return ""
				}
				_ = a.presRev.Get()
				line := config.FormatDate(c.Date, time.Now(), a.settings.DateFormat)
				if len(c.Parents) > 0 {
					var parents []string
					for _, p := range c.Parents {
						parents = append(parents, shortHash(p))
					}
					line += "  ·  parent " + strings.Join(parents, ", ")
				}
				return line
			}).Style(s.FontSize(11), muted, oneLine)
			ui.Show(func() bool { return a.current().Body != "" }, func() {
				ui.Text(func() string { return a.current().Body }).
					Style(s.FontSize(11), muted)
			})
			ui.Text(func() string {
				_ = a.outline.Get() // follow commit selection
				if a.current().Hash == "" {
					return ""
				}
				added, deleted := 0, 0
				for _, f := range a.commitFiles {
					added += f.Added
					deleted += f.Deleted
				}
				return fmt.Sprintf("%d file(s)  +%d −%d — click a file for its diff",
					len(a.commitFiles), added, deleted)
			}).Style(s.FontSize(11), muted)
		})
	})
}

// openCommitDiff opens a commit file's diff tab (preview for a
// single click, pinned for double-click/⌘D/menu).
func (a *App) openCommitDiff(hash, path string, preview bool) {
	if hash == "" || path == "" {
		return
	}
	a.openEditorTab(editorTab{kind: tabCommitDiff, hash: hash,
		path: path, preview: preview})
}
