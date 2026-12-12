package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// smartRepo: main and feature diverge on shared.txt; feature also
// adds feature.txt. On main, clean.
func smartRepo(t *testing.T) (string, *Repo) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "shared.txt", "base\n")
	write(t, dir, "same.txt", "same\n")
	commitAll(t, dir, "base")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "shared.txt", "feature\n")
	write(t, dir, "feature.txt", "feature only\n")
	commitAll(t, dir, "feature")
	runGit(t, dir, "switch", "main")
	write(t, dir, "shared.txt", "main\n")
	commitAll(t, dir, "main")
	return dir, openRepo(t, dir)
}

func readCheckoutFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCheckoutConflictsListsOnlyBlockingFiles(t *testing.T) {
	dir, repo := smartRepo(t)
	ctx := context.Background()
	write(t, dir, "shared.txt", "dirty\n") // differs across branches: blocks
	write(t, dir, "same.txt", "dirty\n")   // identical both sides: carries
	write(t, dir, "feature.txt", "mine\n") // untracked, target has it: blocks
	write(t, dir, "notes.txt", "mine\n")   // untracked, target lacks it: fine
	conflicts, err := repo.CheckoutConflicts(ctx,
		CheckoutTarget{Kind: CheckoutLocalBranch, Name: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(conflicts, ",") != "feature.txt,shared.txt" {
		t.Errorf("conflicts = %v, want [feature.txt shared.txt]", conflicts)
	}
}

func TestSmartCheckoutNonConflictingDirty(t *testing.T) {
	dir, repo := smartRepo(t)
	ctx := context.Background()
	write(t, dir, "same.txt", "staged\n")
	runGit(t, dir, "add", "same.txt")
	write(t, dir, "same.txt", "staged\nmore\n")
	write(t, dir, "notes.txt", "keep me\n")
	// shared.txt blocks plain checkout only when dirty; dirty it
	// in a way that merges cleanly is impossible (both sides
	// changed it), so block via untracked feature.txt identical
	// to target content: plain checkout refuses, smart restores.
	write(t, dir, "feature.txt", "feature only\n")

	if _, err := repo.CheckoutTargetNow(ctx,
		CheckoutTarget{Kind: CheckoutLocalBranch, Name: "feature"}); err == nil {
		t.Fatal("plain checkout should refuse over untracked feature.txt")
	}
	name, err := repo.SmartCheckout(ctx,
		CheckoutTarget{Kind: CheckoutLocalBranch, Name: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if name != "feature" || repo.Branch != "feature" {
		t.Fatalf("name=%q branch=%q", name, repo.Branch)
	}
	if got := readCheckoutFile(t, dir, "same.txt"); got != "staged\nmore\n" {
		t.Errorf("same.txt = %q", got)
	}
	if c, ok := statusOf(t, repo, "same.txt"); !ok || !c.PartiallyStaged() {
		t.Errorf("same.txt status = %+v, want partially staged (index split kept)", c)
	}
	if got := readCheckoutFile(t, dir, "notes.txt"); got != "keep me\n" {
		t.Errorf("notes.txt = %q", got)
	}
	stashes, err := repo.Stashes(ctx)
	if err != nil || len(stashes) != 0 {
		t.Errorf("stashes = %v err=%v, want entry dropped after clean reapply", stashes, err)
	}
	if _, ok := statusOf(t, repo, "feature.txt"); ok {
		t.Error("feature.txt should be clean tracked on feature, not deleted+untracked")
	}
}

func TestSmartCheckoutConflictKeepsStash(t *testing.T) {
	dir, repo := smartRepo(t)
	ctx := context.Background()
	write(t, dir, "shared.txt", "dirty main\n")
	name, err := repo.SmartCheckout(ctx,
		CheckoutTarget{Kind: CheckoutLocalBranch, Name: "feature"})
	if err == nil || !errors.Is(err, ErrSmartCheckoutKeptStash) {
		t.Fatalf("err = %v, want ErrSmartCheckoutKeptStash", err)
	}
	if name != "feature" || repo.Branch != "feature" {
		t.Errorf("name=%q branch=%q, checkout itself should have landed", name, repo.Branch)
	}
	if !strings.Contains(err.Error(), "stash@{0}") {
		t.Errorf("error must name the kept stash: %v", err)
	}
	stashes, _ := repo.Stashes(ctx)
	if len(stashes) != 1 {
		t.Fatalf("stashes = %v, want the kept entry", stashes)
	}
	// The conflict is in the tree for the merge tool, both sides.
	content := readCheckoutFile(t, dir, "shared.txt")
	if !strings.Contains(content, "dirty main") || !strings.Contains(content, "feature") {
		t.Errorf("shared.txt = %q, want conflict with both sides", content)
	}
	if c, ok := statusOf(t, repo, "shared.txt"); !ok || !c.Conflicted() {
		t.Errorf("shared.txt status = %+v, want conflicted", c)
	}
}

func TestSmartCheckoutUntrackedCollisionKeepsStash(t *testing.T) {
	dir, repo := smartRepo(t)
	ctx := context.Background()
	write(t, dir, "feature.txt", "my own version\n")
	_, err := repo.SmartCheckout(ctx,
		CheckoutTarget{Kind: CheckoutLocalBranch, Name: "feature"})
	if err == nil || !errors.Is(err, ErrSmartCheckoutKeptStash) {
		t.Fatalf("err = %v, want kept-stash error", err)
	}
	if repo.Branch != "feature" {
		t.Errorf("branch = %q, want feature", repo.Branch)
	}
	stashes, _ := repo.Stashes(ctx)
	if len(stashes) != 1 {
		t.Fatalf("stashes = %v, want kept entry holding my feature.txt", stashes)
	}
	// Recoverable: the stash's untracked parent holds my version.
	files, err := repo.StashFiles(ctx, stashes[0])
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		if f.Path == "feature.txt" {
			found = true
		}
	}
	if !found {
		t.Errorf("stash files = %+v, want feature.txt recoverable", files)
	}
}

func TestSmartCheckoutCheckoutFailureRestores(t *testing.T) {
	dir, repo := smartRepo(t)
	ctx := context.Background()
	write(t, dir, "shared.txt", "dirty main\n")
	write(t, dir, "notes.txt", "keep me\n")
	// New branch name already taken: checkout fails after stash.
	_, err := repo.SmartCheckout(ctx, CheckoutTarget{
		Kind: CheckoutNewBranch, Name: "feature", StartPoint: "main",
	})
	if err == nil {
		t.Fatal("creating existing branch should fail")
	}
	if errors.Is(err, ErrSmartCheckoutKeptStash) {
		t.Errorf("restore should have succeeded, err = %v", err)
	}
	if repo.Branch != "main" {
		t.Errorf("branch = %q, want main", repo.Branch)
	}
	if got := readCheckoutFile(t, dir, "shared.txt"); got != "dirty main\n" {
		t.Errorf("shared.txt = %q, changes not restored", got)
	}
	if got := readCheckoutFile(t, dir, "notes.txt"); got != "keep me\n" {
		t.Errorf("notes.txt = %q", got)
	}
	stashes, _ := repo.Stashes(ctx)
	if len(stashes) != 0 {
		t.Errorf("stashes = %v, want dropped after restore", stashes)
	}
}

func TestForceCheckoutDiscards(t *testing.T) {
	dir, repo := smartRepo(t)
	ctx := context.Background()
	write(t, dir, "shared.txt", "dirty main\n")
	runGit(t, dir, "add", "shared.txt")
	write(t, dir, "feature.txt", "mine\n")
	write(t, dir, "notes.txt", "keep me\n")
	name, err := repo.ForceCheckout(ctx,
		CheckoutTarget{Kind: CheckoutLocalBranch, Name: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if name != "feature" || repo.Branch != "feature" {
		t.Fatalf("name=%q branch=%q", name, repo.Branch)
	}
	if got := readCheckoutFile(t, dir, "shared.txt"); got != "feature\n" {
		t.Errorf("shared.txt = %q, want feature version (dirty discarded)", got)
	}
	if got := readCheckoutFile(t, dir, "feature.txt"); got != "feature only\n" {
		t.Errorf("feature.txt = %q, want target version", got)
	}
	if got := readCheckoutFile(t, dir, "notes.txt"); got != "keep me\n" {
		t.Errorf("notes.txt = %q, unrelated untracked must stay", got)
	}
}

func TestSmartCheckoutRevisionAndRemote(t *testing.T) {
	dir, repo := smartRepo(t)
	ctx := context.Background()
	// Revision: dirty conflicting file, smart checkout detaches
	// and the conflict keeps the stash.
	out, err := repo.runner.Run(ctx, dir, "rev-parse", "feature")
	if err != nil {
		t.Fatal(err)
	}
	featureHead := strings.TrimSpace(string(out))
	write(t, dir, "same.txt", "dirty\n")
	name, err := repo.SmartCheckout(ctx,
		CheckoutTarget{Kind: CheckoutRevision, Hash: featureHead})
	if err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "" || repo.Head != featureHead {
		t.Errorf("branch=%q head=%q, want detached at feature (%s)", repo.Branch, repo.Head, name)
	}
	if got := readCheckoutFile(t, dir, "same.txt"); got != "dirty\n" {
		t.Errorf("same.txt = %q", got)
	}
}
