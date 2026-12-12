package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeHash(c string) string { return strings.Repeat(c, 40) }

func stepOrder(steps []RebaseStep) string {
	var parts []string
	for _, s := range steps {
		parts = append(parts, s.Hash[:1]+":"+string(s.Action))
	}
	return strings.Join(parts, ",")
}

func TestAutosquashSteps(t *testing.T) {
	a, b := fakeHash("a"), fakeHash("b")
	f1, x, f2 := fakeHash("1"), fakeHash("2"), fakeHash("3")
	s, u := fakeHash("4"), fakeHash("5")
	commits := []Commit{
		{Hash: a, Subject: "alpha"},
		{Hash: b, Subject: "beta"},
		{Hash: f1, Subject: "fixup! alpha"},
		{Hash: x, Subject: "fixup! nonexistent"},
		{Hash: f2, Subject: "fixup! alpha"},
		{Hash: s, Subject: "squash! beta"},
		{Hash: u, Subject: "fixup! alpha"},
	}
	steps := []RebaseStep{
		{Hash: a, Action: RebasePick},
		{Hash: b, Action: RebasePick},
		{Hash: f1, Action: RebasePick},
		{Hash: x, Action: RebasePick},
		{Hash: f2, Action: RebasePick},
		{Hash: s, Action: RebasePick, Message: "beta combined"},
		{Hash: u, Action: RebaseEdit},
	}
	got := AutosquashSteps(steps, commits)
	// Both fixups land after alpha in plan order, the squash
	// after beta; the unmatched fixup and the user-set edit
	// stay where they were.
	want := "a:pick,1:fixup,3:fixup,b:pick,4:squash,2:pick,5:edit"
	if stepOrder(got) != want {
		t.Errorf("order = %s, want %s", stepOrder(got), want)
	}
	if got[4].Message != "beta combined" {
		t.Errorf("squash message = %q, want kept as-is", got[4].Message)
	}
	if steps[2].Action != RebasePick {
		t.Error("input steps mutated")
	}
}

func TestAutosquashStepsAmendRepeatedPrefixAndPrefixMatch(t *testing.T) {
	a, b := fakeHash("a"), fakeHash("b")
	am, rep, repSquash := fakeHash("1"), fakeHash("2"), fakeHash("3")
	commits := []Commit{
		{Hash: a, Subject: "add feature to parser"},
		{Hash: b, Subject: "beta"},
		{Hash: am, Subject: "amend! add feature", Body: "add feature better\n\nwhy"},
		{Hash: rep, Subject: "fixup! fixup! beta"},
		{Hash: repSquash, Subject: "squash! squash! beta"},
	}
	steps := []RebaseStep{
		{Hash: a, Action: RebasePick},
		{Hash: b, Action: RebasePick},
		{Hash: am, Action: RebasePick},
		{Hash: rep, Action: RebasePick},
		{Hash: repSquash, Action: RebasePick},
	}
	got := AutosquashSteps(steps, commits)
	want := "a:pick,1:fixup,b:pick,2:fixup,3:squash"
	if stepOrder(got) != want {
		t.Errorf("order = %s, want %s", stepOrder(got), want)
	}
	if got[1].Message != "add feature better\n\nwhy" {
		t.Errorf("amend message = %q, want the amend commit's body", got[1].Message)
	}
	// An amend! with no body carries no replacement message.
	commits[2].Body = ""
	steps[2].Message = "stale"
	if got := AutosquashSteps(steps, commits); got[1].Message != "" {
		t.Errorf("empty-body amend message = %q, want empty", got[1].Message)
	}
}

func TestAutosquashStepsEarliestMatchAndDroppedTarget(t *testing.T) {
	a1, a2, f := fakeHash("a"), fakeHash("b"), fakeHash("1")
	commits := []Commit{
		{Hash: a1, Subject: "same"},
		{Hash: a2, Subject: "same subject longer"},
		{Hash: f, Subject: "fixup! same"},
	}
	steps := []RebaseStep{
		{Hash: a1, Action: RebasePick},
		{Hash: a2, Action: RebasePick},
		{Hash: f, Action: RebasePick},
	}
	if got := AutosquashSteps(steps, commits); stepOrder(got) != "a:pick,1:fixup,b:pick" {
		t.Errorf("order = %s, want fixup after the earliest match", stepOrder(got))
	}
	// The earliest match is dropped: the fixup must not fold
	// into the later same-subject commit instead.
	steps[0].Action = RebaseDrop
	got := AutosquashSteps(steps, commits)
	if stepOrder(got) != "a:drop,b:pick,1:pick" {
		t.Errorf("order = %s, want fixup left in place as pick", stepOrder(got))
	}
}

