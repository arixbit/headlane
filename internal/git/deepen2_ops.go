package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Deepen-shallow batch 2, engine side: project-tree file
// operations (rename/delete/new/open-in-editor), folder
// synchronisation planning and application, extracting paths or
// hunks out of a non-HEAD or HEAD commit, batch branch push and
// fast-forward update, external diff tool presets, and local
// history labels plus whole-directory restore. Same rules as the
// rest of the engine: real git plumbing through the runner,
// nothing discarded silently, git's own refusal verbatim where
// git is the judge, and every destructive act gated on an
// explicit caller decision (a recursive flag, a selected sync
// action, a clean tree).

// cleanTreePath validates a project-tree path: repository
// relative, already clean slash form, no .git segment, no
// backslash (a separator on Windows, so a name containing one
// cannot be addressed portably), no control characters. The
// tree hands out exactly this shape; anything else is refused
// rather than second-guessed, so a path can never escape the
// repository through "..", a leading slash or a doubled
// separator.
func cleanTreePath(p string) error {
	if !validRepoPath(p) || path.Clean(p) != p ||
		strings.Contains(p, "\\") {
		return fmt.Errorf("bad path %q", p)
	}
	for _, segment := range strings.Split(p, "/") {
		if segment == ".git" {
			return fmt.Errorf("bad path %q: .git is not project content", p)
		}
	}
	return nil
}

func (r *Repo) treeAbs(p string) string {
	return filepath.Join(r.Root, filepath.FromSlash(p))
}

// indexEntries lists index paths at or under p (a file names
// itself, a directory names everything tracked beneath it).
func (r *Repo) indexEntries(ctx context.Context, p string) ([]string, error) {
	out, err := r.runner.Run(ctx, r.Root,
		"ls-files", "-z", "--", literal(p))
	if err != nil {
		return nil, err
	}
	return splitNUL(out), nil
}

// headEntries is indexEntries against HEAD's tree; an unborn
// HEAD has none.
func (r *Repo) headEntries(ctx context.Context, p string) ([]string, error) {
	if _, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return nil, nil
	}
	out, err := r.runner.Run(ctx, r.Root,
		"ls-tree", "-r", "-z", "--name-only", "HEAD", "--", literal(p))
	if err != nil {
		return nil, err
	}
	return splitNUL(out), nil
}

func splitNUL(out []byte) []string {
	var result []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			result = append(result, f)
		}
	}
	return result
}

