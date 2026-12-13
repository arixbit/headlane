package git

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Shelve / Unshelve: IntelliJ's patch-based parking of selected
// changes, distinct from stash (which is whole-tree and lives in
// git's reflog). A shelf is a patch against HEAD for tracked
// changes (staged and unstaged together, binary included via
// --binary --full-index) plus verbatim copies of untracked files,
// stored under .git/headlane/shelves/<id>/ — outside the working
// tree and outside repository history, like IntelliJ's
// .idea/shelf. Shelving removes the changes from the tree (the
// Rollback machinery, after the shelf is safely written);
// unshelving applies the patch with git apply --3way, so a moved
// HEAD three-way merges and a real conflict lands as conflict
// markers with unmerged index entries the merge tool can resolve.
// The shelf is kept on any failure, and kept on success too
// unless the user asked to remove it — IntelliJ's default.
//
// Fidelity limits (audit: 浅): git apply --3way also stages what
// it applies, so unshelved tracked changes arrive checked
// (staged) rather than merely present; there is no per-file
// partial unshelve; a shelf is bound to this worktree's .git, not
// shared across clones.

const shelfPatchName = "changes.patch"
const shelfMetaName = "meta.json"

// ShelfFile is one untracked file stored verbatim in a shelf.
type ShelfFile struct {
	Path string      `json:"path"`
	Mode fs.FileMode `json:"mode"`
	// Link is the symlink target, "" for a regular file whose
	// bytes are stored under untracked/<path>.
	Link string `json:"link,omitempty"`
}

// Shelf is one shelved set of changes.
type Shelf struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Created   time.Time    `json:"created"`
	Branch    string       `json:"branch,omitempty"`
	Head      string       `json:"head,omitempty"` // HEAD the patch is against
	Files     []FileChange `json:"files"`          // tracked, from the patch
	Untracked []ShelfFile  `json:"untracked,omitempty"`
}

// Paths is every path unshelving touches (for changelist
// assignment and previews).
func (s Shelf) Paths() []string {
	paths := make([]string, 0, len(s.Files)+len(s.Untracked))
	for _, f := range s.Files {
		paths = append(paths, f.Path)
	}
	for _, f := range s.Untracked {
		paths = append(paths, f.Path)
	}
	return paths
}

func (r *Repo) shelvesDir(ctx context.Context) (string, error) {
	dir, err := r.headlaneDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "shelves"), nil
}

// shelfDir resolves an ID to its directory, refusing anything
// that is not a plain ID (IDs come from ListShelves, never free
// text, but a hand-edited meta must not escape the shelf store).
func (r *Repo) shelfDir(ctx context.Context, id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return "", fmt.Errorf("not a shelf: %q", id)
	}
	dir, err := r.shelvesDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id), nil
}

// ListShelves returns shelves newest first. No shelves is an
// empty list; a corrupt shelf is an error naming it, not a
// silent skip that would hide parked work.
func (r *Repo) ListShelves(ctx context.Context) ([]Shelf, error) {
	dir, err := r.shelvesDir(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var shelves []Shelf
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		shelf, err := r.loadShelf(ctx, e.Name())
		if err != nil {
			return nil, err
		}
		shelves = append(shelves, shelf)
	}
	slices.SortFunc(shelves, func(a, b Shelf) int {
		return b.Created.Compare(a.Created)
	})
	return shelves, nil
}

func (r *Repo) loadShelf(ctx context.Context, id string) (Shelf, error) {
	dir, err := r.shelfDir(ctx, id)
	if err != nil {
		return Shelf{}, err
	}
	data, err := readFileCapped(filepath.Join(dir, shelfMetaName), maxShelfMetaBytes)
	if err != nil {
		return Shelf{}, fmt.Errorf("shelf %s: %w", id, err)
	}
	var shelf Shelf
	if err := json.Unmarshal(data, &shelf); err != nil {
		return Shelf{}, fmt.Errorf("shelf %s is corrupt: %w", id, err)
	}
	shelf.ID = id
	return shelf, nil
}

