package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Submodules: list, init, update, sync, add, remove — the
// operations IntelliJ surfaces for a superproject. Opening a
// repository never initialises a submodule here: listing is
// read-only, and cloning a submodule is always the user's
// explicit Init/Update/Add. The engine also never sets
// protocol.file.allow — a local-path submodule URL is the user's
// own git configuration to permit, and git's refusal comes back
// verbatim when it is not.

// Submodule is one entry of .gitmodules joined with the index
// gitlink and the submodule's own checkout state.
type Submodule struct {
	Name string
	Path string // relative to the superproject root
	URL  string
	// Branch is the .gitmodules branch tracking setting, "" when
	// the submodule tracks the recorded commit (the usual case).
	Branch string
	// Head is the gitlink commit recorded in the index (or the
	// HEAD tree when the index has none).
	Head string
	// CheckedOut is the submodule's own HEAD, "" when it is not
	// checked out.
	CheckedOut string
	// Uninitialized: registered in .gitmodules but not cloned /
	// checked out here.
	Uninitialized bool
	// Dirty: the submodule worktree has changes (or a merge
	// conflict on the gitlink).
	Dirty bool
	// NewCommits: the checkout is not at the recorded commit.
	NewCommits bool
}

// validSubmodulePath keeps a submodule path operand from being
// read as a flag or escaping the repository. Paths come from
// Submodules (or the Add dialog); this is the belt to git's
// braces, and the operand still goes after "--" as a literal
// pathspec.
func validSubmodulePath(path string) error {
	if path == "" {
		return errors.New("submodule: path is empty")
	}
	if strings.HasPrefix(path, "-") {
		return fmt.Errorf("submodule: path %q starts with '-'", path)
	}
	for _, r := range path {
		if r < ' ' || r == 0x7f {
			return fmt.Errorf("submodule: path %q contains control characters", path)
		}
	}
	return nil
}

// Submodules lists the superproject's submodules, sorted by path.
// Discovery is .gitmodules plus index gitlinks; status comes from
// `git submodule status` prefix characters joined with each
// checkout's own HEAD and porcelain status. A repository with no
// submodules returns an empty list, not an error. Read-only:
// nothing is initialised, cloned or fetched.
func (r *Repo) Submodules(ctx context.Context) ([]Submodule, error) {
	byPath := map[string]*Submodule{}
	entry := func(path string) *Submodule {
		sub, ok := byPath[path]
		if !ok {
			sub = &Submodule{Name: path, Path: path}
			byPath[path] = sub
		}
		return sub
	}

	// .gitmodules via git config: names may contain dots and
	// slashes, so keys are split on the known suffixes.
	gitmodules := filepath.Join(r.Root, ".gitmodules")
	if _, err := os.Stat(gitmodules); err == nil {
		capture, err := runGitCapture(ctx, r.Root, "",
			"config", "-z", "-f", ".gitmodules", "--get-regexp", `^submodule\.`)
		if err != nil {
			return nil, err
		}
		if capture.exitCode != 0 && capture.combined() != "" {
			// Exit 1 with no output is "no matches"; anything
			// else is a malformed .gitmodules, verbatim.
			return nil, capture.verbatimError([]string{"config", "-f", ".gitmodules", "--get-regexp"})
		}
		names := map[string]map[string]string{}
		for _, field := range strings.Split(capture.stdout, "\x00") {
			if field == "" {
				continue
			}
			key, value, ok := strings.Cut(field, "\n")
			if !ok {
				continue
			}
			rest := strings.TrimPrefix(key, "submodule.")
			for _, suffix := range []string{".path", ".url", ".branch"} {
				if name, ok := strings.CutSuffix(rest, suffix); ok {
					if names[name] == nil {
						names[name] = map[string]string{}
					}
					names[name][suffix[1:]] = value
					break
				}
			}
		}
		for name, values := range names {
			path := values["path"]
			if path == "" {
				continue // a section without a path names nothing here
			}
			sub := entry(path)
			sub.Name = name
			sub.URL = values["url"]
			sub.Branch = values["branch"]
		}
	}

	// Index gitlinks: the recorded commit, and submodules whose
	// .gitmodules entry was removed by hand.
	out, err := r.runner.Run(ctx, r.Root, "ls-files", "-s", "-z")
	if err != nil {
		return nil, err
	}
	for _, field := range strings.Split(string(out), "\x00") {
		meta, path, ok := strings.Cut(field, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) >= 2 && fields[0] == "160000" {
			entry(path).Head = fields[1]
		}
	}
	// HEAD-tree gitlinks fill in where the index has none (a
	// staged gitlink deletion still lists the submodule).
	needTree := false
	for _, sub := range byPath {
		if sub.Head == "" {
			needTree = true
		}
	}
	if needTree {
		if treeOut, err := r.runner.Run(ctx, r.Root, "ls-tree", "-r", "-z", "HEAD"); err == nil {
			for _, field := range strings.Split(string(treeOut), "\x00") {
				meta, path, ok := strings.Cut(field, "\t")
				if !ok {
					continue
				}
				fields := strings.Fields(meta)
				if len(fields) >= 3 && fields[1] == "commit" {
					if sub, ok := byPath[path]; ok && sub.Head == "" {
						sub.Head = fields[2]
					}
				}
			}
		}
	}
	if len(byPath) == 0 {
		return nil, nil
	}

	// Prefix characters from `git submodule status`: '-' not
	// initialised, '+' checkout differs from the index, 'U'
	// merge conflict, ' ' in sync. A status failure (broken
	// .gitmodules) does not hide the list; the per-checkout
	// probes below still report what they can.
	prefix := map[string]byte{}
	if capture, err := runGitCapture(ctx, r.Root, "", "submodule", "status"); err == nil && capture.exitCode == 0 {
		for _, line := range strings.Split(capture.stdout, "\n") {
			if len(line) < 42 {
				continue
			}
			rest := line[42:] // prefix + 40-hex + space; SHA-256 repos differ, handled below
			if len(line) > 42 && line[41] != ' ' {
				// Not the SHA-1 shape: find the first space.
				if i := strings.Index(line, " "); i >= 0 {
					rest = line[i+1:]
				}
			}
			for path := range byPath {
				if rest == path || strings.HasPrefix(rest, path+" (") {
					prefix[path] = line[0]
				}
			}
		}
	}

	var subs []Submodule
	for _, sub := range byPath {
		dir := filepath.Join(r.Root, filepath.FromSlash(sub.Path))
		_, gitErr := os.Stat(filepath.Join(dir, ".git"))
		checkedOut := gitErr == nil
		if checkedOut {
			if headOut, err := r.runner.Run(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
				sub.CheckedOut = strings.TrimSpace(string(headOut))
			}
			// Dirty inside: tracked or untracked changes in the
			// submodule worktree. Tolerant: a broken checkout
			// reports not-dirty rather than failing the list.
			if statusOut, err := r.runner.Run(ctx, dir, "status", "--porcelain"); err == nil &&
				strings.TrimSpace(string(statusOut)) != "" {
				sub.Dirty = true
			}
		}
		switch prefix[sub.Path] {
		case '-':
			sub.Uninitialized = true
		case '+':
			sub.NewCommits = true
		case 'U':
			sub.Dirty = true
		}
		if !checkedOut {
			sub.Uninitialized = true
			sub.CheckedOut = ""
		}
		if sub.CheckedOut != "" && sub.Head != "" && sub.CheckedOut != sub.Head {
			sub.NewCommits = true
		}
		subs = append(subs, *sub)
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].Path < subs[j].Path })
	return subs, nil
}