// conflictedUnder reports a conflicted path at or under p.
func (r *Repo) conflictedUnder(ctx context.Context, p string) (string, error) {
	changes, err := r.Status(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range changes {
		if c.Conflicted() && (c.Path == p || strings.HasPrefix(c.Path, p+"/")) {
			return c.Path, nil
		}
	}
	return "", nil
}

// RenamePath renames or moves a project-tree path. A tracked
// path (anything in the index at or under it, including a
// staged rename's target and a directory holding tracked
// files) goes through git mv, so the rename is staged and
// untracked files inside a moved directory travel with it; an
// untracked path is a plain os.Rename. Overwriting is refused
// — an existing destination, or one with a staged deletion
// still in the index — as are escaping paths, a move into the
// path's own subtree, symlink parents on either side, and a
// conflicted path. Missing destination parents are created. A
// case-only rename of the same file is allowed through.
func (r *Repo) RenamePath(ctx context.Context, oldPath, newPath string) error {
	if err := cleanTreePath(oldPath); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	if err := cleanTreePath(newPath); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	if oldPath == newPath {
		return fmt.Errorf("rename: %s is already its name", oldPath)
	}
	if strings.HasPrefix(newPath, oldPath+"/") {
		return fmt.Errorf("rename: cannot move %s into itself (%s)", oldPath, newPath)
	}
	if err := checkNoSymlinkParents(r.Root, oldPath); err != nil {
		return err
	}
	if err := checkNoSymlinkParents(r.Root, newPath); err != nil {
		return err
	}
	oldAbs, newAbs := r.treeAbs(oldPath), r.treeAbs(newPath)
	oldInfo, err := os.Lstat(oldAbs)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("rename: %s does not exist in the working tree", oldPath)
	}
	if err != nil {
		return err
	}
	if newInfo, err := os.Lstat(newAbs); err == nil {
		if !os.SameFile(oldInfo, newInfo) {
			return fmt.Errorf("rename: %s already exists — refusing to overwrite it", newPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if conflicted, err := r.conflictedUnder(ctx, oldPath); err != nil {
		return err
	} else if conflicted != "" {
		return fmt.Errorf("rename: %s is conflicted — resolve the conflict first", conflicted)
	}
	tracked, err := r.indexEntries(ctx, oldPath)
	if err != nil {
		return err
	}
	if dest, err := r.indexEntries(ctx, newPath); err != nil {
		return err
	} else if len(dest) > 0 && len(tracked) == 0 {
		// An untracked file landing on a staged deletion would
		// resurrect the path half-staged; a tracked rename onto
		// it is git mv's call, verbatim.
		return fmt.Errorf(
			"rename: %s has a staged deletion in the index — commit or unstage it first", newPath)
	}
	if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
		return err
	}
	if len(tracked) > 0 {
		// git mv's source is a plain path, not a pathspec:
		// literal() magic is a bad source there, and a
		// glob-shaped name moves itself as-is.
		_, err := r.runner.Run(ctx, r.Root, "mv", "--", oldPath, newPath)
		return err
	}
	return os.Rename(oldAbs, newAbs)
}

// DeletePath deletes a project-tree path. Tracked content is
// removed with git rm, so the deletion is staged; git's own
// refusal stands for a tracked file with local modifications
// (rollback or commit first — delete never discards edits
// silently). A path staged as new (in the index, not in HEAD)
// is force-removed from index and tree together: nothing
// committed exists to lose. Untracked content is removed from
// disk, which is why the caller confirms first; a directory —
// tracked, untracked or mixed — additionally requires
// recursive, the caller's explicit "the whole folder" decision,
// and a mixed directory's untracked remainder goes only after
// git rm has succeeded. A tracked file already missing from
// disk just stages its deletion.
func (r *Repo) DeletePath(ctx context.Context, p string, recursive bool) error {
	if err := cleanTreePath(p); err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	if err := checkNoSymlinkParents(r.Root, p); err != nil {
		return err
	}
	abs := r.treeAbs(p)
	info, statErr := os.Lstat(abs)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	index, err := r.indexEntries(ctx, p)
	if err != nil {
		return err
	}
	if statErr != nil && len(index) == 0 {
		return fmt.Errorf("delete: %s does not exist", p)
	}
	isDir := statErr == nil && info.IsDir()
	if isDir && !recursive {
		if len(index) > 0 {
			return fmt.Errorf(
				"delete: %s is a folder containing tracked files — recursive delete must be confirmed", p)
		}
		return fmt.Errorf(
			"delete: %s is a folder — recursive delete must be confirmed", p)
	}
	if conflicted, err := r.conflictedUnder(ctx, p); err != nil {
		return err
	} else if conflicted != "" {
		return fmt.Errorf("delete: %s is conflicted — resolve the conflict first", conflicted)
	}
	if len(index) > 0 {
		head, err := r.headEntries(ctx, p)
		if err != nil {
			return err
		}
		args := []string{"rm", "-r"}
		if len(head) == 0 {
			args = append(args, "-f")
		}
		args = append(args, "--", literal(p))
		if _, err := r.runner.Run(ctx, r.Root, args...); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(abs); err == nil {
		if isDir {
			return os.RemoveAll(abs)
		}
		return os.Remove(abs)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// NewFile creates an empty file at p, creating parent folders.
// An existing path is refused, never truncated.
func (r *Repo) NewFile(p string) error {
	if err := cleanTreePath(p); err != nil {
		return fmt.Errorf("new file: %w", err)
	}
	if err := checkNoSymlinkParents(r.Root, p); err != nil {
		return err
	}
	abs := r.treeAbs(p)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("new file: %s already exists", p)
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// NewFolder creates a folder at p, creating parent folders. An
// existing path is refused.
func (r *Repo) NewFolder(p string) error {
	if err := cleanTreePath(p); err != nil {
		return fmt.Errorf("new folder: %w", err)
	}
	if err := checkNoSymlinkParents(r.Root, p); err != nil {
		return err
	}
	abs := r.treeAbs(p)
	if _, err := os.Lstat(abs); err == nil {
		return fmt.Errorf("new folder: %s already exists", p)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.MkdirAll(abs, 0o755)
}

// OpenInExternalEditor starts the user's configured editor
// command on p, IntelliJ's external-editor setting. The
// command is split with SplitDiffCommand and executed directly
// as argv — never through a shell — with {file} (or $FILE)
// replaced by the file's absolute path anywhere inside an
// argument; with no placeholder the path is appended. The
// editor is detached: this returns once it is running.
func (r *Repo) OpenInExternalEditor(command, p string) error {
	if err := cleanTreePath(p); err != nil {
		return fmt.Errorf("open in editor: %w", err)
	}
	abs := r.treeAbs(p)
	if _, err := os.Lstat(abs); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("open in editor: %s does not exist", p)
		}
		return err
	}
	argv, err := SplitDiffCommand(command)
	if err != nil {
		return err
	}
	substituted := false
	for i, arg := range argv {
		replaced := strings.NewReplacer("{file}", abs, "$FILE", abs).Replace(arg)
		if replaced != arg {
			substituted = true
			argv[i] = replaced
		}
	}
	if !substituted {
		argv = append(argv, abs)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = r.Root
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch external editor %q: %w", argv[0], err)
	}
	go cmd.Wait()
	return nil
}

// Folder synchronisation: CompareFolders' content hashing plus
// modification times decide a plan of copy/delete/conflict
// actions, and the caller applies the actions it selected.
// Without a baseline snapshot a path present on one side only
// is planned as a copy to the other side (created here and
// deleted there are indistinguishable); the delete kinds exist
// for the caller to flip an action's direction before applying,
// IntelliJ's sync dialog letting each row be re-aimed. A
// conflict is never applied implicitly.

// SyncKind is one folder-sync action's direction.
type SyncKind string

const (
	SyncCopyLeftToRight SyncKind = "copy-left-to-right"
	SyncCopyRightToLeft SyncKind = "copy-right-to-left"
	SyncDeleteLeft      SyncKind = "delete-left"
	SyncDeleteRight     SyncKind = "delete-right"
	SyncConflict        SyncKind = "conflict"
)

// SyncAction is one planned folder-sync step. IsDir marks an
// empty-folder entry: non-empty folders are carried by their
// files' actions and get no row of their own.
type SyncAction struct {
	Rel    string // slash-separated, relative to both roots
	Kind   SyncKind
	Reason string
	IsDir  bool
}

// SyncPlan is a folder-sync plan bound to its two roots, so
// ApplyFolderSync can never be handed actions against the
// wrong pair of folders.
type SyncPlan struct {
	Left    string
	Right   string
	Actions []SyncAction
}

type syncEntry struct {
	isDir bool
	file  folderFile
	mtime time.Time
}

// walkSync is walkFolder plus directories and modification
// times: every folder (empty ones included), file and symlink
// under root, .git skipped at any depth, symlinks never
// followed (their target is the content, as in CompareFolders).
func walkSync(root string) (map[string]syncEntry, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("not a folder: %s", root)
	}
	entries := map[string]syncEntry{}
	var walk func(dir, prefix string) error
	walk = func(dir, prefix string) error {
		children, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, child := range children {
			name := child.Name()
			if name == ".git" {
				continue
			}
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			if len(entries) >= maxFolderEntries {
				return fmt.Errorf(
					"folder synchronisation exceeds %d entries: %s", maxFolderEntries, root)
			}
			full := filepath.Join(dir, name)
			info, err := os.Lstat(full)
			if err != nil {
				return err
			}
			if info.IsDir() {
				entries[rel] = syncEntry{isDir: true, mtime: info.ModTime()}
				if err := walk(full, rel); err != nil {
					return err
				}
				continue
			}
			file, err := hashFolderFile(full, info)
			if err != nil {
				return err
			}
			entries[rel] = syncEntry{file: file, mtime: info.ModTime()}
		}
		return nil
	}
	if err := walk(root, ""); err != nil {
		return nil, err
	}
	return entries, nil
}

// FolderSyncPlan compares left and right and plans how to
// synchronise them, sorted by Rel. Identical content (SHA-256,
// symlinks by target) needs no action whatever the times say;
// differing content goes with the newer modification time, and
// differing content at exactly the same time is a conflict —
// neither side can claim to be newer. A folder against a file
// at the same path is a conflict. Empty folders present on one
// side only are copy actions; the plan only reads.
func FolderSyncPlan(left, right string) (SyncPlan, error) {
	plan := SyncPlan{Left: left, Right: right}
	leftEntries, err := walkSync(left)
	if err != nil {
		return plan, err
	}
	rightEntries, err := walkSync(right)
	if err != nil {
		return plan, err
	}
	seen := map[string]bool{}
	var rels []string
	for rel := range leftEntries {
		seen[rel] = true
		rels = append(rels, rel)
	}
	for rel := range rightEntries {
		if !seen[rel] {
			rels = append(rels, rel)
		}
	}
	if len(rels) > maxFolderEntries {
		return plan, fmt.Errorf(
			"folder synchronisation exceeds %d entries", maxFolderEntries)
	}
	slices.Sort(rels)
	// A folder is empty on a side when nothing sits under it
	// there; only empty folders get their own action.
	hasChild := func(entries map[string]syncEntry, rel string) bool {
		prefix := rel + "/"
		for other := range entries {
			if strings.HasPrefix(other, prefix) {
				return true
			}
		}
		return false
	}
	for _, rel := range rels {
		l, inLeft := leftEntries[rel]
		r, inRight := rightEntries[rel]
		switch {
		case inLeft && inRight && l.isDir && r.isDir:
			// Both folders: their contents speak for themselves.
		case inLeft && inRight && l.isDir != r.isDir:
			side := "left"
			if r.isDir {
				side = "right"
			}
			plan.Actions = append(plan.Actions, SyncAction{
				Rel: rel, Kind: SyncConflict, IsDir: true,
				Reason: fmt.Sprintf("folder on the %s, file on the other side", side),
			})
		case inLeft && !inRight && l.isDir:
			if !hasChild(leftEntries, rel) {
				plan.Actions = append(plan.Actions, SyncAction{
					Rel: rel, Kind: SyncCopyLeftToRight, IsDir: true,
					Reason: "empty folder only on the left",
				})
			}
		case inRight && !inLeft && r.isDir:
			if !hasChild(rightEntries, rel) {
				plan.Actions = append(plan.Actions, SyncAction{
					Rel: rel, Kind: SyncCopyRightToLeft, IsDir: true,
					Reason: "empty folder only on the right",
				})
			}
		case inLeft && !inRight:
			plan.Actions = append(plan.Actions, SyncAction{
				Rel: rel, Kind: SyncCopyLeftToRight,
				Reason: "only on the left",
			})
		case inRight && !inLeft:
			plan.Actions = append(plan.Actions, SyncAction{
				Rel: rel, Kind: SyncCopyRightToLeft,
				Reason: "only on the right",
			})
		case l.file.hash == r.file.hash:
			// Same content: nothing to do.
		case l.mtime.After(r.mtime):
			plan.Actions = append(plan.Actions, SyncAction{
				Rel: rel, Kind: SyncCopyLeftToRight,
				Reason: "left is newer",
			})
		case r.mtime.After(l.mtime):
			plan.Actions = append(plan.Actions, SyncAction{
				Rel: rel, Kind: SyncCopyRightToLeft,
				Reason: "right is newer",
			})
		default:
			plan.Actions = append(plan.Actions, SyncAction{
				Rel: rel, Kind: SyncConflict,
				Reason: "different content, same modification time",
			})
		}
	}
	return plan, nil
}

// ApplyFolderSync executes the selected actions of plan and
// returns how many were applied. selected nil means every
// non-conflict action; a non-nil selection (empty included)
// means exactly those indexes into plan.Actions, duplicates
// counted once. The caller may flip an action's Kind before
// applying — a copy re-aimed as a delete is honoured — but a
// selected conflict is an error, never executed. Execution
// order is folder copies, file copies, file deletes, then
// folder deletes deepest-first, so parents exist before their
// contents and a folder delete only succeeds once empty (a
// folder still holding unselected files refuses rather than
// taking them with it). Copies preserve the source
// modification time, so re-planning after a full apply is
// empty. Failures aggregate: one bad action does not stop the
// rest, and the error names each.
func ApplyFolderSync(plan SyncPlan, selected []int) (int, error) {
	for _, root := range []string{plan.Left, plan.Right} {
		if root == "" {
			return 0, errors.New("folder sync: both folders are required")
		}
		info, err := os.Stat(root)
		if err != nil {
			return 0, err
		}
		if !info.IsDir() {
			return 0, fmt.Errorf("not a folder: %s", root)
		}
	}
	var indexes []int
	if selected == nil {
		for i, action := range plan.Actions {
			if action.Kind != SyncConflict {
				indexes = append(indexes, i)
			}
		}
	} else {
		seen := map[int]bool{}
		for _, i := range selected {
			if i < 0 || i >= len(plan.Actions) {
				return 0, fmt.Errorf("folder sync: selection index %d out of range", i)
			}
			if !seen[i] {
				seen[i] = true
				indexes = append(indexes, i)
			}
		}
	}
	// Execution groups, in order; folder deletes deepest first.
	group := func(a SyncAction) int {
		switch a.Kind {
		case SyncCopyLeftToRight, SyncCopyRightToLeft:
			if a.IsDir {
				return 0
			}
			return 1
		case SyncDeleteLeft, SyncDeleteRight:
			if a.IsDir {
				return 3
			}
			return 2
		default:
			return 4
		}
	}
	slices.SortStableFunc(indexes, func(a, b int) int {
		ga, gb := group(plan.Actions[a]), group(plan.Actions[b])
		if ga != gb {
			return ga - gb
		}
		if ga == 3 {
			return strings.Count(plan.Actions[b].Rel, "/") -
				strings.Count(plan.Actions[a].Rel, "/")
		}
		return 0
	})
	applied := 0
	var failures []error
	for _, i := range indexes {
		action := plan.Actions[i]
		if err := applySyncAction(plan, action); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", action.Rel, err))
			continue
		}
		applied++
	}
	return applied, errors.Join(failures...)
}

func applySyncAction(plan SyncPlan, action SyncAction) error {
	if err := cleanFolderRel(action.Rel); err != nil {
		return err
	}
	switch action.Kind {
	case SyncConflict:
		return fmt.Errorf("conflict (%s) — resolve it manually, it is never applied", action.Reason)
	case SyncCopyLeftToRight, SyncCopyRightToLeft:
		srcRoot, dstRoot := plan.Left, plan.Right
		if action.Kind == SyncCopyRightToLeft {
			srcRoot, dstRoot = plan.Right, plan.Left
		}
		if action.IsDir {
			if err := checkNoSymlinkParents(dstRoot, action.Rel); err != nil {
				return err
			}
			dst := filepath.Join(dstRoot, filepath.FromSlash(action.Rel))
			if info, err := os.Lstat(dst); err == nil {
				if info.IsDir() {
					return nil
				}
				return fmt.Errorf("%s in %s is not a folder", action.Rel, dstRoot)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return os.MkdirAll(dst, 0o755)
		}
		if err := CopyFolderFile(srcRoot, dstRoot, action.Rel, true); err != nil {
			return err
		}
		// Preserve the source time so the copy does not look
		// newer than its origin on the next plan. A symlink's
		// time cannot be set with the standard library; its
		// content hash already compares same.
		src := filepath.Join(srcRoot, filepath.FromSlash(action.Rel))
		if info, err := os.Lstat(src); err == nil && info.Mode().IsRegular() {
			dst := filepath.Join(dstRoot, filepath.FromSlash(action.Rel))
			if err := os.Chtimes(dst, info.ModTime(), info.ModTime()); err != nil {
				return err
			}
		}
		return nil
	case SyncDeleteLeft, SyncDeleteRight:
		root := plan.Left
		if action.Kind == SyncDeleteRight {
			root = plan.Right
		}
		if err := checkNoSymlinkParents(root, action.Rel); err != nil {
			return err
		}
		full := filepath.Join(root, filepath.FromSlash(action.Rel))
		info, err := os.Lstat(full)
		if errors.Is(err, os.ErrNotExist) {
			return nil // already gone: the action's end state holds
		}
		if err != nil {
			return err
		}
		if info.IsDir() != action.IsDir {
			kind := "file"
			if info.IsDir() {
				kind = "folder"
			}
			return fmt.Errorf("%s in %s is a %s now — re-plan before deleting", action.Rel, root, kind)
		}
		// os.Remove, never RemoveAll: a folder delete succeeds
		// only when empty, so unselected content cannot be
		// taken with it.
		return os.Remove(full)
	default:
		return fmt.Errorf("unknown sync action kind %q", action.Kind)
	}
}

// Extracting work out of a commit — IntelliJ's split commit.
// ExtractFromHead (lastgaps.go) covers whole files at HEAD;
// here a non-HEAD commit is split by driving an interactive
// rebase to an edit stop on it, and HEAD itself can be split
// below file granularity, hunk by hunk.

// CommitPushed reports whether hash is reachable from any
// remote-tracking branch — the warning trigger before
// rewriting a commit (extract, reword, interactive rebase),
// as of the last fetch. HeadPushed is this for HEAD.
func (r *Repo) CommitPushed(ctx context.Context, hash string) (bool, error) {
	resolved, err := r.resolveCommitRev(ctx, hash)
	if err != nil {
		return false, err
	}
	out, err := r.runner.Run(ctx, r.Root,
		"branch", "-r", "--contains", resolved, "--format=%(refname)")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// requireCleanTree refuses verb while anything is staged,
// unstaged or untracked, naming the first few paths.
func (r *Repo) requireCleanTree(ctx context.Context, verb string) error {
	changes, err := r.Status(ctx)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	names := make([]string, 0, len(changes))
	for _, c := range changes {
		names = append(names, c.Path)
	}
	shown, suffix := names, ""
	if len(names) > 5 {
		shown = names[:5]
		suffix = fmt.Sprintf(" and %d more", len(names)-5)
	}
	return fmt.Errorf(
		"cannot %s: the working tree is not clean (%s%s) — commit or stash first",
		verb, strings.Join(shown, ", "), suffix)
}

func validateExtractPaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("extract: no paths given")
	}
	seen := map[string]bool{}
	var extracted []string
	for _, p := range paths {
		if !validRepoPath(p) {
			return nil, fmt.Errorf("extract: bad path %q", p)
		}
		if !seen[p] {
			seen[p] = true
			extracted = append(extracted, p)
		}
	}
	return extracted, nil
}

// commitParents returns hash's parents, first first.
func (r *Repo) commitParents(ctx context.Context, hash string) ([]string, error) {
	out, err := r.runner.Run(ctx, r.Root, "log", "-1", "--format=%P", hash)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

// commitTouchedPaths is what hash changed against parent,
// renames named by their new path with the original beside it.
func (r *Repo) commitTouchedPaths(ctx context.Context, parent, hash string) (
	inCommit map[string]bool, renameOrig map[string]string, err error) {
	out, err := r.runner.Run(ctx, r.Root,
		"diff", "--name-status", "-z", "-M", parent, hash)
	if err != nil {
		return nil, nil, err
	}
	inCommit = map[string]bool{}
	renameOrig = map[string]string{}
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); {
		status := fields[i]
		if status == "" {
			i++
			continue
		}
		if status[0] == 'R' || status[0] == 'C' {
			if i+2 >= len(fields) {
				return nil, nil, fmt.Errorf("git diff --name-status: malformed record %q", status)
			}
			orig, renamed := fields[i+1], fields[i+2]
			inCommit[renamed] = true
			if status[0] == 'R' {
				renameOrig[renamed] = orig
			}
			i += 3
			continue
		}
		if i+1 >= len(fields) {
			return nil, nil, fmt.Errorf("git diff --name-status: malformed record %q", status)
		}
		inCommit[fields[i+1]] = true
		i += 2
	}
	return inCommit, renameOrig, nil
}

type commitIdentity struct {
	authorName, authorEmail, authorDate, message string
}

// captureCommitIdentity reads a commit's author and message
// before history moves, so a remainder can be recommitted as
// the original author with the message byte-exact.
func (r *Repo) captureCommitIdentity(ctx context.Context, hash string) (commitIdentity, error) {
	out, err := r.runner.Run(ctx, r.Root,
		"log", "-1", "--format=%an%x00%ae%x00%aI%x00%B", hash)
	if err != nil {
		return commitIdentity{}, err
	}
	parts := strings.SplitN(string(out), "\x00", 4)
	if len(parts) != 4 {
		return commitIdentity{}, fmt.Errorf("git log: malformed author record %q", out)
	}
	return commitIdentity{
		authorName: parts[0], authorEmail: parts[1], authorDate: parts[2],
		message: strings.TrimRight(parts[3], "\n"),
	}, nil
}

// recommitRemainder commits whatever is staged as id's author
// with id's message, returning the new HEAD hash, or "" when
// nothing is staged (the whole commit was extracted and no
// remainder exists). A hook or signing failure is git's error
// verbatim and nothing is committed.
func (r *Repo) recommitRemainder(ctx context.Context, id commitIdentity) (string, error) {
	staged, err := r.StagedFiles(ctx)
	if err != nil {
		return "", err
	}
	if len(staged) == 0 {
		return "", nil
	}
	gitDir, err := r.gitDir(ctx)
	if err != nil {
		return "", err
	}
	msgFile, err := os.CreateTemp(gitDir, "headlane-extract-*.msg")
	if err != nil {
		return "", err
	}
	msgName := msgFile.Name()
	defer os.Remove(msgName)
	body := id.message
	if body != "" {
		body += "\n"
	}
	if _, err := msgFile.WriteString(body); err != nil {
		msgFile.Close()
		return "", err
	}
	if err := msgFile.Close(); err != nil {
		return "", err
	}
	args := []string{"commit",
		"--author", id.authorName + " <" + id.authorEmail + ">",
		"-F", msgName, "--cleanup=verbatim"}
	if id.message == "" {
		args = append(args, "--allow-empty-message")
	}
	env := []string{"GIT_AUTHOR_DATE=" + id.authorDate}
	if _, err := r.runEnv(ctx, env, args...); err != nil {
		return "", err
	}
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("committed, but reading HEAD failed: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ExtractFromCommit splits a non-HEAD commit on the current
// branch: the named paths leave that commit, the remainder is
// recommitted in its place with the original message and
// author, the commits after it are replayed, and the extracted
// changes end up unstaged in the working tree. It returns the
// rewritten commit's hash, or "" when everything was extracted
// and the commit itself is gone. HEAD itself delegates to
// ExtractFromHead.
//
// The mechanics are an interactive rebase with an edit stop on
// the target (the same machinery, state directory and
// Continue/Abort banner as InteractiveRebase), a soft reset to
// its parent there, unstaging the extracted paths, recommitting
// the remainder, and continuing the rebase with the extracted
// changes unstaged in the tree. That last step is the honest
// limit: when a later commit touches an extracted path, git
// cannot replay it over the unstaged extraction, so the
// continue stops with the rebase left in progress — the error
// names that state, the rewritten commit's hash still returns,
// and the user stashes or moves the extracted files first —
// Abort needs them out of the way too when the extraction
// created an untracked file the original branch also holds —
// then Continues from the banner and restores them, or Aborts
// to restore the original branch exactly. A
// recommit failure at the edit stop likewise leaves the rebase
// stopped there with the remainder staged.
//
// Refused before anything moves: a dirty tree (untracked
// counts), a merge or root target (root is labelled, not
// handled — it has no parent to split against), a target not
// on the current branch, a merge commit anywhere in the
// replayed range, and a path that is not part of the target
// commit. Warning about a pushed target is the caller's, via
// CommitPushed, as with every other rewrite here.
func (r *Repo) ExtractFromCommit(ctx context.Context, hash string, paths []string) (string, error) {
	extracted, err := validateExtractPaths(paths)
	if err != nil {
		return "", err
	}
	if err := r.guardNoOperation(ctx, "extract from a commit"); err != nil {
		return "", err
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return "", errors.New(
			"nothing to extract from: this repository has no commits yet")
	}
	target, err := r.resolveCommitRev(ctx, hash)
	if err != nil {
		return "", fmt.Errorf("extract: %w", err)
	}
	if target == r.Head {
		return r.ExtractFromHead(ctx, extracted)
	}
	parents, err := r.commitParents(ctx, target)
	if err != nil {
		return "", err
	}
	switch {
	case len(parents) == 0:
		return "", fmt.Errorf(
			"cannot extract from root commit %s — it has no parent to split against",
			short(target))
	case len(parents) > 1:
		return "", fmt.Errorf(
			"cannot extract from merge commit %s — use Reset instead", short(target))
	}
	parent := parents[0]
	onBranch, err := r.isAncestor(ctx, target, "HEAD")
	if err != nil {
		return "", err
	}
	if !onBranch {
		return "", fmt.Errorf(
			"commit %s is not on the current branch — extract only splits commits in HEAD's history",
			short(target))
	}
	rangeCommits, err := r.planRangeCommits(ctx, parent)
	if err != nil {
		return "", err
	}
	for _, c := range rangeCommits {
		if len(c.Parents) > 1 {
			return "", fmt.Errorf(
				"cannot extract from %s: the replayed range contains merge commit %s — extract from a commit after the merge instead",
				short(target), short(c.Hash))
		}
	}
	if err := r.requireCleanTree(ctx, "extract from a commit"); err != nil {
		return "", err
	}
	inCommit, renameOrig, err := r.commitTouchedPaths(ctx, parent, target)
	if err != nil {
		return "", err
	}
	for _, p := range extracted {
		if !inCommit[p] {
			return "", fmt.Errorf(
				"cannot extract %s: it is not part of commit %s", p, short(target))
		}
	}
	identity, err := r.captureCommitIdentity(ctx, target)
	if err != nil {
		return "", err
	}

	steps := make([]RebaseStep, 0, len(rangeCommits))
	for _, c := range rangeCommits {
		action := RebasePick
		if c.Hash == target {
			action = RebaseEdit
		}
		steps = append(steps, RebaseStep{Hash: c.Hash, Action: action})
	}
	if err := r.InteractiveRebase(ctx, RebasePlan{Base: parent, Steps: steps}); err != nil {
		return "", r.extractStateError(ctx, target, err)
	}
	if kind, _ := r.RebaseStop(ctx); kind != "edit" {
		return "", r.extractStateError(ctx, target,
			errors.New("the rebase did not stop at the target commit"))
	}

	// At the edit stop HEAD is the target as replayed onto its
	// own parent: soft-reset, unstage the extraction (a
	// rename's original path with it), recommit the remainder.
	if _, err := r.runner.Run(ctx, r.Root, "reset", "--soft", parent); err != nil {
		return "", r.extractStateError(ctx, target, err)
	}
	unstage := []string{"restore", "--staged", "--"}
	for _, p := range extracted {
		unstage = append(unstage, literal(p))
		if orig, ok := renameOrig[p]; ok {
			unstage = append(unstage, literal(orig))
		}
	}
	if _, err := r.runner.Run(ctx, r.Root, unstage...); err != nil {
		return "", r.extractStateError(ctx, target, err)
	}
	remainder, err := r.recommitRemainder(ctx, identity)
	if err != nil {
		return "", r.extractStateError(ctx, target, err)
	}

	_, continueErr := r.runEnv(ctx, []string{"GIT_EDITOR=true"},
		"-c", "core.editor=true", "rebase", "--continue")
	if err := r.driveRebase(ctx, continueErr); err != nil {
		return remainder, r.extractStateError(ctx, target, err)
	}
	r.refreshHead(ctx)
	return remainder, nil
}

// extractStateError names the operation state an extract
// failure left behind, so the banner's Continue/Abort is the
// obvious next step and never a surprise.
func (r *Repo) extractStateError(ctx context.Context, target string, err error) error {
	op, opErr := r.OperationState(ctx)
	r.refreshHead(ctx)
	if opErr == nil && op != OpNone {
		return fmt.Errorf(
			"extract from commit %s: %w — a %s is left in progress with the extracted changes unstaged in the working tree; stash or move them first, then Continue, or Abort to restore the original branch",
			short(target), err, op)
	}
	return fmt.Errorf("extract from commit %s: %w", short(target), err)
}

// commitHunkPatch loads hash's diff for path against its
// parent (the empty tree for a root) as a parsed patch,
// refusing the shapes hunk extraction cannot split: merge
// commits, and whole-file-only changes (new/deleted/renamed/
// copied/mode/binary, an LFS pointer) with the reason.
func (r *Repo) commitHunkPatch(ctx context.Context, hash, p string) (rawPatch, error) {
	parents, err := r.commitParents(ctx, hash)
	if err != nil {
		return rawPatch{}, err
	}
	if len(parents) > 1 {
		return rawPatch{}, fmt.Errorf(
			"commit %s is a merge — no single-parent hunks to extract", short(hash))
	}
	var out []byte
	if len(parents) == 0 {
		out, err = r.runner.Run(ctx, r.Root,
			"diff-tree", "--root", "--no-commit-id", "-r", "-M", "-p",
			"--no-color", "-U3", hash, "--", literal(p))
	} else {
		out, err = r.runner.Run(ctx, r.Root,
			"diff", "--no-color", "-U3", "-M", parents[0], hash, "--", literal(p))
	}
	if err != nil {
		return rawPatch{}, err
	}
	if len(out) > maxDiffBytes {
		return rawPatch{}, fmt.Errorf(
			"%s in commit %s: %w (%d bytes, over 4 MiB)", p, short(hash), ErrFileTooLarge, len(out))
	}
	patch, err := parsePatch(string(out))
	if err != nil {
		return rawPatch{}, err
	}
	if len(patch.hunks) == 0 {
		return rawPatch{}, fmt.Errorf(
			"%s has no hunks in commit %s — it is not part of that commit, or changed without a text diff",
			p, short(hash))
	}
	if reason := wholeOnlyReason(Change{Path: p}, patch.header); reason != "" {
		return rawPatch{}, fmt.Errorf(
			"cannot extract hunks of %s from commit %s: %s — extract the whole file instead",
			p, short(hash), strings.Replace(reason,
				"stage or unstage the whole file", "extract the whole file", 1))
	}
	for _, hunk := range patch.hunks {
		for _, line := range hunk.Lines {
			if strings.Contains(line, "version https://git-lfs.github.com/spec/") {
				return rawPatch{}, fmt.Errorf(
					"cannot extract hunks of %s from commit %s: %s",
					p, short(hash), lfsPointerWholeOnly)
			}
		}
	}
	return patch, nil
}

// CommitHunks lists the hunks hash's change to path consists
// of, in diff order — the indexes ExtractHunksFromHead takes
// when hash is HEAD. Whole-file-only changes refuse with the
// reason, as extraction would.
func (r *Repo) CommitHunks(ctx context.Context, hash, p string) ([]Hunk, error) {
	if !validRepoPath(p) {
		return nil, fmt.Errorf("commit hunks: bad path %q", p)
	}
	resolved, err := r.resolveCommitRev(ctx, hash)
	if err != nil {
		return nil, err
	}
	patch, err := r.commitHunkPatch(ctx, resolved, p)
	if err != nil {
		return nil, err
	}
	return patch.hunks, nil
}

// ExtractHunksFromHead splits the HEAD commit below file
// granularity: the selected hunks of path leave the commit and
// stay behind as unstaged working-tree changes, everything
// else — the path's remaining hunks and every other file — is
// recommitted with the original message and author. It
// returns the remaining commit's hash, or "" when nothing
// remained and HEAD is the parent. Hunk indexes are
// CommitHunks' for HEAD and path.
//
// The tree must be clean (untracked counts), HEAD a non-merge
// commit with a parent, and path a plain text modification in
// it — new, deleted, renamed, mode-changed, binary and LFS
// pointer files are whole-file extraction's job and refuse
// with the reason. The mechanics mirror ExtractFromHead: a
// soft reset stages the whole commit, the selected hunks are
// reverse-applied to the index only (so the working tree keeps
// the full HEAD version and the extracted hunks are exactly
// the index-to-worktree difference), and the staged remainder
// recommits. A failure after the reset rolls HEAD softly back
// to the original commit — index and tree both return to it
// untouched, nothing extracted, nothing lost — and git's error
// returns verbatim.
func (r *Repo) ExtractHunksFromHead(ctx context.Context, p string, hunkIndexes []int) (string, error) {
	if !validRepoPath(p) {
		return "", fmt.Errorf("extract hunks: bad path %q", p)
	}
	if len(hunkIndexes) == 0 {
		return "", errors.New("extract hunks: no hunks selected")
	}
	if err := r.guardNoOperation(ctx, "extract hunks from HEAD"); err != nil {
		return "", err
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return "", errors.New(
			"nothing to extract from: this repository has no commits yet")
	}
	parents, err := r.commitParents(ctx, r.Head)
	if err != nil {
		return "", err
	}
	switch {
	case len(parents) == 0:
		return "", fmt.Errorf(
			"cannot extract hunks from root commit %s — it has no parent to split against",
			short(r.Head))
	case len(parents) > 1:
		return "", fmt.Errorf(
			"cannot extract hunks from merge commit %s — use Reset instead", short(r.Head))
	}
	parent := parents[0]
	if err := r.requireCleanTree(ctx, "extract hunks from HEAD"); err != nil {
		return "", err
	}
	patch, err := r.commitHunkPatch(ctx, r.Head, p)
	if err != nil {
		return "", err
	}
	seen := map[int]bool{}
	var selected []Hunk
	for _, index := range hunkIndexes {
		if index < 0 || index >= len(patch.hunks) {
			return "", fmt.Errorf(
				"extract hunks: hunk %d does not exist — %s has %d hunk(s) in HEAD",
				index, p, len(patch.hunks))
		}
		if !seen[index] {
			seen[index] = true
			selected = append(selected, patch.hunks[index])
		}
	}
	slices.SortFunc(selected, func(a, b Hunk) int { return a.Index - b.Index })
	identity, err := r.captureCommitIdentity(ctx, r.Head)
	if err != nil {
		return "", err
	}
	text, err := buildPatch(patch.header, selected)
	if err != nil {
		return "", err
	}

	original := r.Head
	rollback := func(err error) (string, error) {
		// Soft-reset back: the index returns to the original
		// commit and the tree never left it, so the repository
		// is exactly as before the attempt.
		_, _ = r.runner.Run(ctx, r.Root, "reset", "--soft", original)
		r.refreshHead(ctx)
		return "", err
	}
	if _, err := r.runner.Run(ctx, r.Root, "reset", "--soft", parent); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	if err := r.applyPatch(ctx, text, "--cached", "--reverse"); err != nil {
		return rollback(err)
	}
	remainder, err := r.recommitRemainder(ctx, identity)
	if err != nil {
		return rollback(err)
	}
	r.refreshHead(ctx)
	return remainder, nil
}

// PushBranches pushes each named local branch to the same
// branch name on remote, one explicit refspec per branch
// (refs/heads/<name>:refs/heads/<name>) — never force, never
// setting an upstream, whatever push.default says. It returns
// the branches actually pushed and an aggregated error naming
// each failure, so a partial success is reported as exactly
// that. An unknown remote fails before anything is pushed.
func (r *Repo) PushBranches(ctx context.Context, remote string, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, errors.New("push branches: no branches given")
	}
	if err := r.knownRemote(ctx, remote); err != nil {
		return nil, err
	}
	pushed := []string{}
	var failures []error
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if err := validTargetBranch(ctx, r, name); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
			continue
		}
		if _, err := r.runner.Run(ctx, r.Root,
			"show-ref", "--verify", "--quiet", "refs/heads/"+name); err != nil {
			failures = append(failures, fmt.Errorf("%s: no such local branch", name))
			continue
		}
		if _, err := r.runner.Run(ctx, r.Root, "push", remote,
			"refs/heads/"+name+":refs/heads/"+name); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
			continue
		}
		pushed = append(pushed, name)
	}
	return pushed, errors.Join(failures...)
}

// UpdateBranchesFF fast-forwards each named non-current branch
// to its upstream, UpdateBranchFF per branch (one fetch with
// an explicit destination refspec each, so git itself refuses
// a non-fast-forward). It returns the branches actually
// updated and an aggregated error naming each failure; the
// current branch, a worktree-checked-out branch and a branch
// without an upstream fail per-branch, as UpdateBranchFF
// refuses them.
func (r *Repo) UpdateBranchesFF(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, errors.New("update branches: no branches given")
	}
	updated := []string{}
	var failures []error
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if _, err := r.UpdateBranchFF(ctx, name); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
			continue
		}
		updated = append(updated, name)
	}
	return updated, errors.Join(failures...)
}

