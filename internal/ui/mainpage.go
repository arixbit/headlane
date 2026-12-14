// Package mainpage is Headlane's main window in Rebased's shape:
// top bar (project, branch widget, Update Project…/Push…), a
// tool-window rail switching one left tool window at a time
// (Project or Commit), and the main editor area where the Git
// Log is the permanent default tab and diff/source/compare/merge
// tabs replace it full-area (editor.go). Wired to internal/git
// against a real local repository.
//
// It opens a repository and shows its real Log, branch state,
// working-tree changes, project files, and the selected commit's
// files and diff. The write operations are wired the way Rebased
// does them: a Changes checkbox stages/unstages that file, Commit
// commits exactly the checked (staged) files, Commit and Push…
// routes through the Push… dialog, Update Project… offers merge or
// rebase, and Fetch refreshes remote-tracking refs (sync.go).
// The Log's Graph column draws real branch lanes (internal/graph).
// The top-bar branch button opens the Branches popup (branches.go):
// recent/local/remote branches with checkout, new, compare with
// current, show diff with working tree, rename, delete, merge and
// rebase, plus a Continue/Abort banner while an operation
// is in progress. The Log's commit context menu (logops.go) carries
// checkout revision, new branch/tag, cherry-pick, revert, reset,
// compare with local, edit commit message and copy revision number,
// with multi-select for cherry-pick/revert. The Log toolbar carries
// IntelliJ's Branch/User/Date filters and text search (logfilter.go;
// filtered views draw graph nodes only), stash entries appear in
// the Log with their stash ref, and Settings (settings.go) persists
// the update-method default and protected branches. The layout and
// operations follow Rebased, which is the product definition;
// nothing here invents a different interaction.
package mainpage

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	"github.com/arixbit/headlane/internal/graph"
	"github.com/arixbit/headlane/internal/watch"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Timeouts bound git calls so a hung git (credential prompt, dead
// network filesystem, a hook waiting on something) surfaces as an
// error, not a freeze. Reads get 30s; local writes 2m because commit
// hooks legitimately run test suites; push/pull 10m because a slow
// network moving a large pack is normal, and the operation runs off
// the UI thread with its buttons disabled meanwhile.
const (
	loadTimeout   = 30 * time.Second
	writeTimeout  = 2 * time.Minute
	remoteTimeout = 10 * time.Minute
)

// logPageSize bounds the initial Log load; Load more appends pages
// of this size. A var so tests can page a small repository.
var logPageSize = 500

type App struct {
	dir  string // repository path as given on the command line
	repo *git.Repo

	// Signals the view binds to. Loads and operation completions run
	// on the UI goroutine (initial load, refresh click, selection
	// watch, Post from a write operation's goroutine), so plain
	// fields below need no locking. The operation goroutine itself
	// only touches the git engine and its captured result.
	errMsg      *ui.Signal[string]
	project     *ui.Signal[string]
	branchLabel *ui.Signal[string]
	headShort   *ui.Signal[string]
	rootPath    *ui.Signal[string]
	syncLabel   *ui.Signal[string] // "origin/main ↑1 ↓0", "no upstream"
	opened      *ui.Signal[bool]   // a repository is open
	busy        *ui.Signal[bool]   // a write operation is running
	opStatus    *ui.Signal[string] // "Pushing…", "Pushed", …
	post        func(func())       // ui.Context.Post, captured in View
	commits     *ui.Signal[[]git.Commit]
	tracked     *ui.Signal[[]git.Change] // Changes list (tracked)
	untracked   *ui.Signal[[]git.Change] // Unversioned Files list
	treeRoots   *ui.Signal[[]treeNode]
	outline     *ui.Signal[[]outlineNode]
	outlineOpen *ui.Set[string] // expanded outline directories
	detailLine  *ui.Signal[string]

	graphLayout graph.Layout // lanes for the default (topo) order
	display     map[string]logRow
	tableLayout *ui.Signal[ui.TableLayout]

	badges      map[string]string // path -> status badge letter
	checked     map[string]*ui.Signal[ui.CheckState]
	commitFiles []git.FileChange // files of the selected commit

	sort         *ui.Signal[ui.SortOrder]
	selected     *ui.Signal[string] // selected commit hash
	selectedFile *ui.Signal[string] // selected file in the Changes outline

	leftW     *ui.Signal[float32]
	leftSplit *ui.Signal[float32] // legacy split, persisted only
	rightPct  *ui.Signal[float32] // Log: Commits over right column
	detailPct *ui.Signal[float32] // Log: Changed Files over Commit Details

	// Rebased frame state (editor.go): editor tabs, the open
	// left tool window ("commit"/"project"/"" collapsed), the
	// Log Branches pane, and the compare tab's own outline so a
	// comparison never hijacks the Log's Changed Files.
	tabs                  *ui.Signal[[]editorTab]
	activeTab             *ui.Signal[string]
	tabHistory            []string
	leftTool              *ui.Signal[string]
	branchesPane          *ui.Signal[bool]
	branchesW             *ui.Signal[float32]
	comparePct            *ui.Signal[float32]
	compareOutlineRows    *ui.Signal[[]outlineNode]
	compareSelectedFile   *ui.Signal[string]
	paneTags              *ui.Signal[[]git.Tag]
	commitGroupByDir      *ui.Signal[bool]
	treeExpanded          *ui.Set[string]
	suppressTabOpen       int  // programmatic selection writes
	leafWatchArmed        bool // Watch fires once at mount; that is restore, not a click
	pendingTabs           []config.EditorTabState
	pendingActiveTab      string
	pendingTabsRepo       string
	pendingLeftTool       string
	pendingBranchesPane   string
	pendingCommitGroupDir bool

	msg  *ui.Signal[string]
	leaf *ui.Signal[string]

	// Branches popup and its dialogs (branches.go).
	branchList         *ui.Signal[git.BranchList]
	branchQuery        *ui.Signal[string]
	branchesOpen       *ui.Signal[bool]
	opState            *ui.Signal[string] // "", "merge", "rebase", "cherry-pick", "revert"
	newBranchOpen      *ui.Signal[bool]
	newBranchName      *ui.Signal[string]
	newBranchOut       *ui.Signal[bool] // checkout after creating
	newBranchFrom      string           // start point, "" = HEAD
	newBranchFromLabel string           // dialog line override (from a commit)
	renameOpen         *ui.Signal[bool]
	renameName         *ui.Signal[string]
	renameFrom         string
	deleteOpen         *ui.Signal[bool]
	deleteName         string
	deleteForce        bool // confirm is the unmerged force-delete ask

	// Push… / Update Project… dialogs and Fetch (sync.go).
	pushOpen            *ui.Signal[bool]
	forceOpen           *ui.Signal[bool]
	pushRemote          *ui.Signal[string]
	pushRemoteNames     *ui.Signal[[]string]
	pushBranch          *ui.Signal[string]
	pushSetUpstream     *ui.Signal[bool]
	pushUpstreamTouched bool // user set the checkbox; stop defaulting it
	pushTags            *ui.Signal[string]
	pushCommits         *ui.Signal[[]git.Commit]
	pushNote            *ui.Signal[string]
	pushInfo            git.PushInfo
	pushPreview         git.PushPreview
	pushPreviewErr      bool   // preview failed; Push stays disabled
	pushCommitted       string // commit waiting on the dialog, "" for plain Push…
	updateOpen          *ui.Signal[bool]
	updateMethod        *ui.Signal[string] // remembered for the session
	updateNote          *ui.Signal[string]
	updateSync          git.SyncState

	// Stash Changes… / Unstash Changes… dialogs (stash.go).
	stashOpen       *ui.Signal[bool]
	stashMsg        *ui.Signal[string]
	stashKeepIndex  *ui.Signal[bool]
	stashUntracked  *ui.Signal[bool]
	unstashOpen     *ui.Signal[bool]
	stashList       *ui.Signal[[]git.Stash]
	stashSelected   *ui.Signal[string] // selected stash ref
	stashFiles      *ui.Signal[[]git.FileChange]
	stashPop        *ui.Signal[bool]
	stashReinstate  *ui.Signal[bool]
	stashBranchName *ui.Signal[string]
	dropStashOpen   *ui.Signal[bool]
	clearStashOpen  *ui.Signal[bool]
	stashCount      *ui.Signal[int]

	// Log commit context menu and its dialogs (logops.go).
	selectedMany   *ui.Set[string] // multi-selected commit hashes
	checkoutOpen   *ui.Signal[bool]
	checkoutTarget git.Commit
	tagOpen        *ui.Signal[bool]
	tagName        *ui.Signal[string]
	tagMsg         *ui.Signal[string]
	tagTarget      git.Commit
	resetOpen      *ui.Signal[bool]
	resetMode      *ui.Signal[string]
	resetTarget    git.Commit
	resetPreview   git.ResetPreview
	amendOpen      *ui.Signal[bool]
	amendMsg       *ui.Signal[string]
	parentOpen     *ui.Signal[bool]
	parentKind     string // "cherry-pick" or "revert"
	parentTarget   git.Commit
	parentChoice   *ui.Signal[int]
	// Compare mode as an editor tab (logops.go): the Log's
	// Compare with Local, and the Branches popup's Compare with
	// Current / Show Diff with Working Tree. compareHash is the
	// old side's commit in every kind.
	compareHash     *ui.Signal[string] // "" or the old side's commit
	compareFiles    []git.FileChange
	compareKind     string // "", "local", "branch", "branch-worktree"
	compareRef      string // full branch ref, branch kinds only
	compareName     string // branch display name, branch kinds only
	compareCurrent  string // current tip hash, branch kinds only
	compareTitle    *ui.Signal[string]
	compareNote     *ui.Signal[string] // divergence counts, branch kinds
	compareEntering bool               // first refresh of a compare; errors banner
	compareEmpty    string             // detail line when nothing differs
	compareSuffix   string             // "(vs local)", "(vs 'main')", …
	opDetail        *ui.Signal[string] // rebase stop: "edit\x00<subject>", "break", or ""

	// Interactive rebase dialog (rebase.go).
	rebaseOpen     *ui.Signal[bool]
	rebaseRows     *ui.Signal[[]rebaseRow]
	rebaseSel      *ui.Signal[string] // selected row hash (message editor)
	rebaseMsg      *ui.Signal[string] // message editor text
	rebaseRange    git.RebaseRange
	writeClipboard func(string, func(error)) // ui.Context.WriteClipboardThen

	// Merge tool (merge.go): Conflicts dialog, three-pane editor,
	// accept-side and apply-with-markers confirms.
	conflictsOpen  *ui.Signal[bool]
	conflictList   *ui.Signal[[]git.Conflict]
	mergeOpen      *ui.Signal[bool]
	mergeApplyOpen *ui.Signal[bool]
	acceptOpen     *ui.Signal[bool]
	mergeChunk     *ui.Signal[int] // current conflict chunk in the result
	mergeRev       *ui.Signal[int] // bumped per opened conflict; pane titles follow it
	mergeDetail    git.Conflict
	acceptPath     string
	acceptSide     git.Side
	acceptDetail   git.Conflict
	mergeLeft      *editor.State
	mergeCenter    *editor.State
	mergeRight     *editor.State
	mergeSyncStop  chan struct{} // merge scroll-sync poller (deepen7.go)
	mergeLastY     [3]float64    // last synced ScrollY per pane

	// Log filters (logfilter.go).
	logQuery    *ui.Signal[string]
	logBranch   *ui.Signal[string]
	logAuthor   *ui.Signal[string]
	logDate     *ui.Signal[string]
	logSearchEl *ui.TextInputElement

	// Log pagination + full-history filter search + watcher
	// (watch.go, logfilter.go). rawCommits is the loaded slice of
	// branch history (no stash rows); commits is rawCommits with
	// stash rows spliced in. A refresh reloads at least as deep
	// as the user had paged, so selection and scroll survive.
	rawCommits    []git.Commit
	stashRows     []git.Commit
	logTotal      *ui.Signal[int]
	logHasMore    *ui.Signal[bool]
	logScroll     *ui.ScrollState // Log table scroll (deepen7.go)
	filterResults *ui.Signal[[]git.Commit]
	filterGen     int
	filterTimer   *time.Timer
	watchNote     *ui.Signal[string]
	watcher       *watch.Watcher
	watcherRoot   string
	pendingKind   int // -1 none, else watch.Kind as int
	pendingTimer  *time.Timer

	// Settings + Define Remote (settings.go, remotes.go).
	settings          config.Settings
	settingsOpen      *ui.Signal[bool]
	settingsMethod    *ui.Signal[string]
	settingsProtected *ui.Signal[string]
	settingsIdentity  *ui.Signal[string]
	settingsRemotes   *ui.Signal[[]git.Remote]
	aboutOpen         *ui.Signal[bool]
	updBusy           *ui.Signal[bool]
	updNote           *ui.Signal[string]
	updURL            *ui.Signal[string]
	remoteOpen        *ui.Signal[bool]
	remoteName        *ui.Signal[string]
	remoteURL         *ui.Signal[string]
	remoteFetch       *ui.Signal[bool]
	remoteFromPush    bool

	// Delete remote branch (remotes.go).
	deleteRemoteOpen   *ui.Signal[bool]
	deleteRemoteTarget git.RemoteBranch

	// Projects: welcome screen, Open/Clone dialogs, recents
	// (projects.go) and the native menu + shortcuts (menu.go).
	recents       *ui.Signal[[]config.RecentProject]
	recordedRoot  string // root already recorded in recents
	openOpen      *ui.Signal[bool]
	openPath      *ui.Signal[string]
	initOpen      *ui.Signal[bool]
	initPath      string
	cloneOpen     *ui.Signal[bool]
	cloneURL      *ui.Signal[string]
	cloneDir      *ui.Signal[string]
	cloneName     *ui.Signal[string]
	cloneBranch   *ui.Signal[string]
	cloneShallow  *ui.Signal[bool]
	cloneDepth    *ui.Signal[string]
	cloneBusy     *ui.Signal[bool]
	cloneProgress *ui.Signal[string]
	cloneCancel   context.CancelFunc
	shortcutsOpen *ui.Signal[bool]
	opsOpen       *ui.Signal[bool]
	commitOpen    *ui.Signal[bool]
	msgEl         *ui.TextAreaElement
	// pickFolder is the native directory picker, injected so
	// headless tests can drive Browse… without a window.
	pickFolder func(title string) (string, error)
	// OnMenuChanged, set by main, rebuilds the native menu bar
	// when enablement or recents change.
	OnMenuChanged func()
	// OnNewWindow, set by main, opens another window with its
	// own App (welcome screen / repo picker, isolated state).
	// Nil in headless tests.
	OnNewWindow func()
	menuState   string // fingerprint of last notified menu state

	diff *editor.DiffState

	// Commit-panel single-file diff, partial staging, Rollback
	// (changes.go). wdSelected is the changed file whose diff the
	// diff tab hosts ("" = none); wdMany is the
	// Changes/Unversioned multi-selection Rollback acts on.
	wdSelected  *ui.Signal[string]
	wdMany      *ui.Set[string]
	wdKind      *ui.Signal[int] // git.WorkingKind
	wdNote      *ui.Signal[string]
	wdWholeOnly *ui.Signal[bool]
	wdHunks     *ui.Signal[[]git.Hunk]
	wdCurrent   git.WorkingDiff
	wdEditor    *editor.DiffState
	// Line selection accumulates across sides and drags
	// (changes.go): wdSelCommitted holds finished ranges,
	// wdSelLatest is the editor's current range, wdSelection is
	// their normalized total for the label and buttons.
	wdSelection    *ui.Signal[git.LineSelection]
	wdSelCommitted git.LineSelection
	wdSelLatest    editor.DiffLineRange
	wdSelLatestOK  bool
	// Discard-selected-lines confirm (changes.go), capturing the
	// selection and fingerprint it was asked with.
	discardLinesOpen *ui.Signal[bool]
	discardLinesSel  git.LineSelection
	discardLinesFP   string

	// Shared diff viewer options (diffbar.go), applied to the
	// commit/compare, working-tree and file-history diffs alike
	// and persisted in settings.
	diffSplit   *ui.Signal[bool]
	diffInline  *ui.Signal[string] // Word, Char, None
	diffWS      *ui.Signal[string] // Show, IgnoreAll, IgnoreBlank
	diffWrap    *ui.Signal[bool]
	diffExpand  *ui.Signal[bool]
	diffImgMode *ui.Signal[string] // Side by side, Swipe, Onion
	diffBlend   *ui.Signal[float64]
	diffRev     *ui.Signal[int]
	mainContent diffContent
	wdContent   diffContent
	fhContent   diffContent

	// File viewer / Annotate / File History (fileview.go).
	fvPath         *ui.Signal[string]
	fvRev          *ui.Signal[string] // "" = working tree
	fvMode         *ui.Signal[int]
	fvNote         *ui.Signal[string]
	fvDetail       *ui.Signal[string]
	fvLines        *ui.Signal[[]git.BlameLine]
	fvHistory      *ui.Signal[[]git.FileHistoryEntry]
	fvIgnoreWS     *ui.Signal[bool]
	fvLoading      *ui.Signal[bool]
	fvEditor       *editor.State
	fvLoadedText   string // disk text at load, for the Save guard
	fhEditor       *editor.DiffState
	fhSelected     *ui.Signal[string]
	fhCompare      *ui.Signal[string]
	fhCompareLocal *ui.Signal[bool]
	fhDiffNote     *ui.Signal[string]
	fhHasMore      *ui.Signal[bool]
	fhLimit        int
	fvGen          int
	fvCancel       context.CancelFunc
	restoreOpen    *ui.Signal[bool]
	restoreEntry   git.FileHistoryEntry

	// Changelists + Shelve (changelist.go).
	clState         git.ChangelistState
	clLoadedFor     string // repo root clState belongs to
	clRows          *ui.Signal[[]changeRow]
	clNewOpen       *ui.Signal[bool]
	clNewName       *ui.Signal[string]
	clNewActive     *ui.Signal[bool]
	clRenameOpen    *ui.Signal[bool]
	clRenameName    *ui.Signal[string]
	clRenameID      string
	clDeleteOpen    *ui.Signal[bool]
	clDeleteID      string
	shelveOpen      *ui.Signal[bool]
	shelveName      *ui.Signal[string]
	shelveList      *ui.Signal[[]git.Change]
	shelveTargets   []git.Change
	unshelveOpen    *ui.Signal[bool]
	shelfList       *ui.Signal[[]git.Shelf]
	shelfSelected   *ui.Signal[string]
	shelfFiles      *ui.Signal[[]git.FileChange]
	shelfPatch      *ui.Signal[string]
	shelfRemove     *ui.Signal[bool]
	shelfTarget     *ui.Signal[string] // changelist name
	shelfPicked     *ui.Set[string]    // files chosen for partial unshelve
	shelfUnstaged   *ui.Signal[bool]
	shelfRenameOpen *ui.Signal[bool]
	shelfRenameName *ui.Signal[string]
	deleteShelfOpen *ui.Signal[bool]

	// Smart/Force Checkout (checkout.go) and Commit options
	// (commitopts.go).
	smartOpen      *ui.Signal[bool]
	smartForceOpen *ui.Signal[bool]
	smartTarget    git.CheckoutTarget
	smartFiles     *ui.Signal[[]string]
	commitOptsOpen *ui.Signal[bool]
	optAmend       *ui.Signal[bool]
	optAuthorName  *ui.Signal[string]
	optAuthorEmail *ui.Signal[string]
	optSignOff     *ui.Signal[bool]
	optSign        *ui.Signal[bool]
	optSignTouched bool             // user toggled Sign; stop following config
	optKeys        []git.SigningKey // picker entries from SigningKeys
	optKeyPick     *ui.Signal[string]
	optKeyNote     *ui.Signal[string]
	optConfigKey   string // user.signingkey at dialog open
	optNoVerify    *ui.Signal[bool]
	optNote        *ui.Signal[string]
	optHistory     *ui.Signal[[]string]
	optHistoryPick *ui.Signal[string]
	optTemplate    string
	optHeadPushed  bool
	optDraftBefore string // message draft before Amend prefilled it
	optDraftSaved  bool

	// Advanced Git surfaces (advanced.go, advanced_patch.go):
	// submodules, worktrees, LFS, bisect, reflog, patches.
	subOpen        *ui.Signal[bool]
	subList        *ui.Signal[[]git.Submodule]
	subSelected    *ui.Signal[string] // submodule path
	subRecursive   *ui.Signal[bool]
	subProgress    *ui.Signal[string]
	subAddOpen     *ui.Signal[bool]
	subAddURL      *ui.Signal[string]
	subAddPath     *ui.Signal[string]
	subRemoveOpen  *ui.Signal[bool]
	subRemovePath  string
	subSummary     *ui.Signal[string]       // status-bar counts, "" when none
	submodulePaths map[string]git.Submodule // commit-panel marker

	wtOpen         *ui.Signal[bool]
	wtList         *ui.Signal[[]git.Worktree]
	wtSelected     *ui.Signal[string] // worktree path
	wtAddOpen      *ui.Signal[bool]
	wtAddPath      *ui.Signal[string]
	wtAddMode      *ui.Signal[string] // existing, new, detached
	wtAddBranch    *ui.Signal[string]
	wtAddStart     *ui.Signal[string]
	wtRemoveOpen   *ui.Signal[bool]
	wtRemoveForce  *ui.Signal[bool]
	wtRemoveNote   *ui.Signal[string]
	wtRemoveTarget git.Worktree
	wtLockOpen     *ui.Signal[bool]
	wtLockReason   *ui.Signal[string]
	wtPruneReport  *ui.Signal[string]
	wtProgress     *ui.Signal[string]
	wtPruneReady   *ui.Signal[bool] // dry-run preview shown; Prune may run

	lfsOpen         *ui.Signal[bool]
	lfsInstalled    *ui.Signal[bool]
	lfsVersion      *ui.Signal[string]
	lfsPatterns     *ui.Signal[[]string]
	lfsPointers     *ui.Signal[[]string]
	lfsProgress     *ui.Signal[string]
	lfsPruneReport  *ui.Signal[string]
	lfsPruneReady   *ui.Signal[bool]
	lfsSummary      *ui.Signal[string] // status-bar marker, "" when no LFS
	lfsTrackPattern *ui.Signal[string]
	lfsLockPath     *ui.Signal[string]
	lfsLocks        *ui.Signal[[]git.LFSLockEntry]
	lfsLocksNote    *ui.Signal[string]
	lfsUnlockOpen   *ui.Signal[bool] // force-unlock confirm
	lfsUnlockTarget string
	lfsContentOpen  *ui.Signal[bool]
	lfsContentTitle *ui.Signal[string]
	lfsContentNote  *ui.Signal[string]
	lfsPointerText  *ui.Signal[string]
	lfsRealText     *ui.Signal[string]

	bisectState *ui.Signal[git.BisectState]
	bisectOpen  *ui.Signal[bool]
	bisectBad   *ui.Signal[string]
	bisectGood  *ui.Signal[string]

	reflogOpen     *ui.Signal[bool]
	reflogRef      *ui.Signal[string]
	reflogList     *ui.Signal[[]git.ReflogEntry]
	reflogSelected *ui.Signal[string] // selector + hash key
	reflogExpiry   *ui.Signal[string]

	patchCreateOpen *ui.Signal[bool]
	patchSource     *ui.Signal[string] // commit, working
	patchText       *ui.Signal[string] // full patch; preview truncates
	patchNote       *ui.Signal[string]
	patchCommits    []git.Commit // commit source targets, newest first
	patchPaths      []string     // working source paths, nil = all

	patchApplyOpen  *ui.Signal[bool]
	patchApplyText  *ui.Signal[string]
	patchCheckNote  *ui.Signal[string]
	patchCheckFiles *ui.Signal[[]string]
	patchChecked    *ui.Signal[bool]
	patchApplies    *ui.Signal[bool]
	patchThreeWay   *ui.Signal[bool]
	patchStage      *ui.Signal[bool]

	// pickFile/saveFile/readClipboard are the native file pickers
	// and clipboard read, injected so headless tests can drive
	// patch save/apply without a window (like pickFolder).
	pickFile      func(title string) (string, error)
	saveFile      func(title, defaultName string) (string, error)
	readClipboard func() string

	rollbackOpen            *ui.Signal[bool]
	rollbackDeleteUntracked *ui.Signal[bool]
	rollbackList            *ui.Signal[[]git.Change]
	rollbackTargets         []git.Change
	discardHunkOpen         *ui.Signal[bool]
	discardHunk             git.Hunk

	// Everyday gaps bundle (everyday.go): .gitignore, tags,
	// Pull dialog, Fetch options + remote cleanup, push-rejected
	// recovery, Go to Hash/Ref, squash/fixup into a commit.
	ignoreOpen    *ui.Signal[bool]
	ignorePath    string
	ignoreChoices []git.IgnoreChoice
	ignorePick    *ui.Signal[string] // chosen choice label
	ignoreNote    *ui.Signal[string]

	ignoredOpen    *ui.Signal[bool]
	ignoredList    *ui.Signal[[]string]
	ignoredCheck   *ui.Signal[string]
	ignoredExplain *ui.Signal[string]

	tagsOpen       *ui.Signal[bool]
	tagList        *ui.Signal[[]git.Tag]
	tagSelected    *ui.Signal[string]
	tagRemote      *ui.Signal[string]
	tagRemoteNames *ui.Signal[[]string]
	tagNote        *ui.Signal[string]
	tagDeleteOpen  *ui.Signal[bool]
	tagDeleteIsRem bool
	tagSign        *ui.Signal[bool]
	tagForce       *ui.Signal[bool]

	pullOpen        *ui.Signal[bool]
	pullRemote      *ui.Signal[string]
	pullRemoteNames *ui.Signal[[]string]
	pullBranch      *ui.Signal[string]
	pullMode        *ui.Signal[string]
	pullNoCommit    *ui.Signal[bool]
	pullSquash      *ui.Signal[bool]
	pullNote        *ui.Signal[string]

	fetchOpen    *ui.Signal[bool]
	fetchPrune   *ui.Signal[bool]
	fetchTags    *ui.Signal[bool]
	staleRemote  *ui.Signal[string]
	fetchRemotes *ui.Signal[[]string]
	staleList    *ui.Signal[[]string]
	staleNote    *ui.Signal[string]
	staleChecked *ui.Signal[bool]
	pruneOpen    *ui.Signal[bool]

	pushRejectedOpen *ui.Signal[bool]
	pushRejectedErr  string
	pushRetryTarget  git.PushTarget
	pushRetryCommit  string

	gotoOpen *ui.Signal[bool]
	gotoText *ui.Signal[string]
	gotoNote *ui.Signal[string]

	logRegex *ui.Signal[bool]
	logCase  *ui.Signal[bool]

	rebaseOnto       *ui.Signal[string]
	rebaseAutosquash *ui.Signal[bool]
	rebaseUpdateRefs *ui.Signal[bool]
	rebaseKeepEmpty  *ui.Signal[bool]

	squashOpen   *ui.Signal[bool]
	squashTarget git.Commit
	squashMode   *ui.Signal[string]

	settingsExtDiff *ui.Signal[string]

	// Remaining IntelliJ surfaces (gaps_ui.go): Push All up to
	// Here, Show Repository at Revision, Undo Last Commit, CRLF
	// renormalize warning, Directory/Selection History, the merge
	// queue's resolved tracking, window-state persistence.
	pushUpToOpen    *ui.Signal[bool]
	pushUpToTarget  git.Commit
	pushUpToPreview git.PushUpToPreview
	pushUpToCommits *ui.Signal[[]git.Commit]

	repoRevOpen     *ui.Signal[bool]
	repoRevTarget   git.Commit
	repoRevTree     *ui.Signal[[]git.TreeEntry]
	repoRevQuery    *ui.Signal[string]
	repoRevSelected *ui.Signal[string]
	repoRevNote     *ui.Signal[string]
	gapsEditor      *editor.State // repository-at-revision content

	undoOpen   *ui.Signal[bool]
	undoTarget git.Commit
	undoPushed bool

	crlfReport  *ui.Signal[git.CRLFReport]
	crlfFixOpen *ui.Signal[bool]

	histOpen    *ui.Signal[bool]
	histTitle   *ui.Signal[string]
	histNote    *ui.Signal[string]
	histList    *ui.Signal[[]git.FileHistoryEntry]
	histHasMore *ui.Signal[bool]
	histKind    *ui.Signal[string] // "dir" or "selection"
	histPath    string             // directory, or file for selection
	histRev     string
	histLimit   int
	selStart    *ui.Signal[string]
	selEnd      *ui.Signal[string]

	resolvedList *ui.Signal[[]string] // resolved this session (merge queue)
	revertOpen   *ui.Signal[bool]
	revertPath   string

	// Last gaps bundle (lastgaps.go): three-pane compare, folder
	// compare, presentation settings, extract-from-HEAD, stash vs
	// working tree, Local History.
	tpOpen    *ui.Signal[bool]
	tpTitle   *ui.Signal[string]
	tpNote    *ui.Signal[string]
	tpPath    string
	tpHead    *editor.State
	tpStaged  *editor.State
	tpWorking *editor.State

	fcOpen          *ui.Signal[bool]
	fcLeft          *ui.Signal[string]
	fcRight         *ui.Signal[string]
	fcEntries       *ui.Signal[[]git.FolderEntry]
	fcDiffOnly      *ui.Signal[bool]
	fcSelected      *ui.Signal[string] // selected entry Rel
	fcNote          *ui.Signal[string]
	fcCopyOpen      *ui.Signal[bool]
	fcCopyRel       string
	fcCopyToRight   bool
	fcCopyOverwrite bool

	presRev               *ui.Signal[int] // bumped when presentation settings change
	settingsCompactRefs   *ui.Signal[bool]
	settingsBranchSort    *ui.Signal[string] // display label, see lastgaps.go
	settingsDateFormat    *ui.Signal[string]
	settingsAuthorDisplay *ui.Signal[string]
	settingsLanguage      *ui.Signal[string]

	exOpen   *ui.Signal[bool]
	exTarget git.Commit
	exFiles  *ui.Signal[[]git.FileChange]
	exChecks map[string]*ui.Signal[bool]
	exPushed bool

	stashVsWorking *ui.Signal[bool]
	stashDiffNote  *ui.Signal[string]
	stashDiffEd    *editor.State

	lhOpen        *ui.Signal[bool]
	lhList        *ui.Signal[[]git.LocalHistoryEntry]
	lhSelected    *ui.Signal[string] // selected entry ID
	lhNote        *ui.Signal[string]
	lhEditor      *editor.State
	lhRestoreOpen *ui.Signal[bool]
	lhLabelText   *ui.Signal[string]

	// Deepen batch 2 (deepen2.go).
	rmOpen    *ui.Signal[bool]
	rmNote    *ui.Signal[string]
	rmShallow *ui.Signal[bool]
	rmDeepen  *ui.Signal[string]

	toOpen       *ui.Signal[bool]
	toDeleteOpen *ui.Signal[bool]
	toPath       string
	toIsDir      bool
	toRename     *ui.Signal[string]
	toNewName    *ui.Signal[string]
	toNote       *ui.Signal[string]

	fsOpen        *ui.Signal[bool]
	fsConfirmOpen *ui.Signal[bool]
	fsPlan        git.SyncPlan
	fsChecks      map[int]*ui.Signal[bool]
	fsNote        *ui.Signal[string]

	bbOpen   *ui.Signal[bool]
	bbRemote *ui.Signal[string]
	bbNote   *ui.Signal[string]
	bbChecks map[string]*ui.Signal[bool]

	ehOpen   *ui.Signal[bool]
	ehTarget git.Commit
	ehPath   string
	ehHunks  *ui.Signal[[]git.Hunk]
	ehChecks map[int]*ui.Signal[bool]

	tpDiff      git.WorkingDiff
	authorIndex []git.AuthorInfo

	logRange *ui.Signal[string]
	logPath  *ui.Signal[string]

	settingsExtEditor  *ui.Signal[string]
	settingsGraphOptIn *ui.Signal[bool]
	settingsDiffPreset *ui.Signal[string]

	// Deepen batch 3 (deepen3.go).
	settingsTheme      *ui.Signal[string]
	settingsAccent     *ui.Signal[string]
	settingsAutoFetch  *ui.Signal[string]
	settingsGitPath    *ui.Signal[string]
	settingsKeymapNote *ui.Signal[string]
	settingsKeymap     map[string]*ui.Signal[string]
	keymapRev          *ui.Signal[int] // bumped to re-register shortcuts
	uiCtx              *ui.Context     // captured in View for SetTheme
	autoFetchStop      chan struct{}
	updAssetURL        *ui.Signal[string]
	updSumsURL         *ui.Signal[string]
	updDigest          *ui.Signal[string]
	updPath            *ui.Signal[string]
	lhSeen             map[string]string // path -> hash of last snapshot taken
	// Deepen batch 3 ops dialogs (deepen3_ops.go).
	d3Open      *ui.Signal[bool]
	d3Kind      *ui.Signal[string]
	d3Title     *ui.Signal[string]
	d3Body      *ui.Signal[string]
	d3Input     *ui.Signal[string]
	d3Input2    *ui.Signal[string]
	d3Check     *ui.Signal[bool]
	d3Check2    *ui.Signal[bool]
	d3Confirm   *ui.Signal[bool]
	d3Rows      *ui.Signal[[]d3Row]
	renameUnset *ui.Signal[bool]

	d4 *d4State // deepen batch 4 (deepen4.go), lazily built
	d5 *d5State // deepen batch 5 (deepen5.go), lazily built

	winW, winH         int // remembered window size, 0 = default
	winSaveTimer       *time.Timer
	pendingRestoreHash string // selected commit to restore on load
	pendingRestoreRepo string
}

// NewApp opens the repository at dir (a working tree or any directory
// inside one) and loads its data. An empty dir is the welcome
// screen — recents, Open…, Clone… — as IntelliJ starts with no
// project. A failure to open — not a git repository, git missing
// — is kept as an error message over that same welcome screen;
// the app still starts instead of crashing or falling back to
// fake data.
func NewApp(dir string) *App {
	a := &App{
		dir:                 dir,
		errMsg:              ui.NewSignal(""),
		project:             ui.NewSignal(projectName(dir)),
		branchLabel:         ui.NewSignal(""),
		headShort:           ui.NewSignal(""),
		rootPath:            ui.NewSignal(dir),
		syncLabel:           ui.NewSignal(""),
		opened:              ui.NewSignal(false),
		busy:                ui.NewSignal(false),
		opStatus:            ui.NewSignal(""),
		commits:             ui.NewSignalFunc[[]git.Commit](nil, nil),
		tracked:             ui.NewSignalFunc[[]git.Change](nil, nil),
		untracked:           ui.NewSignalFunc[[]git.Change](nil, nil),
		treeRoots:           ui.NewSignalFunc[[]treeNode](nil, nil),
		outline:             ui.NewSignalFunc[[]outlineNode](nil, nil),
		outlineOpen:         ui.NewSet[string](),
		detailLine:          ui.NewSignal(""),
		display:             map[string]logRow{},
		tableLayout:         ui.NewSignalFunc(ui.TableLayout{}, ui.TableLayout.Equal),
		badges:              map[string]string{},
		checked:             map[string]*ui.Signal[ui.CheckState]{},
		sort:                ui.NewSignal(ui.SortOrder{}),
		selected:            ui.NewSignal(""),
		selectedFile:        ui.NewSignal(""),
		leftW:               ui.NewSignal[float32](456),
		leftSplit:           ui.NewSignal[float32](54),
		rightPct:            ui.NewSignal[float32](70),
		detailPct:           ui.NewSignal[float32](70),
		tabs:                ui.NewSignalFunc([]editorTab{{kind: tabLog}}, nil),
		activeTab:           ui.NewSignal("log"),
		tabHistory:          []string{"log"},
		leftTool:            ui.NewSignal("commit"),
		branchesPane:        ui.NewSignal(false),
		branchesW:           ui.NewSignal[float32](210),
		comparePct:          ui.NewSignal[float32](38),
		compareOutlineRows:  ui.NewSignalFunc[[]outlineNode](nil, nil),
		compareSelectedFile: ui.NewSignal(""),
		paneTags:            ui.NewSignalFunc[[]git.Tag](nil, nil),
		commitGroupByDir:    ui.NewSignal(false),
		treeExpanded:        ui.NewSet[string](),
		msg:                 ui.NewSignal(""),
		leaf:                ui.NewSignal(""),
		branchList:          ui.NewSignalFunc(git.BranchList{}, nil),
		branchQuery:         ui.NewSignal(""),
		branchesOpen:        ui.NewSignal(false),
		opState:             ui.NewSignal(""),
		newBranchOpen:       ui.NewSignal(false),
		newBranchName:       ui.NewSignal(""),
		newBranchOut:        ui.NewSignal(true),
		renameOpen:          ui.NewSignal(false),
		renameName:          ui.NewSignal(""),
		deleteOpen:          ui.NewSignal(false),
		pushOpen:            ui.NewSignal(false),
		forceOpen:           ui.NewSignal(false),
		pushRemote:          ui.NewSignal(""),
		pushRemoteNames:     ui.NewSignalFunc[[]string](nil, nil),
		pushBranch:          ui.NewSignal(""),
		pushSetUpstream:     ui.NewSignal(false),
		pushTags:            ui.NewSignal(string(git.PushTagsNone)),
		pushCommits:         ui.NewSignalFunc[[]git.Commit](nil, nil),
		pushNote:            ui.NewSignal(""),
		updateOpen:          ui.NewSignal(false),
		updateMethod:        ui.NewSignal(string(git.UpdateMerge)),
		updateNote:          ui.NewSignal(""),
		stashOpen:           ui.NewSignal(false),
		stashMsg:            ui.NewSignal(""),
		stashKeepIndex:      ui.NewSignal(false),
		stashUntracked:      ui.NewSignal(false),
		unstashOpen:         ui.NewSignal(false),
		stashList:           ui.NewSignalFunc[[]git.Stash](nil, nil),
		stashSelected:       ui.NewSignal(""),
		stashFiles:          ui.NewSignalFunc[[]git.FileChange](nil, nil),
		stashPop:            ui.NewSignal(false),
		stashReinstate:      ui.NewSignal(false),
		stashBranchName:     ui.NewSignal(""),
		dropStashOpen:       ui.NewSignal(false),
		clearStashOpen:      ui.NewSignal(false),
		stashCount:          ui.NewSignal(0),
		selectedMany:        ui.NewSet[string](),
		checkoutOpen:        ui.NewSignal(false),
		tagOpen:             ui.NewSignal(false),
		tagName:             ui.NewSignal(""),
		tagMsg:              ui.NewSignal(""),
		resetOpen:           ui.NewSignal(false),
		resetMode:           ui.NewSignal(string(git.ResetMixed)),
		amendOpen:           ui.NewSignal(false),
		amendMsg:            ui.NewSignal(""),
		parentOpen:          ui.NewSignal(false),
		parentChoice:        ui.NewSignal(1),
		compareHash:         ui.NewSignal(""),
		compareTitle:        ui.NewSignal(""),
		compareNote:         ui.NewSignal(""),
		opDetail:            ui.NewSignal(""),
		rebaseOpen:          ui.NewSignal(false),
		rebaseRows:          ui.NewSignalFunc[[]rebaseRow](nil, nil),
		rebaseSel:           ui.NewSignal(""),
		rebaseMsg:           ui.NewSignal(""),
		conflictsOpen:       ui.NewSignal(false),
		conflictList:        ui.NewSignalFunc[[]git.Conflict](nil, nil),
		mergeOpen:           ui.NewSignal(false),
		mergeApplyOpen:      ui.NewSignal(false),
		acceptOpen:          ui.NewSignal(false),
		mergeChunk:          ui.NewSignal(0),
		mergeRev:            ui.NewSignal(0),
		mergeLeft: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true, Label: "Left side",
		},
		mergeCenter: &editor.State{
			Buffer: editor.NewBuffer(""), Label: "Merge result",
		},
		mergeRight: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true, Label: "Right side",
		},
		logQuery:          ui.NewSignal(""),
		logBranch:         ui.NewSignal(allBranches),
		logAuthor:         ui.NewSignal(allUsers),
		logDate:           ui.NewSignal(allDates),
		logTotal:          ui.NewSignal(0),
		logHasMore:        ui.NewSignal(false),
		logScroll:         ui.NewScrollState(),
		filterResults:     ui.NewSignalFunc[[]git.Commit](nil, nil),
		watchNote:         ui.NewSignal(""),
		pendingKind:       -1,
		settingsOpen:      ui.NewSignal(false),
		settingsMethod:    ui.NewSignal(string(git.UpdateMerge)),
		settingsProtected: ui.NewSignal(""),
		settingsIdentity:  ui.NewSignal(""),
		settingsRemotes:   ui.NewSignalFunc[[]git.Remote](nil, nil),
		aboutOpen:         ui.NewSignal(false),
		updBusy:           ui.NewSignal(false),
		updNote:           ui.NewSignal(""),
		updURL:            ui.NewSignal(""),
		remoteOpen:        ui.NewSignal(false),
		remoteName:        ui.NewSignal("origin"),
		remoteURL:         ui.NewSignal(""),
		remoteFetch:       ui.NewSignal(true),
		deleteRemoteOpen:  ui.NewSignal(false),
		diff: &editor.DiffState{
			Old: editor.NewBuffer(""), New: editor.NewBuffer(""),
			Layout: editor.DiffUnified,
		},
		wdSelected:       ui.NewSignal(""),
		wdMany:           ui.NewSet[string](),
		wdKind:           ui.NewSignal(int(git.WorkingUnstaged)),
		wdNote:           ui.NewSignal(""),
		wdWholeOnly:      ui.NewSignal(false),
		wdHunks:          ui.NewSignalFunc[[]git.Hunk](nil, nil),
		wdSelection:      ui.NewSignalFunc[git.LineSelection](git.LineSelection{}, nil),
		discardLinesOpen: ui.NewSignal(false),
		diffSplit:        ui.NewSignal(false),
		diffInline:       ui.NewSignal("Word"),
		diffWS:           ui.NewSignal("Show"),
		diffWrap:         ui.NewSignal(true), // soft wrap default; settings may turn it off
		diffExpand:       ui.NewSignal(false),
		diffImgMode:      ui.NewSignal("Side by side"),
		diffBlend:        ui.NewSignal(50.0),
		diffRev:          ui.NewSignal(0),
		fvPath:           ui.NewSignal(""),
		fvRev:            ui.NewSignal(""),
		fvMode:           ui.NewSignal(fvViewer),
		fvNote:           ui.NewSignal(""),
		fvDetail:         ui.NewSignal(""),
		fvLines:          ui.NewSignalFunc[[]git.BlameLine](nil, nil),
		fvHistory:        ui.NewSignalFunc[[]git.FileHistoryEntry](nil, nil),
		fvIgnoreWS:       ui.NewSignal(false),
		fvLoading:        ui.NewSignal(false),
		fvEditor: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true, Label: "File content",
		},
		fhEditor: &editor.DiffState{
			Old: editor.NewBuffer(""), New: editor.NewBuffer(""),
			Layout: editor.DiffUnified,
		},
		fhSelected:              ui.NewSignal(""),
		fhCompare:               ui.NewSignal(""),
		fhCompareLocal:          ui.NewSignal(false),
		fhDiffNote:              ui.NewSignal(""),
		fhHasMore:               ui.NewSignal(false),
		fhLimit:                 historyPageSize,
		restoreOpen:             ui.NewSignal(false),
		clState:                 git.DefaultChangelistState(),
		clRows:                  ui.NewSignalFunc[[]changeRow](nil, nil),
		clNewOpen:               ui.NewSignal(false),
		clNewName:               ui.NewSignal(""),
		clNewActive:             ui.NewSignal(false),
		clRenameOpen:            ui.NewSignal(false),
		clRenameName:            ui.NewSignal(""),
		clDeleteOpen:            ui.NewSignal(false),
		shelveOpen:              ui.NewSignal(false),
		shelveName:              ui.NewSignal(""),
		shelveList:              ui.NewSignalFunc[[]git.Change](nil, nil),
		unshelveOpen:            ui.NewSignal(false),
		shelfList:               ui.NewSignalFunc[[]git.Shelf](nil, nil),
		shelfSelected:           ui.NewSignal(""),
		shelfFiles:              ui.NewSignalFunc[[]git.FileChange](nil, nil),
		shelfPatch:              ui.NewSignal(""),
		shelfRemove:             ui.NewSignal(false),
		shelfTarget:             ui.NewSignal("Default"),
		shelfPicked:             ui.NewSet[string](),
		shelfUnstaged:           ui.NewSignal(false),
		shelfRenameOpen:         ui.NewSignal(false),
		shelfRenameName:         ui.NewSignal(""),
		deleteShelfOpen:         ui.NewSignal(false),
		smartOpen:               ui.NewSignal(false),
		smartForceOpen:          ui.NewSignal(false),
		smartFiles:              ui.NewSignalFunc[[]string](nil, nil),
		commitOptsOpen:          ui.NewSignal(false),
		optAmend:                ui.NewSignal(false),
		optAuthorName:           ui.NewSignal(""),
		optAuthorEmail:          ui.NewSignal(""),
		optSignOff:              ui.NewSignal(false),
		optSign:                 ui.NewSignal(false),
		optKeyPick:              ui.NewSignal(""),
		optKeyNote:              ui.NewSignal(""),
		optNoVerify:             ui.NewSignal(false),
		optNote:                 ui.NewSignal(""),
		optHistory:              ui.NewSignalFunc[[]string](nil, nil),
		optHistoryPick:          ui.NewSignal(""),
		rollbackOpen:            ui.NewSignal(false),
		rollbackDeleteUntracked: ui.NewSignal(false),
		rollbackList:            ui.NewSignalFunc[[]git.Change](nil, nil),
		discardHunkOpen:         ui.NewSignal(false),
		recents:                 ui.NewSignalFunc[[]config.RecentProject](nil, nil),
		openOpen:                ui.NewSignal(false),
		openPath:                ui.NewSignal(""),
		initOpen:                ui.NewSignal(false),
		cloneOpen:               ui.NewSignal(false),
		cloneURL:                ui.NewSignal(""),
		cloneDir:                ui.NewSignal(""),
		cloneName:               ui.NewSignal(""),
		cloneBranch:             ui.NewSignal(""),
		cloneShallow:            ui.NewSignal(false),
		cloneDepth:              ui.NewSignal("1"),
		cloneBusy:               ui.NewSignal(false),
		cloneProgress:           ui.NewSignal(""),
		shortcutsOpen:           ui.NewSignal(false),
		opsOpen:                 ui.NewSignal(false),
		commitOpen:              ui.NewSignal(false),

		subOpen:         ui.NewSignal(false),
		subList:         ui.NewSignalFunc[[]git.Submodule](nil, nil),
		subSelected:     ui.NewSignal(""),
		subRecursive:    ui.NewSignal(false),
		subProgress:     ui.NewSignal(""),
		subAddOpen:      ui.NewSignal(false),
		subAddURL:       ui.NewSignal(""),
		subAddPath:      ui.NewSignal(""),
		subRemoveOpen:   ui.NewSignal(false),
		subSummary:      ui.NewSignal(""),
		wtOpen:          ui.NewSignal(false),
		wtList:          ui.NewSignalFunc[[]git.Worktree](nil, nil),
		wtSelected:      ui.NewSignal(""),
		wtAddOpen:       ui.NewSignal(false),
		wtAddPath:       ui.NewSignal(""),
		wtAddMode:       ui.NewSignal("new"),
		wtAddBranch:     ui.NewSignal(""),
		wtAddStart:      ui.NewSignal(""),
		wtRemoveOpen:    ui.NewSignal(false),
		wtRemoveForce:   ui.NewSignal(false),
		wtRemoveNote:    ui.NewSignal(""),
		wtLockOpen:      ui.NewSignal(false),
		wtLockReason:    ui.NewSignal(""),
		wtPruneReport:   ui.NewSignal(""),
		wtProgress:      ui.NewSignal(""),
		wtPruneReady:    ui.NewSignal(false),
		lfsOpen:         ui.NewSignal(false),
		lfsInstalled:    ui.NewSignal(false),
		lfsVersion:      ui.NewSignal(""),
		lfsPatterns:     ui.NewSignalFunc[[]string](nil, nil),
		lfsPointers:     ui.NewSignalFunc[[]string](nil, nil),
		lfsProgress:     ui.NewSignal(""),
		lfsPruneReport:  ui.NewSignal(""),
		lfsPruneReady:   ui.NewSignal(false),
		lfsSummary:      ui.NewSignal(""),
		lfsTrackPattern: ui.NewSignal(""),
		lfsLockPath:     ui.NewSignal(""),
		lfsLocks:        ui.NewSignalFunc[[]git.LFSLockEntry](nil, nil),
		lfsLocksNote:    ui.NewSignal(""),
		lfsUnlockOpen:   ui.NewSignal(false),
		lfsContentOpen:  ui.NewSignal(false),
		lfsContentTitle: ui.NewSignal(""),
		lfsContentNote:  ui.NewSignal(""),
		lfsPointerText:  ui.NewSignal(""),
		lfsRealText:     ui.NewSignal(""),
		bisectState:     ui.NewSignalFunc(git.BisectState{}, nil),
		bisectOpen:      ui.NewSignal(false),
		bisectBad:       ui.NewSignal("HEAD"),
		bisectGood:      ui.NewSignal(""),
		reflogOpen:      ui.NewSignal(false),
		reflogRef:       ui.NewSignal("HEAD"),
		reflogList:      ui.NewSignalFunc[[]git.ReflogEntry](nil, nil),
		reflogSelected:  ui.NewSignal(""),
		reflogExpiry:    ui.NewSignal(""),
		patchCreateOpen: ui.NewSignal(false),
		patchSource:     ui.NewSignal("commit"),
		patchText:       ui.NewSignal(""),
		patchNote:       ui.NewSignal(""),
		patchApplyOpen:  ui.NewSignal(false),
		patchApplyText:  ui.NewSignal(""),
		patchCheckNote:  ui.NewSignal(""),
		patchCheckFiles: ui.NewSignalFunc[[]string](nil, nil),
		patchChecked:    ui.NewSignal(false),
		patchApplies:    ui.NewSignal(false),
		patchThreeWay:   ui.NewSignal(false),
		patchStage:      ui.NewSignal(false),
		pickFile:        nativePickFile,
		saveFile:        nativeSaveFile,
		pickFolder:      nativePickFolder,

		ignoreOpen:       ui.NewSignal(false),
		ignorePick:       ui.NewSignal(""),
		ignoreNote:       ui.NewSignal(""),
		ignoredOpen:      ui.NewSignal(false),
		ignoredList:      ui.NewSignalFunc[[]string](nil, nil),
		ignoredCheck:     ui.NewSignal(""),
		ignoredExplain:   ui.NewSignal(""),
		tagsOpen:         ui.NewSignal(false),
		tagList:          ui.NewSignalFunc[[]git.Tag](nil, nil),
		tagSelected:      ui.NewSignal(""),
		tagRemote:        ui.NewSignal(""),
		tagRemoteNames:   ui.NewSignalFunc[[]string](nil, nil),
		tagNote:          ui.NewSignal(""),
		tagDeleteOpen:    ui.NewSignal(false),
		tagSign:          ui.NewSignal(false),
		tagForce:         ui.NewSignal(false),
		pullOpen:         ui.NewSignal(false),
		pullRemote:       ui.NewSignal(""),
		pullRemoteNames:  ui.NewSignalFunc[[]string](nil, nil),
		pullBranch:       ui.NewSignal(""),
		pullMode:         ui.NewSignal(string(git.PullMerge)),
		pullNoCommit:     ui.NewSignal(false),
		pullSquash:       ui.NewSignal(false),
		pullNote:         ui.NewSignal(""),
		fetchOpen:        ui.NewSignal(false),
		fetchPrune:       ui.NewSignal(false),
		fetchTags:        ui.NewSignal(false),
		staleRemote:      ui.NewSignal(""),
		fetchRemotes:     ui.NewSignalFunc[[]string](nil, nil),
		staleList:        ui.NewSignalFunc[[]string](nil, nil),
		staleNote:        ui.NewSignal(""),
		staleChecked:     ui.NewSignal(false),
		pruneOpen:        ui.NewSignal(false),
		pushRejectedOpen: ui.NewSignal(false),
		gotoOpen:         ui.NewSignal(false),
		gotoText:         ui.NewSignal(""),
		gotoNote:         ui.NewSignal(""),
		logRegex:         ui.NewSignal(false),
		logCase:          ui.NewSignal(false),
		rebaseOnto:       ui.NewSignal(""),
		rebaseAutosquash: ui.NewSignal(false),
		rebaseUpdateRefs: ui.NewSignal(false),
		rebaseKeepEmpty:  ui.NewSignal(false),
		squashOpen:       ui.NewSignal(false),
		squashMode:       ui.NewSignal(string(git.FixupInto)),
		settingsExtDiff:  ui.NewSignal(""),

		pushUpToOpen:    ui.NewSignal(false),
		pushUpToCommits: ui.NewSignalFunc[[]git.Commit](nil, nil),
		repoRevOpen:     ui.NewSignal(false),
		repoRevTree:     ui.NewSignalFunc[[]git.TreeEntry](nil, nil),
		repoRevQuery:    ui.NewSignal(""),
		repoRevSelected: ui.NewSignal(""),
		repoRevNote:     ui.NewSignal(""),
		gapsEditor: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true,
			Label: "File content at revision",
		},
		undoOpen:     ui.NewSignal(false),
		crlfReport:   ui.NewSignalFunc(git.CRLFReport{}, nil),
		crlfFixOpen:  ui.NewSignal(false),
		histOpen:     ui.NewSignal(false),
		histTitle:    ui.NewSignal(""),
		histNote:     ui.NewSignal(""),
		histList:     ui.NewSignalFunc[[]git.FileHistoryEntry](nil, nil),
		histHasMore:  ui.NewSignal(false),
		histKind:     ui.NewSignal("dir"),
		histLimit:    historyPageSize,
		selStart:     ui.NewSignal("1"),
		selEnd:       ui.NewSignal("1"),
		resolvedList: ui.NewSignalFunc[[]string](nil, nil),
		revertOpen:   ui.NewSignal(false),

		tpOpen:  ui.NewSignal(false),
		tpTitle: ui.NewSignal(""),
		tpNote:  ui.NewSignal(""),
		tpHead: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true, Label: "HEAD",
		},
		tpStaged: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true, Label: "Index",
		},
		tpWorking: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true,
			Label: "Working Tree",
		},
		fcOpen:     ui.NewSignal(false),
		fcLeft:     ui.NewSignal(""),
		fcRight:    ui.NewSignal(""),
		fcEntries:  ui.NewSignalFunc[[]git.FolderEntry](nil, nil),
		fcDiffOnly: ui.NewSignal(true),
		fcSelected: ui.NewSignal(""),
		fcNote:     ui.NewSignal(""),
		fcCopyOpen: ui.NewSignal(false),

		presRev:               ui.NewSignal(0),
		settingsCompactRefs:   ui.NewSignal(false),
		settingsBranchSort:    ui.NewSignal(branchSortRecentLabel),
		settingsDateFormat:    ui.NewSignal(dateAbsoluteLabel),
		settingsAuthorDisplay: ui.NewSignal(authorNameLabel),
		settingsLanguage:      ui.NewSignal(languageENLabel),

		exOpen:   ui.NewSignal(false),
		exFiles:  ui.NewSignalFunc[[]git.FileChange](nil, nil),
		exChecks: map[string]*ui.Signal[bool]{},

		stashVsWorking: ui.NewSignal(false),
		stashDiffNote:  ui.NewSignal(""),
		stashDiffEd: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true,
			Label: "Stash diff",
		},

		lhOpen:     ui.NewSignal(false),
		lhList:     ui.NewSignalFunc[[]git.LocalHistoryEntry](nil, nil),
		lhSelected: ui.NewSignal(""),
		lhNote:     ui.NewSignal(""),
		lhEditor: &editor.State{
			Buffer: editor.NewBuffer(""), ReadOnly: true,
			Label: "Local History content",
		},
		lhRestoreOpen:      ui.NewSignal(false),
		lhLabelText:        ui.NewSignal(""),
		rmOpen:             ui.NewSignal(false),
		rmNote:             ui.NewSignal(""),
		rmShallow:          ui.NewSignal(false),
		rmDeepen:           ui.NewSignal("100"),
		toOpen:             ui.NewSignal(false),
		toDeleteOpen:       ui.NewSignal(false),
		toRename:           ui.NewSignal(""),
		toNewName:          ui.NewSignal(""),
		toNote:             ui.NewSignal(""),
		fsOpen:             ui.NewSignal(false),
		fsConfirmOpen:      ui.NewSignal(false),
		fsNote:             ui.NewSignal(""),
		bbOpen:             ui.NewSignal(false),
		bbRemote:           ui.NewSignal("origin"),
		bbNote:             ui.NewSignal(""),
		ehOpen:             ui.NewSignal(false),
		ehHunks:            ui.NewSignalFunc[[]git.Hunk](nil, nil),
		logRange:           ui.NewSignal(""),
		logPath:            ui.NewSignal(""),
		settingsExtEditor:  ui.NewSignal(""),
		settingsGraphOptIn: ui.NewSignal(false),
		settingsDiffPreset: ui.NewSignal("Custom"),
		settingsTheme:      ui.NewSignal(themeDefaultLabel),
		settingsAccent:     ui.NewSignal(accentPresets[0].label),
		settingsAutoFetch:  ui.NewSignal("0"),
		settingsGitPath:    ui.NewSignal(""),
		settingsKeymapNote: ui.NewSignal(""),
		keymapRev:          ui.NewSignal(0),
		updAssetURL:        ui.NewSignal(""),
		updSumsURL:         ui.NewSignal(""),
		updDigest:          ui.NewSignal(""),
		updPath:            ui.NewSignal(""),
		d3Open:             ui.NewSignal(false),
		d3Kind:             ui.NewSignal(""),
		d3Title:            ui.NewSignal(""),
		d3Body:             ui.NewSignal(""),
		d3Input:            ui.NewSignal(""),
		d3Input2:           ui.NewSignal(""),
		d3Check:            ui.NewSignal(false),
		d3Check2:           ui.NewSignal(false),
		d3Confirm:          ui.NewSignal(false),
		d3Rows:             ui.NewSignalFunc[[]d3Row](nil, nil),
		renameUnset:        ui.NewSignal(false),
	}
	a.settingsKeymap = make(map[string]*ui.Signal[string])
	for _, act := range keymapActions() {
		a.settingsKeymap[act.id] = ui.NewSignal(act.def)
	}
	a.wdEditor = &editor.DiffState{
		Old: editor.NewBuffer(""), New: editor.NewBuffer(""),
		Layout:        editor.DiffUnified,
		LineSelection: true,
		// Accumulation across sides/drags lives in changes.go.
		OnLineSelection: a.onLineSelection,
	}
	a.loadSettings()
	a.applyWindowState()
	a.recents.Set(a.settings.RecentProjects)
	if dir != "" {
		a.load()
		if !a.opened.Peek() {
			a.offerInit(dir)
		}
	} else {
		a.project.Set("Headlane")
		a.rootPath.Set("")
		a.branchLabel.Set("")
	}
	return a
}