func TestAutosquashStepsReorderedPlanAndFirstSquashValidation(t *testing.T) {
	a, b, f := fakeHash("a"), fakeHash("b"), fakeHash("1")
	commits := []Commit{
		{Hash: a, Subject: "alpha"},
		{Hash: b, Subject: "beta"},
		{Hash: f, Subject: "fixup! alpha"},
	}
	steps := []RebaseStep{
		{Hash: f, Action: RebasePick},
		{Hash: a, Action: RebasePick},
		{Hash: b, Action: RebasePick},
	}
	if got := AutosquashSteps(steps, commits); stepOrder(got) != "a:pick,1:fixup,b:pick" {
		t.Errorf("order = %s, want fixup moved after its target", stepOrder(got))
	}
	// A transform that leaves a squash first still fails
	// ValidateRebasePlan.
	steps = []RebaseStep{
		{Hash: a, Action: RebaseSquash},
		{Hash: f, Action: RebasePick},
	}
	got := AutosquashSteps(steps, []Commit{commits[0], commits[2]})
	err := ValidateRebasePlan(got, []string{a, f}, nil)
	if err == nil || !strings.Contains(err.Error(), "into nothing") {
		t.Errorf("validation error = %v, want first-squash refusal", err)
	}
}

func refHash(t *testing.T, repo *Repo, ref string) string {
	t.Helper()
	out, err := repo.runner.Run(context.Background(), repo.Root,
		"rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func refSubjects(t *testing.T, repo *Repo, ref string) []string {
	t.Helper()
	out, err := repo.runner.Run(context.Background(), repo.Root,
		"log", "--reverse", "--format=%s", ref)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func showFile(t *testing.T, repo *Repo, revPath string) string {
	t.Helper()
	out, err := repo.runner.Run(context.Background(), repo.Root,
		"show", revPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func hashesBySubject(t *testing.T, repo *Repo) map[string]string {
	t.Helper()
	commits, err := repo.Log(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	for _, c := range commits {
		hashes[c.Subject] = c.Hash
	}
	return hashes
}

func TestAutosquashInteractiveRebaseFoldsFixupAndAmend(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b")
	ctx := context.Background()
	write(t, dir, "a.txt", "a fixed\n")
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "commit", "--fixup="+h["a"])
	runGit(t, dir, "commit", "--allow-empty", "-m", "amend! b", "-m", "b better")
	repo = openRepo(t, dir)
	h = hashesBySubject(t, repo)
	plan := RebasePlan{Base: h["base"], Autosquash: true, Steps: []RebaseStep{
		{Hash: h["a"], Action: RebasePick},
		{Hash: h["b"], Action: RebasePick},
		{Hash: h["fixup! a"], Action: RebasePick},
		{Hash: h["amend! b"], Action: RebasePick},
	}}
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a,b better" {
		t.Errorf("subjects = %v, want [base a b better]", got)
	}
	if got := showFile(t, repo, "HEAD~1:a.txt"); got != "a fixed\n" {
		t.Errorf("a commit a.txt = %q, want the fixup folded in", got)
	}
}

func TestRebaseOntoMovesBranchPoint(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "base.txt", "base\n")
	commitAll(t, dir, "base")
	runGit(t, dir, "switch", "-c", "other")
	write(t, dir, "x.txt", "x\n")
	commitAll(t, dir, "x")
	runGit(t, dir, "switch", "main")
	write(t, dir, "a.txt", "a\n")
	commitAll(t, dir, "a")
	write(t, dir, "b.txt", "b\n")
	commitAll(t, dir, "b")
	repo := openRepo(t, dir)
	h := hashesBySubject(t, repo)
	ctx := context.Background()
	origHead := repo.Head
	steps := []RebaseStep{
		{Hash: h["a"], Action: RebasePick},
		{Hash: h["b"], Action: RebasePick},
	}
	for _, onto := range []string{"--root", "no-such-ref"} {
		plan := RebasePlan{Base: h["base"], Steps: steps, Onto: onto}
		if err := repo.InteractiveRebase(ctx, plan); err == nil {
			t.Errorf("onto %q accepted", onto)
		}
	}
	if repo.Head != origHead {
		t.Error("HEAD moved on refused onto")
	}
	// Onto by ref name: a and b replay onto other's tip.
	plan := RebasePlan{Base: h["base"], Steps: steps, Onto: "other"}
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,x,a,b" {
		t.Errorf("subjects = %v, want [base x a b]", got)
	}
	for _, name := range []string{"x.txt", "a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s missing after onto rebase: %v", name, err)
		}
	}
}

