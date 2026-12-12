package git

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Stash operations, IntelliJ/Rebased shape: Stash Changes… records
// the working tree (tracked changes by default, untracked only when
// asked, index optionally kept in place), Unstash Changes… lists the
// stash stack and applies, pops, drops, clears, or branches from an
// entry. Nothing here loses changes silently: a conflicting pop
// keeps its stash entry (git's own behavior, surfaced to the user),
// drop and clear are the caller's confirmed decisions, and a stash
// is never taken or applied behind the user's back.

// Stash is one entry of the stash stack, newest first in Stashes.
type Stash struct {
	// Ref is the reflog selector, "stash@{0}".
	Ref string
	// Hash is the stash commit.
	Hash string
	// Message is what the user typed, or git's default
	// ("WIP on main: abc1234 subject" reduced to its tail).
	Message string
	// Branch is where the stash was taken, "" when unparseable.
	Branch string
	// Author/AuthorEmail are the stash commit's author — who
	// took the stash — carried into the Log row (Commit).
	Author      string
	AuthorEmail string
	Date        time.Time
	// Parents: base commit, index commit, and (with untracked
	// files) the untracked-files commit.
	Parents []string
}

// Commit views the stash as a commit against its base, so the Log
// inspector's file list and diff work on it unchanged. Parents
// holds only the base commit, like a stash row in Log: the index
// and untracked-files parents stay out of the graph (StashFiles
// reads them from the Stash itself).
func (s Stash) Commit() Commit {
	var parents []string
	if len(s.Parents) > 0 {
		parents = s.Parents[:1]
	}
	return Commit{
		Hash: s.Hash, Short: shortHashOf(s.Hash), Subject: s.Message,
		Author: s.Author, AuthorEmail: s.AuthorEmail,
		Date: s.Date, Parents: parents, StashRef: s.Ref,
	}
}

func shortHashOf(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

const stashFormat = "--format=%gd%x00%H%x00%gs%x00%an%x00%ae%x00%aI%x00%P%x1e"

// Stashes returns the stash stack, newest first. No stashes is an
// empty list, not an error.
func (r *Repo) Stashes(ctx context.Context) ([]Stash, error) {
	out, err := r.runner.Run(ctx, r.Root, "stash", "list", stashFormat)
	if err != nil {
		return nil, err
	}
	return ParseStashes(out)
}

// ParseStashes parses `git stash list` output produced with
// stashFormat. The reflog subject carries the branch and message:
// "WIP on main: 1a2b3c4 subject" for a default stash, "On main: msg"
// for a named one.
func ParseStashes(out []byte) ([]Stash, error) {
	var stashes []Stash
	for _, record := range strings.Split(string(out), "\x1e") {
		record = strings.Trim(record, "\n")
		if record == "" {
			continue
		}
		fields := strings.Split(record, "\x00")
		if len(fields) != 7 {
			return nil, fmt.Errorf("git stash list: malformed record %q", record)
		}
		date, err := time.Parse(time.RFC3339, fields[5])
		if err != nil {
			return nil, fmt.Errorf("git stash list: bad date %q: %w", fields[5], err)
		}
		branch, message := parseStashSubject(fields[2])
		var parents []string
		if fields[6] != "" {
			parents = strings.Split(fields[6], " ")
		}
		stashes = append(stashes, Stash{
			Ref: fields[0], Hash: fields[1], Message: message,
			Branch: branch, Author: fields[3], AuthorEmail: fields[4],
			Date: date, Parents: parents,
		})
	}
	return stashes, nil
}

func parseStashSubject(subject string) (branch, message string) {
	for _, prefix := range []string{"WIP on ", "On "} {
		if rest, ok := strings.CutPrefix(subject, prefix); ok {
			if b, m, found := strings.Cut(rest, ": "); found {
				return b, m
			}
			return "", subject
		}
	}
	return "", subject
}

// ErrNothingToStash reports a clean tree (or only untracked files
// the user did not ask to include): no stash was created.
var ErrNothingToStash = errors.New("nothing to stash")

// StashPush records the working tree as a new stash and restores
// the tree to HEAD. Tracked changes only unless includeUntracked;
// keepIndex leaves staged changes in the index and working tree
// (only unstaged work is stashed) — IntelliJ's two checkboxes.
// A merge/rebase in progress, unresolved conflicts, an unborn HEAD,
// or nothing to save are refused with the reason, tree untouched.
func (r *Repo) StashPush(ctx context.Context, message string,
	includeUntracked, keepIndex bool) error {
	if err := r.guardNoOperation(ctx, "stash"); err != nil {
		return err
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return errors.New("nothing to stash against: this repository has no commits yet")
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return err
	}
	tracked, untracked := 0, 0
	for _, c := range changes {
		switch {
		case c.Conflicted():
			return fmt.Errorf("resolve conflicts first: %s is unmerged", c.Path)
		case c.Untracked():
			untracked++
		default:
			tracked++
		}
	}
	if tracked == 0 && !(includeUntracked && untracked > 0) {
		if untracked > 0 {
			return fmt.Errorf("%w: only %d untracked file(s) — include untracked files to stash them",
				ErrNothingToStash, untracked)
		}
		return fmt.Errorf("%w: the working tree is clean", ErrNothingToStash)
	}
	args := []string{"stash", "push"}
	if keepIndex {
		args = append(args, "--keep-index")
	}
	if includeUntracked {
		args = append(args, "--include-untracked")
	}
	if message = strings.TrimSpace(message); message != "" {
		args = append(args, "-m", message)
	}
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return err
	}
	// git exits 0 with this line when there is nothing to save
	// (the tree changed under us since the status check); that is
	// not a stash, and must not read as one.
	if strings.Contains(string(out), "No local changes to save") {
		return fmt.Errorf("%w: git found no local changes to save", ErrNothingToStash)
	}
	return nil
}

