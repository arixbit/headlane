package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Deepen5Settings are the settings that arrived after
// Deepen4Settings: confirmation toggles, fetch/push/commit
// defaults, presentation (diff tab width, UI font size, graph
// lane width and colours, ref labels, Log columns, row
// density), the Log search-index auto-refresh toggle, and
// per-repository layout memory. They live under the "deepen5"
// key of the same settings.json, loaded and saved by raw merge
// (LoadDeepen5 / SaveDeepen5) exactly like deepen4, so every
// other key in the file — Settings' own, deepen4's, and any a
// future version adds — survives a deepen5 save, and a deepen5
// load ignores them.
//
// The asymmetry documented in deepen4.go applies here too:
// Settings.SaveTo marshals the Settings struct, which has no
// deepen4 or deepen5 field, so a plain Settings save DROPS
// both keys. A save path that must keep everything writes
// deepen4 and deepen5 back after saving Settings (either
// order between the two: each raw-merges and preserves the
// other).
//
// The settings file stays readable by hand, so every value
// normalizes forgivingly like Settings and Deepen4Settings do.

// MaxRepoLayouts caps remembered per-repository layouts, so a
// hand-edited file cannot make the UI chew on an unbounded map.
const MaxRepoLayouts = 64

// RepoLayout is the remembered per-repository window state:
// which tab was open, the split positions (percentages, 0 =
// unset, use the built-in layout), and the selected commit
// (a hex hash, possibly abbreviated; "" = none).
type RepoLayout struct {
	Tab            string  `json:"tab,omitempty"`
	LeftSplit      float32 `json:"leftSplit,omitempty"`
	RightPct       float32 `json:"rightPct,omitempty"`
	DetailPct      float32 `json:"detailPct,omitempty"`
	SelectedCommit string  `json:"selectedCommit,omitempty"`
	// Rebased-structure frame state, per repository (see
	// WindowState for the field meanings).
	LeftTool         string           `json:"leftTool,omitempty"`
	EditorTabs       []EditorTabState `json:"editorTabs,omitempty"`
	ActiveTab        string           `json:"activeTab,omitempty"`
	BranchesPane     string           `json:"branchesPane,omitempty"`
	BranchesWidth    float32          `json:"branchesWidth,omitempty"`
	CommitGroupByDir bool             `json:"commitGroupByDir,omitempty"`
}

// Deepen5Settings is the persisted shape under "deepen5".
// The Confirm* and LogShow* bools default true: because a
// bool cannot tell "absent" from "false", LoadDeepen5
// unmarshals over DefaultDeepen5 so a missing key keeps the
// default and only an explicit false turns one off. Code
// constructing settings from scratch should start from
// DefaultDeepen5 (or a loaded value) for the same reason — a
// bare Deepen5Settings{} saved as-is writes every confirmation
// and Log column off (Normalized only repairs the numeric
// fields, whose 0 means "use the default").
type Deepen5Settings struct {
	// Confirmation toggles for destructive operations.
	ConfirmForcePush    bool `json:"confirmForcePush"`
	ConfirmDeleteBranch bool `json:"confirmDeleteBranch"`
	ConfirmRollback     bool `json:"confirmRollback"`
	ConfirmDropStash    bool `json:"confirmDropStash"`
	// Fetch/push/commit defaults. The string enums accept ""
	// (no preference: the dialog's own default) plus the
	// values Normalized documents; anything else becomes "".
	FetchPruneDefault      bool   `json:"fetchPruneDefault,omitempty"`
	FetchTagsDefault       string `json:"fetchTagsDefault,omitempty"` // "", "none", "all"
	PushTagsDefault        string `json:"pushTagsDefault,omitempty"`  // "", "none", "all", "current"
	PushSetUpstreamDefault bool   `json:"pushSetUpstreamDefault,omitempty"`
	CommitCleanup          string `json:"commitCleanup,omitempty"` // "", "default", "strip", "whitespace", "verbatim"
	// Presentation.
	DiffTabWidth    int    `json:"diffTabWidth"`              // 2–8, default 4
	UIFontSize      int    `json:"uiFontSize"`                // 10–20, default 12
	GraphLaneWidth  int    `json:"graphLaneWidth"`            // 8–28, default 14
	GraphColorTheme string `json:"graphColorTheme,omitempty"` // "", "default", "colorblind", "muted", "vivid"
	RefLabelStyle   string `json:"refLabelStyle,omitempty"`   // "", "pill", "plain", "bracket"
	LogShowGraph    bool   `json:"logShowGraph"`
	LogShowAuthor   bool   `json:"logShowAuthor"`
	LogShowDate     bool   `json:"logShowDate"`
	RowDensity      string `json:"rowDensity,omitempty"` // "", "comfortable", "compact"
	// SearchIndexAutoRefresh lets the Log search index rebuild
	// itself when refs move, instead of only on explicit build.
	// Still only meaningful with the deepen4 opt-in.
	SearchIndexAutoRefresh bool `json:"searchIndexAutoRefresh,omitempty"`
	// RepoLayouts remembers layout state per repository, keyed
	// by repository path.
	RepoLayouts map[string]RepoLayout `json:"repoLayouts,omitempty"`
}

