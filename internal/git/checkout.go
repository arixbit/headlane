package git

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Smart / Force Checkout, IntelliJ's answer to a checkout a dirty
// tree blocks: instead of git's bare refusal, the user chooses.
// Smart Checkout stashes everything (untracked included), checks
// out, and reapplies the stash with its index split; Force
// Checkout discards the local changes; Cancel changes nothing.
// The invariant: no failure path loses work silently. A stash
// taken for a smart checkout is dropped only after it reapplies
// cleanly; every other outcome keeps the entry and the returned
// error names it, so the changes are recoverable from Unstash.

// CheckoutKind is what a checkout target is.
type CheckoutKind string

const (
	CheckoutLocalBranch  CheckoutKind = "branch"
	CheckoutRemoteBranch CheckoutKind = "remote-branch"
	CheckoutRevision     CheckoutKind = "revision"
	CheckoutNewBranch    CheckoutKind = "new-branch"
)

// CheckoutTarget is one checkout the Branches popup, the Log
// context menu, or the New Branch dialog can ask for.
type CheckoutTarget struct {
	Kind CheckoutKind
	// Name is the local branch name, or the new branch's name.
	Name string
	// Remote is set for CheckoutRemoteBranch.
	Remote RemoteBranch
	// Hash is set for CheckoutRevision.
	Hash string
	// StartPoint is where a new branch starts ("" = HEAD).
	StartPoint string
}

// Label names the target for dialogs and status text.
func (t CheckoutTarget) Label() string {
	switch t.Kind {
	case CheckoutRemoteBranch:
		return t.Remote.Name
	case CheckoutRevision:
		return shortHashOf(t.Hash)
	default:
		return t.Name
	}
}

// ref is the revision the target tree is compared against: the
// branch tip, the remote tip, the commit, or a new branch's start.
func (t CheckoutTarget) ref() string {
	switch t.Kind {
	case CheckoutRemoteBranch:
		return "refs/remotes/" + t.Remote.Name
	case CheckoutRevision:
		return t.Hash
	case CheckoutNewBranch:
		if t.StartPoint != "" {
			return t.StartPoint
		}
		return "HEAD"
	default:
		return "refs/heads/" + t.Name
	}
}

func (t CheckoutTarget) validate() error {
	switch t.Kind {
	case CheckoutLocalBranch, CheckoutNewBranch:
		if strings.TrimSpace(t.Name) == "" || strings.HasPrefix(t.Name, "-") {
			return fmt.Errorf("invalid branch name: %q", t.Name)
		}
		if t.StartPoint != "" && strings.HasPrefix(t.StartPoint, "-") {
			return fmt.Errorf("invalid start point: %q", t.StartPoint)
		}
	case CheckoutRemoteBranch:
		if t.Remote.Name == "" || t.Remote.Short == "" ||
			strings.HasPrefix(t.Remote.Name, "-") {
			return fmt.Errorf("invalid remote branch: %q", t.Remote.Name)
		}
	case CheckoutRevision:
		return validHash(t.Hash)
	default:
		return fmt.Errorf("unknown checkout target kind: %q", t.Kind)
	}
	return nil
}

// checkout runs the plain checkout for the target. force adds
// git's -f (discard local changes, untracked files in the way
// included — the caller's confirmed Force Checkout).
func (r *Repo) checkout(ctx context.Context, t CheckoutTarget, force bool) (string, error) {
	if err := t.validate(); err != nil {
		return "", err
	}
	if err := r.guardNoOperation(ctx, "check out"); err != nil {
		return "", err
	}
	var args []string
	result := t.Label()
	switch t.Kind {
	case CheckoutLocalBranch:
		args = []string{"switch", "--no-guess"}
		if force {
			args = append(args, "-f")
		}
		args = append(args, t.Name)
	case CheckoutRemoteBranch:
		// IntelliJ: an existing local branch is checked out
		// as-is; otherwise a tracking local branch is created.
		if _, err := r.runner.Run(ctx, r.Root,
			"show-ref", "--verify", "--quiet", "refs/heads/"+t.Remote.Short); err == nil {
			args = []string{"switch", "--no-guess"}
			if force {
				args = append(args, "-f")
			}
			args = append(args, t.Remote.Short)
		} else {
			args = []string{"switch", "--track"}
			if force {
				args = append(args, "-f")
			}
			args = append(args, t.Remote.Name)
		}
		result = t.Remote.Short
	case CheckoutRevision:
		args = []string{"switch", "--detach"}
		if force {
			args = append(args, "-f")
		}
		args = append(args, t.Hash)
	case CheckoutNewBranch:
		args = []string{"switch", "-c", t.Name}
		if force {
			args = append(args, "-f")
		}
		if t.StartPoint != "" {
			args = append(args, t.StartPoint)
		}
	}
	if _, err := r.runner.Run(ctx, r.Root, args...); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	r.refreshHead(ctx)
	return result, nil
}

