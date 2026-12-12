package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// Presentation settings round-trip through the settings file and
// default to the pre-existing behaviour (all zero values).
func TestPresentationSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	want := Default()
	want.CompactRefs = true
	want.BranchSort = BranchSortIntelliSort
	want.DateFormat = DateRelative
	want.AuthorDisplay = AuthorNameEmail
	want.Language = LanguageZhCN
	if err := want.SaveTo(path); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if got.CompactRefs != want.CompactRefs ||
		got.BranchSort != want.BranchSort ||
		got.DateFormat != want.DateFormat ||
		got.AuthorDisplay != want.AuthorDisplay ||
		got.Language != want.Language {
		t.Fatalf("round trip = %+v, want presentation fields of %+v", got, want)
	}

	// A file written before these fields existed loads as the
	// defaults: no compact refs, caller order, absolute dates,
	// name only, English.
	old := filepath.Join(t.TempDir(), "old.json")
	if err := os.WriteFile(old,
		[]byte(`{"updateMethod":"merge"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = LoadFrom(old)
	if err != nil {
		t.Fatalf("LoadFrom old: %v", err)
	}
	if got.CompactRefs || got.BranchSort != "" || got.DateFormat != "" ||
		got.AuthorDisplay != "" || got.Language != "" {
		t.Fatalf("old file presentation = %+v, want all defaults", got)
	}
}

// Invalid presentation values normalise to the defaults, valid
// ones are canonicalised (case/space forgiven, zh-cn -> zh-CN,
// an explicit author "name" -> "").
func TestPresentationNormalization(t *testing.T) {
	got := Settings{
		BranchSort:    " sideways ",
		DateFormat:    "epoch",
		AuthorDisplay: "initials",
		Language:      "fr",
	}.Normalized()
	if got.BranchSort != "" || got.DateFormat != "" ||
		got.AuthorDisplay != "" || got.Language != "" {
		t.Fatalf("invalid values = %+v, want defaults", got)
	}

	got = Settings{
		BranchSort:    " IntelliSort ",
		DateFormat:    "RELATIVE",
		AuthorDisplay: "Name-Email",
		Language:      " zh-cn ",
	}.Normalized()
	if got.BranchSort != BranchSortIntelliSort ||
		got.DateFormat != DateRelative ||
		got.AuthorDisplay != AuthorNameEmail ||
		got.Language != LanguageZhCN {
		t.Fatalf("canonicalised = %+v", got)
	}

	got = Settings{
		BranchSort: BranchSortName, DateFormat: DateAbsolute,
		AuthorDisplay: "name", Language: LanguageEN,
	}.Normalized()
	if got.BranchSort != BranchSortName || got.DateFormat != DateAbsolute ||
		got.AuthorDisplay != "" || got.Language != LanguageEN {
		t.Fatalf("explicit defaults = %+v", got)
	}
}

func TestSortBranchNames(t *testing.T) {
	in := []string{"release/10", "Release/2", "main", "feature-3",
		"feature/10", "feature_2", "bugfix/a", "bugfix/B"}

	// Default (and invalid) modes keep the caller's order and
	// never mutate the input.
	for _, mode := range []string{"", "recent", "bogus"} {
		got := SortBranchNames(in, mode)
		if !reflect.DeepEqual(got, in) {
			t.Fatalf("mode %q = %v, want unchanged %v", mode, got, in)
		}
		got[0] = "mutated"
		if in[0] == "mutated" {
			t.Fatalf("mode %q returned the input slice, not a copy", mode)
		}
	}

	// Plain name order is byte-wise: capitals before lowercase,
	// "10" before "2".
	wantName := []string{"Release/2", "bugfix/B", "bugfix/a",
		"feature-3", "feature/10", "feature_2", "main", "release/10"}
	if got := SortBranchNames(in, BranchSortName); !reflect.DeepEqual(got, wantName) {
		t.Fatalf("name sort = %v, want %v", got, wantName)
	}

	// IntelliSort: numeric segments by value across separators,
	// text case-insensitively (bugfix/a before bugfix/B,
	// Release/2 before release/10).
	wantIntelli := []string{"bugfix/a", "bugfix/B", "feature_2",
		"feature-3", "feature/10", "main", "Release/2", "release/10"}
	if got := SortBranchNames(in, BranchSortIntelliSort); !reflect.DeepEqual(got, wantIntelli) {
		t.Fatalf("intellisort = %v, want %v", got, wantIntelli)
	}

	// Prefix, number-before-text, leading zeros, nil/empty.
	if got := SortBranchNames(
		[]string{"release/rc", "release", "release/1"},
		BranchSortIntelliSort); !reflect.DeepEqual(got,
		[]string{"release", "release/1", "release/rc"}) {
		t.Fatalf("prefix intellisort = %v", got)
	}
	if got := SortBranchNames(nil, BranchSortIntelliSort); got != nil {
		t.Fatalf("nil in = %v, want nil", got)
	}
	if got := SortBranchNames([]string{}, BranchSortName); len(got) != 0 {
		t.Fatalf("empty in = %v, want empty", got)
	}
}

func TestCompactRefLabel(t *testing.T) {
	cases := []struct{ in, compact string }{
		{"refs/heads/feature/x", "feature/x"},
		{"refs/remotes/origin/feature/x", "feature/x"},
		{"refs/remotes/upstream/main", "main"},
		{"remotes/origin/main", "main"},
		{"origin/feature/x", "feature/x"},
		{"origin/main", "main"},
		// Untouched even when compact: tags, HEAD, stash refs,
		// plain and non-origin-prefixed branch names.
		{"tag: v1.0", "tag: v1.0"},
		{"refs/tags/v1.0", "refs/tags/v1.0"},
		{"HEAD", "HEAD"},
		{"stash@{0}", "stash@{0}"},
		{"feature/x", "feature/x"},
		{"upstream/main", "upstream/main"},
		{"origin", "origin"},
		{"origin/", "origin/"},
		{"refs/heads/", "refs/heads/"},
		{"", ""},
	}
	for _, c := range cases {
		if got := CompactRefLabel(c.in, true); got != c.compact {
			t.Errorf("CompactRefLabel(%q, true) = %q, want %q",
				c.in, got, c.compact)
		}
		if got := CompactRefLabel(c.in, false); got != c.in {
			t.Errorf("CompactRefLabel(%q, false) = %q, want unchanged",
				c.in, got)
		}
	}
}

func TestFormatAuthor(t *testing.T) {
	cases := []struct{ name, email, mode, want string }{
		{"YiYi", "y@example.com", "", "YiYi"},
		{"YiYi", "y@example.com", "name", "YiYi"},
		{"YiYi", "y@example.com", AuthorEmail, "y@example.com"},
		{"YiYi", "y@example.com", AuthorNameEmail, "YiYi <y@example.com>"},
		{"YiYi", "y@example.com", "bogus", "YiYi"},
		// Missing parts fall back to whichever exists.
		{"", "y@example.com", "", "y@example.com"},
		{"YiYi", "", AuthorEmail, "YiYi"},
		{"", "y@example.com", AuthorNameEmail, "y@example.com"},
		{"YiYi", "", AuthorNameEmail, "YiYi"},
		{"  YiYi ", " y@example.com ", AuthorNameEmail, "YiYi <y@example.com>"},
		{"", "", AuthorNameEmail, ""},
	}
	for _, c := range cases {
		if got := FormatAuthor(c.name, c.email, c.mode); got != c.want {
			t.Errorf("FormatAuthor(%q, %q, %q) = %q, want %q",
				c.name, c.email, c.mode, got, c.want)
		}
	}
}

func TestFormatDate(t *testing.T) {
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	absolute := now.Local().Format("2006-01-02 15:04")
	for _, mode := range []string{"", DateAbsolute, "bogus"} {
		if got := FormatDate(now, now, mode); got != absolute {
			t.Errorf("FormatDate mode %q = %q, want %q", mode, got, absolute)
		}
	}
	relative := []struct {
		age  time.Duration
		want string
	}{
		{30 * time.Second, "just now"},
		{5 * time.Minute, "5m ago"},
		{119 * time.Minute, "1h ago"},
		{3 * time.Hour, "3h ago"},
		{49 * time.Hour, "2d ago"},
		{90 * 24 * time.Hour, "3mo ago"},
		{800 * 24 * time.Hour, "2y ago"},
		{-3 * time.Hour, "in 3h"},
		{-30 * time.Second, "just now"},
	}
	for _, c := range relative {
		if got := FormatDate(now.Add(-c.age), now, DateRelative); got != c.want {
			t.Errorf("FormatDate age %v = %q, want %q", c.age, got, c.want)
		}
	}
	if got := FormatDate(time.Time{}, now, DateRelative); got != "" {
		t.Errorf("zero time = %q, want empty", got)
	}
}
