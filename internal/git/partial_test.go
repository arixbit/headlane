package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// numberedFile is n lines "line 1".."line n", each newline-ended.
func numberedFile(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func replaceLine(content string, line int, text string) string {
	lines := strings.Split(content, "\n")
	lines[line-1] = text
	return strings.Join(lines, "\n")
}

func indexContent(t *testing.T, dir, name string) string {
	t.Helper()
	out, err := ExecRunner{}.Run(context.Background(), dir, "show", ":"+name)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestWorkingDiffLabelsAndHunks(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(20))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	content := replaceLine(numberedFile(20), 2, "changed 2")
	content = replaceLine(content, 18, "changed 18")
	write(t, dir, "a.txt", content)
	c, _ := statusOf(t, repo, "a.txt")

	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if wd.OldLabel != "Index" || wd.NewLabel != "Working Tree" {
		t.Errorf("labels = %q -> %q, want Index -> Working Tree", wd.OldLabel, wd.NewLabel)
	}
	if len(wd.Hunks) != 2 || wd.WholeOnly != "" {
		t.Fatalf("hunks = %d wholeOnly = %q, want 2 hunks, partial allowed",
			len(wd.Hunks), wd.WholeOnly)
	}
	if !strings.Contains(wd.NewText, "changed 2") || strings.Contains(wd.OldText, "changed") {
		t.Errorf("sides wrong: old %q new %q", wd.OldText, wd.NewText)
	}

	// Stage the whole file, edit again: both diffs exist and are
	// labelled differently.
	if err := repo.Stage(ctx, c); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.txt", replaceLine(content, 10, "changed 10"))
	c, _ = statusOf(t, repo, "a.txt")
	if !c.PartiallyStaged() {
		t.Fatalf("a.txt = %+v, want partially staged", c)
	}
	staged, err := repo.WorkingDiff(ctx, c, WorkingStaged)
	if err != nil {
		t.Fatal(err)
	}
	if staged.OldLabel != "HEAD" || staged.NewLabel != "Index" || len(staged.Hunks) != 2 {
		t.Errorf("staged diff = %q->%q %d hunks, want HEAD->Index 2 hunks",
			staged.OldLabel, staged.NewLabel, len(staged.Hunks))
	}
	unstaged, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if len(unstaged.Hunks) != 1 || !strings.Contains(unstaged.NewText, "changed 10") ||
		strings.Contains(unstaged.OldText, "changed 10") {
		t.Errorf("unstaged diff wrong: %d hunks", len(unstaged.Hunks))
	}
}

func TestStageUnstageHunkAndPartialCommit(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(20))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	content := replaceLine(numberedFile(20), 2, "changed 2")
	content = replaceLine(content, 18, "changed 18")
	write(t, dir, "a.txt", content)
	c, _ := statusOf(t, repo, "a.txt")
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	// Stage only the first hunk.
	if err := repo.StageHunk(ctx, c, 0, wd.Hunks[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	if got := indexContent(t, dir, "a.txt"); !strings.Contains(got, "changed 2") ||
		strings.Contains(got, "changed 18") {
		t.Fatalf("index after stage hunk = %q", got)
	}
	c, _ = statusOf(t, repo, "a.txt")
	if !c.PartiallyStaged() {
		t.Fatalf("a.txt = %+v, want partially staged (MM)", c)
	}

	// Unstage that hunk from the staged side: index back to HEAD.
	staged, err := repo.WorkingDiff(ctx, c, WorkingStaged)
	if err != nil {
		t.Fatal(err)
	}
	if len(staged.Hunks) != 1 {
		t.Fatalf("staged hunks = %d, want 1", len(staged.Hunks))
	}
	if err := repo.UnstageHunk(ctx, c, 0, staged.Hunks[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	if got := indexContent(t, dir, "a.txt"); strings.Contains(got, "changed") {
		t.Fatalf("index after unstage hunk = %q, want HEAD content", got)
	}
	if c, _ = statusOf(t, repo, "a.txt"); c.Staged() {
		t.Fatalf("a.txt = %+v, want nothing staged", c)
	}

	// Stage the second hunk only and commit: the commit takes the
	// staged snapshot, the first change stays in the worktree.
	wd, err = repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.StageHunk(ctx, c, 1, wd.Hunks[1].Fingerprint); err != nil {
		t.Fatal(err)
	}
	hash, err := repo.Commit(ctx, "only line 18")
	if err != nil {
		t.Fatal(err)
	}
	committed, ok, err := repo.FileAt(ctx, hash, "a.txt")
	if err != nil || !ok {
		t.Fatal(err)
	}
	if strings.Contains(committed, "changed 2") || !strings.Contains(committed, "changed 18") {
		t.Fatalf("committed = %q, want only line 18 changed", committed)
	}
	if c, _ = statusOf(t, repo, "a.txt"); c.Staged() || c.Worktree != 'M' {
		t.Fatalf("a.txt after partial commit = %+v, want unstaged remainder", c)
	}
	if got := readFile(t, dir, "a.txt"); !strings.Contains(got, "changed 2") {
		t.Fatalf("worktree lost the unstaged change: %q", got)
	}
}

// Adjacent hunks: staging the later hunk first shifts line numbers;
// staging the earlier one afterwards (from a reloaded diff) must
// still land exactly.
func TestStageAdjacentHunksOutOfOrder(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(30))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// Insert 3 lines after line 5 and change line 20: two hunks,
	// the first shifting everything below it once staged.
	content := strings.Replace(numberedFile(30), "line 5\n",
		"line 5\ninserted a\ninserted b\ninserted c\n", 1)
	content = replaceLine(content, 23, "changed 20")
	write(t, dir, "a.txt", content)
	c, _ := statusOf(t, repo, "a.txt")
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if len(wd.Hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(wd.Hunks))
	}
	// Later hunk first.
	if err := repo.StageHunk(ctx, c, 1, wd.Hunks[1].Fingerprint); err != nil {
		t.Fatal(err)
	}
	// The stale first-hunk fingerprint is still valid (its text did
	// not change), but reload like the UI does and stage from that.
	c, _ = statusOf(t, repo, "a.txt")
	wd, err = repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if len(wd.Hunks) != 1 {
		t.Fatalf("remaining hunks = %d, want 1", len(wd.Hunks))
	}
	if err := repo.StageHunk(ctx, c, 0, wd.Hunks[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	if got := indexContent(t, dir, "a.txt"); got != content {
		t.Fatalf("index = %q, want full worktree content %q", got, content)
	}
	if _, ok := statusOf(t, repo, "a.txt"); ok {
		if c, _ = statusOf(t, repo, "a.txt"); c.Worktree != ' ' {
			t.Fatalf("a.txt = %+v, want fully staged", c)
		}
	}
}

func TestDiscardHunkKeepsStagedPart(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(20))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	content := replaceLine(numberedFile(20), 2, "changed 2")
	content = replaceLine(content, 18, "changed 18")
	write(t, dir, "a.txt", content)
	c, _ := statusOf(t, repo, "a.txt")
	wd, _ := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err := repo.StageHunk(ctx, c, 0, wd.Hunks[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	c, _ = statusOf(t, repo, "a.txt")
	wd, _ = repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if len(wd.Hunks) != 1 {
		t.Fatalf("unstaged hunks = %d, want 1", len(wd.Hunks))
	}
	if err := repo.DiscardHunk(ctx, c, 0, wd.Hunks[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, dir, "a.txt")
	if !strings.Contains(got, "changed 2") || strings.Contains(got, "changed 18") {
		t.Fatalf("worktree after discard hunk = %q", got)
	}
	if idx := indexContent(t, dir, "a.txt"); !strings.Contains(idx, "changed 2") {
		t.Fatalf("index lost staged hunk: %q", idx)
	}
	if c, _ = statusOf(t, repo, "a.txt"); c.Worktree != ' ' || !c.Staged() {
		t.Fatalf("a.txt = %+v, want staged only", c)
	}
}

func TestStageLinesAddedAndDeleted(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(10))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// Add two lines after line 3 (new lines 4,5 zero-based 3,4) and
	// delete line 8 (old zero-based 7).
	content := strings.Replace(numberedFile(10), "line 3\n",
		"line 3\nadded a\nadded b\n", 1)
	content = strings.Replace(content, "line 8\n", "", 1)
	write(t, dir, "a.txt", content)
	c, _ := statusOf(t, repo, "a.txt")
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	// Stage only "added a" (new side, zero-based line 3).
	if err := repo.StageLines(ctx, c, LineNew, 3, 3, wd.Fingerprint); err != nil {
		t.Fatal(err)
	}
	idx := indexContent(t, dir, "a.txt")
	if !strings.Contains(idx, "added a") || strings.Contains(idx, "added b") ||
		!strings.Contains(idx, "line 8") {
		t.Fatalf("index after stage one added line = %q", idx)
	}
	// Stage the deletion of line 8 (old side of the fresh diff:
	// index now has added a, so line 8 is old zero-based 8).
	c, _ = statusOf(t, repo, "a.txt")
	wd, err = repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.StageLines(ctx, c, LineOld, 8, 8, wd.Fingerprint); err != nil {
		t.Fatal(err)
	}
	idx = indexContent(t, dir, "a.txt")
	if strings.Contains(idx, "line 8") || strings.Contains(idx, "added b") {
		t.Fatalf("index after stage deletion = %q", idx)
	}
	// Unstage "added a" from the staged side (new zero-based 3).
	c, _ = statusOf(t, repo, "a.txt")
	staged, err := repo.WorkingDiff(ctx, c, WorkingStaged)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UnstageLines(ctx, c, LineNew, 3, 3, staged.Fingerprint); err != nil {
		t.Fatal(err)
	}
	idx = indexContent(t, dir, "a.txt")
	if strings.Contains(idx, "added a") || strings.Contains(idx, "line 8") {
		t.Fatalf("index after unstage line = %q, want only deletion staged", idx)
	}
	// Selecting only context lines is an honest error, not a no-op.
	c, _ = statusOf(t, repo, "a.txt")
	wd, _ = repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err := repo.StageLines(ctx, c, LineNew, 0, 0, wd.Fingerprint); err == nil {
		t.Fatal("staging a context line should error")
	}
}

func TestHunkCRLFAndNoNewline(t *testing.T) {
	dir := initRepo(t)
	runGit(t, dir, "config", "core.autocrlf", "false")
	write(t, dir, "crlf.txt", "one\r\ntwo\r\nthree\r\nfour\r\nfive\r\nsix\r\nseven\r\n")
	write(t, dir, "nonl.txt", numberedFile(10))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	write(t, dir, "crlf.txt", "one\r\nTWO\r\nthree\r\nfour\r\nfive\r\nsix\r\nseven\r\n")
	// Last line loses its newline and changes text.
	write(t, dir, "nonl.txt", strings.TrimSuffix(
		replaceLine(numberedFile(10), 10, "last changed"), "\n"))

	c, _ := statusOf(t, repo, "crlf.txt")
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if len(wd.Hunks) != 1 {
		t.Fatalf("crlf hunks = %d, want 1", len(wd.Hunks))
	}
	if err := repo.StageHunk(ctx, c, 0, wd.Hunks[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	if got := indexContent(t, dir, "crlf.txt"); got !=
		"one\r\nTWO\r\nthree\r\nfour\r\nfive\r\nsix\r\nseven\r\n" {
		t.Fatalf("staged CRLF content = %q, want byte-exact CRLF", got)
	}

	c, _ = statusOf(t, repo, "nonl.txt")
	wd, err = repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if len(wd.Hunks) != 1 {
		t.Fatalf("nonl hunks = %d, want 1", len(wd.Hunks))
	}
	// Line-level refuses the no-newline hunk; hunk-level works.
	if err := repo.StageLines(ctx, c, LineNew, 9, 9, wd.Fingerprint); err == nil ||
		!strings.Contains(err.Error(), "trailing newline") {
		t.Fatalf("line stage on no-newline hunk err = %v", err)
	}
	if err := repo.StageHunk(ctx, c, 0, wd.Hunks[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSuffix(replaceLine(numberedFile(10), 10, "last changed"), "\n")
	if got := indexContent(t, dir, "nonl.txt"); got != want {
		t.Fatalf("staged no-newline content = %q, want %q", got, want)
	}
}

func TestHunkStaleFingerprintRefused(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(20))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	write(t, dir, "a.txt", replaceLine(numberedFile(20), 2, "changed 2"))
	c, _ := statusOf(t, repo, "a.txt")
	wd, _ := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	// External edit to the same hunk before staging.
	write(t, dir, "a.txt", replaceLine(numberedFile(20), 2, "changed differently"))
	if err := repo.StageHunk(ctx, c, 0, wd.Hunks[0].Fingerprint); !errors.Is(err, ErrDiffChanged) {
		t.Fatalf("stale hunk err = %v, want ErrDiffChanged", err)
	}
	if err := repo.StageLines(ctx, c, LineNew, 1, 1, wd.Fingerprint); !errors.Is(err, ErrDiffChanged) {
		t.Fatalf("stale lines err = %v, want ErrDiffChanged", err)
	}
	if got := indexContent(t, dir, "a.txt"); strings.Contains(got, "changed") {
		t.Fatalf("index changed despite refusal: %q", got)
	}
}

func TestWorkingDiffWholeOnlyShapes(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "gone.txt", "bye\n")
	write(t, dir, "bin.dat", "a\x00b\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	write(t, dir, "new.txt", "brand new\n")
	write(t, dir, "untracked.txt", "loose\n")
	runGit(t, dir, "add", "new.txt")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "bin.dat", "c\x00d\n")
	if err := os.Chmod(filepath.Join(dir, "a.txt"), 0o755); err != nil {
		t.Fatal(err)
	}

	check := func(path string, kind WorkingKind, want string) {
		t.Helper()
		c, ok := statusOf(t, repo, path)
		if !ok {
			t.Fatalf("%s not in status", path)
		}
		wd, err := repo.WorkingDiff(ctx, c, kind)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(wd.WholeOnly, want) {
			t.Errorf("%s wholeOnly = %q, want containing %q", path, wd.WholeOnly, want)
		}
		if err := repo.StageHunk(ctx, c, 0, "whatever"); err == nil {
			t.Errorf("%s: StageHunk should refuse (%s)", path, want)
		}
	}
	check("new.txt", WorkingStaged, "new file")
	check("untracked.txt", WorkingUnstaged, "untracked")
	check("gone.txt", WorkingUnstaged, "deleted file")
	check("bin.dat", WorkingUnstaged, "binary")
	// Mode change may not register on filesystems without exec bit
	// semantics in status; only check when git sees it.
	if c, ok := statusOf(t, repo, "a.txt"); ok && c.Worktree == 'M' {
		check("a.txt", WorkingUnstaged, "mode")
	}
	// Untracked diff still shows the content.
	c, _ := statusOf(t, repo, "untracked.txt")
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if wd.NewText != "loose\n" || wd.OldText != "" {
		t.Errorf("untracked sides = %q / %q", wd.OldText, wd.NewText)
	}
}

func TestWorkingDiffTooLarge(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "big.txt", "small\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	write(t, dir, "big.txt", strings.Repeat("x", maxDiffBytes+1))
	c, _ := statusOf(t, repo, "big.txt")
	wd, err := repo.WorkingDiff(context.Background(), c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if !wd.TooLarge || len(wd.Hunks) != 0 || wd.NewText != "" {
		t.Fatalf("big diff = tooLarge %v hunks %d new %d bytes", wd.TooLarge, len(wd.Hunks), len(wd.NewText))
	}
}

func TestRollbackTrackedStagedUntracked(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "gone.txt", "bye\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// a.txt staged then edited again; gone.txt deleted unstaged;
	// new.txt staged-new; loose.txt untracked.
	write(t, dir, "a.txt", "two\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "a.txt", "three\n")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "new.txt", "new\n")
	runGit(t, dir, "add", "new.txt")
	write(t, dir, "loose.txt", "loose\n")

	changes, err := repo.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Without the explicit untracked choice it stays.
	result, err := repo.Rollback(ctx, changes, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "one\n" {
		t.Errorf("a.txt = %q, want HEAD content", got)
	}
	if got := readFile(t, dir, "gone.txt"); got != "bye\n" {
		t.Errorf("gone.txt = %q, want restored", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("staged-new new.txt should be deleted, stat err = %v", err)
	}
	if got := readFile(t, dir, "loose.txt"); got != "loose\n" {
		t.Errorf("loose.txt = %q, want kept", got)
	}
	if len(result.LeftUntracked) != 1 || result.LeftUntracked[0] != "loose.txt" {
		t.Errorf("LeftUntracked = %v", result.LeftUntracked)
	}
	changes, _ = repo.Status(ctx)
	if len(changes) != 1 || !changes[0].Untracked() {
		t.Fatalf("status after rollback = %+v, want only untracked loose.txt", changes)
	}

	// With the choice, the untracked file is deleted.
	result, err = repo.Rollback(ctx, changes, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "loose.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("loose.txt should be deleted, stat err = %v", err)
	}
	if len(result.Deleted) != 1 {
		t.Errorf("Deleted = %v", result.Deleted)
	}
}

func TestRollbackRenameAndEmptyRepo(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "old.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "mv", "old.txt", "new.txt")
	write(t, dir, "new.txt", "edited\n")
	repo := openRepo(t, dir)
	ctx := context.Background()
	c, _ := statusOf(t, repo, "new.txt")
	if _, err := repo.Rollback(ctx, []Change{c}, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "old.txt"); got != "one\n" {
		t.Errorf("old.txt = %q, want restored original", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("rename target should be deleted, stat err = %v", err)
	}
	if changes, _ := repo.Status(ctx); len(changes) != 0 {
		t.Errorf("status = %+v, want clean", changes)
	}

	// No HEAD yet: staged-new rollback removes index entry + file.
	dir2 := initRepo(t)
	write(t, dir2, "a.txt", "hi\n")
	runGit(t, dir2, "add", "a.txt")
	repo2 := openRepo(t, dir2)
	c, _ = statusOf(t, repo2, "a.txt")
	if _, err := repo2.Rollback(ctx, []Change{c}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir2, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a.txt should be deleted, stat err = %v", err)
	}
	if changes, _ := repo2.Status(ctx); len(changes) != 0 {
		t.Errorf("status = %+v, want clean", changes)
	}
}

func TestRollbackConflictedRefused(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "a.txt", "two's version\n")
	commitAll(t, two, "two edits a")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "a.txt", "one's version\n")
	commitAll(t, one, "one edits a")
	write(t, one, "b.txt", "dirty\n")
	commitAll(t, one, "b")
	write(t, one, "b.txt", "dirty again\n")
	repo := openRepo(t, one)
	if err := repo.Pull(ctx); err == nil {
		t.Fatal("pull should conflict")
	}
	changes, err := repo.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Even mixed with a rollbackable file, nothing is touched.
	if _, err := repo.Rollback(ctx, changes, true); err == nil ||
		!strings.Contains(err.Error(), "conflicted") {
		t.Fatalf("rollback conflicted err = %v", err)
	}
	if got := readFile(t, one, "b.txt"); got != "dirty again\n" {
		t.Errorf("b.txt = %q, want untouched by refused rollback", got)
	}
	c, _ := statusOf(t, repo, "a.txt")
	if !c.Conflicted() {
		t.Fatalf("a.txt = %+v, want still conflicted", c)
	}
	// Partial staging a conflicted file refuses too.
	if err := repo.StageHunk(ctx, c, 0, "x"); err == nil ||
		!strings.Contains(err.Error(), "conflicted") {
		t.Fatalf("stage hunk conflicted err = %v", err)
	}
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(wd.WholeOnly, "conflicted") {
		t.Errorf("conflicted diff wholeOnly = %q", wd.WholeOnly)
	}
}

func TestStageLinesAcrossHunksWithOffset(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(30))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	// Insert two lines after line 3 and two after line 25.
	content := strings.Replace(numberedFile(30), "line 3\n", "line 3\nadded a\nadded b\n", 1)
	content = strings.Replace(content, "line 25\n", "line 25\nadded c\nadded d\n", 1)
	write(t, dir, "a.txt", content)
	c, _ := statusOf(t, repo, "a.txt")
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if len(wd.Hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(wd.Hunks))
	}
	// Select "added a" (new line 4, zero-based 3) and "added c"
	// (new line 28, zero-based 27) in one range selection: the
	// range covers context between, which stages nothing extra.
	if err := repo.StageLines(ctx, c, LineNew, 3, 27, wd.Fingerprint); err != nil {
		t.Fatal(err)
	}
	idx := indexContent(t, dir, "a.txt")
	for _, want := range []string{"added a", "added b", "added c"} {
		if !strings.Contains(idx, want) {
			t.Errorf("index missing %q:\n%s", want, idx)
		}
	}
	if strings.Contains(idx, "added d") {
		t.Errorf("index should not contain unselected added d:\n%s", idx)
	}
	// Selecting only the first insertion of each hunk in two
	// operations also lands (offset recomputed per reload).
	dir2 := initRepo(t)
	write(t, dir2, "a.txt", numberedFile(30))
	commitAll(t, dir2, "first")
	repo2 := openRepo(t, dir2)
	write(t, dir2, "a.txt", content)
	c, _ = statusOf(t, repo2, "a.txt")
	wd, _ = repo2.WorkingDiff(ctx, c, WorkingUnstaged)
	if err := repo2.StageLines(ctx, c, LineNew, 27, 27, wd.Fingerprint); err != nil {
		t.Fatal(err)
	}
	idx = indexContent(t, dir2, "a.txt")
	if !strings.Contains(idx, "added c") || strings.Contains(idx, "added a") ||
		strings.Contains(idx, "added d") {
		t.Fatalf("index after staging only added c = %q", idx)
	}
}

func TestRollbackDuplicatePathRefused(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "rm", "--cached", "a.txt")
	repo := openRepo(t, dir)
	changes, err := repo.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 {
		t.Fatalf("status = %+v, want staged deletion + untracked recreation", changes)
	}
	if _, err := repo.Rollback(context.Background(), changes, true); err == nil ||
		!strings.Contains(err.Error(), "appears twice") {
		t.Fatalf("duplicate rollback err = %v", err)
	}
	if got := readFile(t, dir, "a.txt"); got != "one\n" {
		t.Errorf("a.txt = %q, want untouched", got)
	}
}