func TestRebaseOntoWithRoot(t *testing.T) {
	dir, repo, h := linearRepo(t, "a")
	ctx := context.Background()
	// An unrelated root commit on its own branch.
	out, err := repo.runner.Run(ctx, dir, "mktree")
	if err != nil {
		t.Fatal(err)
	}
	out, err = repo.runner.Run(ctx, dir, "commit-tree",
		strings.TrimSpace(string(out)), "-m", "other root")
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "branch", "other", strings.TrimSpace(string(out)))
	plan := RebasePlan{Onto: "other", Steps: []RebaseStep{
		{Hash: h["base"], Action: RebasePick},
		{Hash: h["a"], Action: RebasePick},
	}}
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "other root,base,a" {
		t.Errorf("subjects = %v, want [other root base a]", got)
	}
}

func TestRebaseUpdateRefsMovesStackedBranch(t *testing.T) {
	for _, updateRefs := range []bool{true, false} {
		_, repo, h := linearRepo(t, "a", "b", "c")
		ctx := context.Background()
		runGit(t, repo.Root, "branch", "stacked", h["b"])
		runGit(t, repo.Root, "branch", "at-a", h["a"])
		plan := RebasePlan{Base: h["base"], UpdateRefs: updateRefs, Steps: []RebaseStep{
			{Hash: h["a"], Action: RebaseReword, Message: "a renamed"},
			{Hash: h["b"], Action: RebasePick},
			{Hash: h["c"], Action: RebasePick},
		}}
		if err := repo.InteractiveRebase(ctx, plan); err != nil {
			t.Fatal(err)
		}
		stacked := refHash(t, repo, "stacked")
		if updateRefs {
			if stacked == h["b"] {
				t.Error("stacked branch left on the old history")
			}
			if got := refSubjects(t, repo, "stacked"); strings.Join(got, ",") != "base,a renamed,b" {
				t.Errorf("stacked subjects = %v, want [base a renamed b]", got)
			}
			if _, err := repo.runner.Run(ctx, repo.Root,
				"merge-base", "--is-ancestor", "stacked", "HEAD"); err != nil {
				t.Error("stacked is not an ancestor of the rewritten HEAD")
			}
			// A branch on the reworded commit itself lands on
			// the amended commit, after the message break.
			if got := refSubjects(t, repo, "at-a"); strings.Join(got, ",") != "base,a renamed" {
				t.Errorf("at-a subjects = %v, want [base a renamed]", got)
			}
		} else if stacked != h["b"] || refHash(t, repo, "at-a") != h["a"] {
			t.Error("branch moved without --update-refs")
		}
	}
}

