package git

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Changelists: IntelliJ's named groups of uncommitted changes,
// each committable on its own. In IntelliJ they are IDE-side
// bookkeeping over the working tree — there is no staging area in
// the default model. Headlane's model is the index (checked =
// staged, partial staging included), so a changelist here groups
// changed files, and committing a changelist commits its checked
// (staged) files only, leaving other lists' staged work staged.
// That is an honest subset, marked 浅 in the parity audit: a
// file's staged and unstaged parts cannot live in different
// lists, and an unchecked file in the active list is not
// committed even though IntelliJ would take it.
//
// State lives in .git/headlane/changelists.json — per worktree,
// never in the working tree, so it cannot be committed by
// accident and does not pollute status. Assignments are by path;
// a path that stops being changed drops out (Reconcile), and a
// newly changed path lands in the active list, as in IntelliJ.

// DefaultChangelistID is the always-present first list.
const DefaultChangelistID = "default"

// Changelist is one named group with its commit-message draft.
type Changelist struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Message string `json:"message,omitempty"` // draft, per list
}

// ChangelistState is the persisted grouping for one worktree.
type ChangelistState struct {
	Version     int               `json:"version"`
	ActiveID    string            `json:"activeId"`
	Lists       []Changelist      `json:"lists"`
	Assignments map[string]string `json:"assignments"` // path -> list ID
}

// DefaultChangelistState is a fresh state: one Default list, active.
func DefaultChangelistState() ChangelistState {
	return ChangelistState{
		Version:     1,
		ActiveID:    DefaultChangelistID,
		Lists:       []Changelist{{ID: DefaultChangelistID, Name: "Default"}},
		Assignments: map[string]string{},
	}
}

// gitDir resolves the worktree's git directory (per-worktree, so
// linked worktrees keep separate changelists and shelves).
func (r *Repo) gitDir(ctx context.Context) (string, error) {
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		// Older git without --absolute-git-dir.
		out, err = r.runner.Run(ctx, r.Root, "rev-parse", "--git-dir")
		if err != nil {
			return "", err
		}
		p := strings.TrimSpace(string(out))
		if !filepath.IsAbs(p) {
			p = filepath.Join(r.Root, p)
		}
		return filepath.Clean(p), nil
	}
	return strings.TrimSpace(string(out)), nil
}

// headlaneDir is .git/headlane, created on demand by writers.
func (r *Repo) headlaneDir(ctx context.Context) (string, error) {
	dir, err := r.gitDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "headlane"), nil
}

func (r *Repo) changelistFile(ctx context.Context) (string, error) {
	dir, err := r.headlaneDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "changelists.json"), nil
}

// LoadChangelists reads the persisted state. A missing file is a
// fresh Default state, not an error. A corrupt or oversize
// (over maxChangelistBytes) file returns the Default state plus
// the error, so the UI can say so instead of silently discarding
// the user's grouping — and a later save is then the user's
// explicit act.
func (r *Repo) LoadChangelists(ctx context.Context) (ChangelistState, error) {
	file, err := r.changelistFile(ctx)
	if err != nil {
		return DefaultChangelistState(), err
	}
	data, err := readFileCapped(file, maxChangelistBytes)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultChangelistState(), nil
	}
	if err != nil {
		if errors.Is(err, ErrFileTooLarge) {
			return DefaultChangelistState(),
				fmt.Errorf("changelists file %s %w; starting from Default — saving will overwrite it", file, err)
		}
		return DefaultChangelistState(), err
	}
	var state ChangelistState
	if err := json.Unmarshal(data, &state); err != nil {
		return DefaultChangelistState(),
			fmt.Errorf("changelists file %s is corrupt (%v); starting from Default — saving will overwrite it", file, err)
	}
	state.normalize()
	return state, nil
}

