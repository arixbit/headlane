package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Deepen batch 1: changelist batch staging and shelve depth
// (per-file partial unshelve, unstaged arrival, rename).

// StageChanges stages every given change in one git call
// (changelist "check all"). Conflicted paths refuse up front.
func (r *Repo) StageChanges(ctx context.Context, changes []Change) error {
	if len(changes) == 0 {
		return errors.New("nothing to stage")
	}
	args := []string{"add", "--"}
	for _, c := range changes {
		if c.Conflicted() {
			return fmt.Errorf("cannot stage conflicted file %s — resolve the conflict first", c.Path)
		}
		args = append(args, c.pathspecs()...)
	}
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// UnstageChanges unstages every given change ("uncheck all"),
// leaving worktree content untouched. Before the first commit
// there is no HEAD to restore from, so rm --cached is the same
// "back to untracked" single Unstage uses.
func (r *Repo) UnstageChanges(ctx context.Context, changes []Change) error {
	if len(changes) == 0 {
		return errors.New("nothing to unstage")
	}
	r.refreshHead(ctx)
	args := []string{"restore", "--staged", "--"}
	if r.Head == "" {
		args = []string{"rm", "--cached", "-r", "--ignore-unmatch", "--"}
	}
	for _, c := range changes {
		if c.Conflicted() {
			return fmt.Errorf("cannot unstage conflicted file %s — resolve the conflict first", c.Path)
		}
		args = append(args, c.pathspecs()...)
	}
	_, err := r.runner.Run(ctx, r.Root, args...)
	return err
}

// UnshelveOptions narrows Unshelve.
type UnshelveOptions struct {
	// Paths limits the unshelve to these shelf paths (tracked
	// FileChange.Path or untracked path); nil means all. The
	// shelf itself is unchanged, so the rest can be unshelved
	// later.
	Paths []string
	// RemoveAfter deletes the shelf on success. Refused with a
	// partial Paths selection: the unapplied remainder would be
	// lost.
	RemoveAfter bool
	// Unstaged makes tracked changes arrive unchecked (present
	// in the worktree, not in the index), IntelliJ's arrival.
	// Plain git apply (no --index) is tried first; when HEAD has
	// moved and only --3way can merge, the applied paths are
	// unstaged afterwards — unless they already carried staged
	// changes before the unshelve, which refuses rather than
	// unstaging the user's own work.
	Unstaged bool
}

// UnshelveWithOptions is Unshelve with per-file selection and
// arrival control. Failure keeps the shelf, always.
func (r *Repo) UnshelveWithOptions(ctx context.Context, id string, opts UnshelveOptions) (Shelf, error) {
	shelf, err := r.loadShelf(ctx, id)
	if err != nil {
		return Shelf{}, err
	}
	if err := r.guardNoOperation(ctx, "unshelve"); err != nil {
		return shelf, err
	}
	dir, err := r.shelfDir(ctx, id)
	if err != nil {
		return shelf, err
	}
	want := map[string]bool{}
	for _, p := range opts.Paths {
		want[p] = true
	}
	partial := opts.Paths != nil
	if partial && len(opts.Paths) == 0 {
		return shelf, errors.New("no files selected to unshelve")
	}
	if partial && opts.RemoveAfter {
		return shelf, errors.New("cannot remove the shelf after a partial unshelve — the unapplied files would be lost")
	}
	var files []FileChange
	for _, f := range shelf.Files {
		if !partial || want[f.Path] {
			files = append(files, f)
		}
	}
	var untracked []ShelfFile
	for _, f := range shelf.Untracked {
		if !partial || want[f.Path] {
			untracked = append(untracked, f)
		}
	}
	if partial && len(files)+len(untracked) == 0 {
		return shelf, fmt.Errorf("none of the selected files are in shelf %q", shelf.Name)
	}
	// Pre-check untracked targets so a refusal is atomic.
	for _, f := range untracked {
		full := filepath.Join(r.Root, filepath.FromSlash(f.Path))
		info, err := os.Lstat(full)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return shelf, err
		}
		same, err := r.shelfCopyMatches(dir, f, full, info)
		if err != nil {
			return shelf, err
		}
		if !same {
			return shelf, fmt.Errorf("cannot unshelve %q: %s already exists with different content — move it aside first; the shelf was kept and nothing was applied", shelf.Name, f.Path)
		}
	}
	if len(files) > 0 {
		patchPath := filepath.Join(dir, shelfPatchName)
		data, err := os.ReadFile(patchPath)
		if err != nil {
			return shelf, fmt.Errorf("shelf %q is missing its patch: %w", shelf.Name, err)
		}
		patch := string(data)
		if partial {
			patch, err = filterPatchFiles(patch, files)
			if err != nil {
				return shelf, err
			}
		}
		if err := r.applyShelfPatch(ctx, shelf, patch, files, opts.Unstaged); err != nil {
			return shelf, err
		}
	}
	for _, f := range untracked {
		if err := r.restoreShelfCopy(dir, f); err != nil {
			return shelf, fmt.Errorf("the patch from shelf %q applied, but restoring untracked %s failed: %w\nThe shelf was kept.", shelf.Name, f.Path, err)
		}
	}
	if opts.RemoveAfter {
		if err := os.RemoveAll(dir); err != nil {
			return shelf, fmt.Errorf("unshelved %q, but removing the shelf failed: %w", shelf.Name, err)
		}
	}
	// Report only what was applied, so changelist assignment in
	// the caller lands exactly those paths.
	out := shelf
	out.Files = files
	out.Untracked = untracked
	return out, nil
}

