package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeGPGColons = "tru::1:1700000000:0:3:1:5\n" +
	"sec:u:255:22:B022086FB735F56D:1700000000:::u:::scSC:::+::ed25519:::0:\n" +
	"fpr:::::::::DB3AF1829361FCC422D622F9B022086FB735F56D:\n" +
	"grp:::::::::AB997A7F506587A4512AC9AF0E756C7DB897C668:\n" +
	"uid:u::::1700000000::AD66::Alice \\x3calice@example.com\\x3e::::::::::0:\n" +
	"ssb:u:255:22:1111111111111111:1700000000::::::s:::+::ed25519:::0:\n" +
	"sec:r:4096:1:2222222222222222:1600000000:::u:::scESC:::+:::0:\n" +
	"fpr:::::::::2222222222222222222222222222222222222222:\n" +
	"uid:r::::1600000000::BB::Revoked <r@example.com>::::::::::0:\n" +
	"sec:e:4096:1:3333333333333333:1500000000:1600000000::u:::scESC:::+:::0:\n" +
	"fpr:::::::::3333333333333333333333333333333333333333:\n" +
	"uid:e::::1500000000::CC::Old <old@example.com>::::::::::0:\n"

func TestSigningKeysGPGList(t *testing.T) {
	dir := initRepo(t)
	repo := openRepo(t, dir)
	var gotProgram string
	var gotArgs []string
	repo.gpgRunner = func(_ context.Context, program string, args ...string) ([]byte, error) {
		gotProgram, gotArgs = program, args
		return []byte(fakeGPGColons), nil
	}
	keys, note, err := repo.SigningKeys(context.Background())
	if err != nil || note != "" {
		t.Fatalf("SigningKeys note=%q err=%v", note, err)
	}
	if gotProgram != "gpg" ||
		strings.Join(gotArgs, " ") != "--list-secret-keys --with-colons --with-fingerprint" {
		t.Fatalf("gpg invoked as %q %v", gotProgram, gotArgs)
	}
	if len(keys) != 2 {
		t.Fatalf("keys = %+v, want alice + expired (revoked dropped)", keys)
	}
	if keys[0].ID != "DB3AF1829361FCC422D622F9B022086FB735F56D" ||
		keys[0].UID != "Alice <alice@example.com>" || keys[0].Format != "openpgp" {
		t.Errorf("key[0] = %+v", keys[0])
	}
	if !strings.Contains(keys[1].UID, "(expired)") {
		t.Errorf("expired key label = %+v", keys[1])
	}
	if !strings.Contains(keys[0].Label(), "Alice") ||
		!strings.Contains(keys[0].Label(), "B022086FB735F56D") {
		t.Errorf("label = %q", keys[0].Label())
	}
}

func TestSigningKeysMissingGPGAndConfiguredKey(t *testing.T) {
	dir := initRepo(t)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.signingkey")
	t.Setenv("GIT_CONFIG_VALUE_0", "ABCDEF0123456789")
	repo := openRepo(t, dir)
	repo.gpgRunner = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("exec: \"gpg\": executable file not found in $PATH")
	}
	keys, note, err := repo.SigningKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(note, "Cannot list GPG keys") {
		t.Errorf("note = %q, want honest missing-tool note", note)
	}
	// The configured key still shows, marked, so the picker can
	// distinguish it from "git config default".
	if len(keys) != 1 || keys[0].ID != "ABCDEF0123456789" || !keys[0].Configured {
		t.Fatalf("keys = %+v, want the configured key alone", keys)
	}
}

