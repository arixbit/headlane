package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// lastGapsGitEnv is runGit with extra environment, for pinning an
// author date the extract test then checks was preserved.
func lastGapsGitEnv(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	cmd.Env = append(cmd.Env, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func TestThreePaneCompareStagedUnstagedAndMissing(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "gone.txt", "bye\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	// Staged two, working three: all three panes differ.
	write(t, dir, "a.txt", "two\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "a.txt", "three\n")
	pane, err := repo.ThreePaneCompare(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if pane.Head != "one\n" || pane.Staged != "two\n" || pane.Working != "three\n" ||
		!pane.HeadExists || !pane.StagedExists || !pane.WorkingExists || pane.Binary {
		t.Fatalf("pane = %+v", pane)
	}

	// Staged new file: no HEAD side. Untracked: working only.
	write(t, dir, "new.txt", "new\n")
	runGit(t, dir, "add", "new.txt")
	pane, err = repo.ThreePaneCompare(ctx, "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if pane.HeadExists || !pane.StagedExists || !pane.WorkingExists ||
		pane.Staged != "new\n" {
		t.Fatalf("new.txt pane = %+v", pane)
	}
	write(t, dir, "untracked.txt", "u\n")
	pane, err = repo.ThreePaneCompare(ctx, "untracked.txt")
	if err != nil {
		t.Fatal(err)
	}
	if pane.HeadExists || pane.StagedExists || !pane.WorkingExists {
		t.Fatalf("untracked pane = %+v", pane)
	}

	// Deleted in the working tree: HEAD and index still hold it.
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	pane, err = repo.ThreePaneCompare(ctx, "gone.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !pane.HeadExists || !pane.StagedExists || pane.WorkingExists ||
		pane.Head != "bye\n" {
		t.Fatalf("gone pane = %+v", pane)
	}

	// Nowhere at all: every side missing, no error.
	pane, err = repo.ThreePaneCompare(ctx, "never.txt")
	if err != nil {
		t.Fatal(err)
	}
	if pane.HeadExists || pane.StagedExists || pane.WorkingExists {
		t.Fatalf("never pane = %+v", pane)
	}
	if _, err := repo.ThreePaneCompare(ctx, "../escape.txt"); err == nil {
		t.Fatal("escaping path should error")
	}

	// A directory in HEAD/index replaced by a working-tree file
	// has no text side to pane.
	write(t, dir, "sub/inner.txt", "inner\n")
	runGit(t, dir, "add", "sub/inner.txt")
	runGit(t, dir, "commit", "-m", "add sub")
	if err := os.RemoveAll(filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "sub", "now a file\n")
	if _, err := repo.ThreePaneCompare(ctx, "sub"); err == nil ||
		!strings.Contains(err.Error(), "directory") {
		t.Fatalf("directory pane err = %v", err)
	}
}

func TestThreePaneCompareBinaryAndTooLarge(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "text\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	// Binary working copy beside a text HEAD: Binary set, only
	// the binary side emptied.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"),
		[]byte{'b', 0, 'n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	pane, err := repo.ThreePaneCompare(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !pane.Binary || pane.Working != "" || !pane.WorkingExists ||
		pane.Head != "text\n" || pane.Staged != "text\n" {
		t.Fatalf("binary pane = %+v", pane)
	}

	// Over 4 MiB on any side refuses with the reason.
	big := make([]byte, maxDiffBytes+1)
	for i := range big {
		big[i] = 'x'
	}
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ThreePaneCompare(ctx, "big.txt"); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("big pane err = %v, want ErrFileTooLarge", err)
	}
}

func TestFolderCompareStatusesAndCopy(t *testing.T) {
	left, right := t.TempDir(), t.TempDir()
	write(t, left, "same.txt", "same\n")
	write(t, right, "same.txt", "same\n")
	// Same size, different bytes: only the hash can tell.
	write(t, left, "diff.txt", "aaaa\n")
	write(t, right, "diff.txt", "bbbb\n")
	write(t, left, "only-left.txt", "left\n")
	write(t, right, "only-right.txt", "right\n")
	write(t, left, "sub/nested.txt", "nested\n")
	write(t, right, "sub/nested.txt", "nested\n")
	write(t, left, ".git/config", "ignored\n")
	write(t, left, "sub/.git/config", "ignored too\n")
	if err := os.Symlink("same.txt", filepath.Join(left, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("diff.txt", filepath.Join(right, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("same.txt", filepath.Join(left, "samelink.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("same.txt", filepath.Join(right, "samelink.txt")); err != nil {
		t.Fatal(err)
	}

	entries, err := CompareFolders(left, right)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]FolderEntry{}
	var order []string
	for _, e := range entries {
		got[e.Rel] = e
		order = append(order, e.Rel)
	}
	want := map[string]string{
		"same.txt":       "same",
		"diff.txt":       "different",
		"only-left.txt":  "only-left",
		"only-right.txt": "only-right",
		"sub/nested.txt": "same",
		"link.txt":       "different", // link targets differ
		"samelink.txt":   "same",
	}
	if len(entries) != len(want) {
		t.Fatalf("entries = %+v, want %d (.git skipped)", entries, len(want))
	}
	for rel, status := range want {
		if got[rel].Status != status {
			t.Fatalf("%s = %+v, want status %s", rel, got[rel], status)
		}
	}
	for i := 1; i < len(order); i++ {
		if order[i-1] >= order[i] {
			t.Fatalf("entries not sorted by Rel: %v", order)
		}
	}
	if got["only-left.txt"].LeftSize != 5 || got["only-left.txt"].RightSize != 0 {
		t.Fatalf("only-left sizes = %+v", got["only-left.txt"])
	}

	// Copy creates parents and preserves permissions.
	write(t, left, "deep/dir/tool.sh", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(left, "deep/dir/tool.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CopyFolderFile(left, right, "deep/dir/tool.sh", false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(right, "deep/dir/tool.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("copied perm = %v, want 0755", info.Mode().Perm())
	}

	// Overwrite off refuses; on replaces.
	if err := CopyFolderFile(left, right, "diff.txt", false); err == nil {
		t.Fatal("copy over existing with overwrite off should error")
	}
	if err := CopyFolderFile(left, right, "diff.txt", true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(right, "diff.txt"))
	if err != nil || string(data) != "aaaa\n" {
		t.Fatalf("diff.txt after copy = %q, %v", data, err)
	}

	// A symlink copies as a symlink with the same target.
	if err := CopyFolderFile(left, right, "link.txt", true); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(right, "link.txt"))
	if err != nil || target != "same.txt" {
		t.Fatalf("copied link target = %q, %v", target, err)
	}

	// Escapes and unclean paths refuse before touching anything.
	for _, rel := range []string{"../escape.txt", "a/../b.txt", "/abs.txt",
		"", ".", "a//b.txt", `..\escape.txt`} {
		if err := CopyFolderFile(left, right, rel, true); err == nil {
			t.Fatalf("copy rel %q should error", rel)
		}
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(right), "escape.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("escape file exists: %v", err)
	}
}

func TestExtractFromHeadSplitsCommit(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "a1\n")
	write(t, dir, "b.txt", "b1\n")
	commitAll(t, dir, "base")
	base := headHash(t, dir)

	write(t, dir, "a.txt", "a2\n")
	write(t, dir, "b.txt", "b2\n")
	write(t, dir, "d.txt", "d\n")
	runGit(t, dir, "add", "-A")
	lastGapsGitEnv(t, dir,
		[]string{"GIT_AUTHOR_DATE=2026-01-02T03:04:05+08:00"},
		"commit", "--author", "Bob <bob@example.com>",
		"-m", "second subject", "-m", "body line")
	repo := openRepo(t, dir)

	remaining, err := repo.ExtractFromHead(ctx, []string{"b.txt", "d.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if remaining == "" || remaining == base || headHash(t, dir) != remaining ||
		repo.Head != remaining {
		t.Fatalf("remaining = %q, HEAD = %q, base = %q", remaining, headHash(t, dir), base)
	}
	// The remaining commit keeps message, author and author
	// date; the committer is the repo user (alice).
	commits, err := repo.Log(ctx, 1)
	if err != nil || len(commits) != 1 {
		t.Fatalf("log = %+v, %v", commits, err)
	}
	if commits[0].Subject != "second subject" || commits[0].Body != "body line" ||
		commits[0].Author != "Bob" || commits[0].AuthorEmail != "bob@example.com" {
		t.Fatalf("remaining commit = %+v", commits[0])
	}
	if got := commits[0].Date.Format("2006-01-02T15:04:05-07:00"); got != "2026-01-02T03:04:05+08:00" {
		t.Fatalf("author date = %s, want preserved", got)
	}
	files, err := repo.CommitFiles(ctx, commits[0])
	if err != nil || len(files) != 1 || files[0].Path != "a.txt" {
		t.Fatalf("remaining files = %+v, %v, want only a.txt", files, err)
	}
	// Extracted work is unstaged in the tree, contents intact;
	// a.txt is clean at its new version.
	if c, _ := statusOf(t, repo, "b.txt"); c.Index != ' ' || c.Worktree != 'M' {
		t.Fatalf("b.txt = %+v, want unstaged modification", c)
	}
	if c, _ := statusOf(t, repo, "d.txt"); !c.Untracked() {
		t.Fatalf("d.txt = %+v, want untracked", c)
	}
	if _, ok := statusOf(t, repo, "a.txt"); ok {
		t.Fatal("a.txt should be clean after extract")
	}
	data, err := os.ReadFile(filepath.Join(dir, "b.txt"))
	if err != nil || string(data) != "b2\n" {
		t.Fatalf("b.txt content = %q, %v", data, err)
	}
}

func TestExtractFromHeadAllExtractedAndRename(t *testing.T) {
	ctx := context.Background()

	// Extracting everything leaves no remaining commit.
	dir := initRepo(t)
	write(t, dir, "a.txt", "a1\n")
	commitAll(t, dir, "base")
	base := headHash(t, dir)
	write(t, dir, "a.txt", "a2\n")
	commitAll(t, dir, "second")
	repo := openRepo(t, dir)
	remaining, err := repo.ExtractFromHead(ctx, []string{"a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if remaining != "" || headHash(t, dir) != base {
		t.Fatalf("remaining = %q, HEAD = %q, want \"\" at base %q",
			remaining, headHash(t, dir), base)
	}
	if c, _ := statusOf(t, repo, "a.txt"); c.Index != ' ' || c.Worktree != 'M' {
		t.Fatalf("a.txt = %+v, want unstaged modification", c)
	}

	// A rename extracts as a pair: the remaining commit must
	// not keep the deletion of the original.
	dir = initRepo(t)
	write(t, dir, "old.txt", "same content\n")
	write(t, dir, "a.txt", "a1\n")
	commitAll(t, dir, "base")
	runGit(t, dir, "mv", "old.txt", "new.txt")
	write(t, dir, "a.txt", "a2\n")
	commitAll(t, dir, "rename and edit")
	repo = openRepo(t, dir)
	remaining, err = repo.ExtractFromHead(ctx, []string{"new.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if remaining == "" {
		t.Fatal("remaining should hold the a.txt edit")
	}
	commits, err := repo.Log(ctx, 1)
	if err != nil || len(commits) != 1 {
		t.Fatalf("log = %+v, %v", commits, err)
	}
	files, err := repo.CommitFiles(ctx, commits[0])
	if err != nil || len(files) != 1 || files[0].Path != "a.txt" {
		t.Fatalf("remaining files = %+v, %v, want only a.txt", files, err)
	}
	if c, _ := statusOf(t, repo, "old.txt"); c.Index != ' ' || c.Worktree != 'D' {
		t.Fatalf("old.txt = %+v, want unstaged deletion", c)
	}
	if c, _ := statusOf(t, repo, "new.txt"); !c.Untracked() {
		t.Fatalf("new.txt = %+v, want untracked", c)
	}
}

func TestExtractFromHeadRefusals(t *testing.T) {
	ctx := context.Background()

	// Root commit: no parent to split against.
	dir := initRepo(t)
	write(t, dir, "a.txt", "a\n")
	commitAll(t, dir, "root")
	repo := openRepo(t, dir)
	if _, err := repo.ExtractFromHead(ctx, []string{"a.txt"}); err == nil ||
		!strings.Contains(err.Error(), "root commit") {
		t.Fatalf("root extract err = %v", err)
	}

	// Dirty tree, unknown path, empty and flag-shaped paths:
	// all refused before HEAD moves.
	write(t, dir, "b.txt", "b\n")
	commitAll(t, dir, "second")
	second := headHash(t, dir)
	repo = openRepo(t, dir)
	write(t, dir, "a.txt", "dirty\n")
	if _, err := repo.ExtractFromHead(ctx, []string{"b.txt"}); err == nil ||
		!strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("dirty extract err = %v, want it naming a.txt", err)
	}
	runGit(t, dir, "restore", "a.txt")
	write(t, dir, "untracked.txt", "u\n")
	if _, err := repo.ExtractFromHead(ctx, []string{"b.txt"}); err == nil ||
		!strings.Contains(err.Error(), "untracked.txt") {
		t.Fatalf("untracked extract err = %v, want it naming untracked.txt", err)
	}
	if err := os.Remove(filepath.Join(dir, "untracked.txt")); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{nil, {"nope.txt"}, {"-f"}, {"../x.txt"}} {
		if _, err := repo.ExtractFromHead(ctx, paths); err == nil {
			t.Fatalf("extract %v should error", paths)
		}
	}
	if headHash(t, dir) != second {
		t.Fatal("HEAD moved despite refused extracts")
	}

	// Merge HEAD refuses.
	runGit(t, dir, "checkout", "-b", "side", "HEAD~1")
	write(t, dir, "c.txt", "c\n")
	commitAll(t, dir, "side")
	runGit(t, dir, "checkout", "main")
	runGit(t, dir, "merge", "--no-edit", "side")
	repo = openRepo(t, dir)
	if _, err := repo.ExtractFromHead(ctx, []string{"c.txt"}); err == nil ||
		!strings.Contains(err.Error(), "merge commit") {
		t.Fatalf("merge extract err = %v", err)
	}
}

func TestStashVsWorkingDiffAndFiles(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "a1\n")
	write(t, dir, "b.txt", "b1\n")
	commitAll(t, dir, "base")
	repo := openRepo(t, dir)

	write(t, dir, "a.txt", "a stashed\n")
	if err := repo.StashPush(ctx, "work", false, false); err != nil {
		t.Fatal(err)
	}
	// The tree moves on: a.txt edited differently, b.txt too.
	write(t, dir, "a.txt", "a working\n")
	write(t, dir, "b.txt", "b2\n")

	diff, err := repo.StashDiffVsWorking(ctx, "stash@{0}")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a.txt", "b.txt", "-a stashed", "+a working", "+b2"} {
		if !strings.Contains(diff, want) {
			t.Fatalf("stash diff missing %q:\n%s", want, diff)
		}
	}
	files, err := repo.StashFilesVsWorking(ctx, "stash@{0}")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Path != "a.txt" || files[1].Path != "b.txt" {
		t.Fatalf("stash files = %+v, want a.txt and b.txt", files)
	}
	for _, ref := range []string{"HEAD", "-f", "stash@{x}", "stash@{0}..HEAD"} {
		if _, err := repo.StashDiffVsWorking(ctx, ref); err == nil {
			t.Fatalf("StashDiffVsWorking(%q) should error", ref)
		}
		if _, err := repo.StashFilesVsWorking(ctx, ref); err == nil {
			t.Fatalf("StashFilesVsWorking(%q) should error", ref)
		}
	}
}

func TestLocalHistorySnapshotDedupeListRestore(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "v1\n")
	commitAll(t, dir, "base")
	repo := openRepo(t, dir)

	first, err := repo.SnapshotLocalHistory(ctx, "a.txt", "first")
	if err != nil {
		t.Fatal(err)
	}
	if first.Path != "a.txt" || first.Label != "first" || first.Size != 3 || first.ID == "" {
		t.Fatalf("first = %+v", first)
	}
	// Identical content dedupes to the latest entry.
	again, err := repo.SnapshotLocalHistory(ctx, "a.txt", "again")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Fatalf("dedupe returned %s, want %s", again.ID, first.ID)
	}
	write(t, dir, "a.txt", "v2\n")
	second, err := repo.SnapshotLocalHistory(ctx, "a.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID {
		t.Fatal("changed content should snapshot anew")
	}
	write(t, dir, "sub/b.txt", "b\n")
	if _, err := repo.SnapshotLocalHistory(ctx, "sub/b.txt", ""); err != nil {
		t.Fatal(err)
	}

	list, err := repo.ListLocalHistory(ctx, "a.txt")
	if err != nil || len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("list a.txt = %+v, %v, want newest first", list, err)
	}
	all, err := repo.ListLocalHistory(ctx, "")
	if err != nil || len(all) != 3 {
		t.Fatalf("list all = %+v, %v, want 3", all, err)
	}
	content, err := repo.LocalHistoryContent(ctx, first.ID)
	if err != nil || content != "v1\n" {
		t.Fatalf("content = %q, %v", content, err)
	}

	// Restore v1 over v3: the v3 content is kept as a
	// before-restore snapshot.
	write(t, dir, "a.txt", "v3\n")
	if err := repo.RestoreLocalHistory(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil || string(data) != "v1\n" {
		t.Fatalf("a.txt after restore = %q, %v", data, err)
	}
	list, err = repo.ListLocalHistory(ctx, "a.txt")
	if err != nil || len(list) != 3 || list[0].Label != "before-restore" {
		t.Fatalf("list after restore = %+v, %v", list, err)
	}
	content, err = repo.LocalHistoryContent(ctx, list[0].ID)
	if err != nil || content != "v3\n" {
		t.Fatalf("before-restore content = %q, %v", content, err)
	}

	// Restoring over a missing file recreates it (parents too).
	if err := os.RemoveAll(filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	bList, err := repo.ListLocalHistory(ctx, "sub/b.txt")
	if err != nil || len(bList) != 1 {
		t.Fatalf("list sub/b.txt = %+v, %v", bList, err)
	}
	if err := repo.RestoreLocalHistory(ctx, bList[0].ID); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(dir, "sub/b.txt"))
	if err != nil || string(data) != "b\n" {
		t.Fatalf("sub/b.txt after restore = %q, %v", data, err)
	}

	// Unknown and escaping IDs refuse.
	for _, id := range []string{"lh-nope", "../index", ""} {
		if _, err := repo.LocalHistoryContent(ctx, id); err == nil {
			t.Fatalf("content %q should error", id)
		}
		if err := repo.RestoreLocalHistory(ctx, id); err == nil {
			t.Fatalf("restore %q should error", id)
		}
	}
}

func TestLocalHistoryRefusalsCapAndCorruptIndex(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "v1\n")
	commitAll(t, dir, "base")
	repo := openRepo(t, dir)

	if _, err := repo.SnapshotLocalHistory(ctx, "missing.txt", ""); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing snapshot err = %v, want ErrNotExist", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"),
		[]byte{'b', 0, 'n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SnapshotLocalHistory(ctx, "bin.dat", ""); !errors.Is(err, ErrBinaryFile) {
		t.Fatalf("binary snapshot err = %v, want ErrBinaryFile", err)
	}
	big := make([]byte, maxLocalHistoryBytes+1)
	for i := range big {
		big[i] = 'x'
	}
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SnapshotLocalHistory(ctx, "big.txt", ""); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("big snapshot err = %v, want ErrFileTooLarge", err)
	}

	// A symlink target refuses restore, link untouched.
	entry, err := repo.SnapshotLocalHistory(ctx, "a.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere.txt", filepath.Join(dir, "a.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := repo.RestoreLocalHistory(ctx, entry.ID); err == nil ||
		!strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink restore err = %v", err)
	}
	if target, err := os.Readlink(filepath.Join(dir, "a.txt")); err != nil ||
		target != "elsewhere.txt" {
		t.Fatalf("link after refused restore = %q, %v", target, err)
	}
	if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "v1\n")

	// Cap: 55 versions keep the newest 50.
	for i := 0; i < 55; i++ {
		write(t, dir, "cap.txt", fmt.Sprintf("version %d\n", i))
		if _, err := repo.SnapshotLocalHistory(ctx, "cap.txt", ""); err != nil {
			t.Fatal(err)
		}
	}
	list, err := repo.ListLocalHistory(ctx, "cap.txt")
	if err != nil || len(list) != maxLocalHistoryPerPath {
		t.Fatalf("cap list = %d entries, %v, want %d", len(list), err, maxLocalHistoryPerPath)
	}
	oldest, err := repo.LocalHistoryContent(ctx, list[len(list)-1].ID)
	if err != nil || oldest != "version 5\n" {
		t.Fatalf("oldest kept = %q, %v, want version 5", oldest, err)
	}
	newest, err := repo.LocalHistoryContent(ctx, list[0].ID)
	if err != nil || newest != "version 54\n" {
		t.Fatalf("newest kept = %q, %v, want version 54", newest, err)
	}

	// A corrupt index is tolerated: empty list, fresh snapshot.
	indexPath := filepath.Join(dir, ".git", "headlane", "localhistory", "index.json")
	if err := os.WriteFile(indexPath, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err = repo.ListLocalHistory(ctx, "")
	if err != nil || len(list) != 0 {
		t.Fatalf("corrupt list = %+v, %v, want empty", list, err)
	}
	if _, err := repo.SnapshotLocalHistory(ctx, "a.txt", "after corrupt"); err != nil {
		t.Fatal(err)
	}
	list, err = repo.ListLocalHistory(ctx, "a.txt")
	if err != nil || len(list) != 1 || list[0].Label != "after corrupt" {
		t.Fatalf("list after corrupt = %+v, %v", list, err)
	}
}
