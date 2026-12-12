package git

import (
	"context"
	"strings"
	"testing"
)

func TestReflogHeadAndBranch(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "f.txt", "one\n")
	commitAll(t, dir, "first")
	write(t, dir, "f.txt", "two\n")
	commitAll(t, dir, "second")
	write(t, dir, "f.txt", "two amended\n")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "--amend", "-m", "second amended")
	runGit(t, dir, "reset", "--hard", "HEAD~1")
	repo := openRepo(t, dir)

	entries, err := repo.Reflog(ctx, "HEAD", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 4 {
		t.Fatalf("HEAD reflog = %+v, want at least 4 entries", entries)
	}
	if entries[0].Selector != "HEAD@{0}" || entries[0].Action != "reset" ||
		entries[0].Subject != "first" || entries[0].Date.IsZero() {
		t.Fatalf("newest HEAD entry = %+v", entries[0])
	}
	var sawAmend bool
	for i, entry := range entries {
		if entry.Selector != "HEAD@{"+string(rune('0'+i))+"}" {
			t.Fatalf("entry %d selector = %q", i, entry.Selector)
		}
		if entry.Action == "commit (amend)" && entry.Subject == "second amended" {
			sawAmend = true
		}
	}
	if !sawAmend {
		t.Fatalf("no amend entry in %+v", entries)
	}

	limited, err := repo.Reflog(ctx, "HEAD", 2)
	if err != nil || len(limited) != 2 {
		t.Fatalf("limited reflog = %d entries, %v", len(limited), err)
	}

	branch, err := repo.Reflog(ctx, "main", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(branch) == 0 || branch[0].Ref != "main" ||
		!strings.HasPrefix(branch[0].Selector, "main@{") {
		t.Fatalf("branch reflog = %+v", branch)
	}

	// Missing reflog is empty, not an error; bad refs are refused.
	if missing, err := repo.Reflog(ctx, "no-such-branch", 0); err != nil || len(missing) != 0 {
		t.Fatalf("missing reflog = %v, %v", missing, err)
	}
	for _, bad := range []string{"-x", "a b", "a..b", "main@{0}", ""} {
		if _, err := repo.Reflog(ctx, bad, 0); err == nil {
			t.Fatalf("reflog ref %q accepted", bad)
		}
	}

	if expiry := repo.ReflogExpiry(ctx); !strings.Contains(expiry, "90 days") ||
		!strings.Contains(expiry, "30 days") {
		t.Fatalf("default expiry = %q", expiry)
	}
	// Via environment config: this machine's git wrapper strips
	// gc.* keys from repository config files, and env config is
	// the same git config the engine reads in production.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "gc.reflogExpire")
	t.Setenv("GIT_CONFIG_VALUE_0", "10 days")
	if expiry := repo.ReflogExpiry(ctx); !strings.Contains(expiry, "10 days") {
		t.Fatalf("configured expiry = %q", expiry)
	}
}
