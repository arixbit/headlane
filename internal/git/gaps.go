package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Everyday-gap operations: undo last commit, push up to a commit,
// fast-forward another branch, delete merged branches, CRLF
// detection/renormalize, directory and selection history, tree
// listing at a revision, and the two conflict-resolution helpers
// (apply non-conflicting, revert a resolution). Same rules as the
// rest of the engine: real git plumbing, nothing discarded
// silently, git's own refusal verbatim where git is the judge.

// UndoResult is what UndoLastCommit undid.
type UndoResult struct {
	Hash    string // the undone commit
	Message string // its full message (also the changelist draft)
	Files   []string
	// Pushed is whether the commit was reachable from a
	// remote-tracking branch before the undo (HeadPushed): undoing
	// it rewrites published history, so the caller warns.
	Pushed bool
}

// UndoLastCommit is IntelliJ's Undo Commit: HEAD moves back one
// commit (soft reset, so the commit's changes return staged) and
// the files land in changelistID with the commit message as that
// list's draft, made active. changelistID "" means the currently
// active list; an unknown ID is refused before anything moves.
// Other staged and working-tree changes are preserved exactly —
// a soft reset touches neither index nor worktree.
//
// A root commit has no parent to reset to: the branch ref HEAD
// points at is deleted instead, leaving an unborn branch with the
// index and worktree intact (the root's files staged as new).
// That only works on a branch; a detached root HEAD is refused,
// because deleting a detached HEAD would delete the HEAD file
// itself and break the repository. Merge HEADs are refused too:
// undoing a merge is a reset decision, not an undo.
func (r *Repo) UndoLastCommit(ctx context.Context, changelistID string) (UndoResult, error) {
	var result UndoResult
	if err := r.guardNoOperation(ctx, "undo the last commit"); err != nil {
		return result, err
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return result, errors.New("nothing to undo: this repository has no commits yet")
	}
	out, err := r.runner.Run(ctx, r.Root, "log", "-1", "--format=%P", "HEAD")
	if err != nil {
		return result, err
	}
	parents := strings.Fields(string(out))
	if len(parents) > 1 {
		return result, fmt.Errorf("cannot undo merge commit %s — use Reset instead", short(r.Head))
	}
	// Validate the destination list before HEAD moves: a typo'd ID
	// must not leave the commit undone with nowhere to put it. A
	// corrupt changelists file also stops here, since saving later
	// would overwrite it.
	state, err := r.LoadChangelists(ctx)
	if err != nil {
		return result, err
	}
	target := changelistID
	if target == "" {
		target = state.ActiveID
	}
	if _, ok := state.List(target); !ok {
		return result, fmt.Errorf("no such changelist: %s", changelistID)
	}
	pushed, err := r.HeadPushed(ctx)
	if err != nil {
		return result, err
	}
	message, err := r.HeadMessage(ctx)
	if err != nil {
		return result, err
	}
	// diff-tree --root covers the root commit too (against the
	// empty tree); -M names a rename by its new path, which is the
	// path status and the changelist will know it by.
	out, err = r.runner.Run(ctx, r.Root,
		"diff-tree", "--root", "--no-commit-id", "-r", "-M", "--name-only", "-z", "HEAD")
	if err != nil {
		return result, err
	}
	files := []string{}
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	result = UndoResult{Hash: r.Head, Message: message, Files: files, Pushed: pushed}

	if len(parents) == 1 {
		if _, err := r.runner.Run(ctx, r.Root, "reset", "--soft", "HEAD~1"); err != nil {
			r.refreshHead(ctx)
			return UndoResult{}, err
		}
	} else {
		// Root commit. On a branch, deleting HEAD dereferences to
		// the branch ref and leaves HEAD symbolic to an unborn
		// branch; index and worktree are untouched. The old-value
		// guard keeps a HEAD that moved under us from being
		// deleted blind.
		if r.Branch == "" {
			return UndoResult{}, errors.New(
				"cannot undo the root commit on a detached HEAD — check out a branch first")
		}
		if _, err := r.runner.Run(ctx, r.Root, "update-ref", "-d", "HEAD", result.Hash); err != nil {
			r.refreshHead(ctx)
			return UndoResult{}, err
		}
	}
	r.refreshHead(ctx)

	if err := state.Assign(files, target); err != nil {
		return result, fmt.Errorf("undid commit %s, but assigning its files failed: %w",
			short(result.Hash), err)
	}
	state.SetMessage(target, message)
	if err := state.SetActive(target); err != nil {
		return result, fmt.Errorf("undid commit %s, but activating its changelist failed: %w",
			short(result.Hash), err)
	}
	if err := r.SaveChangelists(ctx, state); err != nil {
		return result, fmt.Errorf("undid commit %s, but saving the changelist failed: %w",
			short(result.Hash), err)
	}
	return result, nil
}

