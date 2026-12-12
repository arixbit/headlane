package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Linked worktrees: list, add, remove, prune, lock — the
// operations behind IntelliJ's worktree support, on git's own
// worktree machinery so a terminal and Headlane agree about what
// exists. The engine refuses the two removals that would strand
// the user (the main worktree, the worktree this Repo is open
// on) even when force is set; force itself is the caller's
// confirmed decision, and a dirty worktree without it is git's
// refusal verbatim. Per-worktree state (changelists, shelves)
// already lives under each worktree's own git dir, so a linked
// worktree opened as its own Repo keeps separate state.

// Worktree is one entry of `git worktree list`.
type Worktree struct {
	Path string
	// Head is the checked-out commit, "" for a bare worktree.
	Head string
	// Branch is the checked-out branch short name, "" when
	// detached or bare.
	Branch string
	Bare   bool
	// Detached: HEAD is not on a branch.
	Detached bool
	Locked   bool
	// LockReason is the lock's reason, "" when locked without
	// one or not locked.
	LockReason string
	// Prunable is git's reason the entry can be pruned (its
	// directory is gone), "" when the worktree is present.
	Prunable string
	// Current: this Repo is open on this worktree.
	Current bool
	// Main: the repository's main worktree (first entry).
	Main bool
}

// Worktrees lists every worktree of the repository, main first.
// Porcelain -z keeps paths with spaces (and any other bytes)
// exact; older git without -z falls back to the line format.
func (r *Repo) Worktrees(ctx context.Context) ([]Worktree, error) {
	capture, err := runGitCapture(ctx, r.Root, "", "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var trees []Worktree
	if capture.exitCode == 0 {
		trees = parseWorktrees(capture.stdout, "\x00")
	} else {
		out, err := r.runner.Run(ctx, r.Root, "worktree", "list", "--porcelain")
		if err != nil {
			return nil, err
		}
		trees = parseWorktrees(string(out), "\n")
	}
	for i := range trees {
		trees[i].Main = i == 0
		trees[i].Current = sameDir(trees[i].Path, r.Root)
	}
	return trees, nil
}

// parseWorktrees parses porcelain records: "worktree <path>",
// "HEAD <hash>", "branch refs/heads/<name>", "bare", "detached",
// "locked [reason]", "prunable <reason>", blank line between.
func parseWorktrees(out, sep string) []Worktree {
	var trees []Worktree
	var current *Worktree
	flush := func() {
		if current != nil {
			trees = append(trees, *current)
			current = nil
		}
	}
	for _, line := range strings.Split(out, sep) {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			flush()
			continue
		}
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "worktree":
			flush()
			current = &Worktree{Path: value}
		case "HEAD":
			if current != nil {
				current.Head = value
			}
		case "branch":
			if current != nil {
				current.Branch = strings.TrimPrefix(value, "refs/heads/")
			}
		case "bare":
			if current != nil {
				current.Bare = true
			}
		case "detached":
			if current != nil {
				current.Detached = true
			}
		case "locked":
			if current != nil {
				current.Locked = true
				current.LockReason = value
			}
		case "prunable":
			if current != nil {
				current.Prunable = value
			}
		}
	}
	flush()
	return trees
}

// sameDir compares two directory paths as the same place,
// resolving symlinks (macOS /tmp, a symlinked home) when both
// exist.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// validWorktreePath keeps a path operand from being read as a
// flag. Relative paths are git's to resolve against the repo
// root (the runner's working directory).
func validWorktreePath(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("worktree: path is empty")
	}
	if strings.HasPrefix(path, "-") {
		return fmt.Errorf("worktree: path %q starts with '-'", path)
	}
	for _, r := range path {
		if r < ' ' || r == 0x7f {
			return fmt.Errorf("worktree: path %q contains control characters", path)
		}
	}
	return nil
}

