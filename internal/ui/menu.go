package mainpage

import (
	"fmt"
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
		a.subSummary.Peek(), a.recentsFingerprint(),
		a.settings.Language+"|"+fmt.Sprint(a.settings.Keymap))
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
	settingsAccel := a.effectiveBinding("settings").accelerator()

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
						a.saveDeepen4()
					}
					a.notifyMenu()
				}))
	}

	conflicts := a.conflictCount() > 0 || a.opState.Peek() != ""
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Label: L("File"), Submenu: []*mygo.MenuItem{
			menuItem("file:open", L("Open…"), a.effectiveBinding("open").accelerator(),
				!a.busy.Peek() && !a.cloneBusy.Peek(), a.openOpenDialog),
			menuItem("file:clone", L("Clone…"), "",
				!a.busy.Peek() && !a.cloneBusy.Peek(), a.openCloneDialog),
			menuItem("file:new-window", L("New Window"),
				a.effectiveBinding("new-window").accelerator(),
				true, a.openNewWindow),
			{Label: L("Open Recent"), Submenu: recentItems},
			mygo.Separator(),
			menuItem("file:settings", L("Settings…"), settingsAccel, true,
				a.openSettings),
			mygo.Separator(),
			{Role: mygo.RoleClose},
		}},
		{Role: mygo.RoleEditMenu},
		{Label: L("Git"), Submenu: []*mygo.MenuItem{
			menuItem("git:commit", L("Commit…"), a.effectiveBinding("commit").accelerator(),
				opened, a.openCommitDialog),
			menuItem("git:commit-push", L("Commit and Push…"), a.effectiveBinding("commit-push").accelerator(),
				commitOK, a.doCommitAndPush),
			mygo.Separator(),
			menuItem("git:update", L("Update Project…"), a.effectiveBinding("update").accelerator(),
				idle, a.openUpdate),
			menuItem("git:pull", L("Pull…"), "", idle, a.openPull),
			menuItem("git:push", L("Push…"), a.effectiveBinding("push").accelerator(),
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
			menuItem("git:rollback", L("Rollback…"), a.effectiveBinding("rollback").accelerator(),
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
			menuItem("git:sparse", "Sparse Checkout…", "", idle, a.openSparse),
			menuItem("git:credentials", "Credentials…", "", idle, a.openCredentials),
			menuItem("git:clean", "Clean Untracked…", "", idle, a.openClean),
			menuItem("git:compare-commits", "Compare Two Commits…", "", idle, a.openCompareCommits),
			menuItem("git:merge-opts", "Merge Branch with Options…", "", idle, a.openMergeOptions),
			menuItem("git:remote-edit", "Edit Remote…", "", idle, a.openRemoteEdit),
			menuItem("git:github-repos", "Clone from GitHub (gh)…", "", true, a.openGitHubRepos),
			mygo.Separator(),
			menuItem("git:ops", L("Git Operations Popup…"), a.effectiveBinding("gitops").accelerator(),
				true, func() { a.opsOpen.Set(true) }),
		}},
		{Label: L("View"), Submenu: []*mygo.MenuItem{
			menuItem("view:search", L("Search Commits"), a.effectiveBinding("search").accelerator(),
				opened, a.focusLogSearch),
			menuItem("view:project", L("Show Project Window"), a.effectiveBinding("projectpanel").accelerator(),
				opened, func() { a.showLeftTool("project") }),
			menuItem("view:commit", L("Show Commit Window"), a.effectiveBinding("commitpanel").accelerator(),
				opened, a.focusCommitMessage),
			menuItem("view:log", L("Show Log"), a.effectiveBinding("log").accelerator(), opened,
				a.showLogTab),
			mygo.Separator(),
			menuItem("view:diff", L("Show Diff"), a.effectiveBinding("diff").accelerator(),
				opened, a.showSelectedDiff),
			menuItem("view:close-tab", L("Close Editor Tab"), a.effectiveBinding("close-tab").accelerator(),
				opened, func() { a.closeEditorTab(a.activeTab.Peek()) }),
			menuItem("view:next-tab", L("Next Editor Tab"), a.effectiveBinding("next-tab").accelerator(),
				opened, func() { a.cycleTab(1) }),
			menuItem("view:prev-tab", L("Previous Editor Tab"), a.effectiveBinding("prev-tab").accelerator(),
				opened, func() { a.cycleTab(-1) }),
			mygo.Separator(),
			menuItem("view:parent", L("Go to Parent Commit"), a.effectiveBinding("parent").accelerator(),
				opened, a.goToParent),
			menuItem("view:child", L("Go to Child Commit"), a.effectiveBinding("child").accelerator(),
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

// focusCommitMessage is Show Commit Window (Alt+0/⌘0): open
// the Commit tool window and focus its message field. The
// field mounts with the tool window, so focus lands after the
// frame that mounts it.
func (a *App) focusCommitMessage() {
	a.showLeftTool("commit")
	if a.post != nil {
		a.post(func() {
			if a.msgEl != nil {
				a.msgEl.Focus()
			}
		})
	} else if a.msgEl != nil {
		a.msgEl.Focus()
	}
}

// saveActiveTab is Save (⌘S): whichever editable surface the
// active tab holds — source tab or working diff.
func (a *App) saveActiveTab() {
	switch a.activeEditorTab().kind {
	case tabFile:
		a.saveSourceEdit()
	case tabWorkingDiff:
		a.saveWorkingEdit()
	}
}

// openCommitDialog is Commit… (Ctrl/⌘K): IntelliJ opens the
// commit dialog, so Headlane does too (Mac check 2026-12-13 —
// focus-only read as a broken shortcut). The dialog reuses the
// panel's exact state: same checkboxes (checked = staged), same
// message draft, same commitState guards; nothing commits blind.
func (a *App) openCommitDialog() {
	if !a.opened.Peek() {
		return
	}
	a.opsOpen.Set(false)
	a.commitOpen.Set(true)
}

// commitDialog hosts the ⌘K commit dialog beside the other
// menu dialogs.
func (a *App) commitDialog() {
	ui.Dialog(a.commitOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.lt("Commit Changes")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			if len(a.clState.Lists) > 1 {
				return fmt.Sprintf("Changelist: %s", a.clState.Active().Name)
			}
			return fmt.Sprintf("%d modified, %d unversioned",
				len(a.tracked.Get()), len(a.untracked.Get()))
		}).Style(s.FontSize(11), muted, oneLine)
		fileRow := func(c git.Change) {
			ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.CheckboxState(a.checkedSignal(c.Path), "").
					Label("Include " + c.Path + " in commit").
					Disabled(func() bool {
						return a.busy.Get() ||
							(c.Conflicted() && a.opState.Get() == "")
					}).
					OnClick(func() { a.toggleStage(c) })
				ui.Text(c.Path).Style(s.FontSize(12), oneLine, s.Grow(1))
				ui.Text(string(c.Code())).Style(s.FontSize(11), s.FontWeight(s.Bold),
					s.TextColor(s.Palette.Accent))
			})
		}
		ui.List(a.tracked, func(c git.Change) string { return c.Path },
			func(c git.Change, row ui.ListRow) { fileRow(c) }).
			RowHeight(24).Label("Files to commit").
			Style(s.Height(174), s.Width(s.Fill))
		ui.Show(func() bool { return len(a.untracked.Get()) > 0 }, func() {
			ui.Text(func() string {
				return fmt.Sprintf("Unversioned Files  %d", len(a.untracked.Get()))
			}).Style(s.FontSize(12), muted, s.Padding(0, 8))
			ui.List(a.untracked, func(c git.Change) string { return c.Path },
				func(c git.Change, row ui.ListRow) { fileRow(c) }).
				RowHeight(24).Label("Unversioned files to commit").
				Style(s.Height(72), s.Width(s.Fill))
		})
		ui.TextArea(a.msg).Placeholder("Commit message").
			Label("Commit message (dialog)").
			Style(s.Height(96), s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 0, 0, 0), s.Gap(8), s.Align(s.Center), barWrap).Children(func() {
			ui.Text(func() string { _, reason := a.commitState(); return reason }).
				Style(s.FontSize(11), muted, oneLine, s.Grow(1), shrinky)
			ui.Button(a.L("Cancel")).Key("commit-dialog-cancel").
				OnClick(func() { a.commitOpen.Set(false) })
			ui.Button(a.L("Commit and Push…")).Key("commit-dialog-push").
				Disabled(func() bool { ok, _ := a.commitState(); return !ok }).
				OnClick(func() {
					a.commitOpen.Set(false)
					a.doCommitAndPush()
				})
			ui.PrimaryButton(a.L("Commit")).Key("commit-dialog-commit").
				Disabled(func() bool { ok, _ := a.commitState(); return !ok }).
				OnClick(func() {
					a.commitOpen.Set(false)
					a.doCommit()
				})
		})
	})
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

