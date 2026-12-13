package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeGH installs a fake gh script first on PATH and returns its
// argv log path. The script is /bin/sh with builtins only, so it
// works whatever PATH the test then sets.
func fakeGH(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> \"" + logFile + "\"\n" + body
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return logFile
}

// gitOnlyDir is a PATH containing git and nothing else, so a real
// gh in git's own directory cannot leak into missing-gh cases.
func gitOnlyDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitPath := filepath.Join(gitOnlyPath(t), "git")
	if err := os.Symlink(gitPath, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func exists(t *testing.T, dir, name string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(dir, name))
	if err == nil {
		return true
	}
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	t.Fatal(err)
	return false
}

func TestSparseCheckoutConeAndNonCone(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "README.md", "root\n")
	write(t, dir, "src/a.txt", "a\n")
	write(t, dir, "docs/c.txt", "c\n")
	write(t, dir, "other/d.txt", "d\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	status, err := repo.SparseStatus(ctx)
	if err != nil || status.Enabled || len(status.Patterns) != 0 {
		t.Fatalf("initial status = %+v, %v", status, err)
	}
	if err := repo.SparseSet(ctx, []string{"src"}); err == nil ||
		!strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("set before init = %v, want not-enabled refusal", err)
	}

	// Cone init collapses to root files only.
	if err := repo.SparseInit(ctx, true); err != nil {
		t.Fatal(err)
	}
	status, err = repo.SparseStatus(ctx)
	if err != nil || !status.Enabled || !status.Cone || len(status.Patterns) != 0 {
		t.Fatalf("after cone init = %+v, %v", status, err)
	}
	if !exists(t, dir, "README.md") || exists(t, dir, "src") || exists(t, dir, "docs") {
		t.Fatal("cone init did not collapse to root files")
	}

	if err := repo.SparseSet(ctx, []string{"src"}); err != nil {
		t.Fatal(err)
	}
	if !exists(t, dir, "src/a.txt") || exists(t, dir, "docs") {
		t.Fatal("sparse set src did not materialise only src")
	}
	if err := repo.SparseAdd(ctx, []string{"docs/"}); err != nil {
		t.Fatal(err)
	}
	patterns, err := repo.SparseList(ctx)
	if err != nil || len(patterns) != 2 || patterns[0] != "docs" || patterns[1] != "src" {
		t.Fatalf("patterns = %v, %v", patterns, err)
	}
	if !exists(t, dir, "docs/c.txt") || exists(t, dir, "other") {
		t.Fatal("sparse add docs wrong on disk")
	}

	// Flag-shaped, absolute, escaping and wildcard cone patterns
	// are refused before git runs, leaving the list untouched.
	for _, bad := range []string{"-x", "--skip-checks", "/src", "../etc",
		"src/../docs", "sr*", "!src", "", "  "} {
		if err := repo.SparseSet(ctx, []string{bad}); err == nil {
			t.Errorf("cone pattern %q accepted, want refusal", bad)
		}
	}
	if err := repo.SparseSet(ctx, nil); err == nil {
		t.Error("empty pattern list accepted, want refusal")
	}
	if patterns, _ = repo.SparseList(ctx); len(patterns) != 2 {
		t.Fatalf("patterns after refusals = %v, want unchanged", patterns)
	}

	// "." is root files only; disable restores everything (and
	// git resets the cone flag).
	if err := repo.SparseSet(ctx, []string{"."}); err != nil {
		t.Fatal(err)
	}
	if exists(t, dir, "src") || !exists(t, dir, "README.md") {
		t.Fatal("sparse set . did not collapse to root")
	}
	if err := repo.SparseDisable(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = repo.SparseStatus(ctx)
	if err != nil || status.Enabled || status.Cone || status.Patterns != nil {
		t.Fatalf("after disable = %+v, %v", status, err)
	}
	if !exists(t, dir, "src/a.txt") || !exists(t, dir, "other/d.txt") {
		t.Fatal("disable did not restore the full tree")
	}

	// Non-cone: gitignore-style patterns, leading '/' anchors.
	if err := repo.SparseInit(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := repo.SparseSet(ctx, []string{"/src/", "/*.md"}); err != nil {
		t.Fatal(err)
	}
	status, err = repo.SparseStatus(ctx)
	if err != nil || !status.Enabled || status.Cone ||
		len(status.Patterns) != 2 || status.Patterns[0] != "/src/" {
		t.Fatalf("non-cone status = %+v, %v", status, err)
	}
	if !exists(t, dir, "src/a.txt") || exists(t, dir, "docs") {
		t.Fatal("non-cone set wrong on disk")
	}
	for _, bad := range []string{"-foo", "../etc", "src/../../etc", "//etc", "!"} {
		if err := repo.SparseAdd(ctx, []string{bad}); err == nil {
			t.Errorf("non-cone pattern %q accepted, want refusal", bad)
		}
	}
	if err := repo.SparseDisable(ctx); err != nil {
		t.Fatal(err)
	}
	if !exists(t, dir, "docs/c.txt") {
		t.Fatal("non-cone disable did not restore the tree")
	}
}

func TestCredentialInfoHelpersSSHAndGH(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"id_ed25519.pub", "id_rsa.pub", "id_rsa", "config"} {
		if err := os.WriteFile(filepath.Join(sshDir, name),
			[]byte("ssh-ed25519 AAAA comment\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	repo.sshDir = sshDir

	// Helpers arrive via environment config: scope "command",
	// per-host context preserved, reset entry kept. (Config
	// files would work the same on a real machine.)
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "no-global"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_COUNT", "3")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", "osxkeychain")
	t.Setenv("GIT_CONFIG_KEY_1", "credential.https://github.com.helper")
	t.Setenv("GIT_CONFIG_VALUE_1", "manager")
	t.Setenv("GIT_CONFIG_KEY_2", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_2", "")

	// gh auth status output names a token; none of it may surface.
	fakeGH(t, "echo 'Logged in account alice token ghp_0123456789abcdefghij0123456789' >&2\nexit 0\n")
	info, err := repo.CredentialInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Helpers) != 3 {
		t.Fatalf("helpers = %+v", info.Helpers)
	}
	if info.Helpers[0].Helper != "osxkeychain" || info.Helpers[0].Host != "" ||
		info.Helpers[0].Scope != "command" {
		t.Fatalf("helper[0] = %+v", info.Helpers[0])
	}
	if info.Helpers[1].Host != "https://github.com" || info.Helpers[1].Helper != "manager" {
		t.Fatalf("helper[1] = %+v", info.Helpers[1])
	}
	if info.Helpers[2].Helper != "" {
		t.Fatalf("reset helper = %+v", info.Helpers[2])
	}
	if len(info.SSHKeys) != 2 || info.SSHKeys[0] != "id_ed25519.pub" ||
		info.SSHKeys[1] != "id_rsa.pub" || info.SSHNote != "" {
		t.Fatalf("ssh keys = %v note %q (private key must never list)",
			info.SSHKeys, info.SSHNote)
	}
	if !info.GitHubCLI || !info.GitHubAuthed || info.GitHubNote != "" {
		t.Fatalf("gh verdict = %+v", info)
	}
	if strings.Contains(fmt.Sprintf("%+v", info), "ghp_") {
		t.Fatalf("token leaked into CredentialInfo: %+v", info)
	}
}

func TestCredentialInfoMissingSSHAndGH(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	repo.sshDir = filepath.Join(dir, "no-such-ssh-dir")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, "no-global"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("PATH", gitOnlyDir(t))

	info, err := repo.CredentialInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.SSHKeys) != 0 || info.SSHNote == "" {
		t.Fatalf("ssh = %v note %q, want honest missing note", info.SSHKeys, info.SSHNote)
	}
	if info.GitHubCLI || info.GitHubAuthed ||
		!strings.Contains(info.GitHubNote, "not installed") {
		t.Fatalf("gh missing verdict = %+v", info)
	}

	// Present but unauthenticated: note, no output echoed.
	fakeGH(t, "echo 'not logged in ghp_0123456789abcdefghij0123456789' >&2\nexit 1\n")
	info, err = repo.CredentialInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.GitHubCLI || info.GitHubAuthed ||
		!strings.Contains(info.GitHubNote, "gh auth login") {
		t.Fatalf("gh unauthed verdict = %+v", info)
	}
	if strings.Contains(fmt.Sprintf("%+v", info), "ghp_") {
		t.Fatalf("token leaked into CredentialInfo: %+v", info)
	}
}

func TestSetCredentialHelper(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	home := t.TempDir()
	globalConfig := filepath.Join(home, ".gitconfig")
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	// Local cache: warning names the in-memory semantics, config
	// file carries the helper.
	warning, err := repo.SetCredentialHelper(ctx, CredentialLocal, "cache")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warning, "memory") {
		t.Fatalf("cache warning = %q", warning)
	}
	local, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil || !strings.Contains(string(local), "helper = cache") {
		t.Fatalf("local config after set: %v\n%s", err, local)
	}

	// Global store: warning names plaintext on disk.
	warning, err = repo.SetCredentialHelper(ctx, CredentialGlobal, "store")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warning, "plaintext") {
		t.Fatalf("store warning = %q", warning)
	}
	global, err := os.ReadFile(globalConfig)
	if err != nil || !strings.Contains(string(global), "helper = store") {
		t.Fatalf("global config after set: %v\n%s", err, global)
	}

	// Platform-specific helper on the wrong platform warns.
	if runtime.GOOS != "darwin" {
		warning, err = repo.SetCredentialHelper(ctx, CredentialLocal, "osxkeychain")
		if err != nil || !strings.Contains(warning, "macOS-only") {
			t.Fatalf("osxkeychain on %s: warning %q err %v", runtime.GOOS, warning, err)
		}
	}

	// Unset is idempotent in both scopes.
	for _, scope := range []CredentialScope{CredentialLocal, CredentialGlobal} {
		if _, err := repo.SetCredentialHelper(ctx, scope, ""); err != nil {
			t.Fatalf("unset %s: %v", scope, err)
		}
		if _, err := repo.SetCredentialHelper(ctx, scope, ""); err != nil {
			t.Fatalf("second unset %s: %v", scope, err)
		}
	}
	local, _ = os.ReadFile(filepath.Join(dir, ".git", "config"))
	if strings.Contains(string(local), "helper =") {
		t.Fatalf("local helper survived unset:\n%s", local)
	}

	// Only the known list, only global/local: a shell-command
	// helper can never be planted through this API.
	for _, bad := range []struct {
		scope  CredentialScope
		helper string
	}{
		{CredentialLocal, "!evil-command"},
		{CredentialLocal, "osxkeychain --flag"},
		{CredentialLocal, "/usr/bin/whatever"},
		{"system", "cache"},
		{"", "cache"},
	} {
		if _, err := repo.SetCredentialHelper(ctx, bad.scope, bad.helper); err == nil {
			t.Errorf("SetCredentialHelper(%q, %q) accepted, want refusal",
				bad.scope, bad.helper)
		}
	}
}

