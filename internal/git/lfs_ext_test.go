package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGitLFS installs a git-lfs stand-in logging argv to
// $LFS_FAKE_LOG, answering version/track/untrack/lock/unlock and
// locks in JSON (or text when jsonLocks is false, by failing
// --json the way an old git-lfs would).
func fakeGitLFS(t *testing.T, jsonLocks bool) string {
	t.Helper()
	fakeDir := t.TempDir()
	logFile := filepath.Join(fakeDir, "argv.log")
	locks := "  locks) if [ \"$2\" = \"--json\" ]; then echo 'unknown flag: --json' >&2; exit 1; fi\n" +
		"         printf 'assets/big.bin\\talice\\tID:42\\nnotes.txt bob ID:7\\n' ;;\n"
	if jsonLocks {
		locks = "  locks) echo '[{\"id\":\"42\",\"path\":\"assets/big.bin\"," +
			"\"owner\":{\"name\":\"alice\"},\"locked_at\":\"2026-12-12T10:00:00Z\"}]' ;;\n"
	}
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> \"$LFS_FAKE_LOG\"\n" +
		"case \"$1\" in\n" +
		"  version) echo \"git-lfs/3.5.1 (GitHub; linux amd64; go 1.21)\" ;;\n" +
		"  track) echo \"Tracking \\\"$2\\\"\" ;;\n" +
		"  untrack) echo \"Untracking \\\"$2\\\"\" ;;\n" +
		"  lock) echo \"Locked $2\" ;;\n" +
		"  unlock) echo \"Unlocked $*\" ;;\n" +
		locks +
		"esac\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "git-lfs"),
		[]byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LFS_FAKE_LOG", logFile)
	t.Setenv("PATH", fakeDir+":"+gitOnlyPath(t))
	return logFile
}

func TestLFSTrackUntrackLocksFake(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "f.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	logFile := fakeGitLFS(t, true)

	out, err := repo.LFSTrack(ctx, "*.bin")
	if err != nil || !strings.Contains(out, "Tracking") {
		t.Fatalf("LFSTrack = %q %v", out, err)
	}
	if _, err := repo.LFSUntrack(ctx, "*.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LFSTrack(ctx, "-evil"); err == nil {
		t.Error("flag-shaped pattern must be refused")
	}
	if _, err := repo.LFSTrack(ctx, "  "); err == nil {
		t.Error("empty pattern must be refused")
	}

	locks, err := repo.LFSLocks(ctx)
	if err != nil || len(locks) != 1 || locks[0].Path != "assets/big.bin" ||
		locks[0].Owner != "alice" || locks[0].ID != "42" ||
		locks[0].LockedAt == "" {
		t.Fatalf("locks = %+v err=%v", locks, err)
	}
	if _, err := repo.LFSLock(ctx, "assets/big.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LFSUnlock(ctx, "assets/big.bin", false); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LFSUnlock(ctx, "assets/big.bin", true); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LFSLock(ctx, "../escape.bin"); err == nil {
		t.Error("escaping path must be refused")
	}

	logged, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"track *.bin", "untrack *.bin", "locks --json",
		"lock assets/big.bin", "unlock assets/big.bin",
		"unlock --force assets/big.bin",
	} {
		if !strings.Contains(string(logged), want) {
			t.Errorf("argv log %q lacks %q", logged, want)
		}
	}
}

func TestLFSLocksTextFallbackAndMissingTool(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	write(t, dir, "f.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	fakeGitLFS(t, false)
	locks, err := repo.LFSLocks(ctx)
	if err != nil || len(locks) != 2 ||
		locks[0].Path != "assets/big.bin" || locks[0].Owner != "alice" ||
		locks[0].ID != "42" || locks[1].Owner != "bob" || locks[1].ID != "7" {
		t.Fatalf("text locks = %+v err=%v", locks, err)
	}

	t.Setenv("PATH", gitOnlyPath(t))
	if _, err := repo.LFSTrack(ctx, "*.bin"); !errors.Is(err, ErrLFSNotInstalled) {
		t.Errorf("track without git-lfs = %v", err)
	}
	if _, err := repo.LFSLocks(ctx); !errors.Is(err, ErrLFSNotInstalled) {
		t.Errorf("locks without git-lfs = %v", err)
	}
	if _, err := repo.LFSLock(ctx, "a.bin"); !errors.Is(err, ErrLFSNotInstalled) {
		t.Errorf("lock without git-lfs = %v", err)
	}
	if _, err := repo.LFSUnlock(ctx, "a.bin", true); !errors.Is(err, ErrLFSNotInstalled) {
		t.Errorf("unlock without git-lfs = %v", err)
	}
}

func TestLFSContentDiff(t *testing.T) {
	ctx := context.Background()
	dir := initRepo(t)
	neutralizeLFSFilter(t, dir)
	write(t, dir, ".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	write(t, dir, "data.bin", lfsPointer)
	write(t, dir, "plain.txt", "hello\n")
	commitAll(t, dir, "pointer")
	repo := openRepo(t, dir)

	// Working tree still holds the pointer: no real content.
	content, err := repo.LFSContentDiff(ctx, "data.bin")
	if err != nil || content.Pointer != lfsPointer ||
		content.Real != "" || !strings.Contains(content.Note, "not downloaded") {
		t.Fatalf("pointer-only = %+v err=%v", content, err)
	}
	// Real content in the working tree, pointer from the index.
	write(t, dir, "data.bin", "the real bytes\nsecond line\n")
	content, err = repo.LFSContentDiff(ctx, "data.bin")
	if err != nil || content.PointerFrom != "index" ||
		content.Pointer != lfsPointer ||
		content.Real != "the real bytes\nsecond line\n" || content.Note != "" {
		t.Fatalf("real content = %+v err=%v", content, err)
	}
	// Binary real content is flagged, never poured out as text.
	write(t, dir, "data.bin", "bin\x00ary")
	content, err = repo.LFSContentDiff(ctx, "data.bin")
	if err != nil || !content.Binary || content.Real != "" ||
		!strings.Contains(content.Note, "binary") {
		t.Fatalf("binary = %+v err=%v", content, err)
	}
	// Oversized text truncates at 4 MiB with a note.
	write(t, dir, "data.bin", strings.Repeat("x", maxLFSContentBytes+10))
	content, err = repo.LFSContentDiff(ctx, "data.bin")
	if err != nil || len(content.Real) != maxLFSContentBytes ||
		!strings.Contains(content.Note, "truncated") {
		t.Fatalf("oversized: real %d bytes note %q err=%v",
			len(content.Real), content.Note, err)
	}
	// Not LFS anywhere, and escaping paths, are errors.
	if _, err := repo.LFSContentDiff(ctx, "plain.txt"); err == nil ||
		!strings.Contains(err.Error(), "not an LFS pointer") {
		t.Errorf("plain file err = %v", err)
	}
	if _, err := repo.LFSContentDiff(ctx, "../outside"); err == nil {
		t.Error("escaping path must be refused")
	}
}
