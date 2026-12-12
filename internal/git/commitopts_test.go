package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func headField(t *testing.T, repo *Repo, format string) string {
	t.Helper()
	out, err := repo.runner.Run(context.Background(), repo.Root,
		"log", "-1", "--format="+format, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestCommitAmendFoldsStagedAndMessage(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	before := repo.Head

	// Partial staging: staged part folds in, unstaged stays.
	write(t, dir, "a.txt", "one\nstaged\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "a.txt", "one\nstaged\nunstaged\n")
	hash, err := repo.CommitWithOptions(ctx, "first, amended",
		CommitOptions{Amend: true})
	if err != nil {
		t.Fatal(err)
	}
	if hash == before {
		t.Error("amend should rewrite HEAD")
	}
	if got := headField(t, repo, "%s"); got != "first, amended" {
		t.Errorf("subject = %q", got)
	}
	if got := headField(t, repo, "%H"); got != hash {
		t.Errorf("HEAD = %q, want %q", got, hash)
	}
	// One commit total, unstaged remainder still in the tree.
	out, _ := repo.runner.Run(ctx, dir, "rev-list", "--count", "HEAD")
	if strings.TrimSpace(string(out)) != "1" {
		t.Errorf("commit count = %s, want 1", out)
	}
	if c, ok := statusOf(t, repo, "a.txt"); !ok || c.Staged() {
		t.Errorf("a.txt status = %+v, want unstaged remainder only", c)
	}
	if got := readCheckoutFile(t, dir, "a.txt"); got != "one\nstaged\nunstaged\n" {
		t.Errorf("a.txt = %q", got)
	}
}

func TestCommitAmendMessageOnlyAndGuards(t *testing.T) {
	dir := initRepo(t)
	repo := openRepo(t, dir)
	ctx := context.Background()
	if _, err := repo.CommitWithOptions(ctx, "x",
		CommitOptions{Amend: true}); err == nil ||
		!strings.Contains(err.Error(), "nothing to amend") {
		t.Errorf("amend with no HEAD err = %v", err)
	}
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo = openRepo(t, dir)
	if _, err := repo.CommitWithOptions(ctx, "renamed",
		CommitOptions{Amend: true}); err != nil {
		t.Fatal(err)
	}
	if got := headField(t, repo, "%s"); got != "renamed" {
		t.Errorf("subject = %q, want message-only amend", got)
	}
}

func TestCommitScopedAmendKeepsOtherListsStaged(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "b.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", "in scope\n")
	write(t, dir, "b.txt", "other list\n")
	runGit(t, dir, "add", "a.txt", "b.txt")

	if _, err := repo.CommitScopedWithOptions(ctx, "first, amended",
		[]string{"a.txt"}, CommitOptions{Amend: true}); err != nil {
		t.Fatal(err)
	}
	if got := headField(t, repo, "%s"); got != "first, amended" {
		t.Errorf("subject = %q", got)
	}
	// a.txt folded in (clean), b.txt still staged against new HEAD.
	if _, ok := statusOf(t, repo, "a.txt"); ok {
		t.Error("a.txt should be clean after amend")
	}
	if c, ok := statusOf(t, repo, "b.txt"); !ok || !c.Staged() {
		t.Errorf("b.txt status = %+v, want still staged", c)
	}
	out, _ := repo.runner.Run(ctx, dir, "show", "HEAD:b.txt")
	if string(out) != "one\n" {
		t.Errorf("HEAD b.txt = %q, other list must not fold in", out)
	}
}

func TestCommitAuthorSignOff(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	runGit(t, dir, "add", ".")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if _, err := repo.CommitWithOptions(ctx, "authored",
		CommitOptions{AuthorName: "Bob", AuthorEmail: "bob@example.com",
			SignOff: true}); err != nil {
		t.Fatal(err)
	}
	if got := headField(t, repo, "%an <%ae>"); got != "Bob <bob@example.com>" {
		t.Errorf("author = %q", got)
	}
	if got := headField(t, repo, "%cn <%ce>"); got != "alice <alice@example.com>" {
		t.Errorf("committer = %q, want configured identity", got)
	}
	body := headField(t, repo, "%B")
	if !strings.Contains(body, "Signed-off-by: alice <alice@example.com>") {
		t.Errorf("message = %q, want sign-off trailer by committer", body)
	}
	// Validation: half an author, bad email.
	for _, opts := range []CommitOptions{
		{AuthorName: "Bob"},
		{AuthorEmail: "bob@example.com"},
		{AuthorName: "Bob", AuthorEmail: "not-an-email"},
		{AuthorName: "Bob <x>", AuthorEmail: "bob@example.com"},
		{Signing: "maybe"},
	} {
		if err := opts.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", opts)
		}
	}
}

func TestCommitNoVerifySkipsHook(t *testing.T) {
	dir := initRepo(t)
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "one\n")
	runGit(t, dir, "add", ".")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if _, err := repo.Commit(ctx, "blocked"); err == nil {
		// Some sandboxes disable repository hooks entirely
		// (core.hooksPath=/dev/null); there is nothing to skip
		// there. The --no-verify flag itself is asserted in
		// TestCommitOptionsArgs.
		t.Skip("repository hooks do not run in this environment")
	}
	if _, err := repo.CommitWithOptions(ctx, "skipped",
		CommitOptions{NoVerify: true}); err != nil {
		t.Fatal(err)
	}
	if got := headField(t, repo, "%s"); got != "skipped" {
		t.Errorf("subject = %q", got)
	}
}

