package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Ignore support, IntelliJ/Rebased shape: from an untracked file or
// directory the user picks how broadly to ignore it (this exact
// path, that name anywhere, that extension, the whole containing
// directory, or the same choices in the containing directory's own
// .gitignore), and the chosen pattern is appended to the chosen
// .gitignore. Patterns for literal names are glob-escaped so a file
// called "[abc].txt" or "#notes" is ignored itself, not whatever
// the unescaped pattern would have matched. Reading back is git's
// own check-ignore / ls-files, so global excludes and
// .git/info/exclude count exactly as git counts them.

// IgnoreChoice is one way to ignore a path: Pattern is the line to
// add, Gitignore is the repo-relative .gitignore file it goes in
// (".gitignore" or "sub/.gitignore"), and Label is the menu text
// naming the pattern and its scope.
type IgnoreChoice struct {
	Label     string
	Pattern   string
	Gitignore string
}

// IgnoreChoices returns the ignore choices for a repo-relative
// slash path, narrowest first: the exact path anchored in the root
// .gitignore, the exact path in the containing directory's
// .gitignore, the basename anywhere (root, then containing
// directory), the extension for files that have one, and finally
// the whole containing directory. Choices are deduped on
// pattern+file. An unusable path (empty, absolute, escaping the
// repository, inside .git, or containing a newline no .gitignore
// line could hold) returns nil.
func IgnoreChoices(path string, isDir bool) []IgnoreChoice {
	cleaned, ok := cleanRepoRelPath(path)
	if !ok {
		return nil
	}
	parent, base := pathSplit(cleaned)
	suffix := ""
	if isDir {
		suffix = "/"
	}

	var choices []IgnoreChoice
	seen := map[string]bool{}
	add := func(label, pattern, gitignore string) {
		key := gitignore + "\x00" + pattern
		if seen[key] {
			return
		}
		seen[key] = true
		choices = append(choices, IgnoreChoice{
			Label: label, Pattern: pattern, Gitignore: gitignore,
		})
	}

	// Exact path, anchored: root .gitignore first, then the
	// containing directory's own, where the pattern is relative
	// to that directory.
	exact := "/" + escapeIgnoreLiteral(cleaned, false) + suffix
	add(fmt.Sprintf("Ignore %q in .gitignore", exact), exact, ".gitignore")
	localGitignore := ""
	if parent != "" {
		localGitignore = parent + "/.gitignore"
		local := "/" + escapeIgnoreLiteral(base, false) + suffix
		add(fmt.Sprintf("Ignore %q in %s", local, localGitignore),
			local, localGitignore)
	}

	// Basename anywhere: no slash in the pattern, so git matches
	// the name at any depth under the .gitignore's directory.
	basename := escapeIgnoreLiteral(base, true) + suffix
	add(fmt.Sprintf("Ignore %q anywhere in .gitignore", basename),
		basename, ".gitignore")
	if parent != "" {
		add(fmt.Sprintf("Ignore %q anywhere under %s/ in %s",
			basename, parent, localGitignore),
			basename, localGitignore)
	}

	// Extension, files only: a dotfile like .env has no extension
	// to generalise (the dot is its name, not a suffix), and a
	// trailing dot generalises to nothing.
	if !isDir {
		if ext := ignoreExtension(base); ext != "" {
			pattern := "*" + escapeIgnoreLiteral(ext, false)
			add(fmt.Sprintf("Ignore all %q files in .gitignore", pattern),
				pattern, ".gitignore")
		}
	}

	// The whole containing directory, anchored.
	if parent != "" {
		pattern := "/" + escapeIgnoreLiteral(parent, false) + "/"
		add(fmt.Sprintf("Ignore whole directory %q in .gitignore", pattern),
			pattern, ".gitignore")
	}
	return choices
}

