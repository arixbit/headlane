package git

import (
	"context"
	"strings"
	"testing"
)

func compareByPath(files []FileChange) map[string]FileChange {
	byPath := map[string]FileChange{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	return byPath
}

// Diverged branches: feature added b.txt, main added c.txt, both
// touched a.txt differently after the fork. Tip-against-tip must
// show all three — a merge-base diff would hide main's a.txt edit
// and c.txt entirely, which is the divergence being asked about.
func TestCompareBranchDiverged(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	// Diverge a.txt on both sides after branchRepo's fork.
	runGit(t, dir, "switch", "feature")
	write(t, dir, "a.txt", "one\nfeature\n")
	commitAll(t, dir, "feature a")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "one\nmain\n")
	commitAll(t, dir, "main a")
	repo = openRepo(t, dir)

	got, err := repo.CompareBranch(ctx, "refs/heads/feature", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Branch != "feature" || got.WorkingTree {
		t.Errorf("compare = %+v, want feature vs current", got)
	}
	// feature-only: "feature work", "feature a"; main-only:
	// "main work", "main a".
	if got.OnlyInBranch != 2 || got.OnlyInCurrent != 2 {
		t.Errorf("counts = %d/%d, want 2 only in feature, 2 only in main",
			got.OnlyInBranch, got.OnlyInCurrent)
	}
	byPath := compareByPath(got.Files)
	// Old side is feature, new side is main: b.txt is deleted
	// going feature -> main, c.txt added, a.txt swaps one line.
	if f := byPath["b.txt"]; f.Added != 0 || f.Deleted != 1 {
		t.Errorf("b.txt = %+v, want +0 −1", f)
	}
	if f := byPath["c.txt"]; f.Added != 1 || f.Deleted != 0 {
		t.Errorf("c.txt = %+v, want +1 −0", f)
	}
	if f := byPath["a.txt"]; f.Added != 1 || f.Deleted != 1 {
		t.Errorf("a.txt = %+v, want +1 −1 (both sides' edits visible)", f)
	}
	if len(got.Files) != 3 {
		t.Errorf("files = %+v, want exactly a/b/c", got.Files)
	}
	// Read-only: the comparison moved nothing.
	if repo.Branch != "main" {
		t.Errorf("branch = %q after compare, want main", repo.Branch)
	}
	if changes, err := repo.Status(ctx); err != nil || len(changes) != 0 {
		t.Errorf("status after compare = %v, %v; want clean", changes, err)
	}
}

func TestCompareBranchIdenticalIsEmpty(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	runGit(t, dir, "branch", "twin", "main")
	got, err := repo.CompareBranch(ctx, "refs/heads/twin", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 0 || got.OnlyInBranch != 0 || got.OnlyInCurrent != 0 {
		t.Errorf("identical compare = %+v, want no files, no counts", got)
	}
	if got.BranchHead != got.CurrentHead {
		t.Errorf("heads = %s vs %s, want same tip", got.BranchHead, got.CurrentHead)
	}
}

func TestCompareRemoteBranch(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "-b", "main")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "push", "origin", "main", "feature")
	runGit(t, dir, "branch", "-D", "feature") // now only origin/feature

	got, err := repo.CompareBranch(ctx, "refs/remotes/origin/feature", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Branch != "origin/feature" {
		t.Errorf("branch = %q, want origin/feature", got.Branch)
	}
	byPath := compareByPath(got.Files)
	if _, ok := byPath["b.txt"]; !ok {
		t.Errorf("files = %+v, want b.txt from origin/feature", got.Files)
	}
	if got.OnlyInBranch != 1 || got.OnlyInCurrent != 1 {
		t.Errorf("counts = %d/%d, want 1/1", got.OnlyInBranch, got.OnlyInCurrent)
	}
	// The local ref of the same short name is gone: no guessing.
	if _, err := repo.CompareBranch(ctx, "refs/heads/feature", false); err == nil {
		t.Error("comparing a deleted local branch should error")
	}
}

// Show Diff with Working Tree: uncommitted edits and untracked
// files are part of the new side, unlike Compare with Current.
func TestCompareBranchWithWorkingTreeDirty(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\ndirty\n") // uncommitted
	write(t, dir, "scratch.txt", "new\n")  // untracked

	got, err := repo.CompareBranch(ctx, "refs/heads/feature", true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.WorkingTree {
		t.Error("WorkingTree should be set")
	}
	byPath := compareByPath(got.Files)
	if f := byPath["a.txt"]; f.Added != 1 || f.Deleted != 0 {
		t.Errorf("a.txt = %+v, want dirty line as +1 vs feature", f)
	}
	if f := byPath["scratch.txt"]; f.Added != 1 {
		t.Errorf("scratch.txt = %+v, want untracked +1", f)
	}
	if _, ok := byPath["b.txt"]; !ok {
		t.Errorf("files = %+v, want b.txt (on feature, not locally)", got.Files)
	}
	// Counts still describe branch-vs-current divergence.
	if got.OnlyInBranch != 1 || got.OnlyInCurrent != 1 {
		t.Errorf("counts = %d/%d, want 1/1", got.OnlyInBranch, got.OnlyInCurrent)
	}
	// The dirty tree is untouched by comparing.
	if changes, err := repo.Status(ctx); err != nil || len(changes) != 2 {
		t.Errorf("status = %v, %v; want the same 2 local changes", changes, err)
	}

	// Same dirty tree, Compare with Current: local edits invisible.
	clean, err := repo.CompareBranch(ctx, "refs/heads/feature", false)
	if err != nil {
		t.Fatal(err)
	}
	byPath = compareByPath(clean.Files)
	if _, ok := byPath["a.txt"]; ok {
		t.Errorf("a.txt in tip compare = %+v, dirty edit must not leak in", byPath["a.txt"])
	}
	if _, ok := byPath["scratch.txt"]; ok {
		t.Error("untracked file must not appear in tip compare")
	}
}

func TestCompareBranchRejectsNonBranchRef(t *testing.T) {
	_, repo := branchRepo(t)
	ctx := context.Background()
	for _, ref := range []string{
		"feature", "HEAD", "refs/tags/v1", "-feature", "refs/heads/",
		"refs/heads/nope", "",
	} {
		if _, err := repo.CompareBranch(ctx, ref, false); err == nil {
			t.Errorf("CompareBranch(%q) should error", ref)
		}
	}
}

// Orphan checkout: HEAD has no commit, so Compare with Current has
// nothing to compare against and says so, while Show Diff with
// Working Tree still works against the files on disk.
func TestCompareBranchOrphanHead(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	runGit(t, dir, "switch", "--orphan", "fresh")
	repo = openRepo(t, dir)

	if _, err := repo.CompareBranch(ctx, "refs/heads/feature", false); err == nil ||
		!strings.Contains(err.Error(), "no commit yet") {
		t.Errorf("orphan compare err = %v, want no-commit explanation", err)
	}
	got, err := repo.CompareBranch(ctx, "refs/heads/feature", true)
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentHead != "" || got.OnlyInBranch != 0 || got.OnlyInCurrent != 0 {
		t.Errorf("orphan worktree compare = %+v, want no current head/counts", got)
	}
	if _, ok := compareByPath(got.Files)["b.txt"]; !ok {
		t.Errorf("files = %+v, want b.txt vs the orphan tree", got.Files)
	}
}

// Binary and renamed files keep their numstat shape in a branch
// compare, so the inspector's binary guard and rename old-path
// handling apply exactly as for a commit's files.
func TestCompareBranchBinaryAndRename(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	runGit(t, dir, "switch", "feature")
	write(t, dir, "bin.dat", "a\x00b\x00c\n")
	runGit(t, dir, "mv", "a.txt", "renamed.txt")
	commitAll(t, dir, "binary and rename")
	runGit(t, dir, "switch", "main")
	repo = openRepo(t, dir)

	got, err := repo.CompareBranch(ctx, "refs/heads/feature", false)
	if err != nil {
		t.Fatal(err)
	}
	byPath := compareByPath(got.Files)
	if f := byPath["bin.dat"]; !f.Binary {
		t.Errorf("bin.dat = %+v, want Binary", f)
	}
	// Direction is feature -> main, so the rename reads back:
	// renamed.txt on feature is a.txt on main.
	if f := byPath["a.txt"]; f.OrigPath != "renamed.txt" {
		t.Errorf("a.txt = %+v, want rename from renamed.txt", f)
	}
}
