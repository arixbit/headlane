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
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Update methods, matching git.UpdateMethod's values. They are
// plain strings here so the settings file stays readable and this
// package does not depend on the git engine.
const (
	UpdateMerge  = "merge"
	UpdateRebase = "rebase"
)

// Presentation setting values (Settings.BranchSort, DateFormat,
// AuthorDisplay, Language). The empty string is always the
// default and always means the behaviour Headlane had before
// these settings existed: branches in the order the caller
// supplied (recent first), absolute dates, author name only,
// English. Normalized maps anything unrecognised back to "".
const (
	// BranchSortIntelliSort is numeric-aware, case-insensitive
	// natural ordering; BranchSortName is plain string order.
	BranchSortIntelliSort = "intellisort"
	BranchSortName        = "name"

	// DateRelative renders "3h ago" style ages; DateAbsolute
	// (and "") renders "2006-01-02 15:04" local time.
	DateRelative = "relative"
	DateAbsolute = "absolute"

	// AuthorEmail shows the email alone; AuthorNameEmail shows
	// "Name <email>". "" shows the name alone.
	AuthorEmail     = "email"
	AuthorNameEmail = "name-email"

	// LanguageEN and LanguageZhCN are the UI languages; ""
	// means English, as does LanguageEN spelled out.
	LanguageEN   = "en"
	LanguageZhCN = "zh-CN"

	// Theme values. "" is the long-standing default (dark);
	// ThemeSystem follows the OS appearance where MyGo supports
	// it (Context.SetThemes in beta.11).
	ThemeDark   = "dark"
	ThemeLight  = "light"
	ThemeSystem = "system"
)

// MaxAutoFetchMinutes bounds Settings.AutoFetchMinutes (one day).
// Zero disables auto-fetch; Normalized clamps into [0, max].
const MaxAutoFetchMinutes = 1440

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
	// Rebased-structure frame state (2026-12-13): which left
	// tool window is open ("commit", "project", "both", "none" =
	// collapsed; "" = never recorded, the UI picks Commit),
	// the editor tabs and the active one, the Log Branches
	// pane, and the Commit panel's group-by-directory toggle.
	// Tabs belong to RepoPath and restore only for it.
	LeftTool         string           `json:"leftTool,omitempty"`
	EditorTabs       []EditorTabState `json:"editorTabs,omitempty"`
	ActiveTab        string           `json:"activeTab,omitempty"`
	BranchesPane     string           `json:"branchesPane,omitempty"` // "show"/"hide"
	BranchesWidth    float32          `json:"branchesWidth,omitempty"`
	CommitGroupByDir bool             `json:"commitGroupByDir,omitempty"`
}

// EditorTabState is one remembered editor tab. Kind is "log",
// "working-diff", "commit-diff", "compare", "file" or "merge";
// the remaining fields are that kind's parameters (path, commit
// hash, revision, compare ref/name, file-view mode, diff side).
// Preview tabs restore as preview. The Log tab is permanent in
// the UI and may be absent here.
type EditorTabState struct {
	Kind    string `json:"kind"`
	Path    string `json:"path,omitempty"`
	Hash    string `json:"hash,omitempty"`
	Rev     string `json:"rev,omitempty"`
	Ref     string `json:"ref,omitempty"`
	Name    string `json:"name,omitempty"`
	Mode    int    `json:"mode,omitempty"`
	Preview bool   `json:"preview,omitempty"`
}

// MaxEditorTabs caps remembered tabs so a hand-edited file
// cannot restore an unbounded strip.
const MaxEditorTabs = 32

// CleanEditorTabs trims, drops unknown/empty kinds, caps the
// count and keeps at most one preview tab (the first).
func CleanEditorTabs(tabs []EditorTabState) []EditorTabState {
	var out []EditorTabState
	previewSeen := false
	for _, t := range tabs {
		t.Kind = strings.TrimSpace(t.Kind)
		t.Path = strings.TrimSpace(t.Path)
		t.Hash = strings.TrimSpace(t.Hash)
		t.Rev = strings.TrimSpace(t.Rev)
		t.Ref = strings.TrimSpace(t.Ref)
		t.Name = strings.TrimSpace(t.Name)
		switch t.Kind {
		case "log":
		case "working-diff", "file", "merge":
			if t.Path == "" {
				continue
			}
		case "commit-diff":
			if t.Path == "" || t.Hash == "" {
				continue
			}
		case "compare":
			if t.Name == "" && t.Hash == "" {
				continue
			}
		default:
			continue
		}
		if t.Preview {
			if previewSeen || t.Kind == "log" {
				t.Preview = false
			}
			previewSeen = true
		}
		out = append(out, t)
		if len(out) == MaxEditorTabs {
			break
		}
	}
	return out
}

