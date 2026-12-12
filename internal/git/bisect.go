package git

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Bisect: binary search for the commit that introduced a bug,
// driven through git bisect so the state (BISECT_LOG,
// refs/bisect/*) is the same one a terminal bisect leaves —
// either tool can continue the other's session. There is
// deliberately no `bisect run`: executing an arbitrary command
// from the GUI is a different trust decision, and marking
// good/bad/skip by hand is the IntelliJ-shaped interaction.

// BisectState is the bisect session's picture.
type BisectState struct {
	Active bool
	// Done: the first bad commit is identified (FirstBad set).
	// The session stays Active until BisectReset returns HEAD.
	Done bool
	// Current is the commit checked out for testing, Subject
	// its subject line.
	Current string
	Subject string
	// FirstBad is the identified first bad commit, "" until Done.
	FirstBad string
	// Good and Bad are the marked commit hashes.
	Good []string
	Bad  []string
	// Remaining counts commits that could still be the first
	// bad one (reachable from the bad mark, not from any good
	// mark, excluding the bad mark itself; skipped commits are
	// excluded — they are not left to test). Steps is
	// ceil(log2(Remaining)), the rough marks still needed.
	Remaining int
	Steps     int
}

// bisectActive reports whether a session is in progress, from
// git's own state files.
func (r *Repo) bisectActive(ctx context.Context) (bool, error) {
	dir, err := r.gitDir(ctx)
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Join(dir, "BISECT_LOG")); err == nil {
		return true, nil
	}
	out, err := r.runner.Run(ctx, r.Root, "for-each-ref", "--format=%(refname)", "refs/bisect")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}

var firstBadPattern = regexp.MustCompile(`(?m)^([0-9a-f]{40,64}) is the first bad commit`)

// BisectStatus reads the current session. No session is a zero
// state, not an error. When skipped commits leave several
// candidates, git cannot name one first bad commit and Done
// stays false until the user tests or resets.
func (r *Repo) BisectStatus(ctx context.Context) (BisectState, error) {
	var state BisectState
	active, err := r.bisectActive(ctx)
	if err != nil {
		return state, err
	}
	if !active {
		return state, nil
	}
	state.Active = true

	out, err := r.runner.Run(ctx, r.Root, "for-each-ref",
		"--format=%(refname) %(objectname)", "refs/bisect")
	if err != nil {
		return state, err
	}
	var skipped []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		ref, hash, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		switch {
		case ref == "refs/bisect/bad":
			state.Bad = append(state.Bad, hash)
		case strings.HasPrefix(ref, "refs/bisect/good-"):
			state.Good = append(state.Good, hash)
		case strings.HasPrefix(ref, "refs/bisect/skip-"):
			skipped = append(skipped, hash)
		}
	}

	if headOut, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		state.Current = strings.TrimSpace(string(headOut))
		if subjOut, err := r.runner.Run(ctx, r.Root, "log", "-1", "--format=%s", "HEAD"); err == nil {
			state.Subject = strings.TrimSpace(string(subjOut))
		}
	}

	if len(state.Bad) > 0 {
		count := func(exclude []string) (int, error) {
			args := []string{"rev-list", "--count", state.Bad[0]}
			if len(exclude) > 0 {
				args = append(args, "--not")
				args = append(args, exclude...)
			}
			out, err := r.runner.Run(ctx, r.Root, args...)
			if err != nil {
				return 0, err
			}
			return strconv.Atoi(strings.TrimSpace(string(out)))
		}
		total, err := count(state.Good)
		if err != nil {
			return state, err
		}
		if total <= 1 {
			// Only the bad commit itself remains in range: it
			// is the first bad one.
			state.Done = true
			state.FirstBad = state.Bad[0]
			state.Remaining = 0
			return state, nil
		}
		testable, err := count(append(append([]string{}, state.Good...), skipped...))
		if err != nil {
			return state, err
		}
		state.Remaining = testable - 1 // exclude the bad mark itself
		if state.Remaining < 0 {
			state.Remaining = 0
		}
		if state.Remaining > 1 {
			state.Steps = bits.Len(uint(state.Remaining - 1))
		}
	}
	return state, nil
}

