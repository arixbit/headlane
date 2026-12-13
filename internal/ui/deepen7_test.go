package mainpage

import (
	"strings"
	"testing"
)

func TestNearLogBottom(t *testing.T) {
	cases := []struct {
		y, maxY float32
		want    bool
	}{
		{0, 0, false},     // not laid out / fits viewport
		{0, 10000, false}, // top of a long log
		{9000, 10000, false},
		{9200, 10000, true}, // within threshold
		{10000, 10000, true},
		{0, 500, true}, // short log, near bottom already
	}
	for _, c := range cases {
		if got := nearLogBottom(c.y, c.maxY); got != c.want {
			t.Errorf("nearLogBottom(%v,%v)=%v want %v", c.y, c.maxY, got, c.want)
		}
	}
}

func TestMergeScrollSyncTick(t *testing.T) {
	a := NewApp("")
	// Enough lines that ScrollY does not clamp to 0 headless.
	body := strings.Repeat("line\n", 500)
	a.mergeLeft.Buffer.Reset(body)
	a.mergeCenter.Buffer.Reset(body)
	a.mergeRight.Buffer.Reset(body)
	a.mergeOpen.Set(true)
	// Baseline at 0; user scrolls the center pane.
	a.rebaselineMergeScroll()
	a.mergeCenter.SetScrollY(300)
	a.syncMergeScroll()
	if got := a.mergeLeft.ScrollY(); got != 300 {
		t.Errorf("left ScrollY=%v want 300", got)
	}
	if got := a.mergeRight.ScrollY(); got != 300 {
		t.Errorf("right ScrollY=%v want 300", got)
	}
	// Followers must not be read as leaders on the next tick:
	// no movement, no change.
	a.syncMergeScroll()
	if got := a.mergeCenter.ScrollY(); got != 300 {
		t.Errorf("center ScrollY=%v want 300 after idle tick", got)
	}
	// Left leads back up.
	a.mergeLeft.SetScrollY(120)
	a.syncMergeScroll()
	if got := a.mergeCenter.ScrollY(); got != 120 {
		t.Errorf("center ScrollY=%v want 120", got)
	}
	// Closed dialog: tick is a no-op.
	a.mergeOpen.Set(false)
	a.mergeRight.SetScrollY(999)
	a.syncMergeScroll()
	if got := a.mergeCenter.ScrollY(); got != 120 {
		t.Errorf("center moved while closed: %v", got)
	}
}

func TestOpenNewWindowCallback(t *testing.T) {
	a := NewApp("")
	a.openNewWindow() // nil callback: note, no panic
	if a.errMsg.Peek() == "" {
		t.Error("nil OnNewWindow should leave a note")
	}
	called := 0
	a.OnNewWindow = func() { called++ }
	a.openNewWindow()
	if called != 1 {
		t.Errorf("OnNewWindow called %d times, want 1", called)
	}
}

func TestDisposeIdempotent(t *testing.T) {
	a := NewApp("")
	a.Dispose()
	a.Dispose() // second close must not panic (double close of chans)
	if a.watcher != nil || a.autoFetchStop != nil || a.mergeSyncStop != nil {
		t.Error("Dispose left resources behind")
	}
}