// CleanLeftTool keeps only the known left tool-window values.
func CleanLeftTool(v string) string {
	switch strings.TrimSpace(v) {
	case "commit", "project", "both", "none":
		return strings.TrimSpace(v)
	}
	return ""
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
	// CommitSigningKey is the signing-key override (a GPG key
	// id/fingerprint or SSH public-key path), "" when git
	// config's user.signingkey decides. Stored only when it
	// deviates from git config, like CommitSigning.
	CommitSigningKey string `json:"commitSigningKey,omitempty"`
	// Diff viewer options, remembered as IntelliJ remembers
	// them: side-by-side vs unified, intra-line highlight
	// granularity ("word", "char", "none"), whitespace mode
	// ("", "ignore-all" = git -w, "ignore-blank" = git -b),
	// soft wrap, and unchanged-context expansion.
	DiffSplit      bool   `json:"diffSplit,omitempty"`
	DiffInline     string `json:"diffInline,omitempty"`
	DiffWhitespace string `json:"diffWhitespace,omitempty"`
	DiffWrap       bool   `json:"diffWrap,omitempty"`
	// DiffWrapSet distinguishes "user turned wrap off" from
	// "never chosen": soft wrap defaults ON (long lines in a
	// side-by-side pane otherwise run off the inspector), so a
	// bare false cannot mean both.
	DiffWrapSet   bool `json:"diffWrapSet,omitempty"`
	DiffExpandAll bool `json:"diffExpandAll,omitempty"`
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
	// Presentation settings (IntelliJ's Log/Branches display
	// options). Every zero value is the pre-existing behaviour,
	// so an old settings file renders exactly as before:
	// CompactRefs shortens ref labels (see CompactRefLabel);
	// BranchSort is "", BranchSortIntelliSort or BranchSortName
	// ("" keeps the caller's recent-first order); DateFormat is
	// "", DateRelative or DateAbsolute ("" is absolute, the
	// format the Log has always shown); AuthorDisplay is "",
	// AuthorEmail or AuthorNameEmail ("" is name only);
	// Language is "", LanguageEN or LanguageZhCN ("" is
	// English). Only the main menus and key actions are
	// localised so far — see internal/ui/i18n.go.
	// CommitGraphOptIn: user explicitly opted in to Headlane
	// writing git's commit-graph file (.git/objects/info/
	// commit-graph) for large-repo speed. Default false:
	// Headlane never modifies the repository's object store
	// silently; the write happens only from the explicit
	// Settings/Git-menu action or after this opt-in.
	CommitGraphOptIn bool `json:"commitGraphOptIn,omitempty"`
	// ExternalEditorCommand opens a project-tree file in the
	// user's editor ("code {file}"), "" = none configured.
	ExternalEditorCommand string `json:"externalEditorCommand,omitempty"`
	CompactRefs           bool   `json:"compactRefs,omitempty"`
	BranchSort            string `json:"branchSort,omitempty"`
	DateFormat            string `json:"dateFormat,omitempty"`
	AuthorDisplay         string `json:"authorDisplay,omitempty"`
	Language              string `json:"language,omitempty"`
	// Theme is "", ThemeDark, ThemeLight or ThemeSystem (""
	// keeps the historical dark default). Accent is a hex
	// colour ("#rrggbb", canonicalised by Normalized) overriding
	// the theme accent/selection/focus, "" for the theme's own.
	Theme  string `json:"theme,omitempty"`
	Accent string `json:"accent,omitempty"`
	// Keymap overrides keyboard shortcuts by action id
	// (e.g. "commit" -> "cmd+shift+k"; "none" unbinds). Only
	// deviations from the IntelliJ defaults are stored. Syntax
	// is validated here; which actions exist and whether two
	// bindings collide is the UI's call (internal/ui keymap).
	Keymap map[string]string `json:"keymap,omitempty"`
	// AutoFetchMinutes, when > 0, fetches remote-tracking refs
	// on that interval while a repository is open and no
	// operation is running. Fetch only — never merge/update.
	AutoFetchMinutes int `json:"autoFetchMinutes,omitempty"`
	// GitPath is the git executable to use, "" for "git" from
	// PATH. Persisted/validated here; the engine entry point
	// that consumes it is git.Open's runner (see UI note).
	GitPath string `json:"gitPath,omitempty"`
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

// maxSettingsBytes caps the settings file read. Real settings
// are a few KiB; 4 MiB leaves absurd headroom while refusing to
// load a corrupt/hostile file whole just to discover it is not
// settings. Oversize is corrupt for loading purposes: defaults,
// nil error, next Save rewrites cleanly.
const maxSettingsBytes = 4 << 20

var errSettingsTooLarge = errors.New("settings file exceeds the size guard")

// readSettingsFile reads path bounded at maxSettingsBytes+1
// bytes. Oversize returns errSettingsTooLarge; open/read errors
// pass through unwrapped (ErrNotExist checks keep working).
func readSettingsFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSettingsBytes {
		return nil, errSettingsTooLarge
	}
	return data, nil
}