func (r *Repo) applyShelfPatch(ctx context.Context, shelf Shelf, patch string, files []FileChange, unstaged bool) error {
	tmp, err := os.CreateTemp("", "headlane-shelf-*.patch")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.WriteString(patch); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if unstaged {
		// Plain apply does not touch the index: arrival is
		// unstaged and pre-existing staged work is preserved.
		if _, err := r.runner.Run(ctx, r.Root, "apply", "--binary", name); err == nil {
			return nil
		}
		// HEAD moved (or tree diverged): only --3way can merge,
		// and it stages. Refuse if a target path already has
		// staged changes — unstaging afterwards would uncheck
		// the user's own work along with the shelf's.
		staged, err := r.StagedFiles(ctx)
		if err != nil {
			return err
		}
		for _, f := range files {
			if slices.Contains(staged, f.Path) || (f.OrigPath != "" && slices.Contains(staged, f.OrigPath)) {
				return fmt.Errorf("cannot unshelve %q unstaged: %s already has staged changes and HEAD has moved since shelving, so the three-way apply would stage over them — unshelve staged, or unstage %s first; the shelf was kept and nothing was applied", shelf.Name, f.Path, f.Path)
			}
		}
		if _, err := r.runner.Run(ctx, r.Root, "apply", "--3way", "--binary", name); err != nil {
			return fmt.Errorf("%w\nThe shelf %q was kept.", err, shelf.Name)
		}
		args := []string{"restore", "--staged", "--"}
		for _, f := range files {
			args = append(args, literal(f.Path))
			if f.OrigPath != "" {
				args = append(args, literal(f.OrigPath))
			}
		}
		if _, err := r.runner.Run(ctx, r.Root, args...); err != nil {
			return fmt.Errorf("unshelved %q, but unstaging the applied files failed (they arrived staged): %w", shelf.Name, err)
		}
		return nil
	}
	if _, err := r.runner.Run(ctx, r.Root, "apply", "--3way", "--binary", name); err != nil {
		return fmt.Errorf("%w\nThe shelf %q was kept.", err, shelf.Name)
	}
	return nil
}

// filterPatchFiles keeps only the per-file sections of a shelf
// patch whose file is in files. Sections start at "diff --git ";
// a section belongs to a file when its ---/+++ /rename lines name
// the file's path or original path. Binary sections carry the
// same headers, so they filter the same way.
func filterPatchFiles(patch string, files []FileChange) (string, error) {
	sections := splitPatchSections(patch)
	var kept []string
	matched := map[string]bool{}
	for _, sec := range sections {
		for _, f := range files {
			if patchSectionFor(sec, f) {
				kept = append(kept, sec)
				matched[f.Path] = true
				break
			}
		}
	}
	for _, f := range files {
		if !matched[f.Path] {
			return "", fmt.Errorf("shelf patch has no section for %s — the shelf may be corrupt", f.Path)
		}
	}
	return strings.Join(kept, ""), nil
}

func splitPatchSections(patch string) []string {
	var sections []string
	rest := patch
	for {
		i := strings.Index(rest, "\ndiff --git ")
		if i < 0 {
			sections = append(sections, rest)
			return sections
		}
		sections = append(sections, rest[:i+1])
		rest = rest[i+1:]
	}
}

func patchSectionFor(section string, f FileChange) bool {
	for _, line := range strings.Split(section, "\n") {
		for _, prefix := range []string{"--- a/", "+++ b/", "rename from ", "rename to ", "copy from ", "copy to "} {
			if strings.HasPrefix(line, prefix) {
				p := strings.TrimSpace(strings.TrimPrefix(line, prefix))
				// git quotes unusual paths; shelf paths from
				// numstat are unquoted, so a quoted header
				// simply will not match and the caller errors
				// honestly instead of applying the wrong file.
				if p == f.Path || (f.OrigPath != "" && p == f.OrigPath) {
					return true
				}
			}
		}
		if strings.HasPrefix(line, "@@ ") {
			break
		}
	}
	return false
}

// RenameShelf renames a shelf in place (meta.json rewrite via
// temp file + rename, so a crash cannot truncate the only copy
// of the shelf's index).
func (r *Repo) RenameShelf(ctx context.Context, id, name string) (Shelf, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Shelf{}, errors.New("shelf name cannot be empty")
	}
	shelf, err := r.loadShelf(ctx, id)
	if err != nil {
		return Shelf{}, err
	}
	dir, err := r.shelfDir(ctx, id)
	if err != nil {
		return Shelf{}, err
	}
	shelf.Name = name
	meta, err := json.MarshalIndent(shelf, "", "  ")
	if err != nil {
		return Shelf{}, err
	}
	tmp := filepath.Join(dir, shelfMetaName+".tmp")
	if err := os.WriteFile(tmp, append(meta, '\n'), 0o644); err != nil {
		return Shelf{}, err
	}
	if err := os.Rename(tmp, filepath.Join(dir, shelfMetaName)); err != nil {
		os.Remove(tmp)
		return Shelf{}, err
	}
	return shelf, nil
}