func projectName(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	return filepath.Base(abs)
}

// load (re)reads the repository: HEAD/branch, Log, status, tracked
// files. On failure the previous data stays and the error shows in
// the banner; on success the banner clears. Selection survives a
// refresh when the commit is still there.
func (a *App) load() {
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()

	repo, err := git.OpenWithBinary(ctx, a.dir, a.settings.GitPath)
	if err == nil {
		repo.InvalidateStatusCache()
	}
	if err != nil {
		if a.repo == nil {
			a.opened.Set(false)
		}
		a.errMsg.Set(fmt.Sprintf("Cannot open %s: %v", a.dir, err))
		return
	}
	// Bounded first page; a refresh keeps the depth already paged
	// so a deep selection is not yanked back to the first page.
	limit := max(logPageSize, len(a.rawCommits))
	page, err := repo.LogPage(ctx, 0, limit)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	stashRows, err := repo.StashRows(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.rawCommits = page.Commits
	a.stashRows = stashRows
	a.logTotal.Set(page.Total)
	a.logHasMore.Set(page.HasMore)
	commits := git.SpliceStashes(page.Commits, stashRows)

	if a.repo != nil && a.repo.Root != repo.Root {
		// Session merge-queue state belongs to the old project.
		a.resolvedList.Set(nil)
	}
	a.repo = repo
	a.rememberRepoLayout(repo.Root)
	a.opened.Set(true)
	a.errMsg.Set("")
	a.loadChangelists(repo)
	a.project.Set(projectName(repo.Root))
	a.rootPath.Set(repo.Root)
	if repo.Branch != "" {
		a.branchLabel.Set(repo.Branch)
	} else if repo.Head != "" {
		a.branchLabel.Set(shortHash(repo.Head) + " (detached)")
	} else {
		a.branchLabel.Set("(no commits)")
	}
	a.headShort.Set(shortHash(repo.Head))
	// Lanes are precomputed once per load, never per frame; the
	// Graph column auto-fits their count within sane bounds.
	a.graphLayout = graph.Compute(commits, repo.Head)
	a.tableLayout.Set(ui.TableLayout{Widths: map[string]float32{
		"Graph": graphColumnWidth(a.graphLayout.Lanes),
	}})
	a.commits.Set(commits)
	a.loadSync(ctx, repo)
	a.loadAdvanced(ctx, repo)
	if err := a.loadStatus(ctx, repo); err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	if authors, err := repo.Authors(ctx); err == nil {
		a.authorIndex = authors
	}
	if list, err := repo.AllBranches(ctx); err == nil {
		a.branchList.Set(list)
	} else {
		a.errMsg.Set(err.Error())
		return
	}
	if op, err := repo.OperationState(ctx); err == nil {
		a.opState.Set(string(op))
		a.opDetail.Set("")
		if op == git.OpRebase {
			if kind, subject := repo.RebaseStop(ctx); kind != "" {
				a.opDetail.Set(kind + "\x00" + subject)
			}
		}
	} else {
		a.errMsg.Set(err.Error())
		return
	}
	if stashes, err := repo.Stashes(ctx); err == nil {
		a.stashCount.Set(len(stashes))
	} else {
		a.errMsg.Set(err.Error())
		return
	}

	// The multi-selection survives a refresh for commits still in
	// the Log; vanished hashes (reset, amend) drop out of it.
	var kept []string
	for _, hash := range a.selectedMany.PeekKeys() {
		if slices.ContainsFunc(commits, func(c git.Commit) bool { return c.Hash == hash }) {
			kept = append(kept, hash)
		}
	}
	a.selectedMany.Replace(kept...)
	if !slices.ContainsFunc(commits, func(c git.Commit) bool {
		return c.Hash == a.selected.Peek()
	}) && !slices.ContainsFunc(a.filterResults.Peek(), func(c git.Commit) bool {
		// A full-history search result older than the loaded page
		// keeps its selection across a watcher refresh.
		return c.Hash == a.selected.Peek()
	}) {
		if repo.Head != "" && slices.ContainsFunc(commits,
			func(c git.Commit) bool { return c.Hash == repo.Head }) {
			// The Log now spans all branches, so the first row may
			// be another branch's tip; HEAD is the selection.
			a.selected.Set(repo.Head)
		} else if len(commits) > 0 {
			a.selected.Set(commits[0].Hash)
		} else {
			a.selected.Set("")
		}
	}
	if a.pendingRestoreHash != "" {
		// Window-state restore: the remembered selection, only
		// for the repository it was remembered in. Beyond the
		// first page, page deeper (bounded: 20,000 commits) so
		// a deep selection survives relaunch; not found within
		// the bound keeps the HEAD selection.
		if repo.Root == a.pendingRestoreRepo {
			found := slices.ContainsFunc(commits,
				func(c git.Commit) bool { return c.Hash == a.pendingRestoreHash })
			for !found && a.logHasMore.Peek() && len(a.rawCommits) < 20000 {
				page, err := repo.LogPage(ctx, len(a.rawCommits), logPageSize)
				if err != nil || len(page.Commits) == 0 {
					break
				}
				a.rawCommits = append(a.rawCommits, page.Commits...)
				a.logTotal.Set(page.Total)
				a.logHasMore.Set(page.HasMore)
				found = slices.ContainsFunc(page.Commits,
					func(c git.Commit) bool { return c.Hash == a.pendingRestoreHash })
			}
			if found {
				if len(a.rawCommits) > limit {
					commits = git.SpliceStashes(a.rawCommits, a.stashRows)
					a.graphLayout = graph.Compute(commits, repo.Head)
					a.tableLayout.Set(ui.TableLayout{Widths: map[string]float32{
						"Graph": graphColumnWidth(a.graphLayout.Lanes),
					}})
					a.commits.Set(commits)
				}
				a.selected.Set(a.pendingRestoreHash)
				a.selectedMany.Replace(a.pendingRestoreHash)
			}
		}
		a.pendingRestoreHash, a.pendingRestoreRepo = "", ""
	}
	if a.compareKind != "" {
		if a.compareKind == "local" && !slices.ContainsFunc(commits,
			func(c git.Commit) bool { return c.Hash == a.compareHash.Peek() }) {
			// The compared commit left the Log (reset, amend):
			// compare mode has nothing to anchor to.
			a.exitCompare()
		} else {
			// Branch kinds re-resolve by ref, so a moved or
			// deleted branch, or a new current branch, is
			// reflected — or ends the compare with the error.
			a.refreshCompare()
		}
	}
	if tags, err := repo.Tags(ctx); err == nil {
		a.paneTags.Set(tags)
	}
	if a.logFilterActive() {
		a.runFilterSearch()
	}
	if a.pendingTabsRepo == repo.Root && a.pendingTabs != nil {
		// Remembered editor tabs for this repository (relaunch
		// or per-repo layout), pruned against current status.
		a.restoreEditorTabs(a.pendingTabs, a.pendingActiveTab)
		if a.pendingLeftTool != "" {
			if a.pendingLeftTool == "none" {
				a.leftTool.Set("")
			} else {
				a.leftTool.Set(a.pendingLeftTool)
			}
		}
		if a.pendingBranchesPane != "" {
			a.branchesPane.Set(a.pendingBranchesPane == "show")
		}
		a.commitGroupByDir.Set(a.pendingCommitGroupDir)
		a.rebuildChangeRows()
	}
	a.pendingTabs, a.pendingActiveTab, a.pendingTabsRepo = nil, "", ""
	a.pendingLeftTool, a.pendingBranchesPane = "", ""
	a.startWatcher()
	a.maybeAutoRefreshIndex()
	a.recordRecent(repo.Root)
	a.notifyMenu()
}

// loadMoreLog appends the next page of branch history. Lanes are
// recomputed over the cumulative list, so lane expectations carry
// across the page boundary exactly as a full load would draw them.
// If history moved under us (overlap with loaded rows), it falls
// back to a deeper reload instead of splicing two histories.
func (a *App) loadMoreLog() {
	if a.repo == nil || a.busy.Peek() || !a.logHasMore.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	page, err := a.repo.LogPage(ctx, len(a.rawCommits), logPageSize)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	seen := make(map[string]bool, len(a.rawCommits))
	for _, c := range a.rawCommits {
		seen[c.Hash] = true
	}
	for _, c := range page.Commits {
		if seen[c.Hash] {
			// Force load() to reload at the deeper limit.
			a.rawCommits = make([]git.Commit, len(a.rawCommits)+logPageSize)
			a.load()
			return
		}
	}
	a.rawCommits = append(a.rawCommits, page.Commits...)
	a.logTotal.Set(page.Total)
	a.logHasMore.Set(page.HasMore)
	commits := git.SpliceStashes(a.rawCommits, a.stashRows)
	a.graphLayout = graph.Compute(commits, a.repo.Head)
	a.tableLayout.Set(ui.TableLayout{Widths: map[string]float32{
		"Graph": graphColumnWidth(a.graphLayout.Lanes),
	}})
	a.commits.Set(commits)
}

// loadSync refreshes the upstream label: "origin/main ↑1 ↓0", or
// "no upstream". Best-effort — the counts are informational, and a
// branch without an upstream is a normal state, so a failure here
// must not blank a repository that otherwise loaded. A real
// push/pull surfaces any underlying problem verbatim.
func (a *App) loadSync(ctx context.Context, repo *git.Repo) {
	sync, err := repo.Sync(ctx)
	if err != nil || !sync.HasUpstream() {
		a.syncLabel.Set("no upstream")
		return
	}
	a.syncLabel.Set(fmt.Sprintf("%s ↑%d ↓%d", sync.Upstream, sync.Ahead, sync.Behind))
}

// loadStatus refreshes everything the working tree decides: Changes
// and Unversioned lists, checkbox state (checked = staged, read back
// from git, never remembered), tree badges, the project tree. It is
// the cheap half of load, run alone after staging so checking a box
// does not re-read the whole Log.
func (a *App) loadStatus(ctx context.Context, repo *git.Repo) error {
	// Exact Status here: a 2s cached status (git.StatusCached,
	// engine-level for repeat callers) proved able to hide a
	// bare working-tree edit from an explicit refresh, and
	// correctness beats the ~46ms it saves.
	changes, err := repo.Status(ctx)
	if err != nil {
		return err
	}
	files, err := repo.TrackedFiles(ctx)
	if err != nil {
		return err
	}
	var tracked, untracked []git.Change
	a.badges = map[string]string{}
	checked := map[string]*ui.Signal[ui.CheckState]{}
	for _, c := range changes {
		a.badges[c.Path] = string(c.Code())
		if c.Untracked() {
			untracked = append(untracked, c)
		} else {
			tracked = append(tracked, c)
		}
		sig := a.checkedSignal(c.Path)
		// Checked = staged, mixed = partially staged (some hunks
		// in the index, more edits in the worktree), read back
		// from git every time.
		switch {
		case c.PartiallyStaged():
			sig.Set(ui.CheckMixed)
		case c.Staged() && !c.Conflicted():
			sig.Set(ui.CheckOn)
		default:
			sig.Set(ui.CheckOff)
		}
		checked[c.Path] = sig
	}
	// Prune boxes for paths that left the status, so a stale checked
	// signal cannot resurrect when the file changes again later.
	a.checked = checked
	a.tracked.Set(tracked)
	a.untracked.Set(untracked)
	if a.clLoadedFor == repo.Root && a.clState.Reconcile(changes) {
		if err := repo.SaveChangelists(ctx, a.clState); err != nil {
			return err
		}
	}
	a.rebuildChangeRows()
	a.treeRoots.Set(buildTree(a.project.Peek(), files, untracked))
	// The multi-selection and the open local diff follow the new
	// status: vanished paths drop out, the diff reloads from git
	// (external edits included) or closes when its file is clean.
	var kept []string
	for _, path := range a.wdMany.PeekKeys() {
		if _, ok := checked[path]; ok {
			kept = append(kept, path)
		}
	}
	a.wdMany.Replace(kept...)
	a.loadCRLF(ctx, repo)
	a.refreshWorkingDiff()
	a.refreshFileView()
	return nil
}

// refreshStatus is loadStatus against the open repository, for the
// completion of a staging operation.
func (a *App) refreshStatus() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	if err := a.loadStatus(ctx, a.repo); err != nil {
		a.errMsg.Set(err.Error())
	}
}