// submoduleArgs builds a submodule command with the optional
// recursive flag and literal path operand.
func submoduleArgs(verb, path string, recursive bool, extra ...string) []string {
	args := []string{"submodule", verb}
	args = append(args, extra...)
	if recursive {
		args = append(args, "--recursive")
	}
	if path != "" {
		args = append(args, "--", literal(path))
	}
	return args
}

// SubmoduleInit registers submodule URLs in .git/config (git
// submodule init) without cloning or checking anything out.
// path "" means all. git's init has no --recursive (verified
// against git 2.43): recursive here initialises inside each
// already-checked-out submodule too, depth-capped; nested
// submodules of a not-yet-cloned submodule cannot be reached
// without checking it out, which is SubmoduleUpdate's job.
func (r *Repo) SubmoduleInit(ctx context.Context, path string, recursive bool, progress func(string)) error {
	return r.submoduleInit(ctx, path, recursive, 0, progress)
}

func (r *Repo) submoduleInit(ctx context.Context, path string, recursive bool, depth int, progress func(string)) error {
	if path != "" {
		if err := validSubmodulePath(path); err != nil {
			return err
		}
	}
	args := []string{"submodule", "init"}
	if path != "" {
		args = append(args, "--", literal(path))
	}
	if err := runStreamingLines(ctx, r.Root, args, progress); err != nil {
		return err
	}
	if !recursive || depth >= 8 {
		return nil
	}
	return r.submoduleInitRecursive(ctx, path, depth, progress)
}

func (r *Repo) submoduleInitRecursive(ctx context.Context, onlyPath string, depth int, progress func(string)) error {
	subs, err := r.Submodules(ctx)
	if err != nil {
		return err
	}
	for _, sub := range subs {
		if onlyPath != "" && sub.Path != onlyPath {
			continue
		}
		if sub.Uninitialized {
			continue
		}
		dir := filepath.Join(r.Root, filepath.FromSlash(sub.Path))
		nested, err := Open(ctx, dir)
		if err != nil {
			continue // a checkout git cannot open has nothing to init
		}
		if err := nested.submoduleInit(ctx, "", true, depth+1, progress); err != nil {
			return err
		}
	}
	return nil
}

