package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Commit options, IntelliJ's gear menu in the Commit tool window:
// amend, author override, sign-off, signing, and the advanced
// skip-hooks switch. The defaults are git's own configuration —
// Headlane never silently signs, skips hooks, or rewrites authors;
// every deviation is a visible option the user set.

// Signing is the commit-signing choice: follow git config, force
// signing on, or force it off for this commit.
type Signing string

const (
	SigningDefault Signing = ""    // commit.gpgsign decides
	SigningOn      Signing = "on"  // -S
	SigningOff     Signing = "off" // --no-gpg-sign
)

// CommitOptions carries one commit's options. The zero value is
// a plain commit exactly as git is configured.
type CommitOptions struct {
	// Amend folds the checked (staged, in-scope) changes into
	// HEAD and replaces its message. With nothing checked it is
	// a message-only amend. Requires a HEAD commit.
	Amend bool
	// AuthorName/AuthorEmail override the author (both or
	// neither). The committer stays the configured identity,
	// which is also who sign-off names.
	AuthorName  string
	AuthorEmail string
	// SignOff adds a Signed-off-by trailer (-s).
	SignOff bool
	// Signing overrides commit.gpgsign when not SigningDefault.
	Signing Signing
	// SigningKey selects the key to sign with (-S<key>): a GPG
	// key id/fingerprint, or for gpg.format=ssh a public-key
	// path. "" means user.signingkey from git config decides.
	// A selected key implies signing unless Signing is
	// SigningOff, which wins and ignores the key.
	SigningKey string
	// NoVerify skips commit hooks (--no-verify). IntelliJ keeps
	// this in advanced options behind a warning; the UI does
	// the same and never persists it.
	NoVerify bool
	// Cleanup is git commit --cleanup mode ("default", "strip",
	// "whitespace", "verbatim"); "" leaves git's default.
	Cleanup string
}

// Validate checks the options that can be wrong before git runs,
// so the UI can disable Commit with the reason instead of
// surfacing a git error after the click.
func (o CommitOptions) Validate() error {
	name := strings.TrimSpace(o.AuthorName)
	email := strings.TrimSpace(o.AuthorEmail)
	if (name == "") != (email == "") {
		return fmt.Errorf("author override needs both a name and an email")
	}
	if strings.ContainsAny(name, "<>\n\r") {
		return fmt.Errorf("author name cannot contain <, > or newlines")
	}
	if email != "" && (strings.ContainsAny(email, "<> \t\n\r") ||
		!strings.Contains(email, "@")) {
		return fmt.Errorf("author email %q does not look like an email address", email)
	}
	switch o.Signing {
	case SigningDefault, SigningOn, SigningOff:
	default:
		return fmt.Errorf("unknown signing choice %q", o.Signing)
	}
	if err := validSigningKey(o.SigningKey); err != nil {
		return err
	}
	return nil
}

// args is the git commit argument list for message + options.
// The message goes through -m as one argument, never a shell.
func (o CommitOptions) args(message string) []string {
	args := []string{"commit"}
	if o.Amend {
		args = append(args, "--amend")
	}
	if o.NoVerify {
		args = append(args, "--no-verify")
	}
	if o.SignOff {
		args = append(args, "-s")
	}
	switch strings.TrimSpace(o.Cleanup) {
	case "default", "strip", "whitespace", "verbatim":
		args = append(args, "--cleanup="+strings.TrimSpace(o.Cleanup))
	}
	switch {
	case o.Signing == SigningOff:
		args = append(args, "--no-gpg-sign")
	case strings.TrimSpace(o.SigningKey) != "":
		// Choosing a key is choosing to sign with it, even
		// when commit.gpgsign is off.
		args = append(args, "-S"+strings.TrimSpace(o.SigningKey))
	case o.Signing == SigningOn:
		args = append(args, "-S")
	}
	if name := strings.TrimSpace(o.AuthorName); name != "" {
		args = append(args, "--author",
			name+" <"+strings.TrimSpace(o.AuthorEmail)+">")
	}
	return append(args, "-m", message)
}

// SigningConfig reports how git is configured to sign commits:
// whether commit.gpgsign is on, the format (gpg, ssh, x509;
// "openpgp" when unset, git's default), and the signing key
// (user.signingkey, "" when unset). The options dialog shows
// this so its Sign checkbox starts from the truth.
func (r *Repo) SigningConfig(ctx context.Context) (enabled bool, format, key string, err error) {
	out, err := r.runner.Run(ctx, r.Root, "config", "--list", "-z")
	if err != nil {
		return false, "", "", err
	}
	format = "openpgp"
	for _, entry := range strings.Split(string(out), "\x00") {
		k, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			continue
		}
		switch k {
		case "commit.gpgsign":
			enabled = value == "true" || value == "yes" || value == "on" || value == "1"
		case "gpg.format":
			format = value
		case "user.signingkey":
			key = value
		}
	}
	return enabled, format, key, nil
}

// HeadPushed reports whether HEAD is reachable from any
// remote-tracking branch — the amend warning's trigger: amending
// a pushed commit rewrites published history and the next push
// needs force. As of the last fetch, like every remote fact here.
func (r *Repo) HeadPushed(ctx context.Context) (bool, error) {
	r.refreshHead(ctx)
	if r.Head == "" {
		return false, nil
	}
	out, err := r.runner.Run(ctx, r.Root,
		"branch", "-r", "--contains", "HEAD", "--format=%(refname)")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// HeadMessage is HEAD's full commit message, for prefilling the
// panel when Amend is checked (IntelliJ fills the message area
// with the commit being amended). "" when there is no HEAD.
func (r *Repo) HeadMessage(ctx context.Context) (string, error) {
	r.refreshHead(ctx)
	if r.Head == "" {
		return "", nil
	}
	out, err := r.runner.Run(ctx, r.Root, "log", "-1", "--format=%B", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// RecentCommitMessages is the commit-message history IntelliJ's
// history button offers: full messages of recent commits, newest
// first, duplicates removed. Merge commits are included as git
// wrote them; the caller decides what to insert.
func (r *Repo) RecentCommitMessages(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 20
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return nil, nil
	}
	out, err := r.runner.Run(ctx, r.Root,
		"log", "--format=%B%x1e", "-n", fmt.Sprint(limit*2), "HEAD")
	if err != nil {
		return nil, err
	}
	var messages []string
	seen := map[string]bool{}
	for _, record := range strings.Split(string(out), "\x1e") {
		msg := strings.Trim(record, "\n")
		if msg == "" || seen[msg] {
			continue
		}
		seen[msg] = true
		messages = append(messages, msg)
		if len(messages) == limit {
			break
		}
	}
	return messages, nil
}

// CommitTemplate reads commit.template when configured — the
// message skeleton git itself would prefill. "" (no error) when
// unset or the file is unreadable: a template is a convenience,
// never a reason Commit cannot open.
func (r *Repo) CommitTemplate(ctx context.Context) string {
	out, err := r.runner.Run(ctx, r.Root, "config", "--get", "commit.template")
	if err != nil {
		return ""
	}
	path := strings.TrimSpace(string(out))
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.Root, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	// Template comment lines (git's own cleanup strips them)
	// would be committed verbatim through -m, so strip them
	// here the way git's editor cleanup would.
	var kept []string
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "#") {
			kept = append(kept, line)
		}
	}
	return strings.Trim(strings.Join(kept, "\n"), "\n")
}
