package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Fixup/squash-into and reword-any-commit, IntelliJ's "Fixup" /
// "Squash Into" / Edit Commit Message over the interactive-rebase
// engine: staged changes become a fixup!/squash! commit naming an
// earlier commit, optionally folded into it immediately by an
// autosquash rebase; a non-HEAD message is rewritten by a one-step
// reword plan. The guards are the feature, as in rebase.go: only
// staged changes are ever committed, unstaged and untracked work
// is untouched, a dirty tracked tree refuses the fold before the
// fixup commit is created (never create-then-fail), and a
// conflicting fold stays in progress under the Continue/Abort
// banner — never auto-aborted. Warning about rewriting pushed
// commits is the dialog's job, as with interactive rebase.

// FixupMode is how staged changes fold into their target commit:
// FixupInto discards the fixup commit's message, SquashInto
// combines messages (git's composed message, editor pinned).
type FixupMode string

const (
	FixupInto  FixupMode = "fixup"
	SquashInto FixupMode = "squash"
)

func (m FixupMode) valid() error {
	switch m {
	case FixupInto, SquashInto:
		return nil
	default:
		return fmt.Errorf("unknown fixup mode %q", m)
	}
}

// FixupCommit commits exactly the staged changes as a
// fixup!/squash! commit naming targetHash (`git commit
// --fixup=<target>` / `--squash=<target>`, editor pinned so a
// squash never opens one) and returns the new HEAD hash. It is
// the first half of SquashIntoCommit, and on its own leaves the
// fold for a later autosquash rebase. The target must be an
// ancestor of HEAD other than HEAD itself — folding into HEAD is
// an amend, not a fixup. Unstaged and untracked changes are
// untouched; nothing staged is refused with the reason.
func (r *Repo) FixupCommit(ctx context.Context, targetHash string,
	mode FixupMode) (string, error) {
	if err := mode.valid(); err != nil {
		return "", err
	}
	if err := r.guardNoOperation(ctx, "create a "+string(mode)+" commit"); err != nil {
		return "", err
	}
	target, err := r.fixupTarget(ctx, targetHash)
	if err != nil {
		return "", err
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return "", err
	}
	if _, _, err := stagedPayload(changes, target); err != nil {
		return "", err
	}
	if _, err := r.runEnv(ctx, []string{"GIT_EDITOR=true"},
		"-c", "core.editor=true", "commit",
		"--"+string(mode)+"="+target); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	r.refreshHead(ctx)
	return r.Head, nil
}

// SquashIntoCommit folds the staged changes into targetHash in
// one operation: FixupCommit, then an autosquash interactive
// rebase from the target (which also folds any fixup!/squash!
// commits already in the range, as git's --autosquash would).
// Everything that would refuse the rebase — unstaged tracked
// changes, merge commits in the range, nothing staged — is
// checked before the fixup commit is created, so a refusal
// leaves history and tree exactly as they were. A conflicting
// fold returns git's error with the rebase in progress for the
// Continue/Abort banner; Abort returns to HEAD as it was when
// the rebase started — fixup commit included — so the fold can
// be retried from there.
func (r *Repo) SquashIntoCommit(ctx context.Context, targetHash string,
	mode FixupMode) error {
	if err := mode.valid(); err != nil {
		return err
	}
	if err := r.guardNoOperation(ctx, "squash into a commit"); err != nil {
		return err
	}
	target, err := r.fixupTarget(ctx, targetHash)
	if err != nil {
		return err
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return err
	}
	_, unstaged, err := stagedPayload(changes, target)
	if err != nil {
		return err
	}
	if unstaged > 0 {
		return fmt.Errorf(
			"%d unstaged tracked change(s) — commit or stash them before squashing into %s; nothing was committed or stashed for you",
			unstaged, target[:7])
	}
	commits, err := r.rangeCommits(ctx, target)
	if err != nil {
		return err
	}
	for _, c := range commits {
		if len(c.Parents) > 1 {
			return fmt.Errorf(
				"the range contains merge commit %s — squashing into %s would flatten it silently; squash into a commit after the merge",
				c.Hash[:7], target[:7])
		}
	}
	if _, err := r.FixupCommit(ctx, target, mode); err != nil {
		return err
	}
	rng, err := r.InteractiveRebaseRange(ctx, target)
	if err != nil {
		return err
	}
	steps := make([]RebaseStep, len(rng.Commits))
	for i, c := range rng.Commits {
		steps[i] = RebaseStep{Hash: c.Hash, Action: RebasePick}
	}
	return r.InteractiveRebase(ctx, RebasePlan{
		Base: rng.Base, Steps: steps, Autosquash: true,
	})
}