// LoadFrom reads settings from path. A missing file, corrupt
// JSON, an oversize file, or invalid values return Default
// (normalized where partially valid) with a nil error: settings
// must never stop the app from opening, and the next Save
// rewrites the file cleanly. Only an unexpected I/O failure
// (e.g. permission denied) returns a non-nil error, and even
// then the returned Settings are the usable defaults, so
// callers may ignore the error and proceed.
func LoadFrom(path string) (Settings, error) {
	data, err := readSettingsFile(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errSettingsTooLarge) {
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
	branchSort := strings.ToLower(strings.TrimSpace(s.BranchSort))
	if branchSort != BranchSortIntelliSort && branchSort != BranchSortName {
		branchSort = ""
	}
	dateFormat := strings.ToLower(strings.TrimSpace(s.DateFormat))
	if dateFormat != DateRelative && dateFormat != DateAbsolute {
		dateFormat = ""
	}
	authorDisplay := strings.ToLower(strings.TrimSpace(s.AuthorDisplay))
	if authorDisplay != AuthorEmail && authorDisplay != AuthorNameEmail {
		// "" and an explicit "name" both canonicalise to "".
		authorDisplay = ""
	}
	language := ""
	switch strings.ToLower(strings.TrimSpace(s.Language)) {
	case LanguageEN:
		language = LanguageEN
	case "zh-cn":
		language = LanguageZhCN
	}
	theme := strings.ToLower(strings.TrimSpace(s.Theme))
	if theme != ThemeDark && theme != ThemeLight && theme != ThemeSystem {
		theme = ""
	}
	autoFetch := s.AutoFetchMinutes
	if autoFetch < 0 {
		autoFetch = 0
	}
	if autoFetch > MaxAutoFetchMinutes {
		autoFetch = MaxAutoFetchMinutes
	}
	gitPath := strings.TrimSpace(s.GitPath)
	if strings.ContainsAny(gitPath, "\n\r\x00") {
		gitPath = ""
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
		CommitSigningKey:  strings.TrimSpace(s.CommitSigningKey),
		DiffSplit:         s.DiffSplit,
		DiffInline:        inline,
		DiffWhitespace:    whitespace,
		DiffWrap:          s.DiffWrap,
		DiffWrapSet:       s.DiffWrapSet,
		DiffExpandAll:     s.DiffExpandAll,
		// Trimmed only: the command's inner spacing and quoting
		// are the user's, parsed by git.SplitDiffCommand.
		ExternalDiffCommand: strings.TrimSpace(s.ExternalDiffCommand),
		FavouriteBranches:   favourites,
		BranchGroupByPrefix: s.BranchGroupByPrefix,
		Window:              s.Window.normalized(),
		CompactRefs:         s.CompactRefs,
		BranchSort:          branchSort,
		DateFormat:          dateFormat,
		AuthorDisplay:       authorDisplay,
		Language:            language,
		// These two were previously dropped by Normalized, so
		// saving any setting silently reset them.
		CommitGraphOptIn:      s.CommitGraphOptIn,
		ExternalEditorCommand: strings.TrimSpace(s.ExternalEditorCommand),
		Theme:                 theme,
		Accent:                NormalizeAccent(s.Accent),
		Keymap:                normalizeKeymap(s.Keymap),
		AutoFetchMinutes:      autoFetch,
		GitPath:               gitPath,
	}
}

// NormalizeAccent canonicalises a hex accent colour to
// "#rrggbb" (lowercase), expanding "#rgb"; anything else —
// named colours, rgb(), bad hex, alpha forms — becomes "",
// meaning the theme's own accent. Exported so the Settings UI
// validates a hand-typed value the same way loading does.
func NormalizeAccent(accent string) string {
	accent = strings.ToLower(strings.TrimSpace(accent))
	if len(accent) == 4 && accent[0] == '#' {
		accent = "#" + strings.Repeat(string(accent[1]), 2) +
			strings.Repeat(string(accent[2]), 2) +
			strings.Repeat(string(accent[3]), 2)
	}
	if len(accent) != 7 || accent[0] != '#' {
		return ""
	}
	for _, r := range accent[1:] {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return ""
		}
	}
	return accent
}

