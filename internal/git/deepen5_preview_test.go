package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// revListReverse returns HEAD's history oldest first.
func revListReverse(t *testing.T, dir string) []string {
	t.Helper()
	cmd := exec.Command("git", "rev-list", "--reverse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-list: %v", err)
	}
	return strings.Fields(string(out))
}

func TestPreviewInteractiveRebase(t *testing.T) {
	dir := initRepo(t)
	for _, subject := range []string{"base commit", "alpha", "beta", "gamma", "delta"} {
		write(t, dir, "f.txt", subject+"\n")
		commitAll(t, dir, subject)
	}
	repo := openRepo(t, dir)
	ctx := context.Background()
	hashes := revListReverse(t, dir) // base, alpha, beta, gamma, delta
	base, alpha, beta, gamma, delta := hashes[0], hashes[1], hashes[2], hashes[3], hashes[4]
	headBefore := repo.headOID(ctx)

	// Reorder + fold + drop: gamma first, alpha, beta squashed
	// into alpha, delta dropped.
	preview, err := repo.PreviewInteractiveRebase(ctx, base, []RebaseStep{
		{Hash: gamma, Action: RebasePick},
		{Hash: alpha, Action: RebasePick},
		{Hash: beta, Action: RebaseSquash},
		{Hash: delta, Action: RebaseDrop},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantSubjects := []string{"gamma", "alpha", "beta", "delta"}
	if len(preview) != 4 {
		t.Fatalf("preview = %+v", preview)
	}
	for i, row := range preview {
		if row.Subject != wantSubjects[i] || row.Lane != 0 {
			t.Errorf("preview[%d] = %+v, want subject %q lane 0", i, row, wantSubjects[i])
		}
	}
	if preview[2].Action != "squash" || preview[2].FoldedInto != alpha || preview[2].Dropped {
		t.Errorf("squash row = %+v, want folded into alpha", preview[2])
	}
	if !preview[3].Dropped || preview[3].Action != "drop" || preview[3].FoldedInto != "" {
		t.Errorf("drop row = %+v", preview[3])
	}
	if preview[0].FoldedInto != "" || preview[0].Dropped {
		t.Errorf("pick row = %+v", preview[0])
	}

	// A fixup after a squash folds into the group head, not
	// the intervening squash step. Base may be any revision.
	preview, err = repo.PreviewInteractiveRebase(ctx, "HEAD~4", []RebaseStep{
		{Hash: alpha, Action: RebaseReword, Message: "alpha renamed\n\nbody"},
		{Hash: beta, Action: RebaseSquash},
		{Hash: gamma, Action: RebaseFixup},
		{Hash: delta, Action: RebaseEdit},
	})
	if err != nil {
		t.Fatal(err)
	}
	if preview[0].Subject != "alpha renamed" {
		t.Errorf("reword subject = %q, want new first line", preview[0].Subject)
	}
	if preview[1].FoldedInto != alpha || preview[2].FoldedInto != alpha {
		t.Errorf("fold targets = %q, %q, want group head alpha", preview[1].FoldedInto, preview[2].FoldedInto)
	}
	// Reword without a message previews fine (message is an
	// execution requirement, not a preview one).
	if _, err := repo.PreviewInteractiveRebase(ctx, base, []RebaseStep{
		{Hash: alpha, Action: RebaseReword},
		{Hash: beta, Action: RebasePick},
		{Hash: gamma, Action: RebasePick},
		{Hash: delta, Action: RebasePick},
	}); err != nil {
		t.Errorf("reword-no-message preview: %v", err)
	}
	// Root preview (base "") includes the base commit; base ==
	// HEAD with no steps is an empty preview.
	if preview, err = repo.PreviewInteractiveRebase(ctx, "", []RebaseStep{
		{Hash: base, Action: RebasePick},
		{Hash: alpha, Action: RebasePick},
		{Hash: beta, Action: RebasePick},
		{Hash: gamma, Action: RebasePick},
		{Hash: delta, Action: RebasePick},
	}); err != nil || len(preview) != 5 {
		t.Errorf("root preview len=%d err=%v", len(preview), err)
	}
	if preview, err = repo.PreviewInteractiveRebase(ctx, delta, nil); err != nil || len(preview) != 0 {
		t.Errorf("empty-range preview len=%d err=%v", len(preview), err)
	}

	// Invalid plans error and preview nothing.
	invalid := map[string][]RebaseStep{
		"missing":        {{Hash: alpha, Action: RebasePick}},
		"duplicate":      {{Hash: alpha, Action: RebasePick}, {Hash: alpha, Action: RebasePick}, {Hash: beta, Action: RebasePick}, {Hash: gamma, Action: RebasePick}, {Hash: delta, Action: RebasePick}},
		"out of range":   {{Hash: base, Action: RebasePick}, {Hash: alpha, Action: RebasePick}, {Hash: beta, Action: RebasePick}, {Hash: gamma, Action: RebasePick}, {Hash: delta, Action: RebasePick}},
		"squash first":   {{Hash: alpha, Action: RebaseSquash}, {Hash: beta, Action: RebasePick}, {Hash: gamma, Action: RebasePick}, {Hash: delta, Action: RebasePick}},
		"drop all":       {{Hash: alpha, Action: RebaseDrop}, {Hash: beta, Action: RebaseDrop}, {Hash: gamma, Action: RebaseDrop}, {Hash: delta, Action: RebaseDrop}},
		"unknown action": {{Hash: alpha, Action: RebaseAction("bogus")}, {Hash: beta, Action: RebasePick}, {Hash: gamma, Action: RebasePick}, {Hash: delta, Action: RebasePick}},
	}
	for name, steps := range invalid {
		if _, err := repo.PreviewInteractiveRebase(ctx, base, steps); err == nil {
			t.Errorf("invalid plan %q previewed without error", name)
		}
	}
	if _, err := repo.PreviewInteractiveRebase(ctx, "no-such-ref-xyz", nil); err == nil {
		t.Error("bogus base previewed without error")
	}

	// No mutation: HEAD and tree untouched.
	if got := repo.headOID(ctx); got != headBefore {
		t.Errorf("HEAD moved during preview: %s -> %s", headBefore, got)
	}
	if changes, err := repo.Status(ctx); err != nil || len(changes) != 0 {
		t.Errorf("status after previews = %+v err=%v, want clean", changes, err)
	}
}

func TestShelfFileDiff(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "b.txt", "bee\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	write(t, dir, "a.txt", "two\n")
	write(t, dir, "b.txt", "wasp\n")
	write(t, dir, "notes.txt", "hello\nworld") // no trailing newline
	write(t, dir, "blob.bin", "\x00\x01\x02")
	shelf, err := repo.Shelve(ctx, "mixed", changesFor(t, repo, "a.txt", "b.txt", "notes.txt", "blob.bin"))
	if err != nil {
		t.Fatal(err)
	}

	// Tracked: only that file's patch section.
	diff, err := repo.ShelfFileDiff(ctx, shelf.ID, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "diff --git a/a.txt b/a.txt") ||
		!strings.Contains(diff, "-one") || !strings.Contains(diff, "+two") {
		t.Errorf("a.txt diff = %q", diff)
	}
	if strings.Contains(diff, "b.txt") || strings.Contains(diff, "wasp") {
		t.Errorf("a.txt diff leaks b.txt section: %q", diff)
	}

	// Untracked copy: synthesized added-file diff.
	diff, err = repo.ShelfFileDiff(ctx, shelf.ID, "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"diff --git a/notes.txt b/notes.txt", "new file mode 100644",
		"--- /dev/null", "+++ b/notes.txt", "@@ -0,0 +1,2 @@",
		"+hello\n", "+world\n\\ No newline at end of file\n",
	} {
		if !strings.Contains(diff, want) {
			t.Errorf("notes.txt diff missing %q:\n%s", want, diff)
		}
	}
	// Untracked binary: header only, no content bytes.
	diff, err = repo.ShelfFileDiff(ctx, shelf.ID, "blob.bin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "Binary files /dev/null and b/blob.bin differ") ||
		strings.Contains(diff, "\x00") {
		t.Errorf("blob.bin diff = %q", diff)
	}

	// Missing path and missing shelf are errors, not empty diffs.
	if _, err := repo.ShelfFileDiff(ctx, shelf.ID, "nope.txt"); err == nil {
		t.Error("missing path diffed without error")
	}
	if _, err := repo.ShelfFileDiff(ctx, "no-such-shelf", "a.txt"); err == nil {
		t.Error("missing shelf diffed without error")
	}
	if _, err := repo.ShelfFileDiff(ctx, "../escape", "a.txt"); err == nil {
		t.Error("escaping shelf id diffed without error")
	}
}

func TestShelfFileDiffRenameAndSymlink(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "old.txt", "content\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	runGit(t, dir, "mv", "old.txt", "new.txt")
	if err := os.Symlink("new.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	shelf, err := repo.Shelve(ctx, "rename", changesFor(t, repo, "new.txt", "link.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// Either side of the rename names the same section.
	for _, path := range []string{"new.txt", "old.txt"} {
		diff, err := repo.ShelfFileDiff(ctx, shelf.ID, path)
		if err != nil {
			t.Fatalf("ShelfFileDiff(%q): %v", path, err)
		}
		if !strings.Contains(diff, "rename from old.txt") ||
			!strings.Contains(diff, "rename to new.txt") {
			t.Errorf("rename diff via %q = %q", path, diff)
		}
	}
	diff, err := repo.ShelfFileDiff(ctx, shelf.ID, "link.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "new file mode 120000") || !strings.Contains(diff, "+new.txt") {
		t.Errorf("symlink diff = %q", diff)
	}
}

func TestShelfFileDiffModeOnly(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "run.sh", "echo hi\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	shelf, err := repo.Shelve(ctx, "mode", changesFor(t, repo, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	diff, err := repo.ShelfFileDiff(ctx, shelf.ID, "run.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "old mode 100644") || !strings.Contains(diff, "new mode 100755") {
		t.Errorf("mode-only diff = %q", diff)
	}
}
