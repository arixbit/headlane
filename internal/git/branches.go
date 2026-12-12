package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Branch operations, Rebased/IntelliJ semantics over real git:
// checkout lets git decide about a dirty tree (no silent stash or
// discard — smart checkout is a later refinement), checking out a
// remote branch creates a tracking local branch, delete is the safe
// delete first and only forces after the caller confirms an unmerged
// branch, and a conflicting merge/rebase leaves the repository in
// that state, visible and abortable, never auto-aborted.

// RemoteBranch is one remote-tracking branch, e.g. origin/feature.
type RemoteBranch struct {
	Name   string // full short name, "origin/feature"
	Remote string // "origin"
	Short  string // "feature"
	Head   string
}

// BranchList is everything the Branches popup shows.
type BranchList struct {
	Local  []Branch
	Remote []RemoteBranch
	// Recent are local branch names most recently checked out,
	// newest first, current branch excluded, from the HEAD reflog.
	Recent []string
}

// AllBranches reads local branches with upstream tracking, remote
// branches, and recent checkouts. Counts are as of the last fetch;
// this never contacts a remote.
func (r *Repo) AllBranches(ctx context.Context) (BranchList, error) {
	var list BranchList
	out, err := r.runner.Run(ctx, r.Root, "for-each-ref",
		"--format=%(refname:short)%00%(objectname)%00%(HEAD)%00%(upstream:short)%00%(upstream:track,nobracket)",
		"refs/heads/")
	if err != nil {
		return list, err
	}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x00")
		if len(f) != 5 {
			return list, fmt.Errorf("git for-each-ref: malformed line %q", line)
		}
		b := Branch{Name: f[0], Head: f[1], Current: f[2] == "*", Upstream: f[3]}
		parseTrack(f[4], &b)
		list.Local = append(list.Local, b)
	}

	out, err = r.runner.Run(ctx, r.Root, "for-each-ref",
		"--format=%(refname:short)%00%(objectname)%00%(symref)", "refs/remotes/")
	if err != nil {
		return list, err
	}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x00")
		if len(f) != 3 {
			return list, fmt.Errorf("git for-each-ref: malformed line %q", line)
		}
		if f[2] != "" {
			continue // symbolic ref such as origin/HEAD, not a branch
		}
		remote, short, _ := strings.Cut(f[0], "/")
		list.Remote = append(list.Remote, RemoteBranch{
			Name: f[0], Remote: remote, Short: short, Head: f[1],
		})
	}

	list.Recent = r.recentBranches(ctx, list.Local)
	return list, nil
}

// parseTrack parses %(upstream:track,nobracket): "", "gone",
// "ahead 1", "behind 2", "ahead 1, behind 2".
func parseTrack(track string, b *Branch) {
	for _, part := range strings.Split(track, ", ") {
		switch {
		case part == "gone":
			b.UpstreamGone = true
		case strings.HasPrefix(part, "ahead "):
			b.Ahead, _ = strconv.Atoi(strings.TrimPrefix(part, "ahead "))
		case strings.HasPrefix(part, "behind "):
			b.Behind, _ = strconv.Atoi(strings.TrimPrefix(part, "behind "))
		}
	}
}

// recentBranches mines the HEAD reflog for checkout destinations.
// Best-effort: no reflog (fresh clone, reflog off) means no Recent
// section, not an error that blanks the popup.
func (r *Repo) recentBranches(ctx context.Context, local []Branch) []string {
	out, err := r.runner.Run(ctx, r.Root, "reflog", "show", "--format=%gs", "-n", "100", "HEAD")
	if err != nil {
		return nil
	}
	exists := map[string]bool{}
	current := ""
	for _, b := range local {
		exists[b.Name] = true
		if b.Current {
			current = b.Name
		}
	}
	var recent []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(line, "checkout: moving from ")
		if !ok {
			continue
		}
		from, to, ok := strings.Cut(rest, " to ")
		if !ok {
			continue
		}
		for _, name := range []string{to, from} {
			if exists[name] && name != current && !seen[name] && len(recent) < 10 {
				seen[name] = true
				recent = append(recent, name)
			}
		}
	}
	return recent
}

// refreshHead re-reads Branch/Head after an operation moved HEAD, so
// the Repo snapshot never claims the old branch.
func (r *Repo) refreshHead(ctx context.Context) {
	r.Branch = ""
	if out, err := r.runner.Run(ctx, r.Root, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		r.Branch = strings.TrimSpace(string(out))
	}
	r.Head = ""
	if out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		r.Head = strings.TrimSpace(string(out))
	}
}