// ShelfPatch returns the shelf's patch text for preview.
func (r *Repo) ShelfPatch(ctx context.Context, id string) (string, error) {
	dir, err := r.shelfDir(ctx, id)
	if err != nil {
		return "", err
	}
	f, err := os.Open(filepath.Join(dir, shelfPatchName))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	// Preview only: cap the read (batch 6 hardening); a shelf
	// patch past the cap is named, not loaded whole.
	data, err := io.ReadAll(io.LimitReader(f, MaxFileContentBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxFileContentBytes {
		return "", fmt.Errorf("shelf %s patch exceeds the %d-byte preview guard", id, MaxFileContentBytes)
	}
	return string(data), nil
}

// Shelve parks the given changes as a new shelf and removes them
// from the working tree. Tracked changes become a patch against
// HEAD (staged + unstaged, binary, renames, deletions); untracked
// files are copied verbatim (symlinks as links; anything else —
// fifo, socket, nested repository — refuses with the reason
// before anything is touched). Conflicted paths and an operation
// in progress refuse: shelving a conflict is a merge decision.
// The shelf is fully written before the tree is touched; if
// removing the changes then fails, the shelf exists and the error
// says so — work is duplicated, never lost.
func (r *Repo) Shelve(ctx context.Context, name string, changes []Change) (Shelf, error) {
	if len(changes) == 0 {
		return Shelf{}, errors.New("nothing selected to shelve")
	}
	if err := r.guardNoOperation(ctx, "shelve"); err != nil {
		return Shelf{}, err
	}
	seen := map[string]bool{}
	var tracked, untracked []Change
	for _, c := range changes {
		if seen[c.Path] {
			return Shelf{}, fmt.Errorf("cannot shelve %s: it appears twice in the selection (staged deletion and recreated untracked file) — shelve one entry at a time", c.Path)
		}
		seen[c.Path] = true
		if c.Conflicted() {
			return Shelf{}, fmt.Errorf("cannot shelve conflicted file %s — resolve the conflict first", c.Path)
		}
		if c.Untracked() {
			untracked = append(untracked, c)
		} else {
			tracked = append(tracked, c)
		}
	}
	r.refreshHead(ctx)
	if len(tracked) > 0 && r.Head == "" {
		return Shelf{}, errors.New("cannot shelve tracked changes before the first commit: there is no HEAD to patch against — commit first, or shelve untracked files only")
	}

	// Validate untracked copies up front.
	type copyJob struct {
		file ShelfFile
		data []byte
	}
	var copies []copyJob
	for _, c := range untracked {
		full := filepath.Join(r.Root, filepath.FromSlash(c.Path))
		info, err := os.Lstat(full)
		if err != nil {
			return Shelf{}, err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(full)
			if err != nil {
				return Shelf{}, err
			}
			copies = append(copies, copyJob{file: ShelfFile{Path: c.Path, Mode: info.Mode().Perm(), Link: target}})
		case info.Mode().IsRegular():
			data, err := os.ReadFile(full)
			if err != nil {
				return Shelf{}, err
			}
			copies = append(copies, copyJob{file: ShelfFile{Path: c.Path, Mode: info.Mode().Perm()}, data: data})
		default:
			return Shelf{}, fmt.Errorf("cannot shelve %s: not a regular file or symlink (%s)", c.Path, info.Mode().Type())
		}
	}

	var patch []byte
	var files []FileChange
	if len(tracked) > 0 {
		specs := []string{}
		for _, c := range tracked {
			specs = append(specs, c.pathspecs()...)
		}
		args := append([]string{"diff", "HEAD", "--binary", "--full-index", "-M", "--"}, specs...)
		out, err := r.runner.Run(ctx, r.Root, args...)
		if err != nil {
			return Shelf{}, err
		}
		patch = out
		numstatArgs := append([]string{"diff", "HEAD", "-M", "--numstat", "-z", "--"}, specs...)
		numstat, err := r.runner.Run(ctx, r.Root, numstatArgs...)
		if err != nil {
			return Shelf{}, err
		}
		if files, err = ParseNumstat(numstat); err != nil {
			return Shelf{}, err
		}
		if len(patch) == 0 {
			return Shelf{}, errors.New("nothing to shelve: git sees no difference from HEAD for the selected tracked files")
		}
	}

	name = strings.TrimSpace(name)
	if name == "" {
		name = defaultShelfName(r.Branch, changes)
	}
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Shelf{}, err
	}
	shelf := Shelf{
		ID:      time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(raw[:]),
		Name:    name,
		Created: time.Now(),
		Branch:  r.Branch,
		Head:    r.Head,
		Files:   files,
	}
	for _, job := range copies {
		shelf.Untracked = append(shelf.Untracked, job.file)
	}

	shelvesDir, err := r.shelvesDir(ctx)
	if err != nil {
		return Shelf{}, err
	}
	if err := os.MkdirAll(shelvesDir, 0o755); err != nil {
		return Shelf{}, err
	}
	tmpDir, err := os.MkdirTemp(shelvesDir, ".tmp-")
	if err != nil {
		return Shelf{}, err
	}
	defer os.RemoveAll(tmpDir)
	if len(patch) > 0 {
		if err := os.WriteFile(filepath.Join(tmpDir, shelfPatchName), patch, 0o644); err != nil {
			return Shelf{}, err
		}
	}
	for _, job := range copies {
		if job.file.Link != "" {
			continue
		}
		dest, err := shelfCopyPath(tmpDir, job.file.Path)
		if err != nil {
			return Shelf{}, err
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return Shelf{}, err
		}
		if err := os.WriteFile(dest, job.data, 0o644); err != nil {
			return Shelf{}, err
		}
	}
	meta, err := json.MarshalIndent(shelf, "", "  ")
	if err != nil {
		return Shelf{}, err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, shelfMetaName), append(meta, '\n'), 0o644); err != nil {
		return Shelf{}, err
	}
	finalDir := filepath.Join(shelvesDir, shelf.ID)
	if err := os.Rename(tmpDir, finalDir); err != nil {
		return Shelf{}, err
	}

	// The shelf exists; now clear the tree. Rollback is exactly
	// "tracked back to HEAD, staged-new/rename target removed";
	// untracked deletion is explicit here because the copies are
	// already in the shelf.
	if len(tracked) > 0 {
		if _, err := r.Rollback(ctx, tracked, false); err != nil {
			return shelf, fmt.Errorf("shelf %q was created, but removing the shelved changes failed (they are still in the tree): %w", shelf.Name, err)
		}
	}
	if len(untracked) > 0 {
		if _, err := r.Rollback(ctx, untracked, true); err != nil {
			return shelf, fmt.Errorf("shelf %q was created, but removing the shelved untracked files failed: %w", shelf.Name, err)
		}
	}
	return shelf, nil
}

