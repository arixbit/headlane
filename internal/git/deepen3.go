package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Deepen batch 3 engine surface: sparse checkout, credential
// information, remote edit/rename/remove, merge options, branch
// rename with upstream handling, commit-to-commit compare, clean
// preview/selected-delete, and hosted (GitHub) clone browsing via
// the gh CLI.
//
// The rules are the engine's usual ones: user-typed names are
// validated before git runs so they can never be read as flags or
// escape the repository, destructive operations delete exactly
// what the caller confirmed (the UI owns the confirm dialog), and
// every refusal after validation is git's own error, verbatim.
// Credentials are information only: nothing here reads, stores or
// echoes a token or password. Helper names, SSH public-key file
// names and gh's authenticated-or-not verdict are all that is
// reported.

// ----------------------------------------------------------------
// Shared config reading
// ----------------------------------------------------------------

// configEntry is one `git config --list -z --show-scope` record.
// Scope is git's own word: system, global, local, worktree or
// command (environment). HasValue is false for a valueless key,
// which git treats as boolean true.
type configEntry struct {
	scope    string
	key      string
	value    string
	hasValue bool
}

// configEntries reads the full effective config with scopes, in
// git's precedence order (system first, command last). The -z
// --show-scope wire format is pairs of NUL-terminated fields:
// scope, then "key\nvalue" (or bare "key" when valueless).
func (r *Repo) configEntries(ctx context.Context) ([]configEntry, error) {
	out, err := r.runner.Run(ctx, r.Root, "config", "--list", "-z", "--show-scope")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(string(out), "\x00")
	var entries []configEntry
	for i := 0; i+1 < len(fields); i += 2 {
		scope, record := fields[i], fields[i+1]
		if scope == "" && record == "" {
			continue
		}
		key, value, hasValue := strings.Cut(record, "\n")
		entries = append(entries, configEntry{
			scope: scope, key: key, value: value, hasValue: hasValue,
		})
	}
	return entries, nil
}

// configBool interprets one config value the way git does for a
// boolean key. An unrecognised value is an error naming it: git
// itself would refuse the key when it next needed it, and quietly
// guessing false would hide a broken config.
func configBool(key string, e configEntry) (bool, error) {
	if !e.hasValue {
		return true, nil
	}
	switch strings.ToLower(strings.TrimSpace(e.value)) {
	case "true", "yes", "on", "1":
		return true, nil
	case "false", "no", "off", "0", "":
		return false, nil
	}
	return false, fmt.Errorf("git config %s: bad boolean value %q", key, e.value)
}

// ----------------------------------------------------------------
// Sparse checkout
// ----------------------------------------------------------------

// SparseStatus is the worktree's sparse-checkout picture.
type SparseStatus struct {
	// Enabled is core.sparseCheckout: the worktree materialises
	// only part of the tree.
	Enabled bool
	// Cone is core.sparseCheckoutCone as configured. In cone mode
	// Patterns are directory paths (root files always included);
	// otherwise they are gitignore-style patterns. It is only
	// meaningful while Enabled: git sparse-checkout disable
	// resets it to false.
	Cone bool
	// Patterns is `git sparse-checkout list` output when Enabled,
	// in git's order; nil when disabled. In cone mode an empty
	// list means root files only.
	Patterns []string
}

// SparseStatus reads the sparse configuration and, when enabled,
// the pattern list. It never changes anything.
func (r *Repo) SparseStatus(ctx context.Context) (SparseStatus, error) {
	var status SparseStatus
	entries, err := r.configEntries(ctx)
	if err != nil {
		return status, err
	}
	for _, e := range entries {
		switch e.key {
		case "core.sparsecheckout":
			if status.Enabled, err = configBool(e.key, e); err != nil {
				return status, err
			}
		case "core.sparsecheckoutcone":
			if status.Cone, err = configBool(e.key, e); err != nil {
				return status, err
			}
		}
	}
	if status.Enabled {
		out, err := r.runner.Run(ctx, r.Root, "sparse-checkout", "list")
		if err != nil {
			return status, err
		}
		for _, line := range strings.Split(string(out), "\n") {
			// Not trimmed: a directory name may carry spaces.
			if line != "" {
				status.Patterns = append(status.Patterns, line)
			}
		}
	}
	return status, nil
}

// SparseList returns just the patterns (nil when sparse checkout
// is disabled). SparseStatus distinguishes "disabled" from
// "enabled, root files only"; this is the convenience form.
func (r *Repo) SparseList(ctx context.Context) ([]string, error) {
	status, err := r.SparseStatus(ctx)
	if err != nil {
		return nil, err
	}
	return status.Patterns, nil
}

// SparseInit enables sparse checkout in cone or non-cone mode
// (git sparse-checkout init). The caller confirms first: in cone
// mode the worktree immediately collapses to root files only
// until SparseSet names directories, and in non-cone mode the
// default pattern set likewise hides most of the tree. Nothing is
// lost — the objects stay in the repository and SparseDisable
// restores the full tree — but files vanishing from disk is never
// a silent act. Re-initialising an already-sparse worktree
// converts the mode; git rewrites the pattern file.
func (r *Repo) SparseInit(ctx context.Context, cone bool) error {
	mode := "--no-cone"
	if cone {
		mode = "--cone"
	}
	_, err := r.runner.Run(ctx, r.Root, "sparse-checkout", "init", mode)
	return err
}

