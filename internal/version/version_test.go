package version

import (
	"encoding/json"
	"os"
	"testing"
)

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.1.0", 0},
		{"v0.1.0", "0.1.0", 0},
		{"1.2", "1.2.0", 0},
		{"0.2.0", "0.1.9", 1},
		{"0.1.0", "0.2.0", -1},
		{"1.0.0", "1.0.0-beta.11", 1},
		{"1.0.0-beta.11", "1.0.0-beta.2", 1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0+build5", "1.0.0", 0},
		{"garbage", "0.1.0", -1},
		{"garbage", "also-garbage-", 0},
	}
	for _, c := range cases {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, v := range []string{"", "v", "1.2.3.4", "1.x.0", "-1.0.0", "1.0.0-"} {
		if _, _, err := Parse(v); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", v)
		}
	}
}

func TestIsNewerAndString(t *testing.T) {
	if !IsNewer("0.2.0", "0.1.0") || IsNewer("0.1.0", "0.1.0") ||
		IsNewer("0.1.0", "0.2.0") {
		t.Fatal("IsNewer wrong")
	}
	oldV, oldC := Version, Commit
	defer func() { Version, Commit = oldV, oldC }()
	Version, Commit = "0.1.0", ""
	if String() != "0.1.0" {
		t.Fatalf("String() = %q", String())
	}
	Commit = "abc1234"
	if String() != "0.1.0 (abc1234)" {
		t.Fatalf("String() = %q", String())
	}
}

// mygo.json carries the bundle-metadata version; it must match
// the source default here, or a plain `mygo build` would stamp
// a different version than the binary reports.
func TestMygoJSONVersionMatches(t *testing.T) {
	data, err := os.ReadFile("../../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Version string `json:"version"`
		Icon    string `json:"icon"`
		Main    string `json:"main"`
		MacOS   struct {
			SigningIdentity string `json:"signingIdentity"`
		} `json:"macos"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Version != Version {
		t.Fatalf("mygo.json version %q != internal/version %q", cfg.Version, Version)
	}
	if cfg.Main != "github.com/arixbit/headlane/cmd/headlane" || cfg.Icon == "" {
		t.Fatalf("mygo.json main/icon = %q/%q", cfg.Main, cfg.Icon)
	}
	// Ad-hoc signing is the decided stance (no paid Developer
	// account); a real identity here would be a policy change.
	if cfg.MacOS.SigningIdentity != "-" {
		t.Fatalf("signingIdentity = %q, want ad-hoc \"-\"", cfg.MacOS.SigningIdentity)
	}
}
