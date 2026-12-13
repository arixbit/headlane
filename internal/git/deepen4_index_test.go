package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// syntheticRepo builds n commits with git fast-import (one
// process, not n commits through the porcelain): every subject
// carries "synthetic", a groupNN token (i%20) and a unique
// uniqNNNN token; every 100th also carries "needle haystack";
// commit 1234's body carries "bodyword"; authors alternate
// alice/bob.
func syntheticRepo(t *testing.T, n int) (string, *Repo) {
	t.Helper()
	dir := initRepo(t)
	var stream strings.Builder
	for i := 0; i < n; i++ {
		author := "alice"
		if i%2 == 1 {
			author = "bob"
		}
		subject := fmt.Sprintf("synthetic change group%02d uniq%04d", i%20, i)
		if i%100 == 0 {
			subject += " needle haystack"
		}
		body := "shared body text"
		if i == 1234 {
			body += " bodyword"
		}
		message := subject + "\n\n" + body + "\n"
		content := fmt.Sprintf("content %d\n", i)
		stamp := 1700000000 + i*60
		fmt.Fprintf(&stream, "commit refs/heads/main\nmark :%d\n", i+1)
		fmt.Fprintf(&stream, "author %s <%s@example.com> %d +0000\n", author, author, stamp)
		fmt.Fprintf(&stream, "committer %s <%s@example.com> %d +0000\n", author, author, stamp)
		fmt.Fprintf(&stream, "data %d\n%s", len(message), message)
		if i > 0 {
			fmt.Fprintf(&stream, "from :%d\n", i)
		}
		fmt.Fprintf(&stream, "M 100644 inline f.txt\ndata %d\n%s\n", len(content), content)
	}
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stream.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git fast-import: %v\n%s", err, out)
	}
	return dir, openRepo(t, dir)
}

func TestSearchIndexSynthetic2000(t *testing.T) {
	dir, repo := syntheticRepo(t, 2000)
	ctx := context.Background()

	// Before any build: no index, search declines so the caller
	// falls back to SearchLog. Building is never implicit.
	if stats, fresh, err := repo.SearchIndexStatus(ctx); err != nil || fresh || stats.Commits != 0 {
		t.Fatalf("status before build = %+v fresh=%v err=%v", stats, fresh, err)
	}
	if _, used, err := repo.SearchLogIndexed(ctx, "needle", 0); err != nil || used {
		t.Fatalf("search before build used=%v err=%v, want fallback", used, err)
	}

	start := time.Now()
	stats, err := repo.BuildSearchIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("build 2000 commits: %v, stats=%+v", time.Since(start), stats)
	if stats.Commits != 2000 || stats.Tokens == 0 || stats.Bytes == 0 || stats.BuiltAt.IsZero() {
		t.Fatalf("stats = %+v", stats)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "headlane", "searchindex.json")); err != nil {
		t.Fatalf("index file: %v", err)
	}
	if got, fresh, err := repo.SearchIndexStatus(ctx); err != nil || !fresh || got.Commits != 2000 {
		t.Fatalf("status after build = %+v fresh=%v err=%v", got, fresh, err)
	}

	search := func(query string, limit int) []Commit {
		t.Helper()
		start := time.Now()
		commits, used, err := repo.SearchLogIndexed(ctx, query, limit)
		if err != nil || !used {
			t.Fatalf("SearchLogIndexed(%q) used=%v err=%v", query, used, err)
		}
		t.Logf("search %q: %d hits in %v", query, len(commits), time.Since(start))
		return commits
	}
	// Token AND across subject tokens; newest first.
	hits := search("needle haystack", 0)
	if len(hits) != 20 || !strings.Contains(hits[0].Subject, "uniq1900") ||
		!strings.Contains(hits[19].Subject, "uniq0000") {
		t.Fatalf("needle hits = %d, first/last %q / %q", len(hits),
			hits[0].Subject, hits[len(hits)-1].Subject)
	}
	if hits := search("synthetic group07", 0); len(hits) != 100 {
		t.Fatalf("group07 hits = %d, want 100", len(hits))
	}
	if hits := search("uniq1234", 0); len(hits) != 1 {
		t.Fatalf("uniq1234 hits = %d, want 1", len(hits))
	}
	// Body and author are indexed too.
	if hits := search("bodyword", 0); len(hits) != 1 ||
		!strings.Contains(hits[0].Subject, "uniq1234") {
		t.Fatalf("bodyword hits = %+v", hits)
	}
	if hits := search("bob synthetic", 5); len(hits) != 5 || hits[0].Author != "bob" {
		t.Fatalf("bob hits = %d author %q, want limit 5", len(hits), hits[0].Author)
	}
	// Whole-token semantics: a prefix is not a match, and the
	// empty answer still counts as the index answering.
	if hits := search("needl", 0); len(hits) != 0 {
		t.Fatalf("prefix query hits = %d, want 0", len(hits))
	}
	// Tokenless and hash-prefix queries decline to SearchLog.
	for _, q := range []string{"", "   ", "!!!", "deadbeef"} {
		if _, used, err := repo.SearchLogIndexed(ctx, q, 0); err != nil || used {
			t.Errorf("SearchLogIndexed(%q) used=%v err=%v, want fallback", q, used, err)
		}
	}

	// A new commit makes the index stale: status keeps the old
	// stats, search declines, rebuild refreshes.
	runGit(t, dir, "commit", "--allow-empty", "-m", "afterindex marker")
	if got, fresh, err := repo.SearchIndexStatus(ctx); err != nil || fresh || got.Commits != 2000 {
		t.Fatalf("stale status = %+v fresh=%v err=%v", got, fresh, err)
	}
	if _, used, err := repo.SearchLogIndexed(ctx, "needle", 0); err != nil || used {
		t.Fatalf("stale search used=%v err=%v, want fallback", used, err)
	}
	stats, err = repo.BuildSearchIndex(ctx)
	if err != nil || stats.Commits != 2001 {
		t.Fatalf("rebuild stats = %+v err=%v", stats, err)
	}
	if hits := search("afterindex", 0); len(hits) != 1 {
		t.Fatalf("afterindex hits = %d, want 1", len(hits))
	}

	// Delete is the opt-out; deleting twice is fine.
	if err := repo.DeleteSearchIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteSearchIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if _, fresh, err := repo.SearchIndexStatus(ctx); err != nil || fresh {
		t.Fatalf("status after delete fresh=%v err=%v", fresh, err)
	}
}