func TestSigningKeysSSH(t *testing.T) {
	dir := initRepo(t)
	sshDir := t.TempDir()
	write(t, sshDir, "id_ed25519.pub", "ssh-ed25519 AAAAC3 alice@example.com\n")
	write(t, sshDir, "id_rsa.pub", "ssh-rsa AAAAB3\n")
	write(t, sshDir, "known_hosts", "example.com ssh-rsa AAAA\n")
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "gpg.format")
	t.Setenv("GIT_CONFIG_VALUE_0", "ssh")
	t.Setenv("GIT_CONFIG_KEY_1", "user.signingkey")
	t.Setenv("GIT_CONFIG_VALUE_1", filepath.Join(sshDir, "id_rsa.pub"))
	repo := openRepo(t, dir)
	repo.sshDir = sshDir
	keys, note, err := repo.SigningKeys(context.Background())
	if err != nil || note != "" {
		t.Fatalf("note=%q err=%v", note, err)
	}
	if len(keys) != 2 {
		t.Fatalf("keys = %+v, want the two .pub files", keys)
	}
	if keys[0].Format != "ssh" || !strings.Contains(keys[0].UID, "alice@example.com") {
		t.Errorf("key[0] = %+v", keys[0])
	}
	if !keys[1].Configured {
		t.Errorf("id_rsa should be marked configured: %+v", keys)
	}
	// Empty .ssh: honest note, configured key still listed.
	repo.sshDir = t.TempDir()
	keys, note, err = repo.SigningKeys(context.Background())
	if err != nil || !strings.Contains(note, "No SSH public keys") ||
		len(keys) != 1 || !keys[0].Configured {
		t.Fatalf("empty ssh: keys=%+v note=%q err=%v", keys, note, err)
	}
}

// fakeSigningProgram signs like fakeGPG and also answers
// --verify the way git expects: status lines on stdout (git
// passes --status-fd=1 for verification, =2 for signing), so a
// commit it signed verifies as G. It logs argv to $FAKE_GPG_LOG.
func fakeSigningProgram(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fake-sign.sh")
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> \"$FAKE_GPG_LOG\"\n" +
		"for a in \"$@\"; do\n" +
		"  if [ \"$a\" = \"--verify\" ]; then\n" +
		"    echo '[GNUPG:] GOODSIG B022086FB735F56D Alice <alice@example.com>'\n" +
		"    echo '[GNUPG:] VALIDSIG DB3AF1829361FCC422D622F9B022086FB735F56D 2026-12-12 1797090443'\n" +
		"    echo '[GNUPG:] TRUST_ULTIMATE 0 pgp'\n" +
		"    exit 0\n" +
		"  fi\n" +
		"done\n" +
		"cat > /dev/null\n" +
		"echo '-----BEGIN PGP SIGNATURE-----'\n" +
		"echo ''\n" +
		"echo 'iQIzBAABCAAdFiEE'\n" +
		"echo '=abcd'\n" +
		"echo '-----END PGP SIGNATURE-----'\n" +
		"echo '[GNUPG:] SIG_CREATED D 1 8 00 1700000000 ABCDEF' >&2\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCommitSigningKeyAndSignatureStatus(t *testing.T) {
	dir := initRepo(t)
	logFile := filepath.Join(dir, "gpg-argv.log")
	t.Setenv("FAKE_GPG_LOG", logFile)
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "gpg.program")
	t.Setenv("GIT_CONFIG_VALUE_0", fakeSigningProgram(t, dir))
	t.Setenv("GIT_CONFIG_KEY_1", "user.signingkey")
	t.Setenv("GIT_CONFIG_VALUE_1", "CONFIGKEY")
	repo := openRepo(t, dir)
	ctx := context.Background()

	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "unsigned commit")
	write(t, dir, "a.txt", "two\n")
	runGit(t, dir, "add", ".")
	// A selected key signs even though commit.gpgsign is off,
	// and the key reaches the signing program.
	if _, err := repo.CommitWithOptions(ctx, "signed commit",
		CommitOptions{SigningKey: "SELECTEDKEY"}); err != nil {
		t.Fatal(err)
	}
	logged, err := os.ReadFile(logFile)
	if err != nil || !strings.Contains(string(logged), "SELECTEDKEY") {
		t.Fatalf("signing program argv = %q err=%v, want SELECTEDKEY", logged, err)
	}
	if strings.Contains(string(logged), "CONFIGKEY") {
		t.Fatalf("config key used despite selection: %q", logged)
	}

	page, err := repo.LogPage(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Commits) != 2 {
		t.Fatalf("page = %+v", page.Commits)
	}
	if page.Commits[0].Signature != "G" ||
		page.Commits[0].Signer != "Alice <alice@example.com>" {
		t.Errorf("signed commit status = %q signer %q, want G/Alice",
			page.Commits[0].Signature, page.Commits[0].Signer)
	}
	if page.Commits[1].Signature != "N" || page.Commits[1].Signer != "" {
		t.Errorf("unsigned commit status = %q signer %q, want N/empty",
			page.Commits[1].Signature, page.Commits[1].Signer)
	}
	// Search path carries the same fields.
	found, err := repo.SearchLog(ctx, LogQuery{Text: "^signed commit$", Regex: true})
	if err != nil || len(found) != 1 || found[0].Signature != "G" {
		t.Errorf("SearchLog = %+v err=%v, want the G commit", found, err)
	}
	// SigningOff wins over a selected key.
	write(t, dir, "a.txt", "three\n")
	runGit(t, dir, "add", ".")
	if _, err := repo.CommitWithOptions(ctx, "forced unsigned",
		CommitOptions{Signing: SigningOff, SigningKey: "SELECTEDKEY"}); err != nil {
		t.Fatal(err)
	}
	if out, _ := repo.runner.Run(ctx, dir, "cat-file", "commit", "HEAD"); strings.Contains(string(out), "gpgsig ") {
		t.Error("SigningOff must win over SigningKey")
	}
	// Args shape.
	if got := strings.Join(CommitOptions{SigningKey: "K"}.args("m"), " "); got != "commit -SK -m m" {
		t.Errorf("args = %q", got)
	}
	if err := (CommitOptions{SigningKey: "-evil"}).Validate(); err == nil {
		t.Error("flag-shaped signing key must not validate")
	}
}

