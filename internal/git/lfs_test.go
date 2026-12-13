package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const lfsPointer = "version https://git-lfs.github.com/spec/v1\n" +
	"oid sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n" +
	"size 12345\n"

func TestIsLFSPointer(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{"valid", lfsPointer, true},
		{"valid ext line", lfsPointer + "ext-0-foo bar\n", true},
		{"no trailing newline", strings.TrimRight(lfsPointer, "\n"), true},
		{"empty", "", false},
		{"plain text", "hello\nworld\n", false},
		{"version only", "version https://git-lfs.github.com/spec/v1\n", false},
		{"missing oid", "version https://git-lfs.github.com/spec/v1\nsize 10\n", false},
		{"missing size", "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\n", false},
		{"short oid", "version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 10\n", false},
		{"non-hex oid", "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("z", 64) + "\nsize 10\n", false},
		{"non-numeric size", "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize big\n", false},
		{"wrong version", "version https://example.com/spec/v9\noid sha256:" + strings.Repeat("a", 64) + "\nsize 10\n", false},
		{"oversized", lfsPointer + strings.Repeat("x", 2000), false},
	}
	for _, tc := range cases {
		if got := IsLFSPointer(tc.content); got != tc.want {
			t.Errorf("%s: IsLFSPointer = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// gitOnlyPath returns a PATH containing only git itself (a
// symlink in a temp dir), so a real git-lfs installed beside git
// — /usr/bin on CI runners — cannot leak into the not-installed
// case. Restricting PATH to git's own directory is not enough
// there: git-lfs lives in that same directory.
func gitOnlyPath(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	if err := os.Symlink(git, filepath.Join(dir, "git")); err != nil {
		t.Skipf("cannot symlink git for PATH isolation: %v", err)
	}
	// Prove the isolation works on this machine: git also searches
	// its exec dir for subcommands, so a git-lfs installed there
	// would still answer. That environment cannot stage the
	// missing-tool case — skip with the reason, not a false fail.
	probe := exec.Command(filepath.Join(dir, "git"), "lfs", "version")
	probe.Env = append(os.Environ(), "PATH="+dir)
	if out, err := probe.CombinedOutput(); err == nil {
		t.Skipf("git-lfs reachable via git exec dir despite PATH isolation: %s", out)
	}
	return dir
}

// neutralizeLFSFilter pins the repo's lfs filter driver to a
// pass-through, overriding any system/global git-lfs install
// (CI runners ship one with filter.lfs.process configured).
// Without this, git operations in the test repo invoke the real
// filter-process — or the fake git-lfs stand-in, which does not
// speak the protocol — and fail for environment reasons.
func neutralizeLFSFilter(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "config", "filter.lfs.clean", "cat")
	runGit(t, dir, "config", "filter.lfs.smudge", "cat")
	runGit(t, dir, "config", "filter.lfs.process", "")
	runGit(t, dir, "config", "filter.lfs.required", "false")
}

func TestLFSStatusAndMissingTool(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	neutralizeLFSFilter(t, dir)
	write(t, dir, ".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	write(t, dir, "data.bin", lfsPointer)
	write(t, dir, "real.bin", "not a pointer\n")
	write(t, dir, "notes.txt", "plain\n")
	commitAll(t, dir, "lfs pointer")
	repo := openRepo(t, dir)

	t.Setenv("PATH", gitOnlyPath(t))
	status, err := repo.LFSStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Installed {
		t.Fatalf("git-lfs reported installed with PATH=%s: %+v", os.Getenv("PATH"), status)
	}
	if len(status.Patterns) != 1 || status.Patterns[0] != "*.bin" {
		t.Fatalf("patterns = %v", status.Patterns)
	}
	if len(status.PointerFiles) != 1 || status.PointerFiles[0] != "data.bin" {
		t.Fatalf("pointer files = %v, want [data.bin]", status.PointerFiles)
	}
	if err := repo.LFSPull(ctx, nil); !errors.Is(err, ErrLFSNotInstalled) {
		t.Fatalf("LFSPull without git-lfs = %v, want ErrLFSNotInstalled", err)
	}
	if _, err := repo.LFSPrune(ctx, true); !errors.Is(err, ErrLFSNotInstalled) {
		t.Fatalf("LFSPrune without git-lfs = %v, want ErrLFSNotInstalled", err)
	}

	// WorkingDiff flags the pointer, keeps its text visible, and
	// refuses hunk staging.
	write(t, dir, "data.bin", strings.Replace(lfsPointer, "size 12345", "size 999", 1))
	c, ok := statusOf(t, repo, "data.bin")
	if !ok {
		t.Fatal("data.bin not in status")
	}
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if !wd.LFSPointer || !strings.Contains(wd.WholeOnly, "LFS pointer") ||
		!strings.Contains(wd.Note, "LFS pointer") || !strings.Contains(wd.NewText, "oid sha256:") {
		t.Fatalf("pointer working diff = %+v", wd)
	}
	if len(wd.Hunks) > 0 {
		if err := repo.StageHunk(ctx, c, 0, wd.Hunks[0].Fingerprint); err == nil ||
			!strings.Contains(err.Error(), "LFS pointer") {
			t.Fatalf("StageHunk on pointer = %v, want LFS refusal", err)
		}
	}
}

func TestLFSWithFakeGitLFS(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "f.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	fakeDir := t.TempDir()
	logFile := filepath.Join(fakeDir, "argv.log")
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> \"$LFS_FAKE_LOG\"\n" +
		"case \"$1\" in\n" +
		"  version) echo \"git-lfs/3.5.1 (GitHub; linux amd64; go 1.21)\" ;;\n" +
		"  pull) echo \"pull progress\" ;;\n" +
		"  fetch) echo \"fetch progress\" ;;\n" +
		"  prune) echo \"prune output: $@\" ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "git-lfs"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LFS_FAKE_LOG", logFile)
	t.Setenv("PATH", fakeDir+":"+gitOnlyPath(t))

	status, err := repo.LFSStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Installed || status.Version != "3.5.1" {
		t.Fatalf("status with fake git-lfs = %+v", status)
	}
	var progress []string
	collect := func(line string) { progress = append(progress, line) }
	if err := repo.LFSPull(ctx, collect); err != nil {
		t.Fatal(err)
	}
	if err := repo.LFSFetch(ctx, collect); err != nil {
		t.Fatal(err)
	}
	out, err := repo.LFSPrune(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "--dry-run") {
		t.Fatalf("prune dry-run output = %q", out)
	}
	logged, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"version", "pull", "fetch", "prune --dry-run"} {
		if !strings.Contains(string(logged), want) {
			t.Fatalf("fake git-lfs argv log %q lacks %q", logged, want)
		}
	}
	if len(progress) == 0 {
		t.Fatal("no progress streamed from pull/fetch")
	}
}
