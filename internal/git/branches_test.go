package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// branchRepo: main with two commits, feature branched at first with
// its own commit, back on main.
func branchRepo(t *testing.T) (string, *Repo) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "b.txt", "feature\n")
	commitAll(t, dir, "feature work")
	runGit(t, dir, "switch", "main")
	write(t, dir, "c.txt", "main\n")
	commitAll(t, dir, "main work")
	return dir, openRepo(t, dir)
}

func TestAllBranchesLocalAndRecent(t *testing.T) {
	_, repo := branchRepo(t)
	list, err := repo.AllBranches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Local) != 2 || len(list.Remote) != 0 {
		t.Fatalf("list = %+v, want 2 local 0 remote", list)
	}
	for _, b := range list.Local {
		if b.Name == "main" && !b.Current {
			t.Error("main should be current")
		}
		if b.Upstream != "" {
			t.Errorf("%s upstream = %q, want none", b.Name, b.Upstream)
		}
	}
	if len(list.Recent) == 0 || list.Recent[0] != "feature" {
		t.Errorf("recent = %v, want feature first", list.Recent)
	}
}

func TestCheckoutAndDirtyTreeRefusal(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	if err := repo.Checkout(ctx, "feature"); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "feature" {
		t.Fatalf("branch = %q, want feature", repo.Branch)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Error("b.txt should exist on feature")
	}
	// Dirty a file that differs between branches: git must refuse,
	// and the dirty content must survive untouched.
	write(t, dir, "a.txt", "dirty\n")
	runGit(t, dir, "switch", "main")            // a.txt same on both: carries over
	write(t, dir, "c.txt", "dirty main file\n") // c.txt absent on feature
	err := repo.Checkout(ctx, "feature")
	if err == nil {
		t.Fatal("checkout over dirty c.txt should be refused by git")
	}
	if repo.Branch != "main" {
		t.Errorf("branch = %q after refused checkout, want main", repo.Branch)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "c.txt"))
	if string(data) != "dirty main file\n" {
		t.Errorf("c.txt = %q, dirty work must not be discarded", data)
	}
}

func TestCheckoutRemoteCreatesTrackingBranch(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "-b", "main")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "push", "-u", "origin", "main", "feature")
	runGit(t, dir, "branch", "-D", "feature") // now only origin/feature

	list, err := repo.AllBranches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Remote) != 2 {
		t.Fatalf("remote = %+v, want origin/main and origin/feature", list.Remote)
	}
	var main *Branch
	for i := range list.Local {
		if list.Local[i].Name == "main" {
			main = &list.Local[i]
		}
	}
	if main == nil || main.Upstream != "origin/main" || main.Ahead != 0 || main.Behind != 0 {
		t.Fatalf("main tracking = %+v, want origin/main ↑0 ↓0", main)
	}

	var remoteFeature RemoteBranch
	for _, rb := range list.Remote {
		if rb.Name == "origin/feature" {
			remoteFeature = rb
		}
	}
	local, err := repo.CheckoutRemote(ctx, remoteFeature)
	if err != nil {
		t.Fatal(err)
	}
	if local != "feature" || repo.Branch != "feature" {
		t.Fatalf("local = %q branch = %q, want feature checked out", local, repo.Branch)
	}
	list, err = repo.AllBranches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range list.Local {
		if b.Name == "feature" && b.Upstream != "origin/feature" {
			t.Errorf("feature upstream = %q, want origin/feature (tracking)", b.Upstream)
		}
	}
	// Ahead/behind: one local commit on feature, upstream unchanged.
	write(t, dir, "d.txt", "ahead\n")
	commitAll(t, dir, "ahead")
	list, _ = repo.AllBranches(ctx)
	for _, b := range list.Local {
		if b.Name == "feature" && (b.Ahead != 1 || b.Behind != 0) {
			t.Errorf("feature ahead/behind = %d/%d, want 1/0", b.Ahead, b.Behind)
		}
	}
}

