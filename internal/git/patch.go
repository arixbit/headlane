package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// Patches: create (one commit, a range, or the working tree
// including untracked files), check, and apply — IntelliJ's
// Create Patch / Apply Patch. The engine is format-patch and
// apply, so a patch made here applies in a terminal and vice
// versa. Nothing is applied behind a check the caller did not
// ask for: CheckPatch is the preview, ApplyPatch is the act, and
// git's refusal comes back verbatim either way.

// gitCapture is one git run with both streams and the exit code
// kept apart — what patch apply/check and worktree prune need,
// where a non-zero exit is data (a patch that does not apply, a
// --no-index diff that found differences), not just an error.
type gitCapture struct {
	stdout   string
	stderr   string
	exitCode int
}

// runGitCapture runs git in dir with stdin fed verbatim (a patch
// never touches a temp file or argv). GIT_TERMINAL_PROMPT=0 as
// everywhere: a prompt nobody can see becomes git's error. The
// returned error is only for failing to run at all; a git exit
// code lands in the capture for the caller to judge.
func runGitCapture(ctx context.Context, dir, stdin string, args ...string) (gitCapture, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	capture := gitCapture{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		return capture, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		capture.exitCode = exitErr.ExitCode()
		return capture, nil
	}
	return capture, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
}

// runStreamingLines is runStreaming for commands whose progress
// lands on both streams — submodule update reports checkouts on
// stdout and cloning on stderr, git-lfs splits similarly. Lines
// (split on \r as well as \n) go to progress as they arrive,
// serialised; the error shape matches the runner's, both streams
// verbatim.
func runStreamingLines(ctx context.Context, dir string, args []string, progress func(string)) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	var mu sync.Mutex
	var tail []string
	var wg sync.WaitGroup
	scan := func(pipe interface{ Read([]byte) (int, error) }) {
		defer wg.Done()
		scanner := bufio.NewScanner(pipe)
		scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
		scanner.Split(splitProgressLines)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			mu.Lock()
			tail = append(tail, line)
			if len(tail) > 20 {
				tail = tail[1:]
			}
			if progress != nil {
				progress(line)
			}
			mu.Unlock()
		}
	}
	wg.Add(2)
	go scan(stdout)
	go scan(stderr)
	wg.Wait()
	if err := cmd.Wait(); err != nil {
		msg := strings.Join(tail, "\n")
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

// combined is both streams trimmed, stderr first — git splits
// its story across them (see ExecRunner).
func (c gitCapture) combined() string {
	msg := strings.TrimSpace(c.stderr)
	if out := strings.TrimSpace(c.stdout); out != "" && out != msg {
		if msg != "" {
			msg += "\n"
		}
		msg += out
	}
	return msg
}

// verbatimError is the runner's error shape for a failed capture.
func (c gitCapture) verbatimError(args []string) error {
	msg := c.combined()
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", c.exitCode)
	}
	return fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
}

// validRevOperand keeps a revision operand from ever being read
// as a flag, a pathspec or a range: no leading '-' or ':', no
// whitespace or control characters, no "..". Branch names, tags,
// hashes and HEAD~2 shapes pass; git judges the rest verbatim.
func validRevOperand(rev string) error {
	if rev == "" {
		return errors.New("revision is empty")
	}
	if strings.HasPrefix(rev, "-") || strings.HasPrefix(rev, ":") {
		return fmt.Errorf("revision %q starts with %q", rev, rev[:1])
	}
	if strings.Contains(rev, "..") {
		return fmt.Errorf("revision %q contains '..'", rev)
	}
	for _, r := range rev {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("revision %q contains whitespace or control characters", rev)
		}
	}
	return nil
}

// CreatePatch renders a format-patch (email headers included, as
// git format-patch --stdout writes them) for one commit or an
// "a..b" range. A single root commit works (--root); a single
// merge commit has no patch — format-patch skips merges — and
// that, like an empty range, is an error naming the spec rather
// than an empty string the UI might save as a patch file.
func (r *Repo) CreatePatch(ctx context.Context, spec string) (string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", errors.New("patch: no commit or range given")
	}
	var args []string
	if before, after, ok := strings.Cut(spec, ".."); ok {
		if err := validRevOperand(before); err != nil {
			return "", fmt.Errorf("patch: %w", err)
		}
		if err := validRevOperand(after); err != nil {
			return "", fmt.Errorf("patch: %w", err)
		}
		args = []string{"format-patch", "--stdout", before + ".." + after}
	} else {
		if err := validRevOperand(spec); err != nil {
			return "", fmt.Errorf("patch: %w", err)
		}
		out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", spec+"^{commit}")
		if err != nil {
			return "", fmt.Errorf("patch: %s is not a commit in this repository", spec)
		}
		hash := strings.TrimSpace(string(out))
		parents, err := r.runner.Run(ctx, r.Root, "rev-list", "--parents", "-n", "1", hash)
		if err != nil {
			return "", err
		}
		fields := strings.Fields(string(parents))
		if len(fields) < 2 {
			// Root commit: "<hash>^!" does not mean the root
			// alone to format-patch, --root does.
			args = []string{"format-patch", "--stdout", "--root", hash}
		} else {
			args = []string{"format-patch", "--stdout", fields[1] + ".." + hash}
		}
	}
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(out)) == "" {
		return "", fmt.Errorf("patch: %s produces an empty patch (no commits, or only merges, which format-patch skips)", spec)
	}
	return string(out), nil
}

