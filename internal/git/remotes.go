package git

import (
	"context"
	"fmt"
	"strings"
)

// Remote management beyond Push/Update/Fetch (sync.go), in
// IntelliJ/Rebased shape: delete a branch on a remote (the
// Branches popup's Delete on a remote branch, caller-confirmed),
// define a new remote (Settings' Define remote…), fetch one
// remote, and read the configured identity for display. As
// everywhere in the engine, names typed by the user are checked
// before git runs so they can never be read as flags, and every
// refusal after that is git's own error, verbatim.

// DeleteRemoteBranch deletes branch on remote
// (git push <remote> --delete <branch>). The caller confirms
// first: the branch is gone from the remote for everyone, and
// only a local copy or reflog elsewhere can bring it back. Git
// also drops the local remote-tracking ref (origin/branch) on a
// successful delete. A branch that does not exist on the remote,
// a protected branch the server refuses, or an unreachable remote
// all come back as git's error verbatim, nothing deleted.
func (r *Repo) DeleteRemoteBranch(ctx context.Context, remote, branch string) error {
	if err := validRemoteName(remote); err != nil {
		return err
	}
	if err := validTargetBranch(ctx, r, branch); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "push", remote, "--delete", branch)
	return err
}

// AddRemote defines a new remote (git remote add <name> <url>),
// IntelliJ's Define remote…. It does not fetch: FetchRemote (or
// Fetch) brings the remote branches in, as a separate visible
// step. A name already in use is git's refusal verbatim
// ("error: remote origin already exists."), the existing remote
// untouched.
func (r *Repo) AddRemote(ctx context.Context, name, url string) error {
	if err := validNewRemoteName(name); err != nil {
		return err
	}
	url = strings.TrimSpace(url)
	if url == "" || strings.HasPrefix(url, "-") {
		return fmt.Errorf("invalid remote URL %q", url)
	}
	_, err := r.runner.Run(ctx, r.Root, "remote", "add", name, url)
	return err
}

// FetchRemote fetches one remote (git fetch <name>), updating
// only its remote-tracking refs. No --prune, matching Fetch:
// dropping stale remote-tracking refs stays the user's own git
// configuration choice.
func (r *Repo) FetchRemote(ctx context.Context, name string) error {
	if err := validRemoteName(name); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "fetch", name)
	return err
}

// validRemoteName checks a remote name that should already exist:
// non-empty and never flag-shaped. Existence itself is git's to
// report, verbatim, so a stale name in the UI reads as git's own
// "does not appear to be a git repository" rather than a guess.
func validRemoteName(name string) error {
	if name == "" || strings.HasPrefix(name, "-") {
		return fmt.Errorf("invalid remote name %q", name)
	}
	return nil
}

// validNewRemoteName checks a name being defined: on top of
// validRemoteName it must be a single ref component — no
// whitespace, no slash — because the name becomes the middle of
// refs/remotes/<name>/<branch> and of branch.<name> config keys,
// where a slash or space makes every later lookup ambiguous.
// Git remains the authority on duplicates.
func validNewRemoteName(name string) error {
	if err := validRemoteName(name); err != nil {
		return err
	}
	if strings.ContainsAny(name, " \t\n\r/\\") || name == "." || name == ".." {
		return fmt.Errorf("invalid remote name %q", name)
	}
	return nil
}

// Identity returns the configured user.name and user.email
// (local over global over system, git's own precedence), for
// read-only display in Settings. Either value is "" when unset —
// that is a normal state to show, not an error; only a git
// failure (e.g. a corrupt config file) returns an error.
func (r *Repo) Identity(ctx context.Context) (name, email string, err error) {
	// --list -z always succeeds when the config is readable, so
	// "unset" needs no exit-code guessing: entries are
	// "key\nvalue" NUL-terminated (a valueless key has no \n),
	// in precedence order, last value wins.
	out, err := r.runner.Run(ctx, r.Root, "config", "--list", "-z")
	if err != nil {
		return "", "", err
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		key, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			continue
		}
		switch key {
		case "user.name":
			name = value
		case "user.email":
			email = value
		}
	}
	return name, email, nil
}
