// Package config is Headlane's persisted user settings: the
// Update Project method and the protected-branch list, the two
// settings IntelliJ/Rebased keep for Git operations. Settings are
// a small JSON file the user can read and edit by hand, so loading
// is forgiving: a missing file, corrupt JSON, or invalid values
// all yield usable defaults instead of an error the UI would have
// to block on. Saving is atomic (temp file + rename in the same
// directory), so a crash mid-write never leaves a torn file.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Update methods, matching git.UpdateMethod's values. They are
// plain strings here so the settings file stays readable and this
// package does not depend on the git engine.
const (
	UpdateMerge  = "merge"
	UpdateRebase = "rebase"
)

// RecentProject is one entry of the recent-projects list the
// welcome screen and File > Open Recent show, IntelliJ shape:
// display name, repository root path, and when it was last
// opened (Unix seconds). A path that no longer exists stays in
// the list, marked missing by the UI, until the user removes it —
// IntelliJ greys such entries rather than silently forgetting a
// project on an unmounted volume.
type RecentProject struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	LastOpened int64  `json:"lastOpened"`
}

// MaxRecents bounds the recent-projects list.
const MaxRecents = 12

// WindowState is the remembered window/layout/session shape,
// restored on the next launch as IntelliJ restores a project's
// frame: window size in pixels, the left column width in pixels
// and the split percentages (0–100, matching the UI signals:
// left split, right pane, Changes-over-details), the active tab,
// the selected commit hash, and the repository that was open.
// Zero/empty fields mean "not remembered" and fall back to the
// defaults; Normalized clamps out-of-range values and drops a
// wholly empty state.
type WindowState struct {
	Width          int     `json:"width,omitempty"`
	Height         int     `json:"height,omitempty"`
	LeftWidth      float32 `json:"leftWidth,omitempty"`
	LeftSplit      float32 `json:"leftSplit,omitempty"`
	RightPct       float32 `json:"rightPct,omitempty"`
	DetailPct      float32 `json:"detailPct,omitempty"`
	Tab            string  `json:"tab,omitempty"`
	SelectedCommit string  `json:"selectedCommit,omitempty"`
	RepoPath       string  `json:"repoPath,omitempty"`
}

// Settings is the persisted configuration. UpdateMethod is
// UpdateMerge or UpdateRebase. ProtectedBranches names branches
// that destructive operations (force push, delete, reset, rebase
// of the branch itself) must refuse or confirm extra hard, as in
// IntelliJ: each entry is an exact branch name or a glob pattern
// containing * or ? (see IsProtected). RecentProjects is most
// recent first.
type Settings struct {
	UpdateMethod      string          `json:"updateMethod"`
	ProtectedBranches []string        `json:"protectedBranches"`
	RecentProjects    []RecentProject `json:"recentProjects"`
	// Commit options IntelliJ remembers between commits: the
	// sign-off toggle, an author override, and the signing
	// override ("" = git config decides, "on", "off"). Amend
	// and skip-hooks are deliberately absent — they are
	// per-commit decisions, never remembered.
	CommitSignOff     bool   `json:"commitSignOff,omitempty"`
	CommitAuthorName  string `json:"commitAuthorName,omitempty"`
	CommitAuthorEmail string `json:"commitAuthorEmail,omitempty"`
	CommitSigning     string `json:"commitSigning,omitempty"`
	// Diff viewer options, remembered as IntelliJ remembers
	// them: side-by-side vs unified, intra-line highlight
	// granularity ("word", "char", "none"), whitespace mode
	// ("", "ignore-all" = git -w, "ignore-blank" = git -b),
	// soft wrap, and unchanged-context expansion.
	DiffSplit      bool   `json:"diffSplit,omitempty"`
	DiffInline     string `json:"diffInline,omitempty"`
	DiffWhitespace string `json:"diffWhitespace,omitempty"`
	DiffWrap       bool   `json:"diffWrap,omitempty"`
	DiffExpandAll  bool   `json:"diffExpandAll,omitempty"`
	// ExternalDiffCommand is the user's external diff tool
	// command (e.g. "code --diff {local} {remote}"), "" when
	// none is configured. It is the user's own command, run
	// without a shell; see git.LaunchExternalDiff.
	ExternalDiffCommand string `json:"externalDiffCommand,omitempty"`
	// FavouriteBranches are the starred branches of the Branches
	// popup, per repository (IntelliJ favourites are per project):
	// repository root path -> branch names in the order starred.
	// A branch that no longer exists simply does not show; the
	// entry stays so recreating the branch restores its star.
	FavouriteBranches map[string][]string `json:"favouriteBranches,omitempty"`
	// BranchGroupByPrefix groups the Branches popup's local
	// branches under their prefix before the first '/'
	// (feature/, bugfix/, …), IntelliJ's grouping toggle.
	BranchGroupByPrefix bool `json:"branchGroupByPrefix,omitempty"`
	// Window is the remembered window/layout state, nil when
	// nothing has been recorded yet.
	Window *WindowState `json:"windowState,omitempty"`
}