// SparseSet replaces the sparse pattern list
// (git sparse-checkout set). Sparse checkout must already be
// enabled. An empty list is refused: root-files-only is spelled
// "." in cone mode, so an empty list is a caller bug, not an
// intent to hide the whole tree. A directory that does not exist
// yet is accepted by git (it materialises when it appears), and
// dirty files that would be hidden are git's refusal, verbatim.
func (r *Repo) SparseSet(ctx context.Context, patterns []string) error {
	return r.sparseSetAdd(ctx, "set", patterns)
}

// SparseAdd adds patterns to the sparse list
// (git sparse-checkout add), with the same validation as
// SparseSet.
func (r *Repo) SparseAdd(ctx context.Context, patterns []string) error {
	return r.sparseSetAdd(ctx, "add", patterns)
}

func (r *Repo) sparseSetAdd(ctx context.Context, verb string, patterns []string) error {
	if len(patterns) == 0 {
		return fmt.Errorf("sparse-checkout %s: no patterns given", verb)
	}
	status, err := r.SparseStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Enabled {
		return errors.New("sparse checkout is not enabled in this worktree — initialise it first")
	}
	cleaned := make([]string, 0, len(patterns))
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if err := validSparsePattern(p, status.Cone); err != nil {
			return err
		}
		cleaned = append(cleaned, p)
	}
	// "--" ends option parsing, so even a validated pattern can
	// never be read as a flag by a future git.
	args := append([]string{"sparse-checkout", verb, "--"}, cleaned...)
	_, err = r.runner.Run(ctx, r.Root, args...)
	return err
}

// SparseDisable turns sparse checkout off and restores the full
// working tree (git sparse-checkout disable). The caller confirms
// first. Disabling a worktree that is not sparse is git's error,
// verbatim.
func (r *Repo) SparseDisable(ctx context.Context) error {
	_, err := r.runner.Run(ctx, r.Root, "sparse-checkout", "disable")
	return err
}

// validSparsePattern checks one pattern before git runs. Common
// rules: non-empty, no leading '-' (flag-shaped), no control
// characters, and no ".." path segment — a pattern must never
// reach outside the repository, even though git's own matching
// could not. Cone patterns are plain directory paths: no leading
// '/' or '!', no wildcards (git refuses both verbatim; refusing
// here names the rule), "." alone means root files only.
// Non-cone patterns are gitignore-style: a leading '!' negates
// and a single leading '/' anchors to the repository root — that
// slash is pattern syntax, not a filesystem-absolute path, and
// is the canonical way to write these patterns.
func validSparsePattern(p string, cone bool) error {
	if p == "" {
		return errors.New("sparse pattern is empty")
	}
	if strings.HasPrefix(p, "-") {
		return fmt.Errorf("invalid sparse pattern %q: cannot start with '-'", p)
	}
	if strings.ContainsFunc(p, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
		return fmt.Errorf("invalid sparse pattern %q: contains control characters", p)
	}
	body := p
	if cone {
		if strings.HasPrefix(body, "/") || strings.HasPrefix(body, "!") {
			return fmt.Errorf("invalid sparse pattern %q: cone mode takes directory paths, not patterns (no leading '/' or '!')", p)
		}
		if strings.ContainsAny(body, "*?[\\") {
			return fmt.Errorf("invalid sparse pattern %q: cone mode takes directory paths, not wildcards", p)
		}
		if body == "." {
			return nil // root files only
		}
	} else {
		body = strings.TrimPrefix(body, "!")
		if strings.HasPrefix(body, "//") {
			return fmt.Errorf("invalid sparse pattern %q: '//' is not a repository-relative pattern", p)
		}
		body = strings.TrimPrefix(body, "/")
		if body == "" {
			return fmt.Errorf("invalid sparse pattern %q", p)
		}
	}
	for _, seg := range strings.Split(body, "/") {
		if seg == ".." {
			return fmt.Errorf("invalid sparse pattern %q: '..' escapes the repository", p)
		}
	}
	return nil
}

// ----------------------------------------------------------------
// Credentials information
// ----------------------------------------------------------------

// CredentialScope selects which config file SetCredentialHelper
// writes: the user's global config or this repository's local
// config. System config is never written.
type CredentialScope string

const (
	CredentialGlobal CredentialScope = "global"
	CredentialLocal  CredentialScope = "local"
)

// CredentialHelperConfig is one configured credential.helper
// entry, as git config reports it. The helper name is
// configuration, not a secret; the credentials it stores are
// never read.
type CredentialHelperConfig struct {
	// Scope is where the entry lives: system, global, local,
	// worktree or command (environment), git's own words.
	Scope string
	// Host is the URL context the helper is scoped to
	// ("https://github.com"), "" when it applies to every host.
	Host string
	// Helper is the configured value verbatim ("osxkeychain",
	// "!gh auth git-credential", …). An empty Helper is git's
	// reset entry: it clears helpers configured before it.
	Helper string
}

