package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

// External diff tool launch, IntelliJ's "external diff" setting:
// the user configures a command such as "code --diff {local}
// {remote}" or "opendiff", and Headlane writes the two sides to
// temp files and starts the tool on them. The command is the
// user's own configuration, executed directly as argv — never
// through a shell — so shell syntax (pipes, redirects, $VARS
// other than the placeholders below) does not work and cannot
// smuggle anything in from repository content: labels and file
// contents only ever become temp-file names and bytes, never
// part of the command line.

// SplitDiffCommand splits a configured external-diff command
// into argv, respecting single and double quotes so a tool path
// or argument containing spaces can be quoted:
// `"my editor" --flag='a b' {local} {remote}`. A backslash
// escapes a following space, quote or backslash (outside quotes
// and for \" / \\ inside double quotes); before any other
// character it stays literal, so an unquoted Windows path like
// C:\tools\diff.exe survives intact. An empty command or an
// unterminated quote is an error — this is also the UI's
// validation for the setting.
func SplitDiffCommand(command string) ([]string, error) {
	var argv []string
	var token strings.Builder
	started := false // current token exists, even if still empty ('')
	flush := func() {
		if started {
			argv = append(argv, token.String())
			token.Reset()
			started = false
		}
	}

	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case unicode.IsSpace(c):
			flush()
		case c == '\'':
			started = true
			closed := false
			for i++; i < len(runes); i++ {
				if runes[i] == '\'' {
					closed = true
					break
				}
				token.WriteRune(runes[i])
			}
			if !closed {
				return nil, fmt.Errorf("external diff command %q: unterminated single quote", command)
			}
		case c == '"':
			started = true
			closed := false
			for i++; i < len(runes); i++ {
				if runes[i] == '"' {
					closed = true
					break
				}
				if runes[i] == '\\' && i+1 < len(runes) &&
					(runes[i+1] == '"' || runes[i+1] == '\\') {
					i++
				}
				token.WriteRune(runes[i])
			}
			if !closed {
				return nil, fmt.Errorf("external diff command %q: unterminated double quote", command)
			}
		case c == '\\' && i+1 < len(runes) &&
			(unicode.IsSpace(runes[i+1]) || runes[i+1] == '\'' ||
				runes[i+1] == '"' || runes[i+1] == '\\'):
			started = true
			i++
			token.WriteRune(runes[i])
		default:
			started = true
			token.WriteRune(c)
		}
	}
	flush()
	if len(argv) == 0 || argv[0] == "" {
		return nil, fmt.Errorf("external diff command is empty")
	}
	return argv, nil
}

// LaunchExternalDiff writes leftContent and rightContent to temp
// files and starts the configured command on them, returning as
// soon as the tool is running — the caller does not wait for the
// user to finish reading the diff. The temp directory is removed
// once the tool exits, so the files live exactly as long as the
// tool does; a tool that forks into the background and exits
// immediately (some editors do without a --wait flag) can lose
// its files, which is the configured command's contract to
// avoid, as in IntelliJ.
//
// Placeholders in the command are replaced with the temp paths:
// {local} and $LOCAL for the left side, {remote} and $REMOTE
// for the right (IntelliJ's macro spellings), anywhere inside an
// argument. With no placeholder at all the two paths are
// appended, local then remote ("opendiff" alone works). Naming
// only one side is the user's choice and is honoured as-is.
//
// The temp files sit in left/ and right/ subdirectories under
// names derived from the labels' basenames, so both sides of
// src/main.go keep their real name and extension for the tool's
// syntax highlighting. The tool runs with the repository root as
// its working directory. ctx is checked before starting; after
// that the tool is deliberately detached from ctx — cancelling
// the request that launched a diff must not kill the window the
// user is reading. An empty command, an unparseable command, or
// a binary that cannot start is an error, temp files cleaned up.
func (r *Repo) LaunchExternalDiff(ctx context.Context, command,
	leftLabel, leftContent, rightLabel, rightContent string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	argv, err := SplitDiffCommand(command)
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "headlane-extdiff-*")
	if err != nil {
		return fmt.Errorf("external diff: create temp dir: %w", err)
	}
	leftPath, err := writeDiffSide(dir, "left", leftLabel, leftContent)
	if err == nil {
		var rightPath string
		rightPath, err = writeDiffSide(dir, "right", rightLabel, rightContent)
		if err == nil {
			err = startDiffTool(r, argv, leftPath, rightPath, dir)
		}
	}
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	return nil
}

// startDiffTool substitutes the placeholders, starts the tool,
// and arranges temp-dir cleanup on exit. On a start failure the
// caller removes the temp dir.
func startDiffTool(r *Repo, argv []string, leftPath, rightPath, dir string) error {
	substituted := false
	for i, arg := range argv {
		replaced := strings.NewReplacer(
			"{local}", leftPath, "$LOCAL", leftPath,
			"{remote}", rightPath, "$REMOTE", rightPath,
		).Replace(arg)
		if replaced != arg {
			substituted = true
			argv[i] = replaced
		}
	}
	if !substituted {
		argv = append(argv, leftPath, rightPath)
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	if r != nil && r.Root != "" {
		cmd.Dir = r.Root
	}
	// Stdin/stdout/stderr stay nil (/dev/null): a GUI tool needs
	// none of them, and a chatty one must not write into ours.
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch external diff %q: %w", argv[0], err)
	}
	go func() {
		cmd.Wait()
		os.RemoveAll(dir)
	}()
	return nil
}

// writeDiffSide writes one side under dir/<side>/<name>, where
// name is the label's basename with unsafe characters replaced,
// and returns the file path.
func writeDiffSide(dir, side, label, content string) (string, error) {
	sideDir := filepath.Join(dir, side)
	if err := os.MkdirAll(sideDir, 0o700); err != nil {
		return "", fmt.Errorf("external diff: create temp dir: %w", err)
	}
	filePath := filepath.Join(sideDir, diffFileName(label))
	if err := os.WriteFile(filePath, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("external diff: write temp file: %w", err)
	}
	return filePath, nil
}

// diffFileName derives a safe temp-file name from a side label:
// the basename (labels are often repo paths, with either slash),
// every character outside [A-Za-z0-9._-] replaced by '_', and
// "file" when nothing usable remains. Length is capped so a
// pathological label cannot exceed filesystem limits; the
// extension is kept when truncating.
func diffFileName(label string) string {
	name := path.Base(strings.ReplaceAll(label, "\\", "/"))
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}
	name = strings.Trim(b.String(), ".")
	if name == "" {
		return "file"
	}
	const maxName = 100
	if len(name) > maxName {
		ext := path.Ext(name)
		if len(ext) < maxName {
			name = name[:maxName-len(ext)] + ext
		} else {
			name = name[:maxName]
		}
	}
	return name
}
