package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func readWork(t *testing.T, dir, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	out, err := ExecRunner{}.Run(context.Background(), dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func numberedLines(changed map[int]string) string {
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		if text, ok := changed[i]; ok {
			b.WriteString(text + "\n")
		} else {
			b.WriteString("line" + strconv.Itoa(i) + "\n")
		}
	}
	return b.String()
}

// chunkRepo: base with 20 lines, then a commit changing line 3
// and line 18 (two hunks), then HEAD reset to base so the chunk
// applies cleanly to the working tree.
func chunkRepo(t *testing.T) (string, *Repo, string) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "f.txt", numberedLines(nil))
	commitAll(t, dir, "base")
	write(t, dir, "f.txt", numberedLines(map[int]string{3: "CHANGED3", 18: "CHANGED18"}))
	commitAll(t, dir, "change")
	change := headOf(t, dir)
	runGit(t, dir, "reset", "--hard", "HEAD~1")
	return dir, openRepo(t, dir), change
}

func TestCommitFileHunksApplyAppendAlreadyPresentStale(t *testing.T) {
	dir, repo, change := chunkRepo(t)
	ctx := context.Background()

	hunks, fp, err := repo.CommitFileHunks(ctx, change, "f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(hunks) != 2 || fp == "" {
		t.Fatalf("hunks = %d fp = %q, want 2 hunks and a fingerprint", len(hunks), fp)
	}

	// Stale fingerprint refuses before touching anything.
	if err := repo.ApplyCommitChunk(ctx, change, "f.txt", 0, "bogus", ChunkApply); !errors.Is(err, ErrDiffChanged) {
		t.Fatalf("stale fingerprint err = %v, want ErrDiffChanged", err)
	}
	if got := readWork(t, dir, "f.txt"); strings.Contains(got, "CHANGED") {
		t.Fatalf("stale apply touched the file:\n%s", got)
	}

	// Apply the first hunk only: line 3 changes, line 18 does
	// not, and nothing is staged.
	if err := repo.ApplyCommitChunk(ctx, change, "f.txt", 0, fp, ChunkApply); err != nil {
		t.Fatal(err)
	}
	got := readWork(t, dir, "f.txt")
	if !strings.Contains(got, "CHANGED3\n") || strings.Contains(got, "CHANGED18") {
		t.Fatalf("after apply:\n%s", got)
	}
	if c, ok := statusOf(t, repo, "f.txt"); !ok || c.Index != ' ' || c.Worktree != 'M' {
		t.Fatalf("status = %+v, want unstaged modification only", c)
	}

	// Applying it again is honestly already-present, not a
	// silent no-op success.
	err = repo.ApplyCommitChunk(ctx, change, "f.txt", 0, fp, ChunkApply)
	if err == nil || !strings.Contains(err.Error(), "already present") {
		t.Fatalf("re-apply err = %v, want already present", err)
	}

	// Append the second hunk's added line to a file with no
	// trailing newline: separation is supplied.
	write(t, dir, "f.txt", strings.TrimRight(got, "\n"))
	if err := repo.ApplyCommitChunk(ctx, change, "f.txt", 1, fp, ChunkAppend); err != nil {
		t.Fatal(err)
	}
	got = readWork(t, dir, "f.txt")
	if !strings.HasSuffix(got, "line20\nCHANGED18\n") {
		t.Fatalf("after append, tail = %q", got[len(got)-40:])
	}
	if c, _ := statusOf(t, repo, "f.txt"); c.Index != ' ' {
		t.Fatalf("append staged the file: %+v", c)
	}

	// Out-of-range chunk and unchanged path are clear errors.
	if err := repo.ApplyCommitChunk(ctx, change, "f.txt", 9, fp, ChunkApply); err == nil {
		t.Fatal("chunk 9 should not exist")
	}
	if _, _, err := repo.CommitFileHunks(ctx, change, "nope.txt"); err == nil ||
		!strings.Contains(err.Error(), "was not changed") {
		t.Fatalf("unchanged path err = %v", err)
	}
}

