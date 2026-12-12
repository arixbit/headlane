package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseChunksNormalDiff3CRLFNoFinalNewline(t *testing.T) {
	normal := "top\n<<<<<<< HEAD\nours line\n=======\ntheirs line\n>>>>>>> feature\nbottom\n"
	chunks, err := ParseChunks(normal)
	if err != nil {
		t.Fatal(err)
	}
	conflicts := ConflictsIn(chunks)
	if len(conflicts) != 1 || conflicts[0].Ours != "ours line\n" ||
		conflicts[0].Theirs != "theirs line\n" || conflicts[0].OursLabel != "HEAD" ||
		conflicts[0].TheirsLabel != "feature" || conflicts[0].HasBase {
		t.Fatalf("normal parse = %+v", conflicts)
	}
	// Common text reconstructs byte for byte.
	var joined strings.Builder
	for _, c := range chunks {
		if c.Conflict {
			joined.WriteString(normal[c.Start:c.End])
		} else {
			joined.WriteString(c.Text)
		}
	}
	if joined.String() != normal {
		t.Errorf("reconstruction = %q, want %q", joined.String(), normal)
	}

	diff3 := "<<<<<<< HEAD\nours\n||||||| base\noriginal\n=======\ntheirs\n>>>>>>> feature\n"
	chunks, err = ParseChunks(diff3)
	if err != nil {
		t.Fatal(err)
	}
	conflicts = ConflictsIn(chunks)
	if len(conflicts) != 1 || !conflicts[0].HasBase || conflicts[0].Base != "original\n" {
		t.Fatalf("diff3 parse = %+v", conflicts)
	}

	crlf := "top\r\n<<<<<<< HEAD\r\nours\r\n=======\r\ntheirs\r\n>>>>>>> feature\r\n"
	got, err := ResolveChunk(crlf, 0, AcceptTheirs)
	if err != nil {
		t.Fatal(err)
	}
	if got != "top\r\ntheirs\r\n" {
		t.Errorf("CRLF resolve = %q, want CRLF preserved", got)
	}

	noFinal := "<<<<<<< HEAD\nours\n=======\ntheirs (no newline)\n>>>>>>> feature"
	got, err = ResolveChunk(noFinal, 0, AcceptOurs)
	if err != nil {
		t.Fatal(err)
	}
	if got != "ours\n" {
		t.Errorf("no-final-newline resolve = %q", got)
	}
	// A marker-like content line that is not a marker stays content.
	content := "====== not a separator\n<<<<<< six only\n"
	if n, err := UnresolvedCount(content); err != nil || n != 0 {
		t.Errorf("marker-like content: n=%d err=%v, want 0/nil", n, err)
	}
}

func TestParseChunksMalformed(t *testing.T) {
	for name, content := range map[string]string{
		"unterminated": "<<<<<<< HEAD\nours\n=======\ntheirs\n",
		"nested":       "<<<<<<< HEAD\n<<<<<<< HEAD\n=======\nx\n>>>>>>> f\n",
		"stray sep":    "=======\n",
		"stray end":    ">>>>>>> feature\n",
		"no sep":       "<<<<<<< HEAD\nours\n>>>>>>> feature\n",
	} {
		if _, err := ParseChunks(content); err == nil {
			t.Errorf("%s: malformed markers parsed without error", name)
		}
	}
}

func TestResolveChunkChoices(t *testing.T) {
	content := "a\n<<<<<<< HEAD\nleft\n=======\nright\n>>>>>>> f\nb\n" +
		"<<<<<<< HEAD\nleft2\n=======\nright2\n>>>>>>> f\nc\n"
	for choice, want := range map[Choice]string{
		AcceptOurs:   "a\nleft\nb\n<<<<<<< HEAD\nleft2\n=======\nright2\n>>>>>>> f\nc\n",
		AcceptTheirs: "a\nright\nb\n<<<<<<< HEAD\nleft2\n=======\nright2\n>>>>>>> f\nc\n",
		AcceptBoth:   "a\nleft\nright\nb\n<<<<<<< HEAD\nleft2\n=======\nright2\n>>>>>>> f\nc\n",
	} {
		got, err := ResolveChunk(content, 0, choice)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("choice %d = %q, want %q", choice, got, want)
		}
	}
	if _, err := ResolveChunk(content, 2, AcceptOurs); err == nil {
		t.Error("out-of-range chunk accepted")
	}
	// Both with no trailing newline on ours does not glue lines.
	got, err := ResolveChunk("<<<<<<< HEAD\nleft\n=======\nright\n>>>>>>> f", 0, AcceptBoth)
	if err != nil || got != "left\nright\n" {
		t.Errorf("both = %q err=%v", got, err)
	}
}