// DefaultDeepen5 is the fresh-install shape: every destructive
// operation confirms, no fetch/push/commit preference, tab
// width 4, UI font 12, graph lanes 14 wide, all Log columns
// shown, comfortable rows, no remembered layouts.
func DefaultDeepen5() Deepen5Settings {
	return Deepen5Settings{
		ConfirmForcePush:    true,
		ConfirmDeleteBranch: true,
		ConfirmRollback:     true,
		ConfirmDropStash:    true,
		DiffTabWidth:        4,
		UIFontSize:          12,
		GraphLaneWidth:      14,
		LogShowGraph:        true,
		LogShowAuthor:       true,
		LogShowDate:         true,
	}
}

// deepen5Key is the settings.json key the whole struct nests
// under, so its field names can never collide with Settings'
// or deepen4's.
const deepen5Key = "deepen5"

// LoadDeepen5 reads the deepen5 settings from the settings.json
// inside dir (the directory Path's file lives in). See
// LoadDeepen5From for the missing/corrupt contract.
func LoadDeepen5(dir string) (Deepen5Settings, error) {
	return LoadDeepen5From(filepath.Join(dir, "settings.json"))
}

// LoadDeepen5From reads the "deepen5" key of the settings file
// at path. A missing file, corrupt JSON, an oversize file, a missing
// key, or a
// key of the wrong shape all return DefaultDeepen5 (normalized
// where partially valid) with a nil error, matching
// LoadDeepen4From: settings must never stop the app opening.
// Only an unexpected I/O failure returns an error, with usable
// defaults alongside.
func LoadDeepen5From(path string) (Deepen5Settings, error) {
	data, err := readSettingsFile(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errSettingsTooLarge) {
		return DefaultDeepen5(), nil
	}
	if err != nil {
		return DefaultDeepen5(), fmt.Errorf("config: read %s: %w", path, err)
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return DefaultDeepen5(), nil
	}
	section, ok := raw[deepen5Key]
	if !ok {
		return DefaultDeepen5(), nil
	}
	// Unmarshal over the defaults so absent bool keys keep
	// their true default (see Deepen5Settings).
	settings := DefaultDeepen5()
	if json.Unmarshal(section, &settings) != nil {
		return DefaultDeepen5(), nil
	}
	return settings.Normalized(), nil
}

// SaveDeepen5 writes s into the settings.json inside dir,
// preserving every other key. See SaveDeepen5To.
func SaveDeepen5(dir string, s Deepen5Settings) error {
	return SaveDeepen5To(filepath.Join(dir, "settings.json"), s)
}

