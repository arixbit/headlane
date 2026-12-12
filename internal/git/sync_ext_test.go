package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPushRejectedDetection(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("! [rejected] main -> main (non-fast-forward)"), true},
		{errors.New("! [rejected] main -> main (fetch first)"), true},
		{errors.New("! [rejected] main -> main\nUpdates were rejected because the remote contains work"), true},
		{errors.New("remote: hook declined: rejected by policy"), false},
		{errors.New("! [remote rejected] main -> main (protected branch)"), false},
		{errors.New("non-fast-forward"), false},
	} {
		if got := IsPushRejected(tc.err); got != tc.want {
			t.Errorf("IsPushRejected(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}

	// Real divergent push: git's own wording must be recognised.
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "c.txt", "from one\n")
	commitAll(t, one, "divergent")
	err := openRepo(t, one).PushTo(ctx, PushTarget{Remote: "origin", Branch: "main"})
	if err == nil || !IsPushRejected(err) {
		t.Fatalf("divergent push err = %v, want recognised rejection", err)
	}
}

func TestPullFromModes(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()

	// Fast-forward through an explicit remote/branch, merge mode
	// (also the zero-value mode).
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	repoOne := openRepo(t, one)
	if err := repoOne.PullFrom(ctx, PullOptions{Remote: "origin", Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); err != nil {
		t.Fatal("pulled file missing after merge-mode pull")
	}
	// Pulling explicitly does not invent an upstream change: it
	// was origin/main before and stays so.
	if got := upstreamOf(t, one, "main"); got != "origin/main" {
		t.Fatalf("upstream = %q, want origin/main unchanged", got)
	}

	// Diverged, merge mode: a merge commit lands.
	write(t, two, "d.txt", "more from two\n")
	commitAll(t, two, "third")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "e.txt", "more from one\n")
	commitAll(t, one, "one local")
	if err := openRepo(t, one).PullFrom(ctx, PullOptions{
		Remote: "origin", Branch: "main", Mode: PullMerge,
	}); err != nil {
		t.Fatal(err)
	}
	commits, err := openRepo(t, one).Log(ctx, 0)
	if err != nil || len(commits[0].Parents) != 2 {
		t.Fatalf("merge pull should land a merge commit: %+v, %v", commits, err)
	}

	// Diverged again, rebase mode: local commit replayed on top,
	// no merge commit.
	write(t, two, "f.txt", "even more from two\n")
	commitAll(t, two, "fourth")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "g.txt", "even more from one\n")
	commitAll(t, one, "one more local")
	if err := openRepo(t, one).PullFrom(ctx, PullOptions{
		Remote: "origin", Branch: "main", Mode: PullRebase,
	}); err != nil {
		t.Fatal(err)
	}
	// Both local commits replay on top of fourth and the earlier
	// merge commit is gone: the history is linear again.
	commits, err = openRepo(t, one).Log(ctx, 0)
	if err != nil || commits[0].Subject != "one more local" ||
		commits[1].Subject != "one local" || commits[2].Subject != "fourth" {
		t.Fatalf("rebase pull shape wrong: %+v, %v", commits, err)
	}
	for _, c := range commits {
		if len(c.Parents) > 1 {
			t.Fatalf("rebase pull left a merge commit: %+v", c)
		}
	}
}

func TestPullFromFFOnly(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	// Behind only: fast-forward works.
	repoOne := openRepo(t, one)
	if err := repoOne.PullFrom(ctx, PullOptions{
		Remote: "origin", Branch: "main", Mode: PullFFOnly,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); err != nil {
		t.Fatal("fast-forwarded file missing")
	}

	// Diverged: refused, HEAD and tree untouched, no operation
	// left in progress, nothing stashed.
	write(t, two, "d.txt", "more from two\n")
	commitAll(t, two, "third")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "e.txt", "from one\n")
	commitAll(t, one, "one local")
	repoOne = openRepo(t, one)
	headBefore := repoOne.Head
	err := repoOne.PullFrom(ctx, PullOptions{
		Remote: "origin", Branch: "main", Mode: PullFFOnly,
	})
	if err == nil {
		t.Fatal("ff-only pull of a diverged branch should refuse")
	}
	if repoOne.Head != headBefore {
		t.Fatalf("HEAD moved on refused ff-only pull: %s -> %s", headBefore, repoOne.Head)
	}
	if op, _ := repoOne.OperationState(ctx); op != OpNone {
		t.Fatalf("operation %q left behind by refused ff-only pull", op)
	}
}