// WorktreeAdd creates a linked worktree at path. With newBranch
// it creates branch (at startPoint, or HEAD) and checks it out
// there; with a branch and no newBranch it checks that existing
// branch out; with no branch it detaches at startPoint or HEAD.
// A path that exists and is not empty, a branch checked out
// elsewhere, an unknown start point — git's refusal, verbatim.
func (r *Repo) WorktreeAdd(ctx context.Context, path, branch string, newBranch bool, startPoint string) error {
	if err := validWorktreePath(path); err != nil {
		return err
	}
	if branch != "" {
		if err := validRevOperand(branch); err != nil {
			return fmt.Errorf("worktree: %w", err)
		}
	}
	if startPoint != "" {
		if err := validRevOperand(startPoint); err != nil {
			return fmt.Errorf("worktree: %w", err)
		}
	}
	var args []string
	switch {
	case newBranch:
		if branch == "" {
			return errors.New("worktree: new branch requested but no branch name given")
		}
		args = []string{"worktree", "add", "-b", branch, "--", path}
		if startPoint != "" {
			args = append(args, startPoint)
		}
	case branch != "":
		if startPoint != "" {
			return errors.New("worktree: start point only applies to a new branch or a detached checkout")
		}
		args = []string{"worktree", "add", "--", path, branch}
	default:
		if startPoint == "" {
			startPoint = "HEAD"
		}
		args = []string{"worktree", "add", "--detach", "--", path, startPoint}
	}
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// WorktreeRemove removes the linked worktree at path. The main
// worktree and the worktree this Repo is open on are refused in
// the engine, force or not — removing either would strand the
// session. Without force a dirty or locked worktree is git's
// refusal; with force a locked worktree gets the double --force
// git requires. The caller confirms; force discards changes.
func (r *Repo) WorktreeRemove(ctx context.Context, path string, force bool) error {
	if err := validWorktreePath(path); err != nil {
		return err
	}
	trees, err := r.Worktrees(ctx)
	if err != nil {
		return err
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(r.Root, path)
	}
	var target *Worktree
	for i := range trees {
		if trees[i].Path == path || sameDir(trees[i].Path, abs) {
			target = &trees[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("worktree: %s is not a worktree of this repository", path)
	}
	if target.Main {
		return fmt.Errorf("worktree: %s is the main worktree and cannot be removed", target.Path)
	}
	if target.Current {
		return fmt.Errorf("worktree: %s is the worktree Headlane has open and cannot be removed", target.Path)
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
		if target.Locked {
			args = append(args, "--force")
		}
	}
	args = append(args, "--", target.Path)
	_, err = r.runner.Run(ctx, r.Root, args...)
	return err
}

// WorktreePrune drops administrative entries for worktrees whose
// directories are gone (git worktree prune -v) and returns git's
// report verbatim. dryRun reports without dropping anything.
// Locked entries are never pruned by git.
func (r *Repo) WorktreePrune(ctx context.Context, dryRun bool) (string, error) {
	args := []string{"worktree", "prune", "-v"}
	if dryRun {
		args = append(args, "--dry-run")
	}
	capture, err := runGitCapture(ctx, r.Root, "", args...)
	if err != nil {
		return "", err
	}
	if capture.exitCode != 0 {
		return "", capture.verbatimError(args)
	}
	// -v reports on stderr; combined() keeps both streams.
	return capture.combined(), nil
}

// WorktreeLock locks the worktree at path against prune/remove,
// with an optional reason shown in the list.
func (r *Repo) WorktreeLock(ctx context.Context, path, reason string) error {
	if err := validWorktreePath(path); err != nil {
		return err
	}
	args := []string{"worktree", "lock"}
	if reason != "" {
		args = append(args, "--reason="+reason)
	}
	args = append(args, "--", path)
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// WorktreeUnlock releases a worktree lock.
func (r *Repo) WorktreeUnlock(ctx context.Context, path string) error {
	if err := validWorktreePath(path); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "worktree", "unlock", "--", path)
	return err
}

// WorktreeDirty reports whether the worktree at path has
// uncommitted changes (tracked or untracked), for the remove
// confirmation. A path that is not a worktree is git's error.
func (r *Repo) WorktreeDirty(ctx context.Context, path string) (bool, error) {
	if strings.TrimSpace(path) == "" {
		return false, errors.New("worktree: path is empty")
	}
	dir := path
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(r.Root, path)
	}
	if _, err := os.Stat(dir); err != nil {
		return false, fmt.Errorf("worktree: %s: %w", path, err)
	}
	out, err := r.runner.Run(ctx, dir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}