func TestCommitChunkRootCommitAndAppendMissing(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "root.txt", "one\ntwo\nthree\n")
	commitAll(t, dir, "root")
	repo := openRepo(t, dir)
	ctx := context.Background()
	root := headOf(t, dir)

	hunks, fp, err := repo.CommitFileHunks(ctx, root, "root.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(hunks) != 1 {
		t.Fatalf("root hunks = %d, want 1", len(hunks))
	}
	if err := os.Remove(filepath.Join(dir, "root.txt")); err != nil {
		t.Fatal(err)
	}
	// Append needs an existing file.
	if err := repo.ApplyCommitChunk(ctx, root, "root.txt", 0, fp, ChunkAppend); err == nil ||
		!strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("append to missing file err = %v", err)
	}
	// Apply recreates it from the root commit's chunk.
	if err := repo.ApplyCommitChunk(ctx, root, "root.txt", 0, fp, ChunkApply); err != nil {
		t.Fatal(err)
	}
	if got := readWork(t, dir, "root.txt"); got != "one\ntwo\nthree\n" {
		t.Fatalf("recreated root.txt = %q", got)
	}
}

func TestCommitChunkThreeWayFallbackUnstagedAndConflict(t *testing.T) {
	ctx := context.Background()

	// Context diverged in a later commit: plain apply fails,
	// --3way merges, and the result must not stay staged.
	dir, repo, change := chunkRepo(t)
	write(t, dir, "f.txt", numberedLines(map[int]string{1: "DIVERGED1"}))
	commitAll(t, dir, "diverge")
	repo = openRepo(t, dir)
	_, fp, err := repo.CommitFileHunks(ctx, change, "f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.ApplyCommitChunk(ctx, change, "f.txt", 0, fp, ChunkApply); err != nil {
		t.Fatal(err)
	}
	got := readWork(t, dir, "f.txt")
	if !strings.Contains(got, "DIVERGED1\n") || !strings.Contains(got, "CHANGED3\n") {
		t.Fatalf("three-way result:\n%s", got)
	}
	if c, ok := statusOf(t, repo, "f.txt"); !ok || c.Index != ' ' || c.Worktree != 'M' {
		t.Fatalf("status = %+v, want unstaged modification (3way must not stage)", c)
	}

	// Same line changed differently: conflict surfaces as an
	// error and the working file is untouched.
	dir2, repo2, change2 := chunkRepo(t)
	write(t, dir2, "f.txt", numberedLines(map[int]string{3: "OTHER3"}))
	commitAll(t, dir2, "other")
	repo2 = openRepo(t, dir2)
	_, fp2, err := repo2.CommitFileHunks(ctx, change2, "f.txt")
	if err != nil {
		t.Fatal(err)
	}
	err = repo2.ApplyCommitChunk(ctx, change2, "f.txt", 0, fp2, ChunkApply)
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("conflicting chunk err = %v, want conflict", err)
	}
	if got := readWork(t, dir2, "f.txt"); !strings.Contains(got, "OTHER3\n") ||
		strings.Contains(got, "<<<<<<<") {
		t.Fatalf("conflict touched the file:\n%s", got)
	}
	if _, ok := statusOf(t, repo2, "f.txt"); ok {
		t.Fatal("conflicting chunk left the file dirty/unmerged")
	}
}