// Default is the settings a fresh install starts with: update by
// merge (IntelliJ's default), no protected branches, no recents.
func Default() Settings {
	return Settings{
		UpdateMethod:      UpdateMerge,
		ProtectedBranches: []string{},
		RecentProjects:    []RecentProject{},
		DiffInline:        "word",
	}
}

// Path is the settings file location:
// os.UserConfigDir()/headlane/settings.json —
// ~/Library/Application Support/headlane/settings.json on macOS,
// $XDG_CONFIG_HOME/headlane/settings.json (or ~/.config/…) on
// Linux, %AppData%\headlane\settings.json on Windows.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config: locate user config dir: %w", err)
	}
	return filepath.Join(dir, "headlane", "settings.json"), nil
}

// Load reads the settings from Path. See LoadFrom for the
// missing/corrupt contract.
func Load() (Settings, error) {
	path, err := Path()
	if err != nil {
		return Default(), err
	}
	return LoadFrom(path)
}

// LoadFrom reads settings from path. A missing file, corrupt
// JSON, or invalid values return Default (normalized where
// partially valid) with a nil error: settings must never stop the
// app from opening, and the next Save rewrites the file cleanly.
// Only an unexpected I/O failure (e.g. permission denied) returns
// a non-nil error, and even then the returned Settings are the
// usable defaults, so callers may ignore the error and proceed.
func LoadFrom(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Default(), fmt.Errorf("config: read %s: %w", path, err)
	}
	var settings Settings
	if err := json.Unmarshal(data, &settings); err != nil {
		return Default(), nil
	}
	return settings.Normalized(), nil
}

// Save writes the settings to Path, creating the directory if
// needed. See SaveTo for the atomicity contract.
func (s Settings) Save() error {
	path, err := Path()
	if err != nil {
		return err
	}
	return s.SaveTo(path)
}

