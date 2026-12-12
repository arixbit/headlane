package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cloneRepo(t *testing.T, src string) (string, *Repo) {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "clone")
	runGit(t, filepath.Dir(dest), "clone", "-q", src, dest)
	return dest, openRepo(t, dest)
}

func TestCreatePatchSingleRangeRoot(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "f.txt", "l1\nl2\nl3\n")
	commitAll(t, dir, "root commit")
	root := headHash(t, dir)
	write(t, dir, "f.txt", "l1\nL2\nl3\n")
	commitAll(t, dir, "second commit")
	second := headHash(t, dir)
	repo := openRepo(t, dir)

	single, err := repo.CreatePatch(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(single, "Subject: [PATCH] second commit") ||
		!strings.Contains(single, "-l2") || !strings.Contains(single, "+L2") {
		t.Fatalf("single patch:\n%s", single)
	}
	rootPatch, err := repo.CreatePatch(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rootPatch, "Subject: [PATCH] root commit") ||
		!strings.Contains(rootPatch, "new file mode") {
		t.Fatalf("root patch:\n%s", rootPatch)
	}
	rangePatch, err := repo.CreatePatch(ctx, root+".."+second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rangePatch, "second commit") || strings.Contains(rangePatch, "root commit") {
		t.Fatalf("range patch:\n%s", rangePatch)
	}
	if _, err := repo.CreatePatch(ctx, second+".."+second); err == nil {
		t.Fatal("empty range patch accepted")
	}
	for _, bad := range []string{"", "-x", "a b", "a..", "..b", "deadbeef"} {
		if _, err := repo.CreatePatch(ctx, bad); err == nil {
			t.Fatalf("patch spec %q accepted", bad)
		}
	}
}

func TestWorkingPatchRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "f.txt", "l1\nL2\nl3\n")
	commitAll(t, dir, "base")
	repo := openRepo(t, dir)

	write(t, dir, "f.txt", "l1\nL2\nL3\n")
	write(t, dir, "new.txt", "brand new\n")
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2, 0, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	patch, err := repo.WorkingPatch(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"f.txt", "+L3", "new.txt", "brand new", "bin.dat", "GIT binary patch"} {
		if !strings.Contains(patch, want) {
			t.Fatalf("working patch lacks %q:\n%s", want, patch)
		}
	}
	only, err := repo.WorkingPatch(ctx, []string{"new.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(only, "f.txt") || !strings.Contains(only, "new.txt") {
		t.Fatalf("path-filtered working patch:\n%s", only)
	}

	cloneDir, clone := cloneRepo(t, dir)
	check, err := clone.CheckPatch(ctx, patch)
	if err != nil {
		t.Fatal(err)
	}
	if !check.Applies || len(check.Files) != 3 {
		t.Fatalf("check = %+v", check)
	}
	if err := clone.ApplyPatch(ctx, patch, false, false); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(cloneDir, "f.txt")); string(data) != "l1\nL2\nL3\n" {
		t.Fatalf("applied f.txt = %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(cloneDir, "new.txt")); string(data) != "brand new\n" {
		t.Fatalf("applied new.txt = %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(cloneDir, "bin.dat")); len(data) != 5 || data[1] != 1 {
		t.Fatalf("applied bin.dat = %v", data)
	}

	// Clean tree: no changes is an error, not an empty patch.
	_, clean := cloneRepo(t, dir)
	if _, err := clean.WorkingPatch(ctx, nil); err == nil ||
		!strings.Contains(err.Error(), "no changes") {
		t.Fatalf("clean working patch = %v", err)
	}
	if _, err := clean.CheckPatch(ctx, "not a patch at all"); err == nil {
		t.Fatal("garbage patch accepted by CheckPatch")
	}
	if _, err := clean.CheckPatch(ctx, ""); err == nil {
		t.Fatal("empty patch accepted by CheckPatch")
	}
	if err := clean.ApplyPatch(ctx, "", false, false); err == nil {
		t.Fatal("empty patch accepted by ApplyPatch")
	}

	// stage=true stages the applied change.
	fPatch, err := repo.WorkingPatch(ctx, []string{"f.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := clean.ApplyPatch(ctx, fPatch, false, true); err != nil {
		t.Fatal(err)
	}
	c, ok := statusOf(t, clean, "f.txt")
	if !ok || !c.Staged() || c.Worktree != ' ' {
		t.Fatalf("staged apply status = %+v, %v", c, ok)
	}
}

func TestApplyPatchConflictAndThreeWay(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "f.txt", "l1\nl2\nl3\n")
	commitAll(t, dir, "root")
	write(t, dir, "f.txt", "l1\nL2\nl3\n")
	commitAll(t, dir, "second")
	repo := openRepo(t, dir)
	patch, err := repo.CreatePatch(ctx, headHash(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	cloneDir, clone := cloneRepo(t, dir)
	write(t, cloneDir, "f.txt", "l1\nC2\nl3\n")
	commitAll(t, cloneDir, "clone change")

	check, err := clone.CheckPatch(ctx, patch)
	if err != nil {
		t.Fatal(err)
	}
	if check.Applies || !strings.Contains(check.Detail, "f.txt") {
		t.Fatalf("conflicting check = %+v", check)
	}
	// Plain apply refuses and leaves the tree clean.
	if err := clone.ApplyPatch(ctx, patch, false, false); err == nil {
		t.Fatal("conflicting plain apply accepted")
	}
	if changes, err := clone.Status(ctx); err != nil || len(changes) != 0 {
		t.Fatalf("tree after refused apply = %v, %v", changes, err)
	}
	if data, _ := os.ReadFile(filepath.Join(cloneDir, "f.txt")); string(data) != "l1\nC2\nl3\n" {
		t.Fatalf("f.txt after refused apply = %q", data)
	}

	// Three-way leaves a UU conflict for the merge tool.
	if err := clone.ApplyPatch(ctx, patch, true, true); err == nil {
		t.Fatal("conflicting three-way apply reported success")
	}
	c, ok := statusOf(t, clone, "f.txt")
	if !ok || !c.Conflicted() {
		t.Fatalf("three-way conflict status = %+v, %v; want UU", c, ok)
	}
}
