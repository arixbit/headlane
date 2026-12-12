package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// logRepo: main with first/second, feature branched from first with
// its own commit, back on main, clean tree.
func logRepo(t *testing.T) (dir string, repo *Repo, first, second, feature Commit) {
	t.Helper()
	dir = initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	write(t, dir, "a.txt", "one\ntwo\n")
	commitAll(t, dir, "second")
	runGit(t, dir, "switch", "-c", "feature", "HEAD~1")
	write(t, dir, "f.txt", "feature\n")
	commitAll(t, dir, "feature commit")
	runGit(t, dir, "switch", "main")
	repo = openRepo(t, dir)
	commits, err := repo.Log(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range commits {
		switch c.Subject {
		case "first":
			first = c
		case "second":
			second = c
		case "feature commit":
			feature = c
		}
	}
	if first.Hash == "" || second.Hash == "" || feature.Hash == "" {
		t.Fatalf("commits = %+v", commits)
	}
	return dir, repo, first, second, feature
}

func headSubject(t *testing.T, repo *Repo) string {
	t.Helper()
	commits, err := repo.Log(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range commits {
		if c.Hash == repo.Head {
			return c.Subject
		}
	}
	t.Fatalf("HEAD %s not in log", repo.Head)
	return ""
}

func TestCheckoutRevisionDetachesAndRefusesDirty(t *testing.T) {
	dir, repo, first, _, _ := logRepo(t)
	ctx := context.Background()
	if err := repo.CheckoutRevision(ctx, first.Hash); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "" || repo.Head != first.Hash {
		t.Errorf("branch=%q head=%s, want detached at first", repo.Branch, repo.Head)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one\n" {
		t.Errorf("a.txt = %q, want first version", data)
	}
	// Dirty change that the switch would overwrite: git refuses
	// verbatim, HEAD and the edit both stay.
	write(t, dir, "a.txt", "dirty\n")
	second := ""
	commits, _ := repo.Log(ctx, 0)
	for _, c := range commits {
		if c.Subject == "second" {
			second = c.Hash
		}
	}
	if err := repo.CheckoutRevision(ctx, second); err == nil {
		t.Fatal("dirty checkout should be refused by git")
	}
	if repo.Head != first.Hash {
		t.Errorf("head moved on refused checkout: %s", repo.Head)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "dirty\n" {
		t.Errorf("dirty edit lost: %q", data)
	}
	if err := repo.CheckoutRevision(ctx, "--force"); err == nil {
		t.Error("flag-like hash accepted")
	}
}

func TestCreateTagLightweightAnnotatedDuplicate(t *testing.T) {
	_, repo, first, _, _ := logRepo(t)
	ctx := context.Background()
	if err := repo.CreateTag(ctx, "v1", first.Hash, ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateTag(ctx, "v2", first.Hash, "release two"); err != nil {
		t.Fatal(err)
	}
	out, err := repo.runner.Run(ctx, repo.Root, "cat-file", "-t", "v1")
	if err != nil || strings.TrimSpace(string(out)) != "commit" {
		t.Errorf("v1 type = %q err=%v, want lightweight (commit)", out, err)
	}
	out, err = repo.runner.Run(ctx, repo.Root, "cat-file", "-t", "v2")
	if err != nil || strings.TrimSpace(string(out)) != "tag" {
		t.Errorf("v2 type = %q err=%v, want annotated (tag)", out, err)
	}
	if err := repo.CreateTag(ctx, "v1", first.Hash, ""); err == nil {
		t.Error("duplicate tag accepted")
	}
	if err := repo.CreateTag(ctx, "-f", first.Hash, ""); err == nil {
		t.Error("flag-like tag name accepted")
	}
	if err := repo.CreateTag(ctx, "bad..name", first.Hash, ""); err == nil {
		t.Error("invalid tag name accepted")
	}
}

func TestCherryPickCleanMultiOrder(t *testing.T) {
	dir, repo, _, _, feature := logRepo(t)
	ctx := context.Background()
	// One more feature commit, then pick both oldest-first.
	runGit(t, dir, "switch", "feature")
	write(t, dir, "g.txt", "g\n")
	commitAll(t, dir, "feature two")
	runGit(t, dir, "switch", "main")
	repo = openRepo(t, dir)
	commits, _ := repo.Log(ctx, 0)
	var two Commit
	for _, c := range commits {
		if c.Subject == "feature two" {
			two = c
		}
	}
	if err := repo.CherryPick(ctx, []Commit{feature, two}, 0); err != nil {
		t.Fatal(err)
	}
	if got := headSubject(t, repo); got != "feature two" {
		t.Errorf("HEAD subject = %q, want feature two (oldest applied first)", got)
	}
	for _, f := range []string{"f.txt", "g.txt"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s missing after cherry-pick", f)
		}
	}
}

func TestCherryPickConflictAbortAndContinue(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "base\n")
	commitAll(t, dir, "first")
	write(t, dir, "a.txt", "main\n")
	commitAll(t, dir, "main change")
	runGit(t, dir, "switch", "-c", "feature", "HEAD~1")
	write(t, dir, "a.txt", "feature\n")
	commitAll(t, dir, "feature change")
	runGit(t, dir, "switch", "main")
	repo := openRepo(t, dir)
	ctx := context.Background()
	var feature Commit
	commits, _ := repo.Log(ctx, 0)
	for _, c := range commits {
		if c.Subject == "feature change" {
			feature = c
		}
	}

	// Conflict: state visible, abort restores main exactly.
	if err := repo.CherryPick(ctx, []Commit{feature}, 0); err == nil {
		t.Fatal("conflicting cherry-pick should error")
	}
	op, err := repo.OperationState(ctx)
	if err != nil || op != OpCherryPick {
		t.Fatalf("op = %q err=%v, want cherry-pick", op, err)
	}
	// Other operations refuse while it is in progress.
	if err := repo.ResetTo(ctx, feature.Hash, ResetHard); err == nil {
		t.Error("reset during cherry-pick accepted")
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("op after abort = %q", op)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "main\n" || headSubject(t, repo) != "main change" {
		t.Errorf("after abort a.txt=%q head=%q, want main restored", data, headSubject(t, repo))
	}

	// Again, resolve by hand, mark resolved, Continue lands it.
	if err := repo.CherryPick(ctx, []Commit{feature}, 0); err == nil {
		t.Fatal("conflicting cherry-pick should error")
	}
	write(t, dir, "a.txt", "resolved\n")
	c, ok := statusOf(t, repo, "a.txt")
	if !ok || !c.Conflicted() {
		t.Fatalf("a.txt status = %+v, want conflicted", c)
	}
	if err := repo.ContinueOperation(ctx); err == nil {
		t.Error("continue with unresolved conflict accepted")
	}
	if err := repo.Stage(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := repo.ContinueOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("op after continue = %q", op)
	}
	if got := headSubject(t, repo); got != "feature change" {
		t.Errorf("HEAD = %q, want picked commit", got)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "resolved\n" {
		t.Errorf("a.txt = %q, want resolved content", data)
	}
}

func TestCherryPickMergeNeedsMainline(t *testing.T) {
	dir, repo, _, _, _ := logRepo(t)
	ctx := context.Background()
	runGit(t, dir, "merge", "--no-edit", "feature")
	repo = openRepo(t, dir)
	commits, _ := repo.Log(ctx, 0)
	merge := commits[0]
	if len(merge.Parents) != 2 {
		t.Fatalf("HEAD parents = %v, want merge", merge.Parents)
	}
	runGit(t, dir, "switch", "-c", "other", merge.Parents[0])
	repo = openRepo(t, dir)
	if err := repo.CherryPick(ctx, []Commit{merge}, 0); !errors.Is(err, ErrMergeNeedsMainline) {
		t.Fatalf("err = %v, want ErrMergeNeedsMainline", err)
	}
	if err := repo.CherryPick(ctx, []Commit{merge}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "f.txt")); err != nil {
		t.Error("merge cherry-pick (mainline 1) should bring f.txt")
	}
}

func TestRevertCleanAndConflict(t *testing.T) {
	dir, repo, _, second, _ := logRepo(t)
	ctx := context.Background()
	if err := repo.Revert(ctx, []Commit{second}, 0); err != nil {
		t.Fatal(err)
	}
	if got := headSubject(t, repo); got != `Revert "second"` {
		t.Errorf("HEAD = %q, want revert commit", got)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one\n" {
		t.Errorf("a.txt = %q, want reverted to first", data)
	}

	// Conflicting revert: edit the same line after, revert the edit.
	write(t, dir, "a.txt", "one\nthree\n")
	commitAll(t, dir, "third")
	repo = openRepo(t, dir)
	commits, _ := repo.Log(ctx, 0)
	var third Commit
	for _, c := range commits {
		if c.Subject == "third" {
			third = c
		}
	}
	write(t, dir, "a.txt", "one\nfour\n")
	commitAll(t, dir, "fourth")
	repo = openRepo(t, dir)
	if err := repo.Revert(ctx, []Commit{third}, 0); err == nil {
		t.Fatal("conflicting revert should error")
	}
	op, err := repo.OperationState(ctx)
	if err != nil || op != OpRevert {
		t.Fatalf("op = %q err=%v, want revert", op, err)
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one\nfour\n" {
		t.Errorf("a.txt = %q after revert abort, want fourth intact", data)
	}
}

func TestResetModes(t *testing.T) {
	dir, repo, first, second, _ := logRepo(t)
	ctx := context.Background()

	preview, err := repo.ResetPreview(ctx, first.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if preview.CommitsLeaving != 1 || !preview.Ancestor || preview.TrackedChanges != 0 {
		t.Errorf("preview = %+v, want 1 leaving, ancestor, clean", preview)
	}

	// Soft: branch moves, second's change stays staged.
	if err := repo.ResetTo(ctx, first.Hash, ResetSoft); err != nil {
		t.Fatal(err)
	}
	if repo.Head != first.Hash {
		t.Errorf("head = %s, want first", repo.Head)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || !c.Staged() {
		t.Errorf("after soft a.txt = %+v ok=%v, want staged", c, ok)
	}
	// Back to second, then Mixed: unstaged, file untouched.
	runGit(t, dir, "reset", "-q", "--hard", second.Hash)
	repo = openRepo(t, dir)
	if err := repo.ResetTo(ctx, first.Hash, ResetMixed); err != nil {
		t.Fatal(err)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || c.Staged() || c.Worktree != 'M' {
		t.Errorf("after mixed a.txt = %+v, want unstaged modification", c)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one\ntwo\n" {
		t.Errorf("mixed touched the file: %q", data)
	}
	// Hard: tracked changes discarded, untracked survive.
	write(t, dir, "keep.txt", "untracked\n")
	if err := repo.ResetTo(ctx, first.Hash, ResetHard); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one\n" {
		t.Errorf("after hard a.txt = %q, want first", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.txt")); err != nil {
		t.Error("hard reset deleted an untracked file")
	}
	if c, ok := statusOf(t, repo, "a.txt"); ok {
		t.Errorf("after hard a.txt still changed: %+v", c)
	}
	// Keep: refuses to overwrite a dirty file, dirty edit intact.
	runGit(t, dir, "reset", "-q", "--hard", second.Hash)
	repo = openRepo(t, dir)
	write(t, dir, "a.txt", "dirty\n")
	if err := repo.ResetTo(ctx, first.Hash, ResetKeep); err == nil {
		t.Fatal("keep reset over dirty file should be refused by git")
	}
	data, _ = os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "dirty\n" || repo.Head != second.Hash {
		t.Errorf("keep refusal moved something: a.txt=%q head=%s", data, repo.Head)
	}
	if err := repo.ResetTo(ctx, first.Hash, ResetMode("bogus")); err == nil {
		t.Error("bogus reset mode accepted")
	}
}

func TestResetRefusedDuringMerge(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "base\n")
	commitAll(t, dir, "first")
	write(t, dir, "a.txt", "main\n")
	commitAll(t, dir, "main change")
	runGit(t, dir, "switch", "-c", "feature", "HEAD~1")
	write(t, dir, "a.txt", "feature\n")
	commitAll(t, dir, "feature change")
	runGit(t, dir, "switch", "main")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if err := repo.MergeBranch(ctx, "feature"); err == nil {
		t.Fatal("conflicting merge should error")
	}
	commits, _ := repo.Log(ctx, 0)
	if err := repo.ResetTo(ctx, commits[len(commits)-1].Hash, ResetHard); err == nil ||
		!strings.Contains(err.Error(), "merge is in progress") {
		t.Errorf("reset during merge err = %v, want refusal naming merge", err)
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAmendMessageKeepsStagedOut(t *testing.T) {
	dir, repo, _, second, _ := logRepo(t)
	ctx := context.Background()
	write(t, dir, "staged.txt", "staged\n")
	runGit(t, dir, "add", "staged.txt")
	hash, err := repo.AmendMessage(ctx, "second, reworded\n\nnew body")
	if err != nil {
		t.Fatal(err)
	}
	if hash == second.Hash || repo.Head != hash {
		t.Errorf("head = %s, want new amended hash", repo.Head)
	}
	if got := headSubject(t, repo); got != "second, reworded" {
		t.Errorf("subject = %q", got)
	}
	// The staged file is still staged, not swept into the amend.
	if c, ok := statusOf(t, repo, "staged.txt"); !ok || !c.Staged() {
		t.Errorf("staged.txt = %+v ok=%v, want still staged", c, ok)
	}
	files, err := repo.CommitFiles(ctx, Commit{Hash: hash, Parents: []string{second.Parents[0]}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Path == "staged.txt" {
			t.Error("amend swept the staged file into the commit")
		}
	}
	if _, err := repo.AmendMessage(ctx, "  "); !errors.Is(err, ErrEmptyMessage) {
		t.Errorf("empty amend err = %v", err)
	}
}

func TestCompareFilesWithLocal(t *testing.T) {
	dir, repo, first, _, _ := logRepo(t)
	ctx := context.Background()
	// Local: modify a.txt, delete nothing, add untracked.
	write(t, dir, "a.txt", "one\ntwo\nthree\n")
	write(t, dir, "new.txt", "n1\nn2\n")
	files, err := repo.CompareFiles(ctx, first.Hash)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]FileChange{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	if f := byPath["a.txt"]; f.Added != 2 || f.Deleted != 0 {
		t.Errorf("a.txt compare = %+v, want +2 −0 vs first", f)
	}
	if f := byPath["new.txt"]; f.Added != 2 {
		t.Errorf("new.txt compare = %+v, want untracked +2", f)
	}
	content, ok, err := repo.WorktreeFile("a.txt")
	if err != nil || !ok || !strings.Contains(content, "three") {
		t.Errorf("WorktreeFile = %q ok=%v err=%v", content, ok, err)
	}
	if _, ok, err := repo.WorktreeFile("gone.txt"); err != nil || ok {
		t.Errorf("WorktreeFile missing = ok=%v err=%v, want ok=false", ok, err)
	}
}
