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
	// gpgRunner lists secret keys for SigningKeys; nil means the
	// configured gpg program. Injectable so key listing is
	// testable without a real keyring.
	gpgRunner func(ctx context.Context, program string, args ...string) ([]byte, error)
	// sshDir overrides ~/.ssh for SSH signing-key listing (tests).
	sshDir string
}

// Open resolves dir to its repository root and current branch/HEAD.
// It only reads; it never modifies the repository.
func Open(ctx context.Context, dir string) (*Repo, error) {
	return open(ctx, ExecRunner{}, dir)
}

// OpenWithBinary is Open with a specific git executable (Settings
// GitPath); "" means git from PATH.
func OpenWithBinary(ctx context.Context, dir, binary string) (*Repo, error) {
	return open(ctx, ExecRunner{Binary: binary}, dir)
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
	// AuthorEmail is the author's email (%ae), for the
	// presentation layer's author display.
	AuthorEmail string
	Date        time.Time
	// Parents are full hashes, first parent first; empty for a root commit.
	Parents []string
	// Refs is git's decoration ("HEAD -> main, tag: v1"), "" when undecorated.
	Refs string
	// Signature is git's %G? code: G good, B bad, U good but
	// untrusted key, X good but expired, Y good but made by an
	// expired key, R good but made by a revoked key, E cannot
	// be checked (e.g. key missing), N no signature. It is
	// git's verification verdict at load time, not Headlane's.
	Signature string
	// Signer is %GS, the signer's name as git reports it, ""
	// when unsigned or uncheckable.
	Signer string
	// StashRef is the stash selector ("stash@{0}") when this row
	// is a stash entry shown in the Log, "" for a normal commit.
	// A stash row's Parents hold only its base commit (see Log).
	StashRef string
}

// logFormat uses NUL between fields and RS between records so subjects
// and bodies containing any printable separator still parse. Body goes
// last because it is the only multi-line field.
const logFormat = "--format=%H%x00%h%x00%s%x00%an%x00%ae%x00%aI%x00%P%x00%D%x00%G?%x00%GS%x00%b%x1e"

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
	if limit <= 0 {
		limit = logAllLimit
	}
	page, err := r.LogPage(ctx, 0, limit)
	if err != nil {
		return nil, err
	}
	rows, err := r.StashRows(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return page.Commits, nil
	}
	return SpliceStashes(page.Commits, rows), nil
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
		if len(fields) != 11 {
			return nil, fmt.Errorf("git log: malformed record %q", record)
		}
		date, err := time.Parse(time.RFC3339, fields[5])
		if err != nil {
			return nil, fmt.Errorf("git log: bad date %q: %w", fields[5], err)
		}
		var parents []string
		if fields[6] != "" {
			parents = strings.Split(fields[6], " ")
		}
		commits = append(commits, Commit{
			Hash: fields[0], Short: fields[1], Subject: fields[2],
			Signature: fields[8], Signer: fields[9],
			Body:        strings.TrimRight(fields[10], "\n"),
			Author:      fields[3],
			AuthorEmail: fields[4],
			Date:        date, Parents: parents, Refs: fields[7],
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
//
// Monorepo probe (batch 6, 100k tracked files / 5k dirs, Linux
// VM, interleaved rounds): this invocation is already the fast
// shape. --untracked-files=normal is quicker but collapses
// untracked directories into one entry, breaking the Unversioned
// list, which needs every untracked file; --untracked-files=no
// saves only ~5-10%, so the tracked lstat walk dominates and the
// untracked scan is not the bottleneck. Porcelain v2 and
// -c core.untrackedCache=true measured within noise of v1 (the
// cache's first run pays ~1.5x to populate the UNTR index
// extension, and forcing it per-invocation would override a
// user's explicit core.untrackedCache=false and write that
// extension behind their back — the same opt-in line
// WriteCommitGraph holds; a user who enabled it in config gets
// it here already). Splitting tracked/untracked into parallel
// processes (status --untracked-files=no + ls-files --others)
// caps out at that same ~5-10% while risking semantic drift
// (nested repos, submodule untracked content, index-lock
// contention), and -c core.fsmonitor=true was slower on the VM.
// So: no flag tricks; StatusCached is the dedupe layer, and the
// remaining cost is git walking the tree.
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
