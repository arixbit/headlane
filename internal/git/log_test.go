package git

import (
	"context"
	"testing"
)

// logIndex finds a row by hash, -1 when absent.
func logIndex(commits []Commit, hash string) int {
	for i, c := range commits {
		if c.Hash == hash {
			return i
		}
	}
	return -1
}

func TestLogIncludesStashAboveBase(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()
	base := repo.Head

	// Staged + unstaged + untracked, so the stash commit gets all
	// three parents (base, index, untracked-files).
	write(t, dir, "a.txt", "two\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "b.txt", "bee two\n")
	write(t, dir, "new.txt", "untracked\n")
	if err := repo.StashPush(ctx, "work in progress", true, false); err != nil {
		t.Fatal(err)
	}
	stashes, err := repo.Stashes(ctx)
	if err != nil || len(stashes) != 1 {
		t.Fatalf("Stashes = %+v, %v", stashes, err)
	}
	stash := stashes[0]
	if len(stash.Parents) != 3 {
		t.Fatalf("setup: stash parents = %v, want base+index+untracked", stash.Parents)
	}

	commits, err := repo.Log(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 {
		t.Fatalf("Log = %+v, want stash row + base commit", commits)
	}
	row := commits[0]
	if row.Hash != stash.Hash || row.StashRef != "stash@{0}" {
		t.Fatalf("first row = %+v, want stash@{0} %s", row, stash.Hash)
	}
	if row.Subject != "work in progress" {
		t.Fatalf("stash subject = %q, want the stash message", row.Subject)
	}
	if len(row.Parents) != 1 || row.Parents[0] != base {
		t.Fatalf("stash parents = %v, want only base %s", row.Parents, base)
	}
	if commits[1].Hash != base || commits[1].StashRef != "" {
		t.Fatalf("second row = %+v, want plain base commit", commits[1])
	}
	// Neither the index commit nor the untracked-files commit is
	// a Log row.
	for _, extra := range stash.Parents[1:] {
		if logIndex(commits, extra) >= 0 {
			t.Fatalf("stash parent %s leaked into Log: %+v", extra, commits)
		}
	}

	// CommitFiles on the stash row diffs tracked changes against
	// the base; the stashed untracked file is the known limit
	// (StashFiles includes it).
	files, err := repo.CommitFiles(ctx, row)
	if err != nil {
		t.Fatal(err)
	}
	paths := make(map[string]bool, len(files))
	for _, f := range files {
		paths[f.Path] = true
	}
	if !paths["a.txt"] || !paths["b.txt"] {
		t.Fatalf("CommitFiles(stash) = %+v, want a.txt and b.txt", files)
	}
	if paths["new.txt"] {
		t.Fatalf("CommitFiles(stash) = %+v, untracked new.txt should not be in the base diff", files)
	}
}

func TestLogMultipleStashesNewestFirstAboveBase(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()
	base := repo.Head

	write(t, dir, "a.txt", "older stash\n")
	if err := repo.StashPush(ctx, "older", false, false); err != nil {
		t.Fatal(err)
	}
	// A newer commit on top, then a second stash based on it, so
	// the two stashes have different bases.
	write(t, dir, "c.txt", "see\n")
	commitAll(t, dir, "second")
	repo = openRepo(t, dir)
	newBase := repo.Head
	write(t, dir, "a.txt", "newer stash\n")
	if err := repo.StashPush(ctx, "newer", false, false); err != nil {
		t.Fatal(err)
	}
	// A third stash on the same base as the second.
	write(t, dir, "b.txt", "bee newer\n")
	if err := repo.StashPush(ctx, "newest", false, false); err != nil {
		t.Fatal(err)
	}

	stashes, err := repo.Stashes(ctx)
	if err != nil || len(stashes) != 3 {
		t.Fatalf("Stashes = %+v, %v", stashes, err)
	}
	// stash@{0}=newest, @{1}=newer (both on newBase), @{2}=older (on base).
	commits, err := repo.Log(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantOrder := []string{
		stashes[0].Hash, stashes[1].Hash, newBase, stashes[2].Hash, base,
	}
	if len(commits) != len(wantOrder) {
		t.Fatalf("Log has %d rows, want %d: %+v", len(commits), len(wantOrder), commits)
	}
	for i, hash := range wantOrder {
		if commits[i].Hash != hash {
			t.Fatalf("Log[%d] = %s (%q), want %s; full log %+v",
				i, commits[i].Hash, commits[i].Subject, hash, commits)
		}
	}
	for i, ref := range []string{"stash@{0}", "stash@{1}", "", "stash@{2}", ""} {
		if commits[i].StashRef != ref {
			t.Fatalf("Log[%d].StashRef = %q, want %q", i, commits[i].StashRef, ref)
		}
	}
	// Child-above-parent holds for every row whose parent is listed.
	for i, c := range commits {
		for _, parent := range c.Parents {
			if j := logIndex(commits, parent); j >= 0 && j < i {
				t.Fatalf("parent %s of row %d sits above it at %d", parent, i, j)
			}
		}
	}
}

func TestLogStashBaseOutsideLimitAppends(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()

	write(t, dir, "a.txt", "stashed\n")
	if err := repo.StashPush(ctx, "on first", false, false); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "c.txt", "see\n")
	commitAll(t, dir, "second")
	repo = openRepo(t, dir)

	// Limit 1 lists only "second"; the stash's base is cut off,
	// so the stash row appends after the listed history.
	commits, err := repo.Log(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || commits[0].Subject != "second" ||
		commits[1].StashRef != "stash@{0}" {
		t.Fatalf("Log(limit 1) = %+v, want [second, stash@{0}]", commits)
	}
}

func TestLogNoStashesAndEmptyRepoUnchanged(t *testing.T) {
	_, repo := stashRepo(t)
	ctx := context.Background()
	commits, err := repo.Log(ctx, 0)
	if err != nil || len(commits) != 1 || commits[0].StashRef != "" {
		t.Fatalf("Log without stashes = %+v, %v", commits, err)
	}

	empty := openRepo(t, initRepo(t))
	commits, err = empty.Log(ctx, 0)
	if err != nil || len(commits) != 0 {
		t.Fatalf("Log of empty repo = %+v, %v", commits, err)
	}
}