// isAncestor reports whether anc is an ancestor of (or equal to)
// desc. Both must already resolve to commits; then a non-zero
// exit is git's "no", not a failure.
func (r *Repo) isAncestor(ctx context.Context, anc, desc string) (bool, error) {
	if _, err := r.runner.Run(ctx, r.Root,
		"merge-base", "--is-ancestor", anc, desc); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil
	}
	return true, nil
}

// upstreamConfig reads branch.<name>.remote/.merge. ok is false
// when no upstream is configured; a merge ref that is not a
// branch is an error, since nothing here can push/fetch it as one.
func (r *Repo) upstreamConfig(ctx context.Context, branch string) (remote, upstreamBranch string, ok bool, err error) {
	remoteOut, remoteErr := r.runner.Run(ctx, r.Root,
		"config", "--get", "branch."+branch+".remote")
	mergeOut, mergeErr := r.runner.Run(ctx, r.Root,
		"config", "--get", "branch."+branch+".merge")
	if remoteErr != nil || mergeErr != nil {
		return "", "", false, nil
	}
	remote = strings.TrimSpace(string(remoteOut))
	merge := strings.TrimSpace(string(mergeOut))
	upstreamBranch, isBranch := strings.CutPrefix(merge, "refs/heads/")
	if remote == "" || !isBranch || upstreamBranch == "" {
		return "", "", false, fmt.Errorf(
			"branch %s tracks %s on %s, which is not a branch", branch, merge, remote)
	}
	return remote, upstreamBranch, true, nil
}

// upstreamRef is the local ref that mirrors the upstream: the
// remote-tracking ref, or the local branch itself when the
// upstream is this repository (remote ".").
func upstreamRef(remote, branch string) string {
	if remote == "." {
		return "refs/heads/" + branch
	}
	return "refs/remotes/" + remote + "/" + branch
}

// checkUpstreamRemote refuses an upstream remote that is neither
// a configured remote nor "." (a URL upstream has no
// remote-tracking ref to reason about).
func (r *Repo) checkUpstreamRemote(ctx context.Context, remote string) error {
	if remote == "." {
		return nil
	}
	return r.knownRemote(ctx, remote)
}

// PushUpToPreview is Push Up to Here before it happens: where the
// commits would go and which ones they are.
type PushUpToPreview struct {
	Remote  string
	Branch  string // target branch on the remote (the upstream's)
	Commits []Commit
}

// PreviewPushUpTo lists the commits pushing hash to the current
// branch's upstream would send: upstream..hash, newest first.
// The current branch must have an upstream whose ref is known
// locally, and hash must sit on the current branch at or ahead
// of the upstream — anything else (a commit from another branch,
// one already pushed past, a diverged point) is refused with the
// reason, because "up to here" only means something on the line
// between the upstream and HEAD. Local only; never contacts the
// remote. An empty Commits means hash is the upstream itself:
// already pushed, pushing is a no-op.
func (r *Repo) PreviewPushUpTo(ctx context.Context, hash string) (PushUpToPreview, error) {
	preview, _, err := r.previewPushUpTo(ctx, hash)
	return preview, err
}

func (r *Repo) previewPushUpTo(ctx context.Context, hash string) (PushUpToPreview, string, error) {
	var preview PushUpToPreview
	r.refreshHead(ctx)
	if r.Branch == "" || r.Head == "" {
		return preview, "", ErrNoBranch
	}
	info, err := r.PushInfo(ctx)
	if err != nil {
		return preview, "", err
	}
	if !info.HasUpstream() {
		return preview, "", fmt.Errorf(
			"branch %s has no upstream — push it once with an upstream before pushing up to a commit",
			r.Branch)
	}
	if err := r.checkUpstreamRemote(ctx, info.UpstreamRemote); err != nil {
		return preview, "", err
	}
	if err := validTargetBranch(ctx, r, info.UpstreamBranch); err != nil {
		return preview, "", err
	}
	tracking := upstreamRef(info.UpstreamRemote, info.UpstreamBranch)
	if _, err := r.runner.Run(ctx, r.Root,
		"show-ref", "--verify", "--quiet", tracking); err != nil {
		return preview, "", fmt.Errorf(
			"upstream %s is not known locally — fetch first", info.Upstream)
	}
	resolved, err := r.resolveCommitRev(ctx, hash)
	if err != nil {
		return preview, "", fmt.Errorf("cannot push up to %q: %w", hash, err)
	}
	onBranch, err := r.isAncestor(ctx, resolved, "HEAD")
	if err != nil {
		return preview, "", err
	}
	if !onBranch {
		return preview, "", fmt.Errorf(
			"commit %s is not on the current branch %s — push up to only works for commits between the upstream and HEAD",
			short(resolved), r.Branch)
	}
	ahead, err := r.isAncestor(ctx, tracking, resolved)
	if err != nil {
		return preview, "", err
	}
	if !ahead {
		already, err := r.isAncestor(ctx, resolved, tracking)
		if err != nil {
			return preview, "", err
		}
		if already {
			return preview, "", fmt.Errorf(
				"commit %s is already on upstream %s — nothing to push up to it",
				short(resolved), info.Upstream)
		}
		return preview, "", fmt.Errorf(
			"commit %s has diverged from upstream %s — update the branch before pushing",
			short(resolved), info.Upstream)
	}
	out, err := r.runner.Run(ctx, r.Root,
		"log", "--topo-order", tracking+".."+resolved, logFormat)
	if err != nil {
		return preview, "", err
	}
	commits, err := ParseLog(out)
	if err != nil {
		return preview, "", err
	}
	if commits == nil {
		commits = []Commit{}
	}
	preview = PushUpToPreview{
		Remote: info.UpstreamRemote, Branch: info.UpstreamBranch, Commits: commits,
	}
	return preview, resolved, nil
}