// resolveCommit validates a revision operand and resolves it to
// a commit hash, naming the operand when it does not resolve.
func (r *Repo) resolveCommit(ctx context.Context, role, rev string) (string, error) {
	if err := validRevOperand(rev); err != nil {
		return "", fmt.Errorf("bisect: %s: %w", role, err)
	}
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("bisect: %s revision %q does not resolve to a commit", role, rev)
	}
	return strings.TrimSpace(string(out)), nil
}

// BisectStart begins a session between a bad commit ("" means
// HEAD) and a known-good commit (required), checking out the
// first test commit. It refuses — before touching anything —
// when a session is already active, a merge/rebase/etc. is in
// progress, or tracked files are dirty (bisect checkouts would
// carry or clobber them; the refusal names the files). Untracked
// files are left alone; if a checkout would overwrite one, git
// refuses verbatim.
func (r *Repo) BisectStart(ctx context.Context, bad, good string) (BisectState, error) {
	var state BisectState
	if strings.TrimSpace(good) == "" {
		return state, errors.New("bisect: a known-good revision is required")
	}
	if strings.TrimSpace(bad) == "" {
		bad = "HEAD"
	}
	badHash, err := r.resolveCommit(ctx, "bad", bad)
	if err != nil {
		return state, err
	}
	goodHash, err := r.resolveCommit(ctx, "good", good)
	if err != nil {
		return state, err
	}
	if badHash == goodHash {
		return state, fmt.Errorf("bisect: bad and good are the same commit (%s)", badHash)
	}
	active, err := r.bisectActive(ctx)
	if err != nil {
		return state, err
	}
	if active {
		return state, errors.New("bisect: a session is already in progress — Reset it before starting another")
	}
	if err := r.guardNoOperation(ctx, "bisect"); err != nil {
		return state, err
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return state, err
	}
	var dirty []string
	for _, change := range changes {
		if !change.Untracked() {
			dirty = append(dirty, change.Path)
		}
	}
	if len(dirty) > 0 {
		shown := dirty
		if len(shown) > 10 {
			shown = shown[:10]
		}
		return state, fmt.Errorf("bisect: tracked files have uncommitted changes (%s%s) — commit or stash them first",
			strings.Join(shown, ", "), map[bool]string{true: ", …", false: ""}[len(dirty) > 10])
	}
	return r.bisectRun(ctx, "start", badHash, goodHash)
}

// BisectMark marks the current checkout "good", "bad" or "skip"
// and checks out the next test commit. When git identifies the
// first bad commit the returned state has Done and FirstBad set;
// HEAD stays where the last test left it until BisectReset.
func (r *Repo) BisectMark(ctx context.Context, mark string) (BisectState, error) {
	if mark != "good" && mark != "bad" && mark != "skip" {
		return BisectState{}, fmt.Errorf("bisect: mark %q is not good, bad or skip", mark)
	}
	active, err := r.bisectActive(ctx)
	if err != nil {
		return BisectState{}, err
	}
	if !active {
		return BisectState{}, errors.New("bisect: no session in progress — Start one first")
	}
	return r.bisectRun(ctx, mark)
}

// bisectRun runs one bisect verb, refreshes the Repo snapshot
// (HEAD moved), and returns the new state — with Done/FirstBad
// taken from git's own announcement when it makes one.
func (r *Repo) bisectRun(ctx context.Context, args ...string) (BisectState, error) {
	full := append([]string{"bisect"}, args...)
	capture, err := runGitCapture(ctx, r.Root, "", full...)
	r.refreshHead(ctx)
	if err != nil {
		return BisectState{}, err
	}
	state, statusErr := r.BisectStatus(ctx)
	if capture.exitCode != 0 {
		return state, capture.verbatimError(full)
	}
	if statusErr != nil {
		return state, statusErr
	}
	if match := firstBadPattern.FindStringSubmatch(capture.stdout); match != nil {
		state.Done = true
		state.FirstBad = match[1]
		state.Remaining = 0
		state.Steps = 0
	}
	return state, nil
}

// BisectReset ends the session and returns HEAD to the branch or
// commit it was on when the session started (git bisect reset).
// No session is an error, not a silent no-op.
func (r *Repo) BisectReset(ctx context.Context) error {
	active, err := r.bisectActive(ctx)
	if err != nil {
		return err
	}
	if !active {
		return errors.New("bisect: no session in progress")
	}
	_, err = r.runner.Run(ctx, r.Root, "bisect", "reset")
	r.refreshHead(ctx)
	return err
}
