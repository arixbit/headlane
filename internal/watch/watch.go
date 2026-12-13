// Package watch reports working-tree and .git changes so the UI can
// refresh itself when an external editor or terminal modifies the
// repository, the way IntelliJ's VFS does. It is deliberately small:
// fsnotify watches on directories only, no polling, no OS-specific code.
//
// What is watched:
//
//   - The working tree, recursively, except: any directory named ".git"
//     (handled separately, including nested repositories), directories
//     in the ignoredDirs list passed to Start (relative slash paths
//     such as "node_modules" or "build/out", subtrees skipped whole),
//     and symlinked directories (never followed).
//   - The git directory: its top level (HEAD, index, config,
//     MERGE_HEAD, packed-refs, FETCH_HEAD, ...), refs/ recursively,
//     and logs/refs/ recursively when present. For a linked worktree
//     or submodule (.git file with a "gitdir:" line) the real git dir
//     is resolved, and a "commondir" file, when present, is watched
//     the same way, so shared refs and packed-refs are covered.
//     Noisy git internals that cannot change UI state are ignored:
//     objects/, hooks/, worktrees/, modules/, fsmonitor--daemon/,
//     gc.log, the *_MSG message files, description, logs/HEAD (the
//     reflogs under logs/refs/ are watched; HEAD reflog churn always
//     accompanies a HEAD/ref change that is already reported), and
//     every *.lock file, so lock churn during Headlane's own git
//     operations never fires an event. The index itself is not
//     ignored: an index change is a Git event (staging state).
//
// Events are debounced: a burst collapses into one callback after
// 250ms of quiet, but no later than 1s after the first event of the
// burst, so a long checkout still refreshes periodically. If any
// event in a burst is a Git event the callback kind is Git (a full
// refresh covers a working-tree refresh). Pure Chmod (attribute-only)
// events are dropped; editors always produce a Write as well.
//
// At most 4096 directories are watched (git directories first, then
// the working tree breadth-first, so shallow directories everywhere
// win over one deep subtree). Beyond that, or if a directory cannot
// be watched for another reason, Truncated reports true and the
// unwatched remainder simply produces no events; the UI should say
// so and offer manual refresh. Truncated is a latch: restart the
// watcher to re-scan.
//
// ignoredDirs is a snapshot taken at Start. A directory created later
// whose path matches an ignored entry is not watched inside, and
// neither is a later-created directory whose name matches a
// single-component ignored entry (e.g. a fresh node_modules inside a
// package): without re-querying git there is no way to know it is
// ignored, and descending into it could exhaust the watch cap. The
// creation of such a directory itself still fires one Worktree
// event, so the UI refreshes and can restart the watcher with a
// fresh ignored list if it wants exact coverage. Directories created
// or moved into the tree are watched recursively; deleted or renamed
// directories are unwatched without error spam.
//
// Callbacks: onEvent runs on its own goroutine, never concurrently
// with itself. Delivery has a single pending slot (latest kind wins,
// Git dominates), so a slow callback cannot stall the watcher or
// build an unbounded queue; bursts during a callback collapse into
// at most one further callback. onError runs on the watcher
// goroutine with identical repeats within 5s suppressed; a watcher
// error also schedules a Git event, because events may have been
// missed and only a full refresh is safe. Both callbacks should be
// non-blocking (hand off to the UI thread) and must not call Close.
// Callbacks may fire before Start returns (initial scan errors are
// reported through onError), so they must not rely on the returned
// *Watcher.
package watch

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Kind says what changed. Git means .git state (HEAD, index, refs,
// config, operation state): refresh everything. Worktree means files
// in the working tree: refresh status and the project tree.
type Kind int

const (
	Worktree Kind = iota
	Git
)

const (
	// debounceQuiet is the quiet period after the last event of a
	// burst before the callback fires.
	debounceQuiet = 250 * time.Millisecond
	// debounceMax caps how long a continuous burst can delay the
	// callback, measured from the first event of the burst.
	debounceMax = time.Second
	// errorDedupeWindow suppresses identical onError repeats.
	errorDedupeWindow = 5 * time.Second
)

// maxWatchedDirs caps the number of watched directories. It is a var
// so tests can lower it; production code must not change it.
var maxWatchedDirs = 4096

var errCap = errors.New("watch: directory cap reached")

// gitIgnoreTop names top-level git-dir entries whose changes cannot
// affect UI state. Subdirectories in this set are not watched at all;
// files are filtered by name.
var gitIgnoreTop = map[string]bool{
	"objects":           true, // huge; object writes accompany ref/index changes
	"hooks":             true,
	"worktrees":         true, // per-worktree admin; the worktree's own git dir is watched
	"modules":           true, // submodule git dirs; the submodule working tree is watched
	"fsmonitor--daemon": true, // cookie churn when git fsmonitor runs
	"gc.log":            true,
	"COMMIT_EDITMSG":    true,
	"MERGE_MSG":         true,
	"SQUASH_MSG":        true,
	"TAG_EDITMSG":       true,
	"description":       true,
	"headlane":          true, // changelists/shelves: our own writes, UI already knows
}

// Watcher watches one repository. Create it with Start, stop it with
// Close. WatchedDirs and Truncated are safe to call from any
// goroutine.
type Watcher struct {
	root      string
	gitDir    string
	commonDir string // "" when there is no separate common dir
	ignored   map[string]bool
	// ignoredBase holds single-component ignored entries, matched by
	// name for directories created after Start (see package doc).
	ignoredBase map[string]bool

	fw      *fsnotify.Watcher
	onEvent func(Kind)
	onError func(error)

	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup

	mu        sync.Mutex
	watched   map[string]bool
	truncated bool
	closed    bool
	// Delivery slot: at most one pending callback, Git dominates.
	slotKind Kind
	hasSlot  bool
	signal   chan struct{}

	// pendingErrs are initial-scan errors, delivered by the loop
	// goroutine once it starts.
	pendingErrs []error
	// Error dedupe state, touched only by the loop goroutine.
	lastErr   string
	lastErrAt time.Time
}

// Start begins watching the repository at root. ignoredDirs are
// relative slash paths from the repository root (as git reports
// ignored directories, e.g. "node_modules", "build/out"); those
// subtrees are not watched. Either callback may be nil.
//
// Start returns an error when root has no usable .git (missing,
// malformed gitdir file, or missing git dir): the caller should fall
// back to manual refresh and tell the user. Individual unreadable or
// unwatched subdirectories do not fail Start; they are reported
// through onError and reflected in Truncated.
func Start(root string, ignoredDirs []string, onEvent func(Kind), onError func(error)) (*Watcher, error) {
	if root == "" {
		return nil, errors.New("watch: empty root")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("watch: %w", err)
	}
	root = filepath.Clean(abs)
	if info, err := os.Stat(root); err != nil {
		return nil, fmt.Errorf("watch: %w", err)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("watch: %s is not a directory", root)
	}

	gitDir, err := discoverGitDir(root)
	if err != nil {
		return nil, err
	}

	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("watch: %w", err)
	}

	w := &Watcher{
		root:        root,
		gitDir:      gitDir,
		ignored:     make(map[string]bool),
		ignoredBase: make(map[string]bool),
		fw:          fw,
		onEvent:     onEvent,
		onError:     onError,
		done:        make(chan struct{}),
		watched:     make(map[string]bool),
		signal:      make(chan struct{}, 1),
	}
	for _, d := range ignoredDirs {
		if s, ok := normalizeIgnored(d); ok {
			w.ignored[s] = true
			if !strings.Contains(s, "/") {
				w.ignoredBase[s] = true
			}
		}
	}
	w.commonDir = discoverCommonDir(gitDir, func(err error) {
		w.pendingErrs = append(w.pendingErrs, err)
	})

	collect := func(err error) { w.pendingErrs = append(w.pendingErrs, err) }

	// Git top level(s) and the root first, so the cap can never
	// starve them; refs next; the working tree last.
	required := []string{gitDir}
	if w.commonDir != "" {
		required = append(required, w.commonDir)
	}
	required = append(required, root)
	for _, dir := range required {
		if err := w.addWatch(dir); err != nil && !errors.Is(err, errCap) {
			fw.Close()
			return nil, fmt.Errorf("watch %s: %w", dir, err)
		} else if errors.Is(err, errCap) {
			w.setTruncated()
		}
	}
	for _, g := range w.gitRoots() {
		w.addGitSubtrees(g, collect)
	}
	w.addTreeBFS(root, w.includeWorktreeDir, collect)

	w.wg.Add(2)
	go w.loop()
	go w.deliverLoop()
	return w, nil
}