func TestCommitFileHunksRefusals(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "hello\n")
	write(t, dir, "bin.dat", "text\n")
	commitAll(t, dir, "base")
	ctx := context.Background()

	runGit(t, dir, "mv", "a.txt", "renamed.txt")
	commitAll(t, dir, "rename")
	repo := openRepo(t, dir)
	if _, _, err := repo.CommitFileHunks(ctx, headOf(t, dir), "renamed.txt"); err == nil ||
		!strings.Contains(err.Error(), "renamed") {
		t.Fatalf("rename err = %v", err)
	}

	if err := os.Chmod(filepath.Join(dir, "renamed.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "mode")
	repo = openRepo(t, dir)
	if _, _, err := repo.CommitFileHunks(ctx, headOf(t, dir), "renamed.txt"); err == nil ||
		!strings.Contains(err.Error(), "mode change") {
		t.Fatalf("mode err = %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2, 0, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "binary")
	repo = openRepo(t, dir)
	if _, _, err := repo.CommitFileHunks(ctx, headOf(t, dir), "bin.dat"); err == nil ||
		!strings.Contains(err.Error(), "binary") {
		t.Fatalf("binary err = %v", err)
	}

	// Pure-deletion chunk has nothing to append.
	write(t, dir, "renamed.txt", "")
	commitAll(t, dir, "empty it")
	repo = openRepo(t, dir)
	hunks, fp, err := repo.CommitFileHunks(ctx, headOf(t, dir), "renamed.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(hunks) != 1 {
		t.Fatalf("deletion hunks = %d, want 1", len(hunks))
	}
	if err := repo.ApplyCommitChunk(ctx, headOf(t, dir), "renamed.txt", 0, fp, ChunkAppend); err == nil ||
		!strings.Contains(err.Error(), "adds no lines") {
		t.Fatalf("append deletion err = %v", err)
	}
}

func TestStagedContentWritePreservesModeAndWorktree(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "run.sh", "#!/bin/sh\necho one\n")
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "base")
	write(t, dir, "run.sh", "#!/bin/sh\necho two\n")
	runGit(t, dir, "add", "run.sh")
	// Worktree moves on past the staged version.
	write(t, dir, "run.sh", "#!/bin/sh\necho three\n")
	repo := openRepo(t, dir)
	ctx := context.Background()

	content, err := repo.StagedContent(ctx, "run.sh")
	if err != nil {
		t.Fatal(err)
	}
	if content != "#!/bin/sh\necho two\n" {
		t.Fatalf("staged content = %q", content)
	}
	if err := repo.WriteStagedContent(ctx, "run.sh",
		"#!/bin/sh\necho staged-edit\n", StagedFingerprint(content)); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.StagedContent(ctx, "run.sh"); err != nil ||
		got != "#!/bin/sh\necho staged-edit\n" {
		t.Fatalf("staged after write = %q, %v", got, err)
	}
	if got := readWork(t, dir, "run.sh"); got != "#!/bin/sh\necho three\n" {
		t.Fatalf("worktree touched: %q", got)
	}
	out, err := repo.runner.Run(ctx, dir, "ls-files", "-s", "--", "run.sh")
	if err != nil || !strings.HasPrefix(string(out), "100755 ") {
		t.Fatalf("index entry = %q, %v, want mode 100755 preserved", out, err)
	}

	// The fingerprint from before the write is now stale.
	if err := repo.WriteStagedContent(ctx, "run.sh", "nope\n",
		StagedFingerprint(content)); !errors.Is(err, ErrDiffChanged) {
		t.Fatalf("stale write err = %v, want ErrDiffChanged", err)
	}
	// Binary replacement content is refused.
	current, _ := repo.StagedContent(ctx, "run.sh")
	if err := repo.WriteStagedContent(ctx, "run.sh", "a\x00b",
		StagedFingerprint(current)); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("binary write err = %v", err)
	}
	// Not in the index at all.
	if _, err := repo.StagedContent(ctx, "ghost.txt"); err == nil ||
		!strings.Contains(err.Error(), "not in the index") {
		t.Fatalf("ghost staged err = %v", err)
	}
}

func TestStagedContentRefusals(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "base\n")
	commitAll(t, dir, "base")
	ctx := context.Background()

	if err := os.Symlink("a.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{1, 0, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "big.bin", "version https://git-lfs.github.com/spec/v1\n"+
		"oid sha256:"+strings.Repeat("a", 64)+"\nsize 123\n")
	runGit(t, dir, "add", "link.txt", "bin.dat", "big.bin")
	repo := openRepo(t, dir)
	for path, want := range map[string]string{
		"link.txt": "symlink",
		"bin.dat":  "binary",
		"big.bin":  "LFS pointer",
	} {
		if _, err := repo.StagedContent(ctx, path); err == nil ||
			!strings.Contains(err.Error(), want) {
			t.Errorf("StagedContent(%s) err = %v, want %q", path, err, want)
		}
	}

	// Unmerged path.
	runGit(t, dir, "commit", "-m", "extras")
	runGit(t, dir, "switch", "-c", "side")
	write(t, dir, "a.txt", "side\n")
	commitAll(t, dir, "side change")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "main\n")
	commitAll(t, dir, "main change")
	cmd := exec.Command("git", "merge", "side")
	cmd.Dir = dir
	_ = cmd.Run() // conflict expected
	repo = openRepo(t, dir)
	if _, err := repo.StagedContent(ctx, "a.txt"); err == nil ||
		!strings.Contains(err.Error(), "unmerged") {
		t.Fatalf("unmerged staged err = %v", err)
	}
	if err := repo.WriteStagedContent(ctx, "a.txt", "x\n", "whatever"); err == nil {
		t.Fatal("write during merge conflict should refuse")
	}
}