// SaveDeepen5To merges the normalized settings into the file at
// path under the "deepen5" key: existing keys are carried over
// as raw JSON, untouched, and the write is atomic (temp file +
// fsync + rename, parent directories created), as in
// SaveDeepen4To. A missing file starts from an empty object; a
// corrupt or non-object file is rewritten holding only
// deepen5 — the same "next save rewrites cleanly" contract
// LoadFrom documents, since corrupt settings already load as
// defaults.
func SaveDeepen5To(path string, s Deepen5Settings) error {
	raw := map[string]json.RawMessage{}
	if data, err := readSettingsFile(path); err == nil {
		// Best effort: a corrupt file leaves raw empty and is
		// rewritten below, per the contract above.
		_ = json.Unmarshal(data, &raw)
		if raw == nil {
			raw = map[string]json.RawMessage{}
		}
	} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errSettingsTooLarge) {
		// Oversize falls through with raw empty, like corrupt:
		// the rewrite below holds only this section.
		return fmt.Errorf("config: read %s: %w", path, err)
	}
	section, err := json.Marshal(s.Normalized())
	if err != nil {
		return fmt.Errorf("config: encode deepen5 settings: %w", err)
	}
	raw[deepen5Key] = section
	data, err := json.MarshalIndent(raw, "", "  ")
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
	defer os.Remove(tmpName) // no-op after a successful rename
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

// Normalized returns the settings cleaned the way Load and Save
// apply it: string enums are trimmed, lower-cased, and kept
// only when one of their documented values (else ""); the
// numeric presentation fields treat 0 as "use the default"
// and otherwise clamp (tab width 2–8, UI font 10–20, graph
// lane 8–28); repo layouts drop empty keys, trim keys and
// strings, clamp percentages to 0–100 (0 stays 0 = unset),
// keep SelectedCommit only when hex (truncated to 64 chars),
// and cap the count at MaxRepoLayouts keeping the first keys
// in sorted order, so the cap is deterministic. The Confirm*
// and LogShow* bools pass through untouched: Normalized
// cannot tell an explicit false from an absent key, and
// defaults are DefaultDeepen5's job.
func (s Deepen5Settings) Normalized() Deepen5Settings {
	s.FetchTagsDefault = cleanEnum(s.FetchTagsDefault, "none", "all")
	s.PushTagsDefault = cleanEnum(s.PushTagsDefault, "none", "all", "current")
	s.CommitCleanup = cleanEnum(s.CommitCleanup, "default", "strip", "whitespace", "verbatim")
	s.GraphColorTheme = cleanEnum(s.GraphColorTheme, "default", "colorblind", "muted", "vivid")
	s.RefLabelStyle = cleanEnum(s.RefLabelStyle, "pill", "plain", "bracket")
	s.RowDensity = cleanEnum(s.RowDensity, "comfortable", "compact")

	s.DiffTabWidth = clampOrDefault(s.DiffTabWidth, 2, 8, 4)
	s.UIFontSize = clampOrDefault(s.UIFontSize, 10, 20, 12)
	s.GraphLaneWidth = clampOrDefault(s.GraphLaneWidth, 8, 28, 14)

	if len(s.RepoLayouts) > 0 {
		layouts := make(map[string]RepoLayout, len(s.RepoLayouts))
		keys := make([]string, 0, len(s.RepoLayouts))
		for key := range s.RepoLayouts {
			keys = append(keys, key)
		}
		sort.Strings(keys) // deterministic when the cap bites
		for _, key := range keys {
			layout := s.RepoLayouts[key]
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if _, dup := layouts[key]; dup {
				continue // two raw keys that trim to one: first wins
			}
			layout.Tab = strings.TrimSpace(layout.Tab)
			layout.LeftSplit = clampPct(layout.LeftSplit)
			layout.RightPct = clampPct(layout.RightPct)
			layout.DetailPct = clampPct(layout.DetailPct)
			layout.SelectedCommit = cleanCommitHash(layout.SelectedCommit)
			layout.LeftTool = CleanLeftTool(layout.LeftTool)
			layout.EditorTabs = CleanEditorTabs(layout.EditorTabs)
			layout.ActiveTab = strings.TrimSpace(layout.ActiveTab)
			if layout.BranchesPane != "show" && layout.BranchesPane != "hide" {
				layout.BranchesPane = ""
			}
			layout.BranchesWidth = clampFloat(layout.BranchesWidth, 150, 420)
			layouts[key] = layout
			if len(layouts) == MaxRepoLayouts {
				break
			}
		}
		if len(layouts) == 0 {
			s.RepoLayouts = nil
		} else {
			s.RepoLayouts = layouts
		}
	}
	return s
}