// SaveTo writes the normalized settings to path atomically: the
// JSON goes to a temp file in the same directory, is fsynced,
// then renamed over path, so readers see either the old file or
// the new one, never a partial write. Parent directories are
// created (0755); the file is 0644.
func (s Settings) SaveTo(path string) error {
	data, err := json.MarshalIndent(s.Normalized(), "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode settings: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("config: create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("config: create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	// Clean up the temp file on any failure; after a successful
	// rename this removes nothing (the name no longer exists).
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("config: write %s: %w", tmpName, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("config: chmod %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("config: sync %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("config: close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("config: rename %s to %s: %w", tmpName, path, err)
	}
	return nil
}

// Normalized returns the settings with every value cleaned the
// way Load and Save apply it: the update method is trimmed,
// lower-cased, and anything other than "rebase" becomes "merge";
// protected branches are trimmed, empties dropped, and duplicates
// removed keeping first occurrence order. ProtectedBranches is
// never nil afterwards, so the JSON form is [] rather than null.
func (s Settings) Normalized() Settings {
	method := strings.ToLower(strings.TrimSpace(s.UpdateMethod))
	if method != UpdateRebase {
		method = UpdateMerge
	}
	protected := make([]string, 0, len(s.ProtectedBranches))
	seen := make(map[string]bool, len(s.ProtectedBranches))
	for _, branch := range s.ProtectedBranches {
		branch = strings.TrimSpace(branch)
		if branch == "" || seen[branch] {
			continue
		}
		seen[branch] = true
		protected = append(protected, branch)
	}
	recents := make([]RecentProject, 0, len(s.RecentProjects))
	seenPath := make(map[string]bool, len(s.RecentProjects))
	for _, r := range s.RecentProjects {
		r.Path = strings.TrimSpace(r.Path)
		r.Name = strings.TrimSpace(r.Name)
		if r.Path == "" || seenPath[r.Path] {
			continue
		}
		if r.Name == "" {
			r.Name = filepath.Base(r.Path)
		}
		seenPath[r.Path] = true
		recents = append(recents, r)
		if len(recents) == MaxRecents {
			break
		}
	}
	signing := strings.ToLower(strings.TrimSpace(s.CommitSigning))
	if signing != "on" && signing != "off" {
		signing = ""
	}
	inline := strings.ToLower(strings.TrimSpace(s.DiffInline))
	if inline != "char" && inline != "none" {
		inline = "word"
	}
	whitespace := strings.ToLower(strings.TrimSpace(s.DiffWhitespace))
	if whitespace != "ignore-all" && whitespace != "ignore-blank" {
		whitespace = ""
	}
	var favourites map[string][]string
	for repo, names := range s.FavouriteBranches {
		repo = strings.TrimSpace(repo)
		if repo == "" {
			continue
		}
		kept := make([]string, 0, len(names))
		seenName := make(map[string]bool, len(names))
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" || seenName[name] {
				continue
			}
			seenName[name] = true
			kept = append(kept, name)
		}
		if len(kept) == 0 {
			continue
		}
		if favourites == nil {
			favourites = make(map[string][]string)
		}
		// Two keys differing only by surrounding space merge.
		for _, name := range kept {
			if !containsString(favourites[repo], name) {
				favourites[repo] = append(favourites[repo], name)
			}
		}
	}
	return Settings{
		UpdateMethod: method, ProtectedBranches: protected,
		RecentProjects:    recents,
		CommitSignOff:     s.CommitSignOff,
		CommitAuthorName:  strings.TrimSpace(s.CommitAuthorName),
		CommitAuthorEmail: strings.TrimSpace(s.CommitAuthorEmail),
		CommitSigning:     signing,
		DiffSplit:         s.DiffSplit,
		DiffInline:        inline,
		DiffWhitespace:    whitespace,
		DiffWrap:          s.DiffWrap,
		DiffExpandAll:     s.DiffExpandAll,
		// Trimmed only: the command's inner spacing and quoting
		// are the user's, parsed by git.SplitDiffCommand.
		ExternalDiffCommand: strings.TrimSpace(s.ExternalDiffCommand),
		FavouriteBranches:   favourites,
		BranchGroupByPrefix: s.BranchGroupByPrefix,
		Window:              s.Window.normalized(),
	}
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// normalized clamps a remembered window state to sane bounds: a
// hand-edited or stale file must never restore a 10px window, a
// split pushed entirely off-screen, or a NaN percentage. Zero
// stays zero ("not remembered"); a wholly empty state is nil.
func (w *WindowState) normalized() *WindowState {
	if w == nil {
		return nil
	}
	out := &WindowState{
		Width:          clampInt(w.Width, 480, 20000),
		Height:         clampInt(w.Height, 320, 20000),
		LeftWidth:      clampFloat(w.LeftWidth, 160, 4000),
		LeftSplit:      clampFloat(w.LeftSplit, 5, 95),
		RightPct:       clampFloat(w.RightPct, 5, 95),
		DetailPct:      clampFloat(w.DetailPct, 5, 95),
		Tab:            strings.TrimSpace(w.Tab),
		SelectedCommit: strings.TrimSpace(w.SelectedCommit),
		RepoPath:       strings.TrimSpace(w.RepoPath),
	}
	if *out == (WindowState{}) {
		return nil
	}
	return out
}

// clampInt keeps 0 as 0 and clamps any other value into [lo, hi];
// negatives become 0 (unset rather than a tiny window).
func clampInt(v, lo, hi int) int {
	if v <= 0 {
		return 0
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// clampFloat is clampInt for layout floats; NaN/Inf become 0.
func clampFloat(v, lo, hi float32) float32 {
	if v <= 0 || math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		return 0
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Favourites returns the starred branch names for repo (the
// repository root path), in the order they were starred. The
// result is a copy; nil when the repo has none.
func (s Settings) Favourites(repo string) []string {
	names := s.FavouriteBranches[strings.TrimSpace(repo)]
	if len(names) == 0 {
		return nil
	}
	return append([]string(nil), names...)
}

// ToggleFavourite stars name for repo, or unstars it when already
// starred, and reports whether it is starred afterwards. Empty
// repo or name is a no-op reporting false. Unstarring the last
// favourite of a repo drops the repo entry entirely.
func (s *Settings) ToggleFavourite(repo, name string) bool {
	repo = strings.TrimSpace(repo)
	name = strings.TrimSpace(name)
	if repo == "" || name == "" {
		return false
	}
	if s.FavouriteBranches == nil {
		s.FavouriteBranches = make(map[string][]string)
	}
	names := s.FavouriteBranches[repo]
	for i, existing := range names {
		if existing == name {
			names = append(names[:i], names[i+1:]...)
			if len(names) == 0 {
				delete(s.FavouriteBranches, repo)
			} else {
				s.FavouriteBranches[repo] = names
			}
			if len(s.FavouriteBranches) == 0 {
				s.FavouriteBranches = nil
			}
			return false
		}
	}
	s.FavouriteBranches[repo] = append(names, name)
	return true
}

// TouchRecent records path as the most recently opened project,
// moving an existing entry to the front instead of duplicating
// it, and trims the list to MaxRecents. now is Unix seconds.
func (s *Settings) TouchRecent(path, name string, now int64) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if name = strings.TrimSpace(name); name == "" {
		name = filepath.Base(path)
	}
	kept := s.RecentProjects[:0]
	for _, r := range s.RecentProjects {
		if r.Path != path {
			kept = append(kept, r)
		}
	}
	s.RecentProjects = append(
		[]RecentProject{{Name: name, Path: path, LastOpened: now}}, kept...)
	*s = s.Normalized()
}

// RemoveRecent drops path from the recent-projects list (the
// welcome screen's remove action and File > Open Recent's
// per-entry removal). Removing an absent path is a no-op.
func (s *Settings) RemoveRecent(path string) {
	kept := s.RecentProjects[:0]
	for _, r := range s.RecentProjects {
		if r.Path != path {
			kept = append(kept, r)
		}
	}
	s.RecentProjects = kept
	*s = s.Normalized()
}

// IsProtected reports whether branch is protected: an exact match
// against a ProtectedBranches entry, or a glob match for entries
// containing * or ? (IntelliJ's protected-branch patterns), via
// path.Match. Note path.Match's * and ? do not cross '/': the
// pattern "release/*" protects release/1.0, while "*" alone does
// not protect feature/x. A pattern path.Match rejects (e.g. an
// unclosed '[') simply never glob-matches; it can still match a
// branch of exactly that name.
func (s Settings) IsProtected(branch string) bool {
	for _, pattern := range s.ProtectedBranches {
		if pattern == branch {
			return true
		}
		if strings.ContainsAny(pattern, "*?") {
			if matched, err := path.Match(pattern, branch); err == nil && matched {
				return true
			}
		}
	}
	return false
}