// CredentialInfo is what Headlane can honestly show about how
// credentials will be found: configured helpers, SSH public-key
// file names, and whether the gh CLI is present and
// authenticated. No token, password or private key is ever read.
type CredentialInfo struct {
	// Helpers are every credential.helper entry in git's
	// precedence order (system first, environment last), per-host
	// entries included.
	Helpers []CredentialHelperConfig
	// SSHKeys are the *.pub file names in ~/.ssh, sorted. Names
	// only: the files are not opened, and private keys are never
	// listed.
	SSHKeys []string
	// SSHNote explains an empty SSHKeys (directory missing or
	// unreadable, or simply no public keys), "" when keys exist.
	SSHNote string
	// GitHubCLI reports whether the gh executable is on PATH.
	GitHubCLI bool
	// GitHubAuthed reports whether `gh auth status` succeeds.
	// Its output — which names accounts and token scopes — is
	// discarded unread beyond the exit verdict.
	GitHubAuthed bool
	// GitHubNote explains a missing or unauthenticated gh, ""
	// when gh is present and authenticated.
	GitHubNote string
}

// CredentialInfo reads the credential picture for this repository
// (local config included in the helper list). An error means git
// config itself could not be read; a missing ~/.ssh or gh is a
// note in the result, not an error — like git-lfs absence, it is
// a state to show, not a failure.
func (r *Repo) CredentialInfo(ctx context.Context) (CredentialInfo, error) {
	var info CredentialInfo
	entries, err := r.configEntries(ctx)
	if err != nil {
		return info, err
	}
	for _, e := range entries {
		host, ok := credentialHelperHost(e.key)
		if !ok {
			continue
		}
		info.Helpers = append(info.Helpers, CredentialHelperConfig{
			Scope: e.scope, Host: host, Helper: e.value,
		})
	}
	info.SSHKeys, info.SSHNote = r.sshPublicKeyNames()
	info.GitHubCLI, info.GitHubAuthed, info.GitHubNote = githubCLIAuth(ctx)
	return info, nil
}

// credentialHelperHost reports whether a config key is
// credential.helper (host "") or credential.<context>.helper
// (host = the context, which may itself contain dots and
// slashes: "https://github.com").
func credentialHelperHost(key string) (string, bool) {
	rest, ok := strings.CutPrefix(key, "credential.")
	if !ok {
		return "", false
	}
	if rest == "helper" {
		return "", true
	}
	host, ok := strings.CutSuffix(rest, ".helper")
	if !ok || host == "" {
		return "", false
	}
	return host, true
}

// sshPublicKeyNames lists ~/.ssh/*.pub by name only. Unlike the
// signing-key listing it does not open the files: a credential
// overview needs to know keys exist, nothing about their
// contents, and private keys are never touched.
func (r *Repo) sshPublicKeyNames() ([]string, string) {
	dir := r.sshDir
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "Cannot find your home directory to list ~/.ssh keys."
		}
		dir = filepath.Join(home, ".ssh")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, "No SSH public keys listed: " + dir + " is unreadable (" +
			err.Error() + ")."
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".pub") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, "No SSH public keys in " + dir +
			" — create one with ssh-keygen to authenticate over SSH."
	}
	return names, ""
}

// knownCredentialHelpers is the closed list SetCredentialHelper
// accepts: the helpers git ships or that are in wide use, plus
// "" to unset. Arbitrary helper strings — above all "!shell
// command" — are refused, so this API can never be used to plant
// a command git will execute on the next fetch.
var knownCredentialHelpers = map[string]bool{
	"":            true, // unset
	"osxkeychain": true,
	"manager":     true, // Git Credential Manager
	"libsecret":   true,
	"cache":       true,
	"store":       true,
}

// SetCredentialHelper sets credential.helper in the global or
// local config, replacing any existing entries in that scope
// (git config --replace-all), or unsets it when helper is ""
// (idempotent: unsetting an unset helper succeeds). Only the
// known helper names are accepted. The returned warning is ""
// or a sentence the UI should show before/after applying: store
// keeps plaintext on disk, cache keeps credentials in memory,
// and a platform-specific helper on the wrong platform will
// fail when git next needs it. Availability of the helper binary
// itself is not verified — git's error at fetch/push time is the
// honest signal. Note scopes layer: unsetting the global helper
// does not remove a local one, and vice versa.
func (r *Repo) SetCredentialHelper(ctx context.Context, scope CredentialScope, helper string) (string, error) {
	if scope != CredentialGlobal && scope != CredentialLocal {
		return "", fmt.Errorf("invalid credential scope %q: want %q or %q",
			scope, CredentialGlobal, CredentialLocal)
	}
	if !knownCredentialHelpers[helper] {
		return "", fmt.Errorf("unknown credential helper %q: want one of osxkeychain, manager, libsecret, cache, store, or \"\" to unset", helper)
	}
	scopeFlag := "--" + string(scope)
	if helper == "" {
		if _, err := r.runner.Run(ctx, r.Root,
			"config", scopeFlag, "--unset-all", "credential.helper"); err != nil {
			// --unset-all exits non-zero when the key is already
			// absent; that is the desired end state, not a
			// failure. Any other failure still shows the key
			// present on re-read, and the original error stands.
			if out, _ := r.runner.Run(ctx, r.Root,
				"config", scopeFlag, "--get-all", "credential.helper"); strings.TrimSpace(string(out)) != "" {
				return "", err
			}
		}
		return "", nil
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"config", scopeFlag, "--replace-all", "credential.helper", helper); err != nil {
		return "", err
	}
	return credentialHelperWarning(helper), nil
}

