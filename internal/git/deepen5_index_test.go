package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchIndexSubstringV2(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "fixes the login bug\n\nparser rewiring inside")
	write(t, dir, "a.txt", "two\n")
	commitAll(t, dir, "unrelated chore")
	write(t, dir, "a.txt", "three\n")
	commitAll(t, dir, "修复登录问题")
	// Trigram false-positive bait: "abcxy" trigrams abc+bcx+cxy
	// are all present, the substring is not. (Not a hex string:
	// a bare hex prefix declines to SearchLog by design.)
	write(t, dir, "a.txt", "four\n")
	commitAll(t, dir, "abcx cxy scattered")
	repo := openRepo(t, dir)
	ctx := context.Background()

	stats, err := repo.BuildSearchIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Commits != 4 || stats.Tokens == 0 || stats.Trigrams == 0 || stats.Reused != 0 {
		t.Fatalf("stats = %+v, want 4 commits, tokens+trigrams, no reuse on first build", stats)
	}

	search := func(query string) []Commit {
		t.Helper()
		hits, used, err := repo.SearchLogIndexed(ctx, query, 0)
		if err != nil || !used {
			t.Fatalf("SearchLogIndexed(%q) used=%v err=%v, want index answer", query, used, err)
		}
		return hits
	}
	// Substring, not whole-token: "fix" matches "fixes".
	if hits := search("fix"); len(hits) != 1 || hits[0].Subject != "fixes the login bug" {
		t.Fatalf("fix hits = %+v", hits)
	}
	if hits := search("logi pars"); len(hits) != 1 {
		t.Fatalf("logi+pars (subject+body substrings) hits = %d, want 1", len(hits))
	}
	if hits := search("test@exam"); len(hits) != 4 {
		t.Fatalf("email substring hits = %d, want 4", len(hits))
	}
	if hits := search("fix chore"); len(hits) != 0 {
		t.Fatalf("disjoint AND hits = %d, want 0", len(hits))
	}
	// Trigram candidates are verified: no substring, no hit.
	if hits := search("abcxy"); len(hits) != 0 {
		t.Fatalf("abcxy hits = %+v, want 0 (trigram collision only)", hits)
	}
	// CJK terms of any length via bigram/unigram postings,
	// substring-verified.
	if hits := search("登录"); len(hits) != 1 || hits[0].Subject != "修复登录问题" {
		t.Fatalf("登录 hits = %+v", hits)
	}
	if hits := search("登"); len(hits) != 1 {
		t.Fatalf("登 (single CJK) hits = %d, want 1", len(hits))
	}
	if hits := search("修复登录"); len(hits) != 1 {
		t.Fatalf("修复登录 hits = %d, want 1", len(hits))
	}
	if hits := search("登录 test"); len(hits) != 1 {
		t.Fatalf("登录+test hits = %d, want 1", len(hits))
	}
	if hits := search("问题修复"); len(hits) != 0 {
		t.Fatalf("问题修复 (not a substring) hits = %d, want 0", len(hits))
	}

	// Short non-CJK terms decline honestly to the fallback,
	// as do tokenless and hash-prefix queries.
	for _, q := range []string{"fi", "fix lo", "a", "!!!", "deadbeef", ""} {
		if _, used, err := repo.SearchLogIndexed(ctx, q, 0); err != nil || used {
			t.Errorf("SearchLogIndexed(%q) used=%v err=%v, want fallback", q, used, err)
		}
	}
}

