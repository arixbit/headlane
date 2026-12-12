package git

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// Extended sync operations beyond sync.go's Push/Update/Fetch:
// recognising a non-fast-forward push rejection (so the UI can
// offer Update instead of only showing the error), pulling from
// an explicitly chosen remote branch with merge/rebase/ff-only
// and the no-commit/squash variants, fetching with prune/tags,
// listing and pruning stale remote-tracking branches, and
// resolving a typed hash/ref to a commit (IntelliJ's Go to Hash).
// Same rules as everywhere: names are validated before git runs,
// nothing is auto-forced, stashed or discarded, and refusals are
// git's own error verbatim with conflicts left in progress.

// IsPushRejected reports whether err is git refusing a push
// because the remote branch moved (non-fast-forward): the UI's
// cue to offer Update-then-push-again rather than force. It
// matches git's rejection wording — a "[rejected]" ref line plus
// one of the reasons git gives for it — so an unrelated failure
// that merely contains the word "rejected" (a hook message, a
// protected branch) does not count. nil is false.
func IsPushRejected(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if !strings.Contains(msg, "[rejected]") {
		return false
	}
	return strings.Contains(msg, "non-fast-forward") ||
		strings.Contains(msg, "fetch first") ||
		strings.Contains(msg, "Updates were rejected")
}

// PullMode is how PullFrom integrates the pulled branch.
type PullMode string

const (
	// PullMerge merges the pulled branch (--no-rebase), the
	// zero-value default when PullOptions.Mode is "".
	PullMerge PullMode = "merge"
	// PullRebase rebases the current branch onto the pulled one.
	PullRebase PullMode = "rebase"
	// PullFFOnly fast-forwards only; a diverged branch is git's
	// refusal, nothing merged or rebased.
	PullFFOnly PullMode = "ff-only"
)

// PullOptions is one confirmed Pull dialog: an explicit remote
// and branch (not necessarily the current branch's upstream —
// pulling origin/develop into main is a normal IntelliJ choice),
// the integration mode, and the merge variants. Squash is merge
// only and implies no commit (the squashed changes land staged
// for the user to commit); NoCommit is merge only too — a
// fast-forward has no commit to suppress and a rebase commits
// each replayed change by definition. Invalid combinations are
// refused with the reason before git runs.
type PullOptions struct {
	Remote string
	Branch string // branch on the remote to pull
	Mode   PullMode
	// NoCommit merges but stops before the merge commit
	// (--no-commit): the merge result sits staged, merge in
	// progress, for the user to inspect and commit.
	NoCommit bool
	// Squash merges as one staged change set (--squash) with no
	// merge commit and no merge state; the user commits it.
	// Implies NoCommit; setting both is accepted, not an error.
	Squash bool
}

// PullFrom pulls opts.Branch from opts.Remote into the current
// branch. The remote must be configured and the branch a valid
// branch name, checked before git runs. It never sets an
// upstream and never stashes: a dirty tree that blocks the pull
// is git's refusal verbatim, a conflict leaves the merge/rebase
// in progress for the Continue/Abort flow, and HEAD is refreshed
// either way.
func (r *Repo) PullFrom(ctx context.Context, opts PullOptions) error {
	mode := opts.Mode
	if mode == "" {
		mode = PullMerge
	}
	switch mode {
	case PullMerge:
	case PullRebase:
		if opts.Squash {
			return fmt.Errorf("squash is only available with a merge pull, not rebase")
		}
		if opts.NoCommit {
			return fmt.Errorf("no-commit is only available with a merge pull, not rebase")
		}
	case PullFFOnly:
		if opts.Squash {
			return fmt.Errorf("squash is only available with a merge pull, not fast-forward only")
		}
		if opts.NoCommit {
			return fmt.Errorf("no-commit is only available with a merge pull, not fast-forward only")
		}
	default:
		return fmt.Errorf("unknown pull mode %q", opts.Mode)
	}
	if err := r.knownRemote(ctx, opts.Remote); err != nil {
		return err
	}
	if err := validTargetBranch(ctx, r, opts.Branch); err != nil {
		return err
	}

	var args []string
	switch mode {
	case PullMerge:
		if opts.Squash {
			// --squash already implies no commit, and git
			// refuses --squash with --no-commit together, so
			// NoCommit is folded in rather than passed. The
			// editor is pinned in case git wants a message
			// prepared for the eventual commit.
			args = []string{"-c", "core.editor=true",
				"pull", "--no-rebase", "--squash"}
		} else {
			args = []string{"pull", "--no-rebase", "--no-edit"}
			if opts.NoCommit {
				args = append(args, "--no-commit")
			}
		}
	case PullRebase:
		// Editor pinned like PullWith/RebaseOnto: replayed
		// commits keep their messages without an editor nobody
		// can see.
		args = []string{"-c", "core.editor=true", "pull", "--rebase"}
	case PullFFOnly:
		args = []string{"pull", "--ff-only"}
	}
	args = append(args, opts.Remote, opts.Branch)
	_, err := r.runner.Run(ctx, r.Root, args...)
	r.refreshHead(ctx)
	return err
}

