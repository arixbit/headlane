package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func worktreeByPath(t *testing.T, repo *Repo, path string) Worktree {
	t.Helper()
	trees, err := repo.Worktrees(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, tree := range trees {
		if sameDir(tree.Path, path) {
			return tree
		}
	}
	t.Fatalf("worktree %s not in %+v", path, trees)
	return Worktree{}
}

func TestWorktreeLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "f.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "branch", "side")
	repo := openRepo(t, dir)

	base := t.TempDir()
	wtSide := filepath.Join(base, "wt space") // spaces must survive parsing
	wtNew := filepath.Join(base, "wt-new")
	wtDet := filepath.Join(base, "wt-det")

	if err := repo.WorktreeAdd(ctx, wtSide, "side", false, ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.WorktreeAdd(ctx, wtNew, "feature", true, ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.WorktreeAdd(ctx, wtDet, "", false, "HEAD"); err != nil {
		t.Fatal(err)
	}
	if err := repo.WorktreeAdd(ctx, filepath.Join(base, "x"), "-evil", true, ""); err == nil {
		t.Fatal("flag-like branch accepted")
	}

	trees, err := repo.Worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(trees) != 4 {
		t.Fatalf("worktrees = %+v, want 4", trees)
	}
	main := trees[0]
	if !main.Main || !main.Current || main.Branch != "main" {
		t.Fatalf("main worktree = %+v", main)
	}
	if got := worktreeByPath(t, repo, wtSide); got.Branch != "side" || got.Main || got.Current {
		t.Fatalf("side worktree = %+v", got)
	}
	if got := worktreeByPath(t, repo, wtNew); got.Branch != "feature" {
		t.Fatalf("new-branch worktree = %+v", got)
	}
	if got := worktreeByPath(t, repo, wtDet); !got.Detached || got.Branch != "" {
		t.Fatalf("detached worktree = %+v", got)
	}

	// Changelists are per-worktree: state saved in main is not
	// visible in the linked worktree, and vice versa.
	state, err := repo.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.Create("main-only"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveChangelists(ctx, state); err != nil {
		t.Fatal(err)
	}
	linked := openRepo(t, wtDet)
	linkedState, err := linked.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(linkedState.Lists) != 1 || linkedState.Lists[0].Name != "Default" {
		t.Fatalf("linked worktree changelists = %+v, want fresh Default", linkedState.Lists)
	}
	if _, err := linkedState.Create("linked-only"); err != nil {
		t.Fatal(err)
	}
	if err := linked.SaveChangelists(ctx, linkedState); err != nil {
		t.Fatal(err)
	}
	mainState, err := repo.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range mainState.Lists {
		if list.Name == "linked-only" {
			t.Fatalf("linked changelist leaked into main: %+v", mainState.Lists)
		}
	}
	// From the linked worktree, it is Current and main is not.
	if got := worktreeByPath(t, linked, wtDet); !got.Current || got.Main {
		t.Fatalf("linked view of itself = %+v", got)
	}

	// Lock/unlock with reason.
	if err := repo.WorktreeLock(ctx, wtDet, "busy now"); err != nil {
		t.Fatal(err)
	}
	if got := worktreeByPath(t, repo, wtDet); !got.Locked || got.LockReason != "busy now" {
		t.Fatalf("locked worktree = %+v", got)
	}
	if err := repo.WorktreeUnlock(ctx, wtDet); err != nil {
		t.Fatal(err)
	}
	if got := worktreeByPath(t, repo, wtDet); got.Locked {
		t.Fatalf("unlocked worktree = %+v", got)
	}

	// Dirty worktree: refused without force, removed with it.
	write(t, wtNew, "f.txt", "dirty\n")
	if dirty, err := repo.WorktreeDirty(ctx, wtNew); err != nil || !dirty {
		t.Fatalf("WorktreeDirty = %v, %v", dirty, err)
	}
	if err := repo.WorktreeRemove(ctx, wtNew, false); err == nil {
		t.Fatal("dirty worktree removed without force")
	}
	if err := repo.WorktreeRemove(ctx, wtNew, true); err != nil {
		t.Fatal(err)
	}

	// Main and current are refused even with force.
	if err := repo.WorktreeRemove(ctx, dir, true); err == nil {
		t.Fatal("main/current worktree removed")
	}
	if err := linked.WorktreeRemove(ctx, wtDet, true); err == nil {
		t.Fatal("current (linked) worktree removed from itself")
	}

	// Locked + force removes (double --force under the hood).
	if err := repo.WorktreeLock(ctx, wtDet, ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.WorktreeRemove(ctx, wtDet, false); err == nil {
		t.Fatal("locked worktree removed without force")
	}
	if err := repo.WorktreeRemove(ctx, wtDet, true); err != nil {
		t.Fatal(err)
	}

	// Prune: delete a worktree directory by hand; dry-run reports
	// and keeps the entry, real prune drops it.
	if err := os.RemoveAll(wtSide); err != nil {
		t.Fatal(err)
	}
	if got := worktreeByPath(t, repo, wtSide); got.Prunable == "" {
		t.Fatalf("deleted worktree not prunable: %+v", got)
	}
	report, err := repo.WorktreePrune(ctx, true)
	if err != nil || report == "" {
		t.Fatalf("prune dry-run = %q, %v", report, err)
	}
	worktreeByPath(t, repo, wtSide) // still listed after dry-run
	if _, err := repo.WorktreePrune(ctx, false); err != nil {
		t.Fatal(err)
	}
	trees, err = repo.Worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(trees) != 1 {
		t.Fatalf("after prune worktrees = %+v, want only main", trees)
	}
}
