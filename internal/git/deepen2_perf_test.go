package git

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommitGraphInfoAndWrite(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	write(t, dir, "b.txt", "two\n")
	commitAll(t, dir, "second")
	repo := openRepo(t, dir)
	ctx := context.Background()

	info, err := repo.CommitGraphInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Exists || info.Size != 0 || !info.ModTime.IsZero() || info.Chained {
		t.Fatalf("before write: %+v, want no graph", info)
	}
	if !strings.HasSuffix(info.Path, filepath.Join("objects", "info", "commit-graph")) {
		t.Fatalf("path = %q, want objects/info/commit-graph", info.Path)
	}

	if err := repo.WriteCommitGraph(ctx); err != nil {
		t.Fatal(err)
	}
	info, err = repo.CommitGraphInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Exists || info.Size <= 0 || info.ModTime.IsZero() {
		t.Fatalf("after write: %+v, want existing graph with size and mtime", info)
	}
	// Writing again over an existing graph is fine.
	if err := repo.WriteCommitGraph(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorsAndCache(t *testing.T) {
	dir := initRepo(t) // commitAll authors as test <test@example.com> (runGit env)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	write(t, dir, "b.txt", "two\n")
	commitAll(t, dir, "second")
	commitAs(t, dir, "c.txt", "Bob", "2026-12-12T10:00:00+08:00", "third")
	repo := openRepo(t, dir)
	ctx := context.Background()

	authors, err := repo.Authors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 2 ||
		authors[0] != (AuthorInfo{Name: "test", Email: "test@example.com", Count: 2}) ||
		authors[1] != (AuthorInfo{Name: "Bob", Email: "bob@example.com", Count: 1}) {
		t.Fatalf("authors = %+v, want test×2 then Bob×1", authors)
	}

	// The cache file exists and a second call serves from it:
	// tamper with the cached authors (fingerprint untouched) and
	// the tampered values come back, proving the hit.
	file := filepath.Join(dir, ".git", "headlane", "authors.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("authors cache not written: %v", err)
	}
	var cache authorsCache
	if err := json.Unmarshal(data, &cache); err != nil {
		t.Fatal(err)
	}
	if cache.Fingerprint == "" {
		t.Fatal("cache fingerprint is empty")
	}
	cache.Authors = []authorCacheItem{{Name: "Tampered", Email: "t@example.com", Count: 99}}
	tampered, _ := json.Marshal(cache)
	if err := os.WriteFile(file, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	authors, err = repo.Authors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 1 || authors[0].Name != "Tampered" {
		t.Fatalf("authors = %+v, want the cached (tampered) entry", authors)
	}

	// A new commit moves HEAD and the refs: the stale cache is
	// ignored and the real authors return, Carol included.
	commitAs(t, dir, "d.txt", "Carol", "2026-12-12T11:00:00+08:00", "fourth")
	authors, err = repo.Authors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 3 || authors[0].Name != "test" || authors[0].Count != 2 {
		t.Fatalf("authors after new commit = %+v, want 3 real authors", authors)
	}
	foundCarol := false
	for _, a := range authors {
		if a.Name == "Carol" && a.Count == 1 {
			foundCarol = true
		}
	}
	if !foundCarol {
		t.Fatalf("authors = %+v, want Carol×1", authors)
	}

	// A corrupt cache is recomputed, never an error.
	if err := os.WriteFile(file, []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if authors, err = repo.Authors(ctx); err != nil || len(authors) != 3 {
		t.Fatalf("authors with corrupt cache = %+v, %v", authors, err)
	}
}

func TestAuthorsEmptyRepo(t *testing.T) {
	dir := initRepo(t)
	repo := openRepo(t, dir)
	authors, err := repo.Authors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 0 {
		t.Fatalf("authors = %+v, want empty", authors)
	}
}

func statusPaths(changes []Change) map[string]Change {
	out := make(map[string]Change, len(changes))
	for _, c := range changes {
		out[c.Path] = c
	}
	return out
}

func TestStatusCachedHitAndFingerprintInvalidation(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	changes, err := repo.StatusCached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Fatalf("clean repo status = %+v", changes)
	}
	if hits, misses := repo.StatusCacheStats(); hits != 0 || misses != 1 {
		t.Fatalf("stats = %d/%d, want 0 hits 1 miss", hits, misses)
	}

	// A bare worktree change inside the TTL is served stale —
	// the documented trade-off — and counts as a hit.
	write(t, dir, "new.txt", "new\n")
	changes, err = repo.StatusCached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := statusPaths(changes)["new.txt"]; ok {
		t.Fatalf("cached status saw new.txt inside TTL: %+v", changes)
	}
	if hits, misses := repo.StatusCacheStats(); hits != 1 || misses != 1 {
		t.Fatalf("stats = %d/%d, want 1 hit 1 miss", hits, misses)
	}

	// Staging moves the index: fingerprint invalidation, the
	// staged file appears at once despite the TTL.
	runGit(t, dir, "add", "new.txt")
	changes, err = repo.StatusCached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := statusPaths(changes)["new.txt"]; !ok || !c.Staged() {
		t.Fatalf("after stage status = %+v, want staged new.txt", changes)
	}
	if hits, misses := repo.StatusCacheStats(); hits != 1 || misses != 2 {
		t.Fatalf("stats = %d/%d, want 1 hit 2 misses", hits, misses)
	}

	// A commit moves HEAD: invalidated at once, and the
	// worktree file written alongside is seen on the recompute.
	runGit(t, dir, "commit", "-m", "add new")
	write(t, dir, "later.txt", "later\n")
	changes, err = repo.StatusCached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := statusPaths(changes)["later.txt"]; !ok {
		t.Fatalf("after commit status = %+v, want later.txt", changes)
	}
	if hits, misses := repo.StatusCacheStats(); hits != 1 || misses != 3 {
		t.Fatalf("stats = %d/%d, want 1 hit 3 misses", hits, misses)
	}

	// Explicit invalidation forces the next call to recompute.
	write(t, dir, "forced.txt", "forced\n")
	repo.InvalidateStatusCache()
	changes, err = repo.StatusCached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := statusPaths(changes)["forced.txt"]; !ok {
		t.Fatalf("after invalidate status = %+v, want forced.txt", changes)
	}
}

func TestStatusCachedTTLExpiry(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	now := time.Now()
	statusCacheNow = func() time.Time { return now }
	defer func() { statusCacheNow = time.Now }()

	if _, err := repo.StatusCached(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "new.txt", "new\n")
	changes, err := repo.StatusCached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Fatalf("inside TTL status = %+v, want cached clean", changes)
	}
	now = now.Add(StatusCacheTTL + time.Second)
	changes, err = repo.StatusCached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := statusPaths(changes)["new.txt"]; !ok {
		t.Fatalf("after TTL status = %+v, want new.txt", changes)
	}
	if hits, misses := repo.StatusCacheStats(); hits != 1 || misses != 2 {
		t.Fatalf("stats = %d/%d, want 1 hit 2 misses", hits, misses)
	}
}

func TestSignaturesForAndCache(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	first := gitOut(t, dir, "rev-parse", "HEAD")
	write(t, dir, "b.txt", "two\n")
	commitAll(t, dir, "second")
	second := gitOut(t, dir, "rev-parse", "HEAD")
	repo := openRepo(t, dir)
	ctx := context.Background()

	// Empty input: empty map, no git needed.
	if sigs, err := repo.SignaturesFor(ctx, nil); err != nil || len(sigs) != 0 {
		t.Fatalf("empty input = %v, %v", sigs, err)
	}

	// Full hash, short hash and a duplicate: two entries, both
	// unsigned (N), keyed by full hash.
	sigs, err := repo.SignaturesFor(ctx, []string{first, second[:8], second})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 2 || sigs[first].Code != "N" || sigs[second].Code != "N" ||
		sigs[first].Signer != "" || sigs[first].Badge() != "" {
		t.Fatalf("signatures = %+v, want two unsigned", sigs)
	}

	// N is definitive and cached; tampering the cache proves the
	// next call is served from it.
	file := filepath.Join(dir, ".git", "headlane", "sigcache.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("sigcache not written: %v", err)
	}
	var cache sigCache
	if err := json.Unmarshal(data, &cache); err != nil {
		t.Fatal(err)
	}
	if cache.Entries[first].Code != "N" || cache.Entries[second].Code != "N" {
		t.Fatalf("cache entries = %+v, want both N", cache.Entries)
	}
	cache.Entries[first] = sigCacheEntry{Code: "G", Signer: "Cached Signer"}
	tampered, _ := json.Marshal(cache)
	if err := os.WriteFile(file, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	sigs, err = repo.SignaturesFor(ctx, []string{first})
	if err != nil {
		t.Fatal(err)
	}
	if sigs[first].Code != "G" || sigs[first].Signer != "Cached Signer" ||
		sigs[first].Badge() != "✓" {
		t.Fatalf("cached signature = %+v, want tampered G", sigs[first])
	}

	// Unresolvable inputs are errors naming them.
	if _, err := repo.SignaturesFor(ctx, []string{"deadbeef"}); err == nil ||
		!strings.Contains(err.Error(), "deadbeef") {
		t.Fatalf("unknown hash error = %v", err)
	}
	if _, err := repo.SignaturesFor(ctx, []string{"-x"}); err == nil {
		t.Fatal("flag-shaped hash accepted")
	}
}

func TestCacheableSignatureCode(t *testing.T) {
	for _, code := range []string{"G", "B", "U", "X", "Y", "R", "N"} {
		if !cacheableSignatureCode(code) {
			t.Errorf("code %s should be cacheable", code)
		}
	}
	// E (cannot be checked) must never be cached: importing the
	// missing key can change the verdict.
	for _, code := range []string{"E", "", "?"} {
		if cacheableSignatureCode(code) {
			t.Errorf("code %q should not be cacheable", code)
		}
	}
}

func TestShallowDeepenUnshallow(t *testing.T) {
	src := initRepo(t)
	for i, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		write(t, src, name, name+"\n")
		commitAll(t, src, "commit "+name)
		_ = i
	}
	parent := t.TempDir()
	runGit(t, parent, "clone", "--depth", "1", "file://"+src, "shallow")
	dir := filepath.Join(parent, "shallow")
	repo := openRepo(t, dir)
	ctx := context.Background()

	shallow, err := repo.IsShallow(ctx)
	if err != nil || !shallow {
		t.Fatalf("IsShallow = %v, %v; want true", shallow, err)
	}
	info, err := repo.ShallowInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Shallow || info.Depth != 1 || info.Boundary != 1 || info.Remote != "origin" {
		t.Fatalf("ShallowInfo = %+v, want shallow depth 1 boundary 1 origin", info)
	}
	if err := repo.Deepen(ctx, 0); err == nil {
		t.Fatal("Deepen(0) accepted")
	}
	if err := repo.Deepen(ctx, 2); err != nil {
		t.Fatal(err)
	}
	info, err = repo.ShallowInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Shallow || info.Depth != 3 {
		t.Fatalf("after Deepen(2): %+v, want shallow depth 3", info)
	}

	if err := repo.Unshallow(ctx); err != nil {
		t.Fatal(err)
	}
	info, err = repo.ShallowInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Shallow || info.Depth != 0 {
		t.Fatalf("after Unshallow: %+v, want complete", info)
	}
	if got := gitOut(t, dir, "rev-list", "--count", "HEAD"); got != "4" {
		t.Fatalf("commit count after unshallow = %s, want 4", got)
	}
	// Refusals on a complete repository name the fact.
	if err := repo.Unshallow(ctx); err == nil ||
		!strings.Contains(err.Error(), "not shallow") {
		t.Fatalf("second Unshallow error = %v", err)
	}
	if err := repo.Deepen(ctx, 1); err == nil ||
		!strings.Contains(err.Error(), "not shallow") {
		t.Fatalf("Deepen on complete error = %v", err)
	}
}

func TestPartialCloneInfo(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	info, err := repo.PartialCloneInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Partial || info.PromisorRemote != "" || info.Filter != "" {
		t.Fatalf("normal repo partial info = %+v, want not partial", info)
	}

	// The config a --filter=blob:none clone writes.
	runGit(t, dir, "config", "remote.origin.url", "file:///elsewhere")
	runGit(t, dir, "config", "remote.origin.promisor", "true")
	runGit(t, dir, "config", "remote.origin.partialclonefilter", "blob:none")
	info, err = repo.PartialCloneInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Partial || info.PromisorRemote != "origin" || info.Filter != "blob:none" {
		t.Fatalf("partial info = %+v, want origin blob:none", info)
	}
}

func TestSearchLogRangeAndPath(t *testing.T) {
	dir := initRepo(t)
	c1 := commitAs(t, dir, "a.txt", "Alice", "2026-12-10T10:00:00+08:00", "add a")
	c2 := commitAs(t, dir, "sub/b.txt", "Alice", "2026-12-10T11:00:00+08:00", "add b")
	write(t, dir, "a.txt", "changed\n")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-m", "change a")
	c3 := gitOut(t, dir, "rev-parse", "HEAD")
	// A side branch off c1 for the symmetric-difference range.
	runGit(t, dir, "branch", "side", c1)
	runGit(t, dir, "checkout", "-q", "side")
	commitAs(t, dir, "d.txt", "Alice", "2026-12-10T12:00:00+08:00", "side d")
	runGit(t, dir, "checkout", "-q", "main")
	repo := openRepo(t, dir)
	ctx := context.Background()

	search := func(q LogQuery) []string {
		t.Helper()
		commits, err := repo.SearchLog(ctx, q)
		if err != nil {
			t.Fatalf("SearchLog(%+v): %v", q, err)
		}
		return logSubjects(commits)
	}

	// A..B: reachable from B, not from A; A itself excluded.
	if got := search(LogQuery{Range: c1 + ".." + c3}); !equalStrings(got, []string{"change a", "add b"}) {
		t.Fatalf("range c1..c3 = %v", got)
	}
	// Endpoint names resolve like revs.
	if got := search(LogQuery{Range: "main~2..main"}); !equalStrings(got, []string{"change a", "add b"}) {
		t.Fatalf("range main~2..main = %v", got)
	}
	// A...B: symmetric difference — side's commit and main's two,
	// not the shared base.
	got := search(LogQuery{Range: "main...side"})
	if len(got) != 3 {
		t.Fatalf("range main...side = %v, want 3 commits", got)
	}
	for _, subject := range got {
		if subject == "add a" {
			t.Fatalf("range main...side includes merge base: %v", got)
		}
	}
	// Empty range is a valid empty result.
	if got := search(LogQuery{Range: c3 + ".." + c3}); len(got) != 0 {
		t.Fatalf("range c3..c3 = %v, want empty", got)
	}

	// Path: file history across the whole revision set, and a
	// directory meaning its subtree.
	if got := search(LogQuery{Path: "a.txt"}); !equalStrings(got, []string{"change a", "add a"}) {
		t.Fatalf("path a.txt = %v", got)
	}
	if got := search(LogQuery{Path: "sub"}); !equalStrings(got, []string{"add b"}) {
		t.Fatalf("path sub = %v", got)
	}
	// A path that never existed matches nothing, not an error.
	if got := search(LogQuery{Path: "nope.txt"}); len(got) != 0 {
		t.Fatalf("path nope.txt = %v, want empty", got)
	}
	// Range and Path combine by AND.
	if got := search(LogQuery{Range: c1 + ".." + c3, Path: "a.txt"}); !equalStrings(got, []string{"change a"}) {
		t.Fatalf("range+path = %v", got)
	}
	// Text combines too: "add" inside the range matches only add b.
	if got := search(LogQuery{Range: c1 + ".." + c3, Text: "add"}); !equalStrings(got, []string{"add b"}) {
		t.Fatalf("range+text = %v", got)
	}
	// Hash-prefix Text: inside the range it matches, outside it
	// does not, and a commit that did not touch the path does not.
	if got := search(LogQuery{Range: c1 + ".." + c3, Text: c2[:8]}); !equalStrings(got, []string{"add b"}) {
		t.Fatalf("range+hash inside = %v", got)
	}
	if got := search(LogQuery{Range: c1 + ".." + c3, Text: c1[:8]}); len(got) != 0 {
		t.Fatalf("range+hash outside = %v, want empty", got)
	}
	if got := search(LogQuery{Path: "a.txt", Text: c2[:8]}); len(got) != 0 {
		t.Fatalf("path+hash untouched = %v, want empty", got)
	}
	if got := search(LogQuery{Path: "a.txt", Text: c3[:8]}); !equalStrings(got, []string{"change a"}) {
		t.Fatalf("path+hash touched = %v", got)
	}

	// Validation: every malformed range/path is an error.
	for _, q := range []LogQuery{
		{Range: "main"},
		{Range: "..main"},
		{Range: "main.."},
		{Range: "nope..main"},
		{Range: "-x..main"},
		{Range: "main..side..main"},
		{Range: "main..main", Branch: "main"},
		{Path: "../outside.txt"},
		{Path: "/absolute.txt"},
		{Path: "-x"},
		{Path: ":(exclude)a.txt"},
		{Path: "."},
	} {
		if _, err := repo.SearchLog(ctx, q); err == nil {
			t.Errorf("SearchLog(%+v) accepted, want error", q)
		}
	}
}
