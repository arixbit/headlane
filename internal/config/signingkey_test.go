package config

import (
	"path/filepath"
	"testing"
)

func TestCommitSigningKeyRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	settings := Default()
	settings.CommitSigningKey = "  ABCDEF0123456789  "
	if err := settings.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CommitSigningKey != "ABCDEF0123456789" {
		t.Errorf("CommitSigningKey = %q, want trimmed round-trip",
			loaded.CommitSigningKey)
	}
}
