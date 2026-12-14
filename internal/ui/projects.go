package mainpage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Projects: the welcome screen, Open… / Clone… / recent projects,
// IntelliJ shape. Launching with no repository (or a path that is
// not one) lands here instead of on an empty main page behind an
// error banner: recent projects on the left, Open… and Clone…
// beside them. Opening a folder that is not a Git repository
// offers Create Git Repository, as IntelliJ does; declining
// leaves the folder untouched. Switching repositories resets
// every per-repository surface — selection, filters, drafts,
// compare/file views, watcher — so nothing from the previous
// project leaks into the next; settings and recents are the
// user's, not the project's, and survive.

// nativePickFolder is the system directory picker (MyGo
// Dialog.Open with Directory). It blocks, so callers run it off
// the UI thread and post the result back.
func nativePickFolder(title string) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: title, Directory: true, CreateDirectories: true,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// browseInto runs the folder picker and writes the choice into
// target. Headless (no post) it runs inline so tests can inject
// pickFolder and drive Browse… deterministically.
func (a *App) browseInto(title string, target *ui.Signal[string]) {
	pick := func() {
		path, err := a.pickFolder(title)
		apply := func() {
			if err != nil {
				a.errMsg.Set("Folder picker: " + err.Error())
			} else if path != "" {
				target.Set(path)
			}
		}
		if a.post != nil {
			a.post(apply)
		} else {
			apply()
		}
	}
	if a.post != nil {
		go pick()
	} else {
		pick()
	}
}

// recordRecent puts root at the front of the recent-projects
// list and persists it. Called from load() on success; the
// recordedRoot guard keeps watcher refreshes from rewriting the
// settings file every few seconds.
func (a *App) recordRecent(root string) {
	if root == "" || a.recordedRoot == root {
		return
	}
	a.recordedRoot = root
	a.settings.TouchRecent(root, projectName(root), time.Now().Unix())
	a.recents.Set(a.settings.RecentProjects)
	if path := settingsFile(); path != "" {
		// A recents write failure must not banner over a
		// repository that opened fine; Settings save reports
		// its own failures when the user edits settings.
		_ = a.settings.SaveTo(path)
		a.saveDeepen4()
	}
}

// removeRecent drops one recent entry and persists the list.
func (a *App) removeRecent(path string) {
	a.settings.RemoveRecent(path)
	a.recents.Set(a.settings.RecentProjects)
	if a.recordedRoot == path {
		a.recordedRoot = ""
	}
	if file := settingsFile(); file != "" {
		if err := a.settings.SaveTo(file); err != nil {
			a.errMsg.Set("Saving settings: " + err.Error())
		}
		a.saveDeepen4()
	}
	a.notifyMenu()
}

// recentMissing reports whether a recent project's path is gone.
// The entry stays listed (greyed, removable) rather than being
// silently forgotten — the volume may come back.
func recentMissing(r config.RecentProject) bool {
	_, err := os.Stat(r.Path)
	return err != nil
}

