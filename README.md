# Headlane

A native Git client built with Go and MyGo. Every branch has its own lane.

![Headlane icon](resources/icon-light.svg)

## Why

[Rebased](https://github.com/DetachHead/rebased) has the Git operations
and page layout I like most — and it is memory-heavy, because it carries
the IntelliJ platform with it. Headlane redoes that same operation and
page experience as a lightweight native app: Go plus
[MyGo](https://github.com/egoist/mygo), no IDE platform underneath.

That sets the bar plainly: if an operation or a page works differently
from Rebased, it is wrong here, not a design choice. Rebased parity is
the product definition, not a reference.

## How it works

- **UI**: Go + MyGo native UI (MyGo 1.0 line). One main window shaped
  like Rebased: top bar (project, branch widget, Update Project…,
  Push…), a rail switching one left tool window at a time (Project
  or Commit), and the main editor area where the Git Log is the
  permanent default tab — Branches pane, Commits graph, Changed
  Files and Commit Details — and clicking a changed or project
  file replaces it full-area with that file's diff/source tab
  (single-click preview, double-click pins). See
  [docs/entry-points.md](docs/entry-points.md) for where every
  feature lives.
- **Git engine**: pure Go driving the system `git` CLI (plumbing
  commands, `-z` parsing). No go-git — hooks, credentials, LFS,
  worktrees, merge and rebase only behave exactly like your terminal
  when real git does the work.

## Status

Early. What exists today:

- `cmd/headlane` — app entry point: `headlane [repository-path]`;
  no argument shows the welcome screen (recent projects, Open…,
  Clone…). The native menu bar (File/Edit/Git/View/Window/Help)
  and IntelliJ VCS shortcuts (⌘/Ctrl+K commit, +T update,
  +Shift+K push, Alt+` operations popup, …) are wired in
  `internal/ui/menu.go`.
- `internal/ui` — the main page wired to a real repository: Log with
  branch labels, Commit tool window with real Changes/Unversioned
  lists, project tree with status badges, and the selected
  commit's Changed Files and details beside the Log; a file's
  diff opens as its own editor tab. Opening a non-repository or an empty
  repository shows that state plainly; there is no placeholder data.
  The write operations work the Rebased way: a Changes checkbox
  stages/unstages that file (unversioned files included), Commit
  commits exactly the checked files. Push… opens the Push Commits
  dialog: current branch, editable remote and target branch, the
  commits that would be sent, a visible set-upstream checkbox (on
  by default exactly when there is no upstream or the target
  differs), Push Tags (none / all / current branch), and Force
  Push… behind its own warning confirm — `--force-with-lease`
  only, never the default. The Commit tool window ⚙ opens Commit
  Options: Amend (checked changes fold into HEAD through the
  changelist temp index, message prefilled from HEAD, pushed-HEAD
  warning), author override, sign-off, Sign commit starting from
  git's commit.gpgsign (format/key shown; an override persists
  only when it deviates from config), skip-hooks under Advanced
  with its warning (never persisted, resets after the commit),
  and message history / commit.template. Author, sign-off and
  the signing override persist in Settings. Commit and Push…
  commits, then routes through that same dialog; cancelling says the
  commit landed and is local only, and a non-fast-forward rejection
  opens the Push Rejected dialog — Update (the remembered method)
  and retry the same push, explicitly, never auto-force. Update
  Project… offers merge or rebase (the default from Settings, the
  last choice persisted back there), shows upstream and
  ahead/behind, and warns about local changes without stashing or
  discarding them. Pull… is the explicit form: remote and branch,
  merge / rebase / fast-forward only, no-commit and squash. Fetch
  refreshes remote-tracking refs only; Fetch… adds --prune/--tags
  and a stale remote-branch cleanup preview (prune deletes only
  the listed tracking refs, confirmed). All of it runs off the UI thread; a
  rejected push, an update conflict, or a dirty tree git refuses
  shows git's own error, and conflicts stay under the
  Continue/Abort banner. The Log
  spans all branches and its Graph column draws real branch lanes:
  nodes, pass-through lanes, merge curves, a color per branch, HEAD
  ringed in the leftmost lane, column width fitted to the lane
  count. Sorting the Log in an order that puts parents above
  children (author, date ascending) drops the edges to nodes only
  rather than drawing lanes between the wrong rows. The top-bar
  branch button opens the Branches popup: search, Recent / Local /
  Remote branches (upstream ahead/behind shown), and per-branch
  Checkout (remote checkout creates the tracking local branch),
  New Branch from…, Compare with Current, Show Diff with Working
  Tree, Rename…, Delete… (safe delete first; an unmerged branch
  asks again before forcing; the current branch cannot be
  deleted), Merge into Current and Rebase Current onto…. The two
  comparisons are read-only editor tabs, like
  Compare with Local: Compare with Current diffs the branch tip
  against the current branch tip — the net difference between the
  branches as they stand, not a merge-base diff that would hide
  what the current branch changed since the fork — with the
  commit counts only in each branch beside it, and Show Diff with
  Working Tree diffs the branch against the working tree,
  uncommitted and untracked files included. Identical branches
  say so instead of showing a blank diff; ✕ Compare closes the
  comparison tab and returns to the previous tab.
  A dirty tree that blocks checkout opens IntelliJ's Smart
  Checkout dialog naming the conflicting files: Smart Checkout
  stashes everything (untracked included), checks out and
  reapplies with the index split — a conflicting reapply keeps
  the stash entry, named in the banner, with conflicts in the
  merge tool; Force Checkout discards behind a second confirm
  naming the files; Cancel moves nothing. A conflicting merge or
  rebase surfaces git's own error; conflicts stay visible in
  Changes under a Continue/Abort banner. Resolve Conflicts… (or
  Resolve… on a conflicted Changes row) opens the merge tool: a
  Conflicts dialog with Accept Yours / Accept Theirs / Merge… per
  file, and Merge… is the three-pane editor — left and right are
  the two sides named by their actual branch/commit (in a rebase
  the left is the branch being rebased onto and the right is your
  replayed commit, and the headers say so), the center is the
  editable result with auto-merged parts in place and conflict
  chunks highlighted. Per chunk: accept left, right or both;
  Next/Previous Conflict scrolls all three panes to the chunk
  (MyGo's editor has no scroll callback, so free scrolling is not
  mirrored). Apply writes the result and stages it, refusing while
  markers remain unless applying with them is explicitly
  confirmed; Cancel writes nothing. Binary, symlink, submodule,
  deleted-side and over-4MB conflicts resolve by choosing a side,
  with the reason shown. Mark as Resolved on the conflicted
  file's checkbox remains for hand-resolved files. The Commit tool
  window toolbar (Diff, Refresh, Add, Rollback…, Stash Silently,
  Group by, overflow) carries Stash Changes… (message, Keep index,
  Include untracked files; tracked changes only by default),
  Stash Silently (tracked + untracked, auto message) and Unstash Changes… (the stash
  stack with branch and date, the selected stash's files, Pop stash
  and Reinstate index options, As new branch, Drop…/Clear… behind
  confirms); a conflicting apply or pop keeps its stash entry and
  says so, and the status bar counts stashes. Right-clicking a Log
  commit opens the IntelliJ context menu: Checkout Revision…, New
  Branch…, New Tag… (annotated/signed/force), Cherry-Pick, Revert
  Commit, Reset Current Branch to Here…, Compare with Local, Edit
  Commit Message…, Interactively Rebase from Here…, Fixup/Squash
  Staged Changes into This Commit… (a fixup!/squash! commit plus
  autosquash rebase, confirmed, dirty tree refused up front) and
  Copy Revision Number. Tags… (Git menu) lists tags with checkout,
  merge, push-one-tag and delete local/remote (confirmed).
  Unversioned rows offer Add to .gitignore… (exact file / name
  anywhere / extension / directory, root or local .gitignore,
  glob-escaped), and Ignored Files… lists ignored files with a
  check-ignore explanation of which rule ignores a path.
  The Log toolbar filters like IntelliJ's: Branch (commits
  reachable from that branch), User, Date, and text search over
  subject, body, author and hash with Regex and Case toggles
  (top-bar Search or Cmd/Ctrl+F focuses it), Go to Hash/Ref…
  (hash prefix, branch, tag, HEAD~2 — pages load until the commit
  is selected), with a result count and Clear filters; while a
  filter is active the Graph column draws nodes only rather than
  lanes through hidden commits. Stash entries appear in the Log
  with their `stash@{n}` label above their base commit — selecting
  one shows its files and diff, right-clicking offers Apply Stash,
  Pop Stash and Drop Stash… (the index/untracked parents never
  enter the graph, so stashed untracked files are listed in
  Unstash, not in the Log diff). Settings persists to
  `~/Library/Application Support/headlane/settings.json` on macOS
  (the OS config directory elsewhere; `HEADLANE_CONFIG` overrides):
  the Update Project default method, protected branches (one per
  line, `*`/`?` globs — force push, hard reset, branch deletion
  and interactive rebase on one warn inside their confirmation),
  the commit identity git would use (read-only), and the remotes
  with Define Remote… (name + URL, optional fetch, git's error
  verbatim for a duplicate). Define Remote… is also in the Push
  dialog when no remote exists, and the Push dialog reopens after
  it. A remote branch's submenu in the Branches popup carries
  Delete Remote Branch…, confirmed naming the remote and branch.
  Interactive rebase lists the commits from the chosen one to HEAD,
  oldest first, each Pick / Reword / Edit / Squash / Fixup / Drop
  with reorder buttons, a message editor for reword and squash
  groups, and the --onto / autosquash / update-refs / keep-empty
  options; every diff toolbar also has an External button launching
  the diff tool configured in Settings ({local}/{remote} temp
  files, cleaned up when the tool exits); pushed commits in the range warn before history is
  rewritten, merge commits and a dirty tracked tree refuse with
  the reason instead of being flattened or stashed silently, and
  conflicts or Edit stops stay under the Continue/Abort banner —
  Abort restores the original HEAD.
- `internal/graph` — commit-graph lane assignment over parent data
  (merges, octopus, orphan roots, truncated history), precomputed
  per load, with unit tests and a real multi-branch repository test.
- `internal/git` — engine over the system git CLI: open a
  repository, read Log/status/branches/a commit's files, and stage,
  unstage, commit, push to a chosen target (upstream/tags/
  force-with-lease), pull (explicit remote/branch, merge/rebase/
  ff-only/no-commit/squash), fetch with prune/tags and stale
  remote-branch cleanup, .gitignore choices/check-ignore, tag
  management, external diff launch, and branch
  operations (checkout,
  tracking checkout, new/rename/delete, merge, rebase, abort and
  continue), stash operations (push with keep-index/untracked,
  apply/pop with reinstate-index, drop, clear, branch from stash),
  and Log commit operations (checkout revision, tag, cherry-pick,
  revert, reset soft/mixed/hard/keep, message amend, compare with
  the working tree, branch compare with current / with the
  working tree, interactive rebase), remote management
  (define remote, fetch one remote, delete a remote branch,
  identity read), stash entries in the Log, partial staging
  (hunk/line patches applied with `git apply --cached`, fingerprint
  checked against the diff the user reviewed, CRLF and
  no-trailing-newline preserved), rollback/discard, blame/annotate and file history
(rename-following, get-version restore), and the merge tool's
  engine (conflict stages, marker parsing incl. diff3/CRLF,
  atomic apply-and-stage, accept-side), submodules
  (status/init/update/sync/add/remove, never auto-init on open),
  worktrees (add/open/remove with main/current protection,
  lock/unlock, prune preview), Git LFS management (installed
  check, patterns, track/untrack, locks, pointer-vs-content,
  pull/fetch/prune; no migrate; pointer
  diffs are whole-file only and not editable), bisect
  (start/good/bad/skip/reset with a banner; no `bisect run`),
  reflog browsing with checkout/reset/cherry-pick recovery, and
  patches (create from commits or working changes incl.
  untracked, check, apply plain or three-way, clipboard and
  file), with tests against real repositories and a
  bare remote.
- `internal/config` — persisted settings (update-method default,
  protected branches, recent projects) as JSON in the OS config
  directory; missing
  or corrupt means defaults, saving is atomic.
- `internal/version` + `internal/update` — the single version
  source (`--version`, About, bundle metadata via
  `scripts/release.sh`) and the GitHub-Releases update check
  (report-only, opens the release page; no silent install).
- `resources/` — app icons, light and dark (SVG in the repo; the
  PNGs are not pushed yet, and `mygo.json`'s icon points at the
  light PNG, so a release build needs it copied in first).

This is not Rebased parity. A full feature-by-feature audit against
Rebased 1.1.13 / IntelliJ Git lives in
[docs/parity-audit.md](docs/parity-audit.md): of 117 applicable items,
97 are implemented (headless-tested, Mac-unverified), 18 are shallow
(changelists, shelve, LFS, three-pane
compare, presentation settings, Local History, i18n, packaging,
cross-platform and multi-window among them), and
2 are missing: Mac real-device UI
verification, and real-user hardening. (The denominator
grew from 112: worktree/LFS/bisect/reflog were previously excluded
as unverified on the Rebased side; they are implemented now and
counted against current IntelliJ/standard git behavior, with the
Rebased side still noted unverified in the audit.)
Batch 5 (long-tail) narrowed the shallow rows without upgrading
any: confirmation toggles, fetch/push defaults, commit cleanup,
graph colour themes/columns/density, a 318-key zh-CN dictionary
with ~185 wired call sites, substring search index v2 with
incremental/auto refresh, rebase graph preview, shelve per-file
diff, changelist move shortcuts, editable three-pane panes,
per-repository layouts, and a 100k-file monorepo probe
(Status clean 744ms). The PNG icons are also not pushed yet.
Batch 6 narrowed further without upgrading any row: three-pane
per-hunk unstage, shelve export/import as a validated zip
archive, a large-repository search-index build offer, a 402-key
zh-CN dictionary plus localized git errors (original appended),
parser fuzz targets and corrupt-state/content-guard hardening,
changelist drag-to-header and interactive-rebase drag-reorder
(MyGo beta.11 drag APIs verified), and monorepo Status
optimization evidence (no safe win; tracked lstat dominates).
Batch 7: Log progressive scroll paging (TrackScroll on the table
rows, Load more button kept as fallback), multi-window (File >
New Window, per-window App, menu follows focus, Dispose on
close; settings last-writer-wins), merge-tool free-scroll sync
by 50ms ScrollY polling (equal-offset, chunk navigation stays
precise), bounded-read guards (settings/changelist/shelf-meta
caps, three-pane binary detection, shelf-diff cap), and a
537-key zh-CN dictionary. Multi-repository moves missing ->
shallow; audit 97/18/2.

Not yet verified on a real Mac: scroll feel, split dragging, diff
look, graph lane rendering, Branches popup, submenu and branch-compare tab feel,
Push/Update/Stash/Unstash dialog feel, Log context menu and its
dialogs, interactive rebase dialog feel, merge tool three-pane
look and chunk navigation, Log filter toolbar and search focus,
Settings/Define Remote/Delete Remote Branch dialog feel, changelist
grouping and Shelve/Unshelve dialog feel, watcher
behavior on macOS (kqueue), Load-more paging feel, local-changes
diff panel and hunk buttons, diff options bar (side-by-side, whitespace modes, image diff swipe/onion, editable local side), gutter line-selection drag, Rollback
dialog and row context menus, file viewer/annotate/history
panels and annotation clicks, welcome screen, Open/Clone dialogs
and folder picker, menu bar and shortcut feel, submodule/worktree/
LFS/bisect/reflog/patch dialogs and banner, ignore/tags/pull/
fetch-options/push-rejected/go-to/squash dialogs, native save/open
file pickers and clipboard read. That
check comes before any release claim.

## Build and run

Needs Go 1.27.3+ and `git` on PATH.

```sh
go run ./cmd/headlane ~/src/your-repo   # open a real repository
go run ./cmd/headlane                   # welcome: recents, Open…, Clone…
go run ./cmd/headlane --version
go test ./...           # headless tests, no window
go vet ./...
```

Packaging is `mygo build` driven by `mygo.json` +
`scripts/release.sh` (macOS .app/dmg, Windows exe/installer,
Linux tar.gz/deb/rpm/PKGBUILD, checksums). Signing is
ad-hoc/unsigned by decision — no paid Apple Developer account,
no Windows certificate — so first launch clicks through
Gatekeeper/SmartScreen and updates are manual: Help → Check
for Updates… opens the GitHub release page. The full
procedure and per-platform verification status are in
[docs/releasing.md](docs/releasing.md).

## License

MIT. See [LICENSE](LICENSE).