func TestCheckIncomingNoFetchAndBehindKnown(t *testing.T) {
	bare, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	runGit(t, two, "push", "origin", "main")
	remoteTip := bareRef(t, bare, "refs/heads/main")

	repo := openRepo(t, one)
	trackingBefore := bareRef(t, one, "refs/remotes/origin/main")
	info, err := repo.CheckIncoming(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasIncoming || info.Diverged || info.BehindKnown != -1 {
		t.Fatalf("info = %+v, want incoming, not diverged, behind unknown", info)
	}
	if info.RemoteHash != remoteTip || info.LocalHash != trackingBefore ||
		info.Upstream != "origin/main" || info.Remote != "origin" || info.Branch != "main" {
		t.Fatalf("info = %+v, want remote tip %s", info, remoteTip)
	}
	if got := bareRef(t, one, "refs/remotes/origin/main"); got != trackingBefore {
		t.Fatalf("CheckIncoming moved the tracking ref: %s -> %s", trackingBefore, got)
	}

	// After a fetch the count is known exactly.
	runGit(t, one, "fetch", "origin")
	info, err = repo.CheckIncoming(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasIncoming || info.BehindKnown != 1 || info.Diverged {
		t.Fatalf("info after fetch = %+v, want behind 1", info)
	}
}

func TestCheckIncomingDivergedAndNoUpstream(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, one, "mine.txt", "mine\n")
	commitAll(t, one, "mine")
	write(t, two, "theirs.txt", "theirs\n")
	commitAll(t, two, "theirs")
	runGit(t, two, "push", "origin", "main")

	repo := openRepo(t, one)
	info, err := repo.CheckIncoming(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasIncoming || !info.Diverged {
		t.Fatalf("info = %+v, want incoming and diverged", info)
	}

	runGit(t, one, "switch", "-c", "feature")
	repo = openRepo(t, one)
	if _, err := repo.CheckIncoming(ctx); err == nil ||
		!strings.Contains(err.Error(), "no upstream") {
		t.Fatalf("no-upstream check err = %v", err)
	}
	if _, err := repo.ResetToRemote(ctx, true); err == nil ||
		!strings.Contains(err.Error(), "no upstream") {
		t.Fatalf("no-upstream reset err = %v", err)
	}
}

func TestResetToRemoteDirtyRefusalAndStashFirst(t *testing.T) {
	bare, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "a.txt", "remote\n")
	commitAll(t, two, "second")
	runGit(t, two, "push", "origin", "main")
	remoteTip := bareRef(t, bare, "refs/heads/main")
	localBefore := headOf(t, one)

	write(t, one, "a.txt", "dirty\n")
	write(t, one, "untracked.txt", "keep me\n")
	repo := openRepo(t, one)

	if _, err := repo.ResetToRemote(ctx, false); err == nil ||
		!strings.Contains(err.Error(), "nothing was discarded") {
		t.Fatalf("dirty reset err = %v", err)
	}
	if headOf(t, one) != localBefore || readWork(t, one, "a.txt") != "dirty\n" {
		t.Fatal("refused reset touched HEAD or the tree")
	}

	stashRef, err := repo.ResetToRemote(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if stashRef != "stash@{0}" {
		t.Fatalf("stashRef = %q, want stash@{0}", stashRef)
	}
	if headOf(t, one) != remoteTip {
		t.Fatalf("HEAD = %s, want remote tip %s", headOf(t, one), remoteTip)
	}
	if got := readWork(t, one, "a.txt"); got != "remote\n" {
		t.Fatalf("a.txt = %q, want remote version", got)
	}
	if _, err := os.Stat(filepath.Join(one, "untracked.txt")); !os.IsNotExist(err) {
		t.Fatal("untracked file should be in the stash, not the tree")
	}
	stashes, err := repo.Stashes(ctx)
	if err != nil || len(stashes) != 1 || !strings.Contains(stashes[0].Message, "reset to origin/main") {
		t.Fatalf("stashes = %+v, %v", stashes, err)
	}
	if changes, err := repo.Status(ctx); err != nil || len(changes) != 0 {
		t.Fatalf("status after reset = %+v, %v, want clean", changes, err)
	}

	// Clean reset takes no stash.
	stashRef, err = repo.ResetToRemote(ctx, true)
	if err != nil || stashRef != "" {
		t.Fatalf("clean reset = %q, %v, want no stash", stashRef, err)
	}
}

// mergeRepo: base, feature f1+f2, main m1, merge, after.
func mergeRepo(t *testing.T) (string, *Repo, map[string]string) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "base.txt", "base\n")
	commitAll(t, dir, "base")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "f1.txt", "f1\n")
	commitAll(t, dir, "f1")
	write(t, dir, "f2.txt", "f2\n")
	commitAll(t, dir, "f2")
	runGit(t, dir, "switch", "main")
	write(t, dir, "m1.txt", "m1\n")
	commitAll(t, dir, "m1")
	runGit(t, dir, "merge", "--no-ff", "-m", "merge feature", "feature")
	write(t, dir, "after.txt", "after\n")
	commitAll(t, dir, "after")
	repo := openRepo(t, dir)
	return dir, repo, hashesBySubject(t, repo)
}