// resetRepoState clears every per-repository surface before a
// switch, so the next project's window cannot show the previous
// project's selection, draft, filters or diffs.
func (a *App) resetRepoState() {
	if a.watcher != nil {
		a.watcher.Close()
		a.watcher = nil
		a.watcherRoot = ""
	}
	if a.pendingTimer != nil {
		a.pendingTimer.Stop()
		a.pendingTimer = nil
	}
	a.pendingKind = -1
	if a.filterTimer != nil {
		a.filterTimer.Stop()
		a.filterTimer = nil
	}
	a.filterGen++
	a.repo = nil
	a.opened.Set(false)
	a.recordedRoot = ""
	a.rawCommits = nil
	a.stashRows = nil
	a.commits.Set(nil)
	a.tracked.Set(nil)
	a.untracked.Set(nil)
	a.treeRoots.Set(nil)
	a.outline.Set(nil)
	a.outlineOpen.Replace()
	a.commitFiles = nil
	a.badges = map[string]string{}
	a.checked = map[string]*ui.Signal[ui.CheckState]{}
	a.selected.Set("")
	a.selectedMany.Replace()
	a.selectedFile.Set("")
	a.sort.Set(ui.SortOrder{})
	a.msg.Set("")
	a.leaf.Set("")
	a.changeSelection.Set("")
	a.branchList.Set(git.BranchList{})
	a.branchQuery.Set("")
	a.opState.Set("")
	a.opDetail.Set("")
	a.opStatus.Set("")
	a.syncLabel.Set("")
	a.headShort.Set("")
	a.stashCount.Set(0)
	a.clState = git.DefaultChangelistState()
	a.clLoadedFor = ""
	a.clRows.Set(nil)
	a.shelfList.Set(nil)
	a.shelfSelected.Set("")
	a.logTotal.Set(0)
	a.logHasMore.Set(false)
	a.filterResults.Set(nil)
	a.logQuery.Set("")
	a.logRegex.Set(false)
	a.logCase.Set(false)
	a.logBranch.Set(allBranches)
	a.logAuthor.Set(allUsers)
	a.logDate.Set(allDates)
	a.clearCompare()
	a.clearWorkingDiff()
	a.wdMany.Replace()
	a.clearFileView()
	a.resetEditorTabs()
	a.treeExpanded.Replace()
	a.paneTags.Set(nil)
	a.compareOutlineRows.Set(nil)
	a.diff.Old.Reset("")
	a.diff.New.Reset("")
	a.detailLine.Set("")
	a.watchNote.Set("")
	a.errMsg.Set("")
	// No dialog from the old project survives the switch.
	for _, open := range []*ui.Signal[bool]{
		a.branchesOpen, a.newBranchOpen, a.renameOpen, a.deleteOpen,
		a.pushOpen, a.forceOpen, a.updateOpen, a.stashOpen,
		a.unstashOpen, a.dropStashOpen, a.clearStashOpen,
		a.checkoutOpen, a.tagOpen, a.resetOpen, a.amendOpen,
		a.parentOpen, a.rebaseOpen, a.conflictsOpen, a.mergeOpen,
		a.mergeApplyOpen, a.acceptOpen, a.remoteOpen,
		a.deleteRemoteOpen, a.rollbackOpen, a.discardHunkOpen,
		a.discardLinesOpen,
		a.clNewOpen, a.clRenameOpen, a.clDeleteOpen, a.shelveOpen,
		a.unshelveOpen, a.deleteShelfOpen, a.shelfRenameOpen,
		a.restoreOpen, a.openOpen, a.initOpen, a.opsOpen,
		a.smartOpen, a.smartForceOpen, a.commitOptsOpen, a.commitOpen,
		a.subOpen, a.subAddOpen, a.subRemoveOpen,
		a.wtOpen, a.wtAddOpen, a.wtRemoveOpen, a.wtLockOpen,
		a.lfsOpen, a.bisectOpen, a.reflogOpen,
		a.patchCreateOpen, a.patchApplyOpen,
		a.ignoreOpen, a.ignoredOpen, a.tagsOpen, a.tagDeleteOpen,
		a.pullOpen, a.fetchOpen, a.pruneOpen, a.pushRejectedOpen,
		a.gotoOpen, a.squashOpen,
		a.pushUpToOpen, a.repoRevOpen, a.undoOpen, a.histOpen,
		a.crlfFixOpen, a.revertOpen, a.branchGaps().mergedOpen,
	} {
		open.Set(false)
	}
	a.clearAdvancedState()
	a.pushCommitted = ""
	a.afterCommitLanded()
	a.notifyMenu()
}

// switchRepo opens path as the current project. A busy operation
// or clone refuses: switching mid-write would strand its
// completion on the wrong repository.
func (a *App) switchRepo(path string) {
	if a.busy.Peek() || a.cloneBusy.Peek() {
		a.errMsg.Set("Wait for the running operation to finish before switching projects.")
		return
	}
	if a.repo != nil {
		a.storeRepoLayout(a.repo.Root)
		// Already stored: load's rememberRepoLayout must not
		// store the just-reset frame over it.
		a.d5s().lastRepoRoot = ""
	}
	a.resetRepoState()
	a.resetLogScroll()
	a.dir = path
	a.project.Set(projectName(path))
	a.rootPath.Set(path)
	a.load()
	if !a.opened.Peek() {
		// Not a repository (or git failed): back on the welcome
		// screen with the error, and the init offer when the
		// folder itself exists.
		a.offerInit(path)
	}
	a.notifyMenu()
}