// Checkout switches to a local branch. A dirty tree that conflicts
// with the switch is git's refusal, verbatim; nothing is stashed or
// discarded behind the user's back.
func (r *Repo) Checkout(ctx context.Context, name string) error {
	if _, err := r.runner.Run(ctx, r.Root, "switch", "--no-guess", name); err != nil {
		r.refreshHead(ctx) // a refused switch must not leave a stale branch
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// CheckoutRemote checks out a remote branch the IntelliJ way: if the
// local branch already exists it is checked out as-is; otherwise a
// local branch tracking the remote one is created and checked out.
// Returns the local branch name.
func (r *Repo) CheckoutRemote(ctx context.Context, remote RemoteBranch) (string, error) {
	if _, err := r.runner.Run(ctx, r.Root,
		"show-ref", "--verify", "--quiet", "refs/heads/"+remote.Short); err == nil {
		return remote.Short, r.Checkout(ctx, remote.Short)
	}
	if _, err := r.runner.Run(ctx, r.Root, "switch", "--track", remote.Name); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	r.refreshHead(ctx)
	return remote.Short, nil
}

// NewBranch creates name at startPoint ("" means HEAD; a branch name,
// remote branch name or commit hash otherwise) and checks it out when
// checkout is set — IntelliJ's New Branch dialog checkbox. An invalid
// or taken name is git's error, verbatim.
func (r *Repo) NewBranch(ctx context.Context, name, startPoint string, checkout bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("branch name is empty")
	}
	var args []string
	if checkout {
		args = []string{"switch", "-c", name}
	} else {
		args = []string{"branch", name}
	}
	if startPoint != "" {
		args = append(args, startPoint)
	}
	if _, err := r.runner.Run(ctx, r.Root, args...); err != nil {
		if checkout {
			r.refreshHead(ctx)
		}
		return err
	}
	if checkout {
		r.refreshHead(ctx)
	}
	return nil
}

// RenameBranch renames a local branch; renaming the current branch
// moves HEAD with it, as git branch -m does.
func (r *Repo) RenameBranch(ctx context.Context, oldName, newName string) error {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return errors.New("branch name is empty")
	}
	if _, err := r.runner.Run(ctx, r.Root, "branch", "-m", oldName, newName); err != nil {
		return err
	}
	r.refreshHead(ctx)
	return nil
}

var (
	// ErrDeleteCurrentBranch guards the checked-out branch.
	ErrDeleteCurrentBranch = errors.New("cannot delete the current branch")
	// ErrBranchNotMerged reports a safe delete refused because the
	// branch is not fully merged; the UI confirms before forcing.
	ErrBranchNotMerged = errors.New("branch is not fully merged")
)