// SaveChangelists persists state atomically (temp file + rename in
// the same directory), so a crash mid-write cannot truncate it.
func (r *Repo) SaveChangelists(ctx context.Context, state ChangelistState) error {
	file, err := r.changelistFile(ctx)
	if err != nil {
		return err
	}
	state.normalize()
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "changelists-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, file)
}

// normalize repairs invariants a hand-edited or older file might
// break: Default exists, IDs unique, ActiveID valid, assignments
// point at real lists.
func (s *ChangelistState) normalize() {
	if s.Version == 0 {
		s.Version = 1
	}
	seen := map[string]bool{}
	lists := s.Lists[:0]
	for _, l := range s.Lists {
		if l.ID == "" || seen[l.ID] {
			continue
		}
		seen[l.ID] = true
		if strings.TrimSpace(l.Name) == "" {
			l.Name = l.ID
		}
		lists = append(lists, l)
	}
	s.Lists = lists
	if !seen[DefaultChangelistID] {
		s.Lists = append([]Changelist{{ID: DefaultChangelistID, Name: "Default"}}, s.Lists...)
		seen[DefaultChangelistID] = true
	}
	if !seen[s.ActiveID] {
		s.ActiveID = DefaultChangelistID
	}
	if s.Assignments == nil {
		s.Assignments = map[string]string{}
	}
	for path, id := range s.Assignments {
		if !seen[id] {
			s.Assignments[path] = DefaultChangelistID
		}
	}
}

// Active returns the active list (Default when state is broken).
func (s ChangelistState) Active() Changelist {
	for _, l := range s.Lists {
		if l.ID == s.ActiveID {
			return l
		}
	}
	return Changelist{ID: DefaultChangelistID, Name: "Default"}
}

// List returns the list with id, or false.
func (s ChangelistState) List(id string) (Changelist, bool) {
	for _, l := range s.Lists {
		if l.ID == id {
			return l, true
		}
	}
	return Changelist{}, false
}

// ListOf is the list a path belongs to; unassigned paths belong to
// the active list (Reconcile records that explicitly).
func (s ChangelistState) ListOf(path string) string {
	if id, ok := s.Assignments[path]; ok {
		if _, exists := s.List(id); exists {
			return id
		}
	}
	return s.ActiveID
}

func validChangelistName(s ChangelistState, name, exceptID string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("changelist name is empty")
	}
	for _, l := range s.Lists {
		if l.ID != exceptID && strings.EqualFold(l.Name, name) {
			return fmt.Errorf("a changelist named %q already exists", l.Name)
		}
	}
	return nil
}

// Create adds a list and returns it. It does not become active;
// IntelliJ asks, Headlane's dialog has the checkbox.
func (s *ChangelistState) Create(name string) (Changelist, error) {
	if err := validChangelistName(*s, name, ""); err != nil {
		return Changelist{}, err
	}
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Changelist{}, err
	}
	list := Changelist{
		ID:   "cl-" + hex.EncodeToString(raw[:]),
		Name: strings.TrimSpace(name),
	}
	s.Lists = append(s.Lists, list)
	return list, nil
}

// Rename renames a list (Default included, as in IntelliJ).
func (s *ChangelistState) Rename(id, name string) error {
	if err := validChangelistName(*s, name, id); err != nil {
		return err
	}
	for i := range s.Lists {
		if s.Lists[i].ID == id {
			s.Lists[i].Name = strings.TrimSpace(name)
			return nil
		}
	}
	return fmt.Errorf("no such changelist: %s", id)
}

// Delete removes a list; its files fall back to Default and the
// active list falls back to Default when it was deleted. Default
// itself cannot be deleted — something must catch new changes.
func (s *ChangelistState) Delete(id string) error {
	if id == DefaultChangelistID {
		return errors.New("the Default changelist cannot be deleted")
	}
	found := false
	lists := s.Lists[:0]
	for _, l := range s.Lists {
		if l.ID == id {
			found = true
			continue
		}
		lists = append(lists, l)
	}
	if !found {
		return fmt.Errorf("no such changelist: %s", id)
	}
	s.Lists = lists
	for path, assigned := range s.Assignments {
		if assigned == id {
			s.Assignments[path] = DefaultChangelistID
		}
	}
	if s.ActiveID == id {
		s.ActiveID = DefaultChangelistID
	}
	return nil
}