// cleanRepoRelPath normalises a repo-relative slash path for
// IgnoreChoices: duplicate slashes, "." components and a trailing
// slash collapse, anything absolute, escaping, or unrepresentable
// in a .gitignore line is refused.
func cleanRepoRelPath(p string) (string, bool) {
	if p == "" || strings.HasPrefix(p, "/") ||
		strings.ContainsAny(p, "\x00\n\r") {
		return "", false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".git" ||
		strings.HasPrefix(cleaned, ".git/") {
		return "", false
	}
	return cleaned, true
}

// pathSplit splits a cleaned slash path into parent directory (""
// at the root) and basename.
func pathSplit(p string) (parent, base string) {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i], p[i+1:]
	}
	return "", p
}

// ignoreExtension returns base's extension including the dot
// (".txt"), or "" when there is none worth offering: no dot, a
// leading dot only (.env), or a trailing dot.
func ignoreExtension(base string) string {
	i := strings.LastIndex(base, ".")
	if i <= 0 || i == len(base)-1 {
		return ""
	}
	return base[i:]
}

// escapeIgnoreLiteral escapes s so a .gitignore pattern matches it
// literally: the glob characters [ ] * ? and the escape character
// itself get a backslash, as do trailing spaces (git strips them
// from a pattern line unless escaped). atPatternStart says s begins
// the pattern, where a leading # would comment the line out and a
// leading ! would negate it; anchored patterns start with "/" and
// need neither.
func escapeIgnoreLiteral(s string, atPatternStart bool) string {
	trailing := len(s)
	for trailing > 0 && s[trailing-1] == ' ' {
		trailing--
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case i == 0 && atPatternStart && (c == '#' || c == '!'):
			b.WriteByte('\\')
		case strings.IndexByte(`[]*?\`, c) >= 0:
			b.WriteByte('\\')
		case c == ' ' && i >= trailing:
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// IgnoreMatch is git check-ignore's verdict for one path. Source,
// Line and Pattern name the deciding .gitignore line when there is
// one — including a negation ("!important.log"), which leaves
// Ignored false but is still the reason why. Source is as git
// reports it: repo-relative for in-repo .gitignore files, the
// .git/info/exclude or global-excludes path otherwise.
type IgnoreMatch struct {
	Ignored bool
	Source  string
	Line    int
	Pattern string
}

// CheckIgnore reports whether path (repo-relative, slash form) is
// ignored, and by which pattern. A path nothing matches is
// Ignored=false with a nil error; only a real git failure errors.
// The path travels over stdin (-z), never argv, so a name starting
// with "-" is checked, not read as a flag.
//
// --no-index plus an explicit tracked check reproduces plain
// check-ignore's verdict (a tracked file is never ignored, however
// well a pattern matches it — the pattern is still reported)
// without its glob trap: by default git matches the pathname
// against the index as a pathspec, so an untracked "[abc].txt"
// would be suppressed as "tracked" merely because a.txt is.
func (r *Repo) CheckIgnore(ctx context.Context, path string) (IgnoreMatch, error) {
	var match IgnoreMatch
	if err := validCheckIgnorePath(path); err != nil {
		return match, err
	}
	args := []string{"check-ignore", "-v", "-z", "--no-index", "--stdin"}
	capture, err := runGitCapture(ctx, r.Root, path+"\x00", args...)
	if err != nil {
		return match, err
	}
	switch capture.exitCode {
	case 1:
		// No pattern matched: not ignored, and not an error.
		return match, nil
	case 0:
	default:
		return match, capture.verbatimError(args)
	}
	// -z -v output is source, line, pattern, pathname, each
	// NUL-terminated — no quoting of unusual names to undo.
	fields := strings.Split(capture.stdout, "\x00")
	if len(fields) < 4 {
		return match, fmt.Errorf("git check-ignore: malformed output %q",
			capture.stdout)
	}
	line, err := strconv.Atoi(fields[1])
	if err != nil {
		return match, fmt.Errorf("git check-ignore: bad line %q", fields[1])
	}
	match.Source, match.Line, match.Pattern = fields[0], line, fields[2]
	// A deciding negation pattern means the path is explicitly
	// not ignored; an escaped "\!" is a literal name and ignores.
	if strings.HasPrefix(match.Pattern, "!") {
		return match, nil
	}
	tracked, err := r.pathTracked(ctx, path)
	if err != nil {
		return match, err
	}
	match.Ignored = !tracked
	return match, nil
}

// pathTracked reports whether path (or, for a directory, anything
// under it) is in the index. The literal pathspec keeps glob
// characters in the name from matching other tracked files.
func (r *Repo) pathTracked(ctx context.Context, p string) (bool, error) {
	args := []string{"ls-files", "--error-unmatch", "-z", "--",
		literal(path.Clean(strings.TrimRight(p, "/")))}
	capture, err := runGitCapture(ctx, r.Root, "", args...)
	if err != nil {
		return false, err
	}
	switch capture.exitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, capture.verbatimError(args)
	}
}

// validCheckIgnorePath checks a path about to be checked: present,
// repo-relative, and not escaping through "..". A leading dash is
// fine — the path goes over stdin, not argv.
func validCheckIgnorePath(p string) error {
	if p == "" || strings.ContainsRune(p, 0) {
		return fmt.Errorf("invalid path %q", p)
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return fmt.Errorf("path must be repository-relative: %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("path escapes the repository: %q", p)
		}
	}
	if path.Clean(p) == "." {
		return fmt.Errorf("invalid path %q", p)
	}
	return nil
}

// IgnoredFiles lists ignored untracked files — what the ignore
// rules currently hide from Status — in git's own order. Ignored
// directories contribute their files individually; a tracked file
// is never listed, however well a pattern matches it.
func (r *Repo) IgnoredFiles(ctx context.Context) ([]string, error) {
	out, err := r.runner.Run(ctx, r.Root,
		"ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			files = append(files, name)
		}
	}
	return files, nil
}

// AddToGitignore appends choice.Pattern as its own line to
// choice.Gitignore, creating the file (and its parent directories)
// when needed — the act behind an IgnoreChoices menu pick. It is a
// no-op when the exact line is already present. Existing content
// and permissions are preserved (the write is an append, so a
// symlinked .gitignore stays a symlink), a missing final newline
// is supplied before the new line, and a CRLF file gets a CRLF
// line. The choice is validated first: the pattern must be one
// non-empty line, and the target a repo-relative .gitignore that
// cannot escape through ".." or into .git.
func (r *Repo) AddToGitignore(ctx context.Context, choice IgnoreChoice) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validIgnoreChoice(choice); err != nil {
		return err
	}
	target := path.Clean(choice.Gitignore)
	full, err := r.worktreePath(target)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(full)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
		data = nil
	default:
		return err
	}
	if info, err := os.Stat(full); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a directory", target)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSuffix(line, "\r") == choice.Pattern {
			return nil // already ignored exactly this way
		}
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	var addition strings.Builder
	if len(data) > 0 && data[len(data)-1] != '\n' {
		addition.WriteString(eol)
	}
	addition.WriteString(choice.Pattern)
	addition.WriteString(eol)

	f, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(addition.String()); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// validIgnoreChoice checks an AddToGitignore choice before any
// file is touched.
func validIgnoreChoice(choice IgnoreChoice) error {
	if strings.TrimSpace(choice.Pattern) == "" ||
		strings.ContainsAny(choice.Pattern, "\x00\n\r") {
		return fmt.Errorf("invalid ignore pattern %q", choice.Pattern)
	}
	g := choice.Gitignore
	if g == "" || strings.ContainsRune(g, 0) || strings.HasPrefix(g, "/") {
		return fmt.Errorf("invalid .gitignore path %q", g)
	}
	for _, seg := range strings.Split(g, "/") {
		if seg == ".." || seg == ".git" {
			return fmt.Errorf("invalid .gitignore path %q", g)
		}
	}
	if path.Base(path.Clean(g)) != ".gitignore" {
		return fmt.Errorf("not a .gitignore file: %q", g)
	}
	return nil
}
