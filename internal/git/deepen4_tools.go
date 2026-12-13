package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"
)

// External tools by file type, an external merge tool, and the
// full Annotate detection toggles.
//
// ToolRule is IntelliJ's per-file-type external diff/merge tool:
// "*.png" opens in an image tool, "src/**/*.go" in a Go-aware
// one, everything else in the configured default. The rule only
// carries the command strings; launching stays with
// LaunchExternalDiff / LaunchExternalMerge, which never use a
// shell (see extdiff.go).
type ToolRule struct {
	// Pattern is a glob matched against the file's basename and
	// its repository-relative path (see MatchToolRule).
	Pattern string
	// DiffCommand / MergeCommand are the commands for this type,
	// "" when the rule does not override that side — the caller
	// falls back to its configured default command.
	DiffCommand  string
	MergeCommand string
}

// MatchToolRule returns the first rule whose Pattern matches
// filePath, in slice order: put specific patterns before broad
// ones ("*.test.go" before "*.go"). Matching is case-insensitive
// (a "*.png" rule catches "SHOT.PNG", as file-type rules on
// macOS/Windows users expect) and tries the pattern against both
// the basename and the full slash-separated path, so "*.go"
// matches at any depth while "src/*.go" anchors at the repository
// root and "src/**/*.go" matches at any depth under src/ ("**"
// crosses directory separators, "*" and "?" do not). A pattern
// with no separator only ever needs the basename. An empty or
// malformed pattern never matches; Validate reports it instead.
func MatchToolRule(rules []ToolRule, filePath string) (ToolRule, bool) {
	clean := path.Clean("/" + strings.ReplaceAll(filePath, "\\", "/"))
	clean = strings.TrimPrefix(clean, "/")
	base := path.Base(clean)
	for _, rule := range rules {
		pattern := strings.TrimSpace(rule.Pattern)
		if pattern == "" {
			continue
		}
		if toolGlobMatch(pattern, base) || toolGlobMatch(pattern, clean) {
			return rule, true
		}
	}
	return ToolRule{}, false
}

// Validate reports a rule the UI should not save: an empty or
// malformed glob pattern, or a set command that does not parse
// (SplitDiffCommand's quoting rules, shared by diff and merge).
// A rule with both commands empty is valid but inert — it shadows
// later rules for its type while overriding nothing.
func (r ToolRule) Validate() error {
	pattern := strings.TrimSpace(r.Pattern)
	if pattern == "" {
		return fmt.Errorf("tool rule: pattern is empty")
	}
	if _, err := path.Match(pattern, ""); err != nil {
		return fmt.Errorf("tool rule pattern %q: %w", r.Pattern, err)
	}
	for _, cmd := range []struct{ name, value string }{
		{"diff", r.DiffCommand}, {"merge", r.MergeCommand},
	} {
		if strings.TrimSpace(cmd.value) == "" {
			continue
		}
		if _, err := SplitDiffCommand(cmd.value); err != nil {
			return fmt.Errorf("tool rule %q %s command: %w", r.Pattern, cmd.name, err)
		}
	}
	return nil
}

// toolGlobMatch is path.Match plus "**" crossing separators,
// case-insensitive. It works segment by segment: a "**" segment
// consumes zero or more whole path segments; every other segment
// is a plain path.Match glob. "**" inside a segment (e.g.
// "**.go") is treated as two ordinary stars.
func toolGlobMatch(pattern, name string) bool {
	pattern = strings.ToLower(strings.ReplaceAll(pattern, "\\", "/"))
	name = strings.ToLower(name)
	pSegs := strings.Split(pattern, "/")
	nSegs := strings.Split(name, "/")
	return matchSegments(pSegs, nSegs)
}

