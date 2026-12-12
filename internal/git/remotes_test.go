package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeleteRemoteBranch(t *testing.T) {
	bare, one, _ := remoteSetup(t)
	ctx := context.Background()
	repo := openRepo(t, one)

	// A second branch on the remote, tracked locally.
	runGit(t, one, "branch", "feature")
	runGit(t, one, "push", "origin", "feature")
	if bareRef(t, bare, "refs/heads/feature") == "" {
		t.Fatal("setup: feature not on bare remote")
	}
	if bareRef(t, one, "refs/remotes/origin/feature") == "" {
		t.Fatal("setup: origin/feature not tracked locally")
	}

	if err := repo.DeleteRemoteBranch(ctx, "origin", "feature"); err != nil {
		t.Fatal(err)
	}
	if got := bareRef(t, bare, "refs/heads/feature"); got != "" {
		t.Fatalf("feature still on bare remote at %s", got)
	}
	if got := bareRef(t, one, "refs/remotes/origin/feature"); got != "" {
		t.Fatalf("origin/feature still tracked locally at %s", got)
	}
	// The local branch is untouched; only the remote one is gone.
	if got := bareRef(t, one, "refs/heads/feature"); got == "" {
		t.Fatal("local feature branch was deleted too")
	}

	// Deleting again is git's error, verbatim.
	err := repo.DeleteRemoteBranch(ctx, "origin", "feature")
	if err == nil || !strings.Contains(err.Error(), "unable to delete 'feature'") {
		t.Fatalf("delete nonexistent = %v, want git's verbatim refusal", err)
	}
}

func TestAddRemoteAndFetchRemote(t *testing.T) {
	bare, _, two := remoteSetup(t)
	ctx := context.Background()

	// two pushes a branch one has never seen.
	runGit(t, two, "checkout", "-b", "topic")
	write(t, two, "topic.txt", "topic\n")
	commitAll(t, two, "topic work")
	runGit(t, two, "push", "origin", "topic")

	// A fresh repo with no remotes defines one and fetches it.
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	if err := repo.AddRemote(ctx, "upstream", bare); err != nil {
		t.Fatal(err)
	}
	remotes, err := repo.Remotes(ctx)
	if err != nil || len(remotes) != 1 || remotes[0].Name != "upstream" || remotes[0].URL != bare {
		t.Fatalf("Remotes = %+v, %v", remotes, err)
	}
	// Defining does not fetch: no remote branches yet.
	if got := bareRef(t, dir, "refs/remotes/upstream/main"); got != "" {
		t.Fatalf("upstream/main exists before fetch at %s", got)
	}
	if err := repo.FetchRemote(ctx, "upstream"); err != nil {
		t.Fatal(err)
	}
	if got := bareRef(t, dir, "refs/remotes/upstream/main"); got == "" {
		t.Fatal("upstream/main missing after FetchRemote")
	}
	if got := bareRef(t, dir, "refs/remotes/upstream/topic"); got == "" {
		t.Fatal("upstream/topic missing after FetchRemote")
	}

	// A duplicate name is git's refusal, verbatim, and the
	// original remote keeps its URL.
	err = repo.AddRemote(ctx, "upstream", "/somewhere/else.git")
	if err == nil || !strings.Contains(err.Error(), "remote upstream already exists") {
		t.Fatalf("duplicate AddRemote = %v, want git's verbatim refusal", err)
	}
	remotes, err = repo.Remotes(ctx)
	if err != nil || len(remotes) != 1 || remotes[0].URL != bare {
		t.Fatalf("Remotes after duplicate = %+v, %v", remotes, err)
	}
}

func TestRemoteFlagInjectionRejected(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	for name, call := range map[string]func() error{
		"delete flag remote":  func() error { return repo.DeleteRemoteBranch(ctx, "-f", "main") },
		"delete flag branch":  func() error { return repo.DeleteRemoteBranch(ctx, "origin", "--force") },
		"delete empty remote": func() error { return repo.DeleteRemoteBranch(ctx, "", "main") },
		"delete empty branch": func() error { return repo.DeleteRemoteBranch(ctx, "origin", "") },
		"delete refspec":      func() error { return repo.DeleteRemoteBranch(ctx, "origin", "main:other") },
		"add flag name":       func() error { return repo.AddRemote(ctx, "-f", "/tmp/x.git") },
		"add slash name":      func() error { return repo.AddRemote(ctx, "a/b", "/tmp/x.git") },
		"add space name":      func() error { return repo.AddRemote(ctx, "a b", "/tmp/x.git") },
		"add empty name":      func() error { return repo.AddRemote(ctx, "", "/tmp/x.git") },
		"add flag url":        func() error { return repo.AddRemote(ctx, "ok", "--upload-pack=touch") },
		"add empty url":       func() error { return repo.AddRemote(ctx, "ok", "  ") },
		"fetch flag name":     func() error { return repo.FetchRemote(ctx, "--all") },
		"fetch empty name":    func() error { return repo.FetchRemote(ctx, "") },
	} {
		if err := call(); err == nil {
			t.Errorf("%s: no error, want rejection before git runs", name)
		}
	}
	// None of the rejected calls defined a remote.
	remotes, err := repo.Remotes(ctx)
	if err != nil || len(remotes) != 0 {
		t.Fatalf("Remotes = %+v, %v, want none", remotes, err)
	}
}

func TestIdentity(t *testing.T) {
	ctx := context.Background()

	// Set locally (initRepo configures alice): returned as-is.
	dir := initRepo(t)
	repo := openRepo(t, dir)
	name, email, err := repo.Identity(ctx)
	if err != nil || name != "alice" || email != "alice@example.com" {
		t.Fatalf("Identity = %q, %q, %v", name, email, err)
	}

	// Unset everywhere: empty strings, nil error. Isolate the
	// global/system config so the developer's own identity
	// cannot leak into the test.
	bare := t.TempDir()
	runGit(t, bare, "init", "-b", "main")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(bare, "no-global-config"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	repo = openRepo(t, bare)
	name, email, err = repo.Identity(ctx)
	if err != nil || name != "" || email != "" {
		t.Fatalf("unset Identity = %q, %q, %v, want empty, empty, nil", name, email, err)
	}

	// Only one of the pair set: the other stays empty.
	runGit(t, bare, "config", "user.name", "carol")
	name, email, err = repo.Identity(ctx)
	if err != nil || name != "carol" || email != "" {
		t.Fatalf("partial Identity = %q, %q, %v", name, email, err)
	}
}
