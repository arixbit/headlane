package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBisectFindsFirstBad(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	var hashes []string
	for i := 1; i <= 8; i++ {
		content := "good\n"
		if i >= 6 {
			content = "bad\n" // bug introduced at commit 6
		}
		write(t, dir, "f.txt", content)
		write(t, dir, "n.txt", fmt.Sprintf("%d\n", i))
		commitAll(t, dir, fmt.Sprintf("c%d", i))
		hashes = append(hashes, headHash(t, dir))
	}
	repo := openRepo(t, dir)

	if state, err := repo.BisectStatus(ctx); err != nil || state.Active {
		t.Fatalf("status before start = %+v, %v", state, err)
	}
	if _, err := repo.BisectStart(ctx, "", ""); err == nil {
		t.Fatal("bisect start without good accepted")
	}
	if _, err := repo.BisectMark(ctx, "maybe"); err == nil {
		t.Fatal("invalid mark accepted")
	}
	if _, err := repo.BisectMark(ctx, "good"); err == nil {
		t.Fatal("mark without a session accepted")
	}
	if err := repo.BisectReset(ctx); err == nil {
		t.Fatal("reset without a session accepted")
	}

	// Dirty tracked tree refuses, naming the file.
	write(t, dir, "f.txt", "dirty\n")
	if _, err := repo.BisectStart(ctx, "", hashes[0]); err == nil ||
		!strings.Contains(err.Error(), "f.txt") {
		t.Fatalf("dirty bisect start = %v, want refusal naming f.txt", err)
	}
	runGit(t, dir, "checkout", "--", "f.txt")

	state, err := repo.BisectStart(ctx, "", hashes[0])
	if err != nil {
		t.Fatal(err)
	}
	if !state.Active || state.Done || state.Current == "" || state.Remaining == 0 || state.Steps == 0 {
		t.Fatalf("after start = %+v", state)
	}
	if _, err := repo.BisectStart(ctx, "", hashes[0]); err == nil {
		t.Fatal("second bisect start accepted mid-session")
	}

	for step := 0; step < 10 && !state.Done; step++ {
		content, err := os.ReadFile(filepath.Join(dir, "f.txt"))
		if err != nil {
			t.Fatal(err)
		}
		mark := "good"
		if strings.TrimSpace(string(content)) == "bad" {
			mark = "bad"
		}
		if state, err = repo.BisectMark(ctx, mark); err != nil {
			t.Fatal(err)
		}
	}
	if !state.Done || state.FirstBad != hashes[5] {
		t.Fatalf("bisect result = %+v, want first bad %s (c6)", state, hashes[5])
	}

	if err := repo.BisectReset(ctx); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "main" || repo.Head != hashes[7] {
		t.Fatalf("after reset branch=%q head=%q, want main at c8", repo.Branch, repo.Head)
	}
	if state, err := repo.BisectStatus(ctx); err != nil || state.Active {
		t.Fatalf("status after reset = %+v, %v", state, err)
	}
}
