package git

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// gitOut runs git in dir and returns trimmed stdout.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitAs writes file, commits everything with the given author
// and date (author and committer), and returns the commit hash.
// Extra message paragraphs follow the subject.
func commitAs(t *testing.T, dir, file, author, date, subject string, body ...string) string {
	t.Helper()
	write(t, dir, file, subject+"\n")
	runGit(t, dir, "add", "-A")
	args := []string{"commit", "-m", subject}
	for _, paragraph := range body {
		args = append(args, "-m", paragraph)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	email := strings.ToLower(strings.Fields(author)[0]) + "@example.com"
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME="+author, "GIT_AUTHOR_EMAIL="+email,
		"GIT_COMMITTER_NAME="+author, "GIT_COMMITTER_EMAIL="+email,
		"GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit %q: %v\n%s", subject, err, out)
	}
	return gitOut(t, dir, "rev-parse", "HEAD")
}

func logSubjects(commits []Commit) []string {
	out := make([]string, len(commits))
	for i, c := range commits {
		out[i] = c.Subject
	}
	return out
}

func logHashes(commits []Commit) []string {
	out := make([]string, len(commits))
	for i, c := range commits {
		out[i] = c.Hash
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestLogPagePagination(t *testing.T) {
	dir := initRepo(t)
	for i := 1; i <= 5; i++ {
		write(t, dir, "a.txt", strings.Repeat("x", i)+"\n")
		commitAll(t, dir, "commit "+string(rune('0'+i)))
	}
	repo := openRepo(t, dir)
	ctx := context.Background()

	page, err := repo.LogPage(ctx, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 5 || page.Offset != 0 || !page.HasMore ||
		!equalStrings(logSubjects(page.Commits), []string{"commit 5", "commit 4"}) {
		t.Fatalf("page(0,2) = %+v", page)
	}
	page, err = repo.LogPage(ctx, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 5 || page.Offset != 2 || !page.HasMore ||
		!equalStrings(logSubjects(page.Commits), []string{"commit 3", "commit 2"}) {
		t.Fatalf("page(2,2) = %+v", page)
	}
	// Exact final page: one short, no more.
	page, err = repo.LogPage(ctx, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	if page.HasMore || !equalStrings(logSubjects(page.Commits), []string{"commit 1"}) {
		t.Fatalf("page(4,2) = %+v", page)
	}
	// Offset at and past the end: empty, real total, no error.
	for _, offset := range []int{5, 100} {
		page, err = repo.LogPage(ctx, offset, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Commits) != 0 || page.Total != 5 || page.HasMore || page.Offset != offset {
			t.Fatalf("page(%d,2) = %+v", offset, page)
		}
	}
	// Default limit and clamped offset.
	page, err = repo.LogPage(ctx, -3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Offset != 0 || len(page.Commits) != 5 || page.HasMore {
		t.Fatalf("page(-3,0) = %+v", page)
	}

	// Pages concatenate to the unpaged Log (no stashes here).
	var paged []string
	for offset := 0; ; offset += 2 {
		page, err = repo.LogPage(ctx, offset, 2)
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, logHashes(page.Commits)...)
		if !page.HasMore {
			break
		}
	}
	all, err := repo.Log(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(paged, logHashes(all)) {
		t.Fatalf("paged %v != Log %v", paged, logHashes(all))
	}
}

func TestLogPageTotalBranchesTagsRemotesDetached(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	write(t, dir, "a.txt", "two\n")
	commitAll(t, dir, "second")

	// Unmerged branch tip counts.
	runGit(t, dir, "checkout", "-qb", "feature")
	write(t, dir, "b.txt", "feat\n")
	commitAll(t, dir, "feature work")
	runGit(t, dir, "checkout", "-q", "main")

	// A commit only a tag points at counts.
	runGit(t, dir, "checkout", "-q", "--detach", "main")
	write(t, dir, "c.txt", "tagged\n")
	commitAll(t, dir, "tagged only")
	runGit(t, dir, "tag", "v1")
	runGit(t, dir, "checkout", "-q", "main")

	// A commit only a remote branch points at counts.
	runGit(t, dir, "checkout", "-q", "--detach", "main")
	write(t, dir, "d.txt", "remote\n")
	commitAll(t, dir, "remote only")
	remoteOnly := gitOut(t, dir, "rev-parse", "HEAD")
	runGit(t, dir, "update-ref", "refs/remotes/origin/topic", remoteOnly)
	runGit(t, dir, "checkout", "-q", "main")

	repo := openRepo(t, dir)
	page, err := repo.LogPage(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	// first, second, feature work, tagged only, remote only.
	if page.Total != 5 || len(page.Commits) != 5 {
		t.Fatalf("total = %d, commits = %v, want 5", page.Total, logSubjects(page.Commits))
	}

	// Detached HEAD commit on no branch or tag counts too.
	runGit(t, dir, "checkout", "-q", "--detach", "main")
	write(t, dir, "e.txt", "detached\n")
	commitAll(t, dir, "detached only")
	repo = openRepo(t, dir)
	if repo.Branch != "" {
		t.Fatalf("setup: branch = %q, want detached", repo.Branch)
	}
	page, err = repo.LogPage(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 6 || logIndex(page.Commits, repo.Head) < 0 {
		t.Fatalf("detached page total = %d, commits = %v", page.Total, logSubjects(page.Commits))
	}
}

func TestLogPageEmptyRepo(t *testing.T) {
	repo := openRepo(t, initRepo(t))
	ctx := context.Background()
	for _, offset := range []int{0, 10} {
		page, err := repo.LogPage(ctx, offset, 2)
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 0 || len(page.Commits) != 0 || page.HasMore {
			t.Fatalf("empty page(%d) = %+v", offset, page)
		}
	}
	rows, err := repo.StashRows(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatalf("StashRows empty = %+v, %v", rows, err)
	}
	commits, err := repo.SearchLog(ctx, LogQuery{Text: "anything"})
	if err != nil || len(commits) != 0 {
		t.Fatalf("SearchLog empty = %+v, %v", commits, err)
	}
	if _, err := repo.SearchLog(ctx, LogQuery{Branch: "main"}); err == nil ||
		!strings.Contains(err.Error(), "main") {
		t.Fatalf("SearchLog branch in empty repo err = %v, want naming main", err)
	}
}

func TestLogPageStashRowsAndSpliceMatchLog(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()
	base := repo.Head
	write(t, dir, "a.txt", "two\n")
	if err := repo.StashPush(ctx, "work in progress", false, false); err != nil {
		t.Fatal(err)
	}

	// The page is raw history: the stash is neither a row nor
	// part of the total.
	page, err := repo.LogPage(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Commits) != 1 || page.Commits[0].StashRef != "" {
		t.Fatalf("page with stash = %+v", page)
	}

	rows, err := repo.StashRows(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("StashRows = %+v, %v", rows, err)
	}
	row := rows[0]
	if row.StashRef != "stash@{0}" || row.Subject != "work in progress" ||
		row.Refs != "" || len(row.Parents) != 1 || row.Parents[0] != base {
		t.Fatalf("stash row = %+v", row)
	}

	spliced := SpliceStashes(page.Commits, rows)
	all, err := repo.Log(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(logHashes(spliced), logHashes(all)) {
		t.Fatalf("spliced %v != Log %v", logHashes(spliced), logHashes(all))
	}
}

func TestSpliceStashesPure(t *testing.T) {
	commits := []Commit{{Hash: "c3"}, {Hash: "c2"}, {Hash: "c1"}}
	// Newest first: a stash on a stash, two on c2, one whose
	// base is outside the list.
	rows := []Commit{
		{Hash: "sNested", StashRef: "stash@{0}", Parents: []string{"sNew", "idx"}},
		{Hash: "sNew", StashRef: "stash@{1}", Parents: []string{"c2"}},
		{Hash: "sOld", StashRef: "stash@{2}", Parents: []string{"c2"}},
		{Hash: "sOut", StashRef: "stash@{3}", Parents: []string{"missing"}},
	}
	got := SpliceStashes(commits, rows)
	want := []string{"c3", "sNested", "sNew", "sOld", "c2", "c1", "sOut"}
	if !equalStrings(logHashes(got), want) {
		t.Fatalf("spliced = %v, want %v", logHashes(got), want)
	}
	// Extra parents are trimmed on inserted rows; inputs intact.
	if len(got[1].Parents) != 1 || len(rows[0].Parents) != 2 {
		t.Fatalf("parents trimmed wrong: got %v, input %v", got[1].Parents, rows[0].Parents)
	}

	// A stash already in the list is marked, not duplicated, and
	// keeps its decoration.
	present := []Commit{
		{Hash: "x", Subject: "orig", Refs: "tag: v1", Parents: []string{"p", "idx"}},
		{Hash: "p"},
	}
	got = SpliceStashes(present, []Commit{
		{Hash: "x", StashRef: "stash@{0}", Subject: "msg", Parents: []string{"p", "idx"}},
	})
	if len(got) != 2 || got[0].StashRef != "stash@{0}" || got[0].Subject != "msg" ||
		got[0].Refs != "tag: v1" || len(got[0].Parents) != 1 {
		t.Fatalf("present splice = %+v", got)
	}
	if present[0].StashRef != "" || present[0].Subject != "orig" {
		t.Fatalf("input mutated: %+v", present[0])
	}

	// A base cycle emits each row once and terminates.
	got = SpliceStashes([]Commit{{Hash: "c1"}}, []Commit{
		{Hash: "a", Parents: []string{"b"}},
		{Hash: "b", Parents: []string{"a"}},
	})
	if len(got) != 3 {
		t.Fatalf("cycle splice = %v, want 3 rows", logHashes(got))
	}
	seen := make(map[string]bool)
	for _, c := range got {
		if seen[c.Hash] {
			t.Fatalf("cycle splice duplicated %s: %v", c.Hash, logHashes(got))
		}
		seen[c.Hash] = true
	}
}

// searchRepo builds:
//
//	c1 Alice 2026-01-01 "initial import" body "the needle in body"
//	c2 bob   2026-02-01 "fix parser"
//	c3 Alice 2026-03-01 "parser cleanup" body "more Needle work" (main)
//	c4 Carol 2026-04-01 "feature work needle" (feature, parent c2)
func searchRepo(t *testing.T) (string, *Repo, map[string]string) {
	t.Helper()
	dir := initRepo(t)
	hash := make(map[string]string)
	hash["c1"] = commitAs(t, dir, "a.txt", "Alice", "2026-01-01T10:00:00+08:00",
		"initial import", "the needle in body")
	hash["c2"] = commitAs(t, dir, "b.txt", "bob", "2026-02-01T10:00:00+08:00",
		"fix parser")
	runGit(t, dir, "branch", "feature")
	hash["c3"] = commitAs(t, dir, "c.txt", "Alice", "2026-03-01T10:00:00+08:00",
		"parser cleanup", "more Needle work")
	runGit(t, dir, "checkout", "-q", "feature")
	hash["c4"] = commitAs(t, dir, "d.txt", "Carol", "2026-04-01T10:00:00+08:00",
		"feature work needle")
	runGit(t, dir, "update-ref", "refs/remotes/origin/feature", hash["c4"])
	runGit(t, dir, "checkout", "-q", "main")
	return dir, openRepo(t, dir), hash
}

func TestSearchLogTextFields(t *testing.T) {
	_, repo, hash := searchRepo(t)
	ctx := context.Background()
	search := func(q LogQuery) []Commit {
		t.Helper()
		commits, err := repo.SearchLog(ctx, q)
		if err != nil {
			t.Fatalf("SearchLog(%+v): %v", q, err)
		}
		return commits
	}

	// Message, subject and body, case-insensitive: c4, c3, c1.
	got := search(LogQuery{Text: "NEEDLE"})
	if !equalStrings(logHashes(got), []string{hash["c4"], hash["c3"], hash["c1"]}) {
		t.Fatalf("needle = %v", logSubjects(got))
	}
	// Fixed string, not a pattern: "pars.r" matches nothing.
	if got := search(LogQuery{Text: "pars.r"}); len(got) != 0 {
		t.Fatalf("pars.r = %v, want none", logSubjects(got))
	}
	if got := search(LogQuery{Text: "parser"}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c2"]}) {
		t.Fatalf("parser = %v", logSubjects(got))
	}
	// Author name substring, case-insensitive.
	if got := search(LogQuery{Text: "ali"}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("ali = %v", logSubjects(got))
	}
	// The author pattern must not reach into the email address.
	if got := search(LogQuery{Text: "example.com"}); len(got) != 0 {
		t.Fatalf("example.com = %v, want none", logSubjects(got))
	}
	// Hash prefix, lower and upper case, and the full hash.
	for _, text := range []string{hash["c2"][:8], strings.ToUpper(hash["c2"][:8]), hash["c1"]} {
		got := search(LogQuery{Text: text})
		want := hash["c2"]
		if len(text) == 40 {
			want = hash["c1"]
		}
		if len(got) != 1 || got[0].Hash != want {
			t.Fatalf("hash search %q = %v", text, logSubjects(got))
		}
	}
	// A hash that resolves but is unreachable is not pulled in.
	dir := repo.Root
	dangling := gitOut(t, dir, "commit-tree", hash["c1"]+"^{tree}", "-m", "dangling")
	if got := search(LogQuery{Text: dangling[:10]}); len(got) != 0 {
		t.Fatalf("dangling hash = %v, want none", logSubjects(got))
	}
	// Both fields matching different commits merge deduplicated
	// in topo order: "o" hits messages (import, more/work) and
	// author names (bob, Carol) — the union is all four.
	got = search(LogQuery{Text: "o"})
	if len(got) != 4 || got[3].Hash != hash["c1"] {
		t.Fatalf("o = %v, want all four, root last", logSubjects(got))
	}
	seen := make(map[string]bool)
	for _, c := range got {
		if seen[c.Hash] {
			t.Fatalf("o duplicated %s: %v", c.Hash, logSubjects(got))
		}
		seen[c.Hash] = true
	}
	// Limit caps after merging.
	if got := search(LogQuery{Text: "needle", Limit: 2}); len(got) != 2 ||
		got[0].Hash != hash["c4"] {
		t.Fatalf("needle limit 2 = %v", logSubjects(got))
	}
}

func TestSearchLogFilters(t *testing.T) {
	_, repo, hash := searchRepo(t)
	ctx := context.Background()
	search := func(q LogQuery) []Commit {
		t.Helper()
		commits, err := repo.SearchLog(ctx, q)
		if err != nil {
			t.Fatalf("SearchLog(%+v): %v", q, err)
		}
		return commits
	}

	// No filters: whole history, root last, no stash rows.
	got := search(LogQuery{})
	if len(got) != 4 || got[3].Hash != hash["c1"] {
		t.Fatalf("unfiltered = %v", logSubjects(got))
	}
	// Exact author, case-sensitive.
	if got := search(LogQuery{Author: "Alice"}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("author Alice = %v", logSubjects(got))
	}
	for _, author := range []string{"alice", "Ali", "Alice "} {
		if got := search(LogQuery{Author: author}); len(got) != 0 {
			t.Fatalf("author %q = %v, want none", author, logSubjects(got))
		}
	}
	// Branch: local, remote short name, and the other branch.
	if got := search(LogQuery{Branch: "feature"}); !equalStrings(
		logHashes(got), []string{hash["c4"], hash["c2"], hash["c1"]}) {
		t.Fatalf("branch feature = %v", logSubjects(got))
	}
	if got := search(LogQuery{Branch: "origin/feature"}); !equalStrings(
		logHashes(got), []string{hash["c4"], hash["c2"], hash["c1"]}) {
		t.Fatalf("branch origin/feature = %v", logSubjects(got))
	}
	if got := search(LogQuery{Branch: "main"}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c2"], hash["c1"]}) {
		t.Fatalf("branch main = %v", logSubjects(got))
	}
	for _, branch := range []string{"nope", "-evil", "a b", "main..x", "main@{1}"} {
		if _, err := repo.SearchLog(ctx, LogQuery{Branch: branch}); err == nil ||
			!strings.Contains(err.Error(), branch) {
			t.Fatalf("branch %q err = %v, want naming it", branch, err)
		}
	}
	// Since (committer date).
	since := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)
	if got := search(LogQuery{Since: since}); !equalStrings(
		logHashes(got), []string{hash["c4"], hash["c3"]}) {
		t.Fatalf("since = %v", logSubjects(got))
	}

	// Filters combine with AND; text fields with OR.
	if got := search(LogQuery{Text: "needle", Author: "Alice"}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("needle+Alice = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "needle", Author: "Carol"}); !equalStrings(
		logHashes(got), []string{hash["c4"]}) {
		t.Fatalf("needle+Carol = %v", logSubjects(got))
	}
	// Text matching the filtered author's name matches them all.
	if got := search(LogQuery{Text: "ali", Author: "Alice"}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("ali+Alice = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "ali", Author: "bob"}); len(got) != 0 {
		t.Fatalf("ali+bob = %v, want none", logSubjects(got))
	}
	if got := search(LogQuery{Text: "parser", Branch: "feature"}); !equalStrings(
		logHashes(got), []string{hash["c2"]}) {
		t.Fatalf("parser+feature = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "needle", Since: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)}); !equalStrings(
		logHashes(got), []string{hash["c4"]}) {
		t.Fatalf("needle+since = %v", logSubjects(got))
	}
	// Hash match still obeys the other filters.
	if got := search(LogQuery{Text: hash["c3"][:8], Branch: "feature"}); len(got) != 0 {
		t.Fatalf("hash c3 on feature = %v, want none", logSubjects(got))
	}
	if got := search(LogQuery{Text: hash["c3"][:8], Author: "bob"}); len(got) != 0 {
		t.Fatalf("hash c3 author bob = %v, want none", logSubjects(got))
	}
}

func TestSearchLogAuthorRegexCharsAndNoStash(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	dotted := commitAs(t, dir, "a.txt", "a.c", "2026-01-01T10:00:00+08:00", "one")
	commitAs(t, dir, "b.txt", "abc", "2026-02-01T10:00:00+08:00", "two")
	plus := commitAs(t, dir, "c.txt", "x+y|z", "2026-03-01T10:00:00+08:00", "three")
	repo := openRepo(t, dir)

	// The dot is literal in both the exact filter and the text
	// author field: "abc" must not match "a.c".
	for _, q := range []LogQuery{{Author: "a.c"}, {Text: "a.c"}} {
		got, err := repo.SearchLog(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Hash != dotted {
			t.Fatalf("SearchLog(%+v) = %v", q, logSubjects(got))
		}
	}
	got, err := repo.SearchLog(ctx, LogQuery{Author: "x+y|z"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Hash != plus {
		t.Fatalf("author x+y|z = %v", logSubjects(got))
	}

	// Stash rows never appear, even when the text is the stash
	// message.
	write(t, dir, "a.txt", "changed\n")
	if err := repo.StashPush(ctx, "secret stash words", false, false); err != nil {
		t.Fatal(err)
	}
	got, err = repo.SearchLog(ctx, LogQuery{Text: "secret stash"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("stash text search = %v, want none", logSubjects(got))
	}
	got, err = repo.SearchLog(ctx, LogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range got {
		if c.StashRef != "" {
			t.Fatalf("search returned stash row %+v", c)
		}
	}
}

func TestIgnoredDirs(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, ".gitignore", "node_modules/\n*.log\nbuild/\n")
	write(t, dir, "main.go", "package main\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)

	dirs, err := repo.IgnoredDirs(ctx)
	if err != nil || len(dirs) != 0 {
		t.Fatalf("IgnoredDirs clean = %v, %v", dirs, err)
	}

	write(t, dir, "node_modules/pkg/index.js", "x\n")
	write(t, dir, "sub/build/out.o", "x\n")
	write(t, dir, "sub/keep.txt", "x\n") // unignored: sub itself must not collapse
	write(t, dir, "debug.log", "x\n")    // ignored file, not a directory
	write(t, dir, "src/app.go", "x\n")   // untracked, not ignored

	dirs, err = repo.IgnoredDirs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		got[d] = true
		if strings.HasSuffix(d, "/") {
			t.Fatalf("dir %q not cleaned", d)
		}
	}
	if len(dirs) != 2 || !got["node_modules"] || !got["sub/build"] {
		t.Fatalf("IgnoredDirs = %v, want [node_modules sub/build]", dirs)
	}
}