func TestRebaseKeepEmpty(t *testing.T) {
	// Replaying a onto a commit that already contains a's
	// change makes a empty: --keep-empty keeps it, without the
	// flag git stops at it with the rebase in progress. (A
	// commit that was empty to begin with is kept by
	// interactive rebase either way.)
	for _, keepEmpty := range []bool{true, false} {
		dir := initRepo(t)
		write(t, dir, "base.txt", "base\n")
		commitAll(t, dir, "base")
		runGit(t, dir, "switch", "-c", "other")
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "a already")
		runGit(t, dir, "switch", "main")
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "a")
		write(t, dir, "b.txt", "b\n")
		commitAll(t, dir, "b")
		repo := openRepo(t, dir)
		h := hashesBySubject(t, repo)
		plan := RebasePlan{
			Base: h["base"], Onto: "other", KeepEmpty: keepEmpty,
			Steps: []RebaseStep{
				{Hash: h["a"], Action: RebasePick},
				{Hash: h["b"], Action: RebasePick},
			},
		}
		ctx := context.Background()
		err := repo.InteractiveRebase(ctx, plan)
		if keepEmpty {
			if err != nil {
				t.Fatal(err)
			}
			if got := subjects(t, repo); strings.Join(got, ",") != "base,a already,a,b" {
				t.Errorf("subjects = %v, want the emptied commit kept", got)
			}
			continue
		}
		if err == nil {
			t.Fatal("rebase onto a base already containing a should stop at the empty commit")
		}
		if op, _ := repo.OperationState(ctx); op != OpRebase {
			t.Fatalf("operation = %q, want rebase left in progress", op)
		}
		if err := repo.AbortOperation(ctx); err != nil {
			t.Fatal(err)
		}
		if got := subjects(t, repo); strings.Join(got, ",") != "base,a,b" {
			t.Errorf("subjects after abort = %v, want original history", got)
		}
	}
}

