package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stashRepo(t *testing.T) (string, *Repo) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "b.txt", "bee\n")
	commitAll(t, dir, "first")
	return dir, openRepo(t, dir)
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStashPushListApplyPop(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "two\n")
	write(t, dir, "new.txt", "untracked\n")

	// Default: tracked only, untracked stays.
	if err := repo.StashPush(ctx, "work in progress", false, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "one\n" {
		t.Fatalf("a.txt after stash = %q, want restored", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal("untracked file should stay by default")
	}
	stashes, err := repo.Stashes(ctx)
	if err != nil || len(stashes) != 1 {
		t.Fatalf("Stashes = %+v, %v", stashes, err)
	}
	s := stashes[0]
	if s.Ref != "stash@{0}" || s.Branch != "main" || s.Message != "work in progress" {
		t.Fatalf("stash = %+v", s)
	}
	files, err := repo.StashFiles(ctx, s)
	if err != nil || len(files) != 1 || files[0].Path != "a.txt" {
		t.Fatalf("StashFiles = %+v, %v", files, err)
	}

	// Apply keeps the entry; pop removes it.
	if err := repo.StashApply(ctx, s.Ref, false, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "two\n" {
		t.Fatalf("a.txt after apply = %q", got)
	}
	if stashes, _ = repo.Stashes(ctx); len(stashes) != 1 {
		t.Fatalf("apply dropped the stash: %+v", stashes)
	}
	runGit(t, dir, "checkout", "--", "a.txt")
	if err := repo.StashApply(ctx, "stash@{0}", true, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "two\n" {
		t.Fatalf("a.txt after pop = %q", got)
	}
	if stashes, _ = repo.Stashes(ctx); len(stashes) != 0 {
		t.Fatalf("pop kept the stash: %+v", stashes)
	}
}

func TestStashIncludeUntrackedAndKeepIndex(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()

	write(t, dir, "a.txt", "staged\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "b.txt", "unstaged\n")
	write(t, dir, "new.txt", "untracked\n")

	// Keep index: staged stays staged and in the tree, unstaged goes.
	if err := repo.StashPush(ctx, "keep", false, true); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "staged\n" {
		t.Fatalf("kept index a.txt = %q", got)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || !c.Staged() {
		t.Fatalf("a.txt status = %+v, want staged", c)
	}
	if got := readFile(t, dir, "b.txt"); got != "bee\n" {
		t.Fatalf("b.txt after keep-index stash = %q, want restored", got)
	}
	// Reinstate index brings b.txt back unstaged.
	if err := repo.StashApply(ctx, "stash@{0}", true, true); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "b.txt"); got != "unstaged\n" {
		t.Fatalf("b.txt after reinstate = %q", got)
	}
	runGit(t, dir, "checkout", "--", ".")
	runGit(t, dir, "reset", "--hard", "-q")

	// Include untracked: new.txt goes into the stash and returns.
	if err := repo.StashPush(ctx, "with untracked", true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("untracked file should be stashed away")
	}
	stashes, _ := repo.Stashes(ctx)
	files, err := repo.StashFiles(ctx, stashes[0])
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		if f.Path == "new.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("StashFiles missing untracked file: %+v", files)
	}
	if err := repo.StashApply(ctx, "stash@{0}", true, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "new.txt"); got != "untracked\n" {
		t.Fatalf("new.txt after pop = %q", got)
	}
}

func TestStashGuards(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()

	// Clean tree.
	if err := repo.StashPush(ctx, "", false, false); !errors.Is(err, ErrNothingToStash) {
		t.Fatalf("clean stash err = %v", err)
	}
	// Only untracked, not included.
	write(t, dir, "new.txt", "x\n")
	err := repo.StashPush(ctx, "", false, false)
	if !errors.Is(err, ErrNothingToStash) || !strings.Contains(err.Error(), "untracked") {
		t.Fatalf("untracked-only stash err = %v", err)
	}
	if stashes, _ := repo.Stashes(ctx); len(stashes) != 0 {
		t.Fatalf("guards created stashes: %+v", stashes)
	}
	// Everything staged + keep index: a stash is still recorded
	// (index included) and the staged change stays put — git's and
	// IntelliJ's semantics, not "nothing to stash".
	write(t, dir, "a.txt", "two\n")
	runGit(t, dir, "add", "a.txt")
	if err := repo.StashPush(ctx, "staged only", false, true); err != nil {
		t.Fatal(err)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || !c.Staged() {
		t.Fatalf("a.txt after keep-index = %+v, want still staged", c)
	}
	if err := repo.StashClear(ctx); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "reset", "--hard", "-q")
	os.Remove(filepath.Join(dir, "new.txt"))
	// Bad refs never reach git as flags or revisions.
	for _, ref := range []string{"-f", "HEAD", "stash@{x}", "stash@{0}..HEAD"} {
		if err := repo.StashApply(ctx, ref, true, false); err == nil {
			t.Errorf("StashApply(%q) should refuse", ref)
		}
		if err := repo.StashDrop(ctx, ref); err == nil {
			t.Errorf("StashDrop(%q) should refuse", ref)
		}
	}
	// Unborn HEAD.
	empty := initRepo(t)
	emptyRepo := openRepo(t, empty)
	write(t, empty, "a.txt", "x\n")
	if err := emptyRepo.StashPush(ctx, "", true, false); err == nil ||
		!strings.Contains(err.Error(), "no commits") {
		t.Fatalf("unborn stash err = %v", err)
	}
}

func TestStashDuringMergeRefused(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()
	runGit(t, dir, "switch", "-qc", "side")
	write(t, dir, "a.txt", "side\n")
	commitAll(t, dir, "side")
	runGit(t, dir, "switch", "-q", "main")
	write(t, dir, "a.txt", "main\n")
	commitAll(t, dir, "main work")
	if err := repo.MergeBranch(ctx, "side"); err == nil {
		t.Fatal("merge should conflict")
	}
	if err := repo.StashPush(ctx, "", false, false); err == nil ||
		!strings.Contains(err.Error(), "merge is in progress") {
		t.Fatalf("stash during merge err = %v", err)
	}
	if err := repo.StashApply(ctx, "stash@{0}", false, false); err == nil ||
		!strings.Contains(err.Error(), "merge is in progress") {
		t.Fatalf("unstash during merge err = %v", err)
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestStashPopConflictKeepsStash(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "stashed\n")
	if err := repo.StashPush(ctx, "conflicty", false, false); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "committed meanwhile\n")
	commitAll(t, dir, "move on")

	err := repo.StashApply(ctx, "stash@{0}", true, false)
	if err == nil {
		t.Fatal("pop should conflict")
	}
	stashes, _ := repo.Stashes(ctx)
	if len(stashes) != 1 {
		t.Fatalf("conflicting pop lost the stash: %+v", stashes)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || !c.Conflicted() {
		t.Fatalf("a.txt = %+v, want conflicted and visible", c)
	}
}

func TestStashApplyDirtyRefusalKeepsStash(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "stashed\n")
	if err := repo.StashPush(ctx, "dirty target", false, false); err != nil {
		t.Fatal(err)
	}
	// Local edit to the same file: git refuses to overwrite it.
	write(t, dir, "a.txt", "local edit\n")
	if err := repo.StashApply(ctx, "stash@{0}", false, false); err == nil {
		t.Fatal("apply over local edit should be refused by git")
	}
	if got := readFile(t, dir, "a.txt"); got != "local edit\n" {
		t.Fatalf("local edit overwritten: %q", got)
	}
	if stashes, _ := repo.Stashes(ctx); len(stashes) != 1 {
		t.Fatalf("refused apply lost the stash: %+v", stashes)
	}
}

func TestStashDropClearAndBranch(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()
	for _, msg := range []string{"one", "two", "three"} {
		write(t, dir, "a.txt", "v-"+msg+"\n")
		if err := repo.StashPush(ctx, msg, false, false); err != nil {
			t.Fatal(err)
		}
	}
	// Drop the middle one ("two" is stash@{1}).
	if err := repo.StashDrop(ctx, "stash@{1}"); err != nil {
		t.Fatal(err)
	}
	stashes, _ := repo.Stashes(ctx)
	if len(stashes) != 2 || stashes[0].Message != "three" || stashes[1].Message != "one" {
		t.Fatalf("after drop: %+v", stashes)
	}
	// Branch from "one": checks out at its base, applies, drops it.
	if err := repo.StashBranch(ctx, "from-stash", "stash@{1}"); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "from-stash" {
		t.Fatalf("branch after StashBranch = %q", repo.Branch)
	}
	if got := readFile(t, dir, "a.txt"); got != "v-one\n" {
		t.Fatalf("a.txt on stash branch = %q", got)
	}
	if stashes, _ = repo.Stashes(ctx); len(stashes) != 1 {
		t.Fatalf("branch should drop its stash: %+v", stashes)
	}
	runGit(t, dir, "checkout", "--", ".")
	runGit(t, dir, "switch", "-q", "main")
	// Clear removes the rest.
	if err := repo.StashClear(ctx); err != nil {
		t.Fatal(err)
	}
	if stashes, _ = repo.Stashes(ctx); len(stashes) != 0 {
		t.Fatalf("after clear: %+v", stashes)
	}
	// Taken/invalid branch names refuse without touching the tree.
	write(t, dir, "a.txt", "again\n")
	if err := repo.StashPush(ctx, "again", false, false); err != nil {
		t.Fatal(err)
	}
	if err := repo.StashBranch(ctx, "main", "stash@{0}"); err == nil {
		t.Fatal("branch from stash with taken name should refuse")
	}
	if err := repo.StashBranch(ctx, "-evil", "stash@{0}"); err == nil {
		t.Fatal("flag-like branch name should refuse")
	}
	if stashes, _ = repo.Stashes(ctx); len(stashes) != 1 {
		t.Fatalf("refused branch lost the stash: %+v", stashes)
	}
}

func TestParseStashes(t *testing.T) {
	out := []byte("stash@{0}\x00abc123\x00WIP on feature/x: 1a2b3c4 do thing\x00" +
		"alice\x00alice@example.com\x002026-12-12T10:00:00+08:00\x00p1 p2\x1e\n" +
		"stash@{1}\x00def456\x00On main: my message: with colon\x00" +
		"bob\x00bob@example.com\x002026-12-11T10:00:00+08:00\x00p1 p2 p3\x1e\n")
	stashes, err := ParseStashes(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(stashes) != 2 || stashes[0].Branch != "feature/x" ||
		stashes[1].Message != "my message: with colon" || len(stashes[1].Parents) != 3 {
		t.Fatalf("parsed = %+v", stashes)
	}
	if stashes[0].Author != "alice" || stashes[0].AuthorEmail != "alice@example.com" ||
		stashes[0].Commit().AuthorEmail != "alice@example.com" ||
		stashes[1].AuthorEmail != "bob@example.com" {
		t.Fatalf("author/email parsed wrong: %+v", stashes)
	}
	if _, err := ParseStashes([]byte("garbage\x1e")); err == nil {
		t.Fatal("malformed record should error")
	}
}