// DiffTool is one known external diff tool: the command
// template LaunchExternalDiff accepts ({local}/{remote}
// placeholders) and whether its binary is on PATH right now.
type DiffTool struct {
	Name     string
	Command  string
	Detected bool
}

// DiffToolPresets lists the known external diff tools with
// their command templates, detected via PATH lookup — the
// Settings picker offers the detected ones and can still show
// the rest as installable options. Detection is a PATH fact,
// not a promise the tool runs; launching stays
// LaunchExternalDiff's verbatim error.
func DiffToolPresets() []DiffTool {
	return diffToolPresets(exec.LookPath)
}

func diffToolPresets(lookPath func(string) (string, error)) []DiffTool {
	presets := []struct{ name, binary, command string }{
		{"Visual Studio Code", "code", "code --diff {local} {remote}"},
		{"Beyond Compare", "bcomp", "bcomp {local} {remote}"},
		{"KDiff3", "kdiff3", "kdiff3 {local} {remote}"},
		{"Meld", "meld", "meld {local} {remote}"},
		{"P4Merge", "p4merge", "p4merge {local} {remote}"},
		{"FileMerge", "opendiff", "opendiff {local} {remote}"},
	}
	tools := make([]DiffTool, 0, len(presets))
	for _, preset := range presets {
		_, err := lookPath(preset.binary)
		tools = append(tools, DiffTool{
			Name: preset.name, Command: preset.command, Detected: err == nil,
		})
	}
	return tools
}