func credentialHelperWarning(helper string) string {
	var warnings []string
	switch helper {
	case "store":
		warnings = append(warnings,
			"store keeps credentials in plaintext in ~/.git-credentials — "+
				"anyone who can read that file has the passwords or tokens in it.")
	case "cache":
		warnings = append(warnings,
			"cache keeps credentials in memory only (15 minutes by default); "+
				"nothing is written to disk, and git will ask again after they expire.")
	case "osxkeychain":
		if runtime.GOOS != "darwin" {
			warnings = append(warnings,
				"osxkeychain is macOS-only; on this system git will fail to run it.")
		}
	case "libsecret":
		if runtime.GOOS != "linux" {
			warnings = append(warnings,
				"libsecret is Linux-only; on this system git will fail to run it.")
		}
	}
	return strings.Join(warnings, " ")
}

// ----------------------------------------------------------------
// Remote edit / rename / remove
// ----------------------------------------------------------------

// validRemoteURL checks a typed remote URL the way AddRemote
// does: non-empty after trimming, never flag-shaped, no control
// characters. Whether the URL reaches anything is git's to
// report at fetch/push time, verbatim.
func validRemoteURL(url string) (string, error) {
	url = strings.TrimSpace(url)
	if url == "" || strings.HasPrefix(url, "-") ||
		strings.ContainsFunc(url, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
		return "", fmt.Errorf("invalid remote URL %q", url)
	}
	return url, nil
}

// SetRemoteURL changes a remote's fetch URL, or its push URL
// when push is set (git remote set-url [--push]). Setting a push
// URL where none was configured adds one; the fetch URL is then
// no longer used for pushing. A remote with several push URLs
// is git's refusal verbatim (set-url cannot pick one to
// replace), as is a remote that does not exist.
func (r *Repo) SetRemoteURL(ctx context.Context, name, url string, push bool) error {
	if err := validRemoteName(name); err != nil {
		return err
	}
	url, err := validRemoteURL(url)
	if err != nil {
		return err
	}
	args := []string{"remote", "set-url"}
	if push {
		args = append(args, "--push")
	}
	args = append(args, name, url)
	_, err = r.runner.Run(ctx, r.Root, args...)
	return err
}

// RenameRemote renames a remote (git remote rename): the config
// section, the remote-tracking refs (origin/main becomes
// fork/main) and every branch's upstream remote follow. The new
// name must satisfy the same single-component rule as a newly
// defined remote. A missing old name or a taken new name is
// git's refusal, verbatim, nothing renamed.
func (r *Repo) RenameRemote(ctx context.Context, oldName, newName string) error {
	if err := validRemoteName(oldName); err != nil {
		return err
	}
	if err := validNewRemoteName(newName); err != nil {
		return err
	}
	if oldName == newName {
		return fmt.Errorf("remote %q already has that name", oldName)
	}
	_, err := r.runner.Run(ctx, r.Root, "remote", "rename", oldName, newName)
	return err
}

// RemoveRemote deletes a remote (git remote remove): its config,
// its remote-tracking branches, and the upstream configuration
// of local branches that tracked it. Local branches themselves
// and their commits are untouched. The caller confirms first —
// re-adding the remote and fetching restores the tracking refs,
// but the upstream links must be set again by hand. A remote
// that does not exist is git's refusal, verbatim.
func (r *Repo) RemoveRemote(ctx context.Context, name string) error {
	if err := validRemoteName(name); err != nil {
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "remote", "remove", name)
	return err
}

// ----------------------------------------------------------------
// Merge options and branch rename with upstream
// ----------------------------------------------------------------

// MergeOptions are the Merge dialog's choices beyond the plain
// MergeBranch.
type MergeOptions struct {
	// NoFF always creates a merge commit, even when the merge
	// could fast-forward.
	NoFF bool
	// Squash stages the merged result without committing, so the
	// caller commits it as one ordinary commit. A squash merge
	// records no second parent.
	Squash bool
	// Message is the merge commit message. Setting it implies
	// NoFF: a fast-forward creates no commit to carry the
	// message, and silently dropping the user's words is not an
	// option. It cannot combine with Squash (git ignores -m
	// there); the caller keeps the text for the squash commit.
	Message string
}

// MergeBranchWithOptions merges name into the current branch
// with the dialog's options. A conflict returns git's error and
// leaves the merge in progress, abortable via AbortOperation —
// except a squash conflict, which git leaves as plain index
// conflicts with no merge state (no MERGE_HEAD), so
// OperationState does not report it; the conflicts themselves
// are visible in Status either way. "Already up to date" is
// success with no commit, as in MergeBranch.
func (r *Repo) MergeBranchWithOptions(ctx context.Context, name string, opts MergeOptions) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "-") ||
		strings.ContainsFunc(name, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return fmt.Errorf("invalid branch name %q", name)
	}
	if opts.Squash && opts.NoFF {
		return errors.New("squash and no-fast-forward cannot be combined: a squash merge creates no merge commit")
	}
	if opts.Squash && strings.TrimSpace(opts.Message) != "" {
		return errors.New("a squash merge creates no commit to carry a message — keep the message for the commit that follows")
	}
	args := []string{"merge", "--no-edit"}
	switch {
	case opts.Squash:
		args = append(args, "--squash")
	case opts.NoFF || strings.TrimSpace(opts.Message) != "":
		args = append(args, "--no-ff")
	}
	if strings.TrimSpace(opts.Message) != "" {
		args = append(args, "-m", opts.Message)
	}
	args = append(args, "--", name)
	_, err := r.runner.Run(ctx, r.Root, args...)
	r.refreshHead(ctx)
	return err
}