// FetchWithOptions is Fetch with the two explicit extras:
// prune drops remote-tracking refs whose branch is gone on the
// remote, tags fetches every tag (not just ones pointing into
// fetched history). Fetch itself stays prune/tag-free, matching
// IntelliJ's plain Fetch; these are the caller's visible choice.
func (r *Repo) FetchWithOptions(ctx context.Context, prune, tags bool) error {
	args := []string{"fetch", "--all"}
	if prune {
		args = append(args, "--prune")
	}
	if tags {
		args = append(args, "--tags")
	}
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// StaleRemoteBranches lists the remote-tracking branches of
// remote that no longer exist on the remote — what PruneRemote
// (or a pruning fetch) would delete — as full short names
// ("origin/topic"), in git's order. It asks the remote
// (git remote prune --dry-run), so it needs the remote reachable;
// an unreachable remote is git's error verbatim. Nothing is
// deleted.
func (r *Repo) StaleRemoteBranches(ctx context.Context, remote string) ([]string, error) {
	if err := r.knownRemote(ctx, remote); err != nil {
		return nil, err
	}
	out, err := r.runner.Run(ctx, r.Root, "remote", "prune", "--dry-run", remote)
	if err != nil {
		return nil, err
	}
	var stale []string
	for _, line := range strings.Split(string(out), "\n") {
		// Lines look like " * [would prune] origin/topic".
		if _, name, found := strings.Cut(line, "[would prune] "); found {
			if name = strings.TrimSpace(name); name != "" {
				stale = append(stale, name)
			}
		}
	}
	return stale, nil
}

// PruneRemote deletes remote's stale remote-tracking branches
// (git remote prune): the local refs for branches deleted on the
// remote. Local branches and the working tree are untouched; a
// local branch that tracked a pruned ref keeps its (now gone)
// upstream configuration, as git leaves it.
func (r *Repo) PruneRemote(ctx context.Context, remote string) error {
	if err := r.knownRemote(ctx, remote); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "remote", "prune", remote)
	return err
}

// knownRemote checks a remote name is well-formed and configured,
// so a typed or stale name fails with a clear reason instead of
// being read as a flag or a path by a later git command.
func (r *Repo) knownRemote(ctx context.Context, name string) error {
	if err := validRemoteName(name); err != nil {
		return err
	}
	remotes, err := r.Remotes(ctx)
	if err != nil {
		return err
	}
	for _, remote := range remotes {
		if remote.Name == name {
			return nil
		}
	}
	return fmt.Errorf("no such remote %q", name)
}

// ResolveCommit resolves text — a hash or hash prefix, a branch,
// a tag, a remote branch ("origin/main"), or ref syntax such as
// "HEAD~2" — to the commit it names, IntelliJ's Go to Hash. The
// commit need not be reachable from the Log's revision set; the
// caller decides what to do with one that is not. Text that is
// empty, flag-shaped, or contains whitespace/control characters
// is refused before git runs, and anything git cannot resolve to
// a commit (unknown name, ambiguous prefix, a tree/blob) is a
// clear "cannot resolve" error, not git's plumbing noise.
func (r *Repo) ResolveCommit(ctx context.Context, text string) (Commit, error) {
	if text == "" || strings.HasPrefix(text, "-") ||
		strings.ContainsFunc(text, func(c rune) bool {
			return unicode.IsSpace(c) || unicode.IsControl(c)
		}) {
		return Commit{}, fmt.Errorf("cannot resolve %q to a commit", text)
	}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", text+"^{commit}")
	if err != nil {
		return Commit{}, fmt.Errorf("cannot resolve %q to a commit", text)
	}
	hash := strings.TrimSpace(string(out))
	out, err = r.runner.Run(ctx, r.Root, "log", "--no-walk", logFormat, hash)
	if err != nil {
		return Commit{}, err
	}
	commits, err := ParseLog(out)
	if err != nil {
		return Commit{}, err
	}
	if len(commits) != 1 {
		return Commit{}, fmt.Errorf("cannot resolve %q to a commit", text)
	}
	return commits[0], nil
}