// cleanEnum trims and lower-cases value, keeping it only when
// it is one of allowed; "" and anything unrecognised become
// "" (no preference).
func cleanEnum(value string, allowed ...string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, a := range allowed {
		if value == a {
			return value
		}
	}
	return ""
}

// clampOrDefault maps 0 to def and clamps anything else into
// [lo, hi].
func clampOrDefault(v, lo, hi, def int) int {
	if v == 0 {
		return def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// clampPct clamps a layout percentage into [0, 100]; 0 stays 0
// (unset). NaN — reachable only programmatically, never from
// JSON — also becomes 0.
func clampPct(v float32) float32 {
	if math.IsNaN(float64(v)) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// cleanCommitHash trims a remembered selected commit, keeping
// it only when it is hex (a full or abbreviated hash) and
// truncating it to 64 characters.
func cleanCommitHash(hash string) string {
	hash = strings.TrimSpace(hash)
	if len(hash) > 64 {
		hash = hash[:64]
	}
	for _, r := range hash {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return ""
		}
	}
	return hash
}

// GraphColors is the lane colour palette for the configured
// theme, as hex strings cycled by lane index. "" and any
// unrecognised theme use the default palette. Each call
// returns a fresh slice the caller may keep or mutate.
func (s Deepen5Settings) GraphColors() []string {
	switch cleanEnum(s.GraphColorTheme, "default", "colorblind", "muted", "vivid") {
	case "colorblind":
		// Okabe–Ito, distinguishable under the common forms of
		// colour-vision deficiency.
		return []string{"#e69f00", "#56b4e9", "#009e73", "#f0e442",
			"#0072b2", "#d55e00", "#cc79a7", "#000000"}
	case "muted":
		return []string{"#7a8ba0", "#8ba888", "#b09a7a", "#9a7ab0",
			"#7ab0a8", "#b07a8a", "#8a9ab0", "#a8a87a"}
	case "vivid":
		return []string{"#ff3b30", "#ff9500", "#ffcc00", "#34c759",
			"#00c7be", "#007aff", "#af52de", "#ff2d55"}
	default: // "" and "default"
		return []string{"#cf4a32", "#1f6feb", "#2da44e", "#bf8700",
			"#8250df", "#d1242f", "#0969da", "#bc4c00"}
	}
}

// RowHeight is the Log row height in pixels for the configured
// density: 20 compact, 26 otherwise (comfortable, "", or
// anything unrecognised).
func (s Deepen5Settings) RowHeight() int {
	if cleanEnum(s.RowDensity, "comfortable", "compact") == "compact" {
		return 20
	}
	return 26
}

// RefLabel renders a ref name under the configured style:
// "plain" strips the refs/heads/, refs/remotes/, refs/tags/
// (or any other refs/) prefix; "bracket" wraps that stripped
// name in [ ]; "pill", "" and anything unrecognised return
// the ref as-is (trimmed) — drawing the pill is the caller's
// job. An empty ref stays empty under every style.
func (s Deepen5Settings) RefLabel(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	switch cleanEnum(s.RefLabelStyle, "pill", "plain", "bracket") {
	case "plain":
		return stripRefPrefix(ref)
	case "bracket":
		return "[" + stripRefPrefix(ref) + "]"
	default: // "", "pill"
		return ref
	}
}

// stripRefPrefix drops the refs/<kind>/ prefix from a full
// ref name, leaving e.g. "main", "origin/main" or "v1.0".
func stripRefPrefix(ref string) string {
	for _, prefix := range []string{"refs/heads/", "refs/remotes/", "refs/tags/"} {
		if strings.HasPrefix(ref, prefix) {
			return strings.TrimPrefix(ref, prefix)
		}
	}
	if rest, ok := strings.CutPrefix(ref, "refs/"); ok {
		if _, name, found := strings.Cut(rest, "/"); found {
			return name
		}
	}
	return ref
}