func TestSearchIndexCJKAndCorrupt(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "修复登录问题")
	write(t, dir, "a.txt", "two\n")
	commitAll(t, dir, "更新文档说明")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if _, err := repo.BuildSearchIndex(ctx); err != nil {
		t.Fatal(err)
	}
	hits, used, err := repo.SearchLogIndexed(ctx, "登录", 0)
	if err != nil || !used || len(hits) != 1 || hits[0].Subject != "修复登录问题" {
		t.Fatalf("CJK search = %+v used=%v err=%v", hits, used, err)
	}
	if hits, used, _ := repo.SearchLogIndexed(ctx, "修复 登录", 0); !used || len(hits) != 1 {
		t.Fatalf("CJK AND hits = %d used=%v", len(hits), used)
	}
	if hits, used, _ := repo.SearchLogIndexed(ctx, "登录 文档", 0); !used || len(hits) != 0 {
		t.Fatalf("CJK disjoint AND hits = %d used=%v, want 0", len(hits), used)
	}

	// Corrupt file: unusable, not an error.
	indexPath := filepath.Join(dir, ".git", "headlane", "searchindex.json")
	if err := os.WriteFile(indexPath, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stats, fresh, err := repo.SearchIndexStatus(ctx); err != nil || fresh || stats.Commits != 0 {
		t.Fatalf("corrupt status = %+v fresh=%v err=%v", stats, fresh, err)
	}
	if _, used, err := repo.SearchLogIndexed(ctx, "登录", 0); err != nil || used {
		t.Fatalf("corrupt search used=%v err=%v", used, err)
	}
	// Oversized file (sparse): refused by size before any read.
	f, err := os.Create(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxSearchIndexBytes + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, fresh, err := repo.SearchIndexStatus(ctx); err != nil || fresh {
		t.Fatalf("oversized status fresh=%v err=%v", fresh, err)
	}
}

func TestSearchIndexTokenization(t *testing.T) {
	got := indexTokens("Fix LOGIN-bug, v2.0 登录问题!")
	want := map[string]bool{
		"fix": true, "login": true, "bug": true, "v2": true, "0": true,
		"登": true, "录": true, "问": true, "题": true,
		"登录": true, "录问": true, "问题": true,
	}
	if len(got) != len(want) {
		t.Fatalf("indexTokens = %q", got)
	}
	for _, token := range got {
		if !want[token] {
			t.Errorf("unexpected token %q in %q", token, got)
		}
	}
	// Query side: CJK runs become bigrams only.
	if got := queryTokens("登录问题 fix"); strings.Join(got, ",") != "登录,录问,问题,fix" {
		t.Errorf("queryTokens = %q", got)
	}
	if MaxSearchIndexCommits != 300_000 || MaxSearchIndexBytes != 64<<20 {
		t.Error("caps drifted from the documented 300k commits / 64MiB")
	}
}

func TestSearchIndexEmptyRepo(t *testing.T) {
	dir := initRepo(t)
	repo := openRepo(t, dir)
	ctx := context.Background()
	stats, err := repo.BuildSearchIndex(ctx)
	if err != nil || stats.Commits != 0 {
		t.Fatalf("empty build = %+v err=%v", stats, err)
	}
	if _, fresh, err := repo.SearchIndexStatus(ctx); err != nil || !fresh {
		t.Fatalf("empty status fresh=%v err=%v", fresh, err)
	}
	if hits, used, err := repo.SearchLogIndexed(ctx, "anything", 0); err != nil || !used || len(hits) != 0 {
		t.Fatalf("empty search hits=%d used=%v err=%v", len(hits), used, err)
	}
	// The first commit stales it.
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first commit")
	if _, fresh, err := repo.SearchIndexStatus(ctx); err != nil || fresh {
		t.Fatalf("status after first commit fresh=%v err=%v, want stale", fresh, err)
	}
}
