package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangelistPersistenceMoveDeleteDraft(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	state, err := repo.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Active().Name != "Default" || len(state.Lists) != 1 {
		t.Fatalf("fresh state = %+v", state)
	}
	feature, err := state.Create("feature")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.Create("Feature"); err == nil {
		t.Fatal("duplicate name (case-insensitive) accepted")
	}
	if err := state.SetActive(feature.ID); err != nil {
		t.Fatal(err)
	}
	state.SetMessage(feature.ID, "wip feature")
	state.SetMessage(DefaultChangelistID, "wip default")

	// New change lands in the active list; moving works.
	write(t, dir, "a.txt", "two\n")
	changes, err := repo.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Reconcile(changes) {
		t.Fatal("reconcile should record the new path")
	}
	if got := state.ListOf("a.txt"); got != feature.ID {
		t.Fatalf("a.txt in %s, want active feature list", got)
	}
	if err := state.Assign([]string{"a.txt"}, DefaultChangelistID); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveChangelists(ctx, state); err != nil {
		t.Fatal(err)
	}
	// Storage is inside .git, never the working tree.
	if _, err := os.Stat(filepath.Join(dir, ".git", "headlane", "changelists.json")); err != nil {
		t.Fatal(err)
	}
	if changes, _ := repo.Status(ctx); len(changes) != 1 {
		t.Fatalf("changelist storage polluted status: %+v", changes)
	}

	loaded, err := repo.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ActiveID != feature.ID || loaded.ListOf("a.txt") != DefaultChangelistID {
		t.Fatalf("loaded = %+v", loaded)
	}
	if l, _ := loaded.List(feature.ID); l.Message != "wip feature" {
		t.Fatalf("feature draft = %q", l.Message)
	}
	if l, _ := loaded.List(DefaultChangelistID); l.Message != "wip default" {
		t.Fatalf("default draft = %q", l.Message)
	}

	// Rename, then delete: files and active fall back to Default.
	if err := loaded.Rename(feature.ID, "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := loaded.Assign([]string{"a.txt"}, feature.ID); err != nil {
		t.Fatal(err)
	}
	if err := loaded.Delete(feature.ID); err != nil {
		t.Fatal(err)
	}
	if loaded.ActiveID != DefaultChangelistID || loaded.ListOf("a.txt") != DefaultChangelistID {
		t.Fatalf("after delete = %+v", loaded)
	}
	if err := loaded.Delete(DefaultChangelistID); err == nil {
		t.Fatal("deleting Default accepted")
	}

	// Vanished paths drop out of assignments.
	runGit(t, dir, "checkout", "--", "a.txt")
	changes, _ = repo.Status(ctx)
	if !loaded.Reconcile(changes) || len(loaded.Assignments) != 0 {
		t.Fatalf("assignments after clean = %+v", loaded.Assignments)
	}
}

func TestChangelistCorruptFile(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	file := filepath.Join(dir, ".git", "headlane", "changelists.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	state, err := repo.LoadChangelists(context.Background())
	if err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("err = %v, want corrupt named", err)
	}
	if state.Active().Name != "Default" {
		t.Fatalf("state = %+v, want Default fallback", state)
	}
}

func TestCommitScopedOnlyActiveListStaged(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "b.txt", "one\n")
	write(t, dir, "c.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// a: staged + further unstaged edit (partial). b: staged, in
	// another list. c: staged rename target in another list.
	write(t, dir, "a.txt", "two\n")
	write(t, dir, "b.txt", "two\n")
	runGit(t, dir, "add", "a.txt", "b.txt")
	write(t, dir, "a.txt", "three\n")
	runGit(t, dir, "mv", "c.txt", "c2.txt")

	hash, err := repo.CommitScoped(ctx, "only a", []string{"a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" {
		t.Fatal("no hash")
	}
	// Commit contains exactly a.txt at its staged content.
	out := gitOut(t, dir, "show", "--format=", "--name-only", "HEAD")
	if out != "a.txt" {
		t.Fatalf("committed files = %q, want a.txt only", out)
	}
	if got := gitOut(t, dir, "show", "HEAD:a.txt"); got != "two" {
		t.Fatalf("committed a.txt = %q, want staged %q", got, "two")
	}
	// b and the rename stay staged; a's later edit stays unstaged.
	changes, err := repo.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]Change{}
	for _, c := range changes {
		byPath[c.Path] = c
	}
	if c := byPath["a.txt"]; c.Staged() || c.Worktree != 'M' {
		t.Errorf("a.txt = %+v, want unstaged modification only", c)
	}
	if c := byPath["b.txt"]; !c.Staged() {
		t.Errorf("b.txt = %+v, want still staged", c)
	}
	if c, ok := byPath["c2.txt"]; !ok || c.OrigPath != "c.txt" || !c.Staged() {
		t.Errorf("c2.txt = %+v (present %v), want staged rename intact", c, ok)
	}
	if _, ok := byPath["c.txt"]; ok {
		t.Errorf("c.txt reappeared: rename was split by scoping: %+v", changes)
	}
	// No temp index left behind.
	entries, _ := os.ReadDir(filepath.Join(dir, ".git"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "headlane-index-") {
			t.Errorf("temp index left behind: %s", e.Name())
		}
	}
}

func TestCommitScopedGuards(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", "two\n")
	runGit(t, dir, "add", "a.txt")
	if _, err := repo.CommitScoped(ctx, "x", []string{"other.txt"}); err != ErrNothingStaged {
		t.Fatalf("err = %v, want ErrNothingStaged", err)
	}
	if _, err := repo.CommitScoped(ctx, " ", []string{"a.txt"}); err != ErrEmptyMessage {
		t.Fatalf("err = %v, want ErrEmptyMessage", err)
	}
	// Everything in scope: plain commit path.
	if _, err := repo.CommitScoped(ctx, "all", []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
}
