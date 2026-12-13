package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Batch 7 guard: the settings read is bounded at
// maxSettingsBytes. Oversize is corrupt for loading purposes —
// defaults with a nil error from every loader, file untouched —
// and a save-merge over an oversize file rewrites it cleanly,
// exactly like a corrupt one. A file exactly at the cap loads.
func TestSettingsOversizeIsDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	// Valid JSON, one byte over the cap: a huge gitPath string.
	pad := func(total int) []byte {
		const open, close = `{"gitPath":"`, `"}`
		return []byte(open + strings.Repeat("x", total-len(open)-len(close)) + close)
	}
	if err := os.WriteFile(path, pad(maxSettingsBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadFrom(path); err != nil || got.GitPath != "" {
		t.Errorf("LoadFrom oversize = gitPath %q… err %v, want defaults, nil",
			got.GitPath[:min(10, len(got.GitPath))], err)
	}
	if got, err := LoadDeepen4From(path); err != nil || got.ProtectedMode != DefaultDeepen4().ProtectedMode {
		t.Errorf("LoadDeepen4From oversize = %+v err %v, want defaults, nil", got, err)
	}
	if got, err := LoadDeepen5From(path); err != nil || got.DiffTabWidth != DefaultDeepen5().DiffTabWidth {
		t.Errorf("LoadDeepen5From oversize = %+v err %v, want defaults, nil", got, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != maxSettingsBytes+1 {
		t.Errorf("oversize file after loads = %v %v, want untouched", info, err)
	}

	// Exactly at the cap still loads.
	if err := os.WriteFile(path, pad(maxSettingsBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadFrom(path); err != nil || len(got.GitPath) == 0 {
		t.Errorf("LoadFrom at cap = gitPath len %d err %v, want loaded", len(got.GitPath), err)
	}

	// Save-merge over oversize rewrites cleanly (corrupt contract).
	if err := os.WriteFile(path, pad(maxSettingsBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveDeepen4To(path, DefaultDeepen4()); err != nil {
		t.Fatalf("SaveDeepen4To over oversize: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() > maxSettingsBytes {
		t.Errorf("after SaveDeepen4To size = %v %v, want small rewrite", info, err)
	}
	if err := os.WriteFile(path, pad(maxSettingsBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveDeepen5To(path, DefaultDeepen5()); err != nil {
		t.Fatalf("SaveDeepen5To over oversize: %v", err)
	}
	if got, err := LoadDeepen5From(path); err != nil || got.DiffTabWidth != DefaultDeepen5().DiffTabWidth {
		t.Errorf("LoadDeepen5From after rewrite = %+v err %v", got, err)
	}
}