// fakeGPG is a gpg.program stand-in: it emits a fake signature
// and the SIG_CREATED status git expects on the status fd.
func fakeGPG(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fake-gpg.sh")
	script := "#!/bin/sh\n" +
		"cat > /dev/null\n" +
		"echo '-----BEGIN PGP SIGNATURE-----'\n" +
		"echo 'fake-signature'\n" +
		"echo '-----END PGP SIGNATURE-----'\n" +
		"echo '[GNUPG:] SIG_CREATED D 1 8 00 1700000000 ABCDEF' >&2\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCommitSigningConfigAndOverrides(t *testing.T) {
	dir := initRepo(t)
	// Via environment config: some sandboxes strip signing keys
	// from repository config files; git config precedence reads
	// these the same way.
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "gpg.program")
	t.Setenv("GIT_CONFIG_VALUE_0", fakeGPG(t, dir))
	t.Setenv("GIT_CONFIG_KEY_1", "user.signingkey")
	t.Setenv("GIT_CONFIG_VALUE_1", "ABCDEF")
	repo := openRepo(t, dir)
	ctx := context.Background()

	enabled, format, key, err := repo.SigningConfig(ctx)
	if err != nil || enabled || format != "openpgp" || key != "ABCDEF" {
		t.Fatalf("SigningConfig = %v %q %q %v", enabled, format, key, err)
	}
	// Default: unsigned (gpgsign unset).
	write(t, dir, "a.txt", "one\n")
	runGit(t, dir, "add", ".")
	if _, err := repo.Commit(ctx, "unsigned"); err != nil {
		t.Fatal(err)
	}
	if out, _ := repo.runner.Run(ctx, dir, "cat-file", "commit", "HEAD"); strings.Contains(string(out), "gpgsig ") {
		t.Error("default commit must be unsigned when gpgsign is unset")
	}
	// SigningOn forces -S through the fake program.
	write(t, dir, "a.txt", "two\n")
	runGit(t, dir, "add", ".")
	if _, err := repo.CommitWithOptions(ctx, "signed",
		CommitOptions{Signing: SigningOn}); err != nil {
		t.Fatal(err)
	}
	if raw := headField(t, repo, "%B"); raw == "" {
		t.Error("empty message")
	}
	if out, _ := repo.runner.Run(ctx, dir, "cat-file", "commit", "HEAD"); !strings.Contains(string(out), "gpgsig -----BEGIN PGP SIGNATURE-----") {
		t.Errorf("commit object lacks gpgsig header:\n%s", out)
	}
	// commit.gpgsign=true: default signs, SigningOff overrides.
	t.Setenv("GIT_CONFIG_COUNT", "3")
	t.Setenv("GIT_CONFIG_KEY_2", "commit.gpgsign")
	t.Setenv("GIT_CONFIG_VALUE_2", "true")
	enabled, _, _, _ = repo.SigningConfig(ctx)
	if !enabled {
		t.Error("SigningConfig should report gpgsign on")
	}
	write(t, dir, "a.txt", "three\n")
	runGit(t, dir, "add", ".")
	if _, err := repo.Commit(ctx, "signed by config"); err != nil {
		t.Fatal(err)
	}
	if out, _ := repo.runner.Run(ctx, dir, "cat-file", "commit", "HEAD"); !strings.Contains(string(out), "gpgsig ") {
		t.Error("config gpgsign should sign a default commit")
	}
	write(t, dir, "a.txt", "four\n")
	runGit(t, dir, "add", ".")
	if _, err := repo.CommitWithOptions(ctx, "unsigned by override",
		CommitOptions{Signing: SigningOff}); err != nil {
		t.Fatal(err)
	}
	if out, _ := repo.runner.Run(ctx, dir, "cat-file", "commit", "HEAD"); strings.Contains(string(out), "gpgsig ") {
		t.Error("SigningOff commit must not carry a gpgsig header")
	}
}

