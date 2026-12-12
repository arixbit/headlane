package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func choicePatterns(choices []IgnoreChoice) []string {
	var out []string
	for _, c := range choices {
		out = append(out, c.Gitignore+" :: "+c.Pattern)
	}
	return out
}

func TestIgnoreChoicesFileInSubdir(t *testing.T) {
	choices := IgnoreChoices("a/b.txt", false)
	want := []string{
		".gitignore :: /a/b.txt",
		"a/.gitignore :: /b.txt",
		".gitignore :: b.txt",
		"a/.gitignore :: b.txt",
		".gitignore :: *.txt",
		".gitignore :: /a/",
	}
	got := choicePatterns(choices)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("choices =\n%s\nwant\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if choices[0].Label != `Ignore "/a/b.txt" in .gitignore` {
		t.Errorf("exact label = %q", choices[0].Label)
	}
	for _, c := range choices {
		if c.Label == "" {
			t.Errorf("choice %+v has no label", c)
		}
	}
	// Deeper paths anchor the containing directory at the
	// immediate parent and target its .gitignore.
	deep := choicePatterns(IgnoreChoices("a/b/c.log", false))
	for _, want := range []string{
		".gitignore :: /a/b/c.log",
		"a/b/.gitignore :: /c.log",
		"a/b/.gitignore :: c.log",
		".gitignore :: /a/b/",
	} {
		found := false
		for _, got := range deep {
			found = found || got == want
		}
		if !found {
			t.Errorf("deep choices %v missing %q", deep, want)
		}
	}
}

func TestIgnoreChoicesRootDirAndExtensions(t *testing.T) {
	// Root file: no local .gitignore, no containing directory.
	got := choicePatterns(IgnoreChoices("b.txt", false))
	want := []string{
		".gitignore :: /b.txt",
		".gitignore :: b.txt",
		".gitignore :: *.txt",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("root file choices = %v, want %v", got, want)
	}
	// Directory: trailing slash everywhere, no extension choice
	// even when the name contains a dot.
	got = choicePatterns(IgnoreChoices("a/build.d", true))
	want = []string{
		".gitignore :: /a/build.d/",
		"a/.gitignore :: /build.d/",
		".gitignore :: build.d/",
		"a/.gitignore :: build.d/",
		".gitignore :: /a/",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("dir choices = %v, want %v", got, want)
	}
	// Extensions: dotfiles and trailing dots offer none, a
	// multi-dot name offers only its last suffix.
	for path, ext := range map[string]string{
		".env":           "",
		".env.txt":       "*.txt",
		"archive.tar.gz": "*.gz",
		"Makefile":       "",
		"trailing.":      "",
	} {
		found := ""
		for _, c := range IgnoreChoices(path, false) {
			if strings.HasPrefix(c.Pattern, "*.") {
				found = c.Pattern
			}
		}
		if found != ext {
			t.Errorf("IgnoreChoices(%q) extension = %q, want %q", path, found, ext)
		}
	}
	// Unusable paths offer nothing.
	for _, bad := range []string{
		"", "/abs.txt", "../x.txt", "a/../x.txt", ".", ".git/config",
		"a\nb.txt", "/",
	} {
		if choices := IgnoreChoices(bad, false); choices != nil {
			t.Errorf("IgnoreChoices(%q) = %v, want nil", bad, choices)
		}
	}
}

func TestIgnoreChoicesEscaping(t *testing.T) {
	for _, tc := range []struct {
		path  string
		isDir bool
		exact string
		base  string
	}{
		{"a/[abc].txt", false, `/a/\[abc\].txt`, `\[abc\].txt`},
		{"#hash.txt", false, `/#hash.txt`, `\#hash.txt`},
		{"!bang.txt", false, `/!bang.txt`, `\!bang.txt`},
		{"a/star*.txt", false, `/a/star\*.txt`, `star\*.txt`},
		{"a/q?.txt", false, `/a/q\?.txt`, `q\?.txt`},
		{`a/back\slash.txt`, false, `/a/back\\slash.txt`, `back\\slash.txt`},
		{"a/trail.txt ", false, `/a/trail.txt\ `, `trail.txt\ `},
		{"a/my dir ", true, `/a/my dir\ /`, `my dir\ /`},
	} {
		choices := IgnoreChoices(tc.path, tc.isDir)
		if len(choices) < 3 {
			t.Fatalf("IgnoreChoices(%q) = %v", tc.path, choices)
		}
		if choices[0].Pattern != tc.exact {
			t.Errorf("IgnoreChoices(%q) exact = %q, want %q",
				tc.path, choices[0].Pattern, tc.exact)
		}
		// The basename-anywhere choice in the root .gitignore.
		found := ""
		for _, c := range choices {
			if c.Gitignore == ".gitignore" && !strings.HasPrefix(c.Pattern, "/") &&
				!strings.HasPrefix(c.Pattern, "*.") {
				found = c.Pattern
			}
		}
		if found != tc.base {
			t.Errorf("IgnoreChoices(%q) basename = %q, want %q",
				tc.path, found, tc.base)
		}
	}
}

