package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMatchToolRule(t *testing.T) {
	rules := []ToolRule{
		{Pattern: "*.test.go", DiffCommand: "gotest-diff"},
		{Pattern: "*.go", DiffCommand: "go-diff", MergeCommand: "go-merge"},
		{Pattern: "*.png", DiffCommand: "img-diff"},
		{Pattern: "src/*.md", DiffCommand: "md-diff"},
		{Pattern: "docs/**/*.txt", DiffCommand: "txt-diff"},
		{Pattern: "", DiffCommand: "never"},
		{Pattern: "[bad", DiffCommand: "never"},
		{Pattern: "*", DiffCommand: "fallback"},
	}
	for _, tc := range []struct{ path, want string }{
		{"main.go", "go-diff"},
		{"pkg/deep/main.go", "go-diff"},     // basename match at depth
		{"pkg/main.test.go", "gotest-diff"}, // first match wins
		{"assets/SHOT.PNG", "img-diff"},     // case-insensitive type
		{"src/readme.md", "md-diff"},        // path-anchored glob
		{"other/readme.md", "fallback"},     // src/*.md does not float
		{"src/sub/readme.md", "fallback"},   // * does not cross /
		{"docs/a/b/c.txt", "txt-diff"},      // ** crosses /
		{"docs/top.txt", "txt-diff"},        // ** consumes zero segments
		{"Makefile", "fallback"},
		{`pkg\win.go`, "go-diff"}, // backslash path tolerated
	} {
		rule, ok := MatchToolRule(rules, tc.path)
		if !ok || rule.DiffCommand != tc.want {
			t.Errorf("MatchToolRule(%q) = %+v, %v; want diff %q", tc.path, rule, ok, tc.want)
		}
	}
	if _, ok := MatchToolRule(nil, "main.go"); ok {
		t.Error("no rules should not match")
	}
	if _, ok := MatchToolRule([]ToolRule{{Pattern: "*.rs"}}, "main.go"); ok {
		t.Error("non-matching rule matched")
	}
	// A rule may override only one side; the other stays "" for
	// the caller's default.
	rule, _ := MatchToolRule(rules, "x.png")
	if rule.MergeCommand != "" {
		t.Errorf("png rule merge = %q, want empty", rule.MergeCommand)
	}
}

func TestToolRuleValidate(t *testing.T) {
	for _, rule := range []ToolRule{
		{Pattern: "*.go", DiffCommand: "code --diff {local} {remote}"},
		{Pattern: "*.png"}, // inert but valid
	} {
		if err := rule.Validate(); err != nil {
			t.Errorf("Validate(%+v): %v", rule, err)
		}
	}
	for _, rule := range []ToolRule{
		{Pattern: ""},
		{Pattern: "  "},
		{Pattern: "[bad"},
		{Pattern: "*.go", MergeCommand: `"unterminated`},
	} {
		if err := rule.Validate(); err == nil {
			t.Errorf("Validate(%+v) should error", rule)
		}
	}
}

// mergeScript records its argv (one per line) and the contents
// of the base/local/remote files, then writes the resolution
// into the merged path it was handed as $4... via placeholders
// the test chooses. Args order is whatever the command says;
// the script treats $1..$3 as base/local/remote and $4 as merged.
func mergeScript(t *testing.T, dir string) (script, argvMark, sidesMark string) {
	t.Helper()
	argvMark = filepath.Join(dir, "argv")
	sidesMark = filepath.Join(dir, "sides")
	script = filepath.Join(dir, "mergetool.sh")
	body := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > '" + argvMark + "'\n" +
		"{ cat \"$1\"; echo ---; cat \"$2\"; echo ---; cat \"$3\"; } > '" + sidesMark + "'\n" +
		"printf 'resolved by tool\\n' > \"$4\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, argvMark, sidesMark
}