func matchSegments(pattern, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			// "**" alone matches everything left, including
			// nothing; otherwise try consuming 0..n segments.
			for i := 0; i <= len(name); i++ {
				if matchSegments(pattern[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		ok, err := path.Match(pattern[0], name[0])
		if err != nil || !ok {
			return false
		}
		pattern, name = pattern[1:], name[1:]
	}
	return len(name) == 0
}

// LaunchExternalMerge starts the user's external merge tool on a
// conflicted path and returns as soon as the tool is running,
// exactly like LaunchExternalDiff. The three index stages are
// extracted to temp files — stage 1 (base; an empty file for an
// add/add conflict), stage 2 (local/ours), stage 3
// (remote/theirs) — and {merged} is the real working-tree file,
// so whatever the tool writes there is the resolution the user
// then reviews. Placeholders {base} {local} {remote} {merged}
// (and $BASE/$LOCAL/$REMOTE/$MERGED) are substituted anywhere
// inside an argument; with no placeholder at all the four paths
// are appended in that order. The command is the user's own
// configuration, split by SplitDiffCommand and executed directly
// as argv, never through a shell. In a rebase, local is the
// onto side and remote the replayed commit (git's stage order);
// the labels in Conflict say so, and the caller should too.
//
// The engine deliberately does NOT mark the file resolved, stage
// anything, or check for leftover conflict markers: when the
// tool exits, the caller must let the user review the result and
// then Mark as Resolved (stage the file) explicitly, as with
// IntelliJ's external merge. A tool that forks into the
// background and exits immediately loses its temp files, so the
// configured command needs its --wait form where it has one.
//
// Refused, with the reason: a path that is not conflicted, a
// binary/symlink/gitlink conflict, a side over the merge size
// guard, a delete/modify shape (one side absent — that is a side
// choice, not a three-way merge), and a working-tree file
// deleted by hand. The temp directory is removed once the tool
// exits; ctx is checked before starting and the tool is then
// detached from it, as in LaunchExternalDiff.
func (r *Repo) LaunchExternalMerge(ctx context.Context, command, filePath string) error {
	_, err := r.LaunchExternalMergeAsync(ctx, command, filePath)
	return err
}

// LaunchExternalMergeAsync is LaunchExternalMerge plus a channel
// that receives the tool's exit error (nil on a clean exit) once
// it exits and its temp files are cleaned up — the signal a UI
// needs to offer Mark as Resolved. The channel is buffered, so
// ignoring it never blocks the cleanup goroutine.
func (r *Repo) LaunchExternalMergeAsync(ctx context.Context, command, filePath string) (<-chan error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validPath(filePath) {
		return nil, fmt.Errorf("external merge: bad path %q", filePath)
	}
	argv, err := SplitDiffCommand(command)
	if err != nil {
		return nil, err
	}
	detail, err := r.ConflictDetail(ctx, filePath)
	if err != nil {
		return nil, err
	}
	switch {
	case detail.Binary():
		return nil, fmt.Errorf("%s is not a text conflict — accept a side instead of an external merge", filePath)
	case detail.TooLarge():
		return nil, fmt.Errorf("%s exceeds the %d-byte merge guard — accept a side instead of an external merge", filePath, MaxMergeBytes)
	case !detail.Ours.Present || !detail.Theirs.Present:
		return nil, fmt.Errorf("%s is a %q conflict — accept a side instead of an external merge", filePath, detail.Kind())
	case !detail.HasWork:
		return nil, fmt.Errorf("%s is missing from the working tree — restore it or accept a side before an external merge", filePath)
	}
	mergedPath, err := r.worktreePath(filePath)
	if err != nil {
		return nil, err
	}

	dir, err := os.MkdirTemp("", "headlane-extmerge-*")
	if err != nil {
		return nil, fmt.Errorf("external merge: create temp dir: %w", err)
	}
	sides := []struct{ dir, content string }{
		{"base", detail.Base.Content}, // "" when absent (add/add)
		{"local", detail.Ours.Content},
		{"remote", detail.Theirs.Content},
	}
	paths := make([]string, len(sides))
	for i, side := range sides {
		paths[i], err = writeDiffSide(dir, side.dir, filePath, side.content)
		if err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
	}

	substituted := false
	replacer := strings.NewReplacer(
		"{base}", paths[0], "$BASE", paths[0],
		"{local}", paths[1], "$LOCAL", paths[1],
		"{remote}", paths[2], "$REMOTE", paths[2],
		"{merged}", mergedPath, "$MERGED", mergedPath,
	)
	for i, arg := range argv {
		if replaced := replacer.Replace(arg); replaced != arg {
			substituted = true
			argv[i] = replaced
		}
	}
	if !substituted {
		argv = append(argv, paths[0], paths[1], paths[2], mergedPath)
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	if r.Root != "" {
		cmd.Dir = r.Root
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("launch external merge %q: %w", argv[0], err)
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		os.RemoveAll(dir)
		done <- err
	}()
	return done, nil
}

// BlameDisplayOptions is Annotate's full detection toggle set.
// The zero value is plain blame: no whitespace ignoring, no
// move/copy detection. That differs from Blame, which always
// runs -M -C (IntelliJ's Annotate defaults); pass
// DefaultBlameDisplayOptions to reproduce Blame exactly, then
// flip toggles from there.
type BlameDisplayOptions struct {
	IgnoreWhitespace bool // -w
	DetectMoves      bool // -M: lines moved within the file
	DetectCopies     bool // -C: lines copied from other files
	// CopiesHarder adds a second -C: git also looks in the
	// commit that created the file for copied lines, not only
	// in files modified by the same commit. It implies a -C
	// even when DetectCopies is false.
	CopiesHarder bool
}

// DefaultBlameDisplayOptions is Blame's historical behaviour:
// move and copy detection on, whitespace significant.
func DefaultBlameDisplayOptions() BlameDisplayOptions {
	return BlameDisplayOptions{DetectMoves: true, DetectCopies: true}
}

// blameArgs maps the options to git blame flags, in a stable
// order so tests (and logs) can pin the mapping.
func blameArgs(opts BlameDisplayOptions) []string {
	args := []string{"blame", "--line-porcelain"}
	if opts.IgnoreWhitespace {
		args = append(args, "-w")
	}
	if opts.DetectMoves {
		args = append(args, "-M")
	}
	if opts.DetectCopies || opts.CopiesHarder {
		args = append(args, "-C")
	}
	if opts.CopiesHarder {
		args = append(args, "-C")
	}
	return args
}

// BlameWithOptions is Blame with the detection toggles exposed:
// rev "" blames the working tree (uncommitted lines included),
// otherwise the file as of rev. The binary/large guards and the
// result shape are Blame's; only the -w/-M/-C flags differ.
// Blame itself is unchanged.
func (r *Repo) BlameWithOptions(ctx context.Context, rev, filePath string, opts BlameDisplayOptions) ([]BlameLine, error) {
	if !validPath(filePath) {
		return nil, fmt.Errorf("blame: bad path %q", filePath)
	}
	if rev != "" && !validRev(rev) {
		return nil, fmt.Errorf("blame: bad revision %q", rev)
	}
	if err := r.checkBlameable(ctx, rev, filePath); err != nil {
		return nil, err
	}
	args := blameArgs(opts)
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "--", filePath)
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, err
	}
	return ParseBlame(out)
}
