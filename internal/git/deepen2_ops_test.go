package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRenamePathTrackedStagedUntrackedAndDir(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "a\n")
	write(t, dir, "pkg/b.txt", "b\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	// Tracked: git mv stages the rename.
	if err := repo.RenamePath(ctx, "a.txt", "sub/a2.txt"); err != nil {
		t.Fatal(err)
	}
	if c, ok := statusOf(t, repo, "sub/a2.txt"); !ok || c.Index != 'R' || c.OrigPath != "a.txt" {
		t.Fatalf("renamed status = %+v ok=%v", c, ok)
	}
	// Renaming the staged rename's target again keeps one rename.
	if err := repo.RenamePath(ctx, "sub/a2.txt", "a3.txt"); err != nil {
		t.Fatal(err)
	}
	if c, ok := statusOf(t, repo, "a3.txt"); !ok || c.Index != 'R' || c.OrigPath != "a.txt" {
		t.Fatalf("re-renamed status = %+v ok=%v", c, ok)
	}
	runGit(t, dir, "commit", "-m", "rename")

	// Untracked: plain move, nothing staged.
	write(t, dir, "loose.txt", "loose\n")
	if err := repo.RenamePath(ctx, "loose.txt", "loose2.txt"); err != nil {
		t.Fatal(err)
	}
	if c, ok := statusOf(t, repo, "loose2.txt"); !ok || !c.Untracked() {
		t.Fatalf("untracked rename status = %+v ok=%v", c, ok)
	}

	// Mixed directory: tracked staged, untracked travels along.
	write(t, dir, "pkg/untracked.txt", "u\n")
	if err := repo.RenamePath(ctx, "pkg", "pkg2"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "pkg2/untracked.txt"); got != "u\n" {
		t.Fatalf("untracked in moved dir = %q", got)
	}
	if c, ok := statusOf(t, repo, "pkg2/b.txt"); !ok || c.Index != 'R' {
		t.Fatalf("moved tracked status = %+v ok=%v", c, ok)
	}
}

func TestRenamePathRefusals(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "a\n")
	write(t, dir, "b.txt", "b\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	for _, tc := range []struct{ old, new string }{
		{"a.txt", "b.txt"},       // overwrite
		{"a.txt", "a.txt"},       // same name
		{"a.txt", "../escape"},   // escaping
		{"a.txt", "/abs"},        // absolute
		{"a.txt", ".git/x"},      // .git
		{"missing.txt", "c.txt"}, // missing source
		{"a.txt", "a.txt/child"}, // into itself (file form)
		{"../a.txt", "c.txt"},    // escaping source
	} {
		if err := repo.RenamePath(ctx, tc.old, tc.new); err == nil {
			t.Fatalf("RenamePath(%q, %q) succeeded, want refusal", tc.old, tc.new)
		}
	}
	if got := readFile(t, dir, "a.txt"); got != "a\n" {
		t.Fatalf("a.txt after refusals = %q", got)
	}
	// A symlink parent must not carry a rename outside.
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := repo.RenamePath(ctx, "a.txt", "link/a.txt"); err == nil {
		t.Fatal("rename through symlink parent succeeded")
	}
}

