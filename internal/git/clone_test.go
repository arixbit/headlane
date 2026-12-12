package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// makeBare builds a bare repository with two commits on main and
// a side branch, the clone source for these tests.
func makeBare(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	runGit(t, src, "init", "-b", "main")
	runGit(t, src, "config", "user.name", "alice")
	runGit(t, src, "config", "user.email", "alice@example.com")
	writeFile(t, src, "f.txt", "one\n")
	runGit(t, src, "add", ".")
	runGit(t, src, "commit", "-m", "first")
	runGit(t, src, "checkout", "-b", "side")
	writeFile(t, src, "g.txt", "side\n")
	runGit(t, src, "add", ".")
	runGit(t, src, "commit", "-m", "side commit")
	runGit(t, src, "checkout", "main")
	writeFile(t, src, "f.txt", "two\n")
	runGit(t, src, "add", ".")
	runGit(t, src, "commit", "-m", "second")
	bare := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, src, "clone", "--bare", src, bare)
	return bare
}

func TestCloneFromBare(t *testing.T) {
	bare := makeBare(t)
	parent := t.TempDir()
	var lines []string
	dest, err := Clone(context.Background(), CloneOptions{
		URL: bare, Directory: parent,
	}, func(line string) { lines = append(lines, line) })
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(parent, "origin"); dest != want {
		t.Fatalf("dest = %q, want %q (name derived, .git stripped)", dest, want)
	}
	repo, err := Open(context.Background(), dest)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "main" || repo.Head == "" {
		t.Fatalf("cloned repo branch=%q head=%q", repo.Branch, repo.Head)
	}
	if len(lines) == 0 {
		t.Error("no progress lines streamed")
	}
}

func TestCloneBranchAndShallow(t *testing.T) {
	bare := makeBare(t)
	parent := t.TempDir()
	dest, err := Clone(context.Background(), CloneOptions{
		URL: "file://" + bare, Directory: parent, Name: "shallow",
		Branch: "side", Depth: 1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := Open(context.Background(), dest)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "side" {
		t.Fatalf("branch = %q, want side", repo.Branch)
	}
	out, err := repo.runner.Run(context.Background(), dest,
		"rev-parse", "--is-shallow-repository")
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Fatalf("is-shallow = %q, %v; want true", out, err)
	}
}

func TestCloneRefusesNonEmptyDest(t *testing.T) {
	bare := makeBare(t)
	parent := t.TempDir()
	dest := filepath.Join(parent, "taken")
	writeFile(t, dest, "keep.txt", "mine\n")
	_, err := Clone(context.Background(), CloneOptions{
		URL: bare, Directory: parent, Name: "taken",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("err = %v, want not-empty refusal", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "keep.txt")); err != nil {
		t.Fatalf("existing content touched: %v", err)
	}
}

func TestCloneFailureCleansUp(t *testing.T) {
	parent := t.TempDir()
	_, err := Clone(context.Background(), CloneOptions{
		URL: filepath.Join(parent, "no-such.git"), Directory: parent,
	}, nil)
	if err == nil {
		t.Fatal("clone of missing source succeeded")
	}
	if _, statErr := os.Stat(filepath.Join(parent, "no-such")); !os.IsNotExist(statErr) {
		t.Fatalf("failed clone left destination behind: %v", statErr)
	}
}

func TestCloneCancelledCleansUp(t *testing.T) {
	bare := makeBare(t)
	parent := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Clone(ctx, CloneOptions{URL: bare, Directory: parent}, nil)
	if err == nil {
		t.Fatal("cancelled clone succeeded")
	}
	if _, statErr := os.Stat(filepath.Join(parent, "origin")); !os.IsNotExist(statErr) {
		t.Fatalf("cancelled clone left destination behind: %v", statErr)
	}
}

func TestCloneURLValidation(t *testing.T) {
	for _, bad := range []string{
		"", "  ", "-oProxyCommand=evil", "--upload-pack=touch /tmp/x",
		"https://example.com/a b.git", "git@host:a\tb",
	} {
		if err := ValidateCloneURL(bad); err == nil {
			t.Errorf("ValidateCloneURL(%q) = nil, want error", bad)
		}
	}
	for _, good := range []string{
		"https://github.com/arixbit/headlane.git",
		"git@github.com:arixbit/headlane.git",
		"ssh://git@example.com/repo.git",
		"/tmp/origin.git", "../origin.git", "file:///tmp/origin.git",
	} {
		if err := ValidateCloneURL(good); err != nil {
			t.Errorf("ValidateCloneURL(%q) = %v, want nil", good, err)
		}
	}
	if _, err := Clone(context.Background(), CloneOptions{
		URL: "https://example.com/x.git", Directory: t.TempDir(),
		Branch: "-evil",
	}, nil); err == nil {
		t.Error("clone with flag-like branch accepted")
	}
}

func TestCloneNameFromURL(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/arixbit/headlane.git": "headlane",
		"https://github.com/arixbit/headlane":     "headlane",
		"git@github.com:arixbit/headlane.git":     "headlane",
		"/tmp/origin.git/":                        "origin",
		"":                                        "",
	} {
		if got := CloneNameFromURL(url); got != want {
			t.Errorf("CloneNameFromURL(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestInitCreatesRepository(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fresh", "nested")
	repo, err := Init(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Root != dir {
		t.Fatalf("root = %q, want %q", repo.Root, dir)
	}
	// Init on an existing repository is a no-op open.
	again, err := Init(context.Background(), dir)
	if err != nil || again.Root != dir {
		t.Fatalf("re-init = %v, %v", again, err)
	}
}
