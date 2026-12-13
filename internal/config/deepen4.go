package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Deepen4Settings are the settings that arrived after Settings
// froze: protected-branch enforcement mode, external merge tool
// and per-file-type tool rules, Annotate column toggles, the Log
// search-index opt-in, and remembered dialog sizes. They live
// under the "deepen4" key of the same settings.json, loaded and
// saved by raw merge (LoadDeepen4 / SaveDeepen4) so every other
// key in the file — Settings' own and any a future version adds
// — survives a deepen4 save byte-for-byte, and a deepen4 load
// ignores them.
//
// One asymmetry to know when wiring the UI: Settings.SaveTo
// marshals the Settings struct, which has no deepen4 field, so
// a plain Settings save DROPS the "deepen4" key. Until the two
// are unified into one struct, a save path that must keep both
// has to write deepen4 back after saving Settings (or the
// reverse order: SaveDeepen4 last, since it preserves the rest).
//
// This package still does not import the git engine: ToolRule
// here mirrors git.ToolRule field for field, and the caller
// converts. The settings file stays readable by hand, so every
// value normalizes forgivingly like Settings does.

// ProtectedMode is what a protected branch does to a destructive
// operation: warn inside the confirm (the historical behaviour)
// or block it outright.
type ProtectedMode string

const (
	// ProtectedWarn warns in the confirmation dialog and lets
	// the user proceed. The default.
	ProtectedWarn ProtectedMode = "warn"
	// ProtectedBlock refuses the operation on a protected
	// branch; the user must unprotect it first.
	ProtectedBlock ProtectedMode = "block"
)

// ToolRuleSetting is one per-file-type external tool rule: a
// glob Pattern (matched as git.MatchToolRule documents) and the
// diff/merge commands for that type, "" to keep the configured
// default for that side.
type ToolRuleSetting struct {
	Pattern      string `json:"pattern"`
	DiffCommand  string `json:"diffCommand,omitempty"`
	MergeCommand string `json:"mergeCommand,omitempty"`
}

// Bounds Normalized enforces, so a hand-edited file cannot make
// the UI chew on unbounded lists.
const (
	MaxToolRules   = 128
	MaxDialogSizes = 64
	// MaxDialogDimension clamps a remembered dialog width or
	// height; anything past a very large display is a typo.
	MaxDialogDimension = 16384
)

// Deepen4Settings is the persisted shape under "deepen4".
// BlameShowAuthor/Date/Hash default true: because a bool cannot
// tell "absent" from "false", LoadDeepen4 unmarshals over
// DefaultDeepen4 so a missing key keeps the default and only an
// explicit false turns a column off. Code constructing settings
// from scratch should start from DefaultDeepen4 (or a loaded
// value) for the same reason — a bare Deepen4Settings{} saved
// as-is writes all three columns off.
type Deepen4Settings struct {
	// ProtectedMode is ProtectedWarn or ProtectedBlock;
	// anything else normalizes to warn.
	ProtectedMode ProtectedMode `json:"protectedMode"`
	// ExternalMergeCommand is the default external merge tool
	// (e.g. "code --merge {local} {remote} {base} {merged}"),
	// "" when none is configured. Run without a shell; see
	// git.LaunchExternalMerge.
	ExternalMergeCommand string `json:"externalMergeCommand,omitempty"`
	// ToolRules are tried in order, first match wins.
	ToolRules []ToolRuleSetting `json:"toolRules,omitempty"`
	// Annotate columns and its whitespace toggle.
	BlameShowAuthor       bool `json:"blameShowAuthor"`
	BlameShowDate         bool `json:"blameShowDate"`
	BlameShowHash         bool `json:"blameShowHash"`
	BlameIgnoreWhitespace bool `json:"blameIgnoreWhitespace,omitempty"`
	// LogIndexOptIn records the user's explicit opt-in to the
	// Log search index (.git/headlane/searchindex.json). It is
	// only a record: building stays an explicit action
	// (git.BuildSearchIndex), never a side effect of loading.
	LogIndexOptIn bool `json:"logIndexOptIn,omitempty"`
	// DialogSizes remembers dialog sizes by dialog id:
	// [width, height] in pixels.
	DialogSizes map[string][2]int `json:"dialogSizes,omitempty"`
}

// DefaultDeepen4 is the fresh-install shape: warn on protected
// branches, no external merge tool or rules, all Annotate
// columns shown, index not opted into.
func DefaultDeepen4() Deepen4Settings {
	return Deepen4Settings{
		ProtectedMode:   ProtectedWarn,
		BlameShowAuthor: true,
		BlameShowDate:   true,
		BlameShowHash:   true,
	}
}

// deepen4Key is the settings.json key the whole struct nests
// under, so its field names can never collide with Settings'.
const deepen4Key = "deepen4"

// LoadDeepen4 reads the deepen4 settings from the settings.json
// inside dir (the directory Path's file lives in). See
// LoadDeepen4From for the missing/corrupt contract.
func LoadDeepen4(dir string) (Deepen4Settings, error) {
	return LoadDeepen4From(filepath.Join(dir, "settings.json"))
}

