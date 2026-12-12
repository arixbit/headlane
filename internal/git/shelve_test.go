package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func changesFor(t *testing.T, repo *Repo, paths ...string) []Change {
	t.Helper()
	all, err := repo.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []Change
	for _, p := range paths {
		found := false
		for _, c := range all {
			if c.Path == p {
				out = append(out, c)
				found = true
			}
		}
		if !found {
			t.Fatalf("%s not in status %+v", p, all)
		}
	}
	return out
}

func TestShelveUnshelveRoundTrip(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "gone.txt", "bye\n")
	write(t, dir, "bin.dat", "\x00\x01\x02")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// Modified (staged+unstaged), deleted, binary modified,
	// staged-new, untracked: the whole menagerie in one shelf.
	write(t, dir, "a.txt", "two\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "a.txt", "three\n")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "bin.dat", "\x00\x09\x09\x09")
	write(t, dir, "staged.txt", "staged new\n")
	runGit(t, dir, "add", "staged.txt")
	write(t, dir, "notes.txt", "untracked\n")

	shelf, err := repo.Shelve(ctx, "menagerie",
		changesFor(t, repo, "a.txt", "gone.txt", "bin.dat", "staged.txt", "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if shelf.Name != "menagerie" || len(shelf.Files) != 4 || len(shelf.Untracked) != 1 {
		t.Fatalf("shelf = %+v", shelf)
	}
	// Tree is clean and shelf storage does not pollute status.
	if changes, _ := repo.Status(ctx); len(changes) != 0 {
		t.Fatalf("status after shelve = %+v, want clean", changes)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "one\n" {
		t.Fatalf("a.txt after shelve = %q", data)
	}
	shelves, err := repo.ListShelves(ctx)
	if err != nil || len(shelves) != 1 || shelves[0].ID != shelf.ID {
		t.Fatalf("ListShelves = %+v, %v", shelves, err)
	}
	patch, err := repo.ShelfPatch(ctx, shelf.ID)
	if err != nil || !strings.Contains(patch, "three") {
		t.Fatalf("patch preview missing content: %v %q", err, patch)
	}

	// Unshelve onto the clean tree, removing the shelf.
	if _, err := repo.Unshelve(ctx, shelf.ID, true); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "three\n" {
		t.Fatalf("a.txt after unshelve = %q, want shelved content", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "gone.txt")); !os.IsNotExist(err) {
		t.Fatalf("gone.txt should be deleted again, stat err = %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "bin.dat")); string(data) != "\x00\x09\x09\x09" {
		t.Fatalf("bin.dat = %q, want shelved binary", data)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "staged.txt")); string(data) != "staged new\n" {
		t.Fatalf("staged.txt = %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(data) != "untracked\n" {
		t.Fatalf("notes.txt = %q", data)
	}
	if shelves, _ := repo.ListShelves(ctx); len(shelves) != 0 {
		t.Fatalf("shelf not removed after unshelve-remove: %+v", shelves)
	}
}

func TestUnshelveConflictKeepsShelf(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	write(t, dir, "a.txt", "shelved\n")
	shelf, err := repo.Shelve(ctx, "conflict", changesFor(t, repo, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// HEAD moves on the same line: unshelve must conflict, keep
	// the shelf, and leave markers for the merge tool.
	write(t, dir, "a.txt", "moved\n")
	commitAll(t, dir, "moved")
	if _, err := repo.Unshelve(ctx, shelf.ID, true); err == nil {
		t.Fatal("conflicting unshelve succeeded")
	} else if !strings.Contains(err.Error(), "was kept") {
		t.Fatalf("error should say shelf kept: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if !strings.Contains(string(data), "<<<<<<<") || !strings.Contains(string(data), "shelved") {
		t.Fatalf("a.txt = %q, want conflict markers with shelved side", data)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || !c.Conflicted() {
		t.Fatalf("a.txt status = %+v, want conflicted", c)
	}
	if shelves, _ := repo.ListShelves(ctx); len(shelves) != 1 {
		t.Fatalf("shelf lost on conflict: %+v", shelves)
	}
}

func TestUnshelveDirtyNonOverlapAndUntrackedRefusal(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "b.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	write(t, dir, "a.txt", "shelved\n")
	write(t, dir, "notes.txt", "shelved notes\n")
	shelf, err := repo.Shelve(ctx, "dirty", changesFor(t, repo, "a.txt", "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// Dirty elsewhere: unshelve still applies.
	write(t, dir, "b.txt", "dirty\n")
	if _, err := repo.Unshelve(ctx, shelf.ID, false); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "b.txt")); string(data) != "dirty\n" {
		t.Fatalf("b.txt clobbered: %q", data)
	}
	// Shelf kept (removeAfter=false). A different notes.txt now
	// blocks a second unshelve atomically.
	write(t, dir, "notes.txt", "different\n")
	if _, err := repo.Unshelve(ctx, shelf.ID, false); err == nil ||
		!strings.Contains(err.Error(), "already exists with different content") {
		t.Fatalf("err = %v, want untracked refusal", err)
	}
	// Delete shelf explicitly.
	if err := repo.DeleteShelf(ctx, shelf.ID); err != nil {
		t.Fatal(err)
	}
	if shelves, _ := repo.ListShelves(ctx); len(shelves) != 0 {
		t.Fatalf("shelves after delete = %+v", shelves)
	}
	if err := repo.DeleteShelf(ctx, "../escape"); err == nil {
		t.Fatal("path-escaping shelf ID accepted")
	}
}

func TestShelveGuards(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if _, err := repo.Shelve(ctx, "x", nil); err == nil {
		t.Fatal("empty shelve accepted")
	}
	if _, err := repo.Shelve(ctx, "x", []Change{{Index: 'U', Worktree: 'U', Path: "a.txt"}}); err == nil {
		t.Fatal("conflicted shelve accepted")
	}
	// Unborn HEAD: untracked-only shelve works, tracked refuses.
	dir2 := initRepo(t)
	write(t, dir2, "new.txt", "hi\n")
	repo2 := openRepo(t, dir2)
	shelf, err := repo2.Shelve(ctx, "", changesFor(t, repo2, "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if shelf.Name == "" {
		t.Fatal("default shelf name empty")
	}
	if _, err := repo2.Unshelve(ctx, shelf.ID, true); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir2, "new.txt")); string(data) != "hi\n" {
		t.Fatalf("new.txt = %q", data)
	}
}