func TestRemoteEditRenameRemove(t *testing.T) {
	_, one, _ := remoteSetup(t)
	ctx := context.Background()
	repo := openRepo(t, one)

	// Fetch URL edit, then a separate push URL.
	if err := repo.SetRemoteURL(ctx, "origin", "https://example.com/fetch.git", false); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetRemoteURL(ctx, "origin", "https://example.com/push.git", true); err != nil {
		t.Fatal(err)
	}
	remotes, err := repo.Remotes(ctx)
	if err != nil || len(remotes) != 1 || remotes[0].URL != "https://example.com/fetch.git" {
		t.Fatalf("remotes = %+v, %v", remotes, err)
	}
	out, err := ExecRunner{}.Run(ctx, one, "remote", "get-url", "--push", "origin")
	if err != nil || strings.TrimSpace(string(out)) != "https://example.com/push.git" {
		t.Fatalf("push url = %q, %v", out, err)
	}
	for name, call := range map[string]func() error{
		"flag url":    func() error { return repo.SetRemoteURL(ctx, "origin", "--upload-pack=x", false) },
		"empty url":   func() error { return repo.SetRemoteURL(ctx, "origin", " ", false) },
		"flag name":   func() error { return repo.SetRemoteURL(ctx, "-f", "https://e.c/x.git", false) },
		"missing":     func() error { return repo.SetRemoteURL(ctx, "nope", "https://e.c/x.git", false) },
		"rename flag": func() error { return repo.RenameRemote(ctx, "origin", "-f") },
		"rename slash": func() error {
			return repo.RenameRemote(ctx, "origin", "a/b")
		},
		"rename same":    func() error { return repo.RenameRemote(ctx, "origin", "origin") },
		"rename missing": func() error { return repo.RenameRemote(ctx, "nope", "fork") },
		"remove flag":    func() error { return repo.RemoveRemote(ctx, "--all") },
		"remove missing": func() error { return repo.RemoveRemote(ctx, "nope") },
	} {
		if err := call(); err == nil {
			t.Errorf("%s: no error, want refusal", name)
		}
	}

	// Rename carries tracking refs and branch upstream config.
	if err := repo.RenameRemote(ctx, "origin", "fork"); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, one, "refs/remotes/fork/main") == "" ||
		bareRef(t, one, "refs/remotes/origin/main") != "" {
		t.Fatal("tracking refs did not follow the rename")
	}
	if got := upstreamOf(t, one, "main"); got != "fork/main" {
		t.Fatalf("upstream after rename = %q, want fork/main", got)
	}
	if err := repo.AddRemote(ctx, "upstream", "https://example.com/up.git"); err != nil {
		t.Fatal(err)
	}
	if err := repo.RenameRemote(ctx, "fork", "upstream"); err == nil {
		t.Fatal("rename onto existing remote accepted")
	}

	// Remove drops config, tracking refs and upstream links;
	// the local branch stays.
	if err := repo.RemoveRemote(ctx, "fork"); err != nil {
		t.Fatal(err)
	}
	remotes, err = repo.Remotes(ctx)
	if err != nil || len(remotes) != 1 || remotes[0].Name != "upstream" {
		t.Fatalf("remotes after remove = %+v, %v", remotes, err)
	}
	if bareRef(t, one, "refs/remotes/fork/main") != "" {
		t.Fatal("tracking ref survived remove")
	}
	if got := upstreamOf(t, one, "main"); got != "" {
		t.Fatalf("upstream after remove = %q, want cleared", got)
	}
	if bareRef(t, one, "refs/heads/main") == "" {
		t.Fatal("local branch deleted by remote remove")
	}
}