// PushUpTo pushes hash — and only up to hash — to the current
// branch's upstream: git push <remote> <hash>:refs/heads/<branch>.
// No force, and the upstream config is never touched (it already
// exists; PreviewPushUpTo's checks all run again first). A
// rejection (the remote moved since the last fetch) is git's
// error verbatim.
func (r *Repo) PushUpTo(ctx context.Context, hash string) error {
	preview, resolved, err := r.previewPushUpTo(ctx, hash)
	if err != nil {
		return err
	}
	_, err = r.runner.Run(ctx, r.Root, "push", preview.Remote,
		resolved+":refs/heads/"+preview.Branch)
	return err
}

// UpdateBranchFF fast-forwards a non-current local branch to its
// upstream without checking it out — IntelliJ's Update on a
// branch in the Branches popup. It is one fetch with an explicit
// destination refspec, so git itself refuses a non-fast-forward
// and its error returns verbatim; the remote-tracking ref is
// updated by the same fetch. The current branch and any branch
// checked out in a linked worktree are refused (fetching into a
// checked-out branch would strand that worktree's index), as is
// a branch with no upstream. Returns the branch's new hash.
func (r *Repo) UpdateBranchFF(ctx context.Context, name string) (string, error) {
	r.refreshHead(ctx)
	if name == "" || strings.HasPrefix(name, "-") {
		return "", fmt.Errorf("invalid branch name %q", name)
	}
	if name == r.Branch {
		return "", fmt.Errorf(
			"%s is the current branch — use Update Project instead", name)
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"show-ref", "--verify", "--quiet", "refs/heads/"+name); err != nil {
		return "", fmt.Errorf("no such local branch: %s", name)
	}
	trees, err := r.Worktrees(ctx)
	if err != nil {
		return "", err
	}
	for _, tree := range trees {
		if tree.Branch == name {
			return "", fmt.Errorf(
				"branch %s is checked out in worktree %s — update it there", name, tree.Path)
		}
	}
	remote, upstreamBranch, ok, err := r.upstreamConfig(ctx, name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("branch %s has no upstream to update from", name)
	}
	if err := r.checkUpstreamRemote(ctx, remote); err != nil {
		return "", err
	}
	if err := validTargetBranch(ctx, r, upstreamBranch); err != nil {
		return "", err
	}
	if _, err := r.runner.Run(ctx, r.Root, "fetch", remote,
		"refs/heads/"+upstreamBranch+":refs/heads/"+name); err != nil {
		return "", err
	}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "refs/heads/"+name)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// MergedBranches lists local branches fully merged into HEAD,
// current branch excluded — the Delete Merged Branches dialog's
// candidates, in git's (alphabetical) order. Branches checked
// out in linked worktrees are listed; deleting one is refused
// by git and reported by DeleteBranches. No HEAD means none.
func (r *Repo) MergedBranches(ctx context.Context) ([]string, error) {
	r.refreshHead(ctx)
	merged := []string{}
	if r.Head == "" {
		return merged, nil
	}
	out, err := r.runner.Run(ctx, r.Root,
		"branch", "--merged", "HEAD", "--format=%(refname)")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		name, ok := strings.CutPrefix(strings.TrimSpace(line), "refs/heads/")
		if ok && name != "" && name != r.Branch {
			merged = append(merged, name)
		}
	}
	return merged, nil
}

// DeleteBranches deletes each named branch with git's safe
// delete (-d: merged only, never forced), continuing past
// failures. Protected branches are the caller's filter (the
// engine does not read UI settings); the current branch is
// refused here as everywhere. Returns the branches actually
// deleted and an aggregated error naming each failure, so a
// partial success is reported as exactly that.
func (r *Repo) DeleteBranches(ctx context.Context, names []string) ([]string, error) {
	r.refreshHead(ctx)
	deleted := []string{}
	var failures []error
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if name != "" && name == r.Branch {
			failures = append(failures,
				fmt.Errorf("%s: cannot delete the current branch", name))
			continue
		}
		if _, err := r.runner.Run(ctx, r.Root, "branch", "-d", "--", name); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
			continue
		}
		deleted = append(deleted, name)
	}
	return deleted, errors.Join(failures...)
}