// mergeConflictRepo builds main vs feature editing the same line, merged
// into a conflict. Returns dir and repo on main mid-merge.
func mergeConflictRepo(t *testing.T) (string, *Repo) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\nshared\nthree\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "a.txt", "one\nfeature\nthree\n")
	commitAll(t, dir, "feature edit")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "one\nmain\nthree\n")
	commitAll(t, dir, "main edit")
	repo := openRepo(t, dir)
	if err := repo.MergeBranch(context.Background(), "feature"); err == nil {
		t.Fatal("merge should conflict")
	}
	return dir, repo
}

func TestConflictDetailAndApply(t *testing.T) {
	dir, repo := mergeConflictRepo(t)
	ctx := context.Background()

	list, err := repo.Conflicts(ctx)
	if err != nil || len(list) != 1 || list[0].Path != "a.txt" || list[0].Kind() != "content" {
		t.Fatalf("Conflicts = %+v err=%v", list, err)
	}
	detail, err := repo.ConflictDetail(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Ours.Content != "one\nmain\nthree\n" ||
		detail.Theirs.Content != "one\nfeature\nthree\n" ||
		detail.Base.Content != "one\nshared\nthree\n" {
		t.Fatalf("stages = %+v", detail)
	}
	if !strings.Contains(detail.Worktree, "<<<<<<<") || !detail.Editable() {
		t.Fatalf("worktree/editable = %q %v", detail.Worktree, detail.Editable())
	}
	if !strings.Contains(detail.OursLabel, "main") ||
		!strings.Contains(detail.TheirsLabel, "feature") {
		t.Errorf("labels = %q / %q, want main/feature named",
			detail.OursLabel, detail.TheirsLabel)
	}
	// Applying with markers left is refused, file untouched.
	before, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	err = repo.ApplyResolution(ctx, "a.txt", detail.Worktree, false)
	if !errors.Is(err, ErrUnresolvedMarkers) {
		t.Fatalf("apply with markers err = %v, want ErrUnresolvedMarkers", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(before) != string(after) {
		t.Error("refused apply modified the file")
	}
	// Resolve the chunk as both, apply: written and staged.
	resolved, err := ResolveChunk(detail.Worktree, 0, AcceptBoth)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.ApplyResolution(ctx, "a.txt", resolved, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one\nmain\nfeature\nthree\n" {
		t.Errorf("applied = %q", data)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || c.Conflicted() || !c.Staged() {
		t.Errorf("status after apply = %+v, want staged, not conflicted", c)
	}
	// Continue finishes the merge.
	if err := repo.ContinueOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("op = %q after continue", op)
	}
	// Applying again on the resolved path refuses instead of
	// overwriting.
	if err := repo.ApplyResolution(ctx, "a.txt", "clobber\n", false); err == nil {
		t.Error("apply on non-conflicted path accepted")
	}
	data, _ = os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one\nmain\nfeature\nthree\n" {
		t.Errorf("file after refused re-apply = %q", data)
	}
}

func TestAcceptSideWholeFile(t *testing.T) {
	for side, want := range map[Side]string{
		SideOurs:   "one\nmain\nthree\n",
		SideTheirs: "one\nfeature\nthree\n",
	} {
		dir, repo := mergeConflictRepo(t)
		if err := repo.AcceptSide(context.Background(), "a.txt", side); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
		if string(data) != want {
			t.Errorf("side %d = %q, want %q", side, data, want)
		}
		if c, ok := statusOf(t, repo, "a.txt"); ok && c.Conflicted() {
			t.Errorf("side %d still conflicted: %+v", side, c)
		}
	}
}

func TestRebaseConflictLabels(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "shared\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "a.txt", "feature version\n")
	commitAll(t, dir, "feature edit")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "main version\n")
	commitAll(t, dir, "main edit")
	runGit(t, dir, "switch", "feature")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if err := repo.RebaseOnto(ctx, "main"); err == nil {
		t.Fatal("rebase should conflict")
	}
	detail, err := repo.ConflictDetail(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	// Stage 2 is onto (main), stage 3 is the replayed feature
	// commit — labels must say so, not "yours" on the left.
	if detail.Ours.Content != "main version\n" || detail.Theirs.Content != "feature version\n" {
		t.Fatalf("rebase stages swapped: ours=%q theirs=%q",
			detail.Ours.Content, detail.Theirs.Content)
	}
	if !strings.Contains(detail.OursLabel, "onto") ||
		!strings.Contains(detail.TheirsLabel, "feature") ||
		!strings.Contains(detail.TheirsLabel, "yours") {
		t.Errorf("rebase labels = %q / %q", detail.OursLabel, detail.TheirsLabel)
	}
	// Resolve as theirs (your replayed commit) and continue.
	if err := repo.AcceptSide(ctx, "a.txt", SideTheirs); err != nil {
		t.Fatal(err)
	}
	if err := repo.ContinueOperation(ctx); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "feature version\n" {
		t.Errorf("after rebase continue = %q", data)
	}
}

func TestDeleteModifyAndBinaryConflicts(t *testing.T) {
	ctx := context.Background()
	// Delete (theirs) vs modify (ours).
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "bin.dat", "x\x00y")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "feature")
	runGit(t, dir, "rm", "-q", "a.txt")
	write(t, dir, "bin.dat", "f\x00f")
	commitAll(t, dir, "feature deletes a, edits bin")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "one modified\n")
	write(t, dir, "bin.dat", "m\x00m")
	commitAll(t, dir, "main edits both")
	repo := openRepo(t, dir)
	if err := repo.MergeBranch(ctx, "feature"); err == nil {
		t.Fatal("merge should conflict")
	}
	detail, err := repo.ConflictDetail(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Kind() != "modified by us, deleted by them" || detail.Editable() {
		t.Fatalf("delete/modify = kind %q editable %v", detail.Kind(), detail.Editable())
	}
	bin, err := repo.ConflictDetail(ctx, "bin.dat")
	if err != nil {
		t.Fatal(err)
	}
	if !bin.Binary() || bin.Editable() {
		t.Fatalf("binary conflict: binary=%v editable=%v", bin.Binary(), bin.Editable())
	}
	// Accept the deletion for a.txt; accept theirs for the binary.
	if err := repo.AcceptSide(ctx, "a.txt", SideTheirs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a.txt should be deleted, stat err = %v", err)
	}
	if err := repo.AcceptSide(ctx, "bin.dat", SideTheirs); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "bin.dat"))
	if string(data) != "f\x00f" {
		t.Errorf("bin.dat = %q, want theirs", data)
	}
	if err := repo.ContinueOperation(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAddAddConflict(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "seed.txt", "seed\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "new.txt", "feature new\n")
	commitAll(t, dir, "feature adds")
	runGit(t, dir, "switch", "main")
	write(t, dir, "new.txt", "main new\n")
	commitAll(t, dir, "main adds")
	repo := openRepo(t, dir)
	if err := repo.MergeBranch(ctx, "feature"); err == nil {
		t.Fatal("merge should conflict")
	}
	detail, err := repo.ConflictDetail(ctx, "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Kind() != "add/add" || detail.Base.Present || !detail.Editable() {
		t.Fatalf("add/add = kind %q base %v editable %v",
			detail.Kind(), detail.Base.Present, detail.Editable())
	}
	resolved, err := ResolveChunk(detail.Worktree, 0, AcceptBoth)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.ApplyResolution(ctx, "new.txt", resolved, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "new.txt"))
	if string(data) != "main new\nfeature new\n" {
		t.Errorf("add/add resolved = %q", data)
	}
}

func TestApplyPreservesExecutableMode(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "run.sh", "#!/bin/sh\necho shared\n")
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "run.sh", "#!/bin/sh\necho feature\n")
	commitAll(t, dir, "feature")
	runGit(t, dir, "switch", "main")
	write(t, dir, "run.sh", "#!/bin/sh\necho main\n")
	commitAll(t, dir, "main")
	repo := openRepo(t, dir)
	if err := repo.MergeBranch(ctx, "feature"); err == nil {
		t.Fatal("merge should conflict")
	}
	detail, err := repo.ConflictDetail(ctx, "run.sh")
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := ResolveChunk(detail.Worktree, 0, AcceptOurs)
	if err := repo.ApplyResolution(ctx, "run.sh", resolved, false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("mode = %v, want executable preserved", info.Mode())
	}
}