// opResult is what a finished write operation asks the UI to do
// after reloading: the reload itself is unconditional, because even
// a failed operation may have changed the repository (a pull that
// conflicted, a commit that landed before its push was rejected).
type opResult struct {
	status     string // status-bar text on success, "" for quiet ops
	clearMsg   bool   // a commit landed; the message is spent
	selectHead bool   // select the new HEAD in the Log
	statusOnly bool   // reload status only, not the whole repository
	committed  string // hash of a commit this operation landed
	// after runs on the UI thread after the reload; returning true
	// means it handled the error (e.g. opened the force-delete
	// confirm), so the banner stays clear.
	after func(err error) bool
}

// runOp runs one write operation off the UI thread: buttons disable
// and the status bar names it while it runs, then the repository
// reloads and git's error, if any, lands in the banner — after the
// reload, so the reload cannot clear it. One operation at a time:
// while busy, further clicks are ignored (their controls are
// disabled anyway). Before the view exists (headless tests calling
// operations directly) it runs synchronously instead.
func (a *App) runOp(name string, timeout time.Duration,
	op func(ctx context.Context) (opResult, error)) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.busy.Set(true)
	a.opStatus.Set(name + "…")
	a.notifyMenu()
	finish := func(result opResult, err error) {
		a.busy.Set(false)
		if a.repo != nil {
			// The op may have changed only the working tree
			// (discard/shelve), which the status fingerprint
			// cannot see — never serve the cached status here.
			a.repo.InvalidateStatusCache()
		}
		defer a.notifyMenu()
		if result.statusOnly {
			a.refreshStatus()
		} else {
			a.load()
		}
		if result.clearMsg {
			a.msg.Set("")
		}
		if result.selectHead && a.repo != nil && a.repo.Head != "" {
			a.selected.Set(a.repo.Head)
			a.selectedMany.Replace(a.repo.Head)
		}
		handled := result.after != nil && result.after(err)
		if err != nil && !handled {
			a.opStatus.Set("")
			a.errMsg.Set(LocalizeGitError(a.settings.Language, err))
		} else if err == nil {
			a.opStatus.Set(result.status)
		}
	}
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		result, err := op(ctx)
		if a.post != nil {
			a.post(func() { finish(result, err) })
		} else {
			finish(result, err)
		}
	}
	if a.post != nil {
		go run()
	} else {
		run()
	}
}

