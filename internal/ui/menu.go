package mainpage

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The native menu bar and keyboard shortcuts, Rebased/IntelliJ
// shape: File (Open…/Clone…/Open Recent/Settings…), Edit, Git
// (the operations that used to be scattered across panel
// buttons), View, Window, Help. MyGo beta.11 has a real menu bar
// (App.SetMenu, menu bar on macOS, window menu elsewhere) with
// accelerators and SetEnabled, and ui.Shortcut for in-window
// keys — both are used: accelerators label the menu items, and
// the same bindings register in the window so they work whether
// or not the platform routes menu accelerators first. Every
// action guards itself the way its button does, so a shortcut
// can never do what a disabled button would not.
//
// Shortcut source: JetBrains IntelliJ Git documentation,
// "Main version control shortcuts" and the commit page
// (2026-12-12): Commit Ctrl+K, Commit and Push Ctrl+Alt+K,
// Update Project Ctrl+T, Push Ctrl+Shift+K, Rollback
// Ctrl+Alt+Z, VCS Operations Popup Alt+`, Show Version Control
// Alt+9, Show Commit Alt+0, Settings Ctrl+Alt+S (⌘, on macOS
// keymap). Ctrl here is CmdOrCtrl: ⌘ on macOS, Ctrl elsewhere,
// matching the macOS keymap's ⌘K/⌘T/⌘⇧K. Open… ⌘O/Ctrl+O is
// the platform File convention IntelliJ also uses on macOS.

// notifyMenu asks main to rebuild the native menu when
// enablement or recents actually changed — load() runs on every
// watcher refresh, and reinstalling the menu bar each time
// would flicker it on macOS. Nil callback in headless tests.
func (a *App) notifyMenu() {
	if a.OnMenuChanged == nil {
		return
	}
	commitOK, _ := a.commitState()
	state := fmt.Sprintf("%v|%v|%v|%v|%v|%d|%d|%d|%v|%s|%s|%s",
		a.opened.Peek(), a.busy.Peek(), a.cloneBusy.Peek(), commitOK,
		a.opState.Peek(), a.conflictCount(),
		len(a.tracked.Peek())+len(a.untracked.Peek()),
		len(a.rollbackTargetsForMenu()), a.bisectState.Peek().Active,
		a.subSummary.Peek(), a.recentsFingerprint(), a.settings.Language)
	if state == a.menuState {
		return
	}
	a.menuState = state
	a.OnMenuChanged()
}

func (a *App) recentsFingerprint() string {
	var b strings.Builder
	for _, r := range a.settings.RecentProjects {
		b.WriteString(r.Path)
		b.WriteByte(0)
	}
	return b.String()
}

// menuItem builds one native menu item wired to action.
func menuItem(id, label, accelerator string, enabled bool, action func()) *mygo.MenuItem {
	item := &mygo.MenuItem{
		ID: id, Label: label, Accelerator: accelerator, Disabled: !enabled,
	}
	if action != nil {
		item.Click = func(*mygo.MenuItem, *mygo.Window) { action() }
	}
	return item
}

