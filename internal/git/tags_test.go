package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tagByName(t *testing.T, repo *Repo, name string) Tag {
	t.Helper()
	tags, err := repo.Tags(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range tags {
		if tag.Name == name {
			return tag
		}
	}
	t.Fatalf("tag %q not in %+v", name, tags)
	return Tag{}
}

func TestTagsListLightweightAndAnnotated(t *testing.T) {
	dir := initRepo(t)
	repo := openRepo(t, dir)
	ctx := context.Background()
	// No commits, no tags: empty, not an error.
	if tags, err := repo.Tags(ctx); err != nil || len(tags) != 0 {
		t.Fatalf("Tags on empty repo = %v, %v", tags, err)
	}

	first := commitAs(t, dir, "a.txt", "alice", "2020-01-02T03:04:05+00:00", "first")
	second := commitAs(t, dir, "a.txt", "alice", "2021-01-02T03:04:05+00:00", "second")
	repo = openRepo(t, dir)
	if err := repo.CreateTagWithOptions(ctx, "light", first, TagOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateTagWithOptions(ctx, "ann", second,
		TagOptions{Message: "annotated subject\n\nbody"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateTagWithOptions(ctx, "release/v1", second, TagOptions{}); err != nil {
		t.Fatal(err)
	}
	// A branch sharing a tag's name must not rename the tag in
	// the list (refname:short would call it "tags/v1").
	runGit(t, dir, "branch", "v1")
	if err := repo.CreateTagWithOptions(ctx, "v1", second, TagOptions{}); err != nil {
		t.Fatal(err)
	}

	tags, err := repo.Tags(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 4 {
		t.Fatalf("Tags = %+v, want 4", tags)
	}
	// Newest first by creatordate: the annotated tag (tagger
	// date now) leads, dates never increase down the list.
	if tags[0].Name != "ann" {
		t.Fatalf("newest tag = %q, want ann (all: %+v)", tags[0].Name, tags)
	}
	for i := 1; i < len(tags); i++ {
		if tags[i].Date.After(tags[i-1].Date) {
			t.Fatalf("tags not newest-first: %+v", tags)
		}
	}

	ann := tagByName(t, repo, "ann")
	if !ann.Annotated || ann.Hash != second || ann.Object == "" ||
		ann.Object == ann.Hash || ann.Subject != "annotated subject" ||
		!strings.Contains(ann.Tagger, "alice") || ann.Date.IsZero() {
		t.Fatalf("annotated tag = %+v, want peeled %s", ann, second)
	}
	light := tagByName(t, repo, "light")
	if light.Annotated || light.Hash != first || light.Object != first ||
		light.Subject != "first" || light.Tagger != "" ||
		light.Date.Year() != 2020 {
		t.Fatalf("lightweight tag = %+v, want commit %s dated 2020", light, first)
	}
	if nested := tagByName(t, repo, "release/v1"); nested.Hash != second {
		t.Fatalf("nested tag = %+v", nested)
	}
	if shared := tagByName(t, repo, "v1"); shared.Hash != second {
		t.Fatalf("branch-named tag = %+v", shared)
	}
}

func TestTagCreateWithOptionsForceAndValidation(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	first := headHash(t, dir)
	write(t, dir, "a.txt", "two\n")
	commitAll(t, dir, "second")
	second := headHash(t, dir)
	repo := openRepo(t, dir)
	ctx := context.Background()

	if err := repo.CreateTagWithOptions(ctx, "v1", first, TagOptions{}); err != nil {
		t.Fatal(err)
	}
	// Existing name without Force is git's refusal; with Force
	// the tag moves.
	if err := repo.CreateTagWithOptions(ctx, "v1", second, TagOptions{}); err == nil {
		t.Fatal("recreating v1 without Force succeeded")
	}
	if got := tagByName(t, repo, "v1"); got.Hash != first {
		t.Fatalf("v1 moved without Force: %+v", got)
	}
	if err := repo.CreateTagWithOptions(ctx, "v1", second,
		TagOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	if got := tagByName(t, repo, "v1"); got.Hash != second {
		t.Fatalf("v1 after Force = %+v, want %s", got, second)
	}
	// Force can also replace a lightweight tag with an annotated
	// one.
	if err := repo.CreateTagWithOptions(ctx, "v1", first,
		TagOptions{Force: true, Message: "now annotated"}); err != nil {
		t.Fatal(err)
	}
	if got := tagByName(t, repo, "v1"); !got.Annotated || got.Hash != first ||
		got.Subject != "now annotated" {
		t.Fatalf("v1 after annotated Force = %+v", got)
	}

	// Signing without a message is refused before git runs.
	err := repo.CreateTagWithOptions(ctx, "signed", second, TagOptions{Sign: true})
	if err == nil || !strings.Contains(err.Error(), "message") {
		t.Fatalf("signed without message err = %v, want message refusal", err)
	}
	// With a message and a (fake) signing program it creates a
	// signed annotated tag. Via environment config, as in the
	// commit-signing tests: some sandboxes strip signing keys
	// from repository config files.
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "gpg.program")
	t.Setenv("GIT_CONFIG_VALUE_0", fakeGPG(t, dir))
	t.Setenv("GIT_CONFIG_KEY_1", "user.signingkey")
	t.Setenv("GIT_CONFIG_VALUE_1", "ABCDEF")
	if err := repo.CreateTagWithOptions(ctx, "signed", second,
		TagOptions{Sign: true, Message: "signed release"}); err != nil {
		t.Fatal(err)
	}
	if got := tagByName(t, repo, "signed"); !got.Annotated ||
		got.Hash != second || got.Subject != "signed release" {
		t.Fatalf("signed tag = %+v", got)
	}
	if body := gitOut(t, dir, "cat-file", "-p", "refs/tags/signed"); !strings.Contains(
		body, "BEGIN PGP SIGNATURE") {
		t.Fatalf("signed tag object has no signature:\n%s", body)
	}

	for _, tc := range []struct{ name, hash string }{
		{"", second}, {"  ", second}, {"-evil", second},
		{"bad..name", second}, {"bad name", second},
		{"ok", ""}, {"ok", "not-a-hash"}, {"ok", "-evil"},
	} {
		if err := repo.CreateTagWithOptions(ctx, tc.name, tc.hash,
			TagOptions{}); err == nil {
			t.Errorf("CreateTagWithOptions(%q, %q) = nil, want error",
				tc.name, tc.hash)
		}
	}
}

func TestTagDeleteLocal(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if err := repo.CreateTagWithOptions(ctx, "v1", repo.Head, TagOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteTag(ctx, "v1"); err != nil {
		t.Fatal(err)
	}
	if tags, err := repo.Tags(ctx); err != nil || len(tags) != 0 {
		t.Fatalf("Tags after delete = %v, %v", tags, err)
	}
	if err := repo.DeleteTag(ctx, "v1"); err == nil {
		t.Fatal("deleting a missing tag succeeded")
	}
	if err := repo.DeleteTag(ctx, "-evil"); err == nil {
		t.Fatal("deleting a flag-shaped tag name succeeded")
	}
}

func TestTagPushAndDeleteRemote(t *testing.T) {
	bare, one, _ := remoteSetup(t)
	repo := openRepo(t, one)
	ctx := context.Background()
	if err := repo.CreateTagWithOptions(ctx, "v1", repo.Head,
		TagOptions{Message: "release one"}); err != nil {
		t.Fatal(err)
	}
	// A same-named local branch must not ride along: PushTag
	// pushes exactly refs/tags/v1.
	runGit(t, one, "branch", "v1")
	if err := repo.PushTag(ctx, "origin", "v1"); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, bare, "refs/tags/v1") == "" {
		t.Fatal("tag v1 not on remote after PushTag")
	}
	if bareRef(t, bare, "refs/heads/v1") != "" {
		t.Fatal("PushTag also pushed branch v1")
	}
	// Pushing a tag that does not exist, and flag-shaped names,
	// are refused.
	if err := repo.PushTag(ctx, "origin", "nope"); err == nil {
		t.Fatal("PushTag of missing tag succeeded")
	}
	if err := repo.PushTag(ctx, "-evil", "v1"); err == nil {
		t.Fatal("PushTag with flag-shaped remote succeeded")
	}
	if err := repo.PushTag(ctx, "origin", "-evil"); err == nil {
		t.Fatal("PushTag with flag-shaped name succeeded")
	}

	if err := repo.DeleteRemoteTag(ctx, "origin", "v1"); err != nil {
		t.Fatal(err)
	}
	if bareRef(t, bare, "refs/tags/v1") != "" {
		t.Fatal("tag v1 still on remote after DeleteRemoteTag")
	}
	if bareRef(t, bare, "refs/heads/main") == "" {
		t.Fatal("DeleteRemoteTag touched the remote main branch")
	}
	// The local tag survives a remote delete.
	if got := tagByName(t, repo, "v1"); got.Hash != repo.Head {
		t.Fatalf("local v1 after remote delete = %+v", got)
	}
	if err := repo.DeleteRemoteTag(ctx, "-evil", "v1"); err == nil {
		t.Fatal("DeleteRemoteTag with flag-shaped remote succeeded")
	}
}

func TestTagCheckoutDetached(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	first := headHash(t, dir)
	write(t, dir, "a.txt", "two\n")
	commitAll(t, dir, "second")
	second := headHash(t, dir)
	repo := openRepo(t, dir)
	ctx := context.Background()
	if err := repo.CreateTagWithOptions(ctx, "v1", first,
		TagOptions{Message: "first release"}); err != nil {
		t.Fatal(err)
	}

	// A dirty change the checkout would overwrite is git's
	// refusal verbatim: HEAD and the edit both stay.
	write(t, dir, "a.txt", "dirty\n")
	if err := repo.CheckoutTag(ctx, "v1"); err == nil {
		t.Fatal("dirty CheckoutTag succeeded")
	}
	if repo.Branch != "main" || repo.Head != second {
		t.Fatalf("head after refused checkout = %q %s", repo.Branch, repo.Head)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "dirty\n" {
		t.Fatalf("dirty edit lost: %q", data)
	}

	write(t, dir, "a.txt", "two\n")
	if err := repo.CheckoutTag(ctx, "v1"); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "" || repo.Head != first {
		t.Fatalf("after CheckoutTag branch=%q head=%s, want detached at %s",
			repo.Branch, repo.Head, first)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "one\n" {
		t.Fatalf("a.txt = %q, want tagged version", data)
	}
	if err := repo.CheckoutTag(ctx, "-evil"); err == nil {
		t.Fatal("CheckoutTag with flag-shaped name succeeded")
	}
}

func TestTagMerge(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "side")
	write(t, dir, "side.txt", "side\n")
	commitAll(t, dir, "side commit")
	side := headHash(t, dir)
	runGit(t, dir, "switch", "main")
	write(t, dir, "main.txt", "main\n")
	commitAll(t, dir, "main commit")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if err := repo.CreateTagWithOptions(ctx, "vside", side,
		TagOptions{Message: "side release"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.MergeTag(ctx, "vside"); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "main" {
		t.Fatalf("branch after MergeTag = %q", repo.Branch)
	}
	for _, name := range []string{"side.txt", "main.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s missing after MergeTag: %v", name, err)
		}
	}
	if subject := gitOut(t, dir, "log", "-1", "--format=%s"); !strings.Contains(
		subject, "Merge") {
		t.Fatalf("HEAD subject = %q, want a merge commit", subject)
	}
	if err := repo.MergeTag(ctx, "-evil"); err == nil {
		t.Fatal("MergeTag with flag-shaped name succeeded")
	}
}

func TestTagMergeConflictStaysInProgress(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	runGit(t, dir, "switch", "-c", "side")
	write(t, dir, "a.txt", "side\n")
	commitAll(t, dir, "side change")
	side := headHash(t, dir)
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "main\n")
	commitAll(t, dir, "main change")
	repo := openRepo(t, dir)
	ctx := context.Background()
	if err := repo.CreateTagWithOptions(ctx, "vside", side, TagOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.MergeTag(ctx, "vside"); err == nil {
		t.Fatal("conflicting MergeTag succeeded")
	}
	op, err := repo.OperationState(ctx)
	if err != nil || op != OpMerge {
		t.Fatalf("OperationState = %q, %v; want merge in progress", op, err)
	}
	// Checkout refuses mid-operation instead of escaping it.
	if err := repo.CheckoutTag(ctx, "vside"); err == nil ||
		!strings.Contains(err.Error(), "in progress") {
		t.Fatalf("CheckoutTag mid-merge err = %v", err)
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if op, err := repo.OperationState(ctx); err != nil || op != OpNone {
		t.Fatalf("OperationState after abort = %q, %v", op, err)
	}
}
