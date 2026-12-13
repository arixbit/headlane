package mainpage

import (
	"context"
	"fmt"
	"time"

	"github.com/arixbit/headlane/internal/watch"
)

// File-watcher auto-refresh, IntelliJ VFS shape: external edits and
// terminal git commands refresh the window without the user asking.
// A working-tree change reloads status only (Changes, tree badges);
// a .git change (HEAD, index, refs, operation state) reloads
// everything. Refresh preserves selection, multi-selection, the
// commit-message draft and paged Log depth — load() already keeps
// all of those; checked state is read back from the index, the
// truth a checkbox shows.
//
// While a write operation runs or a dialog is open, refreshes queue
// instead of landing mid-state (a merge editor or rebase dialog
// must not have its ground moved); the queued refresh runs when
// the blocker clears. Our own operations echo through the watcher
// too — coalesced into at most one extra refresh after the
// operation's own reload, never a loop: a refresh writes nothing.
//
// Watcher failure (no .git, OS watch limit) is a status-bar note
// and manual ↻, never a crash or a silent stale window.

func (a *App) startWatcher() {
	if a.post == nil || a.repo == nil {
		return // headless: tests drive queueRefresh directly
	}
	if a.watcher != nil && a.watcherRoot == a.repo.Root {
		return
	}
	if a.watcher != nil {
		a.watcher.Close()
		a.watcher = nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	ignored, err := a.repo.IgnoredDirs(ctx)
	cancel()
	if err != nil {
		ignored = nil // watching ignored trees is wasteful, not wrong
	}
	w, err := watch.Start(a.repo.Root, ignored,
		func(kind watch.Kind) {
			a.post(func() { a.queueRefresh(kind) })
		},
		func(err error) {
			a.post(func() {
				a.watchNote.Set("Auto-refresh degraded: " + err.Error())
			})
		})
	if err != nil {
		a.watchNote.Set("Auto-refresh off: " + err.Error() + " (use ↻)")
		return
	}
	a.watcher = w
	a.watcherRoot = a.repo.Root
	if w.Truncated() {
		a.watchNote.Set(fmt.Sprintf(
			"Auto-refresh: watching %d dirs (cap reached; deep changes may need ↻)",
			w.WatchedDirs()))
	} else {
		a.watchNote.Set("")
	}
}

// refreshBlocked reports whether an auto-refresh must queue: a
// write operation in flight, or any dialog/popover whose state a
// reload would disturb.
func (a *App) refreshBlocked() bool {
	return a.busy.Peek() ||
		a.branchesOpen.Peek() || a.newBranchOpen.Peek() ||
		a.renameOpen.Peek() || a.deleteOpen.Peek() ||
		a.pushOpen.Peek() || a.forceOpen.Peek() || a.updateOpen.Peek() ||
		a.stashOpen.Peek() || a.unstashOpen.Peek() ||
		a.dropStashOpen.Peek() || a.clearStashOpen.Peek() ||
		a.checkoutOpen.Peek() || a.tagOpen.Peek() || a.resetOpen.Peek() ||
		a.amendOpen.Peek() || a.parentOpen.Peek() ||
		a.rebaseOpen.Peek() ||
		a.conflictsOpen.Peek() || a.mergeOpen.Peek() ||
		a.mergeApplyOpen.Peek() || a.acceptOpen.Peek() ||
		a.settingsOpen.Peek() || a.remoteOpen.Peek() ||
		a.deleteRemoteOpen.Peek() ||
		a.rollbackOpen.Peek() || a.discardHunkOpen.Peek() ||
		a.discardLinesOpen.Peek() || a.shelfRenameOpen.Peek() ||
		a.restoreOpen.Peek() ||
		a.openOpen.Peek() || a.initOpen.Peek() || a.cloneOpen.Peek() ||
		a.shortcutsOpen.Peek() || a.opsOpen.Peek() || a.aboutOpen.Peek() ||
		a.smartOpen.Peek() || a.smartForceOpen.Peek() ||
		a.commitOptsOpen.Peek() || a.commitOpen.Peek() ||
		a.clNewOpen.Peek() || a.clRenameOpen.Peek() ||
		a.clDeleteOpen.Peek() || a.shelveOpen.Peek() ||
		a.unshelveOpen.Peek() || a.deleteShelfOpen.Peek() ||
		a.subOpen.Peek() || a.subAddOpen.Peek() ||
		a.subRemoveOpen.Peek() ||
		a.wtOpen.Peek() || a.wtAddOpen.Peek() ||
		a.wtRemoveOpen.Peek() || a.wtLockOpen.Peek() ||
		a.lfsOpen.Peek() || a.bisectOpen.Peek() ||
		a.reflogOpen.Peek() ||
		a.patchCreateOpen.Peek() || a.patchApplyOpen.Peek() ||
		a.pushUpToOpen.Peek() || a.repoRevOpen.Peek() ||
		a.undoOpen.Peek() || a.histOpen.Peek() ||
		a.crlfFixOpen.Peek() || a.revertOpen.Peek() ||
		a.branchGaps().mergedOpen.Peek() ||
		a.tpOpen.Peek() || a.fcOpen.Peek() || a.fcCopyOpen.Peek() ||
		a.exOpen.Peek() || a.lhOpen.Peek() || a.lhRestoreOpen.Peek()
}

// queueRefresh is the watcher callback on the UI thread.
func (a *App) queueRefresh(kind watch.Kind) {
	if a.refreshBlocked() {
		if int(kind) > a.pendingKind {
			a.pendingKind = int(kind) // Git (full) wins over Worktree
		}
		if a.pendingTimer == nil && a.post != nil {
			// Headless (no UI thread to post to) the caller drives
			// checkPendingRefresh itself; a timer goroutine touching
			// signals would race the test.
			a.pendingTimer = time.AfterFunc(600*time.Millisecond, func() {
				a.post(a.checkPendingRefresh)
			})
		}
		return
	}
	a.doRefresh(kind)
}

func (a *App) checkPendingRefresh() {
	a.pendingTimer = nil
	if a.pendingKind < 0 {
		return
	}
	if a.refreshBlocked() {
		a.queueRefresh(watch.Kind(a.pendingKind))
		return
	}
	kind := watch.Kind(a.pendingKind)
	a.pendingKind = -1
	a.doRefresh(kind)
}

func (a *App) doRefresh(kind watch.Kind) {
	if a.repo == nil {
		return
	}
	a.repo.InvalidateStatusCache()
	if kind == watch.Git {
		// An auto-refresh must not clear an operation error the
		// user has not seen yet — our own failed operation echoes
		// through the watcher, and its banner is the whole point.
		// A load failure of its own still replaces it.
		prevErr := a.errMsg.Peek()
		a.load()
		if prevErr != "" && a.errMsg.Peek() == "" {
			a.errMsg.Set(prevErr)
		}
		return
	}
	a.refreshStatus()
	// Local History: record externally changed tracked files,
	// bounded (lastgaps.go). Snapshots live under .git/headlane,
	// which the watcher ignores, so this cannot loop.
	a.snapshotExternalChanges()
	if a.compareKind != "" {
		a.refreshCompare()
	}
}