// RenameBranchWithUpstream renames a local branch and, when
// unsetUpstream is set, drops its upstream tracking afterwards.
// Renaming never renames the branch on the remote, so the
// upstream otherwise keeps pointing at the old remote branch
// name — unsetting is the honest choice when the rename is
// meant to start fresh. Unsetting a branch that tracks nothing
// is a no-op success. If the rename succeeds but unsetting
// fails, the error says exactly that; the branch keeps its new
// name and its upstream.
func (r *Repo) RenameBranchWithUpstream(ctx context.Context, oldName, newName string, unsetUpstream bool) error {
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if err := validTargetBranch(ctx, r, oldName); err != nil {
		return err
	}
	if err := validTargetBranch(ctx, r, newName); err != nil {
		return err
	}
	if oldName == newName {
		return fmt.Errorf("branch %q already has that name", oldName)
	}
	if err := r.RenameBranch(ctx, oldName, newName); err != nil {
		return err
	}
	if !unsetUpstream {
		return nil
	}
	// git branch --unset-upstream refuses a branch with no
	// upstream; check first so "nothing to unset" is success.
	if _, err := r.runner.Run(ctx, r.Root,
		"config", "--get", "branch."+newName+".remote"); err != nil {
		return nil
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"branch", "--unset-upstream", newName); err != nil {
		return fmt.Errorf("renamed %q to %q, but unsetting its upstream failed: %w",
			oldName, newName, err)
	}
	return nil
}

// ----------------------------------------------------------------
// Compare two commits
// ----------------------------------------------------------------

// ComparedFile is one file that differs between two commits:
// the name-status verdict plus the numstat line counts (the
// FileChange counts, with the status letter FileChange lacks).
type ComparedFile struct {
	// Status is git's one-letter verdict: A added, M modified,
	// D deleted, R renamed, C copied, T type changed.
	Status string
	Path   string
	// OrigPath is set for renames/copies: where Path came from.
	OrigPath string
	Added    int
	Deleted  int
	// Binary files have no line counts; Added/Deleted are 0.
	Binary bool
}

// CompareCommits lists the files that differ between commit a
// (old side) and commit b (new side) — tip against tip, the
// same direction and rename detection as CompareBranch, for any
// two revisions (branch, tag, hash, HEAD~2). Both must resolve
// to commits; an unresolvable revision is an error naming it.
// Identical commits compare empty.
func (r *Repo) CompareCommits(ctx context.Context, a, b string) ([]ComparedFile, error) {
	hashA, err := r.resolveCommitArg(ctx, a)
	if err != nil {
		return nil, err
	}
	hashB, err := r.resolveCommitArg(ctx, b)
	if err != nil {
		return nil, err
	}
	out, err := r.runner.Run(ctx, r.Root,
		"diff", "-M", "--name-status", "-z", hashA, hashB)
	if err != nil {
		return nil, err
	}
	files, err := parseNameStatus(out)
	if err != nil {
		return nil, err
	}
	out, err = r.runner.Run(ctx, r.Root,
		"diff", "-M", "--numstat", "-z", hashA, hashB)
	if err != nil {
		return nil, err
	}
	counts, err := ParseNumstat(out)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]FileChange, len(counts))
	for _, fc := range counts {
		byPath[fc.Path] = fc
	}
	for i := range files {
		if fc, ok := byPath[files[i].Path]; ok {
			files[i].Added, files[i].Deleted, files[i].Binary =
				fc.Added, fc.Deleted, fc.Binary
		}
	}
	return files, nil
}