// toggleStage is a Changes checkbox click: checked stages the file,
// unchecked unstages it, exactly the index state the box shows. The
// box flips immediately and the reload after the operation reads the
// truth back from git, so a failed stage snaps back with the error
// in the banner instead of lying.
func (a *App) toggleStage(c git.Change) {
	// A conflicted path's box is locked normally — staging it would
	// mark the conflict resolved. During a merge/rebase the user
	// resolved it by hand, and checking the box is IntelliJ's Mark
	// as Resolved: the only way Continue becomes reachable without
	// a merge tool.
	if a.busy.Peek() || a.repo == nil ||
		(c.Conflicted() && a.opState.Peek() == "") {
		return
	}
	// Fully staged unchecks to unstage; unchecked or mixed
	// (partially staged) checks to stage the whole file.
	want := !(c.Staged() && !c.PartiallyStaged())
	if want {
		a.checkedSignal(c.Path).Set(ui.CheckOn)
	} else {
		a.checkedSignal(c.Path).Set(ui.CheckOff)
	}
	repo := a.repo
	a.runOp("Staging", writeTimeout, func(ctx context.Context) (opResult, error) {
		var err error
		if want {
			err = repo.Stage(ctx, c)
		} else {
			err = repo.Unstage(ctx, c)
		}
		return opResult{statusOnly: true}, err
	})
}