// normalizeKeymap cleans action->binding overrides: action ids
// lower-cased/trimmed, bindings canonicalised by
// NormalizeBinding, invalid entries dropped, capped so a
// hand-edited file cannot grow the map without bound. Unknown
// action ids are kept (forward compatibility); the UI ignores
// actions it does not know.
func normalizeKeymap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out map[string]string
	for _, k := range keys {
		action := strings.ToLower(strings.TrimSpace(k))
		binding := NormalizeBinding(in[k])
		if action == "" || len(action) > 64 || binding == "" {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		if _, dup := out[action]; dup {
			continue
		}
		out[action] = binding
		if len(out) == 64 {
			break
		}
	}
	return out
}

var bindingModifiers = map[string]string{
	"cmd": "cmd", "cmdorctrl": "cmd", "ctrlorcmd": "cmd",
	"command": "cmd", "ctrl": "ctrl", "control": "ctrl",
	"alt": "alt", "option": "alt", "shift": "shift",
	"super": "super", "meta": "super", "win": "super",
}

// NormalizeBinding canonicalises one key binding such as
// "Cmd+Shift+K" to "cmd+shift+k" (modifiers in cmd, ctrl, alt,
// shift, super order), or returns "" when it is not a binding:
// unknown or duplicated modifier, missing/oversized key, or
// stray separators. "none" (unbind) canonicalises to itself.
// The key itself is only shape-checked here (one printable
// character or a short name like f7/up/backquote); whether it
// names a real key is the UI parser's call.
func NormalizeBinding(binding string) string {
	binding = strings.ToLower(strings.ReplaceAll(
		strings.TrimSpace(binding), " ", ""))
	if binding == "none" {
		return "none"
	}
	if binding == "" || len(binding) > 48 {
		return ""
	}
	parts := strings.Split(binding, "+")
	key := parts[len(parts)-1]
	if key == "" || len(key) > 16 {
		return ""
	}
	for _, r := range key {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("`,./;'[]\\-=", r)) {
			return ""
		}
	}
	seen := map[string]bool{}
	for _, part := range parts[:len(parts)-1] {
		mod, ok := bindingModifiers[part]
		if !ok || seen[mod] {
			return ""
		}
		seen[mod] = true
	}
	var out []string
	for _, mod := range []string{"cmd", "ctrl", "alt", "shift", "super"} {
		if seen[mod] {
			out = append(out, mod)
		}
	}
	return strings.Join(append(out, key), "+")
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
		Width:            clampInt(w.Width, 480, 20000),
		Height:           clampInt(w.Height, 320, 20000),
		LeftWidth:        clampFloat(w.LeftWidth, 160, 4000),
		LeftSplit:        clampFloat(w.LeftSplit, 5, 95),
		RightPct:         clampFloat(w.RightPct, 5, 95),
		DetailPct:        clampFloat(w.DetailPct, 5, 95),
		Tab:              strings.TrimSpace(w.Tab),
		SelectedCommit:   strings.TrimSpace(w.SelectedCommit),
		RepoPath:         strings.TrimSpace(w.RepoPath),
		LeftTool:         CleanLeftTool(w.LeftTool),
		EditorTabs:       CleanEditorTabs(w.EditorTabs),
		ActiveTab:        strings.TrimSpace(w.ActiveTab),
		BranchesWidth:    clampFloat(w.BranchesWidth, 150, 420),
		CommitGroupByDir: w.CommitGroupByDir,
	}
	if w.BranchesPane == "show" || w.BranchesPane == "hide" {
		out.BranchesPane = w.BranchesPane
	}
	if out.Width == 0 && out.Height == 0 && out.LeftWidth == 0 &&
		out.LeftSplit == 0 && out.RightPct == 0 && out.DetailPct == 0 &&
		out.Tab == "" && out.SelectedCommit == "" && out.RepoPath == "" &&
		out.LeftTool == "" && len(out.EditorTabs) == 0 &&
		out.ActiveTab == "" && out.BranchesPane == "" &&
		out.BranchesWidth == 0 && !out.CommitGroupByDir {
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

// --- Presentation helpers -------------------------------------
//
// Pure formatting for the presentation settings above, kept in
// this package so the UI (and tests) share one definition of
// what each setting value means. Every helper treats "" and any
// unrecognised mode as the default behaviour, matching
// Normalized, so callers may pass a raw setting value safely.

// SortBranchNames returns a copy of names ordered by mode; the
// input slice is never modified. BranchSortName is plain
// (byte-wise, case-sensitive) string order. BranchSortIntelliSort
// is IntelliJ-style natural order: the name is split into
// segments at '/', '-', '_' and '.' and at digit boundaries,
// numeric segments compare by value (release/2 before
// release/10), text segments compare case-insensitively, a
// numeric segment sorts before a text segment, and a name that
// is a segment-prefix of another sorts first; names still equal
// after all that (differing only in case, separators, or leading
// zeros) fall back to plain string order so the result is
// deterministic. Any other mode ("", "recent", invalid) returns
// the names in their original order — the caller supplies
// recent-first order and the default keeps it.
func SortBranchNames(names []string, mode string) []string {
	if names == nil {
		return nil
	}
	out := append([]string(nil), names...)
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case BranchSortName:
		sort.Strings(out)
	case BranchSortIntelliSort:
		sort.SliceStable(out, func(i, j int) bool {
			return intelliLess(out[i], out[j])
		})
	}
	return out
}