func mergeSteps(h map[string]string, overrides map[string]RebaseStep) []RebaseStep {
	order := []string{"f1", "f2", "m1", "merge feature", "after"}
	steps := make([]RebaseStep, 0, len(order))
	for _, subject := range order {
		step := RebaseStep{Hash: h[subject], Action: RebasePick}
		if override, ok := overrides[subject]; ok {
			step.Action = override.Action
			step.Message = override.Message
		}
		steps = append(steps, step)
	}
	return steps
}

func mergeCommitOf(t *testing.T, repo *Repo, subject string) Commit {
	t.Helper()
	commits, err := repo.Log(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range commits {
		if c.Subject == subject {
			return c
		}
	}
	t.Fatalf("no commit %q in log", subject)
	return Commit{}
}

func TestInteractiveRebaseMergesRewordAndDrop(t *testing.T) {
	dir, repo, h := mergeRepo(t)
	ctx := context.Background()
	plan := RebasePlan{
		Base: h["base"],
		Steps: mergeSteps(h, map[string]RebaseStep{
			"f1": {Action: RebaseReword, Message: "f1 reworded"},
			"m1": {Action: RebaseDrop},
		}),
	}
	if err := repo.InteractiveRebaseMerges(ctx, plan); err != nil {
		t.Fatal(err)
	}
	merge := mergeCommitOf(t, repo, "merge feature")
	if len(merge.Parents) != 2 {
		t.Fatalf("merge parents = %v, want 2 (topology preserved)", merge.Parents)
	}
	mergeCommitOf(t, repo, "f1 reworded")
	mergeCommitOf(t, repo, "f2")
	mergeCommitOf(t, repo, "after")
	for _, name := range []string{"f1.txt", "f2.txt", "after.txt", "base.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s missing after rebase: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "m1.txt")); !os.IsNotExist(err) {
		t.Error("m1.txt should be dropped with its commit")
	}
	if op, err := repo.OperationState(ctx); err != nil || op != OpNone {
		t.Fatalf("operation state = %v, %v, want none", op, err)
	}
}

func TestInteractiveRebaseMergesRootRangeAndReorder(t *testing.T) {
	_, repo, h := mergeRepo(t)
	ctx := context.Background()
	// Root range: base is inside the range and is the fork
	// point of the feature segment. f2/f1 swap within their
	// segment.
	steps := []RebaseStep{
		{Hash: h["base"], Action: RebaseReword, Message: "base reworded"},
		{Hash: h["f2"], Action: RebasePick},
		{Hash: h["f1"], Action: RebasePick},
		{Hash: h["m1"], Action: RebasePick},
		{Hash: h["merge feature"], Action: RebasePick},
		{Hash: h["after"], Action: RebasePick},
	}
	if err := repo.InteractiveRebaseMerges(ctx, RebasePlan{Steps: steps}); err != nil {
		t.Fatal(err)
	}
	merge := mergeCommitOf(t, repo, "merge feature")
	if len(merge.Parents) != 2 {
		t.Fatalf("merge parents = %v, want 2", merge.Parents)
	}
	mergeCommitOf(t, repo, "base reworded")
	out, err := repo.runner.Run(ctx, repo.Root,
		"log", "--reverse", "--topo-order", "--format=%s", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	subjects := strings.Split(strings.TrimSpace(string(out)), "\n")
	index := map[string]int{}
	for i, s := range subjects {
		index[s] = i
	}
	if index["f2"] > index["f1"] {
		t.Fatalf("segment reorder not honoured: %v", subjects)
	}
}

func TestInteractiveRebaseMergesParentOutsideRange(t *testing.T) {
	dir, repo, h := mergeRepo(t)
	ctx := context.Background()
	// Base is m1, so the range is m1..HEAD: f1/f2 are in it
	// (they are not ancestors of m1) and their segment forks
	// from base, which is outside the range.
	plan := RebasePlan{
		Base: h["m1"],
		Steps: []RebaseStep{
			{Hash: h["f1"], Action: RebasePick},
			{Hash: h["f2"], Action: RebasePick},
			{Hash: h["merge feature"], Action: RebasePick},
			{Hash: h["after"], Action: RebaseReword, Message: "after reworded"},
		},
	}
	if err := repo.InteractiveRebaseMerges(ctx, plan); err != nil {
		t.Fatal(err)
	}
	merge := mergeCommitOf(t, repo, "merge feature")
	if len(merge.Parents) != 2 {
		t.Fatalf("merge parents = %v, want 2", merge.Parents)
	}
	mergeCommitOf(t, repo, "after reworded")
	if got := readWork(t, dir, "f2.txt"); got != "f2\n" {
		t.Fatalf("f2.txt = %q", got)
	}

	// A merge whose second parent is already an ancestor of
	// the base merges that original commit directly; its
	// history is not replayed.
	dir2, repo2, h2 := mergeRepo(t)
	out, err := repo2.runner.Run(ctx, dir2, "commit-tree",
		h2["after"]+"^{tree}", "-p", h2["after"], "-p", h2["f2"],
		"-m", "merge again")
	if err != nil {
		t.Fatal(err)
	}
	mergeAgain := strings.TrimSpace(string(out))
	runGit(t, dir2, "reset", "--hard", mergeAgain)
	write(t, dir2, "after2.txt", "after2\n")
	commitAll(t, dir2, "after2")
	repo2 = openRepo(t, dir2)
	plan = RebasePlan{
		Base: h2["after"],
		Steps: []RebaseStep{
			{Hash: mergeAgain, Action: RebasePick},
			{Hash: headOf(t, dir2), Action: RebaseReword, Message: "after2 reworded"},
		},
	}
	if err := repo2.InteractiveRebaseMerges(ctx, plan); err != nil {
		t.Fatal(err)
	}
	merge = mergeCommitOf(t, repo2, "merge again")
	if len(merge.Parents) != 2 || merge.Parents[1] != h2["f2"] {
		t.Fatalf("merge again parents = %v, want [after f2=%s]", merge.Parents, h2["f2"])
	}
	mergeCommitOf(t, repo2, "after2 reworded")
}

func TestInteractiveRebaseMergesRefusals(t *testing.T) {
	dir, repo, h := mergeRepo(t)
	ctx := context.Background()
	cases := []struct {
		name string
		plan RebasePlan
		want string
	}{
		{
			name: "squash across merge",
			plan: RebasePlan{Base: h["base"], Steps: mergeSteps(h, map[string]RebaseStep{
				"after": {Action: RebaseSquash},
			})},
			want: "not supported when the rebase keeps merges",
		},
		{
			name: "drop merge",
			plan: RebasePlan{Base: h["base"], Steps: mergeSteps(h, map[string]RebaseStep{
				"merge feature": {Action: RebaseDrop},
			})},
			want: "cannot be dropped",
		},
		{
			name: "reword merge",
			plan: RebasePlan{Base: h["base"], Steps: mergeSteps(h, map[string]RebaseStep{
				"merge feature": {Action: RebaseReword, Message: "new merge message"},
			})},
			want: "cannot be reworded",
		},
		{
			name: "move across merge",
			plan: RebasePlan{Base: h["base"], Steps: []RebaseStep{
				{Hash: h["f1"], Action: RebasePick},
				{Hash: h["merge feature"], Action: RebasePick},
				{Hash: h["f2"], Action: RebasePick},
				{Hash: h["m1"], Action: RebasePick},
				{Hash: h["after"], Action: RebasePick},
			}},
			want: "cannot move after merge",
		},
		{
			name: "autosquash",
			plan: RebasePlan{Base: h["base"], Autosquash: true, Steps: mergeSteps(h, nil)},
			want: "autosquash is not supported",
		},
		{
			name: "update refs",
			plan: RebasePlan{Base: h["base"], UpdateRefs: true, Steps: mergeSteps(h, nil)},
			want: "update-refs is not supported",
		},
	}
	for _, tc := range cases {
		if err := repo.InteractiveRebaseMerges(ctx, tc.plan); err == nil ||
			!strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	if headOf(t, dir) != h["after"] {
		t.Fatal("refused rebases moved HEAD")
	}

	// Dirty tracked tree refuses, nothing stashed.
	write(t, dir, "after.txt", "dirty\n")
	plan := RebasePlan{Base: h["base"], Steps: mergeSteps(h, nil)}
	if err := repo.InteractiveRebaseMerges(ctx, plan); err == nil ||
		!strings.Contains(err.Error(), "nothing was stashed") {
		t.Fatalf("dirty rebase err = %v", err)
	}
}

func TestInteractiveRebaseMergesOctopusRefused(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "base.txt", "base\n")
	commitAll(t, dir, "base")
	for _, branch := range []string{"b1", "b2"} {
		runGit(t, dir, "switch", "-c", branch, "main")
		write(t, dir, branch+".txt", branch+"\n")
		commitAll(t, dir, branch+" commit")
		runGit(t, dir, "switch", "main")
	}
	write(t, dir, "m.txt", "m\n")
	commitAll(t, dir, "main commit")
	runGit(t, dir, "merge", "-m", "octopus", "b1", "b2")
	repo := openRepo(t, dir)
	h := hashesBySubject(t, repo)
	plan := RebasePlan{
		Base: h["base"],
		Steps: []RebaseStep{
			{Hash: h["b1 commit"], Action: RebasePick},
			{Hash: h["b2 commit"], Action: RebasePick},
			{Hash: h["main commit"], Action: RebasePick},
			{Hash: h["octopus"], Action: RebasePick},
		},
	}
	if err := repo.InteractiveRebaseMerges(context.Background(), plan); err == nil ||
		!strings.Contains(err.Error(), "octopus") {
		t.Fatalf("octopus err = %v", err)
	}
}

func TestInteractiveRebaseMergesOntoAndNestedMerge(t *testing.T) {
	ctx := context.Background()

	// Onto: replay the whole merge structure onto a new base.
	dir, repo, h := mergeRepo(t)
	runGit(t, dir, "switch", "-c", "onto-base", h["base"])
	write(t, dir, "onto.txt", "onto\n")
	commitAll(t, dir, "onto base")
	onto := headOf(t, dir)
	runGit(t, dir, "switch", "main")
	repo = openRepo(t, dir)
	plan := RebasePlan{Base: h["base"], Onto: onto, Steps: mergeSteps(h, nil)}
	if err := repo.InteractiveRebaseMerges(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if merge := mergeCommitOf(t, repo, "merge feature"); len(merge.Parents) != 2 {
		t.Fatalf("merge parents = %v, want 2", merge.Parents)
	}
	for _, name := range []string{"onto.txt", "f1.txt", "m1.txt", "after.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s missing after onto rebase: %v", name, err)
		}
	}

	// Nested merge: the feature segment itself contains a merge.
	dir2 := initRepo(t)
	write(t, dir2, "base.txt", "base\n")
	commitAll(t, dir2, "base")
	runGit(t, dir2, "switch", "-c", "sub")
	write(t, dir2, "s1.txt", "s1\n")
	commitAll(t, dir2, "s1")
	runGit(t, dir2, "switch", "-c", "feature", "main")
	write(t, dir2, "f1.txt", "f1\n")
	commitAll(t, dir2, "f1")
	runGit(t, dir2, "merge", "--no-ff", "-m", "merge sub", "sub")
	runGit(t, dir2, "switch", "main")
	write(t, dir2, "m1.txt", "m1\n")
	commitAll(t, dir2, "m1")
	runGit(t, dir2, "merge", "--no-ff", "-m", "merge feature", "feature")
	write(t, dir2, "after.txt", "after\n")
	commitAll(t, dir2, "after")
	repo2 := openRepo(t, dir2)
	h2 := hashesBySubject(t, repo2)
	plan = RebasePlan{
		Base: h2["base"],
		Steps: []RebaseStep{
			{Hash: h2["s1"], Action: RebaseReword, Message: "s1 reworded"},
			{Hash: h2["f1"], Action: RebasePick},
			{Hash: h2["merge sub"], Action: RebasePick},
			{Hash: h2["m1"], Action: RebasePick},
			{Hash: h2["merge feature"], Action: RebasePick},
			{Hash: h2["after"], Action: RebasePick},
		},
	}
	if err := repo2.InteractiveRebaseMerges(ctx, plan); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"merge sub", "merge feature"} {
		if merge := mergeCommitOf(t, repo2, subject); len(merge.Parents) != 2 {
			t.Fatalf("%s parents = %v, want 2", subject, merge.Parents)
		}
	}
	mergeCommitOf(t, repo2, "s1 reworded")
	for _, name := range []string{"s1.txt", "f1.txt", "m1.txt", "after.txt"} {
		if _, err := os.Stat(filepath.Join(dir2, name)); err != nil {
			t.Errorf("%s missing after nested rebase: %v", name, err)
		}
	}
}