// CheckoutTargetNow is the plain checkout (git decides about a
// dirty tree, refusal verbatim) for any target kind. Checkout,
// CheckoutRemote and CheckoutRevision keep their older shapes.
func (r *Repo) CheckoutTargetNow(ctx context.Context, t CheckoutTarget) (string, error) {
	return r.checkout(ctx, t, false)
}

// CheckoutConflicts lists the dirty paths a checkout of t would
// overwrite — the files IntelliJ's Smart Checkout dialog names.
// A tracked change conflicts when the file differs between HEAD
// and the target; an untracked file conflicts when the target
// tree contains that path. Dirty files identical on both sides
// carry over and are not listed. Best-effort and read-only: an
// empty list means git should accept the checkout (or refuse for
// a reason that is not dirty files, which stays git's error).
func (r *Repo) CheckoutConflicts(ctx context.Context, t CheckoutTarget) ([]string, error) {
	if err := t.validate(); err != nil {
		return nil, err
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return nil, nil
	}
	r.refreshHead(ctx)
	differ := map[string]bool{}
	if r.Head != "" {
		out, err := r.runner.Run(ctx, r.Root,
			"diff", "--name-only", "-z", "HEAD", t.ref())
		if err != nil {
			return nil, err
		}
		for _, p := range strings.Split(string(out), "\x00") {
			if p != "" {
				differ[p] = true
			}
		}
	}
	// Untracked paths conflict with whatever the target tree
	// holds, which the HEAD diff only shows when HEAD lacks the
	// file too; list the target tree directly.
	targetFiles := map[string]bool{}
	out, err := r.runner.Run(ctx, r.Root, "ls-tree", "-r", "--name-only", "-z", t.ref())
	if err != nil {
		return nil, err
	}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			targetFiles[p] = true
		}
	}
	var conflicts []string
	for _, c := range changes {
		switch {
		case c.Conflicted():
			conflicts = append(conflicts, c.Path)
		case c.Untracked():
			if targetFiles[c.Path] {
				conflicts = append(conflicts, c.Path)
			}
		case differ[c.Path] || (c.OrigPath != "" && differ[c.OrigPath]):
			conflicts = append(conflicts, c.Path)
		}
	}
	slices.Sort(conflicts)
	return slices.Compact(conflicts), nil
}

// ErrSmartCheckoutKeptStash wraps a smart checkout that could not
// finish restoring the user's changes; the stash entry named in
// the message still holds them.
var ErrSmartCheckoutKeptStash = errors.New("smart checkout kept its stash")

