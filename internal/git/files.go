package git

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// FileChange is one file a commit touched, with its line counts.
type FileChange struct {
	Path string
	// OrigPath is set for renames/copies: where Path came from.
	OrigPath string
	Added    int
	Deleted  int
	// Binary files have no line counts; Added/Deleted are 0.
	Binary bool
}

// CommitFiles lists the files commit c changed against its first
// parent (against the empty tree for a root commit), in git's order.
// First-parent is what a Log inspector shows for a merge: what the
// merge brought in relative to the branch it landed on. For a
// stash row that is the tracked changes against the base commit;
// files stashed from untracked (the stash's 3rd parent) are not
// in this diff — StashFiles includes them.
func (r *Repo) CommitFiles(ctx context.Context, c Commit) ([]FileChange, error) {
	var out []byte
	var err error
	if len(c.Parents) == 0 {
		out, err = r.runner.Run(ctx, r.Root,
			"diff-tree", "--root", "--no-commit-id", "-r", "-M", "--numstat", "-z", c.Hash)
	} else {
		out, err = r.runner.Run(ctx, r.Root,
			"diff", "-M", "--numstat", "-z", c.Parents[0], c.Hash)
	}
	if err != nil {
		return nil, err
	}
	return ParseNumstat(out)
}

// ParseNumstat parses `git diff --numstat -z` output. Each record is
// "added<TAB>deleted<TAB>path" NUL-terminated; a rename/copy instead
// leaves the path empty and follows with two NUL-terminated fields,
// original then new. Binary files report "-" for both counts.
func ParseNumstat(out []byte) ([]FileChange, error) {
	fields := strings.Split(string(out), "\x00")
	var files []FileChange
	for i := 0; i < len(fields); i++ {
		record := fields[i]
		if record == "" {
			continue
		}
		parts := strings.SplitN(record, "\t", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("git numstat: malformed record %q", record)
		}
		fc := FileChange{Path: parts[2]}
		if parts[0] == "-" && parts[1] == "-" {
			fc.Binary = true
		} else {
			added, err := strconv.Atoi(parts[0])
			if err != nil {
				return nil, fmt.Errorf("git numstat: bad added count %q", parts[0])
			}
			deleted, err := strconv.Atoi(parts[1])
			if err != nil {
				return nil, fmt.Errorf("git numstat: bad deleted count %q", parts[1])
			}
			fc.Added, fc.Deleted = added, deleted
		}
		if fc.Path == "" {
			// Rename/copy: original and new paths follow as own fields.
			if i+2 >= len(fields) {
				return nil, fmt.Errorf("git numstat: rename without paths in %q", record)
			}
			fc.OrigPath, fc.Path = fields[i+1], fields[i+2]
			i += 2
		}
		files = append(files, fc)
	}
	return files, nil
}

// MaxFileContentBytes caps whole-blob/file reads (FileAt,
// WorktreeFile): diff/viewer callers apply their own 4MiB text
// guard, but the content must not be loaded unbounded first
// (batch 6 hardening audit). 32MiB leaves every text use room.
const MaxFileContentBytes = 32 << 20

// FileAt returns the content of path at revision rev. ok is false when
// the path does not exist at rev (added/deleted side of a diff); a git
// failure is an error, never silently an empty file.
func (r *Repo) FileAt(ctx context.Context, rev, path string) (content string, ok bool, err error) {
	// ls-tree with a literal pathspec distinguishes "absent" (empty
	// output) from a real failure (non-zero exit), which `git show`
	// alone cannot.
	out, err := r.runner.Run(ctx, r.Root, "ls-tree", "-l", "-z", rev, "--", ":(literal)"+path)
	if err != nil {
		return "", false, err
	}
	if len(out) == 0 {
		return "", false, nil
	}
	// ls-tree -l: "<mode> <type> <oid> <size>\t<path>"; refuse a
	// huge blob before `git show` loads it whole.
	if fields := strings.Fields(strings.SplitN(string(out), "\t", 2)[0]); len(fields) == 4 {
		if size, serr := strconv.ParseInt(fields[3], 10, 64); serr == nil && size > MaxFileContentBytes {
			return "", false, fmt.Errorf("%s at %s is %d bytes, over the %d-byte content guard", path, rev, size, MaxFileContentBytes)
		}
	}
	out, err = r.runner.Run(ctx, r.Root, "show", rev+":"+path)
	if err != nil {
		return "", false, err
	}
	return string(out), true, nil
}

// TrackedFiles returns every path in the index, in git's order.
func (r *Repo) TrackedFiles(ctx context.Context) ([]string, error) {
	out, err := r.runner.Run(ctx, r.Root, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}