// CRLFReport is the line-ending picture: the config in effect
// and the working-tree files carrying CRLF that git would not
// keep as CRLF.
type CRLFReport struct {
	// AutoCRLF is core.autocrlf, EOL is core.eol, each "" when
	// unset (git's defaults then apply).
	AutoCRLF string
	EOL      string
	// Files are tracked text files whose working copy contains
	// CRLF while their eol attribute is not crlf — eol=lf (the
	// renormalize case) or unset/unspecified. Binary files
	// (NUL-sniffed, or binary/-text by attribute) and files with
	// eol=crlf are excluded. Sorted.
	Files []string
}

// crlfScanLimit bounds the CRLF scan: changed tracked files are
// checked first, then the index in ls-files order, 2000 files
// total. A monorepo scan stays a dialog-open cost, not a crawl.
const crlfScanLimit = 2000

// CRLFReport scans tracked working-tree files for CRLF line
// endings that disagree with their eol attribute (see the Files
// field for the exact definition). Read-only.
func (r *Repo) CRLFReport(ctx context.Context) (CRLFReport, error) {
	report := CRLFReport{
		AutoCRLF: strings.ToLower(r.configValue(ctx, "core.autocrlf")),
		EOL:      strings.ToLower(r.configValue(ctx, "core.eol")),
		Files:    []string{},
	}
	// Candidates: tracked changes first (the files a commit would
	// touch), then everything in the index, deduped and capped.
	var candidates []string
	seen := map[string]bool{}
	add := func(path string) {
		if path != "" && !seen[path] && len(candidates) < crlfScanLimit {
			seen[path] = true
			candidates = append(candidates, path)
		}
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return report, err
	}
	for _, c := range changes {
		if !c.Untracked() {
			add(c.Path)
		}
	}
	tracked, err := r.TrackedFiles(ctx)
	if err != nil {
		return report, err
	}
	for _, path := range tracked {
		add(path)
	}

	var crlf []string
	for _, path := range candidates {
		has, err := r.fileHasCRLF(path)
		if err != nil {
			return report, err
		}
		if has {
			crlf = append(crlf, path)
		}
	}
	if len(crlf) == 0 {
		return report, nil
	}
	attrs, err := r.checkAttrs(ctx, crlf, "eol", "text", "binary")
	if err != nil {
		return report, err
	}
	for _, path := range crlf {
		a := attrs[path]
		if a["eol"] == "crlf" || a["binary"] == "set" || a["text"] == "unset" {
			continue
		}
		report.Files = append(report.Files, path)
	}
	slices.Sort(report.Files)
	return report, nil
}

// fileHasCRLF streams one working-tree file looking for a CRLF
// pair. Missing, deleted, symlinked and non-regular paths are
// simply not CRLF files; a NUL in the first 8KiB (git's own
// binary heuristic) makes it binary and also not one.
func (r *Repo) fileHasCRLF(path string) (bool, error) {
	full, err := r.worktreePath(path)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	f, err := os.Open(full)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, 64<<10)
	var scanned int64
	prevCR := false
	for {
		n, readErr := f.Read(buf)
		chunk := buf[:n]
		if scanned < 8192 {
			head := chunk
			if scanned+int64(len(head)) > 8192 {
				head = head[:8192-scanned]
			}
			if bytes.IndexByte(head, 0) >= 0 {
				return false, nil
			}
		}
		scanned += int64(n)
		if prevCR && n > 0 && chunk[0] == '\n' {
			return true, nil
		}
		if bytes.Contains(chunk, []byte("\r\n")) {
			return true, nil
		}
		prevCR = n > 0 && chunk[n-1] == '\r'
		if readErr == io.EOF {
			return false, nil
		}
		if readErr != nil {
			return false, readErr
		}
	}
}

// checkAttrs asks git for the named attributes of paths via
// check-attr --stdin -z: path -> attr -> value ("lf", "set",
// "unset", "unspecified", ...).
func (r *Repo) checkAttrs(ctx context.Context, paths []string, attrs ...string) (map[string]map[string]string, error) {
	args := append([]string{"check-attr", "-z", "--stdin"}, attrs...)
	capture, err := runGitCapture(ctx, r.Root,
		strings.Join(paths, "\x00")+"\x00", args...)
	if err != nil {
		return nil, err
	}
	if capture.exitCode != 0 {
		return nil, fmt.Errorf("git check-attr: %s", strings.TrimSpace(capture.stderr))
	}
	result := map[string]map[string]string{}
	fields := strings.Split(capture.stdout, "\x00")
	for i := 0; i+2 < len(fields); i += 3 {
		path, attr, value := fields[i], fields[i+1], fields[i+2]
		if path == "" {
			continue
		}
		if result[path] == nil {
			result[path] = map[string]string{}
		}
		result[path][attr] = value
	}
	return result, nil
}