// intelliLess is the BranchSortIntelliSort comparison.
func intelliLess(a, b string) bool {
	ta, tb := branchTokens(a), branchTokens(b)
	for i := 0; i < len(ta) && i < len(tb); i++ {
		x, y := ta[i], tb[i]
		if x.numeric && y.numeric {
			if c := compareNumeric(x.text, y.text); c != 0 {
				return c < 0
			}
			continue
		}
		if x.numeric != y.numeric {
			return x.numeric // numbers before text
		}
		if c := strings.Compare(
			strings.ToLower(x.text), strings.ToLower(y.text)); c != 0 {
			return c < 0
		}
	}
	if len(ta) != len(tb) {
		return len(ta) < len(tb)
	}
	return a < b
}

type branchToken struct {
	text    string
	numeric bool
}

// branchTokens splits a branch name into digit runs and text
// runs, dropping the separators '/', '-', '_' and '.' (so
// "feature-2", "feature/2" and "feature_2" tokenise alike).
func branchTokens(name string) []branchToken {
	var tokens []branchToken
	var cur strings.Builder
	curNumeric := false
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens,
				branchToken{text: cur.String(), numeric: curNumeric})
			cur.Reset()
		}
	}
	for _, r := range name {
		switch {
		case r == '/' || r == '-' || r == '_' || r == '.':
			flush()
		case unicode.IsDigit(r):
			if cur.Len() > 0 && !curNumeric {
				flush()
			}
			curNumeric = true
			cur.WriteRune(r)
		default:
			if cur.Len() > 0 && curNumeric {
				flush()
			}
			curNumeric = false
			cur.WriteRune(r)
		}
	}
	flush()
	return tokens
}

