package git

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Clone and Init: getting a repository onto disk, the two entries
// IntelliJ's welcome screen offers beside Open. Both drive the
// system git like everything else here, so credential helpers,
// SSH keys and LFS behave exactly as they do in a terminal —
// except GIT_TERMINAL_PROMPT=0 (see ExecRunner): a credential
// prompt nobody can see becomes git's verbatim error instead of
// a hang.

// CloneOptions is one clone: URL into Directory/Name.
type CloneOptions struct {
	URL string
	// Directory is the parent directory the clone lands in.
	Directory string
	// Name is the new directory's name; empty derives it from
	// the URL (CloneNameFromURL).
	Name string
	// Branch checks out this branch instead of the remote HEAD
	// (git clone --branch); "" is the default.
	Branch string
	// Depth > 0 makes a shallow clone of that depth
	// (git clone --depth), IntelliJ's shallow-clone option.
	Depth int
}

// Dest is where the clone will land: Directory/Name.
func (o CloneOptions) Dest() string {
	name := o.Name
	if name == "" {
		name = CloneNameFromURL(o.URL)
	}
	return filepath.Join(o.Directory, name)
}

// CloneNameFromURL derives the directory name git itself would
// pick: the last path element, minus a .git suffix, for both URL
// and scp-like (git@host:owner/repo.git) forms. "" when nothing
// usable remains.
func CloneNameFromURL(url string) string {
	s := strings.TrimSpace(url)
	s = strings.TrimSuffix(s, "/")
	if i := strings.LastIndexAny(s, "/:"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(s, ".git")
	if s == "." || s == ".." {
		return ""
	}
	return s
}

// ValidateCloneURL rejects what must never reach git's argv as a
// repository operand: empty, a leading '-' (read as a flag —
// --upload-pack=… is the classic clone injection), whitespace or
// control characters inside. Everything else — https, ssh, git,
// file URLs, scp-like git@host:path, local paths — is git's to
// judge, and its error comes back verbatim.
func ValidateCloneURL(url string) error {
	s := strings.TrimSpace(url)
	if s == "" {
		return fmt.Errorf("clone: URL is empty")
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("clone: URL %q starts with '-'", url)
	}
	for _, r := range s {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("clone: URL %q contains whitespace or control characters", url)
		}
	}
	return nil
}

// Clone runs git clone with progress lines streamed to progress
// (nil for none): git writes them to stderr with \r updates, and
// the callback gets each non-empty segment trimmed. The context
// cancels the clone; a failed or cancelled clone removes the
// destination it created, so a retry starts clean instead of
// tripping over a half-clone — a pre-existing empty destination
// is emptied back to empty, never deleted. A destination that
// already exists and is not empty is refused before git runs,
// naming the path, as IntelliJ does.
func Clone(ctx context.Context, opts CloneOptions, progress func(string)) (string, error) {
	if err := ValidateCloneURL(opts.URL); err != nil {
		return "", err
	}
	if strings.TrimSpace(opts.Directory) == "" {
		return "", fmt.Errorf("clone: no destination directory")
	}
	name := opts.Name
	if name == "" {
		name = CloneNameFromURL(opts.URL)
	}
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return "", fmt.Errorf("clone: %q is not a usable directory name", opts.Name)
	}
	if strings.HasPrefix(opts.Branch, "-") {
		return "", fmt.Errorf("clone: branch %q starts with '-'", opts.Branch)
	}
	dest := filepath.Join(opts.Directory, name)
	created := false
	if entries, err := os.ReadDir(dest); err == nil {
		if len(entries) > 0 {
			return "", fmt.Errorf(
				"clone: %s already exists and is not empty", dest)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("clone: check %s: %w", dest, err)
	} else {
		created = true
	}
	if err := os.MkdirAll(opts.Directory, 0o755); err != nil {
		return "", fmt.Errorf("clone: create %s: %w", opts.Directory, err)
	}

	args := []string{"clone", "--progress"}
	if opts.Depth > 0 {
		args = append(args, "--depth", fmt.Sprint(opts.Depth))
	}
	if opts.Branch != "" {
		args = append(args, "--branch", opts.Branch)
	}
	// "--" ends option parsing where git clone accepts it, so the
	// URL operand can never be read as a flag even if validation
	// above is bypassed by a future caller.
	args = append(args, "--", strings.TrimSpace(opts.URL), dest)
	if err := runStreaming(ctx, opts.Directory, args, progress); err != nil {
		if created {
			os.RemoveAll(dest)
		} else if entries, rerr := os.ReadDir(dest); rerr == nil {
			for _, e := range entries {
				os.RemoveAll(filepath.Join(dest, e.Name()))
			}
		}
		return "", err
	}
	return dest, nil
}

// Init creates a Git repository in dir (creating dir if needed),
// IntelliJ's "Create Git Repository" for a folder that is not one
// yet, and opens it. An existing repository is returned as-is:
// git init there is a harmless reinitialisation, and Open is the
// validation either way.
func Init(ctx context.Context, dir string) (*Repo, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("init: no directory")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("init: create %s: %w", dir, err)
	}
	if _, err := (ExecRunner{}).Run(ctx, dir, "init"); err != nil {
		return nil, err
	}
	return Open(ctx, dir)
}

// runStreaming is ExecRunner.Run with stderr streamed line-wise
// (split on \r as well as \n: clone progress rewrites its line)
// to progress while the command runs. The error shape matches
// Run: git's own words, both streams, verbatim.
func runStreaming(ctx context.Context, dir string, args []string, progress func(string)) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout strings.Builder
	cmd.Stdout = &stdout
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	var tail []string
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	scanner.Split(splitProgressLines)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		tail = append(tail, line)
		if len(tail) > 20 {
			tail = tail[1:]
		}
		if progress != nil {
			progress(line)
		}
	}
	if err := cmd.Wait(); err != nil {
		msg := strings.Join(tail, "\n")
		if out := strings.TrimSpace(stdout.String()); out != "" {
			if msg != "" {
				msg += "\n"
			}
			msg += out
		}
		if msg == "" {
			msg = err.Error()
			if ctx.Err() != nil {
				msg += " (" + ctx.Err().Error() + ")"
			}
		}
		return fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return nil
}

// splitProgressLines splits on \n and \r alike.
func splitProgressLines(data []byte, atEOF bool) (advance int, token []byte, err error) {
	for i, b := range data {
		if b == '\n' || b == '\r' {
			return i + 1, data[:i], nil
		}
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}