// SetLocalHistoryLabel sets (or clears, with "") the label of
// one local-history entry — IntelliJ's "put label" on a
// snapshot the user wants to find again. The index is
// rewritten atomically; content files are untouched.
func (r *Repo) SetLocalHistoryLabel(ctx context.Context, id, label string) error {
	label = strings.TrimSpace(label)
	if utf8.RuneCountInString(label) > 200 {
		return errors.New("local history: label is over 200 characters")
	}
	for _, c := range label {
		if c < ' ' || c == 0x7f {
			return errors.New("local history: label contains control characters")
		}
	}
	if !validLocalHistoryID(id) {
		return fmt.Errorf("no such local history entry: %s", id)
	}
	dir, entries, err := r.loadLocalHistory(ctx)
	if err != nil {
		return err
	}
	for i := range entries {
		if entries[i].ID == id {
			entries[i].Label = label
			return saveLocalHistory(dir, entries)
		}
	}
	return fmt.Errorf("no such local history entry: %s", id)
}

// RestoreLocalHistoryDir restores a whole directory to its
// local-history state at atTime: for every path under dir
// ("" or "." for the repository root) with a snapshot at or
// before atTime, the latest such snapshot is written back.
// Each file's current content is snapshotted first under
// "before-restore" (RestoreLocalHistory), so the directory
// restore is itself undoable file by file; the caller
// confirms before calling, naming the loss. A path with no
// snapshot that old is left exactly as it is — local history
// only knows files Headlane snapshotted, so restoring never
// deletes a file it has no record of. It returns the restored
// paths, sorted, with per-file failures aggregated.
func (r *Repo) RestoreLocalHistoryDir(ctx context.Context, dir string, atTime time.Time) ([]string, error) {
	if atTime.IsZero() {
		return nil, errors.New("local history: restore time is required")
	}
	prefix := ""
	if dir != "" && dir != "." {
		if err := cleanTreePath(dir); err != nil {
			return nil, fmt.Errorf("local history: %w", err)
		}
		prefix = dir + "/"
	}
	_, entries, err := r.loadLocalHistory(ctx)
	if err != nil {
		return nil, err
	}
	// Latest snapshot at or before atTime per path; append
	// order breaks timestamp ties, as in ListLocalHistory.
	type choice struct {
		id    string
		at    time.Time
		order int
	}
	chosen := map[string]choice{}
	for i, e := range entries {
		if prefix != "" && !strings.HasPrefix(e.Path, prefix) {
			continue
		}
		if e.Time.After(atTime) {
			continue
		}
		if current, ok := chosen[e.Path]; !ok ||
			e.Time.After(current.at) ||
			(e.Time.Equal(current.at) && i > current.order) {
			chosen[e.Path] = choice{id: e.ID, at: e.Time, order: i}
		}
	}
	paths := make([]string, 0, len(chosen))
	for p := range chosen {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	restored := []string{}
	var failures []error
	for _, p := range paths {
		if err := r.RestoreLocalHistory(ctx, chosen[p].id); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", p, err))
			continue
		}
		restored = append(restored, p)
	}
	return restored, errors.Join(failures...)
}
