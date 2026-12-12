// Package git is Headlane's Git engine: pure Go driving the system git
// CLI (plumbing commands, -z parsing). No go-git: hooks, credentials,
// LFS, worktrees, merge and rebase compatibility only hold with real git,
// and Headlane's job is to match the operations a Git client user already
// knows, not to reinvent them.
package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Runner executes one git command in dir and returns its stdout.
// It is an interface so parsers can be tested without a real repository.
type Runner interface {
	Run(ctx context.Context, dir string, args ...string) ([]byte, error)
}

// ExecRunner runs the system git binary.
type ExecRunner struct {
	// Binary is the git executable; empty means "git" from PATH.
	Binary string
}

func (r ExecRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return r.RunEnv(ctx, dir, nil, args...)
}

// RunEnv is Run with extra environment variables (KEY=value) layered
// over the process environment — interactive rebase pins its editors
// this way, so a GIT_EDITOR inherited from the launch environment
// cannot open an editor nobody can see.
func (r ExecRunner) RunEnv(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	bin := r.Binary
	if bin == "" {
		bin = "git"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	// A GUI has no terminal to prompt on: credential helpers still
	// run, but git must fail with its error instead of hanging on a
	// prompt nobody can see. Stdin stays /dev/null for the same
	// reason (hooks and editors get EOF, not a freeze).
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Git splits its story across both streams — a rejected
		// push explains itself on stderr, a pull conflict and a
		// failing hook on stdout — so the error carries both,
		// verbatim, rather than whichever half happened to land
		// on stderr.
		msg := strings.TrimSpace(stderr.String())
		if out := strings.TrimSpace(stdout.String()); out != "" && out != msg {
			if msg != "" {
				msg += "\n"
			}
			msg += out
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

// Repo is an opened Git working tree.
type Repo struct {
	// Root is the working tree top-level directory.
	Root string
	// Branch is the current branch name, or "" on a detached HEAD.
	Branch string
	// Head is the full hash of HEAD, or "" in a repository with no commits.
	Head string

	runner Runner
}

// Open resolves dir to its repository root and current branch/HEAD.
// It only reads; it never modifies the repository.
func Open(ctx context.Context, dir string) (*Repo, error) {
	return open(ctx, ExecRunner{}, dir)
}

func open(ctx context.Context, runner Runner, dir string) (*Repo, error) {
	out, err := runner.Run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	repo := &Repo{Root: strings.TrimSpace(string(out)), runner: runner}

	if out, err := runner.Run(ctx, repo.Root, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		repo.Branch = strings.TrimSpace(string(out))
	}
	if out, err := runner.Run(ctx, repo.Root, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		repo.Head = strings.TrimSpace(string(out))
	}
	return repo, nil
}

// Commit is one row of the Log.
type Commit struct {
	Hash    string
	Short   string
	Subject string
	// Body is the commit message body, "" when there is none.
	Body   string
	Author string
	Date   time.Time
	// Parents are full hashes, first parent first; empty for a root commit.
	Parents []string
	// Refs is git's decoration ("HEAD -> main, tag: v1"), "" when undecorated.
	Refs string
	// StashRef is the stash selector ("stash@{0}") when this row
	// is a stash entry shown in the Log, "" for a normal commit.
	// A stash row's Parents hold only its base commit (see Log).
	StashRef string
}

// logFormat uses NUL between fields and RS between records so subjects
// and bodies containing any printable separator still parse. Body goes
// last because it is the only multi-line field.
const logFormat = "--format=%H%x00%h%x00%s%x00%an%x00%aI%x00%P%x00%D%x00%b%x1e"

// Log returns up to limit commits reachable from every branch,
// remote branch and tag, plus HEAD itself for a detached checkout,
// newest first. That is the Log IntelliJ/Rebased shows — other
// branches' tips are in the list with their labels, which is also
// what makes the Graph column's lanes mean anything: a side branch
// that has not merged yet still gets its lane. --topo-order keeps
// every child above its parents even when commit dates skew, the
// invariant lane assignment relies on. A limit <= 0 means no
// limit. An empty repository returns no commits.
//
// Stash entries appear as rows too, as in IntelliJ's Log: each
// stash commit (StashRef set, Subject the stash message) sits
// immediately above its base commit — several stashes on one base
// newest first — or at the end when the base is outside the
// listed history (cut off by limit, or no longer on any branch).
// Stash rows are added on top of limit, which bounds the branch
// history proper. A stash row's Parents hold only the base
// commit: the index commit (2nd parent) and untracked-files
// commit (3rd) never enter the graph, so CommitFiles on a stash
// row diffs tracked changes against the base and does not list
// stashed untracked files (StashFiles does, from the Stash).
func (r *Repo) Log(ctx context.Context, limit int) ([]Commit, error) {
	if r.Head == "" {
		return nil, nil
	}
	args := []string{"log", "--topo-order",
		"--branches", "--remotes", "--tags", "HEAD", logFormat}
	if limit > 0 {
		args = append(args, "-"+strconv.Itoa(limit))
	}
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, err
	}
	commits, err := ParseLog(out)
	if err != nil {
		return nil, err
	}
	stashes, err := r.Stashes(ctx)
	if err != nil {
		return nil, err
	}
	if len(stashes) == 0 {
		return commits, nil
	}
	return r.insertStashes(ctx, commits, stashes)
}

// insertStashes splices one row per stash entry into commits,
// above each stash's base commit where present. A stash commit
// already in the history (a branch or tag points at it) is not
// duplicated: its existing row gains the StashRef and loses its
// extra parents, so the graph never sees the index commit.
func (r *Repo) insertStashes(ctx context.Context, commits []Commit, stashes []Stash) ([]Commit, error) {
	// Full commit details for the stash commits themselves;
	// --no-walk keeps their parents (index/untracked commits and
	// the base's history) out of the result.
	hashes := make([]string, 0, len(stashes))
	for _, s := range stashes {
		hashes = append(hashes, s.Hash)
	}
	args := append([]string{"log", "--no-walk", logFormat}, hashes...)
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, err
	}
	details, err := ParseLog(out)
	if err != nil {
		return nil, err
	}
	byHash := make(map[string]Commit, len(details))
	for _, c := range details {
		byHash[c.Hash] = c
	}

	present := make(map[string]bool, len(commits))
	for _, c := range commits {
		present[c.Hash] = true
	}

	// Stash rows grouped by base commit, newest stash first
	// (Stashes' order), so stash@{0} lands above stash@{1}.
	byBase := make(map[string][]Commit)
	var rows []Commit // every inserted row, newest first
	for _, s := range stashes {
		row, ok := byHash[s.Hash]
		if !ok {
			continue // stash vanished between the two reads
		}
		row.StashRef = s.Ref
		if s.Message != "" {
			row.Subject = s.Message
		}
		// The decoration would repeat the stash ref
		// ("refs/stash"); StashRef carries it instead.
		row.Refs = ""
		if len(row.Parents) > 1 {
			row.Parents = row.Parents[:1]
		}
		if present[s.Hash] {
			// Already listed via a branch/tag: mark that row
			// rather than showing the stash twice.
			for i := range commits {
				if commits[i].Hash == s.Hash {
					commits[i].StashRef = s.Ref
					commits[i].Subject = row.Subject
					if len(commits[i].Parents) > 1 {
						commits[i].Parents = commits[i].Parents[:1]
					}
				}
			}
			continue
		}
		rows = append(rows, row)
		base := ""
		if len(row.Parents) > 0 {
			base = row.Parents[0]
		}
		byBase[base] = append(byBase[base], row)
	}

	// Emit each commit preceded by the stashes based on it,
	// recursively: a stash taken on a detached stash commit sits
	// above that stash row, which sits above its own base. The
	// emitted set is also the cycle guard.
	emitted := make(map[string]bool, len(rows))
	result := make([]Commit, 0, len(commits)+len(rows))
	var emit func(c Commit)
	emit = func(c Commit) {
		for _, child := range byBase[c.Hash] {
			if !emitted[child.Hash] {
				emitted[child.Hash] = true
				emit(child)
			}
		}
		result = append(result, c)
	}
	for _, c := range commits {
		emit(c)
	}
	// Bases outside the listed history: append at the end,
	// newest stash first.
	for _, row := range rows {
		if !emitted[row.Hash] {
			emitted[row.Hash] = true
			emit(row)
		}
	}
	return result, nil
}

// ParseLog parses output produced with logFormat.
func ParseLog(out []byte) ([]Commit, error) {
	var commits []Commit
	for _, record := range strings.Split(string(out), "\x1e") {
		record = strings.Trim(record, "\n")
		if record == "" {
			continue
		}
		fields := strings.Split(record, "\x00")
		if len(fields) != 8 {
			return nil, fmt.Errorf("git log: malformed record %q", record)
		}
		date, err := time.Parse(time.RFC3339, fields[4])
		if err != nil {
			return nil, fmt.Errorf("git log: bad date %q: %w", fields[4], err)
		}
		var parents []string
		if fields[5] != "" {
			parents = strings.Split(fields[5], " ")
		}
		commits = append(commits, Commit{
			Hash: fields[0], Short: fields[1], Subject: fields[2],
			Body:   strings.TrimRight(fields[7], "\n"),
			Author: fields[3], Date: date, Parents: parents, Refs: fields[6],
		})
	}
	return commits, nil
}

// Change is one entry of `git status --porcelain=v1 -z`.
type Change struct {
	// Index is the staged status code ('M', 'A', 'D', 'R', 'C', 'U', ' ', '?').
	Index byte
	// Worktree is the unstaged status code.
	Worktree byte
	Path     string
	// OrigPath is set for renames/copies: where Path came from.
	OrigPath string
}

// Untracked reports whether the file is not tracked by Git.
func (c Change) Untracked() bool { return c.Index == '?' && c.Worktree == '?' }

// Staged reports whether the change has a staged (index) part.
func (c Change) Staged() bool {
	return c.Index != ' ' && c.Index != '?' && c.Index != 0
}

// Code is the one-letter badge for the change: the worktree code when
// there is one, else the index code ('?' for untracked).
func (c Change) Code() byte {
	if c.Worktree != ' ' && c.Worktree != 0 {
		return c.Worktree
	}
	return c.Index
}

// Status returns the working tree changes, in git's own order.
func (r *Repo) Status(ctx context.Context) ([]Change, error) {
	out, err := r.runner.Run(ctx, r.Root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	return ParseStatus(out)
}

// ParseStatus parses `git status --porcelain=v1 -z` output. With -z,
// rename/copy entries carry the original path as the following
// NUL-separated field, in reverse of the non-z "orig -> new" order.
func ParseStatus(out []byte) ([]Change, error) {
	fields := strings.Split(string(out), "\x00")
	var changes []Change
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if entry == "" {
			continue
		}
		if len(entry) < 4 || entry[2] != ' ' {
			return nil, fmt.Errorf("git status: malformed entry %q", entry)
		}
		change := Change{Index: entry[0], Worktree: entry[1], Path: entry[3:]}
		if change.Index == 'R' || change.Index == 'C' || change.Worktree == 'R' || change.Worktree == 'C' {
			i++
			if i >= len(fields) {
				return nil, fmt.Errorf("git status: rename without original path for %q", change.Path)
			}
			change.OrigPath = fields[i]
		}
		changes = append(changes, change)
	}
	return changes, nil
}

// Branch is one local branch.
type Branch struct {
	Name    string
	Head    string // full hash the branch points at
	Current bool
	// Upstream is the tracked remote branch's short name
	// ("origin/main"), "" when the branch tracks nothing.
	Upstream     string
	Ahead        int  // commits not on the upstream, as of last fetch
	Behind       int  // commits on the upstream not here
	UpstreamGone bool // upstream configured but its ref is gone
}

// Branches returns local branches in git's default order, with
// upstream tracking. AllBranches also reads remote branches and
// recent checkouts for the Branches popup.
func (r *Repo) Branches(ctx context.Context) ([]Branch, error) {
	list, err := r.AllBranches(ctx)
	return list.Local, err
}
