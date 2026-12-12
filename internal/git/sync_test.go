package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func upstreamOf(t *testing.T, dir, branch string) string {
	t.Helper()
	out, err := ExecRunner{}.Run(context.Background(), dir,
		"config", "--get", "branch."+branch+".remote")
	if err != nil {
		return ""
	}
	remote := strings.TrimSpace(string(out))
	out, err = ExecRunner{}.Run(context.Background(), dir,
		"config", "--get", "branch."+branch+".merge")
	if err != nil {
		return ""
	}
	return remote + "/" + strings.TrimPrefix(strings.TrimSpace(string(out)), "refs/heads/")
}

func bareRef(t *testing.T, bare, ref string) string {
	t.Helper()
	out, err := ExecRunner{}.Run(context.Background(), bare, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func TestPushInfoDefaults(t *testing.T) {
	_, one, _ := remoteSetup(t)
	ctx := context.Background()

	// Upstream set: defaults are the upstream.
	info, err := openRepo(t, one).PushInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Branch != "main" || info.Upstream != "origin/main" ||
		info.DefaultRemote != "origin" || info.DefaultBranch != "main" ||
		len(info.Remotes) != 1 || info.Remotes[0].Name != "origin" {
		t.Fatalf("PushInfo with upstream = %+v", info)
	}

	// New branch, no upstream: origin + own name proposed.
	runGit(t, one, "switch", "-c", "feature/x")
	info, err = openRepo(t, one).PushInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.HasUpstream() || info.DefaultRemote != "origin" ||
		info.DefaultBranch != "feature/x" {
		t.Fatalf("PushInfo without upstream = %+v", info)
	}

	// No remotes at all.
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	info, err = openRepo(t, dir).PushInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Remotes) != 0 || info.DefaultRemote != "" {
		t.Fatalf("PushInfo no remotes = %+v", info)
	}
}

func TestPushToSetsUpstreamOnlyWhenAsked(t *testing.T) {
	bare, one, _ := remoteSetup(t)
	ctx := context.Background()
	runGit(t, one, "switch", "-c", "feature")
	write(t, one, "f.txt", "feature\n")
	commitAll(t, one, "feature commit")
	repo := openRepo(t, one)

	// Preview: new target, one unseen commit.
	preview, err := repo.PreviewPush(ctx, "origin", "feature")
	if err != nil {
		t.Fatal(err)
	}
	if preview.TargetExists || len(preview.Commits) != 1 ||
		preview.Commits[0].Subject != "feature commit" {
		t.Fatalf("preview = %+v, want new target with feature commit", preview)
	}

	// Push without SetUpstream: branch lands, upstream stays unset.
	if err := repo.PushTo(ctx, PushTarget{Remote: "origin", Branch: "feature"}); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, bare, "refs/heads/feature") == "" {
		t.Fatal("feature not on remote")
	}
	if got := upstreamOf(t, one, "feature"); got != "" {
		t.Fatalf("upstream = %q, want unset (never silent)", got)
	}

	// Push with SetUpstream to a different target name: upstream
	// follows the chosen target.
	write(t, one, "g.txt", "more\n")
	commitAll(t, one, "second feature commit")
	preview, err = repo.PreviewPush(ctx, "origin", "feature")
	if err != nil || !preview.TargetExists || len(preview.Commits) != 1 {
		t.Fatalf("preview after first push = %+v, %v", preview, err)
	}
	if err := repo.PushTo(ctx, PushTarget{
		Remote: "origin", Branch: "renamed", SetUpstream: true,
	}); err != nil {
		t.Fatal(err)
	}
	if got := upstreamOf(t, one, "feature"); got != "origin/renamed" {
		t.Fatalf("upstream = %q, want origin/renamed", got)
	}
	if sync, err := repo.Sync(ctx); err != nil || sync.Upstream != "origin/renamed" || sync.Ahead != 0 {
		t.Fatalf("sync = %+v, %v, want origin/renamed ahead 0", sync, err)
	}
}

func TestPushToRejectsBadTarget(t *testing.T) {
	_, one, _ := remoteSetup(t)
	ctx := context.Background()
	repo := openRepo(t, one)
	for _, target := range []PushTarget{
		{Remote: "nope", Branch: "main"},
		{Remote: "-origin", Branch: "main"},
		{Remote: "origin", Branch: "-f"},
		{Remote: "origin", Branch: "a..b"},
		{Remote: "origin", Branch: "main:evil"},
		{Remote: "origin", Branch: ""},
		{Remote: "origin", Branch: "main", Tags: "everything"},
	} {
		if err := repo.PushTo(ctx, target); err == nil {
			t.Errorf("PushTo(%+v) should error", target)
		}
	}
	if _, err := repo.PreviewPush(ctx, "origin", "-f"); err == nil {
		t.Error("PreviewPush with flag-like branch should error")
	}
}