func defaultShelfName(branch string, changes []Change) string {
	if branch != "" {
		return fmt.Sprintf("Changes on %s (%d file(s))", branch, len(changes))
	}
	return fmt.Sprintf("Shelved changes (%d file(s))", len(changes))
}

// shelfCopyPath maps a repo-relative path into a shelf directory,
// refusing escapes.
func shelfCopyPath(shelfDir, path string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(path))
	if clean == "." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return "", fmt.Errorf("unsafe path in shelf: %q", path)
	}
	return filepath.Join(shelfDir, "untracked", clean), nil
}

// Unshelve applies a shelf to the current tree. The patch goes
// through git apply --3way: clean when the tree matches, a
// three-way merge when HEAD moved, conflict markers + unmerged
// entries when both sides changed the same lines — in every
// failure case the shelf is kept and git's error returns
// verbatim. Untracked copies are pre-checked: a different file
// already at the target refuses the whole unshelve before
// anything is applied. On success the shelf is removed only when
// removeAfter is set.
func (r *Repo) Unshelve(ctx context.Context, id string, removeAfter bool) (Shelf, error) {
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
	// Pre-check untracked targets so a refusal is atomic.
	for _, f := range shelf.Untracked {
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
	if len(shelf.Files) > 0 {
		patchPath := filepath.Join(dir, shelfPatchName)
		if _, err := os.Stat(patchPath); err != nil {
			return shelf, fmt.Errorf("shelf %q is missing its patch: %w", shelf.Name, err)
		}
		if _, err := r.runner.Run(ctx, r.Root, "apply", "--3way", "--binary", patchPath); err != nil {
			return shelf, fmt.Errorf("%w\nThe shelf %q was kept.", err, shelf.Name)
		}
	}
	for _, f := range shelf.Untracked {
		if err := r.restoreShelfCopy(dir, f); err != nil {
			return shelf, fmt.Errorf("the patch from shelf %q applied, but restoring untracked %s failed: %w\nThe shelf was kept.", shelf.Name, f.Path, err)
		}
	}
	if removeAfter {
		if err := os.RemoveAll(dir); err != nil {
			return shelf, fmt.Errorf("unshelved %q, but removing the shelf failed: %w", shelf.Name, err)
		}
	}
	return shelf, nil
}

func (r *Repo) shelfCopyMatches(shelfDir string, f ShelfFile, full string, info fs.FileInfo) (bool, error) {
	if f.Link != "" {
		if info.Mode()&fs.ModeSymlink == 0 {
			return false, nil
		}
		target, err := os.Readlink(full)
		return err == nil && target == f.Link, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	stored, err := shelfCopyPath(shelfDir, f.Path)
	if err != nil {
		return false, err
	}
	want, err := os.ReadFile(stored)
	if err != nil {
		return false, err
	}
	got, err := os.ReadFile(full)
	if err != nil {
		return false, err
	}
	return bytes.Equal(want, got), nil
}

func (r *Repo) restoreShelfCopy(shelfDir string, f ShelfFile) error {
	full := filepath.Join(r.Root, filepath.FromSlash(f.Path))
	if _, err := os.Lstat(full); err == nil {
		return nil // identical copy already there (pre-checked)
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if f.Link != "" {
		return os.Symlink(f.Link, full)
	}
	stored, err := shelfCopyPath(shelfDir, f.Path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(stored)
	if err != nil {
		return err
	}
	mode := f.Mode.Perm()
	if mode == 0 {
		mode = 0o644
	}
	return os.WriteFile(full, data, mode)
}

// DeleteShelf removes a shelf. The caller confirms first: unlike
// a dropped stash there is no reflog behind a shelf.
func (r *Repo) DeleteShelf(ctx context.Context, id string) error {
	dir, err := r.shelfDir(ctx, id)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("not a shelf: %q", id)
	}
	return os.RemoveAll(dir)
}