// Menu builds the application menu bar from current state. Main
// installs it with App.SetMenu and rebuilds it on OnMenuChanged.
func (a *App) Menu() *mygo.Menu {
	opened := a.opened.Peek()
	idle := opened && !a.busy.Peek() && !a.cloneBusy.Peek()
	commitOK, _ := a.commitState()
	// Main-menu labels follow the Language presentation setting
	// (i18n.go: shallow by design, English fallback per label).
	lang := a.settings.Language
	L := func(key string) string { return tr(lang, key) }
	settingsAccel := "CmdOrCtrl+Alt+S"
	if runtime.GOOS == "darwin" {
		settingsAccel = "CmdOrCtrl+,"
	}

	recentItems := []*mygo.MenuItem{}
	for _, r := range a.settings.RecentProjects {
		r := r
		recentItems = append(recentItems, menuItem(
			"recent:"+r.Path, r.Name+" — "+r.Path, "",
			!a.busy.Peek() && !recentMissing(r),
			func() { a.openProjectPath(r.Path) }))
	}
	if len(recentItems) == 0 {
		recentItems = append(recentItems,
			menuItem("recent:none", L("No Recent Projects"), "", false, nil))
	} else {
		recentItems = append(recentItems, mygo.Separator(),
			menuItem("recent:clear", L("Clear Recent Projects"), "", true,
				func() {
					a.settings.RecentProjects = nil
					a.recents.Set(nil)
					a.recordedRoot = ""
					if file := settingsFile(); file != "" {
						_ = a.settings.SaveTo(file)
					}
					a.notifyMenu()
				}))
	}

	conflicts := a.conflictCount() > 0 || a.opState.Peek() != ""
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Label: L("File"), Submenu: []*mygo.MenuItem{
			menuItem("file:open", L("Open…"), "CmdOrCtrl+O",
				!a.busy.Peek() && !a.cloneBusy.Peek(), a.openOpenDialog),
			menuItem("file:clone", L("Clone…"), "",
				!a.busy.Peek() && !a.cloneBusy.Peek(), a.openCloneDialog),
			{Label: L("Open Recent"), Submenu: recentItems},
			mygo.Separator(),
			menuItem("file:settings", L("Settings…"), settingsAccel, true,
				a.openSettings),
			mygo.Separator(),
			{Role: mygo.RoleClose},
		}},
		{Role: mygo.RoleEditMenu},
		{Label: L("Git"), Submenu: []*mygo.MenuItem{
			menuItem("git:commit", L("Commit…"), "CmdOrCtrl+K",
				opened, a.focusCommitMessage),
			menuItem("git:commit-push", L("Commit and Push…"), "CmdOrCtrl+Alt+K",
				commitOK, a.doCommitAndPush),
			mygo.Separator(),
			menuItem("git:update", L("Update Project…"), "CmdOrCtrl+T",
				idle, a.openUpdate),
			menuItem("git:pull", L("Pull…"), "", idle, a.openPull),
			menuItem("git:push", L("Push…"), "CmdOrCtrl+Shift+K",
				idle, a.openPush),
			menuItem("git:fetch", L("Fetch"), "", idle, a.doFetch),
			menuItem("git:fetch-options", "Fetch… (prune/tags/cleanup)", "",
				idle, a.openFetchOptions),
			mygo.Separator(),
			menuItem("git:branches", L("Branches…"), "", idle,
				func() { a.branchesOpen.Set(true) }),
			menuItem("git:new-branch", L("New Branch…"), "", idle,
				func() { a.openNewBranch("") }),
			menuItem("git:tags", L("Tags…"), "", idle, a.openTags),
			menuItem("git:ignored", "Ignored Files…", "", idle,
				a.openIgnoredFiles),
			menuItem("git:goto", "Go to Hash/Ref…", "", idle, a.openGoTo),
			mygo.Separator(),
			menuItem("git:stash", L("Stash Changes…"), "",
				idle && a.opState.Peek() == "" && a.conflictCount() == 0 &&
					len(a.tracked.Peek())+len(a.untracked.Peek()) > 0,
				a.openStash),
			menuItem("git:stash-silently", L("Stash Silently"), "",
				idle && a.opState.Peek() == "" && a.conflictCount() == 0 &&
					len(a.tracked.Peek())+len(a.untracked.Peek()) > 0,
				a.doStashSilently),
			menuItem("git:unstash", L("Unstash Changes…"), "", idle,
				a.openUnstash),
			menuItem("git:shelve", "Shelve Changes…", "",
				idle && a.opState.Peek() == "" && a.conflictCount() == 0 &&
					len(a.tracked.Peek())+len(a.untracked.Peek()) > 0,
				func() {
					a.openShelve(slices.Concat(a.tracked.Peek(), a.untracked.Peek()))
				}),
			menuItem("git:unshelve", "Unshelve Changes…", "", idle,
				a.openUnshelve),
			menuItem("git:new-changelist", "New Changelist…", "", idle,
				a.openNewChangelist),
			mygo.Separator(),
			menuItem("git:rollback", L("Rollback…"), "CmdOrCtrl+Alt+Z",
				idle && len(a.rollbackTargetsForMenu()) > 0,
				a.rollbackFromMenu),
			menuItem("git:resolve", L("Resolve Conflicts…"), "",
				idle && conflicts, a.openConflicts),
			mygo.Separator(),
			menuItem("git:remote", L("Define Remote…"), "", idle,
				func() { a.openDefineRemote(false) }),
			mygo.Separator(),
			menuItem("git:submodules", L("Submodules…"), "", idle, a.openSubmodules),
			menuItem("git:worktrees", L("Worktrees…"), "", idle, a.openWorktrees),
			menuItem("git:lfs", "Git LFS…", "", idle, a.openLFS),
			mygo.Separator(),
			menuItem("git:bisect", "Start Bisect…", "",
				idle && !a.bisectState.Peek().Active,
				func() { a.openBisectStart("") }),
			menuItem("git:reflog", L("Reflog…"), "", idle, a.openReflog),
			mygo.Separator(),
			menuItem("git:create-patch", L("Create Patch…"), "", idle,
				a.openCreatePatch),
			menuItem("git:apply-patch", L("Apply Patch…"), "", idle,
				a.openApplyPatch),
			mygo.Separator(),
			menuItem("git:compare-folders", L("Compare Folders…"), "",
				true, a.openFolderCompare),
			menuItem("git:local-history", L("Local History…"), "",
				idle, a.openLocalHistory),
			menuItem("git:three-pane", L("Compare HEAD/Staged/Local…"), "",
				idle && a.wdSelected.Peek() != "",
				func() { a.openThreePane(a.wdSelected.Peek()) }),
			menuItem("git:batch-branches", "Batch Branch Operations…", "",
				idle, a.openBatchBranches),
			menuItem("git:repo-maint", "Repository Maintenance…", "",
				idle, a.openRepoMaint),
			mygo.Separator(),
			menuItem("git:ops", L("Git Operations Popup…"), "Alt+`",
				true, func() { a.opsOpen.Set(true) }),
		}},
		{Label: L("View"), Submenu: []*mygo.MenuItem{
			menuItem("view:search", L("Search Commits"), "CmdOrCtrl+F",
				opened, a.focusLogSearch),
			menuItem("view:log", L("Show Log"), "Alt+9", opened,
				a.focusLogSearch),
			menuItem("view:commit", L("Show Commit Window"), "Alt+0",
				opened, a.focusCommitMessage),
			mygo.Separator(),
			menuItem("view:parent", "Go to Parent Commit", "Alt+Up",
				opened, a.goToParent),
			menuItem("view:child", "Go to Child Commit", "Alt+Down",
				opened, a.goToChild),
			mygo.Separator(),
			menuItem("view:refresh", L("Refresh"), "", idle, a.load),
		}},
		{Role: mygo.RoleWindowMenu},
		{Label: L("Help"), Submenu: []*mygo.MenuItem{
			menuItem("help:shortcuts", L("Keyboard Shortcuts…"), "", true,
				func() { a.shortcutsOpen.Set(true) }),
			menuItem("help:check-updates", L("Check for Updates…"), "", true,
				a.checkForUpdates),
			mygo.Separator(),
			menuItem("help:about", L("About Headlane"), "", true,
				a.openAbout),
		}},
	})
}