// compareNumeric compares two digit strings by value without
// overflow: strip leading zeros, longer wins, then lexical.
func compareNumeric(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// CompactRefLabel shortens a ref label for display when compact
// is true; with compact false the label is returned unchanged.
// The compact form strips a leading "refs/heads/"
// ("refs/heads/feature/x" -> "feature/x"), a leading
// "refs/remotes/<remote>/" or "remotes/<remote>/"
// ("refs/remotes/upstream/feature/x" -> "feature/x"), and a
// bare "origin/" prefix ("origin/feature/x" -> "feature/x") —
// origin is the one remote whose name a bare label can be
// assumed to carry, since git's %D decoration prints
// remote-tracking branches that way. Tags are never shortened:
// "tag: v1.0" and "refs/tags/v1.0" pass through, as do "HEAD",
// stash refs, and plain branch names. A label that would become
// empty ("origin/", "refs/heads/") is returned as-is.
func CompactRefLabel(label string, compact bool) string {
	if !compact {
		return label
	}
	s := strings.TrimSpace(label)
	switch {
	case strings.HasPrefix(s, "refs/heads/"):
		s = strings.TrimPrefix(s, "refs/heads/")
	case strings.HasPrefix(s, "refs/remotes/"):
		s = stripRemoteSegment(strings.TrimPrefix(s, "refs/remotes/"))
	case strings.HasPrefix(s, "remotes/"):
		s = stripRemoteSegment(strings.TrimPrefix(s, "remotes/"))
	case strings.HasPrefix(s, "origin/"):
		s = strings.TrimPrefix(s, "origin/")
	default:
		return label
	}
	if s == "" {
		return label
	}
	return s
}

// stripRemoteSegment drops the first path segment (the remote
// name) from rest; a rest with no further segment is returned
// unchanged rather than emptied.
func stripRemoteSegment(rest string) string {
	if i := strings.IndexByte(rest, '/'); i >= 0 && i+1 < len(rest) {
		return rest[i+1:]
	}
	return rest
}

// FormatAuthor renders a commit author per mode: AuthorEmail
// shows the email, AuthorNameEmail shows "Name <email>", and
// "" (or anything unrecognised) shows the name — the Log's
// long-standing rendering. Whichever part a mode needs but is
// missing falls back to the other part, so an author with only
// an email still shows something in name mode and vice versa;
// both empty renders "".
func FormatAuthor(name, email, mode string) string {
	name = strings.TrimSpace(name)
	email = strings.TrimSpace(email)
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case AuthorEmail:
		if email != "" {
			return email
		}
		return name
	case AuthorNameEmail:
		switch {
		case name != "" && email != "" && name != email:
			return name + " <" + email + ">"
		case name != "":
			return name
		default:
			return email
		}
	default:
		if name != "" {
			return name
		}
		return email
	}
}

// FormatDate renders t per mode. DateRelative renders a compact
// age relative to now: "just now" under a minute, then "5m ago",
// "3h ago", "2d ago", "3mo ago", "1y ago" (floored, so 119
// minutes is "1h ago"); a future t mirrors it as "in 3h". Every
// other mode ("", DateAbsolute, invalid) renders the absolute
// local time "2006-01-02 15:04" the Log has always shown. A zero
// t renders ""; a zero now means the current time.
func FormatDate(t, now time.Time, mode string) string {
	if t.IsZero() {
		return ""
	}
	if strings.ToLower(strings.TrimSpace(mode)) != DateRelative {
		return t.Local().Format("2006-01-02 15:04")
	}
	if now.IsZero() {
		now = time.Now()
	}
	d := now.Sub(t)
	if d < 0 {
		if s := relativeSpan(-d); s != "" {
			return "in " + s
		}
		return "just now"
	}
	if s := relativeSpan(d); s != "" {
		return s + " ago"
	}
	return "just now"
}

// relativeSpan is the unit part of a relative date ("5m", "3h",
// "2d", "3mo", "1y"), or "" for under a minute. Months are 30
// days and years 365, as in most VCS relative dates — this is
// an age label, not calendar arithmetic.
func relativeSpan(d time.Duration) string {
	switch {
	case d < time.Minute:
		return ""
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(d/(30*24*time.Hour)))
	default:
		return fmt.Sprintf("%dy", int(d/(365*24*time.Hour)))
	}
}