// stagedCount is how many checked (staged) files in the active
// changelist a commit would take. Conflicted paths never count:
// they are not committable until resolved.
func (a *App) stagedCount() int {
	active, _ := a.stagedInActive()
	return active
}

func (a *App) conflictCount() int {
	n := 0
	for _, c := range a.tracked.Get() {
		if c.Conflicted() {
			n++
		}
	}
	return n
}

// commitState is whether Commit can run, and the reason shown next
// to the buttons either way — a disabled button with no reason is a
// dead end, and Rebased's commit tool window says what is missing.
func (a *App) commitState() (bool, string) {
	switch {
	case !a.opened.Get():
		return false, "Open a repository first"
	case a.busy.Get():
		return false, a.opStatus.Get()
	case a.opState.Get() == "cherry-pick" || a.opState.Get() == "revert":
		return false, "Finish the " + a.opState.Get() + " with Continue or Abort"
	case a.conflictCount() > 0:
		return false, "Resolve conflicts first"
	case a.opState.Get() == "rebase":
		return false, "Rebase in progress — Continue or Abort"
	case a.commitOptions().Validate() != nil:
		return false, a.commitOptions().Validate().Error()
	case a.optAmend.Get() && a.opState.Get() == "merge":
		return false, "Finish the merge before amending"
	case a.optAmend.Get() && a.headShort.Get() == "":
		return false, "Nothing to amend yet"
	case a.stagedCount() == 0 && !a.optAmend.Get():
		if _, elsewhere := a.stagedInActive(); elsewhere > 0 {
			return false, fmt.Sprintf("Check files in '%s' to commit (%d staged in other changelists)",
				a.clState.Active().Name, elsewhere)
		}
		return false, "Check files to commit"
	case strings.TrimSpace(a.msg.Get()) == "":
		return false, "Write a commit message"
	default:
		if a.optAmend.Get() {
			if a.optHeadPushed {
				return true, fmt.Sprintf("Amend HEAD (%d checked) — already pushed", a.stagedCount())
			}
			return true, fmt.Sprintf("Amend HEAD (%d checked)", a.stagedCount())
		}
		if len(a.clState.Lists) > 1 {
			return true, fmt.Sprintf("%d checked in '%s'",
				a.stagedCount(), a.clState.Active().Name)
		}
		return true, fmt.Sprintf("%d checked", a.stagedCount())
	}
}