// resolveCommitArg validates a typed revision (never flag-shaped,
// no whitespace) and resolves it to a full commit hash, so the
// diff that follows runs on hashes, not on text git re-parses.
func (r *Repo) resolveCommitArg(ctx context.Context, rev string) (string, error) {
	rev = strings.TrimSpace(rev)
	if rev == "" || strings.HasPrefix(rev, "-") ||
		strings.ContainsFunc(rev, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return "", fmt.Errorf("invalid revision %q", rev)
	}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("cannot resolve %q to a commit: %v", rev, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// parseNameStatus parses `git diff --name-status -z` output:
// NUL-separated status fields ("M", "R100"), each followed by
// one path, or two (original, new) for renames and copies.
func parseNameStatus(out []byte) ([]ComparedFile, error) {
	fields := strings.Split(string(out), "\x00")
	var files []ComparedFile
	for i := 0; i < len(fields); i++ {
		status := fields[i]
		if status == "" {
			continue
		}
		if len(status) > 1 {
			// Rename/copy scores ("R100"); the letter is the verdict.
			if _, err := strconv.Atoi(status[1:]); err != nil {
				return nil, fmt.Errorf("git diff --name-status: malformed status %q", status)
			}
		}
		letter := status[:1]
		if letter == "R" || letter == "C" {
			if i+2 >= len(fields) {
				return nil, fmt.Errorf("git diff --name-status: rename without paths in %q", status)
			}
			files = append(files, ComparedFile{
				Status: letter, OrigPath: fields[i+1], Path: fields[i+2],
			})
			i += 2
		} else {
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("git diff --name-status: status without path in %q", status)
			}
			files = append(files, ComparedFile{Status: letter, Path: fields[i+1]})
			i++
		}
	}
	return files, nil
}

// ----------------------------------------------------------------
// Clean: preview and delete exactly the confirmed list
// ----------------------------------------------------------------

// CleanEntry is one thing CleanSelected could delete: an
// untracked or ignored file, or a directory git collapses to a
// single entry because everything under it is untracked (or
// ignored). Entries are maximal: a file inside a collapsed
// directory is not listed separately, because deleting the
// directory is the offer — its size and file count include
// everything under it, ignored files included.
type CleanEntry struct {
	// Path is repository-relative, slash-separated, with no
	// trailing slash even for directories.
	Path string
	// Ignored reports an ignored entry (hidden by ignore rules)
	// as opposed to a plain untracked one. A collapsed untracked
	// directory may still contain ignored files inside it.
	Ignored bool
	Dir     bool
	// NestedRepo marks a directory containing its own .git: a
	// nested repository, whose history CleanSelected would
	// delete along with its files. The UI must call this out.
	NestedRepo bool
	// Size is the total bytes on disk (symlinks counted by their
	// own size, never followed). Files is the non-directory
	// entry count; 1 for a plain file.
	Size  int64
	Files int
	// SizeTruncated reports the walk hit its entry cap, so Size
	// and Files are lower bounds, not totals.
	SizeTruncated bool
}

// maxCleanWalkEntries bounds one directory's size walk, so
// previewing a huge ignored tree (node_modules) stays a preview,
// not a full scan. The entry says when the cap bit.
const maxCleanWalkEntries = 200_000

// CleanPreview lists untracked and ignored files and collapsed
// directories with sizes — what a Clean dialog offers. Tracked
// files are never listed, however well an ignore pattern matches
// them, and a directory containing tracked files is never
// collapsed into one entry. Nothing is deleted. Entries that
// vanish or cannot be read mid-scan come back alongside a
// non-nil error naming the problem; the rest of the list is
// still usable.
func (r *Repo) CleanPreview(ctx context.Context) ([]CleanEntry, error) {
	var raw []CleanEntry
	for _, probe := range []struct {
		ignored bool
		args    []string
	}{
		{false, []string{"ls-files", "--others", "--exclude-standard", "--directory", "-z"}},
		{true, []string{"ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z"}},
	} {
		out, err := r.runner.Run(ctx, r.Root, probe.args...)
		if err != nil {
			return nil, err
		}
		for _, entry := range strings.Split(string(out), "\x00") {
			if entry == "" {
				continue
			}
			e := CleanEntry{Path: entry, Ignored: probe.ignored}
			if strings.HasSuffix(entry, "/") {
				e.Dir = true
				e.Path = strings.TrimSuffix(entry, "/")
			}
			if e.Path == "" || e.Path == ".git" || strings.HasPrefix(e.Path, ".git/") {
				continue
			}
			raw = append(raw, e)
		}
	}

	// Maximal entries only: drop anything under a collapsed
	// directory (git lists an ignored file inside an untracked
	// directory separately; the directory entry already covers
	// it, size included), and dedupe exact repeats.
	sort.Slice(raw, func(i, j int) bool { return raw[i].Path < raw[j].Path })
	var entries []CleanEntry
	for _, e := range raw {
		covered := false
		for _, kept := range entries {
			if kept.Path == e.Path ||
				(kept.Dir && strings.HasPrefix(e.Path, kept.Path+"/")) {
				covered = true
				break
			}
		}
		if !covered {
			entries = append(entries, e)
		}
	}

	var errs []error
	sized := entries[:0]
	for _, e := range entries {
		if err := r.sizeCleanEntry(&e); err != nil {
			errs = append(errs, err)
			continue
		}
		sized = append(sized, e)
	}
	return sized, errors.Join(errs...)
}

// sizeCleanEntry fills Size/Files/NestedRepo by walking the
// entry without following symlinks.
func (r *Repo) sizeCleanEntry(e *CleanEntry) error {
	full, err := r.worktreePath(e.Path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(full)
	if err != nil {
		return fmt.Errorf("clean preview %q: %w", e.Path, err)
	}
	if !e.Dir || !info.IsDir() {
		// A file, a symlink (to anything), or a directory git
		// collapsed that has since been replaced: one entry,
		// its own size, link never followed.
		e.Dir = info.IsDir()
		e.Size = info.Size()
		e.Files = 1
		return nil
	}
	if _, err := os.Lstat(filepath.Join(full, ".git")); err == nil {
		e.NestedRepo = true
	}
	seen := 0
	err = filepath.WalkDir(full, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		seen++
		if seen > maxCleanWalkEntries {
			e.SizeTruncated = true
			return filepath.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info() // lstat semantics: a symlink reports itself
		if err != nil {
			return err
		}
		e.Size += fi.Size()
		e.Files++
		return nil
	})
	if err != nil {
		return fmt.Errorf("clean preview %q: %w", e.Path, err)
	}
	return nil
}

// CleanSelected deletes exactly the confirmed paths — and
// nothing else. Every path must appear in a fresh CleanPreview:
// a tracked file, a modified file, a path that has already
// vanished, or anything escaping the repository refuses the
// whole call before anything is deleted, so a stale or buggy
// caller cannot turn Clean into arbitrary deletion. Directory
// paths are given without a trailing slash, as CleanPreview
// reports them (one trailing slash is tolerated). Deletion is
// permanent — untracked and ignored files have no reflog — so
// the caller confirms the exact list first. A symlink is
// removed as a link, never followed; a path whose parent
// component has become a symlink since the preview is refused.
// Partial failure deletes what it can and returns the deleted
// paths (in the caller's order) with an error naming the rest.
func (r *Repo) CleanSelected(ctx context.Context, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("clean: no paths given")
	}
	// Normalise and dedupe, keeping caller order for the report.
	var wanted []string
	seen := make(map[string]bool)
	for _, p := range paths {
		p = strings.TrimSuffix(p, "/")
		if err := validCleanPath(p); err != nil {
			return nil, err
		}
		if !seen[p] {
			seen[p] = true
			wanted = append(wanted, p)
		}
	}

	preview, err := r.CleanPreview(ctx)
	if err != nil && len(preview) == 0 {
		return nil, err
	}
	byPath := make(map[string]CleanEntry, len(preview))
	for _, e := range preview {
		byPath[e.Path] = e
	}
	var offenders []string
	for _, p := range wanted {
		if _, ok := byPath[p]; !ok {
			offenders = append(offenders, p)
		}
	}
	if len(offenders) > 0 {
		return nil, fmt.Errorf(
			"clean: refusing to delete paths that are not untracked or ignored (nothing deleted): %s",
			strings.Join(offenders, ", "))
	}

	// Deepest first, so a directory and something under it (the
	// preview never offers both, but a caller may still ask for
	// both after separate previews) delete cleanly.
	order := append([]string(nil), wanted...)
	sort.Slice(order, func(i, j int) bool {
		di, dj := strings.Count(order[i], "/"), strings.Count(order[j], "/")
		if di != dj {
			return di > dj
		}
		return order[i] < order[j]
	})

	deleted := make(map[string]bool)
	var errs []error
	for _, p := range order {
		if err := r.deleteCleanEntry(byPath[p]); err != nil {
			// Already gone because a selected ancestor went
			// first is the desired end state, not a failure.
			if errors.Is(err, os.ErrNotExist) && underDeleted(p, deleted) {
				deleted[p] = true
				continue
			}
			errs = append(errs, fmt.Errorf("clean %q: %w", p, err))
			continue
		}
		deleted[p] = true
	}
	var done []string
	for _, p := range wanted {
		if deleted[p] {
			done = append(done, p)
		}
	}
	return done, errors.Join(errs...)
}

func underDeleted(p string, deleted map[string]bool) bool {
	for ancestor := range deleted {
		if strings.HasPrefix(p, ancestor+"/") {
			return true
		}
	}
	return false
}

// validCleanPath is the lexical guard; membership in a fresh
// preview is the real one.
func validCleanPath(p string) error {
	if p == "" || path.IsAbs(p) || filepath.IsAbs(p) {
		return fmt.Errorf("invalid clean path %q", p)
	}
	if p == ".git" || strings.HasPrefix(p, ".git/") {
		return fmt.Errorf("invalid clean path %q: .git is never cleanable", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("invalid clean path %q: escapes the repository", p)
		}
	}
	return nil
}

// deleteCleanEntry removes one previewed entry. Ancestor
// components must still be real directories: if one has become
// a symlink since the preview, deleting through it could reach
// outside the repository, so the entry is refused. The entry
// itself, if a symlink, is unlinked as a link.
func (r *Repo) deleteCleanEntry(e CleanEntry) error {
	full, err := r.worktreePath(e.Path)
	if err != nil {
		return err
	}
	parts := strings.Split(e.Path, "/")
	prefix := r.Root
	for _, part := range parts[:len(parts)-1] {
		prefix = filepath.Join(prefix, part)
		info, err := os.Lstat(prefix)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("parent %q is now a symlink; refusing to delete through it",
				strings.TrimPrefix(prefix, r.Root+string(filepath.Separator)))
		}
	}
	info, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return os.RemoveAll(full)
	}
	return os.Remove(full)
}

