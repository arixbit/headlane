package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Write operations: stage, unstage, commit, push, pull. These drive
// the same git CLI a terminal would, so hooks, signing, credential
// helpers and LFS behave exactly as the user's git is configured.
// Nothing here forces or resets, and discarding lives only in
// partial.go's explicit Rollback/DiscardHunk: a rejected push, a pull
// conflict, or a missing upstream comes back as git's own error for
// the UI to show, and the working tree is left as git left it.

// Conflicted reports whether the change is an unmerged path. Such a
// file is not committable until the conflict is resolved; staging it
// would mark it resolved, which is a merge-tool decision, not a
// checkbox click, so the UI disables its box.
func (c Change) Conflicted() bool {
	return c.Index == 'U' || c.Worktree == 'U' ||
		(c.Index == 'A' && c.Worktree == 'A') ||
		(c.Index == 'D' && c.Worktree == 'D')
}

// literal makes path a literal pathspec, so a file named like a glob
// or starting with ':' stages itself, not a pattern.
func literal(path string) string { return ":(literal)" + path }

// pathspecs is the change's paths as literal pathspecs: the path
// itself, plus the original for a rename/copy, whose index entry has
// to move with it.
func (c Change) pathspecs() []string {
	specs := []string{literal(c.Path)}
	if c.OrigPath != "" {
		specs = append(specs, literal(c.OrigPath))
	}
	return specs
}

// Stage stages the change: a modified or untracked file is added, a
// deleted file's removal is recorded (-A so deletions count). Only
// this change is touched; other staged or unstaged work is left alone.
func (r *Repo) Stage(ctx context.Context, c Change) error {
	args := append([]string{"add", "-A", "--"}, c.pathspecs()...)
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// Unstage removes the change from the index without touching the
// working tree: a staged modification goes back to unstaged, a staged
// new file goes back to untracked, a staged deletion goes back to a
// worktree deletion, a staged rename comes apart into both.
func (r *Repo) Unstage(ctx context.Context, c Change) error {
	if r.Head == "" {
		// HEAD may have appeared since Open (a pull, a commit made
		// elsewhere); ask git rather than trust the stale snapshot.
		if out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
			r.Head = strings.TrimSpace(string(out))
		}
	}
	if r.Head == "" {
		// No HEAD yet: restore --staged cannot resolve it. The only
		// staged state possible is added files, and rm --cached is
		// exactly "back to untracked" for them.
		args := append([]string{"rm", "--cached", "-r", "--"}, c.pathspecs()...)
		_, err := r.runner.Run(ctx, r.Root, args...)
		return err
	}
	args := append([]string{"restore", "--staged", "--"}, c.pathspecs()...)
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// StagedFiles lists the paths with staged changes, in git's order.
func (r *Repo) StagedFiles(ctx context.Context) ([]string, error) {
	out, err := r.runner.Run(ctx, r.Root, "diff", "--cached", "--name-only", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// ErrNothingStaged and ErrEmptyMessage are the commit guards, kept
// distinct so the UI can say which one stopped the commit.
var (
	ErrNothingStaged = errors.New("nothing is checked: check files to commit")
	ErrEmptyMessage  = errors.New("write a commit message first")
)

// Commit commits exactly what is staged — the checked files — with
// message, and returns the new HEAD hash. Unstaged work, including
// further edits to a partially staged file, stays in the working
// tree. Hooks and signing run as configured; a hook failure is
// git's error, surfaced unchanged, and nothing is committed.
//
// If reading HEAD back fails after git committed, the error says
// the commit landed; callers must not retry it.
func (r *Repo) Commit(ctx context.Context, message string) (string, error) {
	return r.CommitWithOptions(ctx, message, CommitOptions{})
}

// CommitWithOptions is Commit with IntelliJ's commit options
// (commitopts.go): amend folds the staged changes into HEAD
// (message-only when nothing is staged), author/sign-off/signing/
// no-verify map to their git flags, and the defaults are git's
// own configuration.
func (r *Repo) CommitWithOptions(ctx context.Context, message string,
	opts CommitOptions) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", ErrEmptyMessage
	}
	if err := opts.Validate(); err != nil {
		return "", err
	}
	if opts.Amend {
		if err := r.guardNoOperation(ctx, "amend"); err != nil {
			return "", err
		}
		r.refreshHead(ctx)
		if r.Head == "" {
			return "", errors.New("nothing to amend: this repository has no commits yet")
		}
	}
	staged, err := r.StagedFiles(ctx)
	if err != nil {
		return "", err
	}
	if len(staged) == 0 && !opts.Amend {
		return "", ErrNothingStaged
	}
	if _, err := r.runner.Run(ctx, r.Root, opts.args(message)...); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("committed, but reading HEAD failed: %w", err)
	}
	r.Head = strings.TrimSpace(string(out))
	return r.Head, nil
}

// Push pushes the current branch to its upstream, exactly as
// `git push` does. No upstream, no remote, a detached HEAD, or a
// non-fast-forward rejection all come back as git's error; Headlane
// never sets an upstream silently and never force-pushes.
func (r *Repo) Push(ctx context.Context) error {
	_, err := r.runner.Run(ctx, r.Root, "push")
	return err
}

// Pull updates the current branch from its upstream with a merge —
// Rebased/IntelliJ's default Update type, chosen explicitly because
// plain `git pull` on diverged branches refuses outright when the
// user has no pull.rebase configuration, which is not an update
// experience anyone chose. --no-edit keeps the merge commit from
// opening an editor nobody can see. Local changes are never
// discarded: if the pull would overwrite them, or the merge
// conflicts, git's error returns and the tree is left in the state
// git left it — conflicted paths show as unmerged in Status until
// resolved.
func (r *Repo) Pull(ctx context.Context) error {
	_, err := r.runner.Run(ctx, r.Root, "pull", "--no-rebase", "--no-edit")
	return err
}

// SyncState is the current branch's relation to its upstream.
type SyncState struct {
	// Upstream is the upstream ref's short name ("origin/main"),
	// "" when the branch has none (or HEAD is detached/unborn).
	Upstream string
	Ahead    int // commits HEAD has that upstream does not
	Behind   int // commits upstream has that HEAD does not
}

// HasUpstream reports whether an upstream branch is configured.
func (s SyncState) HasUpstream() bool { return s.Upstream != "" }

// Sync reads the upstream and ahead/behind counts. Having no
// upstream is a normal state, not an error: it returns the zero
// SyncState. The counts are as of the last fetch; Sync never
// contacts the remote.
func (r *Repo) Sync(ctx context.Context) (SyncState, error) {
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--abbrev-ref", "--symbolic-full-name", "-q", "@{upstream}")
	if err != nil {
		// -q: git says nothing and exits non-zero for "no upstream",
		// which is indistinguishable here from rarer failures and
		// is by far the common case. Report no upstream; a real
		// push/pull will surface any underlying problem verbatim.
		return SyncState{}, nil
	}
	state := SyncState{Upstream: strings.TrimSpace(string(out))}
	out, err = r.runner.Run(ctx, r.Root,
		"rev-list", "--left-right", "--count", "HEAD...@{upstream}")
	if err != nil {
		return state, err
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return state, fmt.Errorf("git rev-list: malformed count %q", out)
	}
	if state.Ahead, err = strconv.Atoi(fields[0]); err != nil {
		return state, fmt.Errorf("git rev-list: bad ahead count %q", fields[0])
	}
	if state.Behind, err = strconv.Atoi(fields[1]); err != nil {
		return state, fmt.Errorf("git rev-list: bad behind count %q", fields[1])
	}
	return state, nil
}