func TestCheckIncomingLocalUpstream(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "other")
	write(t, dir, "b.txt", "two\n")
	commitAll(t, dir, "second")
	otherTip := headOf(t, dir)
	runGit(t, dir, "switch", "main")
	runGit(t, dir, "branch", "--set-upstream-to=other", "main")
	repo := openRepo(t, dir)
	ctx := context.Background()

	info, err := repo.CheckIncoming(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasIncoming || info.RemoteHash != otherTip || info.BehindKnown != 1 {
		t.Fatalf("info = %+v, want incoming 1 from local other", info)
	}
	stashRef, err := repo.ResetToRemote(ctx, false)
	if err != nil || stashRef != "" {
		t.Fatalf("reset to local upstream = %q, %v", stashRef, err)
	}
	if headOf(t, dir) != otherTip {
		t.Fatal("HEAD did not move to the local upstream tip")
	}
}

func TestCommitChunkDeletedFileApply(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "gone.txt", "bye\n")
	write(t, dir, "keep.txt", "keep\n")
	commitAll(t, dir, "base")
	runGit(t, dir, "rm", "-q", "gone.txt")
	commitAll(t, dir, "delete gone")
	repo := openRepo(t, dir)
	ctx := context.Background()
	hunks, fp, err := repo.CommitFileHunks(ctx, headOf(t, dir), "gone.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(hunks) != 1 {
		t.Fatalf("deletion hunks = %d, want 1", len(hunks))
	}
	// The file reappears in the working tree; applying the
	// deletion chunk removes it again, unstaged.
	write(t, dir, "gone.txt", "bye\n")
	if err := repo.ApplyCommitChunk(ctx, headOf(t, dir), "gone.txt", 0, fp, ChunkApply); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "gone.txt")); !os.IsNotExist(err) {
		t.Fatal("gone.txt should be removed by the deletion chunk")
	}
}