func TestHeadPushedMessageHistoryTemplate(t *testing.T) {
	dir, repo := smartRepo(t)
	ctx := context.Background()
	if pushed, err := repo.HeadPushed(ctx); err != nil || pushed {
		t.Errorf("HeadPushed = %v %v, want false without remotes", pushed, err)
	}
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "-b", "main")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "push", "-q", "-u", "origin", "main")
	if pushed, err := repo.HeadPushed(ctx); err != nil || !pushed {
		t.Errorf("HeadPushed = %v %v, want true after push", pushed, err)
	}
	write(t, dir, "same.txt", "ahead\n")
	commitAll(t, dir, "ahead")
	if pushed, _ := repo.HeadPushed(ctx); pushed {
		t.Error("HeadPushed should be false for an unpushed HEAD")
	}

	msgs, err := repo.RecentCommitMessages(ctx, 10)
	if err != nil || len(msgs) == 0 || msgs[0] != "ahead" {
		t.Errorf("history = %v err=%v, want newest first", msgs, err)
	}
	if got, err := repo.HeadMessage(ctx); err != nil || got != "ahead" {
		t.Errorf("HeadMessage = %q err=%v", got, err)
	}

	write(t, dir, "template.txt", "# comment\nSubject line\n\nBody\n")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "commit.template")
	t.Setenv("GIT_CONFIG_VALUE_0", "template.txt")
	if got := repo.CommitTemplate(ctx); got != "Subject line\n\nBody" {
		t.Errorf("template = %q, want comments stripped", got)
	}
	t.Setenv("GIT_CONFIG_COUNT", "0")
	if got := repo.CommitTemplate(ctx); got != "" {
		t.Errorf("template = %q, want empty when unset", got)
	}
}

func TestCommitOptionsArgs(t *testing.T) {
	args := CommitOptions{
		Amend: true, AuthorName: "Bob", AuthorEmail: "bob@example.com",
		SignOff: true, Signing: SigningOn, NoVerify: true,
	}.args("msg")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"commit", "--amend", "--no-verify", "-s", "-S",
		"--author", "Bob <bob@example.com>", "-m", "msg",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args = %q, missing %q", joined, want)
		}
	}
	plain := strings.Join(CommitOptions{}.args("msg"), " ")
	if plain != "commit -m msg" {
		t.Errorf("plain args = %q, want exactly git defaults", plain)
	}
	off := strings.Join(CommitOptions{Signing: SigningOff}.args("msg"), " ")
	if !strings.Contains(off, "--no-gpg-sign") {
		t.Errorf("args = %q, want --no-gpg-sign", off)
	}
}