// Close stops the watcher. It is idempotent. No new callback starts
// once Close has begun, and Close waits for any in-flight callback
// to return, so no callback runs after Close returns. Close must
// not be called from inside onEvent or onError.
func (w *Watcher) Close() error {
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
		close(w.done)
		w.closeErr = w.fw.Close()
		w.wg.Wait()
	})
	return w.closeErr
}

// WatchedDirs reports how many directories are currently watched,
// git directories included.
func (w *Watcher) WatchedDirs() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.watched)
}

// Truncated reports whether coverage is incomplete: the directory
// cap was reached or some directory could not be watched. It is a
// latch; restart the watcher to re-scan.
func (w *Watcher) Truncated() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.truncated
}

// discoverGitDir resolves root/.git, which is either a directory or
// a file containing "gitdir: <path>" (linked worktree, submodule).
// A relative path is resolved against root.
func discoverGitDir(root string) (string, error) {
	dot := filepath.Join(root, ".git")
	info, err := os.Stat(dot)
	if err != nil {
		return "", fmt.Errorf("watch: no .git in %s: %w", root, err)
	}
	if info.IsDir() {
		return dot, nil
	}
	data, err := os.ReadFile(dot)
	if err != nil {
		return "", fmt.Errorf("watch: read %s: %w", dot, err)
	}
	line := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
	rest, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return "", fmt.Errorf("watch: %s is not a gitdir file", dot)
	}
	p := strings.TrimSpace(rest)
	if p == "" {
		return "", fmt.Errorf("watch: %s has an empty gitdir", dot)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	p = filepath.Clean(p)
	if info, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("watch: git dir %s: %w", p, err)
	} else if !info.IsDir() {
		return "", fmt.Errorf("watch: git dir %s is not a directory", p)
	}
	return p, nil
}