func TestPullFromNoCommitAndSquash(t *testing.T) {
	ctx := context.Background()

	// NoCommit: merge result staged, merge in progress, HEAD
	// unmoved until the user commits.
	_, one, two := remoteSetup(t)
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "c.txt", "from one\n")
	commitAll(t, one, "one local")
	repoOne := openRepo(t, one)
	headBefore := repoOne.Head
	if err := repoOne.PullFrom(ctx, PullOptions{
		Remote: "origin", Branch: "main", Mode: PullMerge, NoCommit: true,
	}); err != nil {
		t.Fatal(err)
	}
	if repoOne.Head != headBefore {
		t.Fatal("no-commit pull moved HEAD")
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); err != nil {
		t.Fatal("merged file missing after no-commit pull")
	}
	if op, _ := repoOne.OperationState(ctx); op != OpMerge {
		t.Fatalf("operation = %q, want merge in progress", op)
	}
	if err := repoOne.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}

	// Squash: the remote's commits arrive as one staged change
	// set, no merge commit, no merge in progress. Squash with
	// NoCommit also set is accepted (squash implies it).
	_, one, two = remoteSetup(t)
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	write(t, two, "d.txt", "more from two\n")
	commitAll(t, two, "third")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "c.txt", "from one\n")
	commitAll(t, one, "one local")
	repoOne = openRepo(t, one)
	headBefore = repoOne.Head
	if err := repoOne.PullFrom(ctx, PullOptions{
		Remote: "origin", Branch: "main", Mode: PullMerge,
		Squash: true, NoCommit: true,
	}); err != nil {
		t.Fatal(err)
	}
	if repoOne.Head != headBefore {
		t.Fatal("squash pull moved HEAD")
	}
	if op, _ := repoOne.OperationState(ctx); op != OpNone {
		t.Fatalf("operation = %q, want none after squash pull", op)
	}
	for _, name := range []string{"b.txt", "d.txt"} {
		c, ok := statusOf(t, repoOne, name)
		if !ok || !c.Staged() {
			t.Fatalf("%s status = %+v, want staged squash result", name, c)
		}
	}
}

func TestPullFromValidation(t *testing.T) {
	_, one, _ := remoteSetup(t)
	ctx := context.Background()
	repo := openRepo(t, one)
	headBefore := repo.Head
	for _, opts := range []PullOptions{
		{Remote: "nope", Branch: "main"},
		{Remote: "-origin", Branch: "main"},
		{Remote: "origin", Branch: "-f"},
		{Remote: "origin", Branch: ""},
		{Remote: "origin", Branch: "a..b"},
		{Remote: "origin", Branch: "main", Mode: "reset"},
		{Remote: "origin", Branch: "main", Mode: PullRebase, Squash: true},
		{Remote: "origin", Branch: "main", Mode: PullRebase, NoCommit: true},
		{Remote: "origin", Branch: "main", Mode: PullFFOnly, Squash: true},
		{Remote: "origin", Branch: "main", Mode: PullFFOnly, NoCommit: true},
	} {
		if err := repo.PullFrom(ctx, opts); err == nil {
			t.Errorf("PullFrom(%+v) should error", opts)
		}
	}
	if repo.Head != headBefore {
		t.Fatal("a refused pull moved HEAD")
	}
}