func TestFixupCommitStagedOnly(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b")
	ctx := context.Background()
	write(t, dir, "a.txt", "a fixed\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "b.txt", "b dirty\n")
	write(t, dir, "notes.txt", "notes\n")
	newHead, err := repo.FixupCommit(ctx, h["a"], FixupInto)
	if err != nil {
		t.Fatal(err)
	}
	if newHead == h["b"] || repo.Head != newHead {
		t.Errorf("new HEAD = %s, want a fresh commit on top of b", newHead)
	}
	if got := headSubject(t, repo); got != "fixup! a" {
		t.Errorf("HEAD subject = %q, want fixup! a", got)
	}
	if got := showFile(t, repo, "HEAD:a.txt"); got != "a fixed\n" {
		t.Errorf("fixup commit a.txt = %q, want staged content", got)
	}
	if got := showFile(t, repo, "HEAD:b.txt"); got != "b\n" {
		t.Errorf("fixup commit b.txt = %q, want unstaged change left out", got)
	}
	if change, ok := statusOf(t, repo, "b.txt"); !ok ||
		change.Index != ' ' || change.Worktree != 'M' {
		t.Errorf("b.txt status = %+v ok=%v, want unstaged modification kept", change, ok)
	}
	if change, ok := statusOf(t, repo, "notes.txt"); !ok || !change.Untracked() {
		t.Errorf("notes.txt status = %+v ok=%v, want untracked kept", change, ok)
	}
	if _, ok := statusOf(t, repo, "a.txt"); ok {
		t.Error("a.txt still dirty after fixup commit")
	}
	// Nothing staged now (b.txt is only unstaged): refused,
	// HEAD unchanged.
	if _, err := repo.FixupCommit(ctx, h["a"], FixupInto); err == nil ||
		!strings.Contains(err.Error(), "nothing staged") {
		t.Errorf("nothing-staged error = %v", err)
	}
	if repo.Head != newHead {
		t.Error("HEAD moved on nothing-staged refusal")
	}
	// Squash mode names the commit squash! without an editor.
	runGit(t, dir, "add", "b.txt")
	if _, err := repo.FixupCommit(ctx, h["b"], SquashInto); err != nil {
		t.Fatal(err)
	}
	if got := headSubject(t, repo); got != "squash! b" {
		t.Errorf("HEAD subject = %q, want squash! b", got)
	}
	if _, ok := statusOf(t, repo, "notes.txt"); !ok {
		t.Error("untracked file lost")
	}
}

func TestFixupCommitRefusals(t *testing.T) {
	dir, repo, h := linearRepo(t, "a")
	ctx := context.Background()
	runGit(t, dir, "switch", "-c", "other")
	write(t, dir, "x.txt", "x\n")
	commitAll(t, dir, "x")
	runGit(t, dir, "switch", "main")
	repo = openRepo(t, dir)
	h = hashesBySubject(t, repo)
	write(t, dir, "a.txt", "a fixed\n")
	runGit(t, dir, "add", "a.txt")
	origHead := repo.Head
	cases := []struct {
		name   string
		target string
		mode   FixupMode
		want   string
	}{
		{"head target", origHead, FixupInto, "amend it instead"},
		{"non-ancestor", h["x"], FixupInto, "not an ancestor"},
		{"bad hash", "zzzz", FixupInto, "not a commit hash"},
		{"bad mode", h["a"], FixupMode("bogus"), "unknown fixup mode"},
	}
	for _, tc := range cases {
		if _, err := repo.FixupCommit(ctx, tc.target, tc.mode); err == nil ||
			!strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want containing %q", tc.name, err, tc.want)
		}
	}
	if repo.Head != origHead {
		t.Error("HEAD moved on refused fixup")
	}
	if change, ok := statusOf(t, repo, "a.txt"); !ok || !change.Staged() {
		t.Errorf("a.txt status = %+v ok=%v, want staged change kept", change, ok)
	}

	// Mid-rebase, a fixup commit refuses like every other op.
	_, repo2, h2 := linearRepo(t, "a", "b")
	plan := planFrom(t, repo2, h2["a"],
		RebaseStep{Hash: h2["a"], Action: RebaseEdit},
		RebaseStep{Hash: h2["b"], Action: RebasePick},
	)
	if err := repo2.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	write(t, repo2.Root, "a.txt", "a edited\n")
	runGit(t, repo2.Root, "add", "a.txt")
	if _, err := repo2.FixupCommit(ctx, h2["base"], FixupInto); err == nil ||
		!strings.Contains(err.Error(), "in progress") {
		t.Errorf("mid-rebase error = %v, want operation refusal", err)
	}
	if err := repo2.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSquashIntoCommitFixupEndToEnd(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b")
	ctx := context.Background()
	write(t, dir, "a.txt", "a fixed\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "notes.txt", "notes\n")
	if err := repo.SquashIntoCommit(ctx, h["a"], FixupInto); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a,b" {
		t.Errorf("subjects = %v, want [base a b] with no fixup commit left", got)
	}
	if got := showFile(t, repo, "HEAD~1:a.txt"); got != "a fixed\n" {
		t.Errorf("a commit a.txt = %q, want folded content", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Error("untracked file lost")
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("operation %q left in progress", op)
	}
}

func TestSquashIntoCommitSquashModeAndRootTarget(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b")
	ctx := context.Background()
	write(t, dir, "a.txt", "a fixed\n")
	runGit(t, dir, "add", "a.txt")
	if err := repo.SquashIntoCommit(ctx, h["a"], SquashInto); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a,b" {
		t.Errorf("subjects = %v, want [base a b]", got)
	}
	if got := showFile(t, repo, "HEAD~1:a.txt"); got != "a fixed\n" {
		t.Errorf("a commit a.txt = %q, want folded content", got)
	}
	out, err := repo.runner.Run(ctx, dir, "log", "-1", "--format=%B", "HEAD~1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "squash!") {
		t.Errorf("combined message = %q, want no squash! marker left", out)
	}
	// Folding into the root commit rebases with --root.
	h = hashesBySubject(t, repo)
	write(t, dir, "base.txt", "base fixed\n")
	runGit(t, dir, "add", "base.txt")
	if err := repo.SquashIntoCommit(ctx, h["base"], FixupInto); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a,b" {
		t.Errorf("subjects after root fold = %v", got)
	}
	if got := showFile(t, repo, "HEAD~2:base.txt"); got != "base fixed\n" {
		t.Errorf("root commit base.txt = %q, want folded content", got)
	}
}