// SmartCheckout is IntelliJ's Smart Checkout: stash everything
// (untracked included, index split preserved on the way back),
// check out, reapply. Returns the checked-out name like
// CheckoutTargetNow.
//
// Failure safety, in order:
//   - stash fails: nothing moved, git's error returns.
//   - checkout fails after the stash: the stash is reapplied on
//     the original branch; if that lands cleanly the entry is
//     dropped and the checkout error returns with the tree as it
//     was. If reapplying also fails, the entry is kept and the
//     error names it.
//   - reapply on the target conflicts or fails (an untracked file
//     the target also has, say): the entry is kept, conflicts
//     stay in the tree for the merge tool, and the error names
//     the kept entry — resolving the conflicts does not need it,
//     but nothing is dropped until the user says so in Unstash.
func (r *Repo) SmartCheckout(ctx context.Context, t CheckoutTarget) (string, error) {
	if err := t.validate(); err != nil {
		return "", err
	}
	if err := r.guardNoOperation(ctx, "check out"); err != nil {
		return "", err
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range changes {
		if c.Conflicted() {
			return "", fmt.Errorf("resolve conflicts first: %s is unmerged", c.Path)
		}
	}
	if len(changes) == 0 {
		return r.checkout(ctx, t, false)
	}
	message := "Headlane smart checkout to " + t.Label()
	if err := r.StashPush(ctx, message, true, false); err != nil {
		return "", err
	}
	stash, err := r.topStash(ctx)
	if err != nil {
		// The stash landed but cannot be identified; do not
		// check out over it blind. The entry is stash@{0} by
		// construction and Unstash can restore it.
		return "", fmt.Errorf("%w: changes stashed as stash@{0} (%q) but identifying it failed: %v — restore them from Unstash",
			ErrSmartCheckoutKeptStash, message, err)
	}
	name, checkoutErr := r.checkout(ctx, t, false)
	if checkoutErr != nil {
		// Back on the original branch: put the changes back.
		if applyErr := r.applyStashByHash(ctx, stash.Hash); applyErr != nil {
			return "", fmt.Errorf("%w: checkout failed (%v) and restoring your changes also failed (%v) — they are kept in %s (%q), restore them from Unstash",
				ErrSmartCheckoutKeptStash, checkoutErr, applyErr, stash.Ref, message)
		}
		r.dropStashByHash(ctx, stash.Hash)
		return "", checkoutErr
	}
	if err := r.applyStashByHash(ctx, stash.Hash); err != nil &&
		!r.untrackedRestoredOrIdentical(ctx, stash) {
		// Name the entry as it stands now (its index may have
		// shifted only if something else stashed meanwhile).
		ref := stash.Ref
		if current, findErr := r.stashByHash(ctx, stash.Hash); findErr == nil {
			ref = current.Ref
		}
		return name, fmt.Errorf("%w: checked out %s, but reapplying your changes did not finish (%v) — they are kept in %s (%q); resolve any conflicts with the merge tool, and the stash entry stays until you drop it in Unstash",
			ErrSmartCheckoutKeptStash, name, err, ref, message)
	}
	r.dropStashByHash(ctx, stash.Hash)
	r.refreshHead(ctx)
	return name, nil
}

// ForceCheckout is IntelliJ's Force Checkout: discard local
// changes (tracked and staged; untracked files in the way are
// overwritten, other untracked files stay) and check out. The
// caller confirms first, naming the files — this never runs
// unasked.
func (r *Repo) ForceCheckout(ctx context.Context, t CheckoutTarget) (string, error) {
	return r.checkout(ctx, t, true)
}

// topStash is the newest stash entry.
func (r *Repo) topStash(ctx context.Context) (Stash, error) {
	stashes, err := r.Stashes(ctx)
	if err != nil {
		return Stash{}, err
	}
	if len(stashes) == 0 {
		return Stash{}, errors.New("stash list is empty after stashing")
	}
	return stashes[0], nil
}

// stashByHash finds the entry holding hash, whose reflog index
// may have moved since it was taken.
func (r *Repo) stashByHash(ctx context.Context, hash string) (Stash, error) {
	stashes, err := r.Stashes(ctx)
	if err != nil {
		return Stash{}, err
	}
	for _, s := range stashes {
		if s.Hash == hash {
			return s, nil
		}
	}
	return Stash{}, fmt.Errorf("stash %s no longer exists", shortHashOf(hash))
}

// applyStashByHash reapplies a stash by commit hash (stable
// across reflog shifts) with its index split. It never drops the
// entry; the caller decides.
func (r *Repo) applyStashByHash(ctx context.Context, hash string) error {
	if err := validHash(hash); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "stash", "apply", "--index", hash)
	return err
}

// untrackedRestoredOrIdentical reports whether every untracked
// file in the stash is present in the worktree with identical
// bytes. git refuses to restore an untracked file the target
// branch already tracks ("already exists, no checkout") even
// when the copies are identical; in that case nothing was lost
// and the stash need not be kept for it. A differing copy, a
// missing file, or any conflicted path means the apply really
// did not finish.
func (r *Repo) untrackedRestoredOrIdentical(ctx context.Context, stash Stash) bool {
	if len(stash.Parents) < 3 {
		return false
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return false
	}
	for _, c := range changes {
		if c.Conflicted() {
			return false
		}
	}
	out, err := r.runner.Run(ctx, r.Root,
		"ls-tree", "-r", "-z", stash.Parents[2])
	if err != nil {
		return false
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok || path == "" {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 || fields[1] != "blob" {
			return false
		}
		hashOut, err := r.runner.Run(ctx, r.Root, "hash-object", "--", path)
		if err != nil || strings.TrimSpace(string(hashOut)) != fields[2] {
			return false
		}
	}
	return true
}

// dropStashByHash drops the entry holding hash after a clean
// reapply. Best-effort: a leftover entry duplicates changes the
// tree already has, which is untidy, not lossy — and the next
// Unstash shows it.
func (r *Repo) dropStashByHash(ctx context.Context, hash string) {
	if s, err := r.stashByHash(ctx, hash); err == nil {
		_ = r.StashDrop(ctx, s.Ref)
	}
}