// LoadDeepen4From reads the "deepen4" key of the settings file
// at path. A missing file, corrupt JSON, an oversize file, a missing
// key, or a
// key of the wrong shape all return DefaultDeepen4 (normalized
// where partially valid) with a nil error, matching LoadFrom:
// settings must never stop the app opening. Only an unexpected
// I/O failure returns an error, with usable defaults alongside.
func LoadDeepen4From(path string) (Deepen4Settings, error) {
	data, err := readSettingsFile(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errSettingsTooLarge) {
		return DefaultDeepen4(), nil
	}
	if err != nil {
		return DefaultDeepen4(), fmt.Errorf("config: read %s: %w", path, err)
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return DefaultDeepen4(), nil
	}
	section, ok := raw[deepen4Key]
	if !ok {
		return DefaultDeepen4(), nil
	}
	// Unmarshal over the defaults so absent bool keys keep
	// their true default (see Deepen4Settings).
	settings := DefaultDeepen4()
	if json.Unmarshal(section, &settings) != nil {
		return DefaultDeepen4(), nil
	}
	return settings.Normalized(), nil
}

// SaveDeepen4 writes s into the settings.json inside dir,
// preserving every other key. See SaveDeepen4To.
func SaveDeepen4(dir string, s Deepen4Settings) error {
	return SaveDeepen4To(filepath.Join(dir, "settings.json"), s)
}

// SaveDeepen4To merges the normalized settings into the file at
// path under the "deepen4" key: existing keys are carried over
// as raw JSON, untouched, and the write is atomic (temp file +
// fsync + rename, parent directories created), as in SaveTo. A
// missing file starts from an empty object; a corrupt or
// non-object file is rewritten holding only deepen4 — the same
// "next save rewrites cleanly" contract LoadFrom documents,
// since corrupt settings already load as defaults.
func SaveDeepen4To(path string, s Deepen4Settings) error {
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
		return fmt.Errorf("config: encode deepen4 settings: %w", err)
	}
	raw[deepen4Key] = section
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
// apply it: the protected mode is "block" only when spelled so
// (case/space-insensitively), else "warn"; commands are trimmed
// and a command carrying a newline or NUL is dropped (it could
// never be a single argv); tool rules are trimmed, empty
// patterns dropped, a repeated pattern (case-insensitive) keeps
// its first rule — later ones could never match — and the list
// is capped; dialog sizes drop empty ids and non-positive
// entries, clamp dimensions, and cap the count. The BlameShow*
// bools pass through untouched: Normalized cannot tell an
// explicit false from an absent key, and defaults are
// DefaultDeepen4's job.
func (s Deepen4Settings) Normalized() Deepen4Settings {
	if strings.EqualFold(strings.TrimSpace(string(s.ProtectedMode)), string(ProtectedBlock)) {
		s.ProtectedMode = ProtectedBlock
	} else {
		s.ProtectedMode = ProtectedWarn
	}
	s.ExternalMergeCommand = cleanCommand(s.ExternalMergeCommand)

	rules := make([]ToolRuleSetting, 0, len(s.ToolRules))
	seen := make(map[string]bool, len(s.ToolRules))
	for _, rule := range s.ToolRules {
		rule.Pattern = strings.TrimSpace(rule.Pattern)
		rule.DiffCommand = cleanCommand(rule.DiffCommand)
		rule.MergeCommand = cleanCommand(rule.MergeCommand)
		key := strings.ToLower(rule.Pattern)
		if rule.Pattern == "" || seen[key] {
			continue
		}
		seen[key] = true
		rules = append(rules, rule)
		if len(rules) == MaxToolRules {
			break
		}
	}
	if len(rules) == 0 {
		s.ToolRules = nil
	} else {
		s.ToolRules = rules
	}

	if len(s.DialogSizes) > 0 {
		sizes := make(map[string][2]int, len(s.DialogSizes))
		ids := make([]string, 0, len(s.DialogSizes))
		for id := range s.DialogSizes {
			ids = append(ids, id)
		}
		sort.Strings(ids) // deterministic when the cap bites
		for _, id := range ids {
			size := s.DialogSizes[id]
			id = strings.TrimSpace(id)
			if id == "" || size[0] <= 0 || size[1] <= 0 {
				continue
			}
			if size[0] > MaxDialogDimension {
				size[0] = MaxDialogDimension
			}
			if size[1] > MaxDialogDimension {
				size[1] = MaxDialogDimension
			}
			sizes[id] = size
			if len(sizes) == MaxDialogSizes {
				break
			}
		}
		if len(sizes) == 0 {
			s.DialogSizes = nil
		} else {
			s.DialogSizes = sizes
		}
	}
	return s
}

// cleanCommand trims a configured command and drops one that
// contains a newline or NUL: commands are single argv lines,
// split by git.SplitDiffCommand, never shell scripts.
func cleanCommand(command string) string {
	command = strings.TrimSpace(command)
	if strings.ContainsAny(command, "\n\r\x00") {
		return ""
	}
	return command
}