func TestForceWithLeaseExplicitAndStaleRefused(t *testing.T) {
	bare, one, two := remoteSetup(t)
	ctx := context.Background()

	// two advances the remote; one rewrites its own history.
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "c.txt", "from one\n")
	commitAll(t, one, "divergent")
	repoOne := openRepo(t, one)

	// Plain push rejected verbatim, preview says behind.
	preview, err := repoOne.PreviewPush(ctx, "origin", "main")
	if err != nil {
		t.Fatal(err)
	}
	// one's tracking ref is stale (no fetch), so behind reads 0 —
	// the preview is as of last fetch, which the dialog labels.
	if preview.Behind != 0 || len(preview.Commits) != 1 {
		t.Fatalf("preview = %+v, want 1 ahead, behind unknown pre-fetch", preview)
	}
	err = repoOne.PushTo(ctx, PushTarget{Remote: "origin", Branch: "main"})
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("plain push err = %v, want rejection", err)
	}

	// Force-with-lease with a stale tracking ref must refuse: the
	// remote moved since one last saw it. This is the lease doing
	// its job — no silent overwrite of two's commit.
	err = repoOne.PushTo(ctx, PushTarget{
		Remote: "origin", Branch: "main", ForceWithLease: true})
	if err == nil || !strings.Contains(err.Error(), "stale info") {
		t.Fatalf("stale force err = %v, want stale-info refusal", err)
	}

	// After Fetch the lease expectation is current, and the
	// explicit force succeeds; preview now reports behind.
	if err := repoOne.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	preview, err = repoOne.PreviewPush(ctx, "origin", "main")
	if err != nil || preview.Behind != 1 {
		t.Fatalf("preview after fetch = %+v, %v, want behind 1", preview, err)
	}
	if err := repoOne.PushTo(ctx, PushTarget{
		Remote: "origin", Branch: "main", ForceWithLease: true}); err != nil {
		t.Fatal(err)
	}
	if got := bareRef(t, bare, "refs/heads/main"); got != repoOne.Head {
		t.Fatalf("remote main = %s, want one's HEAD %s", got, repoOne.Head)
	}
}

func TestPushTagsModes(t *testing.T) {
	bare, one, _ := remoteSetup(t)
	ctx := context.Background()
	runGit(t, one, "tag", "v1")
	write(t, one, "b.txt", "two\n")
	commitAll(t, one, "second")
	runGit(t, one, "tag", "-a", "v2", "-m", "annotated")
	// A tag on a commit not being pushed (side branch).
	runGit(t, one, "switch", "-c", "side", "HEAD~1")
	write(t, one, "s.txt", "side\n")
	commitAll(t, one, "side commit")
	runGit(t, one, "tag", "-a", "side-tag", "-m", "side")
	runGit(t, one, "switch", "main")
	repo := openRepo(t, one)

	// None: no tags travel.
	if err := repo.PushTo(ctx, PushTarget{Remote: "origin", Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, bare, "refs/tags/v2") != "" {
		t.Fatal("v2 pushed despite Tags=none")
	}
	// Current branch (--follow-tags): annotated tag on pushed
	// history travels; the side tag does not.
	write(t, one, "c.txt", "three\n")
	commitAll(t, one, "third")
	if err := repo.PushTo(ctx, PushTarget{
		Remote: "origin", Branch: "main", Tags: PushTagsCurrent}); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, bare, "refs/tags/v2") == "" {
		t.Fatal("v2 should follow the branch push")
	}
	if bareRef(t, bare, "refs/tags/side-tag") != "" {
		t.Fatal("side-tag pushed despite Tags=current")
	}
	// All (--tags): everything goes.
	if err := repo.PushTo(ctx, PushTarget{
		Remote: "origin", Branch: "main", Tags: PushTagsAll}); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, bare, "refs/tags/side-tag") == "" || bareRef(t, bare, "refs/tags/v1") == "" {
		t.Fatal("Tags=all should push every tag")
	}
}

func TestFetchUpdatesRemoteTracking(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	runGit(t, two, "switch", "-c", "topic")
	write(t, two, "t.txt", "topic\n")
	commitAll(t, two, "topic commit")
	runGit(t, two, "push", "-u", "origin", "topic")
	runGit(t, two, "switch", "main")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}

	repoOne := openRepo(t, one)
	if sync, _ := repoOne.Sync(ctx); sync.Behind != 0 {
		t.Fatalf("behind before fetch = %d, want 0 (stale)", sync.Behind)
	}
	headBefore := repoOne.Head
	if err := repoOne.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	// Local branch and tree untouched; tracking and Log current.
	if repoOne.Head != headBefore {
		t.Fatal("fetch moved HEAD")
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); !os.IsNotExist(err) {
		t.Fatal("fetch touched the working tree")
	}
	if sync, err := repoOne.Sync(ctx); err != nil || sync.Behind != 1 {
		t.Fatalf("sync after fetch = %+v, %v, want behind 1", sync, err)
	}
	list, err := repoOne.AllBranches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rb := range list.Remote {
		if rb.Name == "origin/topic" {
			found = true
		}
	}
	if !found {
		t.Fatalf("remote branches = %+v, want origin/topic after fetch", list.Remote)
	}
	commits, err := repoOne.Log(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	subjects := map[string]bool{}
	for _, c := range commits {
		subjects[c.Subject] = true
	}
	if !subjects["second"] || !subjects["topic commit"] {
		t.Fatalf("log after fetch missing fetched commits: %v", subjects)
	}
}