// discoverCommonDir reads gitDir/commondir (linked worktrees share
// refs, packed-refs and config through it). Best effort: a missing
// file is normal, a broken one is reported and ignored.
func discoverCommonDir(gitDir string, report func(error)) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return "" // absent in ordinary repositories and submodules
	}
	p := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(gitDir, p)
	}
	p = filepath.Clean(p)
	if p == gitDir {
		return ""
	}
	if info, err := os.Stat(p); err != nil || !info.IsDir() {
		report(fmt.Errorf("watch: common dir %s is unusable, shared refs not watched", p))
		return ""
	}
	return p
}

func normalizeIgnored(d string) (string, bool) {
	s := filepath.ToSlash(strings.TrimSpace(d))
	s = path.Clean(s)
	s = strings.TrimPrefix(s, "/")
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, "../") {
		return "", false
	}
	return s, true
}

func (w *Watcher) gitRoots() []string {
	if w.commonDir == "" {
		return []string{w.gitDir}
	}
	return []string{w.gitDir, w.commonDir}
}

func (w *Watcher) setTruncated() {
	w.mu.Lock()
	w.truncated = true
	w.mu.Unlock()
}

func (w *Watcher) isClosed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func (w *Watcher) isWatched(dir string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.watched[dir]
}

// addWatch watches one directory. It returns errCap when the cap is
// full; the caller decides whether that is fatal (it never is for
// subdirectories).
func (w *Watcher) addWatch(dir string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watched[dir] {
		return nil
	}
	if len(w.watched) >= maxWatchedDirs {
		return errCap
	}
	if err := w.fw.Add(dir); err != nil {
		return err
	}
	w.watched[dir] = true
	return nil
}