// Renormalize is git add --renormalize .: every tracked file is
// run through the clean filter again and staged, so files whose
// line endings disagree with .gitattributes (the CRLFReport
// list) land in the index normalized. Untracked files are not
// added — --renormalize only re-adds tracked ones. This stages;
// the caller confirms first. Refused mid-operation, where the
// index holds conflict stages.
func (r *Repo) Renormalize(ctx context.Context) error {
	if err := r.guardNoOperation(ctx, "renormalize"); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "add", "--renormalize", ".")
	return err
}

// historyLimit applies FileHistory's default.
func historyLimit(limit int) int {
	if limit <= 0 {
		return 200
	}
	return limit
}

// DirHistory is FileHistory for a directory: commits touching
// anything under dir, newest first, with line counts aggregated
// over the files the commit changed there. No --follow (a
// directory has no single rename chain to follow), so each
// entry's Path is dir itself and OrigPath is empty. rev ""
// starts at HEAD; limit <= 0 means 200; hasMore reports older
// entries beyond the limit.
func (r *Repo) DirHistory(ctx context.Context, rev, dir string, limit int) ([]FileHistoryEntry, bool, error) {
	if !validPath(dir) {
		return nil, false, fmt.Errorf("directory history: bad path %q", dir)
	}
	if rev != "" && !validRev(rev) {
		return nil, false, fmt.Errorf("directory history: bad revision %q", rev)
	}
	limit = historyLimit(limit)
	r.refreshHead(ctx)
	if rev == "" && r.Head == "" {
		return []FileHistoryEntry{}, false, nil
	}
	cleanDir := filepath.ToSlash(filepath.Clean(dir))
	args := []string{"log", "-M",
		"--format=%x1e%H%x00%h%x00%s%x00%an%x00%ae%x00%aI%x00%P",
		"--numstat", "-z", "-n", strconv.Itoa(limit + 1)}
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "--", literal(cleanDir))
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, false, err
	}
	entries, err := parseDirHistory(out, cleanDir)
	if err != nil {
		return nil, false, err
	}
	if len(entries) > limit {
		return entries[:limit], true, nil
	}
	return entries, false, nil
}