func TestDeletePathTrackedUntrackedStagedNewAndDirs(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "a\n")
	write(t, dir, "pkg/b.txt", "b\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	// Tracked file: deletion staged, file gone.
	if err := repo.DeletePath(ctx, "a.txt", false); err != nil {
		t.Fatal(err)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || c.Index != 'D' {
		t.Fatalf("deleted tracked status = %+v ok=%v", c, ok)
	}
	runGit(t, dir, "commit", "-m", "delete a")

	// Untracked file: removed from disk.
	write(t, dir, "loose.txt", "x\n")
	if err := repo.DeletePath(ctx, "loose.txt", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "loose.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("loose.txt still there: %v", err)
	}

	// Staged-new file: index and tree both cleared.
	write(t, dir, "staged.txt", "s\n")
	runGit(t, dir, "add", "staged.txt")
	if err := repo.DeletePath(ctx, "staged.txt", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := statusOf(t, repo, "staged.txt"); ok {
		t.Fatal("staged.txt still in status")
	}

	// Directory with tracked files refuses without recursive,
	// then a mixed recursive delete stages tracked and removes
	// the untracked remainder.
	write(t, dir, "pkg/untracked.txt", "u\n")
	if err := repo.DeletePath(ctx, "pkg", false); err == nil {
		t.Fatal("non-recursive dir delete succeeded")
	}
	if err := repo.DeletePath(ctx, "pkg", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "pkg")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pkg still there: %v", err)
	}
	if c, ok := statusOf(t, repo, "pkg/b.txt"); !ok || c.Index != 'D' {
		t.Fatalf("deleted dir tracked status = %+v ok=%v", c, ok)
	}

	// Modified tracked file: git rm's refusal stands, file kept.
	write(t, dir, "m.txt", "one\n")
	commitAll(t, dir, "add m")
	write(t, dir, "m.txt", "two\n")
	if err := repo.DeletePath(ctx, "m.txt", false); err == nil {
		t.Fatal("delete of modified tracked file succeeded")
	}
	if got := readFile(t, dir, "m.txt"); got != "two\n" {
		t.Fatalf("m.txt = %q after refused delete", got)
	}
	if err := repo.DeletePath(ctx, "missing.txt", false); err == nil {
		t.Fatal("delete of missing path succeeded")
	}
	if err := repo.DeletePath(ctx, "../outside", true); err == nil {
		t.Fatal("escaping delete succeeded")
	}
}

func TestNewFileFolderAndExternalEditor(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "hello\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	if err := repo.NewFile("docs/note.txt"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "docs/note.txt"); got != "" {
		t.Fatalf("new file content = %q", got)
	}
	if err := repo.NewFile("docs/note.txt"); err == nil {
		t.Fatal("NewFile over existing succeeded")
	}
	if err := repo.NewFile("a.txt"); err == nil {
		t.Fatal("NewFile over tracked succeeded (truncation risk)")
	}
	if err := repo.NewFolder("docs/sub"); err != nil {
		t.Fatal(err)
	}
	if err := repo.NewFolder("docs/sub"); err == nil {
		t.Fatal("NewFolder over existing succeeded")
	}
	if err := repo.NewFile("../escape.txt"); err == nil {
		t.Fatal("escaping NewFile succeeded")
	}
	if err := repo.NewFolder(".git/hooks/x"); err == nil {
		t.Fatal("NewFolder inside .git succeeded")
	}

	if runtime.GOOS == "windows" {
		return
	}
	// {file} placeholder, no shell: cp copies the opened file.
	mark := filepath.Join(t.TempDir(), "opened.txt")
	if err := repo.OpenInExternalEditor("cp {file} "+mark, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if got := waitForFile(t, mark); got != "hello\n" {
		t.Fatalf("editor placeholder opened %q", got)
	}
	// No placeholder: the path is appended.
	script := filepath.Join(t.TempDir(), "editor.sh")
	mark2 := filepath.Join(t.TempDir(), "opened2.txt")
	body := "#!/bin/sh\ncp \"$1\" " + mark2 + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := repo.OpenInExternalEditor(script, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if got := waitForFile(t, mark2); got != "hello\n" {
		t.Fatalf("editor append opened %q", got)
	}
	if err := repo.OpenInExternalEditor("", "a.txt"); err == nil {
		t.Fatal("empty editor command succeeded")
	}
	if err := repo.OpenInExternalEditor("cp {file} "+mark, "missing.txt"); err == nil {
		t.Fatal("editor on missing file succeeded")
	}
	if err := repo.OpenInExternalEditor("no-such-editor-binary-xyz {file}", "a.txt"); err == nil {
		t.Fatal("missing editor binary succeeded")
	}
}

// syncWrite writes a file and pins its modification time.
func syncWrite(t *testing.T, root, rel, content string, mtime time.Time) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(full, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func syncActionsByRel(plan SyncPlan) map[string]SyncAction {
	byRel := map[string]SyncAction{}
	for _, a := range plan.Actions {
		byRel[a.Rel] = a
	}
	return byRel
}

func TestFolderSyncPlanAndApply(t *testing.T) {
	left, right := t.TempDir(), t.TempDir()
	old := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	newer := old.Add(time.Hour)

	syncWrite(t, left, "same.txt", "same\n", old)
	syncWrite(t, right, "same.txt", "same\n", newer) // same content: no action
	syncWrite(t, left, "only-left.txt", "L\n", old)
	syncWrite(t, right, "only-right.txt", "R\n", old)
	syncWrite(t, left, "left-newer.txt", "new\n", newer)
	syncWrite(t, right, "left-newer.txt", "old\n", old)
	syncWrite(t, left, "right-newer.txt", "old\n", old)
	syncWrite(t, right, "right-newer.txt", "new\n", newer)
	syncWrite(t, left, "clash.txt", "left\n", old)
	syncWrite(t, right, "clash.txt", "right\n", old) // equal mtime, diff content
	if err := os.MkdirAll(filepath.Join(left, "empty-left"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(right, "empty-right"), 0o755); err != nil {
		t.Fatal(err)
	}
	syncWrite(t, left, "shape", "file\n", old)
	if err := os.MkdirAll(filepath.Join(right, "shape"), 0o755); err != nil {
		t.Fatal(err)
	}

	plan, err := FolderSyncPlan(left, right)
	if err != nil {
		t.Fatal(err)
	}
	byRel := syncActionsByRel(plan)
	want := map[string]SyncKind{
		"only-left.txt":   SyncCopyLeftToRight,
		"only-right.txt":  SyncCopyRightToLeft,
		"left-newer.txt":  SyncCopyLeftToRight,
		"right-newer.txt": SyncCopyRightToLeft,
		"clash.txt":       SyncConflict,
		"empty-left":      SyncCopyLeftToRight,
		"empty-right":     SyncCopyRightToLeft,
		"shape":           SyncConflict,
	}
	if len(plan.Actions) != len(want) {
		t.Fatalf("plan = %+v, want %d actions", plan.Actions, len(want))
	}
	for rel, kind := range want {
		if byRel[rel].Kind != kind {
			t.Fatalf("action %s = %+v, want kind %s", rel, byRel[rel], kind)
		}
		if byRel[rel].Reason == "" {
			t.Fatalf("action %s has no reason", rel)
		}
	}
	if !byRel["empty-left"].IsDir {
		t.Fatal("empty-left action is not marked IsDir")
	}

	// Apply all non-conflicts (nil selection).
	applied, err := ApplyFolderSync(plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if applied != len(want)-2 {
		t.Fatalf("applied = %d, want %d", applied, len(want)-2)
	}
	for _, check := range []struct{ root, rel, content string }{
		{right, "only-left.txt", "L\n"},
		{left, "only-right.txt", "R\n"},
		{right, "left-newer.txt", "new\n"},
		{left, "right-newer.txt", "new\n"},
		{left, "clash.txt", "left\n"},   // conflict untouched
		{right, "clash.txt", "right\n"}, // conflict untouched
	} {
		if got := readFile(t, check.root, check.rel); got != check.content {
			t.Fatalf("%s/%s = %q, want %q", check.root, check.rel, got, check.content)
		}
	}
	for _, d := range []string{
		filepath.Join(right, "empty-left"), filepath.Join(left, "empty-right"),
	} {
		if info, err := os.Stat(d); err != nil || !info.IsDir() {
			t.Fatalf("empty folder %s not synced: %v", d, err)
		}
	}
	// Re-plan: only the two conflicts remain (copy mtimes kept).
	plan2, err := FolderSyncPlan(left, right)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan2.Actions) != 2 {
		t.Fatalf("re-plan = %+v, want only conflicts", plan2.Actions)
	}
	for _, a := range plan2.Actions {
		if a.Kind != SyncConflict {
			t.Fatalf("re-plan action = %+v, want conflict", a)
		}
	}
	// Selecting a conflict is an aggregated error, not an apply.
	if _, err := ApplyFolderSync(plan2, []int{0}); err == nil ||
		!strings.Contains(err.Error(), "conflict") {
		t.Fatalf("apply conflict err = %v", err)
	}
}

func TestFolderSyncSelectedSubsetAndDeleteOverride(t *testing.T) {
	left, right := t.TempDir(), t.TempDir()
	now := time.Now()
	syncWrite(t, left, "a.txt", "a\n", now)
	syncWrite(t, left, "b.txt", "b\n", now)
	syncWrite(t, right, "c.txt", "c\n", now)
	if err := os.MkdirAll(filepath.Join(left, "gone"), 0o755); err != nil {
		t.Fatal(err)
	}

	plan, err := FolderSyncPlan(left, right)
	if err != nil {
		t.Fatal(err)
	}
	byRel := syncActionsByRel(plan)
	indexOf := func(rel string) int {
		for i, a := range plan.Actions {
			if a.Rel == rel {
				return i
			}
		}
		t.Fatalf("no action for %s in %+v", rel, plan.Actions)
		return -1
	}
	_ = byRel
	// Apply only a.txt; flip b.txt to delete-left and gone/ to
	// delete-left, as a sync dialog re-aiming rows would.
	plan.Actions[indexOf("b.txt")].Kind = SyncDeleteLeft
	plan.Actions[indexOf("gone")].Kind = SyncDeleteLeft
	applied, err := ApplyFolderSync(plan, []int{
		indexOf("a.txt"), indexOf("b.txt"), indexOf("gone")})
	if err != nil {
		t.Fatal(err)
	}
	if applied != 3 {
		t.Fatalf("applied = %d, want 3", applied)
	}
	if got := readFile(t, right, "a.txt"); got != "a\n" {
		t.Fatalf("right/a.txt = %q", got)
	}
	for _, gone := range []string{"b.txt", "gone"} {
		if _, err := os.Lstat(filepath.Join(left, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left/%s still there: %v", gone, err)
		}
	}
	// c.txt was not selected: not copied.
	if _, err := os.Lstat(filepath.Join(left, "c.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unselected c.txt copied: %v", err)
	}
	// Empty selection applies nothing; bad index refuses.
	if applied, err := ApplyFolderSync(plan, []int{}); err != nil || applied != 0 {
		t.Fatalf("empty selection = %d, %v", applied, err)
	}
	if _, err := ApplyFolderSync(plan, []int{99}); err == nil {
		t.Fatal("out-of-range selection succeeded")
	}
}

// extractRepo builds c1 -> c2 (x.txt + y.txt) -> c3 (z.txt),
// returning the dir and c2's hash. Author pinned via env so
// preservation is checkable.
func extractRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "base.txt", "base\n")
	commitAll(t, dir, "c1")
	write(t, dir, "x.txt", "x\n")
	write(t, dir, "y.txt", "y\n")
	runGit(t, dir, "add", "-A")
	lastGapsGitEnv(t, dir, []string{
		"GIT_AUTHOR_NAME=carol", "GIT_AUTHOR_EMAIL=carol@example.com",
		"GIT_AUTHOR_DATE=2026-01-02T03:04:05+00:00",
	}, "commit", "-m", "c2 subject", "-m", "c2 body")
	c2 := headHash(t, dir)
	write(t, dir, "z.txt", "z\n")
	commitAll(t, dir, "c3")
	return dir, c2
}

func TestExtractFromCommitSplitsNonHead(t *testing.T) {
	dir, c2 := extractRepo(t)
	ctx := context.Background()
	repo := openRepo(t, dir)

	remainder, err := repo.ExtractFromCommit(ctx, c2, []string{"x.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if remainder == "" || remainder == c2 {
		t.Fatalf("remainder = %q, want a new commit", remainder)
	}
	// History: c1 -> remainder (y only, original author/message)
	// -> c3. Extracted x.txt unstaged in the tree.
	if got := gitOut(t, dir, "log", "--reverse", "--format=%s", "HEAD"); got != "c1\nc2 subject\nc3" {
		t.Fatalf("log = %q", got)
	}
	if got := gitOut(t, dir, "show", "--stat", "--format=%an %ae %aI%n%B", remainder); !strings.Contains(got, "carol carol@example.com 2026-01-02T03:04:05+00:00") ||
		!strings.Contains(got, "c2 body") || !strings.Contains(got, "y.txt") ||
		strings.Contains(got, "x.txt") {
		t.Fatalf("remainder show = %q", got)
	}
	if c, ok := statusOf(t, repo, "x.txt"); !ok || !c.Untracked() {
		t.Fatalf("extracted x.txt status = %+v ok=%v, want untracked", c, ok)
	}
	if got := readFile(t, dir, "z.txt"); got != "z\n" {
		t.Fatalf("z.txt = %q", got)
	}
	if op, err := repo.OperationState(ctx); err != nil || op != OpNone {
		t.Fatalf("operation = %q, %v", op, err)
	}
}

func TestExtractFromCommitAllExtractedAndHeadDelegation(t *testing.T) {
	dir, c2 := extractRepo(t)
	ctx := context.Background()
	repo := openRepo(t, dir)

	// Everything extracted: the commit disappears, c3 replays
	// onto c1, both files unstaged.
	remainder, err := repo.ExtractFromCommit(ctx, c2, []string{"x.txt", "y.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if remainder != "" {
		t.Fatalf("remainder = %q, want empty", remainder)
	}
	if got := gitOut(t, dir, "log", "--reverse", "--format=%s", "HEAD"); got != "c1\nc3" {
		t.Fatalf("log = %q", got)
	}
	for _, p := range []string{"x.txt", "y.txt"} {
		if c, ok := statusOf(t, repo, p); !ok || !c.Untracked() {
			t.Fatalf("%s status = %+v ok=%v", p, c, ok)
		}
	}

	// HEAD target delegates to ExtractFromHead.
	dir2, _ := extractRepo(t)
	repo2 := openRepo(t, dir2)
	head := headHash(t, dir2)
	remainder, err = repo2.ExtractFromCommit(ctx, head, []string{"z.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if remainder != "" {
		t.Fatalf("HEAD remainder = %q, want empty (z was all of c3)", remainder)
	}
	if got := gitOut(t, dir2, "log", "-1", "--format=%s", "HEAD"); got != "c2 subject" {
		t.Fatalf("HEAD after delegation = %q", got)
	}
}

func TestExtractFromCommitLaterTouchLeavesRebaseBanner(t *testing.T) {
	dir, c2 := extractRepo(t)
	ctx := context.Background()
	// c4 touches the extracted path: replay cannot proceed over
	// the unstaged extraction.
	write(t, dir, "x.txt", "x2\n")
	commitAll(t, dir, "c4")
	original := headHash(t, dir)
	repo := openRepo(t, dir)

	remainder, err := repo.ExtractFromCommit(ctx, c2, []string{"x.txt"})
	if err == nil {
		t.Fatal("extract with later touch succeeded, want banner state")
	}
	if !strings.Contains(err.Error(), "rebase is left in progress") &&
		!strings.Contains(err.Error(), "left in progress") {
		t.Fatalf("error does not name the state: %v", err)
	}
	if remainder == "" {
		t.Fatal("remainder hash lost on banner-state error")
	}
	if op, opErr := repo.OperationState(ctx); opErr != nil || op != OpRebase {
		t.Fatalf("operation = %q, %v, want rebase", op, opErr)
	}
	// Abort restores the original branch exactly, once the
	// extracted untracked file is out of the way.
	if err := os.Rename(filepath.Join(dir, "x.txt"),
		filepath.Join(dir, "x-extracted.txt")); err != nil {
		t.Fatal(err)
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if got := headHash(t, dir); got != original {
		t.Fatalf("HEAD after abort = %s, want %s", got, original)
	}
	if got := readFile(t, dir, "x.txt"); got != "x2\n" {
		t.Fatalf("x.txt after abort = %q, want original c4 version", got)
	}
	if got := readFile(t, dir, "x-extracted.txt"); got != "x\n" {
		t.Fatalf("extracted x = %q, want preserved", got)
	}
}

func TestExtractFromCommitRefusals(t *testing.T) {
	dir, c2 := extractRepo(t)
	ctx := context.Background()
	repo := openRepo(t, dir)
	root := gitOut(t, dir, "rev-list", "--max-parents=0", "HEAD")

	if _, err := repo.ExtractFromCommit(ctx, root, []string{"base.txt"}); err == nil ||
		!strings.Contains(err.Error(), "root commit") {
		t.Fatalf("root extract err = %v", err)
	}
	if _, err := repo.ExtractFromCommit(ctx, c2, []string{"z.txt"}); err == nil ||
		!strings.Contains(err.Error(), "not part of commit") {
		t.Fatalf("wrong-path extract err = %v", err)
	}
	// Dirty tree (untracked counts).
	write(t, dir, "dirty.txt", "d\n")
	if _, err := repo.ExtractFromCommit(ctx, c2, []string{"x.txt"}); err == nil ||
		!strings.Contains(err.Error(), "not clean") {
		t.Fatalf("dirty extract err = %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "dirty.txt")); err != nil {
		t.Fatal(err)
	}
	// A commit not on this branch.
	runGit(t, dir, "checkout", "-b", "side", "HEAD~2")
	write(t, dir, "side.txt", "s\n")
	commitAll(t, dir, "side")
	side := headHash(t, dir)
	runGit(t, dir, "checkout", "main")
	repo = openRepo(t, dir)
	if _, err := repo.ExtractFromCommit(ctx, side, []string{"side.txt"}); err == nil ||
		!strings.Contains(err.Error(), "not on the current branch") {
		t.Fatalf("off-branch extract err = %v", err)
	}
	// Merge target.
	runGit(t, dir, "merge", "--no-edit", "side")
	repo = openRepo(t, dir)
	if _, err := repo.ExtractFromCommit(ctx, headHash(t, dir), []string{"side.txt"}); err == nil ||
		!strings.Contains(err.Error(), "merge commit") {
		t.Fatalf("merge extract err = %v", err)
	}
}

func TestExtractHunksFromHead(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "f.txt", numberedFile(30))
	write(t, dir, "other.txt", "other\n")
	commitAll(t, dir, "c1")
	content := replaceLine(numberedFile(30), 2, "changed 2")
	content = replaceLine(content, 28, "changed 28")
	write(t, dir, "f.txt", content)
	write(t, dir, "other.txt", "other2\n")
	runGit(t, dir, "add", "-A")
	lastGapsGitEnv(t, dir, []string{
		"GIT_AUTHOR_NAME=carol", "GIT_AUTHOR_EMAIL=carol@example.com",
		"GIT_AUTHOR_DATE=2026-01-02T03:04:05+00:00",
	}, "commit", "-m", "c2")
	repo := openRepo(t, dir)

	hunks, err := repo.CommitHunks(ctx, "HEAD", "f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(hunks))
	}

	// Extract the first hunk: remainder keeps hunk 2 and
	// other.txt; the tree keeps everything, hunk 1 unstaged.
	remainder, err := repo.ExtractHunksFromHead(ctx, "f.txt", []int{0})
	if err != nil {
		t.Fatal(err)
	}
	if remainder == "" {
		t.Fatal("remainder empty, want recommitted HEAD")
	}
	headContent := gitOut(t, dir, "show", "HEAD:f.txt")
	if strings.Contains(headContent, "\nchanged 2\n") || !strings.Contains(headContent, "changed 28") {
		t.Fatalf("HEAD f.txt wrong:\n%s", headContent)
	}
	if got := gitOut(t, dir, "show", "HEAD:other.txt"); got != "other2" {
		t.Fatalf("HEAD other.txt = %q", got)
	}
	if got := gitOut(t, dir, "log", "-1", "--format=%an %aI %s", "HEAD"); got != "carol 2026-01-02T03:04:05+00:00 c2" {
		t.Fatalf("remainder identity = %q", got)
	}
	if got := readFile(t, dir, "f.txt"); got != content {
		t.Fatalf("worktree f.txt changed:\n%s", got)
	}
	changes, err := repo.Status(ctx)
	if err != nil || len(changes) != 1 || changes[0].Path != "f.txt" ||
		changes[0].Worktree != 'M' || changes[0].Staged() {
		t.Fatalf("status = %+v, %v, want only unstaged f.txt", changes, err)
	}

	// Both hunks at once, in a fresh copy of the same shape:
	// the remainder is other.txt alone.
	dir2 := initRepo(t)
	write(t, dir2, "f.txt", numberedFile(30))
	write(t, dir2, "other.txt", "other\n")
	commitAll(t, dir2, "c1")
	write(t, dir2, "f.txt", content)
	write(t, dir2, "other.txt", "other2\n")
	commitAll(t, dir2, "c2")
	repo2 := openRepo(t, dir2)
	remainder, err = repo2.ExtractHunksFromHead(ctx, "f.txt", []int{1, 0, 0})
	if err != nil {
		t.Fatal(err)
	}
	if remainder == "" {
		t.Fatal("both-hunks remainder empty, want other.txt commit")
	}
	if got := gitOut(t, dir2, "show", "HEAD:f.txt"); strings.Contains(got, "changed") {
		t.Fatalf("HEAD f.txt still has extracted hunks:\n%s", got)
	}
	if got := readFile(t, dir2, "f.txt"); got != content {
		t.Fatalf("worktree f.txt changed:\n%s", got)
	}
}

func TestExtractHunksAllAndRefusals(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "f.txt", numberedFile(10))
	commitAll(t, dir, "c1")
	parent := headHash(t, dir)
	write(t, dir, "f.txt", replaceLine(numberedFile(10), 5, "changed 5"))
	write(t, dir, "new.txt", "new\n")
	commitAll(t, dir, "c2")
	repo := openRepo(t, dir)

	// Whole-file-only shapes refuse with the reason.
	if _, err := repo.CommitHunks(ctx, "HEAD", "new.txt"); err == nil ||
		!strings.Contains(err.Error(), "new file") {
		t.Fatalf("new-file hunks err = %v", err)
	}
	if _, err := repo.ExtractHunksFromHead(ctx, "f.txt", []int{7}); err == nil ||
		!strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("bad hunk index err = %v", err)
	}
	if _, err := repo.ExtractHunksFromHead(ctx, "f.txt", nil); err == nil {
		t.Fatal("empty hunk selection succeeded")
	}
	// Dirty tree refuses.
	write(t, dir, "dirty.txt", "d\n")
	if _, err := repo.ExtractHunksFromHead(ctx, "f.txt", []int{0}); err == nil ||
		!strings.Contains(err.Error(), "not clean") {
		t.Fatalf("dirty hunk extract err = %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "dirty.txt")); err != nil {
		t.Fatal(err)
	}

	// Extracting the only hunk while new.txt remains recommits
	// new.txt alone; f.txt's change is unstaged.
	remainder, err := repo.ExtractHunksFromHead(ctx, "f.txt", []int{0})
	if err != nil {
		t.Fatal(err)
	}
	if remainder == "" || remainder == parent {
		t.Fatalf("remainder = %q", remainder)
	}
	if got := gitOut(t, dir, "show", "HEAD:f.txt"); strings.Contains(got, "changed 5") {
		t.Fatalf("HEAD f.txt still has extracted hunk:\n%s", got)
	}
	if c, ok := statusOf(t, repo, "f.txt"); !ok || c.Worktree != 'M' || c.Staged() {
		t.Fatalf("f.txt status = %+v ok=%v", c, ok)
	}
}

func TestPushBranchesBatchAggregates(t *testing.T) {
	bare, one, _ := remoteSetup(t)
	ctx := context.Background()
	runGit(t, one, "branch", "feature-a")
	runGit(t, one, "branch", "feature-b")
	repo := openRepo(t, one)

	pushed, err := repo.PushBranches(ctx, "origin",
		[]string{"feature-a", "missing", "feature-b"})
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("batch push err = %v, want aggregated missing", err)
	}
	if fmt.Sprint(pushed) != "[feature-a feature-b]" {
		t.Fatalf("pushed = %v", pushed)
	}
	for _, name := range []string{"feature-a", "feature-b"} {
		if got := gitOut(t, bare, "rev-parse", "refs/heads/"+name); got != headHash(t, one) {
			t.Fatalf("remote %s = %s, want %s", name, got, headHash(t, one))
		}
	}
	// No upstream was set as a side effect.
	if out, err := (ExecRunner{}).Run(ctx, one,
		"config", "--get-regexp", `branch\.feature-a\..*`); err == nil && len(out) > 0 {
		t.Fatalf("upstream config appeared: %q", out)
	}
	if _, err := repo.PushBranches(ctx, "nope", []string{"feature-a"}); err == nil {
		t.Fatal("push to unknown remote succeeded")
	}
	if _, err := repo.PushBranches(ctx, "origin", nil); err == nil {
		t.Fatal("empty batch push succeeded")
	}
	// CommitPushed sees the pushed tip, not a fresh local commit.
	if pushedTip, err := repo.CommitPushed(ctx, headHash(t, one)); err != nil || !pushedTip {
		t.Fatalf("CommitPushed(HEAD) = %v, %v", pushedTip, err)
	}
	write(t, one, "local.txt", "local\n")
	commitAll(t, one, "local only")
	repo = openRepo(t, one)
	if pushedTip, err := repo.CommitPushed(ctx, headHash(t, one)); err != nil || pushedTip {
		t.Fatalf("CommitPushed(local) = %v, %v", pushedTip, err)
	}
}

func TestUpdateBranchesFFBatchAggregates(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()

	// Two branches on the remote, tracked locally in one.
	for _, name := range []string{"feat", "diverged"} {
		runGit(t, two, "checkout", "-b", name)
		write(t, two, name+".txt", name+"\n")
		commitAll(t, two, name+" v1")
		runGit(t, two, "push", "-u", "origin", name)
		runGit(t, two, "checkout", "main")
	}
	runGit(t, one, "fetch", "origin")
	for _, name := range []string{"feat", "diverged"} {
		runGit(t, one, "branch", "--track", name, "origin/"+name)
	}
	// Advance both on the remote; diverge one locally.
	for _, name := range []string{"feat", "diverged"} {
		runGit(t, two, "checkout", name)
		write(t, two, name+".txt", name+" v2\n")
		commitAll(t, two, name+" v2")
		runGit(t, two, "push", "origin", name)
		runGit(t, two, "checkout", "main")
	}
	runGit(t, one, "checkout", "diverged")
	write(t, one, "local-diverged.txt", "mine\n")
	commitAll(t, one, "local diverged")
	runGit(t, one, "checkout", "main")
	repo := openRepo(t, one)

	updated, err := repo.UpdateBranchesFF(ctx, []string{"feat", "diverged", "main"})
	if err == nil || !strings.Contains(err.Error(), "diverged") ||
		!strings.Contains(err.Error(), "main") {
		t.Fatalf("batch update err = %v, want diverged+main failures", err)
	}
	if fmt.Sprint(updated) != "[feat]" {
		t.Fatalf("updated = %v", updated)
	}
	if got := gitOut(t, one, "log", "-1", "--format=%s", "feat"); got != "feat v2" {
		t.Fatalf("feat after update = %q", got)
	}
	if got := gitOut(t, one, "log", "-1", "--format=%s", "diverged"); got != "local diverged" {
		t.Fatalf("diverged moved: %q", got)
	}
	if _, err := repo.UpdateBranchesFF(ctx, nil); err == nil {
		t.Fatal("empty batch update succeeded")
	}
}

func TestDiffToolPresetsDetection(t *testing.T) {
	tools := diffToolPresets(func(binary string) (string, error) {
		if binary == "code" || binary == "meld" {
			return "/usr/bin/" + binary, nil
		}
		return "", errors.New("not found")
	})
	if len(tools) != 6 {
		t.Fatalf("presets = %+v, want 6", tools)
	}
	byName := map[string]DiffTool{}
	for _, tool := range tools {
		byName[tool.Name] = tool
		if !strings.Contains(tool.Command, "{local}") ||
			!strings.Contains(tool.Command, "{remote}") {
			t.Fatalf("preset %s command lacks placeholders: %q", tool.Name, tool.Command)
		}
		if _, err := SplitDiffCommand(tool.Command); err != nil {
			t.Fatalf("preset %s command does not split: %v", tool.Name, err)
		}
	}
	if !byName["Visual Studio Code"].Detected || !byName["Meld"].Detected {
		t.Fatalf("detected flags wrong: %+v", tools)
	}
	for _, name := range []string{"Beyond Compare", "KDiff3", "P4Merge", "FileMerge"} {
		if byName[name].Detected {
			t.Fatalf("%s detected but stub said missing", name)
		}
	}
	// The exported form answers with the real PATH, whatever it holds.
	if got := DiffToolPresets(); len(got) != 6 {
		t.Fatalf("DiffToolPresets = %+v", got)
	}
}

func TestLocalHistoryLabelAndRestoreDir(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "src/a.txt", "a1\n")
	write(t, dir, "src/b.txt", "b1\n")
	write(t, dir, "outside.txt", "o1\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	a1, err := repo.SnapshotLocalHistory(ctx, "src/a.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SnapshotLocalHistory(ctx, "src/b.txt", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SnapshotLocalHistory(ctx, "outside.txt", ""); err != nil {
		t.Fatal(err)
	}
	atTime := time.Now()

	// Label set, read back, cleared; bad IDs refuse.
	if err := repo.SetLocalHistoryLabel(ctx, a1.ID, "before refactor"); err != nil {
		t.Fatal(err)
	}
	entries, err := repo.ListLocalHistory(ctx, "src/a.txt")
	if err != nil || len(entries) != 1 || entries[0].Label != "before refactor" {
		t.Fatalf("labelled entries = %+v, %v", entries, err)
	}
	if err := repo.SetLocalHistoryLabel(ctx, "lh-nope", "x"); err == nil {
		t.Fatal("label on missing entry succeeded")
	}
	if err := repo.SetLocalHistoryLabel(ctx, a1.ID, strings.Repeat("x", 201)); err == nil {
		t.Fatal("overlong label succeeded")
	}

	// Move everything on, snapshot the new state too, then
	// restore src/ as of the first snapshots.
	write(t, dir, "src/a.txt", "a2\n")
	write(t, dir, "src/b.txt", "b2\n")
	write(t, dir, "outside.txt", "o2\n")
	write(t, dir, "src/never-snapshotted.txt", "keep\n")
	for _, p := range []string{"src/a.txt", "src/b.txt", "outside.txt"} {
		if _, err := repo.SnapshotLocalHistory(ctx, p, ""); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := repo.RestoreLocalHistoryDir(ctx, "src", atTime)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(restored) != "[src/a.txt src/b.txt]" {
		t.Fatalf("restored = %v", restored)
	}
	if got := readFile(t, dir, "src/a.txt"); got != "a1\n" {
		t.Fatalf("src/a.txt = %q, want a1", got)
	}
	if got := readFile(t, dir, "src/b.txt"); got != "b1\n" {
		t.Fatalf("src/b.txt = %q, want b1", got)
	}
	// Outside the directory and never-snapshotted files untouched.
	if got := readFile(t, dir, "outside.txt"); got != "o2\n" {
		t.Fatalf("outside.txt = %q, want untouched o2", got)
	}
	if got := readFile(t, dir, "src/never-snapshotted.txt"); got != "keep\n" {
		t.Fatalf("never-snapshotted = %q", got)
	}
	// The pre-restore content survives in local history (the
	// before-restore snapshot dedupes against the identical
	// latest snapshot), so the restore is undoable.
	entries, err = repo.ListLocalHistory(ctx, "src/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	foundA2 := false
	for _, e := range entries {
		content, err := repo.LocalHistoryContent(ctx, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if content == "a2\n" {
			foundA2 = true
		}
	}
	if !foundA2 {
		t.Fatalf("no snapshot of pre-restore a2 in %+v", entries)
	}
	if _, err := repo.RestoreLocalHistoryDir(ctx, "src", time.Time{}); err == nil {
		t.Fatal("zero-time dir restore succeeded")
	}
	if _, err := repo.RestoreLocalHistoryDir(ctx, "../escape", atTime); err == nil {
		t.Fatal("escaping dir restore succeeded")
	}
}
