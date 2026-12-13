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

// Log commit operations, Rebased/IntelliJ semantics over real git:
// checkout revision detaches HEAD, cherry-pick/revert create commits
// (a merge needs its mainline parent chosen, as IntelliJ asks), reset
// moves the current branch in the mode the user picked, and a
// conflicting cherry-pick/revert stays in progress under the same
// Continue/Abort banner as merge/rebase — never auto-aborted, never
// silently resolved. Destructive modes are the caller's explicit
// choice; nothing here discards work on its own.

// validHash guards a revision argument: Log hashes are hex, and
// anything else (a leading dash above all) must never reach git where
// it could be read as a flag.
func validHash(hash string) error {
	if len(hash) < 4 || len(hash) > 64 {
		return fmt.Errorf("not a commit hash: %q", hash)
	}
	for _, c := range hash {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return fmt.Errorf("not a commit hash: %q", hash)
		}
	}
	return nil
}

// CheckoutRevision checks out a commit directly, detaching HEAD —
// IntelliJ's Checkout Revision. Local changes are carried over when
// git can, and git's refusal is verbatim when it cannot; nothing is
// stashed or discarded.
func (r *Repo) CheckoutRevision(ctx context.Context, hash string) error {
	if err := validHash(hash); err != nil {
		return err
	}
	if err := r.guardNoOperation(ctx, "check out a revision"); err != nil {
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root, "switch", "--detach", hash); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// CreateTag tags hash: lightweight when message is empty, annotated
// with the message otherwise — IntelliJ's New Tag dialog. Pushing
// the tag is the Push dialog's job, not this one's. An existing or
// invalid name is git's error, verbatim.
func (r *Repo) CreateTag(ctx context.Context, name, hash, message string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("tag name is empty")
	}
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("tag name cannot start with '-': %q", name)
	}
	if err := validHash(hash); err != nil {
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"check-ref-format", "refs/tags/"+name); err != nil {
		return err
	}
	args := []string{"tag"}
	if strings.TrimSpace(message) != "" {
		args = append(args, "-a", name, "-m", message, hash)
	} else {
		args = append(args, name, hash)
	}
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// ErrMergeNeedsMainline reports a cherry-pick/revert of a merge
// commit without a chosen mainline parent; the UI asks which parent
// the change is relative to, as IntelliJ does.
var ErrMergeNeedsMainline = errors.New(
	"merge commit: choose which parent it is relative to first")

func pickArgs(commits []Commit, mainline int) ([]string, error) {
	if len(commits) == 0 {
		return nil, errors.New("no commits selected")
	}
	var args []string
	for _, c := range commits {
		if err := validHash(c.Hash); err != nil {
			return nil, err
		}
		if len(c.Parents) > 1 && mainline < 1 {
			return nil, ErrMergeNeedsMainline
		}
		if mainline > len(c.Parents) && len(c.Parents) > 1 {
			return nil, fmt.Errorf("commit %s has %d parents; there is no parent %d",
				c.Short, len(c.Parents), mainline)
		}
	}
	if mainline >= 1 {
		args = append(args, "--mainline", strconv.Itoa(mainline))
	}
	for _, c := range commits {
		args = append(args, c.Hash)
	}
	return args, nil
}