// addGitSubtrees watches refs/ and logs/refs/ under one git dir.
// logs/ itself is watched (top level only) so a logs/refs created
// later is discovered; direct file events in logs/ are filtered out
// in classify.
func (w *Watcher) addGitSubtrees(gitDir string, report func(error)) {
	if dir := filepath.Join(gitDir, "refs"); isDir(dir) {
		w.addTreeBFS(dir, includeAllDirs, report)
	}
	logs := filepath.Join(gitDir, "logs")
	if isDir(logs) {
		w.addSingle(logs, report)
		if dir := filepath.Join(logs, "refs"); isDir(dir) {
			w.addTreeBFS(dir, includeAllDirs, report)
		}
	}
}

func (w *Watcher) addSingle(dir string, report func(error)) {
	if err := w.addWatch(dir); err != nil {
		if errors.Is(err, errCap) {
			w.setTruncated()
		} else if !os.IsNotExist(err) {
			w.setTruncated()
			report(fmt.Errorf("watch %s: %w", dir, err))
		}
	}
}

// addTreeBFS watches start and, breadth-first, every subdirectory
// include accepts. Breadth-first means the cap, when hit, leaves
// shallow coverage across the whole tree instead of one deep corner.
// start itself is assumed includable; if it is already watched the
// walk still descends to find unwatched children.
func (w *Watcher) addTreeBFS(start string, include func(dir string) bool, report func(error)) {
	queue := []string{start}
	for len(queue) > 0 {
		if w.isClosed() {
			return
		}
		dir := queue[0]
		queue = queue[1:]
		if !w.isWatched(dir) {
			if err := w.addWatch(dir); err != nil {
				if errors.Is(err, errCap) {
					w.setTruncated()
					return
				}
				if !os.IsNotExist(err) {
					// Unwatchable (permissions, watch limit, ...):
					// coverage is incomplete, say so once.
					w.setTruncated()
					report(fmt.Errorf("watch %s: %w", dir, err))
				}
				continue // vanished or unwatched: do not descend
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				report(fmt.Errorf("watch: read %s: %w", dir, err))
			}
			continue
		}
		for _, e := range entries {
			// DirEntry.IsDir is false for a symlink to a directory,
			// so symlinked directories are never followed.
			if e.IsDir() {
				if child := filepath.Join(dir, e.Name()); include(child) {
					queue = append(queue, child)
				}
			}
		}
	}
}

func includeAllDirs(string) bool { return true }

// includeWorktreeDir is the initial-scan predicate: exact ignored
// paths only, so a pre-existing directory that merely shares a name
// with an ignored entry elsewhere is still watched.
func (w *Watcher) includeWorktreeDir(dir string) bool {
	if filepath.Base(dir) == ".git" {
		return false
	}
	rel := w.relSlash(dir)
	return rel == "" || !w.isIgnoredRel(rel)
}

// includeNewWorktreeDir additionally applies the by-name heuristic
// for directories created after Start (see package doc).
func (w *Watcher) includeNewWorktreeDir(dir string) bool {
	if w.ignoredBase[filepath.Base(dir)] {
		return false
	}
	return w.includeWorktreeDir(dir)
}

