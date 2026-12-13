package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Rebase preview and per-file shelf diff: the read-only halves
// of two dialogs. PreviewInteractiveRebase validates a plan
// against base..HEAD and computes the resulting commit list
// without touching the repository, so the dialog can show the
// shape of the rewrite (order, drops, folds) before the user
// commits to it. ShelfFileDiff extracts one file's unified
// diff from a shelf, so the unshelve preview can show a single
// file instead of the whole patch.

// RebasePreviewStep is one row of a previewed interactive
// rebase, in apply order (oldest first, as the plan applies).
type RebasePreviewStep struct {
	// Action is the step's RebaseAction as a string
	// ("pick", "reword", "edit", "squash", "fixup", "drop").
	Action string
	Hash   string
	// Subject is the commit's subject, or the first line of a
	// reword step's new message when one is set.
	Subject string
	// Lane is always 0: an interactive rebase replays onto a
	// single lane. It is carried so the preview can be drawn
	// with the Log's graph painter unchanged.
	Lane int
	// Dropped marks a drop step: present in the preview (so
	// the user sees what goes away), absent from the result.
	Dropped bool
	// FoldedInto is, for a squash/fixup step, the hash of the
	// kept commit it folds into — the head of its squash
	// group, not an intervening squash step. "" otherwise.
	FoldedInto string
}

// PreviewInteractiveRebase validates steps against the commits
// in base..HEAD and returns the preview rows in apply order.
// base is a commit hash or any revision resolving to one
// ("" previews from the root, like a --root plan); it must be
// an ancestor of HEAD. steps must be exactly the range's
// commits, each once — the same set ValidateRebasePlan
// requires — with no merge commits in the range, a first kept
// commit that does not squash into nothing, and at least one
// commit kept. Unlike ValidateRebasePlan, a reword step needs
// no message yet: previewing is how the user decides, and the
// message is only required to execute. Nothing in the
// repository is mutated; the only git calls are reads.
func (r *Repo) PreviewInteractiveRebase(ctx context.Context, base string, steps []RebaseStep) ([]RebasePreviewStep, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.headOID(ctx) == "" {
		return nil, errors.New("no commits yet — nothing to rebase")
	}
	if base = strings.TrimSpace(base); base != "" {
		resolved, err := r.resolveCommitRev(ctx, base)
		if err != nil {
			return nil, fmt.Errorf("rebase base %q: %v", base, err)
		}
		base = resolved
	}
	commits, err := r.planRangeCommits(ctx, base)
	if err != nil {
		return nil, err
	}
	if len(commits) == 0 && len(steps) == 0 {
		return nil, nil // base is HEAD: an empty preview, not an error
	}
	byHash := make(map[string]Commit, len(commits))
	for _, c := range commits {
		if len(c.Parents) > 1 {
			return nil, fmt.Errorf(
				"the range contains merge commit %s — interactive rebase here refuses merges rather than flattening them silently; rebase from a commit after the merge",
				c.Hash[:min(7, len(c.Hash))])
		}
		byHash[c.Hash] = c
	}

	seen := make(map[string]bool, len(steps))
	kept := 0
	groupHead := "" // hash of the kept commit squash/fixup folds into
	preview := make([]RebasePreviewStep, 0, len(steps))
	for i, step := range steps {
		if err := validHash(step.Hash); err != nil {
			return nil, err
		}
		commit, inRange := byHash[step.Hash]
		if !inRange || seen[step.Hash] {
			return nil, fmt.Errorf("commit %s is not in the rebase range (or appears twice)", step.Hash[:7])
		}
		seen[step.Hash] = true
		row := RebasePreviewStep{
			Action:  string(step.Action),
			Hash:    step.Hash,
			Subject: commit.Subject,
			Lane:    0,
		}
		switch step.Action {
		case RebasePick, RebaseEdit:
			groupHead = step.Hash
			kept++
		case RebaseReword:
			if message := strings.TrimSpace(step.Message); message != "" {
				row.Subject, _, _ = strings.Cut(message, "\n")
			}
			groupHead = step.Hash
			kept++
		case RebaseSquash, RebaseFixup:
			if kept == 0 {
				return nil, fmt.Errorf(
					"%s cannot %s into nothing — the first kept commit must be pick, reword or edit (step %d)",
					step.Hash[:7], step.Action, i+1)
			}
			row.FoldedInto = groupHead
			kept++
		case RebaseDrop:
			row.Dropped = true
		default:
			return nil, fmt.Errorf("unknown rebase action %q", step.Action)
		}
		preview = append(preview, row)
	}
	for _, c := range commits {
		if !seen[c.Hash] {
			return nil, fmt.Errorf("commit %s is missing from the rebase plan", c.Hash[:7])
		}
	}
	if kept == 0 {
		return nil, errors.New("cannot drop every commit — at least one must be kept")
	}
	return preview, nil
}

