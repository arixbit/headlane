package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSplitDiffCommand(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{"opendiff", []string{"opendiff"}},
		{"code --diff {local} {remote}",
			[]string{"code", "--diff", "{local}", "{remote}"}},
		{`"my editor" --flag='a b' "c d" $LOCAL $REMOTE`,
			[]string{"my editor", "--flag=a b", "c d", "$LOCAL", "$REMOTE"}},
		{`my\ editor {local}`, []string{"my editor", "{local}"}},
		{`C:\tools\diff.exe {local} {remote}`,
			[]string{`C:\tools\diff.exe`, "{local}", "{remote}"}},
		{`"C:\Program Files\diff.exe" {local}`,
			[]string{`C:\Program Files\diff.exe`, "{local}"}},
		{"  spaced   out  ", []string{"spaced", "out"}},
		{"tool '' {local}", []string{"tool", "", "{local}"}},
	} {
		got, err := SplitDiffCommand(tc.command)
		if err != nil {
			t.Errorf("SplitDiffCommand(%q): %v", tc.command, err)
			continue
		}
		if !equalStrings(got, tc.want) {
			t.Errorf("SplitDiffCommand(%q) = %q, want %q", tc.command, got, tc.want)
		}
	}
	for _, command := range []string{"", "   ", `"unterminated`, `'unterminated`} {
		if _, err := SplitDiffCommand(command); err == nil {
			t.Errorf("SplitDiffCommand(%q) should error", command)
		}
	}
}

// diffScript writes an executable shell script that records the
// contents of its first two arguments and the first argument's
// path into marker files, so a test can see what the tool was
// handed and when its temp files disappear.
func diffScript(t *testing.T, dir, name string) (script, localMark, remoteMark, pathMark string) {
	t.Helper()
	localMark = filepath.Join(dir, name+"-local")
	remoteMark = filepath.Join(dir, name+"-remote")
	pathMark = filepath.Join(dir, name+"-path")
	script = filepath.Join(dir, name+".sh")
	body := "#!/bin/sh\n" +
		"cat \"$1\" > '" + localMark + "'\n" +
		"cat \"$2\" > '" + remoteMark + "'\n" +
		"printf '%s' \"$1\" > '" + pathMark + "'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, localMark, remoteMark, pathMark
}

// waitForFile polls until path exists with non-empty content.
func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return string(data)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
	return ""
}

func TestExternalDiffLaunchPlaceholdersAndCleanup(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	markers := t.TempDir()

	// {local}/{remote} placeholders, same basename on both
	// sides: contents must arrive intact and distinct.
	script, localMark, remoteMark, pathMark := diffScript(t, markers, "tool")
	command := `"` + script + `" {local} {remote}`
	if err := repo.LaunchExternalDiff(ctx, command,
		"src/a.txt", "left content\n", "src/a.txt", "right content\n"); err != nil {
		t.Fatal(err)
	}
	if got := waitForFile(t, localMark); got != "left content\n" {
		t.Fatalf("local side = %q", got)
	}
	if got := waitForFile(t, remoteMark); got != "right content\n" {
		t.Fatalf("remote side = %q", got)
	}
	leftPath := waitForFile(t, pathMark)
	if filepath.Base(leftPath) != "a.txt" ||
		filepath.Base(filepath.Dir(leftPath)) != "left" {
		t.Fatalf("left temp path = %q, want .../left/a.txt", leftPath)
	}
	// After the tool exits its temp directory is removed.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(leftPath); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("temp file %s not cleaned up after tool exit", leftPath)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// $LOCAL/$REMOTE spellings.
	script, localMark, remoteMark, _ = diffScript(t, markers, "dollar")
	if err := repo.LaunchExternalDiff(ctx, script+" $LOCAL $REMOTE",
		"b.txt", "L\n", "b.txt", "R\n"); err != nil {
		t.Fatal(err)
	}
	if got := waitForFile(t, localMark); got != "L\n" {
		t.Fatalf("$LOCAL side = %q", got)
	}
	if got := waitForFile(t, remoteMark); got != "R\n" {
		t.Fatalf("$REMOTE side = %q", got)
	}

	// No placeholders: local then remote are appended.
	script, localMark, remoteMark, _ = diffScript(t, markers, "bare")
	if err := repo.LaunchExternalDiff(ctx, script,
		"c.txt", "appended left\n", "c.txt", "appended right\n"); err != nil {
		t.Fatal(err)
	}
	if got := waitForFile(t, localMark); got != "appended left\n" {
		t.Fatalf("appended local side = %q", got)
	}
	if got := waitForFile(t, remoteMark); got != "appended right\n" {
		t.Fatalf("appended remote side = %q", got)
	}

	// Empty command and a missing binary are errors, not launches.
	if err := repo.LaunchExternalDiff(ctx, "  ", "a", "x", "b", "y"); err == nil {
		t.Fatal("empty external diff command should error")
	}
	err := repo.LaunchExternalDiff(ctx,
		"/nonexistent/headlane-diff-tool {local} {remote}", "a", "x", "b", "y")
	if err == nil || !strings.Contains(err.Error(), "headlane-diff-tool") {
		t.Fatalf("missing binary err = %v", err)
	}
}