func TestLaunchExternalMergePlaceholdersAndNoAutoResolve(t *testing.T) {
	dir, repo := mergeConflictRepo(t)
	ctx := context.Background()
	script, argvMark, sidesMark := mergeScript(t, t.TempDir())

	done, err := repo.LaunchExternalMergeAsync(ctx,
		`"`+script+`" {base} {local} {remote} {merged}`, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("tool exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("external merge tool did not exit")
	}

	argv := strings.Split(strings.TrimSpace(waitForFile(t, argvMark)), "\n")
	if len(argv) != 4 {
		t.Fatalf("argv = %q, want 4 paths", argv)
	}
	// {merged} is the real working file; the stages are temps
	// under base/local/remote keeping the real basename.
	if argv[3] != filepath.Join(dir, "a.txt") {
		t.Errorf("merged arg = %q, want working file", argv[3])
	}
	for i, side := range []string{"base", "local", "remote"} {
		if filepath.Base(argv[i]) != "a.txt" ||
			filepath.Base(filepath.Dir(argv[i])) != side {
			t.Errorf("argv[%d] = %q, want .../%s/a.txt", i, argv[i], side)
		}
		// Temps are cleaned up once the tool exits.
		if _, err := os.Stat(argv[i]); !os.IsNotExist(err) {
			t.Errorf("temp %s still exists after tool exit", argv[i])
		}
	}
	if got := waitForFile(t, sidesMark); got !=
		"one\nshared\nthree\n---\none\nmain\nthree\n---\none\nfeature\nthree\n" {
		t.Errorf("stage contents = %q", got)
	}
	// The tool's write landed in the working tree...
	data, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil || string(data) != "resolved by tool\n" {
		t.Fatalf("working file = %q err=%v", data, err)
	}
	// ...but nothing was staged or marked resolved for the user.
	conflicts, err := repo.Conflicts(ctx)
	if err != nil || len(conflicts) != 1 {
		t.Fatalf("conflicts after tool = %+v err=%v, want still conflicted", conflicts, err)
	}
}

func TestLaunchExternalMergeNoPlaceholderAppendsAndRefusals(t *testing.T) {
	dir, repo := mergeConflictRepo(t)
	ctx := context.Background()
	script, argvMark, _ := mergeScript(t, t.TempDir())

	// No placeholders: base local remote merged appended.
	done, err := repo.LaunchExternalMergeAsync(ctx, `"`+script+`"`, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	argv := strings.Split(strings.TrimSpace(waitForFile(t, argvMark)), "\n")
	if len(argv) != 4 || argv[3] != filepath.Join(dir, "a.txt") {
		t.Fatalf("appended argv = %q", argv)
	}

	// Refusals: not conflicted, bad path, empty command.
	write(t, dir, "clean.txt", "clean\n")
	for _, tc := range []struct{ command, path string }{
		{`"` + script + `" {merged}`, "clean.txt"},
		{`"` + script + `" {merged}`, "../escape.txt"},
		{"", "a.txt"},
		{`"unterminated`, "a.txt"},
	} {
		if err := repo.LaunchExternalMerge(ctx, tc.command, tc.path); err == nil {
			t.Errorf("LaunchExternalMerge(%q, %q) should refuse", tc.command, tc.path)
		}
	}
}

func TestLaunchExternalMergeRefusesBinaryConflict(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "bin.dat", "a\x00b\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "bin.dat", "c\x00d\n")
	commitAll(t, dir, "feature")
	runGit(t, dir, "switch", "main")
	write(t, dir, "bin.dat", "e\x00f\n")
	commitAll(t, dir, "main")
	repo := openRepo(t, dir)
	if err := repo.MergeBranch(context.Background(), "feature"); err == nil {
		t.Fatal("merge should conflict")
	}
	err := repo.LaunchExternalMerge(context.Background(), "true {merged}", "bin.dat")
	if err == nil || !strings.Contains(err.Error(), "not a text conflict") {
		t.Fatalf("binary merge err = %v", err)
	}
}

func TestBlameArgsMapping(t *testing.T) {
	for _, tc := range []struct {
		opts BlameDisplayOptions
		want string
	}{
		{BlameDisplayOptions{}, "blame --line-porcelain"},
		{DefaultBlameDisplayOptions(), "blame --line-porcelain -M -C"},
		{BlameDisplayOptions{IgnoreWhitespace: true}, "blame --line-porcelain -w"},
		{BlameDisplayOptions{DetectMoves: true, DetectCopies: true, CopiesHarder: true, IgnoreWhitespace: true},
			"blame --line-porcelain -w -M -C -C"},
		{BlameDisplayOptions{CopiesHarder: true}, "blame --line-porcelain -C -C"},
	} {
		if got := strings.Join(blameArgs(tc.opts), " "); got != tc.want {
			t.Errorf("blameArgs(%+v) = %q, want %q", tc.opts, got, tc.want)
		}
	}
}

func TestBlameWithOptionsWhitespaceAttribution(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "alpha\nbeta\n")
	runGitAs(t, dir, "alice", "add", ".")
	runGitAs(t, dir, "alice", "commit", "-m", "first")
	// Bob only re-indents: a whitespace-only change.
	write(t, dir, "a.txt", "    alpha\n\tbeta\n")
	runGitAs(t, dir, "bob", "add", ".")
	runGitAs(t, dir, "bob", "commit", "-m", "reindent")
	repo := openRepo(t, dir)
	ctx := context.Background()

	plain, err := repo.BlameWithOptions(ctx, "", "a.txt", BlameDisplayOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) != 2 || plain[0].Author != "bob" || plain[1].Author != "bob" {
		t.Fatalf("plain blame authors = %+v, want bob (whitespace counts)", plain)
	}
	ignoreWS, err := repo.BlameWithOptions(ctx, "", "a.txt",
		BlameDisplayOptions{IgnoreWhitespace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ignoreWS) != 2 || ignoreWS[0].Author != "alice" || ignoreWS[1].Author != "alice" {
		t.Fatalf("-w blame authors = %+v, want alice", ignoreWS)
	}
	// Default options reproduce Blame exactly.
	def, err := repo.BlameWithOptions(ctx, "", "a.txt", DefaultBlameDisplayOptions())
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := repo.Blame(ctx, "", "a.txt", BlameOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(def) != len(legacy) {
		t.Fatalf("default %d lines vs Blame %d", len(def), len(legacy))
	}
	for i := range def {
		if def[i].Hash != legacy[i].Hash || def[i].Author != legacy[i].Author {
			t.Errorf("line %d: default %+v vs Blame %+v", i, def[i], legacy[i])
		}
	}
}

func TestBlameWithOptionsDetectMoves(t *testing.T) {
	dir := initRepo(t)
	var block, rest strings.Builder
	for i := 1; i <= 6; i++ {
		block.WriteString(strings.Repeat("moved line ", 1) +
			string(rune('a'+i)) + " unique content here\n")
	}
	for i := 1; i <= 10; i++ {
		rest.WriteString("stationary line " + string(rune('a'+i)) + " stays put\n")
	}
	write(t, dir, "a.txt", block.String()+rest.String())
	runGitAs(t, dir, "alice", "add", ".")
	runGitAs(t, dir, "alice", "commit", "-m", "first")
	// Bob moves alice's block from the top to the bottom.
	write(t, dir, "a.txt", rest.String()+block.String())
	runGitAs(t, dir, "bob", "add", ".")
	runGitAs(t, dir, "bob", "commit", "-m", "move block")
	repo := openRepo(t, dir)
	ctx := context.Background()

	plain, err := repo.BlameWithOptions(ctx, "", "a.txt", BlameDisplayOptions{})
	if err != nil {
		t.Fatal(err)
	}
	moved := plain[len(plain)-1]
	if moved.Author != "bob" {
		t.Fatalf("plain blame moved line author = %q, want bob (no -M)", moved.Author)
	}
	withMoves, err := repo.BlameWithOptions(ctx, "", "a.txt",
		BlameDisplayOptions{DetectMoves: true})
	if err != nil {
		t.Fatal(err)
	}
	moved = withMoves[len(withMoves)-1]
	if moved.Author != "alice" {
		t.Fatalf("-M blame moved line author = %q, want alice", moved.Author)
	}
}