// CherryPick applies commits onto HEAD in the order given (oldest
// first, as IntelliJ applies a multi-selection), creating one commit
// each. mainline is the parent a merge commit is relative to (0 for
// none chosen; required when any commit is a merge, and then it
// applies to the merge). A conflict returns git's error and leaves
// the cherry-pick in progress, abortable via AbortOperation.
func (r *Repo) CherryPick(ctx context.Context, commits []Commit, mainline int) error {
	args, err := pickArgs(commits, mainline)
	if err != nil {
		return err
	}
	if err := r.guardNoOperation(ctx, "cherry-pick"); err != nil {
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root,
		append([]string{"-c", "core.editor=true", "cherry-pick"}, args...)...); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// Revert creates commits undoing commits, in the order given (newest
// first for a multi-selection, so each undo applies cleanly on the
// last). Merge handling and conflicts match CherryPick.
func (r *Repo) Revert(ctx context.Context, commits []Commit, mainline int) error {
	args, err := pickArgs(commits, mainline)
	if err != nil {
		return err
	}
	if err := r.guardNoOperation(ctx, "revert"); err != nil {
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root,
		append([]string{"-c", "core.editor=true", "revert", "--no-edit"}, args...)...); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// ResetMode is how ResetTo treats the index and working tree —
// IntelliJ's Reset Current Branch to Here choices.
type ResetMode string

const (
	// ResetSoft moves the branch only; everything since the target
	// stays, staged.
	ResetSoft ResetMode = "soft"
	// ResetMixed moves the branch and unstages; working-tree files
	// are untouched.
	ResetMixed ResetMode = "mixed"
	// ResetHard moves the branch and discards all local changes to
	// tracked files. Untracked files survive.
	ResetHard ResetMode = "hard"
	// ResetKeep moves the branch, keeping index and working tree;
	// git refuses if a local change would be overwritten.
	ResetKeep ResetMode = "keep"
)

// ResetTo moves HEAD (the current branch, or detached HEAD) to hash
// in mode. It refuses while an operation is in progress or conflicts
// are unresolved, so a reset can never be used to silently escape a
// conflict the banner is offering to Continue/Abort.
func (r *Repo) ResetTo(ctx context.Context, hash string, mode ResetMode) error {
	if err := validHash(hash); err != nil {
		return err
	}
	switch mode {
	case ResetSoft, ResetMixed, ResetHard, ResetKeep:
	default:
		return fmt.Errorf("unknown reset mode %q", mode)
	}
	if err := r.guardNoOperation(ctx, "reset"); err != nil {
		return err
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return err
	}
	for _, c := range changes {
		if c.Conflicted() {
			return fmt.Errorf("cannot reset with unresolved conflicts (%s) — resolve or Abort first",
				c.Path)
		}
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"reset", "--"+string(mode), hash); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// ResetPreview is what the reset dialog warns about before the user
// confirms: how many commits HEAD has that the target does not (they
// leave the branch), whether the target is an ancestor, and how many
// tracked local changes a hard reset would discard.
type ResetPreview struct {
	CommitsLeaving int
	Ancestor       bool
	TrackedChanges int
}

func (r *Repo) ResetPreview(ctx context.Context, hash string) (ResetPreview, error) {
	var preview ResetPreview
	if err := validHash(hash); err != nil {
		return preview, err
	}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-list", "--count", hash+"..HEAD")
	if err != nil {
		return preview, err
	}
	preview.CommitsLeaving, err = strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return preview, fmt.Errorf("git rev-list: bad count %q", out)
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"merge-base", "--is-ancestor", hash, "HEAD"); err == nil {
		preview.Ancestor = true
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return preview, err
	}
	for _, c := range changes {
		if !c.Untracked() {
			preview.TrackedChanges++
		}
	}
	return preview, nil
}

// AmendMessage rewrites HEAD's commit message — IntelliJ's Edit
// Commit Message for the latest commit. --only with no pathspec
// amends the message alone: staged changes stay staged and are never
// swept into the amended commit. Older commits need interactive
// rebase, a separate milestone; this refuses anything but HEAD by
// construction (it takes no hash).
func (r *Repo) AmendMessage(ctx context.Context, message string) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", ErrEmptyMessage
	}
	if err := r.guardNoOperation(ctx, "edit the commit message"); err != nil {
		return "", err
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"commit", "--amend", "--only", "-m", message, "--"); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	r.refreshHead(ctx)
	return r.Head, nil
}

// CompareFiles lists how the working tree differs from commit hash —
// IntelliJ's Compare with Local: tracked differences from git, plus
// untracked files as additions (they exist locally and not in the
// commit). Line counts for untracked files are counted here, capped;
// a binary or oversized untracked file is marked Binary.
func (r *Repo) CompareFiles(ctx context.Context, hash string) ([]FileChange, error) {
	if err := validHash(hash); err != nil {
		return nil, err
	}
	out, err := r.runner.Run(ctx, r.Root,
		"diff", "-M", "--numstat", "-z", hash)
	if err != nil {
		return nil, err
	}
	files, err := ParseNumstat(out)
	if err != nil {
		return nil, err
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range changes {
		if !c.Untracked() {
			continue
		}
		fc := FileChange{Path: c.Path}
		data, err := os.ReadFile(filepath.Join(r.Root, c.Path))
		switch {
		case err != nil:
			// Vanished between status and read; list it without
			// counts rather than failing the whole compare.
			fc.Binary = true
		case len(data) > 4<<20 || strings.IndexByte(string(data), 0) >= 0:
			fc.Binary = true
		default:
			fc.Added = strings.Count(string(data), "\n")
			if len(data) > 0 && data[len(data)-1] != '\n' {
				fc.Added++
			}
		}
		files = append(files, fc)
	}
	return files, nil
}

// WorktreeFile returns the working-tree content of path; ok is false
// when it does not exist there (deleted locally), matching FileAt.
func (r *Repo) WorktreeFile(path string) (content string, ok bool, err error) {
	full := filepath.Join(r.Root, path)
	if info, serr := os.Stat(full); serr == nil && info.Size() > MaxFileContentBytes {
		return "", false, fmt.Errorf("%s is %d bytes, over the %d-byte content guard", path, info.Size(), MaxFileContentBytes)
	}
	data, err := os.ReadFile(full)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}