// StashSilently is IntelliJ's one-click Stash Silently: tracked
// and untracked changes together, no dialog, under an automatic
// message naming the branch and the time ("Stash Silently on
// main 2026-12-12 19:49:18"; "detached HEAD" when no branch is
// checked out), so the entry is recognisable in the stash list
// and the Log. A clean tree is ErrNothingToStash, propagated
// from StashPush; the mid-operation and unborn-HEAD guards are
// StashPush's too.
func (r *Repo) StashSilently(ctx context.Context) error {
	r.refreshHead(ctx)
	where := r.Branch
	if where == "" {
		where = "detached HEAD"
	}
	message := fmt.Sprintf("Stash Silently on %s %s",
		where, time.Now().Format("2006-01-02 15:04:05"))
	return r.StashPush(ctx, message, true, false)
}

var stashRefPattern = regexp.MustCompile(`^stash@\{\d+\}$`)

// validStashRef keeps a selector from ever being read as a flag or
// another revision; refs come from Stashes, never free text.
func validStashRef(ref string) error {
	if !stashRefPattern.MatchString(ref) {
		return fmt.Errorf("not a stash entry: %q", ref)
	}
	return nil
}

// guardNoOperation refuses stash operations mid-merge/rebase, where
// the index holds conflict stages a stash would mangle.
func (r *Repo) guardNoOperation(ctx context.Context, verb string) error {
	op, err := r.OperationState(ctx)
	if err != nil {
		return err
	}
	if op != OpNone {
		return fmt.Errorf("cannot %s while a %s is in progress — Continue or Abort it first",
			verb, op)
	}
	return nil
}

// StashApply applies a stash to the current branch. pop also drops
// the entry, but only when the apply succeeds cleanly: on conflict
// git keeps the entry and returns its error, and the tree is left
// conflicted for the user to resolve — nothing is lost either way.
// reinstateIndex restores the staged/unstaged split as stashed
// (--index). A dirty tree is git's decision, verbatim.
func (r *Repo) StashApply(ctx context.Context, ref string, pop, reinstateIndex bool) error {
	if err := validStashRef(ref); err != nil {
		return err
	}
	if err := r.guardNoOperation(ctx, "unstash"); err != nil {
		return err
	}
	verb := "apply"
	if pop {
		verb = "pop"
	}
	args := []string{"stash", verb}
	if reinstateIndex {
		args = append(args, "--index")
	}
	args = append(args, ref)
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// StashDrop removes one stash entry. The caller confirms first:
// dropped stashes are only reachable through the reflog until gc.
func (r *Repo) StashDrop(ctx context.Context, ref string) error {
	if err := validStashRef(ref); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "stash", "drop", ref)
	return err
}

// StashClear removes every stash entry. The caller confirms first.
func (r *Repo) StashClear(ctx context.Context) error {
	_, err := r.runner.Run(ctx, r.Root, "stash", "clear")
	return err
}

// StashBranch creates branch name at the stash's base commit,
// checks it out, and applies the stash there — IntelliJ's "As new
// branch". The entry is dropped only when the apply succeeds; a
// conflict keeps it, and the new branch stays checked out with the
// conflicts visible. A dirty tree or taken name is git's refusal.
func (r *Repo) StashBranch(ctx context.Context, name, ref string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("branch name is empty")
	}
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("invalid branch name: %q", name)
	}
	if err := validStashRef(ref); err != nil {
		return err
	}
	if err := r.guardNoOperation(ctx, "unstash"); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "stash", "branch", name, ref)
	r.refreshHead(ctx)
	return err
}

// StashFiles lists the files a stash touches: tracked changes
// against its base commit, plus untracked files when the stash has
// an untracked-files parent. This is the Unstash dialog's preview.
func (r *Repo) StashFiles(ctx context.Context, s Stash) ([]FileChange, error) {
	files, err := r.CommitFiles(ctx, s.Commit())
	if err != nil {
		return nil, err
	}
	if len(s.Parents) < 3 {
		return files, nil
	}
	out, err := r.runner.Run(ctx, r.Root,
		"diff-tree", "--root", "--no-commit-id", "-r", "-M", "--numstat", "-z", s.Parents[2])
	if err != nil {
		return nil, err
	}
	untracked, err := ParseNumstat(out)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[f.Path] = true
	}
	for _, f := range untracked {
		if !seen[f.Path] {
			files = append(files, f)
		}
	}
	return files, nil
}