// offerInit asks Create Git Repository when path is an existing
// directory that is not a repository — IntelliJ's prompt on
// opening a plain folder. A missing path gets no offer; the
// banner already says what happened.
func (a *App) offerInit(path string) {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		a.initPath = path
		a.initOpen.Set(true)
	}
}

// confirmInit creates the repository and opens it.
func (a *App) confirmInit() {
	path := a.initPath
	a.initOpen.Set(false)
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	if _, err := git.Init(ctx, path); err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.switchRepo(path)
}

// openProjectPath is the Open… dialog's confirm and a recent
// entry's click: validate, then switch (which offers init for a
// plain folder).
func (a *App) openProjectPath(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	a.openOpen.Set(false)
	if info, err := os.Stat(path); err != nil {
		a.errMsg.Set(fmt.Sprintf("Cannot open %s: %v", path, err))
		return
	} else if !info.IsDir() {
		a.errMsg.Set(fmt.Sprintf("Cannot open %s: not a directory", path))
		return
	}
	a.switchRepo(path)
}

func (a *App) openOpenDialog() {
	if a.repo != nil {
		a.openPath.Set(filepath.Dir(a.repo.Root))
	}
	a.openOpen.Set(true)
}

// openCloneDialog seeds the Clone… dialog: parent directory is
// the current project's parent, else the home directory.
func (a *App) openCloneDialog() {
	if a.cloneDir.Peek() == "" {
		dir, _ := os.UserHomeDir()
		if a.repo != nil {
			dir = filepath.Dir(a.repo.Root)
		}
		a.cloneDir.Set(dir)
	}
	a.cloneProgress.Set("")
	a.cloneOpen.Set(true)
}

// cloneOptions reads the dialog into engine options.
func (a *App) cloneOptions() (git.CloneOptions, error) {
	depth := 0
	if a.cloneShallow.Peek() {
		n, err := strconv.Atoi(strings.TrimSpace(a.cloneDepth.Peek()))
		if err != nil || n < 1 {
			return git.CloneOptions{},
				fmt.Errorf("shallow depth must be a positive number")
		}
		depth = n
	}
	return git.CloneOptions{
		URL:       strings.TrimSpace(a.cloneURL.Peek()),
		Directory: strings.TrimSpace(a.cloneDir.Peek()),
		Name:      strings.TrimSpace(a.cloneName.Peek()),
		Branch:    strings.TrimSpace(a.cloneBranch.Peek()),
		Depth:     depth,
	}, nil
}

// cloneValid is the Clone button's enablement, mirroring the
// engine's own validation so the button never promises what
// Clone will refuse.
func (a *App) cloneValid() bool {
	if a.cloneBusy.Peek() {
		return false
	}
	opts, err := a.cloneOptions()
	if err != nil || opts.Directory == "" {
		return false
	}
	if git.ValidateCloneURL(opts.URL) != nil {
		return false
	}
	name := opts.Name
	if name == "" {
		name = git.CloneNameFromURL(opts.URL)
	}
	return name != "" && name == filepath.Base(name)
}