// SubmoduleUpdate clones missing submodules and checks out the
// recorded commits (git submodule update --init), streaming
// progress. path "" means all. Local changes inside a submodule
// are git's to refuse, verbatim — nothing is forced.
func (r *Repo) SubmoduleUpdate(ctx context.Context, path string, recursive bool, progress func(string)) error {
	if path != "" {
		if err := validSubmodulePath(path); err != nil {
			return err
		}
	}
	args := submoduleArgs("update", path, recursive, "--init")
	return runStreamingLines(ctx, r.Root, args, progress)
}

// SubmoduleSync copies .gitmodules URLs into .git/config and the
// submodules' own remotes (git submodule sync). path "" means all.
func (r *Repo) SubmoduleSync(ctx context.Context, path string, recursive bool) error {
	if path != "" {
		if err := validSubmodulePath(path); err != nil {
			return err
		}
	}
	_, err := r.runner.Run(ctx, r.Root, submoduleArgs("sync", path, recursive)...)
	return err
}

// SubmoduleAdd clones url into path and stages .gitmodules plus
// the gitlink (git submodule add); the caller commits. The URL
// is validated like a clone URL and the path must stay inside
// the repository. A local-path URL needs the user's own
// protocol.file.allow — the engine never sets it, so git's
// refusal is the error when it is missing.
func (r *Repo) SubmoduleAdd(ctx context.Context, url, path string, progress func(string)) error {
	if err := ValidateCloneURL(url); err != nil {
		return fmt.Errorf("submodule: %w", err)
	}
	if err := validSubmodulePath(path); err != nil {
		return err
	}
	clean := filepath.ToSlash(filepath.Clean(path))
	if filepath.IsAbs(path) || strings.HasPrefix(path, "/") || clean == "." ||
		clean == ".." || strings.HasPrefix(clean, "../") ||
		clean == ".git" || strings.HasPrefix(clean, ".git/") {
		return fmt.Errorf("submodule: path %q must be a relative path inside the repository", path)
	}
	args := []string{"submodule", "add", "--", strings.TrimSpace(url), clean}
	return runStreamingLines(ctx, r.Root, args, progress)
}

// SubmoduleRemove removes a submodule completely from the
// superproject: deinit (clears the checkout and the .git/config
// registration), then git rm (removes the worktree directory,
// the index gitlink and the .gitmodules entry), then the now
// empty .gitmodules file itself when no submodules remain. The
// removal is staged; the caller commits. What remains, by git's
// design: .git/modules/<name> with the submodule's repository —
// kept so re-adding the submodule can recover it, and named here
// so the UI can say so. An unknown path is refused before
// anything is touched; the caller confirms the destruction.
func (r *Repo) SubmoduleRemove(ctx context.Context, path string) error {
	if err := validSubmodulePath(path); err != nil {
		return err
	}
	subs, err := r.Submodules(ctx)
	if err != nil {
		return err
	}
	var target *Submodule
	for i := range subs {
		if subs[i].Path == path {
			target = &subs[i]
		}
	}
	if target == nil {
		return fmt.Errorf("submodule: %s is not a submodule of this repository", path)
	}

	// Deinit first: it unregisters the config section and empties
	// the checkout, so git rm never trips over local state. An
	// uninitialized submodule has nothing to deinit; git says so
	// and that specific refusal is not a failure here.
	if _, err := r.runner.Run(ctx, r.Root, "submodule", "deinit", "-f", "--", literal(path)); err != nil && !target.Uninitialized {
		return err
	}

	// git rm needs the gitlink in the index. Without one (entry
	// only in .gitmodules), remove the section by hand and stage
	// .gitmodules instead.
	inIndex := false
	if out, err := r.runner.Run(ctx, r.Root, "ls-files", "-s", "-z", "--", literal(path)); err == nil {
		for _, field := range strings.Split(string(out), "\x00") {
			if meta, _, ok := strings.Cut(field, "\t"); ok {
				if fields := strings.Fields(meta); len(fields) >= 1 && fields[0] == "160000" {
					inIndex = true
				}
			}
		}
	}
	if inIndex {
		if _, err := r.runner.Run(ctx, r.Root, "rm", "-f", "--", literal(path)); err != nil {
			return err
		}
	} else {
		if _, err := r.runner.Run(ctx, r.Root, "config", "-f", ".gitmodules",
			"--remove-section", "submodule."+target.Name); err != nil {
			return err
		}
		if _, err := r.runner.Run(ctx, r.Root, "add", "--", ".gitmodules"); err != nil {
			return err
		}
	}

	// git rm leaves an empty .gitmodules behind when the last
	// submodule goes; an empty file staged as an addition is
	// noise the user did not ask for, so remove it (staged).
	gitmodules := filepath.Join(r.Root, ".gitmodules")
	if data, err := os.ReadFile(gitmodules); err == nil &&
		strings.TrimSpace(string(data)) == "" {
		if _, err := r.runner.Run(ctx, r.Root, "rm", "-f", "--ignore-unmatch", "--", ".gitmodules"); err != nil {
			return err
		}
		os.Remove(gitmodules) // untracked empty file: rm --ignore-unmatch left it
	}
	r.pruneEmptyDirs(filepath.Join(r.Root, filepath.FromSlash(filepath.Dir(path))))
	return nil
}