func TestMergeBranchWithOptions(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	// NoFF + message on a fast-forwardable branch: a real merge
	// commit carrying the message.
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "b.txt", "b\n")
	commitAll(t, dir, "feature work")
	runGit(t, dir, "switch", "main")
	if err := repo.MergeBranchWithOptions(ctx, "feature",
		MergeOptions{NoFF: true, Message: "merge feature please"}); err != nil {
		t.Fatal(err)
	}
	out, err := ExecRunner{}.Run(ctx, dir, "log", "-1", "--format=%P%x00%s")
	if err != nil {
		t.Fatal(err)
	}
	parents, subject, _ := strings.Cut(strings.TrimSpace(string(out)), "\x00")
	if len(strings.Fields(parents)) != 2 || subject != "merge feature please" {
		t.Fatalf("merge commit parents=%q subject=%q", parents, subject)
	}

	// Message alone implies NoFF (never silently dropped).
	runGit(t, dir, "switch", "-c", "feature2")
	write(t, dir, "c.txt", "c\n")
	commitAll(t, dir, "feature2 work")
	runGit(t, dir, "switch", "main")
	if err := repo.MergeBranchWithOptions(ctx, "feature2",
		MergeOptions{Message: "merge feature2"}); err != nil {
		t.Fatal(err)
	}
	out, _ = ExecRunner{}.Run(ctx, dir, "log", "-1", "--format=%P")
	if len(strings.Fields(string(out))) != 2 {
		t.Fatalf("message-only merge fast-forwarded: parents %q", out)
	}

	// Squash: staged, HEAD unmoved, no merge state.
	runGit(t, dir, "switch", "-c", "feature3")
	write(t, dir, "d.txt", "d\n")
	commitAll(t, dir, "feature3 work")
	runGit(t, dir, "switch", "main")
	headBefore := bareRef(t, dir, "HEAD")
	if err := repo.MergeBranchWithOptions(ctx, "feature3",
		MergeOptions{Squash: true}); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, dir, "HEAD") != headBefore {
		t.Fatal("squash merge moved HEAD")
	}
	if c, ok := statusOf(t, repo, "d.txt"); !ok || !c.Staged() {
		t.Fatalf("squashed d.txt status = %+v ok=%v, want staged", c, ok)
	}
	if op, err := repo.OperationState(ctx); err != nil || op != OpNone {
		t.Fatalf("operation after squash = %q, %v", op, err)
	}
	commitAll(t, dir, "squashed feature3")

	// Refusals before git runs.
	for name, call := range map[string]func() error{
		"squash+noff": func() error {
			return repo.MergeBranchWithOptions(ctx, "feature", MergeOptions{Squash: true, NoFF: true})
		},
		"squash+message": func() error {
			return repo.MergeBranchWithOptions(ctx, "feature", MergeOptions{Squash: true, Message: "x"})
		},
		"flag name": func() error {
			return repo.MergeBranchWithOptions(ctx, "--squash", MergeOptions{})
		},
		"empty name": func() error {
			return repo.MergeBranchWithOptions(ctx, " ", MergeOptions{})
		},
		"missing branch": func() error {
			return repo.MergeBranchWithOptions(ctx, "nope", MergeOptions{})
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s: no error, want refusal", name)
		}
	}

	// Conflict leaves a merge in progress, abortable as usual.
	runGit(t, dir, "switch", "-c", "conflict")
	write(t, dir, "a.txt", "theirs\n")
	commitAll(t, dir, "theirs")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "ours\n")
	commitAll(t, dir, "ours")
	if err := repo.MergeBranchWithOptions(ctx, "conflict", MergeOptions{NoFF: true}); err == nil {
		t.Fatal("conflicting merge reported success")
	}
	if op, err := repo.OperationState(ctx); err != nil || op != OpMerge {
		t.Fatalf("operation after conflict = %q, %v", op, err)
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRenameBranchWithUpstream(t *testing.T) {
	_, one, _ := remoteSetup(t)
	ctx := context.Background()
	repo := openRepo(t, one)

	runGit(t, one, "switch", "-c", "feature")
	write(t, one, "f.txt", "f\n")
	commitAll(t, one, "feature work")
	runGit(t, one, "push", "-u", "origin", "feature")
	runGit(t, one, "switch", "main")
	if got := upstreamOf(t, one, "feature"); got != "origin/feature" {
		t.Fatalf("setup upstream = %q", got)
	}

	// Rename + unset: upstream gone, remote branch untouched.
	if err := repo.RenameBranchWithUpstream(ctx, "feature", "renamed", true); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, one, "refs/heads/renamed") == "" ||
		bareRef(t, one, "refs/heads/feature") != "" {
		t.Fatal("branch rename did not happen")
	}
	if got := upstreamOf(t, one, "renamed"); got != "" {
		t.Fatalf("upstream after rename+unset = %q, want cleared", got)
	}
	if bareRef(t, one, "refs/remotes/origin/feature") == "" {
		t.Fatal("remote branch touched by local rename")
	}

	// Rename keeping upstream: still points at the old remote name.
	runGit(t, one, "branch", "topic")
	runGit(t, one, "push", "-u", "origin", "topic")
	if err := repo.RenameBranchWithUpstream(ctx, "topic", "topic2", false); err != nil {
		t.Fatal(err)
	}
	if got := upstreamOf(t, one, "topic2"); got != "origin/topic" {
		t.Fatalf("upstream after rename-keep = %q, want origin/topic", got)
	}

	// Unsetting a branch with no upstream is a no-op success.
	runGit(t, one, "branch", "lonely")
	if err := repo.RenameBranchWithUpstream(ctx, "lonely", "lonely2", true); err != nil {
		t.Fatalf("rename no-upstream with unset: %v", err)
	}

	for name, call := range map[string]func() error{
		"same name":  func() error { return repo.RenameBranchWithUpstream(ctx, "main", "main", false) },
		"flag old":   func() error { return repo.RenameBranchWithUpstream(ctx, "-f", "x", false) },
		"flag new":   func() error { return repo.RenameBranchWithUpstream(ctx, "main", "-f", false) },
		"bad new":    func() error { return repo.RenameBranchWithUpstream(ctx, "main", "a..b", false) },
		"missing":    func() error { return repo.RenameBranchWithUpstream(ctx, "nope", "x", false) },
		"taken name": func() error { return repo.RenameBranchWithUpstream(ctx, "main", "renamed", false) },
	} {
		if err := call(); err == nil {
			t.Errorf("%s: no error, want refusal", name)
		}
	}
	if repo.Branch != "main" {
		t.Fatalf("current branch = %q after refusals", repo.Branch)
	}
}

