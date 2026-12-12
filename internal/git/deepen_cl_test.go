package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageUnstageChangesBatch(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "b.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", "two\n")
	write(t, dir, "b.txt", "two\n")
	write(t, dir, "new.txt", "new\n")
	changes := changesFor(t, repo, "a.txt", "b.txt", "new.txt")
	if err := repo.StageChanges(ctx, changes); err != nil {
		t.Fatal(err)
	}
	staged, _ := repo.StagedFiles(ctx)
	if len(staged) != 3 {
		t.Fatalf("staged = %v, want 3", staged)
	}
	if err := repo.UnstageChanges(ctx, changesFor(t, repo, "a.txt", "b.txt", "new.txt")); err != nil {
		t.Fatal(err)
	}
	staged, _ = repo.StagedFiles(ctx)
	if len(staged) != 0 {
		t.Fatalf("staged after unstage = %v", staged)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "two\n" {
		t.Fatalf("worktree touched: %q", data)
	}
}

func TestUnshelvePartialAndRename(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "b.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", "two\n")
	write(t, dir, "b.txt", "two\n")
	write(t, dir, "notes.txt", "untracked\n")
	shelf, err := repo.Shelve(ctx, "both", changesFor(t, repo, "a.txt", "b.txt", "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// Partial + removeAfter refuses.
	if _, err := repo.UnshelveWithOptions(ctx, shelf.ID,
		UnshelveOptions{Paths: []string{"a.txt"}, RemoveAfter: true}); err == nil {
		t.Fatal("partial removeAfter should refuse")
	}
	applied, err := repo.UnshelveWithOptions(ctx, shelf.ID,
		UnshelveOptions{Paths: []string{"a.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(applied.Paths()) != 1 || applied.Paths()[0] != "a.txt" {
		t.Fatalf("applied = %+v", applied)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "two\n" {
		t.Fatalf("a.txt = %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "b.txt")); string(data) != "one\n" {
		t.Fatalf("b.txt should stay shelved, = %q", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); !os.IsNotExist(err) {
		t.Fatal("notes.txt should stay shelved")
	}
	// Shelf intact for the remainder.
	renamed, err := repo.RenameShelf(ctx, shelf.ID, "rest")
	if err != nil || renamed.Name != "rest" {
		t.Fatalf("rename = %+v %v", renamed, err)
	}
	if _, err := repo.RenameShelf(ctx, shelf.ID, "  "); err == nil {
		t.Fatal("empty rename should refuse")
	}
	if _, err := repo.UnshelveWithOptions(ctx, shelf.ID,
		UnshelveOptions{Paths: []string{"b.txt", "notes.txt"}}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "b.txt")); string(data) != "two\n" {
		t.Fatalf("b.txt = %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(data) != "untracked\n" {
		t.Fatalf("notes.txt = %q", data)
	}
}

func TestUnshelveUnstagedArrival(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", "two\n")
	shelf, err := repo.Shelve(ctx, "s", changesFor(t, repo, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UnshelveWithOptions(ctx, shelf.ID, UnshelveOptions{Unstaged: true}); err != nil {
		t.Fatal(err)
	}
	staged, _ := repo.StagedFiles(ctx)
	if len(staged) != 0 {
		t.Fatalf("arrived staged: %v", staged)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "two\n" {
		t.Fatalf("a.txt = %q", data)
	}
}

func TestUnshelveUnstagedAfterHeadMoved(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\ntwo\nthree\n")
	write(t, dir, "other.txt", "x\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", "ONE\ntwo\nthree\n")
	shelf, err := repo.Shelve(ctx, "s", changesFor(t, repo, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// HEAD moves on a different line; plain apply fails, 3way merges.
	write(t, dir, "a.txt", "one\ntwo\nTHREE\n")
	commitAll(t, dir, "second")
	if _, err := repo.UnshelveWithOptions(ctx, shelf.ID, UnshelveOptions{Unstaged: true}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "ONE\ntwo\nTHREE\n" {
		t.Fatalf("merged a.txt = %q", data)
	}
	staged, _ := repo.StagedFiles(ctx)
	if len(staged) != 0 {
		t.Fatalf("arrived staged after 3way: %v", staged)
	}
}

func TestUnshelveUnstagedRefusesOverStaged(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\ntwo\nthree\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", "ONE\ntwo\nthree\n")
	shelf, err := repo.Shelve(ctx, "s", changesFor(t, repo, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "one\ntwo\nTHREE\n")
	commitAll(t, dir, "second")
	// User's own staged change on the same file.
	write(t, dir, "a.txt", "one\nTWO\nTHREE\n")
	runGit(t, dir, "add", "a.txt")
	_, err = repo.UnshelveWithOptions(ctx, shelf.ID, UnshelveOptions{Unstaged: true})
	if err == nil || !strings.Contains(err.Error(), "already has staged") {
		t.Fatalf("err = %v", err)
	}
	// Nothing applied, shelf kept, staged work intact.
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one\nTWO\nTHREE\n" {
		t.Fatalf("a.txt = %q", data)
	}
	shelves, _ := repo.ListShelves(ctx)
	if len(shelves) != 1 {
		t.Fatalf("shelves = %+v", shelves)
	}
}
