package config

import (
	"path/filepath"
	"testing"
)

func TestExternalDiffCommandRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	settings := Default()
	settings.ExternalDiffCommand = "  code --diff {local} {remote}  "
	if err := settings.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	// Surrounding whitespace is trimmed by normalization; the
	// command itself survives the round trip.
	if loaded.ExternalDiffCommand != "code --diff {local} {remote}" {
		t.Fatalf("ExternalDiffCommand = %q", loaded.ExternalDiffCommand)
	}
	if got := Default().Normalized().ExternalDiffCommand; got != "" {
		t.Fatalf("default ExternalDiffCommand = %q, want empty", got)
	}
}
