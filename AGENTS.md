# Headlane — agent notes

## Product definition (do not drift)

Rebased's Git operations and page functions are the ones YiYi likes
most; Rebased is memory-heavy because it is an IntelliJ-platform port.
Headlane redoes that exact operation/page experience lightweight and
native. **If operations or page functions differ from Rebased, it is
not worth doing.** Rebased parity is the product definition, not a
reference. Before inventing any UX, check what Rebased does and match
it; a deliberate difference needs YiYi's explicit OK.

**Rebased's structure is the yardstick; Arbor is not a reference.**
YiYi's 2026-12-13 verdict: the page had followed Arbor (Commit and
Project stacked in one left column, Log permanently beside a
squeezed inspector diff) and was not Rebased restored. The frame
now follows Rebased/IntelliJ (docs/entry-points.md is the map):
top bar project menu, branch widget, Update Project… / Push…,
Search, Settings; rail switching ONE left tool window at a time
(Project or Commit, click again to collapse; Log at the bottom
returns to the Log tab); the main editor area is editor tabs —
Log permanent and default (Branches pane | Commits graph |
Changed Files over Commit Details), diff/source/compare/merge
tabs replacing it full-area. Single click opens a preview tab
(italic, replaced by the next preview); double-click/Enter,
Diff, ⌘D and context-menu Open/Show Diff pin. Selecting a
commit updates Changed Files + Details only and never closes a
diff tab. Do not reintroduce stacked tool windows, a permanent
inspector, or dead rail buttons.

## Stack decisions

- Go + MyGo native UI. **MyGo 1.0 latest directly** (v1.0.0-beta.11
  at scaffold time), not pinned to v0.11.1. The 1.0 UI is retained
  and signal-based: view funcs run once, state lives in
  `*ui.Signal`, styles via package `style`. `mygo migrate-ui` exists
  for pre-1.0 code; the main page was already migrated by hand.
- Git engine: pure Go calling the system `git` CLI (plumbing, `-z`
  parsing, streaming reads). No go-git: merge/rebase/stash/hooks/
  credentials/LFS compatibility only holds with real git.
- Arbor (Rust + Swift predecessor) code does not carry over, and
  its page structure is explicitly NOT a reference (see above);
  only its operation rules and tests carry.

## Icon

