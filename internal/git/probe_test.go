package git_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/arixbit/headlane/internal/git"
	"github.com/arixbit/headlane/internal/graph"
)

// TestLargeRepoProbe builds a synthetic 50,000-commit repository
// (20 side branches, 2,000 files) with git fast-import and times
// the Log engine operations a large repository stresses. It is a
// measurement, not an assertion suite, and only runs when asked:
//
//	HEADLANE_PROBE=1 go test ./internal/git/ -run TestLargeRepoProbe -v
func TestLargeRepoProbe(t *testing.T) {
	if os.Getenv("HEADLANE_PROBE") != "1" {
		t.Skip("set HEADLANE_PROBE=1 to run the large-repo probe")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	// HEADLANE_PROBE_COMMITS scales the main chain (default
	// 49,000 + 1,000 branch commits = 50,000; set 199000 for
	// the 200k probe).
	mainCommits := 49000
	if v := os.Getenv("HEADLANE_PROBE_COMMITS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1000 {
			t.Fatalf("HEADLANE_PROBE_COMMITS=%q: want integer >= 1000", v)
		}
		mainCommits = n
	}
	const (
		branches      = 20
		branchCommits = 50
		files         = 2000
	)
	total := mainCommits + branches*branchCommits
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "user.name", "probe")
	run("config", "user.email", "probe@example.com")

	start := time.Now()
	buildProbeRepo(t, dir, mainCommits, branches, branchCommits, files)
	t.Logf("fast-import %d commits: %v", total, time.Since(start))
	run("checkout", "-q", "-f", "main")

	ctx := context.Background()
	repo, err := git.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	measure := func(name string, fn func() (string, error)) {
		t.Helper()
		start := time.Now()
		detail, err := fn()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%-28s %10v  %s", name, time.Since(start), detail)
	}

	var firstPage []git.Commit
	measure("LogPage(0,500)", func() (string, error) {
		page, err := repo.LogPage(ctx, 0, 500)
		firstPage = page.Commits
		return fmt.Sprintf("len=%d total=%d hasMore=%v", len(page.Commits), page.Total, page.HasMore), err
	})
	if len(firstPage) != 500 {
		t.Fatalf("first page len = %d, want 500", len(firstPage))
	}
	measure("LogPage(deep,500)", func() (string, error) {
		page, err := repo.LogPage(ctx, total-500, 500)
		return fmt.Sprintf("len=%d total=%d hasMore=%v", len(page.Commits), page.Total, page.HasMore), err
	})
	measure("SearchLog rare text", func() (string, error) {
		commits, err := repo.SearchLog(ctx, git.LogQuery{Text: "rare-needle-xyz"})
		return fmt.Sprintf("len=%d", len(commits)), err
	})
	measure("SearchLog author filter", func() (string, error) {
		commits, err := repo.SearchLog(ctx, git.LogQuery{Author: "author3"})
		return fmt.Sprintf("len=%d (capped)", len(commits)), err
	})
	measure("SearchLog author text", func() (string, error) {
		commits, err := repo.SearchLog(ctx, git.LogQuery{Text: "author3"})
		return fmt.Sprintf("len=%d (capped)", len(commits)), err
	})
	measure("Status", func() (string, error) {
		changes, err := repo.Status(ctx)
		return fmt.Sprintf("changes=%d", len(changes)), err
	})

	var all []git.Commit
	measure("LogPage(0,total)", func() (string, error) {
		page, err := repo.LogPage(ctx, 0, total)
		all = page.Commits
		return fmt.Sprintf("len=%d total=%d", len(page.Commits), page.Total), err
	})
	if len(all) != total {
		t.Fatalf("all commits = %d, want %d", len(all), total)
	}
	measure("graph.Compute 500", func() (string, error) {
		layout := graph.Compute(firstPage, repo.Head)
		return fmt.Sprintf("rows=%d lanes=%d valid=%v", len(layout.Rows), layout.Lanes, layout.Valid), nil
	})
	measure("graph.Compute total", func() (string, error) {
		layout := graph.Compute(all, repo.Head)
		return fmt.Sprintf("rows=%d lanes=%d valid=%v", len(layout.Rows), layout.Lanes, layout.Valid), nil
	})
	// A dirty status on the 2,000-file tree, for contrast with
	// the clean one above.
	for i := 0; i < 10; i++ {
		path := filepath.Join(dir, fmt.Sprintf("dir%02d", i), fmt.Sprintf("file%04d.txt", i))
		if err := os.WriteFile(path, []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	measure("Status dirty", func() (string, error) {
		changes, err := repo.Status(ctx)
		return fmt.Sprintf("changes=%d", len(changes)), err
	})
	// Commit-graph: write explicitly (as the UI offer does) and
	// re-measure the walk-heavy operations.
	measure("commit-graph write", func() (string, error) {
		cmd := exec.Command("git", "commit-graph", "write", "--reachable")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	})
	measure("LogPage(0,500) graph", func() (string, error) {
		page, err := repo.LogPage(ctx, 0, 500)
		return fmt.Sprintf("len=%d total=%d", len(page.Commits), page.Total), err
	})
	measure("LogPage(deep,500) graph", func() (string, error) {
		page, err := repo.LogPage(ctx, total-500, 500)
		return fmt.Sprintf("len=%d total=%d", len(page.Commits), page.Total), err
	})
	measure("SearchLog rare graph", func() (string, error) {
		commits, err := repo.SearchLog(ctx, git.LogQuery{Text: "rare-needle-xyz"})
		return fmt.Sprintf("len=%d", len(commits)), err
	})
	measure("shortlog authors", func() (string, error) {
		cmd := exec.Command("git", "shortlog", "-sne", "--all")
		cmd.Dir = dir
		out, err := cmd.Output()
		lines := 0
		for _, b := range out {
			if b == '\n' {
				lines++
			}
		}
		return fmt.Sprintf("authors=%d", lines), err
	})
}

// buildProbeRepo streams a fast-import script: a main chain plus
// side branches forked along it, each commit touching one of
// files rotating paths, authors rotating over ten names, and one
// commit carrying a rare search needle.
func buildProbeRepo(t *testing.T, dir string, mainCommits, branches, branchCommits, files int) {
	t.Helper()
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(stdin, 1<<20)
	mark := 0
	commit := func(ref string, fromMark, seq int) {
		mark++
		author := seq % 10
		ts := int64(1700000000) + int64(seq)*60
		subject := fmt.Sprintf("commit %d", seq)
		if seq == 12345 {
			subject = "commit 12345 rare-needle-xyz"
		}
		fmt.Fprintf(w, "commit %s\nmark :%d\n", ref, mark)
		fmt.Fprintf(w, "author author%d <author%d@example.com> %d +0000\n", author, author, ts)
		fmt.Fprintf(w, "committer author%d <author%d@example.com> %d +0000\n", author, author, ts)
		fmt.Fprintf(w, "data %d\n%s\n", len(subject)+1, subject)
		if fromMark > 0 {
			fmt.Fprintf(w, "from :%d\n", fromMark)
		}
		file := seq % files
		content := fmt.Sprintf("content %d\n", seq)
		fmt.Fprintf(w, "M 100644 inline dir%02d/file%04d.txt\n", file/100, file)
		fmt.Fprintf(w, "data %d\n%s", len(content), content)
		w.WriteByte('\n')
	}
	for i := 0; i < mainCommits; i++ {
		commit("refs/heads/main", 0, i)
	}
	// Side branches fork evenly along main; their commit
	// sequences continue past main's so timestamps stay ordered.
	seq := mainCommits
	for b := 0; b < branches; b++ {
		from := (b + 1) * mainCommits / (branches + 1)
		ref := fmt.Sprintf("refs/heads/feature-%02d", b)
		for i := 0; i < branchCommits; i++ {
			if i == 0 {
				commit(ref, from, seq)
			} else {
				commit(ref, 0, seq)
			}
			seq++
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("git fast-import: %v", err)
	}
}