// focusCommitMessage is Commit… (Ctrl/⌘K) and Show Commit
// Window (Alt+0): the Commit panel is always visible in
// Headlane's layout, so invoking Commit focuses its message
// field — IntelliJ opens/selects the commit tool window the
// same way; it does not commit blind.
func (a *App) focusCommitMessage() {
	if a.msgEl != nil {
		a.msgEl.Focus()
	}
}

// rollbackTargetsForMenu is what Rollback… acts on from the
// menu/shortcut: the Changes multi-selection, else the selected
// changed file, else nothing.
func (a *App) rollbackTargetsForMenu() []git.Change {
	paths := a.wdMany.PeekKeys()
	if len(paths) == 0 && a.wdSelected.Peek() != "" {
		paths = []string{a.wdSelected.Peek()}
	}
	var targets []git.Change
	for _, path := range paths {
		if c, ok := a.changeFor(path); ok {
			targets = append(targets, c)
		}
	}
	return targets
}

func (a *App) rollbackFromMenu() {
	if targets := a.rollbackTargetsForMenu(); len(targets) > 0 &&
		a.opened.Peek() && !a.busy.Peek() {
		a.openRollback(targets)
	}
}

// registerShortcuts binds the IntelliJ VCS shortcuts in-window.
// Menu accelerators carry the same bindings for the menu bar;
// actions guard themselves, so double delivery is harmless
// (dialogs open once, operations check busy/commit state).
func (a *App) registerShortcuts() {
	ui.Shortcut(ui.Cmd, ui.KeyF, a.focusLogSearch)
	ui.Shortcut(ui.Cmd, ui.KeyK, a.focusCommitMessage)
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyK, func() {
		if ok, _ := a.commitState(); ok {
			a.doCommitAndPush()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyT, func() {
		if a.opened.Peek() && !a.busy.Peek() {
			a.openUpdate()
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyK, func() {
		if a.opened.Peek() && !a.busy.Peek() {
			a.openPush()
		}
	})
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyZ, a.rollbackFromMenu)
	ui.Shortcut(ui.Alt, ui.KeyBackquote, func() { a.opsOpen.Set(true) })
	ui.Shortcut(ui.Alt, ui.Key9, a.focusLogSearch)
	ui.Shortcut(ui.Alt, ui.Key0, a.focusCommitMessage)
	ui.Shortcut(ui.Cmd, ui.KeyO, a.openOpenDialog)
	// Graph navigation: Alt+Up to the first parent (paging the
	// Log until it loads), Alt+Down to a loaded child.
	ui.Shortcut(ui.Alt, ui.KeyUp, a.goToParent)
	ui.Shortcut(ui.Alt, ui.KeyDown, a.goToChild)
	ui.Shortcut(0, ui.KeyF7, func() { a.gotoChange(a.activeDiffSurface(), 1) })
	ui.Shortcut(ui.Shift, ui.KeyF7, func() { a.gotoChange(a.activeDiffSurface(), -1) })
	if runtime.GOOS == "darwin" {
		ui.Shortcut(ui.Cmd, ui.KeyComma, a.openSettings)
	} else {
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyS, a.openSettings)
	}
}

// shortcutHelp is the Help > Keyboard Shortcuts list: action,
// binding as IntelliJ documents it (Ctrl = ⌘ on macOS).
var shortcutHelp = [][2]string{
	{"Git Operations Popup…", "Alt+`"},
	{"Commit…", "Ctrl/⌘+K"},
	{"Commit and Push…", "Ctrl/⌘+Alt+K"},
	{"Update Project…", "Ctrl/⌘+T"},
	{"Push…", "Ctrl/⌘+Shift+K"},
	{"Rollback…", "Ctrl/⌘+Alt+Z"},
	{"Show Log", "Alt+9"},
	{"Show Commit Window", "Alt+0"},
	{"Search Commits", "Ctrl/⌘+F"},
	{"Go to Parent Commit (Log)", "Alt+Up"},
	{"Go to Child Commit (Log)", "Alt+Down"},
	{"Next Change (diff)", "F7"},
	{"Previous Change (diff)", "Shift+F7"},
	{"Open…", "Ctrl/⌘+O"},
	{"Settings…", "Ctrl+Alt+S (⌘, on macOS)"},
}

// menuDialogs hosts the Git Operations popup and shortcut help.
func (a *App) menuDialogs() {
	ui.Dialog(a.opsOpen, func(panel ui.Element) {
		panel.Style(s.Width(420))
		ui.Text("Git Operations").Style(s.FontSize(14), s.FontWeight(s.Bold))
		opened := func() bool { return a.opened.Get() && !a.busy.Get() }
		ops := []struct {
			label   string
			enabled func() bool
			run     func()
		}{
			{"Commit…", func() bool { return a.opened.Get() }, a.focusCommitMessage},
			{"Commit and Push…", func() bool {
				ok, _ := a.commitState()
				return ok
			}, a.doCommitAndPush},
			{"Update Project…", opened, a.openUpdate},
			{"Pull…", opened, a.openPull},
			{"Push…", opened, a.openPush},
			{"Fetch", opened, a.doFetch},
			{"Fetch… (prune/tags/cleanup)", opened, a.openFetchOptions},
			{"Branches…", opened, func() { a.branchesOpen.Set(true) }},
			{"New Branch…", opened, func() { a.openNewBranch("") }},
			{"Tags…", opened, a.openTags},
			{"Ignored Files…", opened, a.openIgnoredFiles},
			{"Go to Hash/Ref…", opened, a.openGoTo},
			{"Stash Changes…", opened, a.openStash},
			{"Stash Silently", opened, a.doStashSilently},
			{"Shelve Changes…", opened, func() {
				a.openShelve(slices.Concat(a.tracked.Peek(), a.untracked.Peek()))
			}},
			{"Unshelve Changes…", opened, a.openUnshelve},
			{"New Changelist…", opened, a.openNewChangelist},
			{"Unstash Changes…", opened, a.openUnstash},
			{"Rollback…", func() bool {
				return opened() && len(a.rollbackTargetsForMenu()) > 0
			}, a.rollbackFromMenu},
			{"Resolve Conflicts…", func() bool {
				return opened() &&
					(a.conflictCount() > 0 || a.opState.Get() != "")
			}, a.openConflicts},
			{"Define Remote…", opened, func() { a.openDefineRemote(false) }},
			{"Submodules…", opened, a.openSubmodules},
			{"Worktrees…", opened, a.openWorktrees},
			{"Git LFS…", opened, a.openLFS},
			{"Start Bisect…", func() bool {
				return opened() && !a.bisectState.Get().Active
			}, func() { a.openBisectStart("") }},
			{"Reflog…", opened, a.openReflog},
			{"Create Patch…", opened, a.openCreatePatch},
			{"Apply Patch…", opened, a.openApplyPatch},
			{tr(a.settings.Language, "Compare Folders…"), func() bool { return !a.busy.Get() }, a.openFolderCompare},
			{tr(a.settings.Language, "Local History…"), opened, a.openLocalHistory},
			{"Open…", func() bool { return !a.busy.Get() }, a.openOpenDialog},
			{"Clone…", func() bool { return !a.busy.Get() }, a.openCloneDialog},
		}
		for _, op := range ops {
			op := op
			ui.Button(op.label).Key("ops-" + op.label).Label(op.label).
				Disabled(func() bool { return !op.enabled() }).
				OnClick(func() {
					a.opsOpen.Set(false)
					op.run()
				})
		}
		ui.Row().Style(s.Justify(s.End)).Children(func() {
			ui.Button("Close").Key("ops-close").
				OnClick(func() { a.opsOpen.Set(false) })
		})
	})

	ui.Dialog(a.shortcutsOpen, func(panel ui.Element) {
		panel.Style(s.Width(480))
		ui.Text("Keyboard Shortcuts").
			Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text("IntelliJ defaults (JetBrains Git documentation). "+
			"Ctrl is ⌘ on macOS.").
			Style(s.FontSize(11), muted)
		for _, row := range shortcutHelp {
			row := row
			ui.Row().Style(s.Gap(12)).Children(func() {
				ui.Text(row[0]).Style(s.FontSize(12), s.Grow(1))
				ui.Text(row[1]).Style(s.FontSize(12), muted, oneLine)
			})
		}
		ui.Row().Style(s.Justify(s.End)).Children(func() {
			ui.PrimaryButton("Close").Key("shortcuts-close").
				OnClick(func() { a.shortcutsOpen.Set(false) })
		})
	})
}