func (a *App) doCommit() {
	if ok, _ := a.commitState(); !ok {
		return
	}
	repo, message := a.repo, a.msg.Peek()
	include := a.activePaths()
	activeID := a.clState.ActiveID
	opts := a.commitOptions()
	a.runOp("Committing", writeTimeout, func(ctx context.Context) (opResult, error) {
		hash, err := repo.CommitScopedWithOptions(ctx, message, include, opts)
		if err != nil {
			return opResult{}, err
		}
		return opResult{
			status: "Committed " + shortHash(hash), clearMsg: true, selectHead: true,
			after: func(error) bool {
				a.clState.SetMessage(activeID, "")
				a.saveChangelists()
				a.afterCommitLanded()
				return false
			},
		}, nil
	})
}

func shortHash(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

func (a *App) checkedSignal(path string) *ui.Signal[ui.CheckState] {
	sig, ok := a.checked[path]
	if !ok {
		sig = ui.NewSignal(ui.CheckOff)
		a.checked[path] = sig
	}
	return sig
}

// sorted returns the filtered commits in header-sort order. MyGo
// reports the sort; the app owns the data order.
func (a *App) sorted() []git.Commit {
	rows := a.filtered()
	order := a.sort.Get()
	if order.Column == "" {
		return rows
	}
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(x, y git.Commit) int {
		var d int
		switch order.Column {
		case "Author":
			d = strings.Compare(x.Author, y.Author)
		case "Date":
			d = x.Date.Compare(y.Date)
		default:
			d = strings.Compare(x.Subject, y.Subject)
		}
		if order.Descending {
			return -d
		}
		return d
	})
	return rows
}

// current is the selected commit, or the zero Commit when none is.
// Full-history search results count: a match older than the loaded
// page is selectable and its details must show.
func (a *App) current() git.Commit {
	hash := a.selected.Get()
	for _, c := range a.commits.Get() {
		if c.Hash == hash {
			return c
		}
	}
	for _, c := range a.filterResults.Get() {
		if c.Hash == hash {
			return c
		}
	}
	return git.Commit{}
}

// loadCommitFiles fills the Log tab's Changed Files for the
// selected commit. It does not select a file: selecting a commit
// updates Changed Files + Commit Details only, and clicking a
// file is what opens its diff tab. A still-present selection
// survives a refresh of the same commit.
func (a *App) loadCommitFiles(hash string) {
	// A compare tab keeps its own outline/selection; selecting
	// commits in the Log never disturbs it.
	a.commitFiles = nil
	a.outline.Set(nil)
	if a.repo == nil || hash == "" {
		a.selectedFile.Set("")
		return
	}
	commit := a.current()
	if commit.Hash == "" {
		a.selectedFile.Set("")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	files, err := a.repo.CommitFiles(ctx, commit)
	if err != nil {
		a.errMsg.Set(err.Error())
		a.selectedFile.Set("")
		return
	}
	a.commitFiles = files
	a.outline.Set(buildOutline(files))
	// Open every directory so the selected file is visible; the user
	// can collapse from there, as in Rebased's Changes tree.
	var dirs []string
	for _, f := range files {
		parts := strings.Split(f.Path, "/")
		for depth := 1; depth < len(parts); depth++ {
			dirs = append(dirs, strings.Join(parts[:depth], "/"))
		}
	}
	a.outlineOpen.Replace(dirs...)
	if !slices.ContainsFunc(files, func(f git.FileChange) bool {
		return f.Path == a.selectedFile.Peek()
	}) {
		a.suppressTabOpen++
		a.selectedFile.Set("")
		a.suppressTabOpen--
	}
}

// loadDiff shows the selected file's content before/after the
// selected commit. An added file has an empty old side, a deleted
// file an empty new side; binary content says so instead of
// rendering garbage.
func (a *App) loadDiff() {
	commit := a.current()
	path := a.selectedFile.Peek()
	if a.compareKind != "" && a.activeEditorTab().kind == tabCompare {
		path = a.compareSelectedFile.Peek()
		for i := range a.compareFiles {
			if a.compareFiles[i].Path == path && a.repo != nil {
				a.loadCompareDiff(&a.compareFiles[i])
				return
			}
		}
		a.setDiffContent(surfMain, "", "", "")
		// No differing file selected: identical sides say so
		// instead of showing a blank diff.
		a.detailLine.Set(a.compareEmpty)
		return
	}
	var file *git.FileChange
	for i := range a.commitFiles {
		if a.commitFiles[i].Path == path {
			file = &a.commitFiles[i]
			break
		}
	}
	if a.repo == nil || commit.Hash == "" || file == nil {
		a.setDiffContent(surfMain, "", "", "")
		a.detailLine.Set("")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	oldText, newText := "", ""
	if len(commit.Parents) > 0 {
		oldPath := file.Path
		if file.OrigPath != "" {
			oldPath = file.OrigPath
		}
		content, _, err := a.repo.FileAt(ctx, commit.Parents[0], oldPath)
		if err != nil {
			a.errMsg.Set(err.Error())
			return
		}
		oldText = content
	}
	content, _, err := a.repo.FileAt(ctx, commit.Hash, file.Path)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	newText = content

	if len(oldText) > 4<<20 || len(newText) > 4<<20 {
		a.diff.Old.Reset("")
		a.diff.New.Reset("File too large for a text diff.\n")
		a.detailLine.Set(file.Path + "  too large")
		return
	}
	isImage, isBinary := a.setDiffContent(surfMain, file.Path, oldText, newText)
	kind := ""
	if isImage {
		kind = "  image"
	} else if isBinary {
		kind = "  binary"
	}
	a.detailLine.Set(fmt.Sprintf("%s  +%d −%d%s", file.Path, file.Added, file.Deleted, kind))
}

var (
	fill = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	// barWrap lets a toolbar/header row flow onto a second line
	// instead of clipping its trailing controls when its pane is
	// narrow (Mac check 2026-12-13: Log range/path filters and
	// the diff toolbar ran off their panes at default widths).
	// shrinky lets a control give up width down to its MinWidth.
	barWrap = s.Wrap(true)
	shrinky = s.Of(s.Shrink(1), s.MinWidth(0))
	muted   = s.TextColor(s.Palette.TextMuted)
	oneLine = s.SingleLine(true)
)

func (a *App) View() {
	// Write operations finish on goroutines; Post is how their
	// completion (reload, banner, re-enable) returns to this thread.
	a.post = ui.Current().Post
	a.uiCtx = ui.Current()
	// Path-arg launch loads the repo in NewApp, before post exists,
	// so load()'s startWatcher() no-ops there. Arm it now that the
	// UI thread is live; same-root calls are idempotent.
	a.startWatcher()
	// Shortcuts re-register when the keymap changes in Settings:
	// DynamicOn rebuilds this component, disposing the previous
	// Shortcut set. (Watch/Effect callbacks run outside the
	// component, where Shortcut panics.)
	ui.DynamicOn(a.keymapRev.Get, func(int) { a.registerShortcuts() })
	a.writeClipboard = ui.Current().WriteClipboardThen
	if a.readClipboard == nil {
		clipboard := ui.Current().Clipboard()
		a.readClipboard = clipboard.Text
	}
	a.applyTheme()
	a.restartAutoFetch()
	// Selecting a commit updates the Log tab's Changed Files +
	// Commit Details only; it never closes or replaces an open
	// diff/source tab (Rebased editor-tab model, editor.go).
	ui.Watch(func() string { return a.selected.Get() },
		func(hash, _ string) { a.loadCommitFiles(hash) })
	ui.Watch(a.fhSelected.Get, func(hash, prev string) {
		if hash != "" && hash != prev && a.fvMode.Peek() == fvHistory &&
			len(a.fvHistory.Peek()) > 0 {
			a.loadHistoryDiff()
		}
	})
	// The commit message is the active changelist's draft,
	// persisted as it is typed (the file is small; the watcher
	// ignores .git/headlane so this cannot self-trigger).
	ui.Watch(a.msg.Get, func(message, _ string) {
		if a.repo != nil && a.clLoadedFor == a.repo.Root {
			a.clState.SetMessage(a.clState.ActiveID, message)
			a.saveChangelists()
		}
	})
	// Single-click preview: selecting a changed file opens its
	// diff as a preview editor tab replacing the Log view;
	// selecting a commit's changed file does the same. Double-
	// click/Enter (OnActivate), Diff and ⌘D pin instead.
	ui.Watch(a.wdSelected.Get, func(path, _ string) {
		if path == "" || strings.HasPrefix(path, "cl:") ||
			strings.HasPrefix(path, "dir:") || a.suppressTabOpen > 0 {
			return
		}
		if _, ok := a.changeFor(path); ok {
			kind := int(git.WorkingUnstaged)
			if c, _ := a.changeFor(path); !hasUnstaged(c) && hasStaged(c) {
				kind = int(git.WorkingStaged)
			}
			a.openEditorTab(editorTab{kind: tabWorkingDiff, path: path,
				wdKind: kind, preview: true})
		}
	})
	ui.Watch(a.selectedFile.Get, func(path, _ string) {
		if path == "" || a.suppressTabOpen > 0 ||
			a.activeTab.Peek() != "log" {
			return
		}
		if slices.ContainsFunc(a.commitFiles, func(f git.FileChange) bool {
			return f.Path == path
		}) {
			a.openCommitDiff(a.selected.Peek(), path, true)
		}
	})
	ui.Watch(func() string {
		return a.selected.Get() + "\x00" + a.selectedFile.Get() +
			"\x00" + a.compareSelectedFile.Get()
	}, func(_, _ string) { a.loadDiff() })
	// Project tree single click: source preview tab. Directory
	// and root rows are not files and open nothing.
	ui.Watch(a.leaf.Get, func(path, _ string) {
		if !a.leafWatchArmed {
			a.leafWatchArmed = true
			return
		}
		if path == "" || a.suppressTabOpen > 0 || !a.isProjectFile(path) {
			return
		}
		a.openFilePreview(path)
	})
	// Diff options apply to every surface; registered once here
	// because no single diff surface is always mounted any more.
	ui.Watch(func() string {
		return a.diffInline.Get() + "\x00" + a.diffWS.Get() + "\x00" +
			fmt.Sprint(a.diffWrap.Get(), a.diffExpand.Get())
	}, func(_, prev string) {
		if prev != "" {
			a.applyDiffOptions(true)
		}
	})
	// The Branches popup opens with an empty search, as IntelliJ's does.
	ui.Watch(a.branchesOpen.Get, func(open, _ bool) {
		if open {
			a.branchQuery.Set("")
		}
	})
	// The rebase message editor writes back into its row as it is
	// typed; loading a row sets the editor to that row's text, so
	// the write-back is the same value.
	ui.Watch(a.rebaseMsg.Get, func(message, _ string) {
		for _, row := range a.rebaseRows.Peek() {
			if row.commit.Hash == a.rebaseSel.Peek() {
				row.message.Set(message)
			}
		}
	})
	// Changing the reflog ref reloads its entries.
	ui.Watch(a.reflogRef.Get, func(ref, prev string) {
		if ref != prev && a.reflogOpen.Peek() {
			a.refreshReflog()
		}
	})
	// Log filter edits search the full history (debounced).
	ui.Watch(func() string {
		return a.logQuery.Get() + "\x00" + a.logBranch.Get() + "\x00" +
			a.logAuthor.Get() + "\x00" + a.logDate.Get() + "\x00" +
			fmt.Sprint(a.logRegex.Get(), a.logCase.Get()) + "\x00" +
			a.logRange.Get() + "\x00" + a.logPath.Get()
	}, func(_, _ string) { a.scheduleFilterSearch() })
	// Editing the Push dialog's target recomputes what would be sent.
	ui.Watch(func() string {
		return a.pushRemote.Get() + "\x00" + a.pushBranch.Get()
	}, func(_, _ string) {
		if a.pushOpen.Peek() {
			a.refreshPushPreview()
		}
	})
	// Hand edits in the merge result move the conflict chunks;
	// highlights and the current-chunk clamp follow the text.
	ui.Watch(a.mergeCenter.Version, func(_, _ uint64) {
		if a.mergeOpen.Peek() {
			a.refreshMergeHighlights()
		}
	})
	// Layout, selection and tree leaf are remembered across
	// launches (gaps_ui.go), debounced into one settings write.
	ui.Watch(func() string {
		return fmt.Sprint(a.leftW.Get(), a.leftSplit.Get(), a.rightPct.Get(),
			a.detailPct.Get(), a.selected.Get(), a.leaf.Get(),
			a.leftTool.Get(), a.activeTab.Get(), a.branchesPane.Get(),
			a.branchesW.Get(), a.comparePct.Get(), a.commitGroupByDir.Get(),
			len(a.tabs.Get()))
	}, func(_, _ string) { a.scheduleWindowSave() })
	// Progressive Log loading on scroll (deepen7.go); the Load
	// more button remains as fallback.
	a.watchLogScroll()
	// Merge free-scroll sync poller runs only while the
	// three-pane editor is open (deepen7.go).
	ui.Watch(a.mergeOpen.Get, func(open, _ bool) {
		if open {
			a.startMergeScrollSync()
		} else {
			a.stopMergeScrollSync()
		}
	})
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		a.topBar()
		a.errorBanner()
		a.operationBanner()
		a.bisectBanner()
		a.advancedDialogs()
		a.branchDialogs()
		a.syncDialogs()
		a.stashDialogs()
		a.logDialogs()
		a.rebaseDialogs()
		a.mergeDialogs()
		a.settingsDialogs()
		a.aboutDialogs()
		a.remoteDialogs()
		a.changesDialogs()
		a.changelistDialogs()
		a.fileViewDialogs()
		a.projectDialogs()
		a.menuDialogs()
		a.commitDialog()
		a.commitOptionsDialogs()
		a.everydayDialogs()
		a.gapsDialogs()
		a.lastGapsDialogs()
		a.deepen2Dialogs()
		a.deepen3OpsDialogs()
		a.deepen4Dialogs()
		a.deepen5Dialogs()
		// No repository open is the welcome screen (recents,
		// Open…, Clone…), not an empty main page behind an
		// error banner.
		ui.Show(func() bool { return !a.opened.Get() }, a.welcomePanel)
		ui.Show(a.opened.Get, func() {
			ui.Row().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
				a.activityRail()
				// One left tool window at a time, or none when
				// collapsed; the editor area takes the rest.
				ui.Show(func() bool { return a.leftTool.Get() != "" }, func() {
					ui.Split(a.leftW, a.leftToolWindow, a.editorArea).
						Limits(ui.SplitLimits{FirstMin: 260, FirstMax: 640, SecondMin: 490}).
						Style(s.Grow(1), s.Height(s.Fill))
				}, func() {
					ui.Column().Style(s.Grow(1), s.Height(s.Fill)).Children(a.editorArea)
				})
			})
		})
		a.statusBar()
	})
}