// registerShortcuts binds the (possibly customised) shortcuts
// in-window; see deepen3.go for the keymap model. Menu
// accelerators carry the same bindings for the menu bar;
// actions guard themselves, so double delivery is harmless
// (dialogs open once, operations check busy/commit state).
// Parent/child double as interactive-rebase step reorder, but
// that binding is registered inside the rebase dialog itself
// (rebase.go): a modal dialog holds window shortcuts, so these
// would never fire while it is open.
func (a *App) registerShortcuts() {
	effective, _ := resolveKeymap(a.settings.Keymap)
	bind := func(action string, run func()) {
		if b := effective[action]; !b.none {
			ui.Shortcut(b.mods, b.key, run)
		}
	}
	bind("search", a.focusLogSearch)
	bind("commit", a.openCommitDialog)
	bind("commit-push", func() {
		if ok, _ := a.commitState(); ok {
			a.doCommitAndPush()
		}
	})
	bind("update", func() {
		if a.opened.Peek() && !a.busy.Peek() {
			a.openUpdate()
		}
	})
	bind("push", func() {
		if a.opened.Peek() && !a.busy.Peek() {
			a.openPush()
		}
	})
	bind("rollback", a.rollbackFromMenu)
	bind("gitops", func() { a.opsOpen.Set(true) })
	bind("log", a.showLogTab)
	bind("commitpanel", a.focusCommitMessage)
	bind("projectpanel", func() { a.showLeftTool("project") })
	bind("diff", a.showSelectedDiff)
	bind("close-tab", func() { a.closeEditorTab(a.activeTab.Peek()) })
	bind("next-tab", func() { a.cycleTab(1) })
	bind("prev-tab", func() { a.cycleTab(-1) })
	bind("save", a.saveActiveTab)
	bind("open", a.openOpenDialog)
	bind("parent", a.goToParent)
	bind("child", a.goToChild)
	bind("next-change", func() { a.gotoChange(a.activeDiffSurface(), 1) })
	bind("prev-change", func() { a.gotoChange(a.activeDiffSurface(), -1) })
	bind("settings", a.openSettings)
	bind("cl-next", func() { a.moveSelectedToAdjacentChangelist(1) })
	bind("cl-prev", func() { a.moveSelectedToAdjacentChangelist(-1) })
	bind("new-window", a.openNewWindow)
}