func TestFetchWithOptionsPruneAndTags(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()

	// A topic branch on the remote, and a tag on a side commit
	// that no pushed branch contains (so plain fetch's tag
	// auto-following cannot bring it in).
	runGit(t, two, "switch", "-c", "topic")
	write(t, two, "t.txt", "topic\n")
	commitAll(t, two, "topic commit")
	runGit(t, two, "push", "-u", "origin", "topic")
	runGit(t, two, "switch", "main")
	runGit(t, two, "switch", "-c", "side")
	write(t, two, "s.txt", "side\n")
	commitAll(t, two, "side commit")
	runGit(t, two, "tag", "v9")
	runGit(t, two, "push", "origin", "v9")
	runGit(t, two, "switch", "main")

	repoOne := openRepo(t, one)
	if err := repoOne.FetchWithOptions(ctx, false, false); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, one, "refs/remotes/origin/topic") == "" {
		t.Fatal("origin/topic missing after plain fetch")
	}
	if bareRef(t, one, "refs/tags/v9") != "" {
		t.Fatal("v9 fetched without the tags option")
	}

	// Delete topic on the remote: a non-pruning fetch keeps the
	// stale tracking ref, a pruning one drops it, and the tags
	// option brings v9 in.
	runGit(t, two, "push", "origin", "--delete", "topic")
	if err := repoOne.FetchWithOptions(ctx, false, false); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, one, "refs/remotes/origin/topic") == "" {
		t.Fatal("origin/topic pruned without the prune option")
	}
	if err := repoOne.FetchWithOptions(ctx, true, true); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, one, "refs/remotes/origin/topic") != "" {
		t.Fatal("origin/topic survived a pruning fetch")
	}
	if bareRef(t, one, "refs/tags/v9") == "" {
		t.Fatal("v9 missing after fetch with tags")
	}
}

func TestStaleRemoteBranchesAndPruneRemote(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	for _, branch := range []string{"topic", "keep"} {
		runGit(t, two, "switch", "-c", branch)
		write(t, two, branch+".txt", branch+"\n")
		commitAll(t, two, branch+" commit")
		runGit(t, two, "push", "-u", "origin", branch)
		runGit(t, two, "switch", "main")
	}
	repoOne := openRepo(t, one)
	if err := repoOne.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if stale, err := repoOne.StaleRemoteBranches(ctx, "origin"); err != nil ||
		len(stale) != 0 {
		t.Fatalf("stale before delete = %v, %v, want none", stale, err)
	}

	runGit(t, two, "push", "origin", "--delete", "topic")
	stale, err := repoOne.StaleRemoteBranches(ctx, "origin")
	if err != nil || !equalStrings(stale, []string{"origin/topic"}) {
		t.Fatalf("stale = %v, %v, want [origin/topic]", stale, err)
	}
	// The dry run deleted nothing.
	if bareRef(t, one, "refs/remotes/origin/topic") == "" {
		t.Fatal("dry-run stale check pruned origin/topic")
	}

	if err := repoOne.PruneRemote(ctx, "origin"); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, one, "refs/remotes/origin/topic") != "" {
		t.Fatal("origin/topic survived PruneRemote")
	}
	if bareRef(t, one, "refs/remotes/origin/keep") == "" ||
		bareRef(t, one, "refs/remotes/origin/main") == "" {
		t.Fatal("PruneRemote removed live tracking refs")
	}
	if stale, err = repoOne.StaleRemoteBranches(ctx, "origin"); err != nil ||
		len(stale) != 0 {
		t.Fatalf("stale after prune = %v, %v, want none", stale, err)
	}

	for _, remote := range []string{"nope", "-origin", ""} {
		if _, err := repoOne.StaleRemoteBranches(ctx, remote); err == nil {
			t.Errorf("StaleRemoteBranches(%q) should error", remote)
		}
		if err := repoOne.PruneRemote(ctx, remote); err == nil {
			t.Errorf("PruneRemote(%q) should error", remote)
		}
	}
}