// errorBanner is the empty/error state surface: not a repository,
// empty repository problems, git missing or failing. It never hides
// behind fake data.
func (a *App) errorBanner() {
	ui.Show(func() bool { return a.errMsg.Get() != "" }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center), barWrap,
			s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border),
			s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(a.errMsg).Style(s.FontSize(12), s.TextColor(s.Palette.Accent), s.Grow(1), shrinky)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.lt("Retry")).Key("retry").
				Disabled(func() bool { return a.busy.Get() }).OnClick(a.load)
		})
	})
}

var toolbarIcon = s.Of(s.Width(28), s.Height(28), s.Padding(0), s.BorderWidth(0),
	s.TextColor(s.Palette.TextMuted), s.Background(s.Palette.Surface), s.Hover(s.Background(s.Palette.Border)))

// Monochrome 16-point paths inherit the theme and disabled state.
func iconButton(path string) ui.Element {
	icon := ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" width="16" height="16"><path fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" d="` + path + `"/></svg>`))
	return ui.Button("").Style(toolbarIcon).Children(func() { ui.Icon(icon).Style(s.Width(16), s.Height(16)) })
}

func (a *App) topBar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(40), s.Padding(0, 10), s.Gap(8), s.Align(s.Center), barWrap,
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Button(func() string { return a.project.Get() + " ▾" }).Key("project").
			Label(func() string { return "Project " + a.project.Get() }).
			Tooltip(a.rootPath).Style(shrinky, s.BorderWidth(0), s.Background(s.Palette.Surface)).
			PopoverMenuButton(a.projectMenu, ui.PopoverMenuButtonOptions{})
		iconButton("M13 3L3 13M3 5v8h8").Key("update").Label("Update Project").Tooltip(a.L("Update Project…")).
			Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).OnClick(a.openUpdate)
		iconButton("M3 13L13 3M5 3h8v8").Key("push").Label("Push").Tooltip(a.L("Push…")).
			Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).OnClick(a.openPush)
		// The branch button is the Branches popup entry point, as in
		// Rebased/IntelliJ: click opens recent/local/remote branches,
		// each with its operations submenu.
		ui.Button(func() string { return "⎇ " + a.branchLabel.Get() + " ▾" }).Key("branch").
			Label(func() string { return "Branch " + a.branchLabel.Get() }).
			Style(shrinky, s.BorderWidth(0), s.Background(s.Palette.Surface)).
			Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
			PopoverMenuButton(a.branchesMenu, ui.PopoverMenuButtonOptions{Open: a.branchesOpen})
		ui.Box().Style(s.Grow(1), s.Basis(0), shrinky)
		iconButton("M11 6.5a4.5 4.5 0 1 1-9 0a4.5 4.5 0 1 1 9 0M10 10l4 4").Key("search").Label("Search commits").Tooltip(a.L("Search")).
			Disabled(func() bool { return !a.opened.Get() }).
			OnClick(a.focusLogSearch)
		ui.Button("⚙").Style(toolbarIcon, s.FontSize(16)).Key("settings").Label("Settings").Tooltip(a.L("Settings")).OnClick(a.openSettings)
	})
}

func panelHeader(title string, tools ...string) {
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 8), s.Gap(4), s.Align(s.Center), barWrap,
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, shrinky)
		ui.Box().Style(s.Grow(1))
		for _, tool := range tools {
			ui.Button(tool).Key(title + "-" + tool).Label(title + " " + tool).Style(shrinky)
		}
	})
}

// commitPanel is the Commit tool window: changelist-grouped
// Changes with staging checkboxes, Unversioned Files, the
// message draft and the Commit / Commit and Push… footer.
// Toolbar order follows IntelliJ's Commit tool window — Show
// Diff, Refresh, Add, Rollback, Stash Silently, Group by —
// with Stash/Unstash/Shelve/Unshelve/New Changelist in the
// overflow menu (and the Git menu). Clicking a file opens its
// diff as a preview editor tab; double-click pins it.
func (a *App) commitPanel() {
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(40), s.Padding(0, 8), s.Gap(4), s.Align(s.Center), barWrap,
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(a.L("Commit")).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, shrinky)
		})
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(34), s.Padding(0, 8), s.Gap(4), s.Align(s.Center), s.Background(s.Palette.Surface)).Children(func() {
			iconButton("M6 3L2 7l4 4M10 5l4 4-4 4M2 7h7M7 9h7").Key("commit-diff").Label("Show Diff").
				Tooltip("Show diff of the selected changed file (⌘D)").
				Disabled(func() bool {
					return a.busy.Get() || !a.opened.Get() ||
						len(a.tracked.Get())+len(a.untracked.Get()) == 0
				}).OnClick(a.showSelectedDiff)
			iconButton("M13 6a5.5 5.5 0 1 0 0 5M13 2v4H9").Key("Commit-↻").Label("Refresh changes").Tooltip(a.L("Refresh changes")).
				Disabled(func() bool { return a.busy.Get() }).OnClick(a.load)
			iconButton("M8 2v12M2 8h12").Key("commit-add").Label("Add to VCS").
				Tooltip("Add selected unversioned files to Git (all when none selected)").
				Disabled(func() bool {
					return a.busy.Get() || !a.opened.Get() ||
						len(a.untracked.Get()) == 0
				}).OnClick(a.addUnversioned)
			iconButton("M6 2L2 6l4 4M2 6h8a3.5 3.5 0 0 1 0 7H7").Key("commit-rollback").Label("Rollback").Tooltip(a.L("Rollback")).
				Disabled(func() bool {
					return a.busy.Get() || !a.opened.Get() ||
						len(a.rollbackTargetsForMenu()) == 0
				}).OnClick(a.rollbackFromMenu)
			iconButton("M8 2v7M5 6l3 3 3-3M2 10v3h12v-3").Key("commit-stash-silently").
				Label("Stash Silently").Tooltip(a.L("Stash Silently")).
				Disabled(func() bool {
					return a.busy.Get() || !a.opened.Get() ||
						len(a.tracked.Get())+len(a.untracked.Get()) == 0 ||
						a.opState.Get() != "" || a.conflictCount() > 0
				}).OnClick(a.doStashSilently)
			iconButton("M2 3h4v4H2zM9 4h5M9 7h5M4 7v5h3M9 11h5M9 14h5").Key("commit-group-by").
				Label("Group changes by").Tooltip(a.L("Group changes by")).
				PopoverMenuButton(a.commitGroupMenu, ui.PopoverMenuButtonOptions{})
			iconButton("M3 8h.5M8 8h.5M13 8h.5").Key("commit-more").Label("More commit actions").Tooltip(a.L("More commit actions")).
				PopoverMenuButton(a.commitMoreMenu, ui.PopoverMenuButtonOptions{})
		})
		a.crlfBanner()
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 8), s.MinHeight(28), s.Align(s.Center), barWrap).Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("Changes  %d files", len(a.tracked.Get()))
			}).Style(s.FontSize(12), s.FontWeight(s.Bold))
			ui.Box().Style(s.Grow(1))
			ui.Text(func() string {
				return fmt.Sprintf("%d modified", len(a.tracked.Get()))
			}).Style(s.FontSize(11), muted)
		})
		ui.List(a.clRows, func(r changeRow) string { return r.key() },
			func(r changeRow, row ui.ListRow) {
				if r.dir != "" {
					ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text("▾ "+r.dir).Style(s.FontSize(11), s.FontWeight(s.Bold),
							muted, oneLine, s.Grow(1))
						ui.Text(fmt.Sprintf("%d", r.count)).Style(s.FontSize(11), muted)
					})
					return
				}
				if r.header {
					list := r.list
					row.Element().ContextMenu(a.changelistHeaderMenu(list)).OnDrop(func(paths []string, _ ui.Point) { a.dropOnChangelist(paths, list.ID) })
					ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
						s.Background(s.Palette.Surface)).Children(func() {
						ui.Text(func() string {
							name := list.Name
							if list.ID == a.clState.ActiveID {
								name += " (active)"
							}
							return fmt.Sprintf("%s  %d file(s)", name, r.count)
						}).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, s.Grow(1))
						ui.Show(func() bool { return list.ID != a.clState.ActiveID }, func() {
							ui.Button(a.L("Set Active")).Key("cl-active-" + list.ID).
								Label("Set changelist " + list.Name + " active").
								Disabled(func() bool { return a.busy.Get() }).
								OnClick(func() { a.setActiveChangelist(list.ID) })
						})
					})
					return
				}
				c := r.change
				// Selecting the row opens its diff as a preview
				// editor tab; right-click carries Show Diff,
				// Stage/Unstage, Move to Changelist, Shelve and
				// Rollback… (changes.go).
				row.Element().ContextMenu(a.changeMenu(c))
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
					label := "Stage " + c.Path
					if c.PartiallyStaged() {
						label = "Partially staged " + c.Path + " — check to stage the rest"
					}
					if c.Conflicted() {
						label = "Mark resolved " + c.Path
					}
					ui.CheckboxState(a.checkedSignal(c.Path), "").Label(label).
						Disabled(func() bool {
							return a.busy.Get() ||
								(c.Conflicted() && a.opState.Get() == "")
						}).
						OnClick(func() { a.toggleStage(c) })
					ui.Text(func() string {
						label := c.Path
						if sub, ok := a.submodulePaths[c.Path]; ok {
							label += " (submodule, " + submoduleState(sub) + ")"
						}
						if c.PartiallyStaged() {
							label += "  ◐"
						}
						return label
					}).Style(s.FontSize(12), oneLine, s.Grow(1))
					if c.Conflicted() {
						ui.Button(a.L("Resolve…")).Key("resolve-" + c.Path).
							Label("Resolve conflict " + c.Path).
							Disabled(func() bool { return a.busy.Get() }).
							OnClick(func() { a.openMerge(c.Path) })
					}
					ui.Text(string(c.Code())).Style(s.FontSize(11), s.FontWeight(s.Bold),
						s.TextColor(s.Palette.Accent))
				})
			}).RowHeight(24).Select(a.wdSelected).SelectMany(a.wdMany).
			OnActivate(func(r changeRow) {
				if !r.header && r.dir == "" {
					a.openWorkingDiff(r.change.Path)
				}
			}).
			DragRows(a.clDragRows).DragLabel(func(rows []int) string { return fmt.Sprintf("%d file(s)", len(a.clDragPaths(rows))) }).
			Label("Changed files").Style(s.Grow(1), s.Width(s.Fill))
		ui.Text(func() string {
			return fmt.Sprintf("Unversioned Files  %d", len(a.untracked.Get()))
		}).Style(s.FontSize(12), muted, s.Padding(0, 8))
		ui.List(a.untracked, func(c git.Change) string { return c.Path },
			func(c git.Change, row ui.ListRow) {
				row.Element().ContextMenu(a.changeMenu(c))
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
					// Checking an unversioned file adds it; it then
					// moves up into Changes as a staged addition.
					ui.CheckboxState(a.checkedSignal(c.Path), "").Label("Stage " + c.Path).
						Disabled(func() bool { return a.busy.Get() }).
						OnClick(func() { a.toggleStage(c) })
					ui.Text(c.Path).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text("?").Style(s.FontSize(11), s.FontWeight(s.Bold), muted)
				})
			}).RowHeight(24).Select(a.wdSelected).SelectMany(a.wdMany).
			OnActivate(func(c git.Change) { a.openWorkingDiff(c.Path) }).
			Label("Unversioned files").Style(s.Height(96), s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 12)).Children(func() {
			ui.Checkbox(a.optAmend, a.L("Amend")).Label("Amend last commit").Disabled(a.busy.Get).OnClick(a.toggleAmend)
			ui.Box().Style(s.Width(10))
			ui.Text(func() string { _, reason := a.commitState(); return reason }).Style(s.FontSize(11), muted, oneLine, s.Grow(1), shrinky)
		})
		a.msgEl = ui.TextArea(a.msg)
		a.msgEl.Placeholder("Commit message").Label("Commit message").
			Style(s.Height(s.Percent(27.4)), s.MinHeight(72), s.Margin(0, 14))
		ui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Gap(4), s.Align(s.Center), barWrap).Children(func() {
			ui.PrimaryButton(a.L("Commit")).Key("commit").Style(shrinky, s.Padding(6, 8)).
				Disabled(func() bool { ok, _ := a.commitState(); return !ok }).
				OnClick(a.doCommit)
			ui.Button(a.L("Commit and Push…")).Key("commit-push").Style(shrinky, s.Padding(6, 8)).
				Disabled(func() bool { ok, _ := a.commitState(); return !ok }).
				OnClick(a.doCommitAndPush)
			ui.Box().Style(s.Grow(1), s.Basis(0))
			ui.Button("⚙").Key("commit-gear").Label("Commit options").Style(toolbarIcon, s.FontSize(16)).
				Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
				OnClick(a.openCommitOptions)
		})
	})
}

// treeNode is one project-tree row: the repository root, a directory,
// or a file. Path is repository-relative (the root's is the project
// name) and doubles as the row key.
type treeNode struct {
	path string
	name string
	kids []treeNode
}

// buildTree nests tracked files plus untracked paths under the
// project root, directories before files at each level.
func buildTree(project string, files []string, untracked []git.Change) []treeNode {
	paths := slices.Clone(files)
	for _, c := range untracked {
		if !slices.Contains(paths, c.Path) {
			paths = append(paths, c.Path)
		}
	}
	slices.Sort(paths)
	root := treeNode{path: project, name: project}
	for _, p := range paths {
		insertPath(&root, p)
	}
	sortTree(root.kids)
	return []treeNode{root}
}

func insertPath(parent *treeNode, path string) {
	parts := strings.Split(path, "/")
	node := parent
	for i, part := range parts {
		childPath := strings.Join(parts[:i+1], "/")
		idx := slices.IndexFunc(node.kids, func(n treeNode) bool { return n.path == childPath })
		if idx < 0 {
			node.kids = append(node.kids, treeNode{path: childPath, name: part})
			idx = len(node.kids) - 1
		}
		node = &node.kids[idx]
	}
}

func sortTree(nodes []treeNode) {
	slices.SortStableFunc(nodes, func(x, y treeNode) int {
		xDir, yDir := len(x.kids) > 0, len(y.kids) > 0
		if xDir != yDir {
			if xDir {
				return -1
			}
			return 1
		}
		return strings.Compare(x.name, y.name)
	})
	for i := range nodes {
		sortTree(nodes[i].kids)
	}
}

// projectTree is the Project tool window: the repository tree
// with status badges. Single-click a file opens its source as a
// preview editor tab (leaf watch in View); double-click pins it.
// Header tools are real: New… (tree ops at the root), Refresh,
// Collapse All. Expansion survives tool-window switches.
func (a *App) projectTree() {
	if len(a.treeExpanded.PeekKeys()) == 0 {
		expanded := []string{a.project.Peek()}
		if roots := a.treeRoots.Peek(); len(roots) > 0 {
			for _, kid := range roots[0].kids {
				if len(kid.kids) > 0 {
					expanded = append(expanded, kid.path)
				}
			}
		}
		a.treeExpanded.Replace(expanded...)
	}
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 8), s.Gap(4),
			s.Align(s.Center), barWrap,
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(a.L("Project")).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine, shrinky)
			ui.Box().Style(s.Grow(1), s.Basis(0), shrinky)
			ui.Button("+").Key("project-new").Label("New file or directory").Style(shrinky).
				Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
				OnClick(func() { a.openTreeOps("", true) })
			ui.Button("↻").Key("project-refresh").Label("Refresh project tree").Style(shrinky).
				Disabled(func() bool { return a.busy.Get() }).OnClick(a.load)
			ui.Button("—").Key("project-collapse").Label("Collapse All").Style(shrinky).
				OnClick(func() { a.treeExpanded.Replace(a.project.Peek()) })
		})
		ui.Tree(a.treeRoots, func(n treeNode) string { return n.path },
			func(n treeNode) []treeNode { return n.kids },
			func(n treeNode, row ui.TreeRow) {
				isFile := len(n.kids) == 0 && n.path != a.project.Peek()
				if isFile {
					row.Element().ContextMenu(a.fileMenu(n.path, false))
				} else if n.path == a.project.Peek() {
					// The root is the repository directory itself.
					row.Element().ContextMenu(a.dirMenu(""))
				} else {
					row.Element().ContextMenu(a.dirMenu(n.path))
				}
				label := n.name
				if isFile {
					label = fileGlyph(n.name) + " " + n.name
				}
				if badge := a.badges[n.path]; badge != "" {
					label += "   " + badge
				}
				ui.Text(label).Style(s.FontSize(12), oneLine)
			}).Select(a.leaf).
			OnActivate(func(n treeNode) {
				if len(n.kids) == 0 && n.path != a.project.Peek() {
					a.openFile(n.path)
				}
			}).
			Expanded(a.treeExpanded).
			Label("Project files").Style(s.Grow(1), s.Width(s.Fill))
	})
}

// fileGlyph is the project tree's file-type mark.
func fileGlyph(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".go", ".rs", ".c", ".h", ".cpp", ".java", ".js", ".ts",
		".py", ".rb", ".swift", ".kt", ".sh":
		return "ƒ"
	case ".md", ".txt", ".rst":
		return "≡"
	case ".json", ".yaml", ".yml", ".toml", ".xml", ".ini":
		return "⚙"
	case ".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp":
		return "▦"
	}
	return "·"
}

// isProjectFile reports whether path is a file row in the
// project tree (not a directory, not the root).
func (a *App) isProjectFile(path string) bool {
	var walk func(nodes []treeNode) bool
	walk = func(nodes []treeNode) bool {
		for _, n := range nodes {
			if n.path == path {
				return len(n.kids) == 0 && n.path != a.project.Peek()
			}
			if walk(n.kids) {
				return true
			}
		}
		return false
	}
	return walk(a.treeRoots.Peek())
}

func (a *App) logPanel() {
	rows := ui.NewMemoFunc(a.displayRows, nil)
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		a.logToolbar()
		ui.Show(func() bool {
			return a.repo != nil && len(a.commits.Get()) == 0
		}, func() {
			ui.Text(a.lt("No commits yet")).Style(s.FontSize(12), muted, s.Padding(8, 10))
		})
		ui.Show(func() bool {
			return a.repo != nil && len(a.commits.Get()) > 0 &&
				a.logFilterActive() && len(a.filtered()) == 0
		}, func() {
			ui.Text(a.lt("No commits match the filters")).
				Style(s.FontSize(12), muted, s.Padding(8, 10))
		})
		cols := []ui.TableColumn{
			// Width auto-fits the lane count on load (tableLayout);
			// bounds keep Description usable at any branch count.
			{Title: "Graph", Width: graphColumnWidth(a.graphLayout.Lanes),
				MinWidth: 36, MaxWidth: 240},
			{Title: "Description", Sortable: true},
			{Title: "Author", Width: 110, Sortable: true},
			{Title: "Date", Width: 130, Sortable: true},
		}
		logTable := ui.Table(rows, func(r logRow) string { return r.commit.Hash }, cols,
			func(r logRow, col int) {
				c := r.commit
				switch col {
				case 0:
					a.graphCell(r)
				case 1:
					ui.Text(func() string {
						_ = a.presRev.Get()
						return a.description(c)
					}).Style(s.FontSize(12), oneLine)
				case 2:
					ui.Text(func() string {
						_ = a.presRev.Get()
						author := config.FormatAuthor(c.Author, c.AuthorEmail,
							a.settings.AuthorDisplay)
						if badge := c.SignatureBadge(); badge != "" {
							return badge + " " + author
						}
						return author
					}).Style(s.FontSize(12), oneLine)
				case 3:
					ui.Text(func() string {
						_ = a.presRev.Get()
						return config.FormatDate(c.Date, time.Now(),
							a.settings.DateFormat)
					}).Style(s.FontSize(12), muted, oneLine)
				}
			}).Sort(a.sort).SelectMany(a.selectedMany).Select(a.selected).
			CellMenu(a.logMenu).RowHeight(float32(a.d5s().settings.RowHeight())).
			Columns(a.tableLayout).
			RowLabel(func(r logRow) string { return r.commit.Subject }).
			Label("Commit log").Style(s.Grow(1), s.Width(s.Fill))
		// Progressive paging: TrackScroll on the rows list makes
		// scroll position reactive (deepen7.go watchLogScroll);
		// the button below stays as explicit fallback.
		if logTable.Rows != nil {
			logTable.Rows.TrackScroll(a.logScroll)
		}
		ui.Show(func() bool {
			return a.logHasMore.Get() && !a.logFilterActive()
		}, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Align(s.Center),
				s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
				ui.Button(func() string {
					return fmt.Sprintf("Load more commits (%d of %d loaded)",
						len(a.rawCommits), a.logTotal.Get())
				}).Key("log-load-more").Label("Load more commits").
					Disabled(func() bool { return a.busy.Get() }).
					OnClick(a.loadMoreLog)
			})
		})
	})
}

// description prefixes the subject with branch/tag labels from git's
// decoration, the way the Log shows where branches point. Ref
// labels honour the CompactRefs presentation setting.
func (a *App) description(c git.Commit) string {
	var labels []string
	if c.StashRef != "" {
		labels = append(labels, c.StashRef)
	}
	for _, ref := range strings.Split(c.Refs, ", ") {
		ref = strings.TrimPrefix(ref, "HEAD -> ")
		if ref == "" || ref == "HEAD" {
			continue
		}
		labels = append(labels, a.d5s().settings.RefLabel(
			config.CompactRefLabel(ref, a.settings.CompactRefs)))
	}
	if len(labels) == 0 {
		return c.Subject
	}
	return strings.Join(labels, "  ") + "  " + c.Subject
}

// outlineNode is one Changes-outline row: a directory grouping the
// selected commit's files, or a file with its line counts.
type outlineNode struct {
	path string
	name string
	file *git.FileChange // nil for directories
	kids []outlineNode
}

func buildOutline(files []git.FileChange) []outlineNode {
	var roots []outlineNode
	for i := range files {
		parts := strings.Split(files[i].Path, "/")
		nodes := &roots
		for depth, part := range parts {
			path := strings.Join(parts[:depth+1], "/")
			idx := slices.IndexFunc(*nodes, func(n outlineNode) bool { return n.path == path })
			if idx < 0 {
				*nodes = append(*nodes, outlineNode{path: path, name: part})
				idx = len(*nodes) - 1
			}
			if depth == len(parts)-1 {
				(*nodes)[idx].file = &files[i]
			}
			nodes = &(*nodes)[idx].kids
		}
	}
	return roots
}

func (a *App) statusBar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 10), s.Gap(14), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Text(func() string { return "⎇ " + a.branchLabel.Get() }).Style(s.FontSize(11), oneLine, shrinky)
		ui.Text(func() string {
			return fmt.Sprintf("%d modified · %d unversioned",
				len(a.tracked.Get()), len(a.untracked.Get()))
		}).Style(s.FontSize(11), muted, oneLine, shrinky)
		ui.Text(func() string {
			commits := a.commits.Get()
			for i, c := range commits {
				if c.Hash == a.selected.Get() {
					if a.logHasMore.Get() {
						return fmt.Sprintf("selected commit %d · %d of %d commits loaded", i+1, len(a.rawCommits), a.logTotal.Get())
					}
					return fmt.Sprintf("selected commit %d / %d commits", i+1, len(commits))
				}
			}
			return fmt.Sprintf("%d commits", len(commits))
		}).Style(s.FontSize(11), muted, oneLine, shrinky)
		ui.Show(func() bool { return a.stashCount.Get() > 0 }, func() {
			ui.Text(func() string {
				return fmt.Sprintf("%d stash(es)", a.stashCount.Get())
			}).Style(s.FontSize(11), muted, oneLine, shrinky)
		})
		ui.Show(func() bool { return a.subSummary.Get() != "" }, func() {
			ui.Text(a.subSummary).Style(s.FontSize(11), muted, oneLine, shrinky)
		})
		ui.Show(func() bool { return a.lfsSummary.Get() != "" }, func() {
			ui.Text(a.lfsSummary).Style(s.FontSize(11), muted, oneLine, shrinky)
		})
		ui.Text(a.syncLabel).Style(s.FontSize(11), muted, oneLine, shrinky)
		ui.Show(func() bool { return a.watchNote.Get() != "" }, func() {
			ui.Text(a.watchNote).Style(s.FontSize(11), muted, oneLine, shrinky)
		})
		ui.Text(a.opStatus).Style(s.FontSize(11), s.TextColor(s.Palette.Accent), oneLine, s.Grow(1), shrinky)
		ui.Box().Style(s.Grow(1))
		ui.Text(func() string {
			if a.headShort.Get() == "" {
				return a.project.Get()
			}
			return a.project.Get() + " · HEAD " + a.headShort.Get()
		}).Style(s.FontSize(11), muted, oneLine, shrinky)
	})
}
