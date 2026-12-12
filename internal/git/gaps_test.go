package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gapsStdin runs git in dir with stdin fed verbatim (index-info,
// hash-object, mktree) and returns trimmed stdout.
func gapsStdin(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func gapsBlob(t *testing.T, dir, content string) string {
	t.Helper()
	return gapsStdin(t, dir, content, "hash-object", "-w", "--stdin")
}

// gapsStages replaces path's index entry with the given unmerged
// stages (stage -> blob oid), the shape a conflict leaves.
func gapsStages(t *testing.T, dir, path string, stages map[int]string) {
	t.Helper()
	runGit(t, dir, "update-index", "--force-remove", "--", path)
	var lines strings.Builder
	for stage := 1; stage <= 3; stage++ {
		if oid, ok := stages[stage]; ok {
			fmt.Fprintf(&lines, "100644 %s %d\t%s\n", oid, stage, path)
		}
	}
	gapsStdin(t, dir, lines.String(), "update-index", "--index-info")
}

func TestUndoLastCommitNormalChangelistDraftPreservesWork(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "c.txt", "see\n")
	write(t, dir, "d.txt", "dee\n")
	commitAll(t, dir, "first")
	first := headHash(t, dir)

	write(t, dir, "a.txt", "two\n")
	write(t, dir, "b.txt", "bee\n")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-m", "second subject", "-m", "body line")
	second := headHash(t, dir)

	repo := openRepo(t, dir)
	// A named list to receive the undo; Default stays active.
	state, err := repo.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list, err := state.Create("Undo landing")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveChangelists(ctx, state); err != nil {
		t.Fatal(err)
	}

	// Other work that must survive: c.txt staged, d.txt unstaged.
	write(t, dir, "c.txt", "see staged\n")
	runGit(t, dir, "add", "c.txt")
	write(t, dir, "d.txt", "dee unstaged\n")

	// Unknown changelist: refused before HEAD moves.
	if _, err := repo.UndoLastCommit(ctx, "cl-nope"); err == nil {
		t.Fatal("undo into unknown changelist should error")
	}
	if headHash(t, dir) != second {
		t.Fatal("HEAD moved despite unknown changelist")
	}

	result, err := repo.UndoLastCommit(ctx, list.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Hash != second || result.Message != "second subject\n\nbody line" ||
		result.Pushed || !equalStrings(result.Files, []string{"a.txt", "b.txt"}) {
		t.Fatalf("result = %+v", result)
	}
	if headHash(t, dir) != first || repo.Head != first {
		t.Fatalf("HEAD = %s/%s, want first %s", headHash(t, dir), repo.Head, first)
	}
	// The commit's files return staged; other work is untouched.
	if c, _ := statusOf(t, repo, "a.txt"); c.Index != 'M' || c.Worktree != ' ' {
		t.Fatalf("a.txt = %+v, want staged modification", c)
	}
	if c, _ := statusOf(t, repo, "b.txt"); c.Index != 'A' {
		t.Fatalf("b.txt = %+v, want staged addition", c)
	}
	if c, _ := statusOf(t, repo, "c.txt"); c.Index != 'M' || c.Worktree != ' ' {
		t.Fatalf("c.txt = %+v, want its staged change preserved", c)
	}
	if c, _ := statusOf(t, repo, "d.txt"); c.Index != ' ' || c.Worktree != 'M' {
		t.Fatalf("d.txt = %+v, want its unstaged change preserved", c)
	}
	// Files assigned, draft set, list active — persisted.
	state, err = repo.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveID != list.ID {
		t.Fatalf("active = %s, want %s", state.ActiveID, list.ID)
	}
	if got, _ := state.List(list.ID); got.Message != "second subject\n\nbody line" {
		t.Fatalf("draft = %q", got.Message)
	}
	if state.ListOf("a.txt") != list.ID || state.ListOf("b.txt") != list.ID {
		t.Fatalf("assignments = %v", state.Assignments)
	}
}

func TestUndoLastCommitRootAndGuards(t *testing.T) {
	ctx := context.Background()

	// No commits yet.
	empty := openRepo(t, initRepo(t))
	if _, err := empty.UndoLastCommit(ctx, ""); err == nil {
		t.Fatal("undo with no HEAD should error")
	}

	// Root commit on a branch: branch becomes unborn, index and
	// worktree keep everything.
	dir := initRepo(t)
	write(t, dir, "a.txt", "root\n")
	commitAll(t, dir, "root commit")
	write(t, dir, "s.txt", "staged other\n")
	runGit(t, dir, "add", "s.txt")
	write(t, dir, "a.txt", "root edited\n")
	repo := openRepo(t, dir)
	result, err := repo.UndoLastCommit(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Message != "root commit" || !equalStrings(result.Files, []string{"a.txt"}) {
		t.Fatalf("result = %+v", result)
	}
	if repo.Head != "" || repo.Branch != "main" {
		t.Fatalf("repo = %+v, want unborn main", repo)
	}
	if c, _ := statusOf(t, repo, "a.txt"); c.Index != 'A' || c.Worktree != 'M' {
		t.Fatalf("a.txt = %+v, want staged new + worktree edit", c)
	}
	if c, _ := statusOf(t, repo, "s.txt"); c.Index != 'A' {
		t.Fatalf("s.txt = %+v, want staged preserved", c)
	}
	state, err := repo.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Active().Message != "root commit" || state.ListOf("a.txt") != DefaultChangelistID {
		t.Fatalf("state = %+v", state)
	}

	// Root commit on a detached HEAD: refused, HEAD intact.
	commitAll(t, dir, "root again")
	runGit(t, dir, "checkout", "-q", "--detach", "HEAD")
	before := headHash(t, dir)
	if _, err := openRepo(t, dir).UndoLastCommit(ctx, ""); err == nil ||
		!strings.Contains(err.Error(), "detached") {
		t.Fatalf("detached root undo err = %v", err)
	}
	if headHash(t, dir) != before {
		t.Fatal("HEAD moved despite detached-root refusal")
	}

	// Merge HEAD: refused.
	mergeDir := initRepo(t)
	write(t, mergeDir, "a.txt", "one\n")
	commitAll(t, mergeDir, "first")
	runGit(t, mergeDir, "switch", "-c", "feature")
	write(t, mergeDir, "b.txt", "bee\n")
	commitAll(t, mergeDir, "feature")
	runGit(t, mergeDir, "switch", "main")
	write(t, mergeDir, "c.txt", "see\n")
	commitAll(t, mergeDir, "main work")
	runGit(t, mergeDir, "merge", "--no-edit", "feature")
	before = headHash(t, mergeDir)
	if _, err := openRepo(t, mergeDir).UndoLastCommit(ctx, ""); err == nil ||
		!strings.Contains(err.Error(), "merge") {
		t.Fatalf("merge undo err = %v", err)
	}
	if headHash(t, mergeDir) != before {
		t.Fatal("HEAD moved despite merge refusal")
	}

	// Mid-operation: refused.
	_, conflictRepo := mergeConflictRepo(t)
	if _, err := conflictRepo.UndoLastCommit(ctx, ""); err == nil ||
		!strings.Contains(err.Error(), "in progress") {
		t.Fatalf("mid-merge undo err = %v", err)
	}
}

func TestUndoLastCommitPushedFlag(t *testing.T) {
	bare, one, _ := remoteSetup(t)
	ctx := context.Background()
	write(t, one, "b.txt", "bee\n")
	commitAll(t, one, "second")
	runGit(t, one, "push")
	pushed := headHash(t, one)

	result, err := openRepo(t, one).UndoLastCommit(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Pushed || result.Hash != pushed {
		t.Fatalf("result = %+v, want pushed %s", result, pushed)
	}
	if bareRef(t, bare, "refs/heads/main") != pushed {
		t.Fatal("undo touched the remote")
	}
}

func TestPushUpToPreviewPushAndRefusals(t *testing.T) {
	bare, one, _ := remoteSetup(t)
	ctx := context.Background()
	first := headHash(t, one)
	write(t, one, "b.txt", "bee\n")
	commitAll(t, one, "second")
	second := headHash(t, one)
	write(t, one, "c.txt", "see\n")
	commitAll(t, one, "third")
	third := headHash(t, one)
	repo := openRepo(t, one)

	preview, err := repo.PreviewPushUpTo(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Remote != "origin" || preview.Branch != "main" ||
		len(preview.Commits) != 1 || preview.Commits[0].Subject != "second" {
		t.Fatalf("preview = %+v", preview)
	}
	if err := repo.PushUpTo(ctx, second); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, bare, "refs/heads/main") != second {
		t.Fatal("remote did not move to second")
	}
	if headHash(t, one) != third {
		t.Fatal("local HEAD moved by push up to")
	}
	// Now second is the upstream: previewing it is an empty no-op,
	// third is the one remaining commit, first is already pushed.
	preview, err = repo.PreviewPushUpTo(ctx, second)
	if err != nil || len(preview.Commits) != 0 {
		t.Fatalf("preview at upstream = %+v, %v", preview, err)
	}
	preview, err = repo.PreviewPushUpTo(ctx, third)
	if err != nil || len(preview.Commits) != 1 || preview.Commits[0].Subject != "third" {
		t.Fatalf("preview third = %+v, %v", preview, err)
	}
	if _, err := repo.PreviewPushUpTo(ctx, first); err == nil ||
		!strings.Contains(err.Error(), "already on upstream") {
		t.Fatalf("preview already-pushed err = %v", err)
	}
	if _, err := repo.PreviewPushUpTo(ctx, "deadbeef"); err == nil {
		t.Fatal("preview of unknown hash should error")
	}

	// A commit from another branch is not between upstream and HEAD.
	runGit(t, one, "switch", "-c", "side")
	write(t, one, "side.txt", "side\n")
	commitAll(t, one, "side commit")
	side := headHash(t, one)
	runGit(t, one, "switch", "main")
	if _, err := openRepo(t, one).PreviewPushUpTo(ctx, side); err == nil ||
		!strings.Contains(err.Error(), "not on the current branch") {
		t.Fatalf("preview side err = %v", err)
	}
	if err := openRepo(t, one).PushUpTo(ctx, side); err == nil {
		t.Fatal("push up to side commit should error")
	}
	if bareRef(t, bare, "refs/heads/main") != second {
		t.Fatal("refused push up to moved the remote")
	}

	// No upstream: refused with the reason.
	runGit(t, one, "switch", "-c", "feature")
	if _, err := openRepo(t, one).PreviewPushUpTo(ctx, third); err == nil ||
		!strings.Contains(err.Error(), "no upstream") {
		t.Fatalf("preview no-upstream err = %v", err)
	}
}

func TestUpdateBranchFFAndRefusals(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	runGit(t, one, "branch", "feature")
	runGit(t, one, "config", "branch.feature.remote", "origin")
	runGit(t, one, "config", "branch.feature.merge", "refs/heads/main")
	runGit(t, one, "branch", "lonely")
	repo := openRepo(t, one)

	if _, err := repo.UpdateBranchFF(ctx, "main"); err == nil ||
		!strings.Contains(err.Error(), "current branch") {
		t.Fatalf("update current err = %v", err)
	}
	if _, err := repo.UpdateBranchFF(ctx, "lonely"); err == nil ||
		!strings.Contains(err.Error(), "no upstream") {
		t.Fatalf("update no-upstream err = %v", err)
	}
	if _, err := repo.UpdateBranchFF(ctx, "ghost"); err == nil ||
		!strings.Contains(err.Error(), "no such local branch") {
		t.Fatalf("update ghost err = %v", err)
	}

	// two advances the remote; feature fast-forwards without a
	// checkout, main and the worktree stay put.
	write(t, two, "b.txt", "bee\n")
	commitAll(t, two, "second")
	runGit(t, two, "push")
	second := headHash(t, two)
	newHash, err := repo.UpdateBranchFF(ctx, "feature")
	if err != nil {
		t.Fatal(err)
	}
	if newHash != second || gitOut(t, one, "rev-parse", "feature") != second {
		t.Fatalf("feature = %s/%s, want %s", newHash, gitOut(t, one, "rev-parse", "feature"), second)
	}
	if gitOut(t, one, "rev-parse", "main") == second {
		t.Fatal("main moved by updating feature")
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); !os.IsNotExist(err) {
		t.Fatal("worktree gained b.txt from updating another branch")
	}

	// Checked out in a linked worktree: refused.
	runGit(t, one, "branch", "wtbranch")
	runGit(t, one, "config", "branch.wtbranch.remote", "origin")
	runGit(t, one, "config", "branch.wtbranch.merge", "refs/heads/main")
	runGit(t, one, "worktree", "add", filepath.Join(filepath.Dir(one), "wt"), "wtbranch")
	if _, err := repo.UpdateBranchFF(ctx, "wtbranch"); err == nil ||
		!strings.Contains(err.Error(), "checked out in worktree") {
		t.Fatalf("update worktree branch err = %v", err)
	}

	// Diverged feature: git's non-fast-forward refusal verbatim,
	// branch unmoved.
	runGit(t, one, "switch", "feature")
	write(t, one, "feat.txt", "feat\n")
	commitAll(t, one, "feature divergence")
	diverged := headHash(t, one)
	runGit(t, one, "switch", "main")
	write(t, two, "c.txt", "see\n")
	commitAll(t, two, "third")
	runGit(t, two, "push")
	if _, err := openRepo(t, one).UpdateBranchFF(ctx, "feature"); err == nil ||
		!strings.Contains(err.Error(), "non-fast-forward") {
		t.Fatalf("update diverged err = %v", err)
	}
	if gitOut(t, one, "rev-parse", "feature") != diverged {
		t.Fatal("diverged feature moved despite refusal")
	}
}

func TestMergedAndDeleteBranches(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "branch", "merged1")
	runGit(t, dir, "branch", "merged2")
	runGit(t, dir, "switch", "-c", "side")
	write(t, dir, "side.txt", "side\n")
	commitAll(t, dir, "side commit")
	runGit(t, dir, "switch", "main")
	repo := openRepo(t, dir)

	merged, err := repo.MergedBranches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(merged, []string{"merged1", "merged2"}) {
		t.Fatalf("merged = %v", merged)
	}

	deleted, err := repo.DeleteBranches(ctx,
		[]string{"merged1", "side", "main", "merged2", "merged1", "ghost"})
	if err == nil {
		t.Fatal("batch with failures should aggregate an error")
	}
	for _, name := range []string{"side", "main", "ghost"} {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("aggregated error %q does not name %s", err, name)
		}
	}
	if !equalStrings(deleted, []string{"merged1", "merged2"}) {
		t.Fatalf("deleted = %v", deleted)
	}
	branches, err := repo.Branches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range branches {
		names = append(names, b.Name)
	}
	if !equalStrings(names, []string{"main", "side"}) {
		t.Fatalf("branches left = %v", names)
	}
	if deleted, err := repo.DeleteBranches(ctx, nil); err != nil || len(deleted) != 0 {
		t.Fatalf("empty delete = %v, %v", deleted, err)
	}
}

func TestCRLFReportAndRenormalize(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	// core.* via environment config: this VM's git wrapper strips
	// core.autocrlf/core.eol from repo config files, and env
	// config goes through the same git config machinery the
	// report reads.
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
	t.Setenv("GIT_CONFIG_KEY_1", "core.eol")
	t.Setenv("GIT_CONFIG_VALUE_1", "lf")
	// Committed before any attributes exist, CRLF and all.
	write(t, dir, "a.txt", "x\r\n")
	write(t, dir, "plain.md", "p\r\n")
	write(t, dir, "keep.crlf", "y\r\n")
	write(t, dir, "lf.txt", "z\n")
	if err := os.WriteFile(filepath.Join(dir, "data.bin"),
		[]byte{'b', 0, '\r', '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "crlf everywhere")
	write(t, dir, ".gitattributes",
		"*.txt text eol=lf\n*.crlf text eol=crlf\n*.bin binary\n")
	runGit(t, dir, "add", ".gitattributes")
	runGit(t, dir, "commit", "-m", "attributes")
	write(t, dir, "untracked.txt", "u\r\n")

	repo := openRepo(t, dir)
	report, err := repo.CRLFReport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.AutoCRLF != "false" || report.EOL != "lf" {
		t.Fatalf("report config = %+v", report)
	}
	// a.txt: eol=lf. plain.md: eol unset. keep.crlf, data.bin,
	// lf.txt and the untracked file are all excluded.
	if !equalStrings(report.Files, []string{"a.txt", "plain.md"}) {
		t.Fatalf("report files = %v", report.Files)
	}

	if err := repo.Renormalize(ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ := statusOf(t, repo, "a.txt"); c.Index != 'M' {
		t.Fatalf("a.txt after renormalize = %+v, want staged", c)
	}
	if staged := gitOut(t, dir, "show", ":a.txt"); staged != "x" {
		t.Fatalf("staged a.txt = %q, want LF-normalized", staged)
	}
	if c, ok := statusOf(t, repo, "untracked.txt"); !ok || !c.Untracked() {
		t.Fatalf("untracked.txt = %+v, want still untracked", c)
	}

	// Mid-operation renormalize is refused.
	_, conflictRepo := mergeConflictRepo(t)
	if err := conflictRepo.Renormalize(ctx); err == nil ||
		!strings.Contains(err.Error(), "in progress") {
		t.Fatalf("mid-merge renormalize err = %v", err)
	}
}

func TestDirAndSelectionHistory(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "sub/a.txt", "l1\nl2\nl3\n")
	write(t, dir, "sub/b.txt", "b1\n")
	write(t, dir, "top.txt", "t1\n")
	commitAll(t, dir, "first")
	write(t, dir, "sub/a.txt", "l1\nL2\nl3\n")
	write(t, dir, "top.txt", "t2\n")
	commitAll(t, dir, "second")
	second := headHash(t, dir)
	write(t, dir, "sub/b.txt", "b2\n")
	commitAll(t, dir, "third")
	repo := openRepo(t, dir)

	entries, hasMore, err := repo.DirHistory(ctx, "", "sub/", 0)
	if err != nil || hasMore {
		t.Fatalf("dir history = %v, %v, %v", entries, hasMore, err)
	}
	var subjects []string
	for _, e := range entries {
		subjects = append(subjects, e.Commit.Subject)
		if e.Path != "sub" {
			t.Fatalf("entry path = %q, want sub", e.Path)
		}
	}
	if !equalStrings(subjects, []string{"third", "second", "first"}) {
		t.Fatalf("dir subjects = %v", subjects)
	}
	if entries[1].Added != 1 || entries[1].Deleted != 1 {
		t.Fatalf("second counts = +%d/-%d, want +1/-1 (top.txt excluded)",
			entries[1].Added, entries[1].Deleted)
	}
	if entries[2].Added != 4 || entries[2].Deleted != 0 {
		t.Fatalf("first counts = +%d/-%d, want +4/-0 aggregated",
			entries[2].Added, entries[2].Deleted)
	}
	entries, hasMore, err = repo.DirHistory(ctx, second, "sub", 1)
	if err != nil || !hasMore || len(entries) != 1 || entries[0].Commit.Subject != "second" {
		t.Fatalf("dir history at second, limit 1 = %v, %v, %v", entries, hasMore, err)
	}
	if _, _, err := repo.DirHistory(ctx, "", "../outside", 0); err == nil {
		t.Fatal("dir history outside repo should error")
	}

	entries, hasMore, err = repo.SelectionHistory(ctx, "", "sub/a.txt", 2, 2, 0)
	if err != nil || hasMore {
		t.Fatalf("selection history = %v, %v, %v", entries, hasMore, err)
	}
	subjects = subjects[:0]
	for _, e := range entries {
		subjects = append(subjects, e.Commit.Subject)
	}
	if !equalStrings(subjects, []string{"second", "first"}) {
		t.Fatalf("selection subjects = %v", subjects)
	}
	if entries[0].Added != 1 || entries[0].Deleted != 1 ||
		entries[1].Added != 1 || entries[1].Deleted != 0 {
		t.Fatalf("selection counts = %+v", entries)
	}
	if entries, hasMore, err = repo.SelectionHistory(ctx, "", "sub/a.txt", 2, 2, 1); err != nil ||
		!hasMore || len(entries) != 1 {
		t.Fatalf("selection limit 1 = %v, %v, %v", entries, hasMore, err)
	}
	for _, r := range [][2]int{{0, 1}, {3, 2}, {-1, -1}} {
		if _, _, err := repo.SelectionHistory(ctx, "", "sub/a.txt", r[0], r[1], 0); err == nil {
			t.Fatalf("selection range %v should error", r)
		}
	}
}

func TestTreeAtRevision(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "top.txt", "top\n")
	write(t, dir, "sub/a.txt", "aaa\n")
	commitAll(t, dir, "first")
	first := headHash(t, dir)
	write(t, dir, "sub/b.txt", "bb\n")
	commitAll(t, dir, "second")
	repo := openRepo(t, dir)

	byPath := func(entries []TreeEntry) map[string]TreeEntry {
		m := map[string]TreeEntry{}
		for _, e := range entries {
			m[e.Path] = e
		}
		return m
	}
	entries, err := repo.TreeAtRevision(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	m := byPath(entries)
	if len(entries) != 3 || !m["sub"].Dir || m["sub"].Size != 0 ||
		m["sub/a.txt"].Dir || m["sub/a.txt"].Size != 4 ||
		m["top.txt"].Size != 4 {
		t.Fatalf("tree at first = %+v", entries)
	}
	if _, ok := m["sub/b.txt"]; ok {
		t.Fatal("tree at first contains sub/b.txt from second")
	}
	entries, err = repo.TreeAtRevision(ctx, "")
	if err != nil || len(entries) != 4 {
		t.Fatalf("tree at HEAD = %+v, %v", entries, err)
	}
	if _, err := repo.TreeAtRevision(ctx, "deadbeef"); err == nil {
		t.Fatal("tree at unknown rev should error")
	}

	// Over the cap: a tree object with 10001 entries pointing at
	// one blob, committed without checking anything out.
	blob := gitOut(t, dir, "rev-parse", "HEAD:top.txt")
	var tree strings.Builder
	for i := 0; i <= treeEntryLimit; i++ {
		fmt.Fprintf(&tree, "100644 blob %s\tf%05d.txt\n", blob, i)
	}
	treeHash := gapsStdin(t, dir, tree.String(), "mktree")
	big := gitOut(t, dir, "commit-tree", treeHash, "-m", "big tree")
	if _, err := repo.TreeAtRevision(ctx, big); err == nil ||
		!strings.Contains(err.Error(), "10000") {
		t.Fatalf("tree over cap err = %v", err)
	}
}

func TestApplyNonConflictingCraftedStages(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	for _, name := range []string{"f.txt", "g.txt", "both.txt", "del.txt"} {
		write(t, dir, name, "base\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"),
		[]byte{'b', 0, 'x'}, 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "first")

	base := gapsBlob(t, dir, "base\n")
	ours := gapsBlob(t, dir, "ours\n")
	theirs := gapsBlob(t, dir, "theirs\n")
	binBase := gapsBlob(t, dir, "b\x00x")
	binTheirs := gapsBlob(t, dir, "b\x00y")
	// f: ours unchanged, theirs changed. g: mirror. h: add/add
	// identical. bin: binary. both: both changed. del: delete/
	// modify (no stage 3).
	gapsStages(t, dir, "f.txt", map[int]string{1: base, 2: base, 3: theirs})
	gapsStages(t, dir, "g.txt", map[int]string{1: base, 2: ours, 3: base})
	write(t, dir, "h.txt", "same\n")
	gapsStages(t, dir, "h.txt", map[int]string{2: gapsBlob(t, dir, "same\n"), 3: gapsBlob(t, dir, "same\n")})
	gapsStages(t, dir, "bin.dat", map[int]string{1: binBase, 2: binBase, 3: binTheirs})
	gapsStages(t, dir, "both.txt", map[int]string{1: base, 2: ours, 3: theirs})
	gapsStages(t, dir, "del.txt", map[int]string{1: base, 2: ours})

	repo := openRepo(t, dir)
	resolved, err := repo.ApplyNonConflicting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(resolved, []string{"f.txt", "g.txt", "h.txt"}) {
		t.Fatalf("resolved = %v", resolved)
	}
	if got := readFile(t, dir, "f.txt"); got != "theirs\n" {
		t.Fatalf("f.txt = %q, want theirs", got)
	}
	if got := readFile(t, dir, "g.txt"); got != "ours\n" {
		t.Fatalf("g.txt = %q, want ours", got)
	}
	conflicts, err := repo.Conflicts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, c := range conflicts {
		left = append(left, c.Path)
	}
	if !equalStrings(left, []string{"bin.dat", "both.txt", "del.txt"}) {
		t.Fatalf("conflicts left = %v", left)
	}
	// Nothing left that applies: empty, no error.
	if resolved, err := repo.ApplyNonConflicting(ctx); err != nil || len(resolved) != 0 {
		t.Fatalf("second apply = %v, %v", resolved, err)
	}
}

func TestRevertResolution(t *testing.T) {
	ctx := context.Background()
	dir, repo := mergeConflictRepo(t)

	// Still conflicted, hand-edited: revert recreates the markers.
	write(t, dir, "a.txt", "hand resolution\n")
	if err := repo.RevertResolution(ctx, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); !strings.Contains(got, "<<<<<<<") {
		t.Fatalf("a.txt after revert = %q, want conflict markers", got)
	}
	// Accept ours (status goes clean), then revert the resolution.
	if err := repo.AcceptSide(ctx, "a.txt", SideOurs); err != nil {
		t.Fatal(err)
	}
	if err := repo.RevertResolution(ctx, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if c, _ := statusOf(t, repo, "a.txt"); !c.Conflicted() {
		t.Fatalf("a.txt = %+v, want conflicted again", c)
	}
	if got := readFile(t, dir, "a.txt"); !strings.Contains(got, "main") ||
		!strings.Contains(got, "feature") {
		t.Fatalf("a.txt = %q, want both sides back", got)
	}
	// Accept theirs and revert once more.
	if err := repo.AcceptSide(ctx, "a.txt", SideTheirs); err != nil {
		t.Fatal(err)
	}
	if err := repo.RevertResolution(ctx, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if c, _ := statusOf(t, repo, "a.txt"); !c.Conflicted() {
		t.Fatalf("a.txt = %+v, want conflicted again", c)
	}
}

func TestRevertResolutionRefusesNonConflicted(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\nshared\nthree\n")
	write(t, dir, "clean.txt", "clean\n")
	write(t, dir, "auto.txt", "top\nmid\nbottom\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "a.txt", "one\nfeature\nthree\n")
	write(t, dir, "auto.txt", "top\nmid\nfeature bottom\n")
	commitAll(t, dir, "feature")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "one\nmain\nthree\n")
	write(t, dir, "auto.txt", "main top\nmid\nbottom\n")
	commitAll(t, dir, "main")
	repo := openRepo(t, dir)
	if err := repo.MergeBranch(ctx, "feature"); err == nil {
		t.Fatal("merge should conflict on a.txt")
	}

	// Clean and auto-merged files were not conflicted: refused,
	// contents untouched (checkout -m alone would discard edits).
	write(t, dir, "clean.txt", "clean edited\n")
	if err := repo.RevertResolution(ctx, "clean.txt"); err == nil ||
		!strings.Contains(err.Error(), "was not conflicted") {
		t.Fatalf("revert clean err = %v", err)
	}
	if got := readFile(t, dir, "clean.txt"); got != "clean edited\n" {
		t.Fatalf("clean.txt = %q, edit was discarded", got)
	}
	if err := repo.RevertResolution(ctx, "auto.txt"); err == nil ||
		!strings.Contains(err.Error(), "was not conflicted") {
		t.Fatalf("revert auto-merged err = %v", err)
	}
	if got := readFile(t, dir, "auto.txt"); got != "main top\nmid\nfeature bottom\n" {
		t.Fatalf("auto.txt = %q, want auto-merge preserved", got)
	}

	// The actually-conflicted file resolves and reverts.
	if err := repo.AcceptSide(ctx, "a.txt", SideOurs); err != nil {
		t.Fatal(err)
	}
	if err := repo.RevertResolution(ctx, "a.txt"); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "merge", "--abort")
	if err := repo.RevertResolution(ctx, "a.txt"); err == nil ||
		!strings.Contains(err.Error(), "no operation") {
		t.Fatalf("revert after abort err = %v", err)
	}
	if got := readFile(t, dir, "a.txt"); got != "one\nmain\nthree\n" {
		t.Fatalf("a.txt = %q after abort + refused revert", got)
	}
}
