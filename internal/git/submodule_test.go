package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// allowFileProtocol permits local-path submodule clones in this
// test process only. Production code never sets protocol.file.allow;
// the setting goes through the environment because this machine's
// git wrapper strips the key from repository config files.
func allowFileProtocol(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")
}

func headHash(t *testing.T, dir string) string {
	t.Helper()
	out, err := ExecRunner{}.Run(context.Background(), dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func onlySubmodule(t *testing.T, repo *Repo) Submodule {
	t.Helper()
	subs, err := repo.Submodules(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 1 {
		t.Fatalf("submodules = %+v, want exactly one", subs)
	}
	return subs[0]
}

func TestSubmoduleLifecycle(t *testing.T) {
	allowFileProtocol(t)
	ctx := context.Background()

	sub := initRepo(t)
	write(t, sub, "f.txt", "sub one\n")
	commitAll(t, sub, "sub first")
	subHead := headHash(t, sub)

	super := initRepo(t)
	write(t, super, "top.txt", "top\n")
	commitAll(t, super, "top")
	repo := openRepo(t, super)

	if subs, err := repo.Submodules(ctx); err != nil || len(subs) != 0 {
		t.Fatalf("no submodules yet: %v %v", subs, err)
	}
	// Flag-like URL and escaping path are refused before git runs.
	if err := repo.SubmoduleAdd(ctx, "--upload-pack=touch /tmp/pwn", "libs/x", nil); err == nil {
		t.Fatal("flag-like submodule URL accepted")
	}
	if err := repo.SubmoduleAdd(ctx, sub, "../escape", nil); err == nil {
		t.Fatal("escaping submodule path accepted")
	}
	if err := repo.SubmoduleRemove(ctx, "libs/nope"); err == nil {
		t.Fatal("removing an unknown submodule accepted")
	}

	if err := repo.SubmoduleAdd(ctx, sub, "libs/sub", nil); err != nil {
		t.Fatal(err)
	}
	got := onlySubmodule(t, repo)
	if got.Path != "libs/sub" || got.URL != sub || got.Head != subHead ||
		got.CheckedOut != subHead || got.Uninitialized || got.Dirty || got.NewCommits {
		t.Fatalf("after add: %+v", got)
	}
	commitAll(t, super, "add submodule")

	// Dirty inside the submodule shows as Dirty.
	subDir := filepath.Join(super, "libs", "sub")
	write(t, subDir, "f.txt", "edited\n")
	if got := onlySubmodule(t, repo); !got.Dirty {
		t.Fatalf("dirty inside not reported: %+v", got)
	}
	runGit(t, subDir, "checkout", "--", "f.txt")

	// A new commit inside shows as NewCommits; update returns to
	// the recorded commit.
	write(t, subDir, "f.txt", "sub two\n")
	commitAll(t, subDir, "sub second")
	got = onlySubmodule(t, repo)
	if !got.NewCommits || got.CheckedOut == got.Head {
		t.Fatalf("new commit inside not reported: %+v", got)
	}
	if err := repo.SubmoduleUpdate(ctx, "libs/sub", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := onlySubmodule(t, repo); got.NewCommits || got.CheckedOut != subHead {
		t.Fatalf("after update: %+v", got)
	}

	// Deinit shows Uninitialized; init registers, update restores.
	runGit(t, super, "submodule", "deinit", "-f", "--", "libs/sub")
	got = onlySubmodule(t, repo)
	if !got.Uninitialized || got.CheckedOut != "" || got.Head != subHead {
		t.Fatalf("after deinit: %+v", got)
	}
	if err := repo.SubmoduleInit(ctx, "libs/sub", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.SubmoduleUpdate(ctx, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if got := onlySubmodule(t, repo); got.Uninitialized || got.CheckedOut != subHead {
		t.Fatalf("after init+update: %+v", got)
	}

	// Sync copies the .gitmodules URL back over a drifted config.
	runGit(t, super, "config", "submodule.libs/sub.url", "/nonexistent")
	if err := repo.SubmoduleSync(ctx, "libs/sub", false); err != nil {
		t.Fatal(err)
	}
	out, err := ExecRunner{}.Run(ctx, super, "config", "--get", "submodule.libs/sub.url")
	if err != nil || strings.TrimSpace(string(out)) != sub {
		t.Fatalf("after sync config url = %q, %v; want %q", out, err, sub)
	}

	// Remove: gone from list, .gitmodules, index and worktree;
	// .git/modules remains by design.
	if err := repo.SubmoduleRemove(ctx, "libs/sub"); err != nil {
		t.Fatal(err)
	}
	if subs, err := repo.Submodules(ctx); err != nil || len(subs) != 0 {
		t.Fatalf("after remove: %v %v", subs, err)
	}
	if _, err := os.Stat(filepath.Join(super, ".gitmodules")); !os.IsNotExist(err) {
		t.Fatalf(".gitmodules still present after removing last submodule: %v", err)
	}
	if _, err := os.Stat(subDir); !os.IsNotExist(err) {
		t.Fatalf("submodule worktree still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(super, ".git", "modules")); err != nil {
		t.Fatalf(".git/modules should remain for recovery: %v", err)
	}
	commitAll(t, super, "remove submodule")
	if changes, err := repo.Status(ctx); err != nil || len(changes) != 0 {
		t.Fatalf("status after remove+commit = %v, %v", changes, err)
	}
}