// DeleteBranch deletes a local branch. Without force it is git's
// safe delete (-d): an unmerged branch comes back as
// ErrBranchNotMerged (wrapping git's message) and nothing is
// deleted, so the caller can ask before forcing. The current branch
// is never deleted.
func (r *Repo) DeleteBranch(ctx context.Context, name string, force bool) error {
	r.refreshHead(ctx)
	if name == r.Branch && name != "" {
		return ErrDeleteCurrentBranch
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	if _, err := r.runner.Run(ctx, r.Root, "branch", flag, name); err != nil {
		if !force {
			// Distinguish "unmerged" (ask, then force) from real
			// failures like a missing branch (show verbatim): the
			// branch exists but is not an ancestor of HEAD.
			if _, refErr := r.runner.Run(ctx, r.Root,
				"show-ref", "--verify", "--quiet", "refs/heads/"+name); refErr == nil {
				if _, ancErr := r.runner.Run(ctx, r.Root,
					"merge-base", "--is-ancestor", name, "HEAD"); ancErr != nil {
					return fmt.Errorf("%w: %v", ErrBranchNotMerged, err)
				}
			}
		}
		return err
	}
	return nil
}

// MergeBranch merges name into the current branch with the default
// merge message (--no-edit: no editor nobody can see). A conflict
// returns git's error and leaves the merge in progress — conflicts
// visible in Status, abortable via AbortOperation.
func (r *Repo) MergeBranch(ctx context.Context, name string) error {
	if _, err := r.runner.Run(ctx, r.Root, "merge", "--no-edit", name); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// RebaseOnto rebases the current branch onto name. The editor is
// pinned to accept default messages (a GUI has no terminal for
// commit-message editing mid-rebase; interactive rebase is its own
// milestone). A conflict returns git's error and leaves the rebase
// in progress, abortable via AbortOperation.
func (r *Repo) RebaseOnto(ctx context.Context, name string) error {
	if _, err := r.runner.Run(ctx, r.Root,
		"-c", "core.editor=true", "rebase", name); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// Operation is an in-progress merge, rebase, cherry-pick or revert,
// "" when none.
type Operation string

const (
	OpNone       Operation = ""
	OpMerge      Operation = "merge"
	OpRebase     Operation = "rebase"
	OpCherryPick Operation = "cherry-pick"
	OpRevert     Operation = "revert"
)

// OperationState reports whether an operation is in progress,
// from git's own state files, so a conflict left by any tool — not
// just Headlane — is visible and abortable here.
func (r *Repo) OperationState(ctx context.Context) (Operation, error) {
	for _, probe := range []struct {
		path string
		op   Operation
	}{
		{"MERGE_HEAD", OpMerge},
		{"rebase-merge", OpRebase},
		{"rebase-apply", OpRebase},
		{"CHERRY_PICK_HEAD", OpCherryPick},
		{"REVERT_HEAD", OpRevert},
	} {
		out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--git-path", probe.path)
		if err != nil {
			return OpNone, err
		}
		p := strings.TrimSpace(string(out))
		if !filepath.IsAbs(p) {
			p = filepath.Join(r.Root, p)
		}
		if _, err := os.Stat(p); err == nil {
			return probe.op, nil
		}
	}
	return OpNone, nil
}

// AbortOperation aborts the in-progress operation, restoring the
// branch to where it was before the operation started.
func (r *Repo) AbortOperation(ctx context.Context) error {
	op, err := r.OperationState(ctx)
	if err != nil {
		return err
	}
	switch op {
	case OpMerge:
		_, err = r.runner.Run(ctx, r.Root, "merge", "--abort")
	case OpRebase:
		_, err = r.runner.Run(ctx, r.Root, "rebase", "--abort")
	case OpCherryPick:
		_, err = r.runner.Run(ctx, r.Root, "cherry-pick", "--abort")
	case OpRevert:
		_, err = r.runner.Run(ctx, r.Root, "revert", "--abort")
	default:
		return errors.New("no operation in progress")
	}
	r.refreshHead(ctx)
	r.cleanupRebaseState(ctx)
	return err
}

// ContinueOperation finishes an in-progress operation after
// conflicts are resolved. Unresolved conflicts come back as an error
// naming them; nothing is marked resolved implicitly.
func (r *Repo) ContinueOperation(ctx context.Context) error {
	op, err := r.OperationState(ctx)
	if err != nil {
		return err
	}
	if op == OpNone {
		return errors.New("no operation in progress")
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return err
	}
	var conflicted []string
	for _, c := range changes {
		if c.Conflicted() {
			conflicted = append(conflicted, c.Path)
		}
	}
	if len(conflicted) > 0 {
		return fmt.Errorf("unresolved conflicts: %s", strings.Join(conflicted, ", "))
	}
	switch op {
	case OpMerge:
		// Resolved and staged: commit completes the merge with the
		// prepared message. If everything was already committed by
		// hand the state is gone and OperationState said so above.
		_, err = r.runner.Run(ctx, r.Root, "commit", "--no-edit")
	case OpRebase:
		// continueRebase drives the interactive-rebase loop:
		// --continue from a conflict/Edit stop, message amends
		// at break stops, editor pinned throughout.
		err = r.continueRebase(ctx)
	case OpCherryPick, OpRevert:
		// A pick/revert whose resolution is "already applied" —
		// nothing staged, nothing conflicted — has no commit to
		// make: git's --continue refuses an empty commit, and
		// --skip is the continuation that moves to the next in
		// the sequence (or finishes). With staged resolution
		// changes, --continue commits them, editor pinned.
		staged := false
		for _, c := range changes {
			if c.Staged() && !c.Conflicted() {
				staged = true
			}
		}
		verb := "--continue"
		if !staged {
			verb = "--skip"
		}
		_, err = r.runner.Run(ctx, r.Root,
			"-c", "core.editor=true", string(op), verb)
	}
	r.refreshHead(ctx)
	// A Continue that stops again (next conflict or Edit) keeps
	// the interactive-rebase state; one that finishes removes it.
	r.cleanupRebaseState(ctx)
	return err
}