// ----------------------------------------------------------------
// Hosted clone browsing via gh
// ----------------------------------------------------------------

// ErrGitHubCLINotInstalled reports that the gh executable is not
// on PATH. Like git-lfs absence, it is a state to show with an
// install hint, never something Headlane fixes by installing
// tools or storing a token of its own.
var ErrGitHubCLINotInstalled = errors.New("GitHub CLI (gh) is not installed")

// ErrGitHubCLINotAuthed reports that gh is present but not
// authenticated (or the stored auth was rejected). The remedy
// is the user's own `gh auth login`; Headlane never asks for or
// stores the token.
var ErrGitHubCLINotAuthed = errors.New("GitHub CLI (gh) is not authenticated")

func ghNotInstalled() error {
	return fmt.Errorf("%w — install it from https://cli.github.com, run `gh auth login`, then retry",
		ErrGitHubCLINotInstalled)
}

func ghNotAuthed() error {
	return fmt.Errorf("%w — run `gh auth login` in a terminal, then retry",
		ErrGitHubCLINotAuthed)
}

// gh timeouts cap a hung gh (network stall, credential prompt
// nobody can see) even when the caller's context has no
// deadline; a shorter caller deadline still wins.
const (
	ghAuthTimeout = 15 * time.Second
	ghListTimeout = 30 * time.Second
)