// parseDirHistory parses DirHistory's log output: the FileHistory
// record shape, but the numstat tail may hold many files, whose
// counts aggregate into the one entry.
func parseDirHistory(out []byte, dir string) ([]FileHistoryEntry, error) {
	entries := []FileHistoryEntry{}
	for _, record := range strings.Split(string(out), "\x1e") {
		if strings.Trim(record, "\n\x00") == "" {
			continue
		}
		parts := strings.SplitN(record, "\x00", 8)
		if len(parts) < 7 {
			return nil, fmt.Errorf("git log: malformed record %q", record)
		}
		commit, err := parseHistoryHeader(parts)
		if err != nil {
			return nil, err
		}
		entry := FileHistoryEntry{Commit: commit, Path: dir}
		if len(parts) == 8 {
			files, err := ParseNumstat([]byte(strings.TrimPrefix(parts[7], "\n")))
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				entry.Added += f.Added
				entry.Deleted += f.Deleted
				entry.Binary = entry.Binary || f.Binary
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// parseHistoryHeader builds the Commit from the seven header
// fields DirHistory/SelectionHistory share; the seventh
// (parents) may carry a trailing newline/patch, of which only
// the first line is parents.
func parseHistoryHeader(parts []string) (Commit, error) {
	date, err := time.Parse(time.RFC3339, parts[5])
	if err != nil {
		return Commit{}, fmt.Errorf("git log: bad date %q: %w", parts[5], err)
	}
	parentsLine, _, _ := strings.Cut(parts[6], "\n")
	return Commit{
		Hash: parts[0], Short: parts[1], Subject: parts[2],
		Author: parts[3], AuthorEmail: parts[4],
		Date: date, Parents: strings.Fields(parentsLine),
	}, nil
}

// SelectionHistory is IntelliJ's history for a selection: commits
// that changed lines start..end (1-based, inclusive) of path,
// via git log -L. rev "" starts at HEAD (path is its name
// there); limit <= 0 means 200; hasMore reports older entries
// beyond the limit. -L supports no numstat, so Added/Deleted
// count the +/- lines of the -L patch itself, and Path is the
// file's name at each commit as the patch header gives it.
func (r *Repo) SelectionHistory(ctx context.Context, rev, path string, start, end, limit int) ([]FileHistoryEntry, bool, error) {
	if !validPath(path) || strings.ContainsAny(path, "\n\r") {
		return nil, false, fmt.Errorf("selection history: bad path %q", path)
	}
	if rev != "" && !validRev(rev) {
		return nil, false, fmt.Errorf("selection history: bad revision %q", rev)
	}
	if start < 1 || end < start {
		return nil, false, fmt.Errorf(
			"selection history: invalid line range %d-%d (1-based, start <= end)", start, end)
	}
	limit = historyLimit(limit)
	r.refreshHead(ctx)
	if rev == "" && r.Head == "" {
		return []FileHistoryEntry{}, false, nil
	}
	args := []string{"log",
		"--format=%x1e%H%x00%h%x00%s%x00%an%x00%ae%x00%aI%x00%P",
		"-n", strconv.Itoa(limit + 1)}
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "-L", fmt.Sprintf("%d,%d:%s", start, end, path))
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, false, err
	}
	entries, err := parseSelectionHistory(out, path)
	if err != nil {
		return nil, false, err
	}
	if len(entries) > limit {
		return entries[:limit], true, nil
	}
	return entries, false, nil
}

// parseSelectionHistory parses the -L log output: header fields,
// then the patch. Counts come from hunk lines only, so the
// ---/+++ headers never count as changes.
func parseSelectionHistory(out []byte, path string) ([]FileHistoryEntry, error) {
	entries := []FileHistoryEntry{}
	for _, record := range strings.Split(string(out), "\x1e") {
		if strings.Trim(record, "\n\x00") == "" {
			continue
		}
		parts := strings.SplitN(record, "\x00", 7)
		if len(parts) < 7 {
			return nil, fmt.Errorf("git log -L: malformed record %q", record)
		}
		commit, err := parseHistoryHeader(parts)
		if err != nil {
			return nil, err
		}
		entry := FileHistoryEntry{Commit: commit, Path: path}
		_, patch, _ := strings.Cut(parts[6], "\n")
		inHunk := false
		for _, line := range splitLines(patch) {
			trimmed := strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(trimmed, "+++ b/"):
				// The name at this commit (renames included);
				// git quotes unusual paths, which stay the
				// queried name rather than a quoted string.
				if name := strings.TrimPrefix(trimmed, "+++ b/"); !strings.HasPrefix(name, "\"") {
					entry.Path = name
				}
			case strings.HasPrefix(trimmed, "Binary files"):
				entry.Binary = true
			case strings.HasPrefix(trimmed, "@@"):
				inHunk = true
			case inHunk && strings.HasPrefix(line, "+"):
				entry.Added++
			case inHunk && strings.HasPrefix(line, "-"):
				entry.Deleted++
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// TreeEntry is one entry of a revision's tree.
type TreeEntry struct {
	Path string
	Dir  bool
	// Size is the blob size in bytes; 0 for directories and
	// gitlinks (submodules), whose size git does not report.
	Size int64
}

// treeEntryLimit caps TreeAtRevision: beyond it the caller gets
// a clear error instead of an unbounded listing.
const treeEntryLimit = 10000

// TreeAtRevision lists rev's whole tree recursively (git ls-tree
// -r -t -l), directories included, in git's order. rev "" means
// HEAD. More than 10000 entries is an error naming the cap.
func (r *Repo) TreeAtRevision(ctx context.Context, rev string) ([]TreeEntry, error) {
	if rev == "" {
		r.refreshHead(ctx)
		if r.Head == "" {
			return nil, errors.New("no HEAD to list the tree of: this repository has no commits yet")
		}
		rev = "HEAD"
	}
	if !validRev(rev) {
		return nil, fmt.Errorf("tree at revision: bad revision %q", rev)
	}
	out, err := r.runner.Run(ctx, r.Root, "ls-tree", "-r", "-t", "-l", "-z", rev)
	if err != nil {
		return nil, err
	}
	var records []string
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec != "" {
			records = append(records, rec)
		}
	}
	if len(records) > treeEntryLimit {
		return nil, fmt.Errorf(
			"tree at %s has more than %d entries — too large to list", rev, treeEntryLimit)
	}
	entries := []TreeEntry{}
	for _, rec := range records {
		// "<mode> <type> <oid> <size>\t<path>", size padded and
		// "-" for trees/gitlinks.
		meta, path, ok := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 {
			return nil, fmt.Errorf("git ls-tree: malformed record %q", rec)
		}
		entry := TreeEntry{Path: path, Dir: fields[1] == "tree"}
		if fields[3] != "-" {
			size, err := strconv.ParseInt(fields[3], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("git ls-tree: bad size in %q", rec)
			}
			entry.Size = size
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// ApplyNonConflicting resolves every conflicted text file where
// one side did not change the file relative to the base (stage 1
// equals stage 2 or stage 3, mode and content), by accepting
// the changed side — IntelliJ's Apply Non-Conflicting Changes.
// Both-sides-identical (stage 2 equals stage 3) resolves too.
// Binary, symlink/gitlink, delete/modify, add/add-differing and
// over-4MiB conflicts are left for a human. Returns the
// resolved paths, sorted; per-file failures aggregate and the
// rest still apply. No conflicts is an empty result, not an
// error, operation or not.
func (r *Repo) ApplyNonConflicting(ctx context.Context) ([]string, error) {
	byPath, order, err := r.unmergedStages(ctx)
	if err != nil {
		return nil, err
	}
	resolved := []string{}
	var failures []error
	for _, path := range order {
		stages := byPath[path]
		ours, hasOurs := stages[2]
		theirs, hasTheirs := stages[3]
		if !hasOurs || !hasTheirs {
			continue // delete/modify and friends: a human decides
		}
		base, hasBase := stages[1]
		regular := func(e stageEntry) bool {
			return e.mode == "100644" || e.mode == "100755"
		}
		if !regular(ours) || !regular(theirs) || (hasBase && !regular(base)) {
			continue
		}
		same := func(a, b stageEntry) bool {
			return a.mode == b.mode && a.oid == b.oid
		}
		var side Side
		switch {
		case same(ours, theirs):
			side = SideOurs
		case hasBase && same(base, ours):
			side = SideTheirs
		case hasBase && same(base, theirs):
			side = SideOurs
		default:
			continue
		}
		// Text only: a binary side changed wholesale is still a
		// choice, and an over-guard file cannot be verified text
		// within the merge tool's bounds.
		detail, err := r.ConflictDetail(ctx, path)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
			continue
		}
		if detail.Binary() || detail.TooLarge() {
			continue
		}
		if err := r.AcceptSide(ctx, path, side); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
			continue
		}
		resolved = append(resolved, path)
	}
	return resolved, errors.Join(failures...)
}

// RevertResolution restores the conflicted state of path in the
// current operation — IntelliJ's Revert on a resolved file in
// the Conflicts dialog — via git checkout -m, which recreates
// the stages and the conflict markers (with generic ours/theirs
// labels). The current resolution, staged or in the worktree, is
// discarded; the caller confirms.
//
// checkout -m alone would also "succeed" on a clean file,
// silently discarding its working-tree edits, so the engine
// verifies first: path must be conflicted now, or verifiably
// have been conflicted in the operation in progress (a three-way
// check of base/ours/theirs for that path). Anything else — no
// operation, a file that auto-merged, a clean file — is refused
// with the reason and nothing is touched.
func (r *Repo) RevertResolution(ctx context.Context, path string) error {
	if !validPath(path) {
		return fmt.Errorf("revert resolution: bad path %q", path)
	}
	byPath, _, err := r.unmergedStages(ctx)
	if err != nil {
		return err
	}
	if _, conflicted := byPath[path]; conflicted {
		_, err := r.runner.Run(ctx, r.Root, "checkout", "-m", "--", literal(path))
		return err
	}
	op, err := r.OperationState(ctx)
	if err != nil {
		return err
	}
	if op == OpNone {
		return fmt.Errorf(
			"%s is not conflicted and no operation is in progress — nothing to revert", path)
	}
	was, err := r.wasConflicted(ctx, op, path)
	if err != nil {
		return err
	}
	if !was {
		return fmt.Errorf(
			"%s was not conflicted in the current %s — refusing to recreate a conflict over it",
			path, op)
	}
	_, err = r.runner.Run(ctx, r.Root, "checkout", "-m", "--", literal(path))
	return err
}

// treeSide is one side of a path in a tree, for wasConflicted.
type treeSide struct {
	present bool
	mode    string
	oid     string
}

func (s treeSide) equal(o treeSide) bool {
	return s.present == o.present && s.mode == o.mode && s.oid == o.oid
}

// sideAt reads path's entry in rev's tree; rev "" is an absent
// side (a root commit's parent, a revert's empty tree side).
func (r *Repo) sideAt(ctx context.Context, rev, path string) (treeSide, error) {
	if rev == "" {
		return treeSide{}, nil
	}
	out, err := r.runner.Run(ctx, r.Root, "ls-tree", "-z", rev, "--", literal(path))
	if err != nil {
		return treeSide{}, err
	}
	rec := strings.TrimSuffix(string(out), "\x00")
	if rec == "" {
		return treeSide{}, nil
	}
	meta, _, ok := strings.Cut(rec, "\t")
	fields := strings.Fields(meta)
	if !ok || len(fields) != 3 {
		return treeSide{}, fmt.Errorf("git ls-tree: malformed record %q", rec)
	}
	return treeSide{present: true, mode: fields[0], oid: fields[2]}, nil
}

// parentOf resolves rev^, "" when rev is a root commit.
func (r *Repo) parentOf(ctx context.Context, rev string) string {
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", rev+"^")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// wasConflicted decides whether path conflicted in the operation
// in progress, from the same three trees git merged: base, ours
// (HEAD) and theirs. Rename conflicts are the known blind spot —
// the path's name differs across the trees — and read as
// not-conflicted here, which refuses rather than guesses.
func (r *Repo) wasConflicted(ctx context.Context, op Operation, path string) (bool, error) {
	var baseRev, theirsRev string
	switch op {
	case OpMerge:
		theirsRev = firstLine(r.gitPathFile(ctx, "MERGE_HEAD"))
		if theirsRev == "" {
			return false, errors.New("cannot determine the incoming commit of this merge")
		}
		out, err := r.runner.Run(ctx, r.Root, "merge-base", "HEAD", theirsRev)
		if err == nil {
			baseRev = strings.TrimSpace(string(out))
		}
	case OpCherryPick:
		theirsRev = firstLine(r.gitPathFile(ctx, "CHERRY_PICK_HEAD"))
		if theirsRev == "" {
			return false, errors.New("cannot determine the cherry-picked commit")
		}
		baseRev = r.parentOf(ctx, theirsRev)
	case OpRevert:
		reverted := firstLine(r.gitPathFile(ctx, "REVERT_HEAD"))
		if reverted == "" {
			return false, errors.New("cannot determine the reverted commit")
		}
		// A revert merges HEAD with the reverted commit's parent,
		// against the reverted commit itself as base.
		baseRev = reverted
		theirsRev = r.parentOf(ctx, reverted)
	case OpRebase:
		theirsRev = firstLine(r.rebaseFile(ctx, "stopped-sha"))
		if theirsRev == "" {
			theirsRev = firstLine(r.gitPathFile(ctx, "REBASE_HEAD"))
		}
		if theirsRev == "" {
			return false, errors.New("cannot determine the commit being replayed in this rebase")
		}
		baseRev = r.parentOf(ctx, theirsRev)
	default:
		return false, fmt.Errorf("no operation in progress")
	}

	base, err := r.sideAt(ctx, baseRev, path)
	if err != nil {
		return false, err
	}
	ours, err := r.sideAt(ctx, "HEAD", path)
	if err != nil {
		return false, err
	}
	theirs, err := r.sideAt(ctx, theirsRev, path)
	if err != nil {
		return false, err
	}

	switch {
	case ours.equal(theirs):
		return false, nil // both sides landed in the same place
	case !base.present:
		// Add/add conflicts only when both sides added it
		// (differently — equality was handled above); added by
		// one side auto-merges.
		return ours.present && theirs.present, nil
	case ours.equal(base) || theirs.equal(base):
		return false, nil // one side unchanged: auto-merge
	case !ours.present || !theirs.present:
		return true, nil // delete/modify
	case ours.oid == theirs.oid:
		// Same content, different modes, both moved from base:
		// a mode conflict. One mode still at base auto-merges.
		return ours.mode != base.mode && theirs.mode != base.mode, nil
	}
	// Both sides changed the content differently. Symlink/gitlink
	// targets cannot merge; binary content cannot either; text
	// goes to git merge-file, the same judge the merge used.
	regular := func(s treeSide) bool { return s.mode == "100644" || s.mode == "100755" }
	if !regular(base) || !regular(ours) || !regular(theirs) {
		return true, nil
	}
	contents := map[string]string{}
	for _, side := range []treeSide{base, ours, theirs} {
		content, tooLarge, err := r.blobText(ctx, side.oid)
		if err != nil {
			return false, err
		}
		if tooLarge {
			// Cannot verify an auto-merge within bounds; the
			// revert is an explicit act on a path the caller
			// presented as a resolved conflict, so allow it
			// rather than strand a huge file's resolution.
			return true, nil
		}
		if !isText(content) {
			return true, nil
		}
		contents[side.oid] = content
	}
	return mergeFileConflicts(ctx, r.Root,
		contents[ours.oid], contents[base.oid], contents[theirs.oid])
}

// blobText loads a blob within the merge tool's size guard.
func (r *Repo) blobText(ctx context.Context, oid string) (content string, tooLarge bool, err error) {
	out, err := r.runner.Run(ctx, r.Root, "cat-file", "-s", oid)
	if err != nil {
		return "", false, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return "", false, fmt.Errorf("git cat-file -s: bad size %q", out)
	}
	if size > MaxMergeBytes {
		return "", true, nil
	}
	out, err = r.runner.Run(ctx, r.Root, "cat-file", "blob", oid)
	if err != nil {
		return "", false, err
	}
	return string(out), false, nil
}

// mergeFileConflicts runs git merge-file over temp copies:
// exit 0 is a clean auto-merge, a positive exit is that many
// conflict chunks.
func mergeFileConflicts(ctx context.Context, dir, ours, base, theirs string) (bool, error) {
	tmp, err := os.MkdirTemp("", "headlane-mergefile-*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	paths := make([]string, 3)
	for i, content := range []string{ours, base, theirs} {
		paths[i] = filepath.Join(tmp, []string{"ours", "base", "theirs"}[i])
		if err := os.WriteFile(paths[i], []byte(content), 0o600); err != nil {
			return false, err
		}
	}
	capture, err := runGitCapture(ctx, dir, "", "merge-file", paths[0], paths[1], paths[2])
	if err != nil {
		return false, err
	}
	if capture.exitCode < 0 {
		return false, fmt.Errorf("git merge-file: %s", strings.TrimSpace(capture.stderr))
	}
	return capture.exitCode > 0, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}