func TestTagSigningKey(t *testing.T) {
	dir := initRepo(t)
	logFile := filepath.Join(dir, "gpg-argv.log")
	t.Setenv("FAKE_GPG_LOG", logFile)
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "gpg.program")
	t.Setenv("GIT_CONFIG_VALUE_0", fakeSigningProgram(t, dir))
	t.Setenv("GIT_CONFIG_KEY_1", "user.signingkey")
	t.Setenv("GIT_CONFIG_VALUE_1", "CONFIGKEY")
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if err := repo.CreateTagWithOptions(ctx, "v1", repo.Head,
		TagOptions{Message: "release", SigningKey: "TAGKEY"}); err != nil {
		t.Fatal(err)
	}
	logged, _ := os.ReadFile(logFile)
	if !strings.Contains(string(logged), "TAGKEY") {
		t.Fatalf("tag signing argv = %q, want TAGKEY", logged)
	}
	out, err := repo.runner.Run(ctx, dir, "cat-file", "tag", "v1")
	if err != nil || !strings.Contains(string(out), "BEGIN PGP SIGNATURE") {
		t.Fatalf("tag object = %q err=%v, want a signature", out, err)
	}
	if err := repo.CreateTagWithOptions(ctx, "v2", repo.Head,
		TagOptions{SigningKey: "TAGKEY"}); err == nil ||
		!strings.Contains(err.Error(), "requires a message") {
		t.Errorf("key without message err = %v", err)
	}
}

func TestSignatureBadgeMapping(t *testing.T) {
	cases := map[string]struct{ badge, desc string }{
		"G": {"✓", "✓ signed by Alice"},
		"B": {"✗", "✗ bad signature by Alice"},
		"U": {"?", "? signed, untrusted key by Alice"},
		"X": {"✓!", "✓! signature expired by Alice"},
		"Y": {"✓!", "✓! signed with an expired key by Alice"},
		"R": {"✗", "✗ signed with a revoked key by Alice"},
		"E": {"?", "? signature cannot be checked (key missing?) by Alice"},
		"N": {"", ""},
		"":  {"", ""},
		"Z": {"", ""},
	}
	for code, want := range cases {
		c := Commit{Signature: code, Signer: "Alice"}
		if c.SignatureBadge() != want.badge ||
			c.SignatureDescription() != want.desc {
			t.Errorf("%q: badge %q desc %q, want %q / %q",
				code, c.SignatureBadge(), c.SignatureDescription(),
				want.badge, want.desc)
		}
	}
}