func TestCompareCommits(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\ntwo\n")
	write(t, dir, "gone.txt", "bye\n")
	write(t, dir, "old.txt", "same\n")
	commitAll(t, dir, "first")
	base := bareRef(t, dir, "HEAD")
	repo := openRepo(t, dir)

	write(t, dir, "a.txt", "one\ntwo\nthree\n")
	write(t, dir, "new.txt", "new\n")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "mv", "old.txt", "renamed.txt")
	commitAll(t, dir, "second")

	files, err := repo.CompareCommits(ctx, base, "main")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]ComparedFile{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	if f := byPath["a.txt"]; f.Status != "M" || f.Added != 1 || f.Deleted != 0 {
		t.Errorf("a.txt = %+v, want M +1", f)
	}
	if f := byPath["new.txt"]; f.Status != "A" || f.Added != 1 {
		t.Errorf("new.txt = %+v, want A", f)
	}
	if f := byPath["gone.txt"]; f.Status != "D" || f.Deleted != 1 {
		t.Errorf("gone.txt = %+v, want D", f)
	}
	if f := byPath["renamed.txt"]; f.Status != "R" || f.OrigPath != "old.txt" {
		t.Errorf("renamed.txt = %+v, want R from old.txt", f)
	}
	if len(files) != 4 {
		t.Fatalf("files = %+v, want 4", files)
	}

	// Reverse direction flips A/D; identical commits are empty.
	files, err = repo.CompareCommits(ctx, "main", base)
	if err != nil {
		t.Fatal(err)
	}
	byPath = map[string]ComparedFile{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	if byPath["new.txt"].Status != "D" || byPath["gone.txt"].Status != "A" {
		t.Fatalf("reverse compare = %+v", files)
	}
	if files, err = repo.CompareCommits(ctx, "main", "HEAD"); err != nil || len(files) != 0 {
		t.Fatalf("identical compare = %+v, %v", files, err)
	}
	for _, bad := range [][2]string{
		{"-x", "main"}, {"main", "--upload-pack=x"},
		{"nope", "main"}, {"main", ""}, {"a b", "main"},
	} {
		if _, err := repo.CompareCommits(ctx, bad[0], bad[1]); err == nil {
			t.Errorf("CompareCommits(%q, %q) accepted, want refusal", bad[0], bad[1])
		}
	}
}

func TestCleanPreviewAndSelected(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "a.txt", "tracked\n")
	write(t, dir, ".gitignore", "*.log\nignoreddir/\n")
	write(t, dir, "withtracked/tracked.txt", "t\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	write(t, dir, "top.txt", "12345")
	write(t, dir, "build/sub/out.bin", "1234567")
	write(t, dir, "mixed/keep.txt", "k\n")
	write(t, dir, "mixed/x.log", "ignored inside untracked dir\n")
	write(t, dir, "debug.log", "log\n")
	write(t, dir, "ignoreddir/y.txt", "y\n")
	write(t, dir, "withtracked/x.log", "log\n")
	write(t, dir, "withtracked/u.txt", "u\n")
	// A nested repository: its own .git inside an untracked dir.
	nested := filepath.Join(dir, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, nested, "init", "-b", "main")
	write(t, dir, "nested/n.txt", "n\n")

	preview, err := repo.CleanPreview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]CleanEntry{}
	for _, e := range preview {
		byPath[e.Path] = e
	}
	checks := []struct {
		path string
		want func(CleanEntry) bool
		desc string
	}{
		{"top.txt", func(e CleanEntry) bool { return !e.Dir && !e.Ignored && e.Size == 5 && e.Files == 1 }, "untracked file"},
		{"build", func(e CleanEntry) bool { return e.Dir && !e.Ignored && e.Size == 7 && e.Files == 1 }, "collapsed untracked dir"},
		{"mixed", func(e CleanEntry) bool { return e.Dir && e.Files == 2 }, "untracked dir incl. ignored file inside"},
		{"debug.log", func(e CleanEntry) bool { return e.Ignored && !e.Dir }, "ignored file"},
		{"ignoreddir", func(e CleanEntry) bool { return e.Ignored && e.Dir && e.Files == 1 }, "collapsed ignored dir"},
		{"withtracked/x.log", func(e CleanEntry) bool { return e.Ignored && !e.Dir }, "ignored beside tracked"},
		{"withtracked/u.txt", func(e CleanEntry) bool { return !e.Ignored && !e.Dir }, "untracked beside tracked"},
		{"nested", func(e CleanEntry) bool { return e.Dir && e.NestedRepo }, "nested repo flagged"},
	}
	for _, c := range checks {
		e, ok := byPath[c.path]
		if !ok || !c.want(e) {
			t.Errorf("preview[%q] = %+v ok=%v, want %s", c.path, e, ok, c.desc)
		}
	}
	for _, absent := range []string{"a.txt", ".gitignore", "mixed/x.log",
		"withtracked", "withtracked/tracked.txt", ".git"} {
		if _, ok := byPath[absent]; ok {
			t.Errorf("preview contains %q, want maximal untracked/ignored only", absent)
		}
	}

	// Anything not in a fresh preview refuses the whole call and
	// deletes nothing — tracked files above all.
	for name, paths := range map[string][]string{
		"tracked mixed in": {"top.txt", "a.txt"},
		"escape":           {"../outside.txt"},
		"absolute":         {"/etc/passwd"},
		"git dir":          {".git"},
		"git config":       {".git/config"},
		"not present":      {"nope.txt"},
		"empty":            {},
	} {
		if _, err := repo.CleanSelected(ctx, paths); err == nil {
			t.Errorf("%s: CleanSelected accepted, want refusal", name)
		}
		if !exists(t, dir, "top.txt") || !exists(t, dir, "a.txt") {
			t.Fatalf("%s: refusal deleted something", name)
		}
	}

	// Delete exactly the confirmed list, report in caller order.
	deleted, err := repo.CleanSelected(ctx,
		[]string{"debug.log", "build", "top.txt", "nested"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deleted, ",") != "debug.log,build,top.txt,nested" {
		t.Fatalf("deleted = %v", deleted)
	}
	for _, gone := range []string{"debug.log", "build", "top.txt", "nested"} {
		if exists(t, dir, gone) {
			t.Errorf("%s survived CleanSelected", gone)
		}
	}
	for _, kept := range []string{"a.txt", "mixed/keep.txt", "ignoreddir/y.txt",
		"withtracked/u.txt", "withtracked/tracked.txt"} {
		if !exists(t, dir, kept) {
			t.Errorf("%s deleted but was not selected", kept)
		}
	}

	// Symlinks are removed as links, never followed.
	outside := t.TempDir()
	write(t, outside, "precious.txt", "keep me\n")
	if err := os.Symlink(filepath.Join(outside, "precious.txt"),
		filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linkdir")); err != nil {
		t.Fatal(err)
	}
	preview, err = repo.CleanPreview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPath = map[string]CleanEntry{}
	for _, e := range preview {
		byPath[e.Path] = e
	}
	if e, ok := byPath["linkdir"]; !ok || e.Dir {
		t.Fatalf("symlink-to-dir preview = %+v ok=%v, want file-like entry", e, ok)
	}
	if _, err := repo.CleanSelected(ctx, []string{"link.txt", "linkdir"}); err != nil {
		t.Fatal(err)
	}
	if exists(t, dir, "link.txt") || exists(t, dir, "linkdir") {
		t.Fatal("symlinks survived")
	}
	if !exists(t, outside, "precious.txt") {
		t.Fatal("symlink target was deleted through the link")
	}
}

func TestListGitHubRepos(t *testing.T) {
	ctx := context.Background()
	logFile := fakeGH(t, `
case "$1 $2" in
"repo list")
  echo '[{"nameWithOwner":"alice/one","description":"first","url":"https://github.com/alice/one","isPrivate":false,"updatedAt":"2026-12-01T10:00:00Z"},{"nameWithOwner":"alice/two","description":null,"url":"https://github.com/alice/two","isPrivate":true,"updatedAt":"2026-12-02T10:00:00Z"}]'
  ;;
esac
`)
	repos, err := ListGitHubRepos(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 || repos[0].NameWithOwner != "alice/one" ||
		repos[0].Description != "first" || repos[0].IsPrivate ||
		repos[1].NameWithOwner != "alice/two" || !repos[1].IsPrivate ||
		repos[1].Description != "" ||
		!repos[0].UpdatedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("repos = %+v", repos)
	}
	argv, _ := os.ReadFile(logFile)
	if !strings.Contains(string(argv),
		"repo list --limit 2 --json nameWithOwner,description,url,isPrivate,updatedAt") {
		t.Fatalf("gh argv = %s", argv)
	}

	// Default and capped limits.
	if _, err := ListGitHubRepos(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ListGitHubRepos(ctx, 5000); err != nil {
		t.Fatal(err)
	}
	argv, _ = os.ReadFile(logFile)
	if !strings.Contains(string(argv), "--limit 30") ||
		!strings.Contains(string(argv), "--limit 1000") {
		t.Fatalf("limit handling argv = %s", argv)
	}
}

func TestListGitHubReposErrors(t *testing.T) {
	ctx := context.Background()

	// Missing gh: honest sentinel with install hint.
	t.Setenv("PATH", gitOnlyDir(t))
	if _, err := ListGitHubRepos(ctx, 10); !errors.Is(err, ErrGitHubCLINotInstalled) {
		t.Fatalf("missing gh = %v, want ErrGitHubCLINotInstalled", err)
	}

	// Unauthenticated: sentinel, gh's raw output (and any token
	// in it) not echoed.
	fakeGH(t, "echo 'You are not logged into any GitHub hosts. token ghp_0123456789abcdefghij0123456789' >&2\nexit 1\n")
	_, err := ListGitHubRepos(ctx, 10)
	if !errors.Is(err, ErrGitHubCLINotAuthed) {
		t.Fatalf("unauthed gh = %v, want ErrGitHubCLINotAuthed", err)
	}
	if strings.Contains(err.Error(), "ghp_") {
		t.Fatalf("token leaked in error: %v", err)
	}

	// Other failures: gh's stderr verbatim, token-shaped text
	// scrubbed.
	fakeGH(t, "echo 'HTTP 500 from api.github.com (ghp_0123456789abcdefghij0123456789)' >&2\nexit 1\n")
	_, err = ListGitHubRepos(ctx, 10)
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") ||
		strings.Contains(err.Error(), "ghp_") ||
		!strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("gh failure = %v, want scrubbed verbatim stderr", err)
	}

	// Caller deadline is honoured.
	fakeGH(t, "while :; do :; done\n")
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := ListGitHubRepos(short, 10); err == nil ||
		!strings.Contains(err.Error(), "deadline") {
		t.Fatalf("slow gh with short ctx = %v, want deadline error", err)
	}
}