// SetActive makes id the active list: new changes land there and
// Commit takes its checked files.
func (s *ChangelistState) SetActive(id string) error {
	if _, ok := s.List(id); !ok {
		return fmt.Errorf("no such changelist: %s", id)
	}
	s.ActiveID = id
	return nil
}

// SetMessage stores a list's commit-message draft.
func (s *ChangelistState) SetMessage(id, message string) {
	for i := range s.Lists {
		if s.Lists[i].ID == id {
			s.Lists[i].Message = message
			return
		}
	}
}

// Assign moves paths to a list.
func (s *ChangelistState) Assign(paths []string, id string) error {
	if _, ok := s.List(id); !ok {
		return fmt.Errorf("no such changelist: %s", id)
	}
	if s.Assignments == nil {
		s.Assignments = map[string]string{}
	}
	for _, p := range paths {
		s.Assignments[p] = id
	}
	return nil
}

// Reconcile folds the current status into the assignments: newly
// changed paths join the active list, vanished paths drop out, a
// rename carries its original's list. Reports whether anything
// changed (and so is worth saving).
func (s *ChangelistState) Reconcile(changes []Change) bool {
	changed := false
	present := make(map[string]bool, len(changes))
	for _, c := range changes {
		present[c.Path] = true
		if _, ok := s.Assignments[c.Path]; !ok {
			if c.OrigPath != "" {
				if id, ok := s.Assignments[c.OrigPath]; ok {
					s.Assignments[c.Path] = id
					changed = true
					continue
				}
			}
			s.Assignments[c.Path] = s.ActiveID
			changed = true
		}
	}
	for path := range s.Assignments {
		if !present[path] {
			delete(s.Assignments, path)
			changed = true
		}
	}
	return changed
}

// PathsIn returns the changed paths belonging to a list, in status
// order.
func (s ChangelistState) PathsIn(id string, changes []Change) []string {
	var paths []string
	for _, c := range changes {
		if s.ListOf(c.Path) == id {
			paths = append(paths, c.Path)
		}
	}
	return paths
}

// CommitScoped commits the staged changes whose paths are in
// include (the active changelist's checked files) and nothing
// else: staged work in other lists stays staged, unstaged work —
// including further edits to a partially staged file in scope —
// stays in the tree. With nothing staged outside include it is
// exactly Commit. Otherwise the commit is made through a
// temporary copy of the index with the out-of-scope paths
// unstaged in the copy only, so the real index is never touched
// by the scoping (a failing hook leaves it byte-identical), and
// partial staging survives because the copy carries the staged
// blobs. The temp index lives in the git directory so a split
// index's sharedindex link still resolves.
func (r *Repo) CommitScoped(ctx context.Context, message string, include []string) (string, error) {
	return r.CommitScopedWithOptions(ctx, message, include, CommitOptions{})
}