func TestPullWithRebaseAndMerge(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "b.txt", "from two\n")
	commitAll(t, two, "second")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	// one has a local commit on a different file: diverged, clean.
	write(t, one, "c.txt", "from one\n")
	commitAll(t, one, "one local")
	repoOne := openRepo(t, one)
	if err := repoOne.PullWith(ctx, UpdateRebase); err != nil {
		t.Fatal(err)
	}
	commits, err := openRepo(t, one).Log(ctx, 0)
	if err != nil || len(commits) != 3 {
		t.Fatalf("log after rebase update = %+v, %v", commits, err)
	}
	// Rebased: local commit replayed on top, no merge commit.
	if commits[0].Subject != "one local" || len(commits[0].Parents) != 1 ||
		commits[1].Subject != "second" {
		t.Fatalf("rebase shape wrong: %+v", commits)
	}
	if _, err := os.Stat(filepath.Join(one, "b.txt")); err != nil {
		t.Fatal("incoming file missing after rebase update")
	}

	// Merge method on a fresh divergence makes a merge commit.
	write(t, two, "d.txt", "more from two\n")
	commitAll(t, two, "third")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "e.txt", "more from one\n")
	commitAll(t, one, "one more local")
	// one must push its rebased state first for two's push to be
	// the only divergence... instead fetch+merge: pull --no-rebase
	// merges origin/main (third) into one regardless.
	if err := openRepo(t, one).PullWith(ctx, UpdateMerge); err != nil {
		t.Fatal(err)
	}
	commits, err = openRepo(t, one).Log(ctx, 0)
	if err != nil || len(commits[0].Parents) != 2 {
		t.Fatalf("merge update should land a merge commit: %+v, %v", commits, err)
	}

	if err := repoOne.PullWith(ctx, "reset"); err == nil {
		t.Fatal("unknown update method should error, never reset")
	}
}

func TestPullWithRebaseConflictAbort(t *testing.T) {
	_, one, two := remoteSetup(t)
	ctx := context.Background()
	write(t, two, "a.txt", "two's version\n")
	commitAll(t, two, "two edits a")
	if err := openRepo(t, two).Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, one, "a.txt", "one's version\n")
	commitAll(t, one, "one edits a")
	repoOne := openRepo(t, one)
	headBefore := repoOne.Head
	err := repoOne.PullWith(ctx, UpdateRebase)
	if err == nil || !strings.Contains(err.Error(), "CONFLICT") {
		t.Fatalf("rebase update err = %v, want conflict", err)
	}
	op, err := repoOne.OperationState(ctx)
	if err != nil || op != OpRebase {
		t.Fatalf("operation = %q, %v, want rebase in progress", op, err)
	}
	if err := repoOne.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if op, _ := repoOne.OperationState(ctx); op != OpNone {
		t.Fatalf("operation after abort = %q", op)
	}
	if repoOne.Head != headBefore {
		t.Fatalf("HEAD after abort = %s, want %s", repoOne.Head, headBefore)
	}
	content, err := os.ReadFile(filepath.Join(one, "a.txt"))
	if err != nil || string(content) != "one's version\n" {
		t.Fatalf("a.txt after abort = %q, %v", content, err)
	}
}

func TestUpdateDirtyTreeRefusedNothingDiscarded(t *testing.T) {
	for _, method := range []UpdateMethod{UpdateMerge, UpdateRebase} {
		_, one, two := remoteSetup(t)
		ctx := context.Background()
		write(t, two, "a.txt", "incoming\n")
		commitAll(t, two, "incoming edit")
		if err := openRepo(t, two).Push(ctx); err != nil {
			t.Fatal(err)
		}
		// Local uncommitted edit to the same file.
		write(t, one, "a.txt", "local dirty\n")
		repoOne := openRepo(t, one)
		err := repoOne.PullWith(ctx, method)
		if err == nil {
			t.Fatalf("%s update over dirty tree should refuse", method)
		}
		content, readErr := os.ReadFile(filepath.Join(one, "a.txt"))
		if readErr != nil || string(content) != "local dirty\n" {
			t.Fatalf("%s: dirty file = %q, %v — local work must survive",
				method, content, readErr)
		}
		if op, _ := repoOne.OperationState(ctx); op != OpNone {
			t.Fatalf("%s: operation %q left behind by a refused update", method, op)
		}
		// No stash was taken behind the user's back.
		out, err := ExecRunner{}.Run(ctx, one, "stash", "list")
		if err != nil || strings.TrimSpace(string(out)) != "" {
			t.Fatalf("%s: stash list = %q, %v, want empty", method, out, err)
		}
	}
}