// ShelfFileDiff returns the unified diff for one file of a
// shelf: for a tracked file, its section of the shelf's patch
// (path may name either side of a rename); for an untracked
// copy, a synthesized added-file diff of the stored content
// (a symlink diffs as its target, as git represents it; a
// binary copy gets the binary header without content). A path
// the shelf does not contain, an unknown shelf, or a patch
// with no section for a tracked file is an error naming it —
// never an empty diff that looks like "no changes". The preview
// is capped at maxShelfFileDiffBytes: a larger section (or a
// larger untracked copy, read only up to the cap) is truncated
// with a marker rather than poured whole into the dialog.
func (r *Repo) ShelfFileDiff(ctx context.Context, id, path string) (string, error) {
	shelf, err := r.loadShelf(ctx, id)
	if err != nil {
		return "", err
	}
	for _, f := range shelf.Files {
		if f.Path == path || (f.OrigPath != "" && f.OrigPath == path) {
			patch, err := r.ShelfPatch(ctx, id)
			if err != nil {
				return "", err
			}
			if patch == "" {
				return "", fmt.Errorf("shelf %q is missing its patch", shelf.Name)
			}
			if section, err := filterPatchFiles(patch, []FileChange{f}); err == nil {
				return capShelfFileDiff(section), nil
			}
			// A mode-only change has no ---/+++ lines for
			// filterPatchFiles to match; fall back to the
			// section's diff --git header.
			for _, section := range splitPatchSections(patch) {
				header, _, _ := strings.Cut(section, "\n")
				if header == "diff --git a/"+f.Path+" b/"+f.Path ||
					(f.OrigPath != "" && header == "diff --git a/"+f.OrigPath+" b/"+f.Path) {
					return capShelfFileDiff(section), nil
				}
			}
			return "", fmt.Errorf("shelf patch has no section for %s — the shelf may be corrupt", f.Path)
		}
	}
	for _, f := range shelf.Untracked {
		if f.Path != path {
			continue
		}
		dir, err := r.shelfDir(ctx, id)
		if err != nil {
			return "", err
		}
		if f.Link != "" {
			return capShelfFileDiff(addedFileDiff(path, "120000", []byte(f.Link))), nil
		}
		stored, err := shelfCopyPath(dir, f.Path)
		if err != nil {
			return "", err
		}
		// Bounded read: past the preview cap the stored copy is
		// never shown, so it is never loaded either; the diff
		// synthesized from the prefix is truncated with the
		// marker by capShelfFileDiff below.
		data, _, err := readFilePrefix(stored, maxShelfFileDiffBytes)
		if err != nil {
			return "", fmt.Errorf("shelf %q untracked copy of %s: %w", shelf.Name, path, err)
		}
		mode := "100644"
		if f.Mode.Perm()&0o111 != 0 {
			mode = "100755"
		}
		return capShelfFileDiff(addedFileDiff(path, mode, data)), nil
	}
	return "", fmt.Errorf("shelf %q has no file %s", shelf.Name, path)
}

// addedFileDiff synthesizes the unified diff git would print
// for a newly added file with the given mode and content. No
// index line is emitted: there is no blob hash to name, and
// inventing one would be a lie a later apply could trip on —
// this text is for preview. Paths are written as-is, matching
// the shelf patch's own convention for unquoted paths.
func addedFileDiff(path, mode string, data []byte) string {
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\n", path, path)
	fmt.Fprintf(&b, "new file mode %s\n", mode)
	if isBinaryChunk(string(data[:min(len(data), binarySniffBytes)])) {
		fmt.Fprintf(&b, "Binary files /dev/null and b/%s differ\n", path)
		return b.String()
	}
	if len(data) == 0 {
		return b.String()
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // trailing newline ends the last line
	}
	fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n", path)
	fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, line := range lines {
		b.WriteByte('+')
		b.WriteString(line)
		if !strings.HasSuffix(line, "\n") {
			b.WriteString("\n\\ No newline at end of file\n")
		}
	}
	return b.String()
}