// RewordCommit rewrites the message of any commit in HEAD's
// history — IntelliJ's Edit Commit Message. HEAD itself goes
// through AmendMessage, so staged work stays staged; an older
// ancestor is reworded by an interactive rebase plan with a
// single reword step, inheriting its guards (merge commits in
// the range and a dirty tracked tree are refused, a conflict
// stays in progress for Continue/Abort). A commit outside HEAD's
// history is refused: there is no branch here to rewrite.
func (r *Repo) RewordCommit(ctx context.Context, hash, message string) error {
	if err := validHash(hash); err != nil {
		return err
	}
	if message = strings.TrimSpace(message); message == "" {
		return ErrEmptyMessage
	}
	if err := r.guardNoOperation(ctx, "edit the commit message"); err != nil {
		return err
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return errors.New("no commits yet — nothing to reword")
	}
	target, err := r.resolveCommitRev(ctx, hash)
	if err != nil {
		return err
	}
	if target == r.Head {
		_, err := r.AmendMessage(ctx, message)
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"merge-base", "--is-ancestor", target, "HEAD"); err != nil {
		return fmt.Errorf(
			"%s is not an ancestor of HEAD — rewording rewrites the current branch's own history",
			target[:7])
	}
	rng, err := r.InteractiveRebaseRange(ctx, target)
	if err != nil {
		return err
	}
	steps := make([]RebaseStep, len(rng.Commits))
	for i, c := range rng.Commits {
		steps[i] = RebaseStep{Hash: c.Hash, Action: RebasePick}
		if c.Hash == target {
			steps[i].Action = RebaseReword
			steps[i].Message = message
		}
	}
	return r.InteractiveRebase(ctx, RebasePlan{Base: rng.Base, Steps: steps})
}

// fixupTarget resolves and guards a fixup/squash target: a commit
// in HEAD's history, but not HEAD itself.
func (r *Repo) fixupTarget(ctx context.Context, targetHash string) (string, error) {
	if err := validHash(targetHash); err != nil {
		return "", err
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return "", errors.New("no commits yet — nothing to fold changes into")
	}
	target, err := r.resolveCommitRev(ctx, targetHash)
	if err != nil {
		return "", err
	}
	if target == r.Head {
		return "", fmt.Errorf(
			"%s is HEAD — amend it instead; a fixup into HEAD would have nothing to fold into",
			target[:7])
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"merge-base", "--is-ancestor", target, "HEAD"); err != nil {
		return "", fmt.Errorf(
			"%s is not an ancestor of HEAD — changes can only fold into a commit in the current branch's history",
			target[:7])
	}
	return target, nil
}

// stagedPayload classifies the working tree for a fixup commit:
// the staged changes are the payload, unstaged tracked changes
// are counted for SquashIntoCommit's up-front refusal, and
// untracked files are neither. Unresolved conflicts and an empty
// index are refused with the reason.
func stagedPayload(changes []Change, target string) (staged, unstaged int, err error) {
	for _, c := range changes {
		switch {
		case c.Conflicted():
			return 0, 0, fmt.Errorf("resolve conflicts first: %s is unmerged", c.Path)
		case c.Untracked():
		case c.Staged():
			staged++
			if c.Worktree != ' ' && c.Worktree != 0 {
				unstaged++
			}
		default:
			unstaged++
		}
	}
	if staged == 0 {
		return 0, unstaged, fmt.Errorf(
			"nothing staged — stage the changes to fold into %s first",
			target[:7])
	}
	return staged, unstaged, nil
}