// shortcutHelpRows is the Help > Keyboard Shortcuts list with
// the effective (possibly customised) bindings.
func (a *App) shortcutHelpRows() [][2]string {
	effective, _ := resolveKeymap(a.settings.Keymap)
	var rows [][2]string
	for _, act := range keymapActions() {
		rows = append(rows, [2]string{act.label, effective[act.id].display()})
	}
	return rows
}

// menuDialogs hosts the Git Operations popup and shortcut help.
func (a *App) menuDialogs() {
	ui.Dialog(a.opsOpen, func(panel ui.Element) {
		panel.Style(s.Width(420))
		ui.Text(a.lt("Git Operations")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		opened := func() bool { return a.opened.Get() && !a.busy.Get() }
		ops := []struct {
			label   string
			enabled func() bool
			run     func()
		}{
			{"Commit…", func() bool { return a.opened.Get() }, a.openCommitDialog},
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
			{"Incoming Changes…", opened, a.openIncoming},
			{"Apply Chunk from Commit…", opened, func() { a.openChunkDialog("", "") }},
			{"Edit Staged Version…", opened, func() { a.openStagedEdit("") }},
			{"Open…", func() bool { return !a.busy.Get() }, a.openOpenDialog},
			{"Clone…", func() bool { return !a.busy.Get() }, a.openCloneDialog},
		}
		for _, op := range ops {
			op := op
			ui.Button(a.lt(op.label)).Key("ops-" + op.label).Label(op.label).
				Disabled(func() bool { return !op.enabled() }).
				OnClick(func() {
					a.opsOpen.Set(false)
					op.run()
				})
		}
		ui.Row().Style(s.Justify(s.End)).Children(func() {
			ui.Button(a.lt("Close")).Key("ops-close").
				OnClick(func() { a.opsOpen.Set(false) })
		})
	})

	ui.Dialog(a.shortcutsOpen, func(panel ui.Element) {
		panel.Style(s.Width(480))
		ui.Text(a.lt("Keyboard Shortcuts")).
			Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.lt("IntelliJ defaults (JetBrains Git documentation), customisable in Settings. cmd is ⌘ on macOS, Ctrl elsewhere.")).
			Style(s.FontSize(11), muted)
		for _, row := range a.shortcutHelpRows() {
			row := row
			ui.Row().Style(s.Gap(12)).Children(func() {
				ui.Text(row[0]).Style(s.FontSize(12), s.Grow(1))
				ui.Text(row[1]).Style(s.FontSize(12), muted, oneLine)
			})
		}
		ui.Row().Style(s.Justify(s.End)).Children(func() {
			ui.PrimaryButton(a.lt("Close")).Key("shortcuts-close").
				OnClick(func() { a.shortcutsOpen.Set(false) })
		})
	})
}