// emptyTree is git's well-known empty tree object; diffing
// against it in a repository with no commits yet gives the same
// net change diff HEAD would give once HEAD exists.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// WorkingPatch renders the working tree's changes as one patch:
// tracked changes against HEAD (staged and unstaged together,
// --binary so binary files round-trip), then untracked files as
// new-file patches. paths empty means everything; otherwise only
// those paths (directories include what is under them). No
// changes at all is an error, not an empty patch. A changed
// submodule appears as a gitlink line git apply cannot apply
// everywhere — that refusal is apply's, verbatim, at apply time.
func (r *Repo) WorkingPatch(ctx context.Context, paths []string) (string, error) {
	for _, p := range paths {
		if p == "" || strings.HasPrefix(p, "-") {
			return "", fmt.Errorf("patch: path %q is empty or starts with '-'", p)
		}
		for _, c := range p {
			if c < ' ' || c == 0x7f {
				return "", fmt.Errorf("patch: path %q contains control characters", p)
			}
		}
	}
	specs := make([]string, len(paths))
	for i, p := range paths {
		specs[i] = literal(p)
	}
	base := "HEAD"
	if _, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		base = emptyTree
	}
	args := []string{"diff", "--binary", "--no-color", base, "--"}
	args = append(args, specs...)
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return "", err
	}
	var patch strings.Builder
	patch.Write(out)

	statusArgs := []string{"status", "--porcelain=v1", "-z", "--untracked-files=all", "--"}
	statusArgs = append(statusArgs, specs...)
	statusOut, err := r.runner.Run(ctx, r.Root, statusArgs...)
	if err != nil {
		return "", err
	}
	changes, err := ParseStatus(statusOut)
	if err != nil {
		return "", err
	}
	for _, change := range changes {
		if !change.Untracked() {
			continue
		}
		// --no-index exits 1 when it found differences: that is
		// success with a patch, not a failure.
		diffArgs := []string{"diff", "--no-index", "--binary", "--no-color", "--", "/dev/null", change.Path}
		capture, err := runGitCapture(ctx, r.Root, "", diffArgs...)
		if err != nil {
			return "", err
		}
		if capture.exitCode != 0 && capture.exitCode != 1 {
			return "", capture.verbatimError(diffArgs)
		}
		patch.WriteString(capture.stdout)
	}
	if strings.TrimSpace(patch.String()) == "" {
		return "", errors.New("patch: no changes to include")
	}
	return patch.String(), nil
}

// PatchCheck is the preview of applying a patch: which files it
// touches, whether it applies cleanly to the current tree, and
// git's own complaint when it does not.
type PatchCheck struct {
	// Files are the destination paths the patch touches, in
	// patch order (a rename lists its new name).
	Files   []string
	Applies bool
	// Detail is git's verbatim complaint when Applies is false.
	Detail string
}

// CheckPatch parses patch (plain diff or format-patch) and checks
// it against the current working tree without touching anything.
// Empty or unparseable input is an error; a well-formed patch
// that does not apply is Applies=false with Detail, not an error.
func (r *Repo) CheckPatch(ctx context.Context, patch string) (PatchCheck, error) {
	var check PatchCheck
	if strings.TrimSpace(patch) == "" {
		return check, errors.New("patch: empty patch")
	}
	numstatArgs := []string{"apply", "--numstat", "-z"}
	capture, err := runGitCapture(ctx, r.Root, patch, numstatArgs...)
	if err != nil {
		return check, err
	}
	if capture.exitCode != 0 {
		return check, fmt.Errorf("patch: not a valid patch: %s", capture.combined())
	}
	// -z numstat: "added\tdeleted\tpath" per NUL field; a rename
	// is "added\tdeleted\t" followed by old and new path fields.
	fields := strings.Split(capture.stdout, "\x00")
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if entry == "" {
			continue
		}
		parts := strings.SplitN(entry, "\t", 3)
		if len(parts) < 3 {
			return check, fmt.Errorf("patch: malformed numstat entry %q", entry)
		}
		if parts[2] == "" {
			// Rename/copy: next two fields are old and new.
			if i+2 >= len(fields) {
				return check, fmt.Errorf("patch: malformed numstat rename entry %q", entry)
			}
			check.Files = append(check.Files, fields[i+2])
			i += 2
		} else {
			check.Files = append(check.Files, parts[2])
		}
	}
	if len(check.Files) == 0 {
		return check, errors.New("patch: patch touches no files")
	}
	checkArgs := []string{"apply", "--check"}
	capture, err = runGitCapture(ctx, r.Root, patch, checkArgs...)
	if err != nil {
		return check, err
	}
	check.Applies = capture.exitCode == 0
	if !check.Applies {
		check.Detail = capture.combined()
	}
	return check, nil
}

// ApplyPatch applies patch to the working tree (git apply), the
// patch fed on stdin. stage also stages the result (--index);
// threeWay falls back to a three-way merge using the blob hashes
// in the patch (--3way), which on conflict leaves conflict
// markers and unmerged (UU) index entries for the merge tool —
// git's error comes back verbatim and the conflict is the user's
// to resolve, never auto-resolved here. The caller checks first
// (CheckPatch) when it wants a preview; a plain apply is atomic
// enough that a refused patch leaves the tree as it was.
func (r *Repo) ApplyPatch(ctx context.Context, patch string, threeWay, stage bool) error {
	if strings.TrimSpace(patch) == "" {
		return errors.New("patch: empty patch")
	}
	args := []string{"apply"}
	if threeWay {
		args = append(args, "--3way")
	}
	if stage {
		args = append(args, "--index")
	}
	capture, err := runGitCapture(ctx, r.Root, patch, args...)
	if err != nil {
		return err
	}
	if capture.exitCode != 0 {
		return capture.verbatimError(args)
	}
	return nil
}