B shape: main lane on the left, branch curving back to merge, and the
short lane segment + node at bottom right — YiYi explicitly wants
that segment kept. Light: GitHub Light (`#f6f8fa` / `#1f2328` /
`#cf4a32`). Dark: GitHub Dark (`#161b22` / `#c9d1d9` / `#e5534b`).
Git tools are for programmers: no cream consumer palette (that is
Xiaomu's), and no pure-black/white/vivid-orange either — too harsh.

## Working rules

- Self-review the diff before pushing; do not push blindly.
- State unverified things plainly. The Linux VM cannot run the
  desktop GUI: Mac scroll feel, split dragging, diff look and icon
  glyphs are YiYi's real-device check, never claim them verified.
- Merge tool is done: Conflicts dialog (Accept Yours/Theirs/
  Merge… per file) from the operation banner and Resolve… on a
  conflicted Changes row; three editor.View panes (left stage 2,
  center editable result with markers, right stage 3), chunk
  accept left/right/both, unresolved count, Apply writes
  atomically + stages and refuses leftover markers without an
  explicit confirm, Cancel writes nothing, accept-side confirms
  naming both sides. Side labels name the real branch/commit;
  rebase labels state stage 2 is onto and stage 3 is the replayed
  commit. Binary/symlink/gitlink/deleted-side/>4MB conflicts are
  side-choice only with the reason shown. MyGo beta.11 editor has
  ScrollTo/SetScrollY but no scroll-change callback, so free
  scrolling is NOT mirrored across panes — Next/Previous Conflict
  scrolls all three. (Search/settings/remotes/stash-in-Log are done: Log toolbar Branch/User/Date filters + text search (Cmd/Ctrl+F focuses; filtered graph is nodes-only), Settings persists update-method default + protected branches (warn inside force-push/hard-reset/delete/interactive-rebase confirms) to OS config dir headlane/settings.json (HEADLANE_CONFIG overrides; corrupt=defaults; atomic save), identity read-only, Define Remote from Push no-remote state and Settings (optional fetch, duplicate verbatim, Push reopens), Delete Remote Branch in remote submenu (confirmed, protected warning), stash rows in Log above base with StashRef label, parents trimmed to base, Apply/Pop/Drop context menu re-resolving ref by hash.) (Branches popup is done: top-bar branch button ->
  PopoverMenuButton with search field, Recent/Local/Remote sections,
  per-branch submenu; merge/rebase conflicts leave a Continue/Abort
  banner, Mark as Resolved on the conflicted checkbox.
  Compare with Current and Show Diff with Working Tree are done
  in the same submenu (local and remote): read-only compare
  editor tab like Compare with Local, tip-against-tip (not
  merge-base — that would hide the current branch's post-fork
  changes) with only-in-each commit counts, working-tree form
  includes uncommitted/untracked; ✕ Compare closes the tab,
  deleting the compared branch ends it quietly.)
  (Push…/Update Project… dialogs and Fetch are done: editable
  remote/target, ahead-commit list, explicit set-upstream checkbox,
  Push Tags none/all/current, Force Push… = --force-with-lease
  behind a warning confirm, Commit and Push… routes through the
  Push dialog with committed-but-not-pushed honesty, Update offers
  merge/rebase remembered for the session, dirty trees are warned
  about and refused by git verbatim — never silently stashed.
  Push-rejected Update-and-retry is done, see everyday bundle below.) (Stash/Unstash are done: Commit tool-window overflow entry points
  Stash Changes… with message / Keep
  index / Include untracked, Unstash Changes… with stack list,
  files preview, Pop / Reinstate index / As new branch /
  Drop… / Clear… confirms; conflicting pop keeps the entry and
  says so; stash/unstash refused mid-merge/rebase; status bar
  counts stashes. Stash Silently is done, see below; stash entries in the Log are.) (Log commit context menu is done: Table.CellMenu +
  SelectMany multi-select; checkout revision with detached confirm,
  new branch/tag from a commit, cherry-pick/revert multi in
  application order with mainline-parent dialog for a merge commit,
  reset soft/mixed/hard/keep with preview counts, compare with
  local as an editor tab, HEAD message amend via
  commit --amend --only so staged work is never swept in, copy
  revision number via the clipboard. Cherry-pick/revert conflicts
  join merge/rebase in OperationState and the Continue/Abort
  banner; Continue on an already-applied pick skips it. Mutating
  menu items disable mid-operation with the reason. Rewording a
  non-HEAD commit routes to interactive rebase reword; engine RewordCommit also exists.) (Branch graph lanes are done: internal/graph assigns
  lanes, internal/ui/graph.go paints them with Box().Draw +
  Painter paths; Log loads all branches/remotes/tags + HEAD in
  --topo-order, HEAD lane reserved leftmost, edges hidden when a
  sort order puts parents above children.) (File watcher + Log
  pagination are done: internal/watch fsnotify, 250ms debounce,
  ignored-dir skipping, 4096-dir cap, .git noise filtering;
  ui/watch.go queues refreshes while an operation runs or a dialog
  is open, worktree = status-only reload, .git = full reload,
  selection/draft/paged depth preserved, watcher failure = status
  note + manual refresh. Log loads first 500 commits, Load more
  appends pages (MyGo Table has no scroll position — explicit
  button, not scroll paging), lanes recomputed over the cumulative
  list; Log filters search full history via SearchLog, author
  dropdown lists loaded-page authors only. 50k-commit probe in
  internal/git/probe_test.go behind HEADLANE_PROBE=1: first page
  ~610ms on the Linux VM, no commit-graph/index.)
- Commit diff + Rollback + partial staging are done:
  selecting a Changes/Unversioned row opens its diff as a
  preview editor tab (Unstaged Index→Working Tree / Staged
  HEAD→Index, labelled; double-click/Diff/⌘D pins, ✕ closes
  back to the previous tab); hunk
  stage/unstage/discard and gutter line-selection stage/unstage
  via generated patches + git apply --cached/--reverse with
  diff fingerprints (stale diff refuses), mixed checkbox =
  partially staged; whole-file only for new/deleted/rename/mode/
  binary/>4MiB/untracked/conflicted, reason shown; line-level is
  one side at a time, no line discard, no-trailing-newline hunks
  refuse line edits. Rollback… on row context menu (multi-select)
  confirms with per-file list, irreversible, no safety stash;
  untracked deletion only via its own unchecked-by-default box;
  conflicted and mid-operation rollback refuse. Watcher refresh
  reloads the open diff or closes it when the file goes clean.
- Blame/Annotate + File History are done: file editor tab
  (project-tree click preview / double-click pin, context menus,
  outline Annotate/History at the selected revision, working-diff
  header buttons); git/blame.go --line-porcelain -M -C (rename
  following, uncommitted lines, -w toggle, binary/>4MiB guards),
  annotation grouped by commit with age shading, click selects the
  Log commit; history is log --follow -M + numstat with per-version
  diff, compare-with-local, mark-base two-version compare, and
  Get This Version (RestoreFile atomic, confirm names the loss).
  Loads are async with cancellation + generation guard; watcher
  refreshes worktree views. MyGo beta.11 editor gutter has no text
  column, so annotate is a line list (no syntax highlighting,
  long lines truncate) — the plain viewer keeps the editor.
- Clone/Open/Recent + Git menu + shortcuts are done: no-arg launch
  is the welcome screen (recents persisted in settings.json, cap
  12, missing entries greyed with remove, File > Open Recent,
  top-bar project menu); Open… dialog (path + native folder
  picker via MyGo Dialog.Open Directory, injectable for tests)
  with Create Git Repository offer for plain folders; Clone…
  dialog (URL/parent/name/branch/shallow+depth, streamed
  progress, cancel cleans the partial destination, URL flag
  injection refused, non-empty destination refused, credentials
  via system helper/SSH with GIT_TERMINAL_PROMPT=0). Switching
  projects resets all per-repo state (selection/draft/filters/
  compare/file views/watcher/dialogs). Native menu bar
  File/Edit/Git/View/Window/Help via MyGo App.SetMenu, rebuilt
  on state fingerprint change; IntelliJ VCS shortcuts
  (CmdOrCtrl+K/+Alt+K/+T/+Shift+K/+Alt+Z, Alt+`, Alt+9/0, +F,
  +O, Settings) registered in-window too; Commit… (⌘K) opens
  the commit dialog (panel state reused; Alt+0 Show Commit
  Window focuses the panel message field), Git Operations
  popup is a dialog list. No keymap customization, no
  Next/Previous Change, no unshallow, no hosting-account
  browsing — audit marks shortcuts/shallow 浅.
- Changelists + Shelve/Unshelve are done (both 浅 in the audit):
  grouping persists in .git/headlane/changelists.json (per
  worktree, watcher ignores .git/headlane), new changes join the
  active list, per-list message drafts persist as typed, Commit
  takes the active list's checked files only via a temp index
  copy (other lists stay staged, partial staging preserved,
  real index untouched on hook failure). Shelves are patch +
  untracked copies in .git/headlane/shelves/<id>/; shelving
  clears the tree via Rollback after the shelf is written,
  unshelve is git apply --3way (arrives staged — documented
  difference), conflicts keep the shelf, delete is confirmed
  (no reflog behind a shelf). Shelve Silently in the row menu.
- Smart Checkout + Commit options are done: every checkout
  entry (local/remote/new-branch/revision) pre-checks
  CheckoutConflicts and opens the IntelliJ dialog naming
  blocking files; Smart = stash --include-untracked, checkout,
  apply --index, entry dropped only after clean reapply
  (identical untracked copies count as restored), every failure
  keeps and names the stash; Force = switch -f behind a second
  confirm naming files. Commit gear: Amend via
  CommitScopedWithOptions temp index (partial staging and other
  changelists preserved, message-only amend allowed, pushed
  warning), author override validated, sign-off, signing
  tri-state from commit.gpgsign (override persisted only when
  deviating), --no-verify warned and never persisted/reset
  after commit, message history + commit.template. Author/
  sign-off/signing persist in settings.json.
- Diff depth is done (audit: side-by-side/whitespace 有*,
  editable/apply-chunk 浅): one shared options bar
  (ui/diffbar.go) over commit/compare, working-tree and
  file-history diffs — DiffSplit+Connectors, Inline
  Word/Char/None, whitespace Show/-w/-b (git/difftext.go LCS
  alignment, original text shown; partial staging and editing
  disabled while whitespace is ignored, never patch from a
  whitespace-blind diff), Wrap, All-context, F7/Shift+F7
  next/previous change; options persist in settings.json.
  PNG/JPEG/GIF image diff side-by-side/swipe/onion with
  dimensions+sizes (WebP/BMP placeholder says so). Unstaged
  local side editable with Save: disk-changed refusal, unsaved
  edit never clobbered by watcher/refresh, symlink not
  editable, HunkActions Revert/Keep on the buffer.
- Keep changes small and scoped to what was asked.

- Packaging + update check are done (audit: both 浅):
  mygo.json (name/slug/identifier me.arixbit.headlane/icon
  resources/icon-light.png/main cmd/headlane, macos
  signingIdentity "-" ad-hoc, linux webview false) +
  scripts/release.sh + Makefile drive `mygo build` for
  darwin/universal, windows/amd64, linux/amd64+arm64,
  collect dist/release/ + SHA256SUMS, smoke-test
  --version. Signing stance is YiYi's: NO paid Apple
  Developer $99, no Windows certificate, no notarization —
  ad-hoc/unsigned with Gatekeeper （仍要打开/xattr) and
  SmartScreen instructions in docs/releasing.md; never
  propose paid signing. internal/version is the single
  version source (ldflags via MYGO_LDFLAGS + `mygo build
  -version` from the script; a test pins mygo.json to the
  source default); --version/--help exit before any window.
  internal/update checks GitHub Releases latest, Help >
  Check for Updates… / About + Settings entry, report-only
  (opens release page, no silent install). dmg/signing need
  a Mac, NSIS installer needs Windows/makensis; elsewhere
  the script zips and says what was skipped. PNG icon still
  not in the GitHub repo (connector cannot push binaries) —
  release builds fail early with that reason until YiYi
  pushes it. No CI workflow file in repo (connector cannot
  push workflows either).
- Submodules + Worktrees + LFS + Bisect + Reflog + Patch are done
  (audit: submodule/worktree/bisect/reflog/patch 有*, LFS 浅;
  denominator 112→116 because those four were previously excluded
  as Rebased-side-unverified and are now counted against current
  IntelliJ/standard git behavior, Rebased side still noted
  unverified; sparse/partial clone remains 未核实/undone):
  git/submodule.go (status merge of .gitmodules + index gitlink +
  submodule-status prefix, init/update/sync/add/remove, recursive;
  opening a repo never auto-inits, production never sets
  protocol.file.allow; remove = deinit + git rm, .git/modules
  retained, staged), git/worktree.go (porcelain -z list,
  add existing/new/detached, remove refuses main/current in the
  engine, locked+force = double --force, lock/unlock, prune
  dry-run; changelist/shelve .git/headlane per-worktree isolation
  is test-verified), git/lfs.go (git-lfs detection, .gitattributes
  patterns, bounded pointer scan, pull/fetch/prune; missing tool
  is an honest disabled state with install hint; WorkingDiff
  LFSPointer makes hunk ops and the editable side refuse pointer
  files), git/bisect.go (start refuses dirty tree/op-in-progress,
  good/bad/skip, first-bad, reset; NO bisect run — no arbitrary
  command execution from the GUI), git/reflog.go (HEAD/branch,
  expiry line, recovery via existing checkout/reset/cherry-pick),
  git/patch.go (format-patch single/range incl. root, working
  patch incl. untracked/binary, check, apply --3way/--index via
  stdin, clipboard + file). UI in ui/advanced.go +
  advanced_patch.go: Git menu + ops popup entries, dialogs stay
  open across ops with refreshed lists and streamed progress,
  bisect banner beside the operation banner, status-bar
  submodule/LFS summaries, commit-panel submodule markers.
  Engine gotchas found by tests: `git submodule init` has no
  --recursive (recursive init walks checked-out submodules,
  depth-capped); `format-patch <root>^!` patches the wrong commit
  (use parent..hash / --root).

- Everyday gaps bundle is done (audit: 116 items, 64 有*/31 浅/21 没有):
  git/ignore.go (IgnoreChoices exact/basename/extension/dir, root +
  parent .gitignore, glob-escaped literals; CheckIgnore via
  check-ignore -v -z --no-index --stdin + tracked check so a
  tracked file matching a pattern reports not-ignored with the rule
  still named; IgnoredFiles; AddToGitignore append/create/no-dupe),
  git/tags.go (Tags peeled/annotated, CreateTagWithOptions
  sign/force, delete local/remote + push single via explicit
  refs/tags/<name>, checkout detached, merge), rebase options
  (RebasePlan Onto/Autosquash/UpdateRefs/KeepEmpty, AutosquashSteps
  fixup!/squash!/amend! transform; git/rebase_ext.go FixupCommit
  staged-only, SquashIntoCommit refuses dirty-unstaged BEFORE
  creating the fixup commit, RewordCommit), git/sync_ext.go
  (IsPushRejected, PullFrom merge/rebase/ff-only/no-commit/squash,
  FetchWithOptions prune/tags, StaleRemoteBranches/PruneRemote,
  ResolveCommit), StashSilently (tracked+untracked, auto message),
  LogQuery Regex/CaseSensitive, git/extdiff.go (user command, no
  shell, {local}/{remote} temp files cleaned on process exit;
  Settings.ExternalDiffCommand). UI in ui/everyday.go + wiring in
  sync/logfilter/changes/logops/rebase/menu/settings/diffbar:
  push rejection opens Update-and-retry (never auto-force, Not Now
  puts git's error in the banner), Pull/Fetch…/Tags/Ignored/Go to/
  Squash dialogs, Log Regex/Case toggles. External diff and
  regex/range stay 浅 (single command; no range filter).

- Gaps bundle (audit 73 有*/33 浅/10 没有) is done: graph
  Alt+Up/Down parent/child navigation (no scroll-to-row, MyGo
  Table limit), Show Repository at Revision, favourite branches
  (per-repo, settings.json) + prefix grouping, Delete Merged
  Branches batch (protected excluded; no batch push/update —
  浅), Undo Last Commit into active changelist (root ok,
  detached root/merge refused, pushed warned), Push All up to
  Here with preview (explicit refspec, never force), Update
  (ff-only) for non-current branches, merge extras (apply
  non-conflicting stage-equality cases, auto-open next conflict,
  revert resolution with clean-file guards; resolved tracking
  session-only), CRLF banner + renormalize fix, directory and
  line-range history, window/layout/selection state persistence
  (windowState in settings.json, debounced + on close, corrupt
  tolerated; selected commit restores only from first page —
  浅). Remaining 没有: multi-repo window, three-pane compare,
  folder compare/sync, presentation settings, drop/extract
  split commit, stash-vs-local compare, Local History, i18n/a11y,
  Mac verification, real-user hardening.

- Last implementable gaps (audit 74 有*/39 浅/3 没有) are done:
  three-pane HEAD/Index/Working compare (read-only panes +
  whole-file stage/unstage; per-hunk stays in Changes diff —
  浅), folder compare (SHA-256 content, copy-across confirmed,
  NO sync-delete — 浅), presentation settings persisted
  (compact refs, IntelliSort branch sort, relative/absolute
  dates, author name/email — Commit.AuthorEmail added — 浅),
  Extract from HEAD commit (clean tree, soft reset, remainder
  recommitted with original message/author, extracted unstaged;
  HEAD + whole-file only — 浅), stash-vs-working-tree compare
  in Unstash (有*), Local History snapshots in
  .git/headlane/localhistory (edit-save + watcher external
  changes, 50/file deduped, restore snapshots current first;
  only while Headlane runs — 浅), zh-CN main-menu localisation
  + Label a11y (dialog bodies stay English — 浅). Remaining
  没有: multi-repo same window (deliberate, do not destabilise
  the single-repo model with shallow repo tabs), Mac
  verification, real-user hardening.

- Deepen-shallow batch 1 (audit 76 有*/37 浅/3 没有) is done:
  line partial staging 有* (LineSelection old/new multi-range
  mixed, global lines across hunks, DiscardLinesSelection,
  no-newline markers re-derived per side — byte-exact matrix
  tests; literal selection semantics: unselected deletion stays,
  so only-addition on a pure-NL-change -x/+x yields two x lines);
  changelists batch Check/Uncheck All + explicit Commit
  Changelist (stage all) action (still 浅: index model, no drag,
  staged/unstaged split across lists impossible); shelve
  per-file partial unshelve + unstaged arrival (plain apply
  first, --3way-then-unstage with pre-staged-target refusal) +
  rename (still 浅: per-worktree shelf, truncated patch preview);
  GPG 有* (signing.go key listing gpg/ssh, -S<key>/-u tag key,
  %G?/%GS Log badge — per-signed-commit gpg subprocess cost, no
  key generation, x509 unlisted); LFS track/untrack/locks/
  pointer-vs-content (still 浅: NO migrate deliberately,
  subdir-pattern untrack may mismatch verbatim, two-pane dialog
  not shared diff surface).

- Deepen-shallow batch 2 (audit 82 有*/31 浅/3 没有) is done:
  commit-graph explicit/opt-in only (Settings toggle, fetch hook;
  NEVER silent .git/objects writes) + Repository Maintenance
  dialog (graph/shallow/partial/authors), author index cache +
  signature badge cache + StatusCached dedupe (load/watcher
  invalidate first) in git/deepen2_perf.go; LogQuery Range/Path;
  project-tree Rename/Delete/New + external editor, folder sync
  plan (newer wins, conflicts never applied, deletes never
  pre-checked), ExtractFromCommit non-HEAD via rebase-edit +
  ExtractHunksFromHead, batch branch push/update-ff, diff-tool
  presets, Local History label + directory restore in
  git/deepen2_ops.go; UI in ui/deepen2.go. Probe numbers in audit
  (200k first page 2.91s→478ms with commit-graph; text search
  still ~3.2s). Upgraded: shallow, project tree, folder sync,
  range/path, batch branches, extract. Still 浅 incl. large-repo
  (no inverted index), three-pane (read-only panes), external
  diff (no per-type/merge), Local History (only while running),
  state persistence (no dialog sizes/multi-window).

- Deepen-shallow batch 3 (audit 117 items, 91 有*/23 浅/3 没有;
  sparse now counted, denominator 116→117): git/deepen3.go
  sparse-checkout, CredentialInfo/SetCredentialHelper (known
  helpers only, never reads/stores tokens or private keys),
  remote set-url/rename/remove, MergeBranchWithOptions,
  RenameBranchWithUpstream, CompareCommits, CleanPreview/
  CleanSelected (whole-list revalidation), ListGitHubRepos via
  gh (own repos only, token-scrubbed errors); ui/deepen3_ops.go
  shared dialog shell for those (destructive = confirm checkbox).
  Themes light/dark/system (MyGo SetThemes follows OS) + accent;
  15-action keymap customisation with conflict detection;
  auto-fetch ticker (fetch only); GitPath wired via
  git.OpenWithBinary; i18n ~110 keys wired into Settings/About/
  banners/rebase; update DownloadAndVerify (SHA256, 256MiB cap,
  never installs/executes); rebase Alt+Up/Down step reorder.
  Merge free-scroll sync still impossible in beta.11 (no scroll
  callback — documented in merge.go). Still 浅 incl. credentials
  (no Keychain browsing/password entry by design), Settings
  completeness, i18n bodies, packaging signing, cross-platform.

- Deepen-shallow batch 4 (audit 97 有*/17 浅/3 没有) is done:
  git/deepen4_apply.go (CommitFileHunks/ApplyCommitChunk apply+
  append, staged-side edit via hash-object+update-index,
  CheckIncoming ls-remote without fetch, ResetToRemote with
  stash-first, InteractiveRebaseMerges --rebase-merges),
  git/deepen4_tools.go (per-type tool rules, external merge,
  BlameWithOptions), git/deepen4_index.go (opt-in inverted
  Log search index, refs-fingerprint invalidation, whole-token),
  config/deepen4.go (deepen4 settings block — saveSettings
  writes it AFTER Settings.SaveTo or it is dropped; every other
  SaveTo site also calls saveDeepen4), ui/deepen4.go dialogs +
  Settings section. Protected branches gain Warn/Block mode
  (block guards force push/hard reset/delete/rebase/reset).
  Dialog widths persist via −/+ (MyGo has no dialog resize
  callback). Still 浅: changelist/shelve model, three-pane
  read-only panes, Log index whole-token/opt-in, large-repo,
  Local History scope, LFS migrate, packaging signing,
  cross-platform GUI, merge scroll sync, credentials keychain,
  Settings/i18n/presentation completeness, state persistence.
- Deepen-shallow batch 5 (audit unchanged 97/17/3 — long-tail
  narrowing, no row upgraded) is done: config/deepen5.go
  (confirmations, fetch/push defaults, commit cleanup wired to
  CommitOptions.Cleanup, graph colour themes/lane width/ref
  label style/Log columns/density/font/tab width, index
  auto-refresh, per-repo layouts; saveSettings writes deepen4
  then deepen5 after Settings), git/deepen5_index.go (index v2
  trigram substring, RefreshSearchIndexIfStale with tokenization
  reuse; v1 files ignored until rebuild), git/deepen5_preview.go
  (PreviewInteractiveRebase, ShelfFileDiff), monorepo probe
  (100k files: Status clean 744ms, watcher cap truncates),
  ui/deepen5.go (settings section, preview text, shelf diff
  dialog, three-pane in-pane edit+save fingerprint-guarded,
  per-repo layout restore, cl-next/cl-prev keymap actions),
  i18n dictionary 318 keys with ~185 wired call sites.
  Confirmation-off skips dialogs except force-delete and
  untracked rollback, which always ask. Density/font apply on
  next launch (Table built once). Still 浅: same structural
  list as batch 4.

- Deepen-shallow batch 6 (audit unchanged 97/17/3 — narrowing +
  hardening, no row upgraded) is done: three-pane per-hunk
  unstage in pane (also fixed tpStageHunk whole-patch fingerprint
  bug), shelve export/import single-file zip archive
  (git/deepen6.go: whitelist entries, zip-slip/bomb caps,
  manifest cross-check, new ID on import, never overwrites) with
  Unshelve-dialog Export/Import + overwrite confirm, index-build
  offer banner for large repos (IndexBuildOffer probe, 20k
  threshold, explicit build only, per-repo dismissal), i18n
  dictionary 402 keys + git error localization (zh-CN explanation
  + original verbatim, wired in runOp), parser fuzz targets
  (status/log/numstat/patch/blame/chunks, zero findings),
  corrupt-state recovery tests, content guards (FileAt ls-tree -l
  size-first, WorktreeFile stat, ShelfPatch capped read,
  MaxFileContentBytes 32MiB). Monorepo Status: measured options
  (porcelain v2/normal/untrackedCache/fsmonitor/parallel) — no
  safe win, bottleneck is tracked lstat; evidence comment in
  git.go Status, behaviour unchanged. MyGo beta.11 API evidence
  CORRECTED: drag exists (List/Table DragRows/Reorder, Element
  OnDrop) — changelist drag-to-header and rebase drag-reorder
  now wired; multi-window exists (repeated NewWindow) — blocker
  is Headlane single-App model + global menu, not MyGo; scroll
  position observable (TrackScroll/ScrollState) — Log
  scroll-paging implementable, not yet done; editor scroll-change
  callback still absent (merge free-scroll sync needs polling).

- Deepen-shallow batch 7 (audit 97 有*/18 浅/2 没有;
  multi-repo 没有->浅) is done: Log scroll pagination
  (ui/deepen7.go watchLogScroll: TrackScroll on Table.Rows —
  NOT the Table element, whose outer column never scrolls —
  Watch near-bottom 800 DIP loads next page, Load more button
  kept, ScrollTo(0,0) on project switch); multi-window
  (App.OnNewWindow + File > New Window + new-window keymap
  action cmd+shift+n; cmd/headlane/main.go openWindow per-App,
  menu follows focused window via OnFocus, unfocused
  OnMenuChanged does not steal the menu bar, OnClosed Dispose
  stops watcher/tickers/timers + sync.Map states; settings
  last-writer-wins, same-repo two windows rely on git locks +
  watcher); merge free-scroll sync by 50ms ScrollY polling
  while mergeOpen (leader pane propagates equal offset,
  re-baseline prevents feedback, scrollToChunk re-baselines;
  equal-offset drifts semantically, chunk nav precise);
  bounded-read guards (git/guards.go readFileCapped/Prefix,
  changelist 4MiB, shelf meta 1MiB, settings 4MiB in
  config, ThreePane binary detection, ShelfFileDiff 4MiB cap
  with truncation marker); i18n 537 keys, 146 more call sites
  wired (Button/Checkbox a.L, Text a.lt). Full test suite is
  the hardening gate. Still 浅: same structural list; Mac
  verification + real-user hardening remain 没有.

- Mac real-device check 1 (2026-12-13, YiYi, source build):
  watcher now arms at View mount (path-arg launch previously
  never armed it — load() ran before post existed); diff
  layout toggle remounts DiffView via DynamicOn (DiffView
  builds unified/split structure at mount; Refresh does not
  rebuild — old side stayed unmounted, blank left pane);
  defaults leftW 430->480, rightPct 60->64, Log toolbar
  labels dropped + fields narrowed (numbers 待真机微调 vs
  Rebased); ⌘K opens commit dialog; release.sh empty-array
  expansion made bash-3.2-safe. Trackpad scroll feel still
  untested; split-diff long-line truncation to re-verify on
  Mac now that the old side mounts.

- Mac real-device check 2 (2026-12-13, YiYi retest): confirmed
  fixed — external-change auto-refresh with draft kept, ⌘K
  commit dialog (cancel keeps checks+draft), split-diff left
  pane back. Remaining clipping fixed class-wide: toolbar/
  header/banner rows wrap (barWrap) and controls shrink
  (shrinky/Basis+MinWidth) instead of running off their pane —
  Log toolbar (range/path were cut at default widths), diff
  options bar (ran ~470px past the inspector, which also pushed
  the split editor's right side + h-scroll off-screen), commit
  header/footer, inspector/file-view headers, banners, merge
  dialog rows, status bar. Soft wrap now defaults ON
  (DiffWrapSet distinguishes user-off from never-chosen).
  Headless regression: TestToolbarsReachableAtDefaultWidth
  (1642x1015 + 1180x820, every control inside the window).
  Two Mac local-test failures: TestSymlinkedDirNotFollowed —
  kqueue can surface target-dir writes as Write on/through the
  symlink; classify drops non-Create/Remove/Rename events
  through a symlink component. TestStatusTreeManyFiles temp
  .git cleanup — test repos now set gc.auto=0 +
  maintenance.auto=false (detached gc racing RemoveAll) and the
  watcher closes via t.Cleanup before TempDir removal.
  Trackpad scroll feel still untested on device.