// confirmClone runs the clone off the UI thread with progress in
// the dialog and a Cancel button; success closes the dialog and
// opens the clone, failure keeps the dialog open with git's
// error verbatim (credential failures included — the prompt
// policy is GIT_TERMINAL_PROMPT=0, helpers still run).
func (a *App) confirmClone() {
	if !a.cloneValid() {
		return
	}
	opts, _ := a.cloneOptions()
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	a.cloneCancel = cancel
	a.cloneBusy.Set(true)
	a.cloneProgress.Set("Cloning " + opts.URL + "…")
	a.notifyMenu()
	finish := func(dest string, err error) {
		a.cloneBusy.Set(false)
		a.cloneCancel = nil
		a.notifyMenu()
		if err != nil {
			a.cloneProgress.Set(err.Error())
			return
		}
		a.cloneOpen.Set(false)
		a.cloneProgress.Set("")
		a.switchRepo(dest)
	}
	run := func() {
		defer cancel()
		last := ""
		dest, err := git.Clone(ctx, opts, func(line string) {
			if line == last {
				return
			}
			last = line
			if a.post != nil {
				a.post(func() { a.cloneProgress.Set(line) })
			} else {
				a.cloneProgress.Set(line)
			}
		})
		if a.post != nil {
			a.post(func() { finish(dest, err) })
		} else {
			finish(dest, err)
		}
	}
	if a.post != nil {
		go run()
	} else {
		run()
	}
}

// cancelClone stops a running clone; the engine removes the
// partial destination.
func (a *App) cancelClone() {
	if a.cloneCancel != nil {
		a.cloneCancel()
	}
}

// welcomePanel is the no-project screen: recents with remove
// buttons, Open… and Clone… — IntelliJ's welcome shape reduced
// to a Git client.
func (a *App) welcomePanel() {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Padding(32), s.Gap(16),
		s.Background(s.Palette.Background)).Children(func() {
		ui.Text("Headlane").Style(s.FontSize(28), s.FontWeight(s.Bold))
		ui.Text(a.lt("Every branch has its own lane.")).
			Style(s.FontSize(13), muted)
		ui.Row().Style(s.Gap(10)).Children(func() {
			ui.PrimaryButton(a.L("Open…")).Key("welcome-open").
				Label("Open repository").OnClick(a.openOpenDialog)
			ui.Button(a.L("Clone…")).Key("welcome-clone").
				Label("Clone repository").OnClick(a.openCloneDialog)
			ui.Button(a.L("Settings…")).Key("welcome-settings").
				Label("Settings").OnClick(a.openSettings)
		})
		ui.Text(a.L("Recent Projects")).Style(s.FontSize(13), s.FontWeight(s.Bold))
		ui.Show(func() bool { return len(a.recents.Get()) == 0 }, func() {
			ui.Text(a.lt("No recent projects yet. Open or clone a repository to begin.")).
				Style(s.FontSize(12), muted)
		})
		ui.List(a.recents, func(r config.RecentProject) string { return r.Path },
			func(r config.RecentProject, row ui.ListRow) {
				missing := recentMissing(r)
				ui.Row().Style(s.Height(36), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					label := r.Name
					if missing {
						label += "  (missing)"
					}
					ui.Button(label).Key("recent-" + r.Path).
						Label("Open recent project " + r.Name).
						Disabled(missing).
						OnClick(func() { a.openProjectPath(r.Path) })
					ui.Text(r.Path).Style(s.FontSize(11), muted, oneLine, s.Grow(1))
					ui.Button("✕").Key("recent-remove-" + r.Path).
						Label("Remove " + r.Name + " from recent projects").
						OnClick(func() { a.removeRecent(r.Path) })
				})
			}).RowHeight(36).Label("Recent projects").
			Style(s.Width(720), s.Height(440))
	})
}

// projectMenu is the top-bar project button's popover: Open…,
// Clone…, recents, Settings — the same entries as File menu.
func (a *App) projectMenu(m *ui.Menu) {
	m.Item("Open…").ID("project-open").
		OnClick(a.openOpenDialog)
	m.Item("Clone Repository…").ID("project-clone").
		OnClick(a.openCloneDialog)
	recents := a.recents.Peek()
	if len(recents) > 0 {
		m.Separator()
		m.Item("Recent Projects").ID("project-recent-hdr").Disabled(true)
		for _, r := range recents {
			r := r
			m.Item(r.Name).ID("project-recent-" + r.Path).
				Disabled(recentMissing(r)).
				OnClick(func() { a.openProjectPath(r.Path) })
		}
	}
	m.Separator()
	m.Item("Settings…").ID("project-settings").OnClick(a.openSettings)
}

