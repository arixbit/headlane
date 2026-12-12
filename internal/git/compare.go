package git

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Branch comparison, IntelliJ's two Branches-popup entries:
//
//   - Compare with Current: the selected branch against the current
//     branch. IntelliJ opens a Log tab of the commits only in the
//     selected branch, and selecting them all lists the files that
//     differ between the branches. Headlane hosts that file list in
//     the inspector instead (like Compare with Local), so the
//     semantics that matter here are the file difference: tip
//     against tip (git diff <branch> <current>), the net difference
//     between the two branches as they stand now. That is
//     deliberately not merge-base (three-dot) semantics: a three-dot
//     diff hides everything the current branch changed since the
//     fork, which is exactly what "how have these branches diverged"
//     asks about, and identical tips must compare empty. The
//     divergence itself is reported as commit counts — only in the
//     selected branch, only in the current — alongside the files.
//   - Show Diff with Working Tree: the selected branch against the
//     working tree, uncommitted changes and untracked files
//     included (CompareFiles). This is the one to use when the
//     question is what checking the branch out would change.
//
// Both are read-only: nothing here touches the index or the working
// tree. Direction matches Compare with Local: the selected branch
// is the old side, the current branch / working tree the new side,
// so Added counts lines the current side has that the branch does
// not.

// BranchCompare is one branch comparison's result.
type BranchCompare struct {
	// Branch is the compared branch's short name ("feature",
	// "origin/feature"); Ref is the full ref it resolved from.
	Branch string
	Ref    string
	// BranchHead and CurrentHead are the two tips compared.
	// CurrentHead is "" only for a working-tree comparison in a
	// repository whose HEAD has no commit yet (orphan checkout).
	BranchHead  string
	CurrentHead string
	// WorkingTree says the new side was the working tree, not the
	// current branch tip.
	WorkingTree bool
	// Files differ between the branch (old) and the current side
	// (new), in git's order; empty when the sides are identical.
	Files []FileChange
	// OnlyInBranch / OnlyInCurrent count the commits each side has
	// that the other does not (rev-list --left-right). Both are 0
	// when CurrentHead is "".
	OnlyInBranch  int
	OnlyInCurrent int
}

// CompareBranch compares the branch at ref — a full ref,
// "refs/heads/<name>" or "refs/remotes/<name>", so a local branch
// and a remote one that share a short name can never be confused —
// with the current branch tip, or with the working tree when
// workingTree is set. A ref that is not a branch, or a current
// branch with no commit to compare against, is an error naming the
// problem; the working-tree form needs no current commit.
func (r *Repo) CompareBranch(ctx context.Context, ref string, workingTree bool) (BranchCompare, error) {
	var result BranchCompare
	short, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok {
		short, ok = strings.CutPrefix(ref, "refs/remotes/")
	}
	if !ok || short == "" {
		return result, fmt.Errorf("not a branch ref: %q", ref)
	}
	if _, err := r.runner.Run(ctx, r.Root, "check-ref-format", ref); err != nil {
		return result, err
	}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return result, fmt.Errorf("branch %q does not exist: %v", short, err)
	}
	result = BranchCompare{
		Branch:      short,
		Ref:         ref,
		BranchHead:  strings.TrimSpace(string(out)),
		WorkingTree: workingTree,
	}

	if out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		result.CurrentHead = strings.TrimSpace(string(out))
	} else if !workingTree {
		return result, fmt.Errorf(
			"cannot compare %q with the current branch: HEAD has no commit yet", short)
	}

	if workingTree {
		files, err := r.CompareFiles(ctx, result.BranchHead)
		if err != nil {
			return result, err
		}
		result.Files = files
	} else {
		out, err := r.runner.Run(ctx, r.Root,
			"diff", "-M", "--numstat", "-z", result.BranchHead, result.CurrentHead)
		if err != nil {
			return result, err
		}
		files, err := ParseNumstat(out)
		if err != nil {
			return result, err
		}
		result.Files = files
	}

	if result.CurrentHead != "" {
		out, err := r.runner.Run(ctx, r.Root, "rev-list",
			"--left-right", "--count",
			result.BranchHead+"..."+result.CurrentHead)
		if err != nil {
			return result, err
		}
		counts := strings.Fields(string(out))
		if len(counts) != 2 {
			return result, fmt.Errorf("git rev-list: bad counts %q", out)
		}
		if result.OnlyInBranch, err = strconv.Atoi(counts[0]); err != nil {
			return result, fmt.Errorf("git rev-list: bad count %q", counts[0])
		}
		if result.OnlyInCurrent, err = strconv.Atoi(counts[1]); err != nil {
			return result, fmt.Errorf("git rev-list: bad count %q", counts[1])
		}
	}
	return result, nil
}