func TestRefreshSearchIndexIfStale(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first commit")
	write(t, dir, "a.txt", "two\n")
	commitAll(t, dir, "second commit")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// No index: refresh never creates one.
	if stats, refreshed, err := repo.RefreshSearchIndexIfStale(ctx); err != nil || refreshed || stats.Commits != 0 {
		t.Fatalf("refresh with no index = %+v refreshed=%v err=%v", stats, refreshed, err)
	}
	if _, fresh, err := repo.SearchIndexStatus(ctx); err != nil || fresh {
		t.Fatalf("status after no-index refresh fresh=%v err=%v, want still no index", fresh, err)
	}

	if _, err := repo.BuildSearchIndex(ctx); err != nil {
		t.Fatal(err)
	}
	// Fresh: no rebuild.
	if stats, refreshed, err := repo.RefreshSearchIndexIfStale(ctx); err != nil || refreshed || stats.Commits != 2 {
		t.Fatalf("refresh fresh = %+v refreshed=%v err=%v", stats, refreshed, err)
	}

	// A new commit stales it; refresh rebuilds reusing the two
	// unchanged commits' tokenization.
	write(t, dir, "a.txt", "three\n")
	commitAll(t, dir, "third markercommit")
	if _, used, err := repo.SearchLogIndexed(ctx, "markercommit", 0); err != nil || used {
		t.Fatalf("stale search used=%v err=%v, want fallback", used, err)
	}
	stats, refreshed, err := repo.RefreshSearchIndexIfStale(ctx)
	if err != nil || !refreshed {
		t.Fatalf("refresh stale refreshed=%v err=%v", refreshed, err)
	}
	if stats.Commits != 3 || stats.Reused != 2 {
		t.Fatalf("refresh stats = %+v, want 3 commits, 2 reused", stats)
	}
	hits, used, err := repo.SearchLogIndexed(ctx, "markercommit", 0)
	if err != nil || !used || len(hits) != 1 {
		t.Fatalf("search after refresh hits=%d used=%v err=%v", len(hits), used, err)
	}
	// And now it is fresh again.
	if _, refreshed, err := repo.RefreshSearchIndexIfStale(ctx); err != nil || refreshed {
		t.Fatalf("second refresh refreshed=%v err=%v, want fresh no-op", refreshed, err)
	}
}

func TestSearchIndexV1FileIgnored(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "fixes things")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if _, err := repo.BuildSearchIndex(ctx); err != nil {
		t.Fatal(err)
	}
	// A v1 file (whole-token era) is unusable, not migrated:
	// status/search decline and auto-refresh does not revive it.
	indexPath := filepath.Join(dir, ".git", "headlane", "searchindex.json")
	v1 := `{"version":1,"fingerprint":"x","builtAt":"2026-01-01T00:00:00Z","commits":[],"postings":{}}` + "\n"
	if err := os.WriteFile(indexPath, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}
	if stats, fresh, err := repo.SearchIndexStatus(ctx); err != nil || fresh || stats.Commits != 0 {
		t.Fatalf("v1 status = %+v fresh=%v err=%v, want unusable", stats, fresh, err)
	}
	if _, used, err := repo.SearchLogIndexed(ctx, "fixes", 0); err != nil || used {
		t.Fatalf("v1 search used=%v err=%v, want fallback", used, err)
	}
	if _, refreshed, err := repo.RefreshSearchIndexIfStale(ctx); err != nil || refreshed {
		t.Fatalf("v1 refresh refreshed=%v err=%v, want no-op", refreshed, err)
	}
	// Explicit rebuild writes v2 and answers substrings again,
	// reusing nothing from the ignored v1 file.
	stats, err := repo.BuildSearchIndex(ctx)
	if err != nil || stats.Reused != 0 || stats.Trigrams == 0 {
		t.Fatalf("rebuild over v1 stats = %+v err=%v", stats, err)
	}
	data, err := os.ReadFile(indexPath)
	if err != nil || !strings.Contains(string(data), `"version":2`) ||
		!strings.Contains(string(data), `"trigrams"`) {
		t.Fatalf("index file is not v2 with trigrams: err=%v", err)
	}
	if hits, used, err := repo.SearchLogIndexed(ctx, "fix", 0); err != nil || !used || len(hits) != 1 {
		t.Fatalf("search after v2 rebuild hits=%d used=%v err=%v", len(hits), used, err)
	}
}