// CommitScopedWithOptions is CommitScoped with commit options.
// Amend folds only the in-scope staged changes into HEAD (the
// temp index carries the scoping, partial staging included);
// with nothing in scope staged it is a message-only amend and
// other lists' staged work stays staged. The temp-index path
// refuses mid-operation commits, amend included.
func (r *Repo) CommitScopedWithOptions(ctx context.Context, message string,
	include []string, opts CommitOptions) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", ErrEmptyMessage
	}
	if err := opts.Validate(); err != nil {
		return "", err
	}
	if opts.Amend {
		if err := r.guardNoOperation(ctx, "amend"); err != nil {
			return "", err
		}
		r.refreshHead(ctx)
		if r.Head == "" {
			return "", errors.New("nothing to amend: this repository has no commits yet")
		}
	}
	staged, err := r.StagedFiles(ctx)
	if err != nil {
		return "", err
	}
	inScope := make(map[string]bool, len(include))
	for _, p := range include {
		inScope[p] = true
	}
	// A staged rename is one change with two paths; the staged
	// list names the new one, but unstaging it alone in the temp
	// index would leave the original's deletion staged — half a
	// rename in the commit. Expand scope and exclusion to both.
	changes, err := r.Status(ctx)
	if err != nil {
		return "", err
	}
	renameOrig := map[string]string{}
	for _, c := range changes {
		if c.OrigPath != "" {
			renameOrig[c.Path] = c.OrigPath
			if inScope[c.Path] {
				inScope[c.OrigPath] = true
			}
		}
	}
	var others []string
	scoped := 0
	for _, f := range staged {
		if inScope[f] {
			scoped++
		} else {
			others = append(others, f)
		}
	}
	if scoped == 0 && !opts.Amend {
		return "", ErrNothingStaged
	}
	if len(others) == 0 {
		return r.CommitWithOptions(ctx, message, opts)
	}
	if op, err := r.OperationState(ctx); err != nil {
		return "", err
	} else if op != OpNone {
		// A merge commit through a temp index would still read
		// MERGE_HEAD from the git dir, but which tree is "the"
		// resolution is exactly what the user is deciding;
		// refuse rather than guess.
		return "", fmt.Errorf("cannot commit one changelist while a %s is in progress — finish it, or commit everything checked", op)
	}

	gitDir, err := r.gitDir(ctx)
	if err != nil {
		return "", err
	}
	indexOut, err := r.runner.Run(ctx, r.Root, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	indexPath := strings.TrimSpace(string(indexOut))
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(r.Root, indexPath)
	}
	indexData, err := os.ReadFile(indexPath)
	if err != nil {
		return "", fmt.Errorf("reading the index for a changelist commit: %w", err)
	}
	tmpIndex := filepath.Join(gitDir,
		fmt.Sprintf("headlane-index-%d-%d", os.Getpid(), time.Now().UnixNano()))
	if err := os.WriteFile(tmpIndex, indexData, 0o600); err != nil {
		return "", err
	}
	defer os.Remove(tmpIndex)
	defer os.Remove(tmpIndex + ".lock")
	env := []string{"GIT_INDEX_FILE=" + tmpIndex}

	// Unstage the out-of-scope paths in the copy. With no HEAD
	// yet restore --staged cannot resolve it; rm --cached is the
	// same "back to untracked" the real Unstage uses.
	r.refreshHead(ctx)
	unstage := []string{"restore", "--staged", "--"}
	if r.Head == "" {
		unstage = []string{"rm", "--cached", "-r", "--ignore-unmatch", "--"}
	}
	for _, p := range others {
		unstage = append(unstage, literal(p))
		if orig, ok := renameOrig[p]; ok {
			unstage = append(unstage, literal(orig))
		}
	}
	if _, err := r.runEnv(ctx, env, unstage...); err != nil {
		return "", err
	}
	if _, err := r.runEnv(ctx, env, opts.args(message)...); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("committed, but reading HEAD failed: %w", err)
	}
	r.Head = strings.TrimSpace(string(out))
	// The real index still holds the in-scope paths as staged;
	// their staged content is now HEAD, so status reads them as
	// clean or as their remaining unstaged edits — no cleanup
	// needed, and other lists' staged entries are untouched.
	return r.Head, nil
}

// SortedLists is Lists with Default first, then creation order —
// the panel's group order. (Lists already keep that order; this
// guards a hand-edited file.)
func (s ChangelistState) SortedLists() []Changelist {
	lists := slices.Clone(s.Lists)
	slices.SortStableFunc(lists, func(a, b Changelist) int {
		if a.ID == DefaultChangelistID {
			return -1
		}
		if b.ID == DefaultChangelistID {
			return 1
		}
		return 0
	})
	return lists
}