func TestStashSilently(t *testing.T) {
	dir, repo := stashRepo(t)
	ctx := context.Background()

	// Clean tree: ErrNothingToStash, no entry.
	if err := repo.StashSilently(ctx); !errors.Is(err, ErrNothingToStash) {
		t.Fatalf("clean StashSilently err = %v", err)
	}

	// Tracked + untracked go together under the automatic
	// message.
	write(t, dir, "a.txt", "two\n")
	write(t, dir, "new.txt", "untracked\n")
	if err := repo.StashSilently(ctx); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "one\n" {
		t.Fatalf("a.txt after silent stash = %q, want restored", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("untracked file should be stashed silently too")
	}
	stashes, err := repo.Stashes(ctx)
	if err != nil || len(stashes) != 1 {
		t.Fatalf("Stashes = %+v, %v", stashes, err)
	}
	msg := stashes[0].Message
	if !strings.HasPrefix(msg, "Stash Silently on main ") {
		t.Fatalf("silent stash message = %q", msg)
	}
	stamp := strings.TrimPrefix(msg, "Stash Silently on main ")
	if _, err := time.Parse("2006-01-02 15:04:05", stamp); err != nil {
		t.Fatalf("silent stash timestamp %q does not parse: %v", stamp, err)
	}
	files, err := repo.StashFiles(ctx, stashes[0])
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		if f.Path == "new.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("silent stash files missing untracked file: %+v", files)
	}

	// Detached HEAD names itself in the message.
	runGit(t, dir, "checkout", "-q", "--detach", "HEAD")
	repo = openRepo(t, dir)
	write(t, dir, "a.txt", "detached edit\n")
	if err := repo.StashSilently(ctx); err != nil {
		t.Fatal(err)
	}
	stashes, err = repo.Stashes(ctx)
	if err != nil || len(stashes) != 2 ||
		!strings.HasPrefix(stashes[0].Message, "Stash Silently on detached HEAD ") {
		t.Fatalf("detached silent stash = %+v, %v", stashes, err)
	}
}

func TestResolveCommit(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	first := gitOut(t, dir, "rev-parse", "HEAD")
	write(t, dir, "a.txt", "two\n")
	commitAll(t, dir, "second")
	second := gitOut(t, dir, "rev-parse", "HEAD")
	runGit(t, dir, "tag", "v1")
	write(t, dir, "a.txt", "three\n")
	commitAll(t, dir, "third")
	third := gitOut(t, dir, "rev-parse", "HEAD")
	runGit(t, dir, "update-ref", "refs/remotes/origin/main", second)
	repo := openRepo(t, dir)

	for _, tc := range []struct {
		text    string
		hash    string
		subject string
	}{
		{first, first, "first"},
		{second[:8], second, "second"},
		{strings.ToUpper(second[:8]), second, "second"},
		{"main", third, "third"},
		{"v1", second, "second"},
		{"HEAD", third, "third"},
		{"HEAD~1", second, "second"},
		{"HEAD~2", first, "first"},
		{"origin/main", second, "second"},
		{"v1^{commit}", second, "second"},
	} {
		commit, err := repo.ResolveCommit(ctx, tc.text)
		if err != nil {
			t.Errorf("ResolveCommit(%q): %v", tc.text, err)
			continue
		}
		if commit.Hash != tc.hash || commit.Subject != tc.subject {
			t.Errorf("ResolveCommit(%q) = %s %q, want %s %q",
				tc.text, commit.Hash, commit.Subject, tc.hash, tc.subject)
		}
	}

	for _, text := range []string{
		"", "-evil", "a b", " main", "main ", "nope123",
		"main..HEAD", "HEAD~99", "refs/heads/nope",
	} {
		if _, err := repo.ResolveCommit(ctx, text); err == nil ||
			!strings.Contains(err.Error(), "cannot resolve") {
			t.Errorf("ResolveCommit(%q) err = %v, want cannot-resolve", text, err)
		}
	}
}
