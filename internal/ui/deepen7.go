package mainpage

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Batch 7: Log scroll pagination, multi-window, merge scroll sync.
//
// Log paging: MyGo beta.11 Table.Rows is a virtual List; binding a
// ScrollState to it via TrackScroll makes Y/MaxY reactive, so a
// Watch can load the next page as the user nears the bottom —
// IntelliJ's progressive Log loading. The explicit Load more
// button stays as fallback (keyboard-only users, and the honest
// control if scroll tracking misbehaves on a platform). The
// ScrollState itself restores position when the table remounts,
// and load() already reloads at paged depth, so selection and
// scroll survive watcher refreshes.

// logScrollThreshold is how close to the bottom (DIPs) triggers
// the next page: roughly a screenful of rows at default density,
// so the page lands before the user reaches the end.
const logScrollThreshold = 800

// nearLogBottom is the pure predicate behind scroll paging,
// split out for tests. maxY==0 means not laid out yet (or
// everything fits, in which case hasMore paging via the button
// still works and auto-load would spin).
func nearLogBottom(y, maxY float32) bool {
	if maxY <= 0 {
		return false
	}
	return maxY-y <= logScrollThreshold
}

// watchLogScroll registers the scroll-paging Watch. Called once
// from View beside the other watches. The compute reads scroll
// position, hasMore, busy and filter state; apply loads one page.
// loadMoreLog is synchronous and guards itself (busy/hasMore), and
// after it lands MaxY grows, so the Watch re-evaluates against
// the new bottom instead of looping.
func (a *App) watchLogScroll() {
	ui.Watch(func() bool {
		if a.logScroll == nil {
			return false
		}
		return a.logHasMore.Get() && !a.busy.Get() &&
			!a.logFilterActive() &&
			nearLogBottom(a.logScroll.Y(), a.logScroll.MaxY())
	}, func(near, _ bool) {
		if near {
			a.loadMoreLog()
		}
	})
}

// resetLogScroll returns the Log to the top. Called on project
// switch: a new repository starts at HEAD, not wherever the
// previous one was scrolled to. ScrollState.ScrollTo before the
// table remounts is remembered and applied at layout.
func (a *App) resetLogScroll() {
	if a.logScroll != nil {
		a.logScroll.ScrollTo(0, 0)
	}
}

// openNewWindow asks main for another window (File > New Window,
// CmdOrCtrl+Shift+N). The new window gets its own App on the
// welcome screen, so a second repository opens with fully
// isolated state; the native menu bar follows the focused
// window (main wires OnFocus + OnMenuChanged routing). Two
// windows on the SAME repository are possible via Open Recent:
// git's own index/ref locks serialise writes and each window's
// watcher refreshes it after the other's operations, but
// settings.json is last-writer-wins between windows. Nil
// callback (headless) is a no-op with a note, never a panic.
func (a *App) openNewWindow() {
	if a.OnNewWindow == nil {
		a.errMsg.Set(a.L("New Window is unavailable in this context."))
		return
	}
	a.OnNewWindow()
}

// --- merge free-scroll sync -------------------------------------
//
// editor.State has no scroll-change callback, but ScrollY() is a
// readable DIP offset and SetScrollY's own doc says "as editors
// side by side scroll together". So while the merge editor is
// open, a 50ms poller (auto-fetch ticker pattern: goroutine +
// post onto the UI thread, headless = no goroutine) reads all
// three offsets on the UI thread; the pane that moved from the
// last synced baseline leads and the other two follow to the
// same offset, then the baseline resets for all three so
// followers are never mistaken for leaders. Equal-offset sync
// is not line-correspondence sync — ours/theirs/center differ
// around chunks, so panes drift semantically over a long file;
// Next/Previous Conflict remains the precise, chunk-anchored
// navigation. That limit is stated, not hidden.

const mergeSyncInterval = 50 * time.Millisecond

func (a *App) mergePanes() [3]*editor.State {
	return [3]*editor.State{a.mergeLeft, a.mergeCenter, a.mergeRight}
}

// syncMergeScroll is one poll tick, on the UI thread. Directly
// unit-testable headless like autoFetchTick.
func (a *App) syncMergeScroll() {
	if !a.mergeOpen.Peek() {
		return
	}
	panes := a.mergePanes()
	leader, leaderY := -1, 0.0
	for i, p := range panes {
		if p == nil {
			continue
		}
		if y := p.ScrollY(); math.Abs(y-a.mergeLastY[i]) > 0.5 {
			leader, leaderY = i, y
		}
	}
	if leader < 0 {
		return
	}
	for i, p := range panes {
		if p != nil && i != leader {
			p.SetScrollY(leaderY)
		}
	}
	// Re-baseline from actual offsets (SetScrollY clamps), so
	// the next tick sees only fresh user movement.
	for i, p := range panes {
		if p != nil {
			a.mergeLastY[i] = p.ScrollY()
		}
	}
}

// rebaselineMergeScroll records current offsets as synced, so
// programmatic jumps (scrollToChunk, accept chunk) are not
// read as user scrolling on the next tick.
func (a *App) rebaselineMergeScroll() {
	for i, p := range a.mergePanes() {
		if p != nil {
			a.mergeLastY[i] = p.ScrollY()
		}
	}
}

func (a *App) startMergeScrollSync() {
	a.stopMergeScrollSync()
	if a.post == nil {
		return // headless: tests drive syncMergeScroll directly
	}
	a.rebaselineMergeScroll()
	stop := make(chan struct{})
	a.mergeSyncStop = stop
	post := a.post
	go func() {
		ticker := time.NewTicker(mergeSyncInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				post(a.syncMergeScroll)
			}
		}
	}()
}

func (a *App) stopMergeScrollSync() {
	if a.mergeSyncStop != nil {
		close(a.mergeSyncStop)
		a.mergeSyncStop = nil
	}
}

// Dispose releases per-window resources on window close
// (multi-window): watcher, auto-fetch and merge-sync tickers,
// debounce timers, and the sync.Map side states keyed by this
// App. Without it a closed window's goroutines keep posting to
// a dead window. Idempotent; main wires it to OnClosed after
// SaveWindowState.
func (a *App) Dispose() {
	a.stopMergeScrollSync()
	if a.autoFetchStop != nil {
		close(a.autoFetchStop)
		a.autoFetchStop = nil
	}
	if a.watcher != nil {
		a.watcher.Close()
		a.watcher = nil
	}
	for _, t := range []*time.Timer{a.filterTimer, a.winSaveTimer} {
		if t != nil {
			t.Stop()
		}
	}
	a.filterTimer, a.winSaveTimer = nil, nil
	branchGapsStates.Delete(a)
	d6States.Delete(a)
}