func TestSquashIntoCommitDirtyUnstagedRefusedBeforeFixup(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b")
	ctx := context.Background()
	origHead := repo.Head
	// Nothing staged at all.
	if err := repo.SquashIntoCommit(ctx, h["a"], FixupInto); err == nil ||
		!strings.Contains(err.Error(), "nothing staged") {
		t.Errorf("nothing-staged error = %v", err)
	}
	// Staged payload plus an unstaged tracked change: the
	// rebase would refuse the dirty tree, so the fold refuses
	// before creating the fixup commit.
	write(t, dir, "a.txt", "a fixed\n")
	runGit(t, dir, "add", "a.txt")
	write(t, dir, "b.txt", "b dirty\n")
	err := repo.SquashIntoCommit(ctx, h["a"], FixupInto)
	if err == nil || !strings.Contains(err.Error(), "1 unstaged tracked") {
		t.Errorf("dirty error = %v, want refusal naming the count", err)
	}
	if repo.Head != origHead {
		t.Error("fixup commit created despite the dirty-tree refusal")
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a,b" {
		t.Errorf("subjects = %v, want history untouched", got)
	}
	if change, ok := statusOf(t, repo, "a.txt"); !ok || !change.Staged() {
		t.Errorf("a.txt status = %+v ok=%v, want payload still staged", change, ok)
	}
	if change, ok := statusOf(t, repo, "b.txt"); !ok || change.Worktree != 'M' {
		t.Errorf("b.txt status = %+v ok=%v, want unstaged change kept", change, ok)
	}
}

func TestSquashIntoCommitConflictLeavesRebase(t *testing.T) {
	dir, repo, h := conflictRepo(t)
	ctx := context.Background()
	// Fold a change to a.txt into "two"; replaying "three"
	// (a.txt 2 -> 3) on top of it conflicts.
	write(t, dir, "a.txt", "2 fixed\n")
	runGit(t, dir, "add", "a.txt")
	if err := repo.SquashIntoCommit(ctx, h["two"], FixupInto); err == nil {
		t.Fatal("conflicting fold should return git's error")
	}
	if op, _ := repo.OperationState(ctx); op != OpRebase {
		t.Fatalf("operation = %q, want rebase left in progress", op)
	}
	// Abort returns to the pre-rebase HEAD, fixup commit
	// included, so the fold can be retried.
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,two,three,c,fixup! two" {
		t.Errorf("subjects after abort = %v, want the fixup commit kept", got)
	}
}

func TestRewordCommitNonHeadHeadAndRefusals(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b")
	ctx := context.Background()
	runGit(t, dir, "switch", "-c", "other", h["base"])
	write(t, dir, "x.txt", "x\n")
	commitAll(t, dir, "x")
	runGit(t, dir, "switch", "main")
	repo = openRepo(t, dir)
	h = hashesBySubject(t, repo)

	if err := repo.RewordCommit(ctx, h["x"], "x renamed"); err == nil ||
		!strings.Contains(err.Error(), "not an ancestor") {
		t.Errorf("non-ancestor error = %v", err)
	}
	if err := repo.RewordCommit(ctx, h["a"], "  "); err == nil {
		t.Error("empty reword message accepted")
	}
	if err := repo.RewordCommit(ctx, h["a"], "a renamed"); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a renamed,b" {
		t.Errorf("subjects = %v, want [base a renamed b]", got)
	}
	if got := showFile(t, repo, "HEAD~1:a.txt"); got != "a\n" {
		t.Errorf("reworded a.txt = %q, want content preserved", got)
	}
	// A dirty tracked tree refuses a non-HEAD reword.
	h = hashesBySubject(t, repo)
	write(t, dir, "b.txt", "b dirty\n")
	if err := repo.RewordCommit(ctx, h["base"], "base renamed"); err == nil ||
		!strings.Contains(err.Error(), "tracked local change") {
		t.Errorf("dirty error = %v, want engine refusal", err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a renamed,b" {
		t.Errorf("subjects after dirty refusal = %v", got)
	}
	runGit(t, dir, "checkout", "--", "b.txt")
	// HEAD reword amends the message only: staged work stays
	// staged and out of the commit.
	write(t, dir, "staged.txt", "staged\n")
	runGit(t, dir, "add", "staged.txt")
	if err := repo.RewordCommit(ctx, repo.Head, "b renamed"); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a renamed,b renamed" {
		t.Errorf("subjects = %v, want HEAD reworded", got)
	}
	if change, ok := statusOf(t, repo, "staged.txt"); !ok || !change.Staged() {
		t.Errorf("staged.txt status = %+v ok=%v, want still staged", change, ok)
	}
	if _, err := repo.runner.Run(ctx, dir, "show", "HEAD:staged.txt"); err == nil {
		t.Error("staged file swept into the HEAD reword")
	}
}