// repoPathPlaceholder is the Open dialog's example path in the
// host OS's separator style (a Windows user should not be shown
// a POSIX path as the example to type).
func repoPathPlaceholder() string {
	if runtime.GOOS == "windows" {
		return `C:\path\to\repository`
	}
	return "/path/to/repository"
}

// projectDialogs hosts Open…, Create Git Repository and Clone….
func (a *App) projectDialogs() {
	ui.Dialog(a.openOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(a.L("Open Repository")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Directory:")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.openPath).Placeholder(repoPathPlaceholder()).
				OnSubmit(func() { a.openProjectPath(a.openPath.Peek()) }).
				Label("Repository directory").Style(s.Grow(1))
			ui.Button(a.L("Browse…")).Key("open-browse").
				Label("Browse for repository directory").
				OnClick(func() { a.browseInto("Open Repository", a.openPath) })
		})
		ui.Text("A directory inside a repository opens its root. "+
			"A plain folder offers to create a Git repository there.").
			Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("open-cancel").
				OnClick(func() { a.openOpen.Set(false) })
			ui.PrimaryButton(a.L("Open")).Key("open-confirm").
				Disabled(func() bool {
					return strings.TrimSpace(a.openPath.Get()) == ""
				}).
				OnClick(func() { a.openProjectPath(a.openPath.Peek()) })
		})
	})

	ui.AlertDialog(a.initOpen,
		func() string { return "Create Git Repository?" },
		func() string {
			return a.initPath + " is not a Git repository. " +
				"Create one there and open it? Nothing is committed; " +
				"existing files become unversioned."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Create Repository", OnClick: a.confirmInit})

	ui.Dialog(a.cloneOpen, func(panel ui.Element) {
		panel.Style(s.Width(600))
		ui.Text(a.lt("Clone Repository")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("URL:").Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.cloneURL).
				Placeholder("https://github.com/you/repo.git").
				Label("Clone URL").Style(s.Grow(1))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Directory:")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.cloneDir).Label("Clone parent directory").
				Style(s.Grow(1))
			ui.Button(a.L("Browse…")).Key("clone-browse").
				Label("Browse for clone directory").
				Disabled(func() bool { return a.cloneBusy.Get() }).
				OnClick(func() { a.browseInto("Clone Into", a.cloneDir) })
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Name:")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.cloneName).Placeholder("derived from URL").
				Label("Clone directory name").Style(s.Width(220))
			ui.Text(a.lt("Branch:")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.cloneBranch).Placeholder("remote HEAD").
				Label("Branch to check out").Style(s.Width(160))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Checkbox(a.cloneShallow, a.L("Shallow clone")).
				Label("Shallow clone")
			ui.Text(a.lt("Depth:")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.cloneDepth).Label("Shallow clone depth").
				Style(s.Width(60))
		})
		ui.Text(func() string {
			if opts, err := a.cloneOptions(); err == nil &&
				opts.Directory != "" && opts.URL != "" {
				return "Clones into " + opts.Dest()
			}
			return "Credentials come from your git credential helper " +
				"or SSH keys; failures show git's error as-is."
		}).Style(s.FontSize(11), muted, oneLine)
		ui.Show(func() bool { return a.cloneProgress.Get() != "" }, func() {
			ui.Text(a.cloneProgress).Style(s.FontSize(11),
				s.TextColor(s.Palette.Accent))
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Show(a.cloneBusy.Get, func() {
				ui.Button(a.L("Cancel Clone")).Key("clone-cancel-op").
					Label("Cancel clone").OnClick(a.cancelClone)
			})
			ui.Button(a.L("Cancel")).Key("clone-cancel").
				Disabled(func() bool { return a.cloneBusy.Get() }).
				OnClick(func() { a.cloneOpen.Set(false) })
			ui.PrimaryButton(a.L("Clone")).Key("clone-confirm").
				Disabled(func() bool { return !a.cloneValid() }).
				OnClick(a.confirmClone)
		})
	})
}