func TestNewRenameDeleteBranch(t *testing.T) {
	_, repo := branchRepo(t)
	ctx := context.Background()

	if err := repo.NewBranch(ctx, "topic", "feature", false); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "main" {
		t.Errorf("branch = %q, new branch without checkout must not switch", repo.Branch)
	}
	if err := repo.NewBranch(ctx, "topic", "", true); err == nil {
		t.Error("duplicate branch name should fail")
	}
	if err := repo.NewBranch(ctx, "  ", "", true); err == nil {
		t.Error("empty branch name should fail")
	}
	if err := repo.NewBranch(ctx, "work", "", true); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "work" {
		t.Fatalf("branch = %q, want work checked out", repo.Branch)
	}
	if err := repo.RenameBranch(ctx, "work", "work2"); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "work2" {
		t.Errorf("branch = %q, renaming current must move HEAD", repo.Branch)
	}
	// Current branch cannot be deleted.
	if err := repo.DeleteBranch(ctx, "work2", true); !errors.Is(err, ErrDeleteCurrentBranch) {
		t.Errorf("delete current err = %v, want ErrDeleteCurrentBranch", err)
	}
	if err := repo.Checkout(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	// work2 points at main's tip: merged, safe delete works.
	if err := repo.DeleteBranch(ctx, "work2", false); err != nil {
		t.Fatal(err)
	}
	// topic points at feature's unmerged commit: safe delete refuses
	// with ErrBranchNotMerged and deletes nothing; force deletes.
	if err := repo.DeleteBranch(ctx, "topic", false); !errors.Is(err, ErrBranchNotMerged) {
		t.Fatalf("delete unmerged err = %v, want ErrBranchNotMerged", err)
	}
	if err := repo.DeleteBranch(ctx, "topic", true); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteBranch(ctx, "nope", false); err == nil ||
		errors.Is(err, ErrBranchNotMerged) {
		t.Errorf("delete missing err = %v, want git's plain error", err)
	}
}

func TestMergeCleanConflictAbortContinue(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	if err := repo.MergeBranch(ctx, "feature"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Error("merge should bring b.txt onto main")
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("op = %q after clean merge, want none", op)
	}

	// Conflicting merge: both sides edit a.txt.
	runGit(t, dir, "switch", "-c", "side")
	write(t, dir, "a.txt", "side\n")
	commitAll(t, dir, "side edit")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "main edit\n")
	commitAll(t, dir, "main edit")
	repo = openRepo(t, dir)
	if err := repo.MergeBranch(ctx, "side"); err == nil {
		t.Fatal("conflicting merge should error")
	}
	if op, _ := repo.OperationState(ctx); op != OpMerge {
		t.Fatalf("op = %q, want merge in progress", op)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || !c.Conflicted() {
		t.Errorf("a.txt status = %+v, want conflicted", c)
	}
	if err := repo.ContinueOperation(ctx); err == nil ||
		!strings.Contains(err.Error(), "a.txt") {
		t.Errorf("continue with conflicts err = %v, want it naming a.txt", err)
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("op = %q after abort, want none", op)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "main edit\n" {
		t.Errorf("a.txt = %q after abort, want pre-merge content", data)
	}

	// Same conflict, resolved by hand, Continue completes the merge.
	if err := repo.MergeBranch(ctx, "side"); err == nil {
		t.Fatal("conflicting merge should error again")
	}
	write(t, dir, "a.txt", "resolved\n")
	runGit(t, dir, "add", "a.txt")
	if err := repo.ContinueOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("op = %q after continue, want none", op)
	}
	commits, err := repo.Log(ctx, 1)
	if err != nil || len(commits) != 1 || len(commits[0].Parents) != 2 {
		t.Errorf("HEAD = %+v, want a merge commit", commits)
	}
}

func TestRebaseCleanConflictAbort(t *testing.T) {
	dir, repo := branchRepo(t)
	ctx := context.Background()
	if err := repo.Checkout(ctx, "feature"); err != nil {
		t.Fatal(err)
	}
	if err := repo.RebaseOnto(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "c.txt")); err != nil {
		t.Error("rebased feature should contain main's c.txt")
	}

	// Conflicting rebase, then abort restores the branch.
	runGit(t, dir, "switch", "-c", "side2", "main")
	write(t, dir, "a.txt", "side2\n")
	commitAll(t, dir, "side2 edit")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "main2\n")
	commitAll(t, dir, "main2 edit")
	runGit(t, dir, "switch", "side2")
	repo = openRepo(t, dir)
	headBefore := repo.Head
	if err := repo.RebaseOnto(ctx, "main"); err == nil {
		t.Fatal("conflicting rebase should error")
	}
	if op, _ := repo.OperationState(ctx); op != OpRebase {
		t.Fatalf("op = %q, want rebase in progress", op)
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("op = %q after abort, want none", op)
	}
	repo = openRepo(t, dir)
	if repo.Branch != "side2" || repo.Head != headBefore {
		t.Errorf("after abort branch/head = %q/%q, want side2/%q",
			repo.Branch, repo.Head, headBefore)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "side2\n" {
		t.Errorf("a.txt = %q after abort, want side2 content", data)
	}
	if err := repo.AbortOperation(ctx); err == nil {
		t.Error("abort with nothing in progress should error")
	}
}