// relSlash returns dir relative to the root in slash form, or ""
// for the root itself and for paths outside the root.
func (w *Watcher) relSlash(dir string) string {
	rel, err := filepath.Rel(w.root, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// isIgnoredRel reports whether a slash relative path is an ignored
// entry or inside one.
func (w *Watcher) isIgnoredRel(rel string) bool {
	for p := rel; ; {
		if w.ignored[p] {
			return true
		}
		i := strings.LastIndex(p, "/")
		if i < 0 {
			return false
		}
		p = p[:i]
	}
}

// loop is the watcher goroutine: it owns debounce state and error
// dedupe, and never calls onEvent directly.
func (w *Watcher) loop() {
	defer w.wg.Done()
	for _, err := range w.pendingErrs {
		w.reportError(err)
	}

	var (
		timer     *time.Timer
		timerC    <-chan time.Time
		pending   Kind
		hasPend   bool
		firstPend time.Time
	)
	schedule := func(kind Kind) {
		now := time.Now()
		if !hasPend {
			hasPend, pending, firstPend = true, kind, now
			timer = time.NewTimer(debounceQuiet)
			timerC = timer.C
			return
		}
		if kind == Git {
			pending = Git
		}
		delay := debounceQuiet
		if remaining := debounceMax - now.Sub(firstPend); remaining < delay {
			delay = max(remaining, 0)
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(delay)
	}

	for {
		select {
		case <-w.done:
			if timer != nil {
				timer.Stop()
			}
			return
		case ev, ok := <-w.fw.Events:
			if !ok {
				return
			}
			w.handleEvent(ev, schedule)
		case err, ok := <-w.fw.Errors:
			if !ok {
				return
			}
			// Events may have been missed (e.g. queue overflow):
			// report, and force a full refresh.
			w.reportError(err)
			schedule(Git)
		case <-timerC:
			kind := pending
			hasPend, timer, timerC = false, nil, nil
			w.deliver(kind)
		}
	}
}

// deliver merges kind into the single delivery slot and wakes the
// delivery goroutine. It never blocks.
func (w *Watcher) deliver(kind Kind) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.hasSlot {
		if kind == Git {
			w.slotKind = Git
		}
	} else {
		w.slotKind, w.hasSlot = kind, true
	}
	w.mu.Unlock()
	select {
	case w.signal <- struct{}{}:
	default:
	}
}

// deliverLoop calls onEvent, one callback at a time, however slow
// it is; the watcher goroutine is never blocked by it.
func (w *Watcher) deliverLoop() {
	defer w.wg.Done()
	for {
		select {
		case <-w.done:
			return
		case <-w.signal:
		}
		w.mu.Lock()
		if w.closed || !w.hasSlot {
			closed := w.closed
			w.mu.Unlock()
			if closed {
				return
			}
			continue
		}
		kind := w.slotKind
		w.hasSlot = false
		w.mu.Unlock()
		if w.onEvent != nil {
			w.onEvent(kind)
		}
	}
}

func (w *Watcher) handleEvent(ev fsnotify.Event, schedule func(Kind)) {
	p := filepath.Clean(ev.Name)
	if ev.Op&fsnotify.Create != 0 {
		w.maybeWatchNewDir(p)
	}
	if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
		w.unwatchTree(p)
	}
	if kind, ok := w.classify(p, ev); ok {
		schedule(kind)
	}
}

// maybeWatchNewDir starts watching a directory that just appeared
// (created, or moved in — fsnotify reports both as Create), subject
// to the same rules as the initial scan. Files already inside it
// are covered by the Create event itself, which classify reports.
func (w *Watcher) maybeWatchNewDir(p string) {
	info, err := os.Lstat(p)
	if err != nil || !info.IsDir() {
		return // file, symlink (never followed), or already gone
	}
	for _, g := range w.gitRoots() {
		if isUnder(p, g) {
			rel := slashRel(g, p)
			switch {
			case rel == "refs" || strings.HasPrefix(rel, "refs/"),
				rel == "logs/refs" || strings.HasPrefix(rel, "logs/refs/"):
				w.addTreeBFS(p, includeAllDirs, w.reportError)
			case rel == "logs":
				w.addSingle(p, w.reportError)
				if dir := filepath.Join(p, "refs"); isDir(dir) {
					w.addTreeBFS(dir, includeAllDirs, w.reportError)
				}
			}
			// Any other git subdirectory (objects, hooks, ...) is
			// deliberately not watched.
			return
		}
	}
	if isUnder(p, w.root) && w.includeNewWorktreeDir(p) {
		w.addTreeBFS(p, w.includeNewWorktreeDir, w.reportError)
	}
}

// unwatchTree drops watches on p and everything under it. Renaming
// a directory out of the tree must not leave watches on its
// children reporting stale paths; renaming within the tree produces
// a Create for the new name, which re-watches it.
func (w *Watcher) unwatchTree(p string) {
	w.mu.Lock()
	var gone []string
	for dir := range w.watched {
		if dir == p || isUnder(dir, p) {
			gone = append(gone, dir)
			delete(w.watched, dir)
		}
	}
	w.mu.Unlock()
	for _, dir := range gone {
		// Best effort: fsnotify may already have dropped the watch
		// when the directory was deleted.
		_ = w.fw.Remove(dir)
	}
}

// classify maps an event to a Kind, or drops it as noise.
func (w *Watcher) classify(p string, ev fsnotify.Event) (Kind, bool) {
	if ev.Op == fsnotify.Chmod {
		// Attribute-only change. This also absorbs the parent-dir
		// attribute event produced when a file is created inside an
		// ignored or unwatched subdirectory.
		return 0, false
	}
	if p == filepath.Join(w.root, ".git") {
		return Git, true // .git itself appeared, vanished or moved
	}
	for _, g := range w.gitRoots() {
		if p == g || isUnder(p, g) {
			if gitNoise(slashRel(g, p)) {
				return 0, false
			}
			return Git, true
		}
	}
	if p == w.root || isUnder(p, w.root) {
		if ev.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 &&
			w.throughSymlink(p) {
			// A write inside a symlinked directory's target can
			// surface on macOS (kqueue) as a Write on the link
			// itself or a path through it. Symlinked dirs are
			// never followed and git sees only the link, so
			// target churn is not a worktree change. Create /
			// Remove / Rename of the link itself still counts.
			return 0, false
		}
		return Worktree, true
	}
	return 0, false
}

// throughSymlink reports whether any component of p below the
// root is a symlink (the final component included).
func (w *Watcher) throughSymlink(p string) bool {
	rel, err := filepath.Rel(w.root, p)
	if err != nil || rel == "." {
		return false
	}
	cur := w.root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		if info, err := os.Lstat(cur); err == nil &&
			info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// gitNoise reports whether a slash path relative to a git dir is
// churn that cannot change UI state.
func gitNoise(rel string) bool {
	if rel == "" || rel == "." {
		return false // the git dir itself changed
	}
	if strings.HasPrefix(path.Base(rel), "headlane-index-") {
		return true // temp index of a changelist-scoped commit
	}
	if strings.HasSuffix(path.Base(rel), ".lock") {
		return true // index.lock, config.lock, refs/.../*.lock, ...
	}
	first, _, _ := strings.Cut(rel, "/")
	if gitIgnoreTop[first] {
		return true
	}
	// Only logs/refs/** counts; logs/HEAD and friends always
	// accompany a HEAD or ref change that is already reported.
	if first == "logs" && rel != "logs" && rel != "logs/refs" &&
		!strings.HasPrefix(rel, "logs/refs/") {
		return true
	}
	return false
}

// reportError delivers err to onError, suppressing identical
// repeats within errorDedupeWindow. Loop goroutine only.
func (w *Watcher) reportError(err error) {
	if err == nil || w.onError == nil || w.isClosed() {
		return
	}
	now := time.Now()
	if err.Error() == w.lastErr && now.Sub(w.lastErrAt) < errorDedupeWindow {
		return
	}
	w.lastErr, w.lastErrAt = err.Error(), now
	w.onError(err)
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// isUnder reports whether p is strictly inside dir.
func isUnder(p, dir string) bool {
	if !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	return strings.HasPrefix(p, dir)
}

// slashRel returns p relative to base in slash form ("." for base
// itself). Callers guarantee p is base or under it.
func slashRel(base, p string) string {
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}