// runGH runs one gh command with no stdin and prompting
// disabled, returning stdout and stderr separately. Callers
// decide what may be shown: auth output is discarded entirely,
// and error text passes through scrubGHSecrets before it can
// reach the UI.
func runGH(ctx context.Context, timeout time.Duration, args ...string) ([]byte, string, error) {
	bin, err := exec.LookPath("gh")
	if err != nil {
		return nil, "", ghNotInstalled()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, "", fmt.Errorf("gh %s: %w", strings.Join(args, " "), ctx.Err())
		}
		return nil, stderr.String(), err
	}
	return stdout.Bytes(), stderr.String(), nil
}

// githubCLIAuth is CredentialInfo's gh verdict: present, and
// authenticated-or-not by exit code alone. `gh auth status`
// output names accounts and token scopes, so it is discarded
// unread — only the verdict leaves this function.
func githubCLIAuth(ctx context.Context) (present, authed bool, note string) {
	if _, err := exec.LookPath("gh"); err != nil {
		return false, false, "GitHub CLI (gh) is not installed — " +
			"install it from https://cli.github.com to browse and clone your GitHub repositories."
	}
	if _, _, err := runGH(ctx, ghAuthTimeout, "auth", "status"); err != nil {
		if errors.Is(err, context.DeadlineExceeded) ||
			errors.Is(err, context.Canceled) {
			return true, false, "GitHub CLI (gh) is installed, but checking " +
				"its authentication timed out."
		}
		return true, false, "GitHub CLI (gh) is installed but not authenticated — " +
			"run `gh auth login` in a terminal."
	}
	return true, true, ""
}

// GitHubRepo is one repository from `gh repo list`, for the
// Clone dialog's hosted browsing. URL is the clone/browse URL
// gh reports; cloning itself goes through the ordinary Clone
// path, with credentials from the system helper or SSH.
type GitHubRepo struct {
	NameWithOwner string // "owner/name"
	Description   string
	URL           string
	IsPrivate     bool
	UpdatedAt     time.Time
}

// ListGitHubRepos lists the authenticated user's GitHub
// repositories via `gh repo list --json …`, most recently
// updated first (gh's order). A limit <= 0 means gh's default
// page of 30; the limit is capped at 1000. A missing gh returns
// ErrGitHubCLINotInstalled and an unauthenticated one
// ErrGitHubCLINotAuthed, both with the remedy in the message;
// other gh failures come back with gh's own stderr, scrubbed of
// anything token-shaped. No token is requested, read or stored:
// gh owns the credential, Headlane only reads the list.
func ListGitHubRepos(ctx context.Context, limit int) ([]GitHubRepo, error) {
	if limit <= 0 {
		limit = 30
	}
	if limit > 1000 {
		limit = 1000
	}
	out, stderr, err := runGH(ctx, ghListTimeout,
		"repo", "list",
		"--limit", strconv.Itoa(limit),
		"--json", "nameWithOwner,description,url,isPrivate,updatedAt")
	if err != nil {
		if errors.Is(err, ErrGitHubCLINotInstalled) {
			return nil, err
		}
		if isGHAuthFailure(stderr) {
			return nil, ghNotAuthed()
		}
		msg := strings.TrimSpace(scrubGHSecrets(stderr))
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("gh repo list: %s", msg)
	}
	var raw []struct {
		NameWithOwner string    `json:"nameWithOwner"`
		Description   string    `json:"description"`
		URL           string    `json:"url"`
		IsPrivate     bool      `json:"isPrivate"`
		UpdatedAt     time.Time `json:"updatedAt"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("gh repo list: cannot parse gh output: %w", err)
	}
	repos := make([]GitHubRepo, 0, len(raw))
	for _, r := range raw {
		repos = append(repos, GitHubRepo(r))
	}
	return repos, nil
}

// isGHAuthFailure recognises gh's not-logged-in refusals so they
// map to the honest remedy instead of raw stderr.
func isGHAuthFailure(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, marker := range []string{
		"not logged into", "gh auth login", "http 401",
		"authentication required", "bad credentials",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// ghTokenPattern matches GitHub token shapes. gh should never
// print one, but error text that reaches the UI or a log must
// not carry one if it ever does.
var ghTokenPattern = regexp.MustCompile(
	`gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}`)

func scrubGHSecrets(s string) string {
	return ghTokenPattern.ReplaceAllString(s, "[redacted]")
}
