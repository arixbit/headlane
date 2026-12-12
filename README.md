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
  like Rebased: Commit panel and project tree on the left, Log in the
  middle, Changes and commit details on the right.
- **Git engine**: pure Go driving the system `git` CLI (plumbing
  commands, `-z` parsing). No go-git — hooks, credentials, LFS,
  worktrees, merge and rebase only behave exactly like your terminal
  when real git does the work.

## Status

Early. What exists today:

- `cmd/headlane` — app entry point: `headlane [repository-path]`,
  current directory by default.
- `internal/ui` — the main page wired to a real repository: Log with
  branch labels, Commit panel with real Changes/Unversioned lists,
  project tree with status badges, and the selected commit's files
  and diff in the inspector. Opening a non-repository or an empty
  repository shows that state plainly; there is no placeholder data.
  The write operations work the Rebased way: a Changes checkbox
  stages/unstages that file (unversioned files included), Commit
  commits exactly the checked files, and Commit and Push…, Push and
  Update run real git against the branch's upstream, off the UI
  thread. A rejected push, a pull conflict, or a missing upstream
  shows git's own error; nothing is forced or discarded. The Log
  spans all branches and its Graph column draws real branch lanes:
  nodes, pass-through lanes, merge curves, a color per branch, HEAD
  ringed in the leftmost lane, column width fitted to the lane
  count. Sorting the Log in an order that puts parents above
  children (author, date ascending) drops the edges to nodes only
  rather than drawing lanes between the wrong rows. The top-bar
  branch button opens the Branches popup: search, Recent / Local /
  Remote branches (upstream ahead/behind shown), and per-branch
  Checkout (remote checkout creates the tracking local branch),
  New Branch from…, Rename…, Delete… (safe delete first; an
  unmerged branch asks again before forcing; the current branch
  cannot be deleted), Merge into Current and Rebase Current onto….
  A dirty tree that blocks checkout, and a conflicting merge or
  rebase, surface git's own error; conflicts stay visible in
  Changes under a Continue/Abort banner, with Mark as Resolved on
  the conflicted file's checkbox. Search and settings are still
  disabled.
- `internal/graph` — commit-graph lane assignment over parent data
  (merges, octopus, orphan roots, truncated history), precomputed
  per load, with unit tests and a real multi-branch repository test.
- `internal/git` — engine over the system git CLI: open a
  repository, read Log/status/branches/a commit's files, and stage,
  unstage, commit, push, pull and branch operations (checkout,
  tracking checkout, new/rename/delete, merge, rebase, abort and
  continue), with tests against real repositories and a bare
  remote.
- `resources/` — app icons, light and dark.

Next: work through the Rebased operation list (stash, Push/Update
dialogs, merge tool, interactive rebase, search, settings, branch
compare-with-current).

Not yet verified on a real Mac: scroll feel, split dragging, diff
look, graph lane rendering, Branches popup and submenu feel. That check comes before any release
claim.

## Build and run

Needs Go 1.27.3+ and `git` on PATH.

```sh
go run ./cmd/headlane ~/src/your-repo   # open a real repository
go run ./cmd/headlane                   # or the current directory
go test ./...           # headless tests, no window
go vet ./...
```

## License

MIT. See [LICENSE](LICENSE).