// The escaped patterns must ignore the literal file and nothing
// else, verified through git itself.
func TestIgnoreChoicesEscapedPatternsActuallyIgnore(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	for _, name := range []string{"[abc].txt", "#hash.txt", "star*.txt"} {
		write(t, dir, name, "x\n")
		exact := IgnoreChoices(name, false)[0]
		if err := repo.AddToGitignore(ctx, exact); err != nil {
			t.Fatal(err)
		}
		match, err := repo.CheckIgnore(ctx, name)
		if err != nil || !match.Ignored {
			t.Errorf("CheckIgnore(%q) = %+v, %v; want ignored", name, match, err)
		}
	}
	// The bracket pattern must not have swallowed a.txt's kin.
	if match, err := repo.CheckIgnore(ctx, "b.txt"); err != nil || match.Ignored {
		t.Errorf("CheckIgnore(b.txt) = %+v, %v; want not ignored", match, err)
	}
}

func TestAddToGitignoreCreateAppendNoDupe(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// Creates the root .gitignore.
	if err := repo.AddToGitignore(ctx,
		IgnoreChoice{Pattern: "*.log", Gitignore: ".gitignore"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil || string(data) != "*.log\n" {
		t.Fatalf(".gitignore = %q, %v", data, err)
	}
	// Appends; the exact line again is a no-op.
	if err := repo.AddToGitignore(ctx,
		IgnoreChoice{Pattern: "/build/", Gitignore: ".gitignore"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddToGitignore(ctx,
		IgnoreChoice{Pattern: "*.log", Gitignore: ".gitignore"}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, ".gitignore"))
	if string(data) != "*.log\n/build/\n" {
		t.Fatalf(".gitignore = %q, want two lines, no dupe", data)
	}

	// A file without a final newline keeps its content and gains
	// the separator; permissions survive the append.
	write(t, dir, ".gitignore", "keep.me")
	if err := os.Chmod(filepath.Join(dir, ".gitignore"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddToGitignore(ctx,
		IgnoreChoice{Pattern: "*.tmp", Gitignore: ".gitignore"}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, ".gitignore"))
	if string(data) != "keep.me\n*.tmp\n" {
		t.Fatalf(".gitignore = %q, want newline supplied", data)
	}
	if info, err := os.Stat(filepath.Join(dir, ".gitignore")); err != nil ||
		info.Mode().Perm() != 0o600 {
		t.Fatalf(".gitignore mode = %v, %v; want 0600 preserved", info, err)
	}

	// Creates parent directories for a nested .gitignore.
	if err := repo.AddToGitignore(ctx,
		IgnoreChoice{Pattern: "/local.txt", Gitignore: "sub/deep/.gitignore"}); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(dir, "sub", "deep", ".gitignore"))
	if err != nil || string(data) != "/local.txt\n" {
		t.Fatalf("nested .gitignore = %q, %v", data, err)
	}

	// A CRLF file gets a CRLF line, and its CRLF line counts as
	// already present.
	write(t, dir, "crlf/.gitignore", "*.log\r\n")
	if err := repo.AddToGitignore(ctx,
		IgnoreChoice{Pattern: "*.log", Gitignore: "crlf/.gitignore"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddToGitignore(ctx,
		IgnoreChoice{Pattern: "*.tmp", Gitignore: "crlf/.gitignore"}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "crlf", ".gitignore"))
	if string(data) != "*.log\r\n*.tmp\r\n" {
		t.Fatalf("crlf .gitignore = %q", data)
	}
}

func TestAddToGitignoreValidation(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	for _, choice := range []IgnoreChoice{
		{Pattern: "", Gitignore: ".gitignore"},
		{Pattern: "  ", Gitignore: ".gitignore"},
		{Pattern: "*.log\n*.tmp", Gitignore: ".gitignore"},
		{Pattern: "*.log", Gitignore: ""},
		{Pattern: "*.log", Gitignore: "/tmp/.gitignore"},
		{Pattern: "*.log", Gitignore: "../.gitignore"},
		{Pattern: "*.log", Gitignore: "sub/../../.gitignore"},
		{Pattern: "*.log", Gitignore: ".git/.gitignore"},
		{Pattern: "*.log", Gitignore: "sub/.git/.gitignore"},
		{Pattern: "*.log", Gitignore: "ignore.txt"},
		{Pattern: "*.log", Gitignore: "sub/.gitignore.bak"},
	} {
		if err := repo.AddToGitignore(ctx, choice); err == nil {
			t.Errorf("AddToGitignore(%+v) = nil, want error", choice)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("rejected choices created .gitignore: %v", err)
	}
}

func TestCheckIgnoreIgnoredAndNot(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, ".gitignore", "*.log\n!important.log\n")
	write(t, dir, "sub/.gitignore", "local.tmp\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	match, err := repo.CheckIgnore(ctx, "x.log")
	if err != nil || !match.Ignored || match.Source != ".gitignore" ||
		match.Line != 1 || match.Pattern != "*.log" {
		t.Fatalf("CheckIgnore(x.log) = %+v, %v", match, err)
	}
	match, err = repo.CheckIgnore(ctx, "sub/local.tmp")
	if err != nil || !match.Ignored || match.Source != "sub/.gitignore" ||
		match.Line != 1 || match.Pattern != "local.tmp" {
		t.Fatalf("CheckIgnore(sub/local.tmp) = %+v, %v", match, err)
	}
	// Not ignored: no match, no error.
	match, err = repo.CheckIgnore(ctx, "a.txt")
	if err != nil || match.Ignored {
		t.Fatalf("CheckIgnore(a.txt) = %+v, %v; want not ignored", match, err)
	}
	// A negation decides: not ignored, with the pattern named.
	match, err = repo.CheckIgnore(ctx, "important.log")
	if err != nil || match.Ignored || match.Pattern != "!important.log" ||
		match.Line != 2 {
		t.Fatalf("CheckIgnore(important.log) = %+v, %v; want negated", match, err)
	}
	// A tracked file matching a pattern is not ignored — git
	// never ignores tracked files — but the pattern is reported.
	write(t, dir, "tracked.log", "tracked\n")
	runGit(t, dir, "add", "-f", "tracked.log")
	runGit(t, dir, "commit", "-m", "force tracked log")
	match, err = repo.CheckIgnore(ctx, "tracked.log")
	if err != nil || match.Ignored || match.Pattern != "*.log" {
		t.Fatalf("CheckIgnore(tracked.log) = %+v, %v; want tracked, pattern named",
			match, err)
	}
	// A flag-shaped name is checked, not read as a flag.
	match, err = repo.CheckIgnore(ctx, "-dash.log")
	if err != nil || !match.Ignored {
		t.Fatalf("CheckIgnore(-dash.log) = %+v, %v; want ignored", match, err)
	}
	for _, bad := range []string{"", "/abs.log", "../x.log", "a/../../x.log", "."} {
		if _, err := repo.CheckIgnore(ctx, bad); err == nil {
			t.Errorf("CheckIgnore(%q) = nil error, want validation error", bad)
		}
	}
}

func TestIgnoredFiles(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, ".gitignore", "*.log\n/build/\n")
	write(t, dir, "a.txt", "one\n")
	// A tracked file matching a pattern is not an ignored
	// untracked file.
	write(t, dir, "tracked.log", "tracked\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "add", "-f", "tracked.log")
	runGit(t, dir, "commit", "-m", "force tracked log")
	write(t, dir, "x.log", "x\n")
	write(t, dir, "sub/y.log", "y\n")
	write(t, dir, "build/out.o", "o\n")
	write(t, dir, "visible.txt", "v\n")
	repo := openRepo(t, dir)

	files, err := repo.IgnoredFiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"build/out.o", "sub/y.log", "x.log"}
	if strings.Join(files, "\n") != strings.Join(want, "\n") {
		t.Fatalf("IgnoredFiles = %v, want %v (git order)", files, want)
	}
}
