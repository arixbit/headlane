package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// linearRepo: base, then one commit per name adding <name>.txt, so
// reordering is conflict-free. Returns hashes by subject.
func linearRepo(t *testing.T, names ...string) (string, *Repo, map[string]string) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "base.txt", "base\n")
	commitAll(t, dir, "base")
	for _, name := range names {
		write(t, dir, name+".txt", name+"\n")
		commitAll(t, dir, name)
	}
	repo := openRepo(t, dir)
	hashes := map[string]string{}
	commits, err := repo.Log(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range commits {
		hashes[c.Subject] = c.Hash
	}
	return dir, repo, hashes
}

func subjects(t *testing.T, repo *Repo) []string {
	t.Helper()
	out, err := repo.runner.Run(context.Background(), repo.Root,
		"log", "--reverse", "--format=%s", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func planFrom(t *testing.T, repo *Repo, from string, steps ...RebaseStep) RebasePlan {
	t.Helper()
	rng, err := repo.InteractiveRebaseRange(context.Background(), from)
	if err != nil {
		t.Fatal(err)
	}
	return RebasePlan{Base: rng.Base, Steps: steps}
}

func TestInteractiveRebaseReorderSquashDrop(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b", "c", "d")
	ctx := context.Background()
	pwned := filepath.Join(dir, "pwned")
	plan := planFrom(t, repo, h["a"],
		RebaseStep{Hash: h["b"], Action: RebasePick},
		RebaseStep{Hash: h["a"], Action: RebaseSquash,
			Message: "b and a\n\nbody $(touch " + pwned + ") 'quoted'"},
		RebaseStep{Hash: h["d"], Action: RebasePick},
		RebaseStep{Hash: h["c"], Action: RebaseDrop},
	)
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,b and a,d" {
		t.Errorf("subjects = %v, want [base b and a d]", got)
	}
	for _, name := range []string{"a.txt", "b.txt", "d.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s missing after rebase: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "c.txt")); !os.IsNotExist(err) {
		t.Error("c.txt should be dropped with its commit")
	}
	if _, err := os.Stat(pwned); !os.IsNotExist(err) {
		t.Error("message content was executed by a shell")
	}
	out, err := repo.runner.Run(ctx, dir, "log", "-2", "--format=%B", "HEAD~1")
	if err != nil || !strings.Contains(string(out), "'quoted'") {
		t.Errorf("squash body = %q err=%v", out, err)
	}
	if op, _ := repo.OperationState(ctx); op != OpNone {
		t.Errorf("operation %q left in progress", op)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "headlane-rebase")); !os.IsNotExist(err) {
		t.Error("rebase state directory not cleaned up")
	}
}

func TestInteractiveRebaseRewordFixupSquashDefault(t *testing.T) {
	_, repo, h := linearRepo(t, "a", "b", "c")
	ctx := context.Background()
	plan := planFrom(t, repo, h["a"],
		RebaseStep{Hash: h["a"], Action: RebaseReword, Message: "a renamed"},
		RebaseStep{Hash: h["b"], Action: RebaseFixup},
		RebaseStep{Hash: h["c"], Action: RebaseSquash},
	)
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a renamed" {
		t.Errorf("subjects = %v, want [base a renamed]", got)
	}
	// Squash without an edited message keeps git's combined message:
	// the reworded subject, then c's message in the body. Fixup's
	// message is discarded.
	out, err := repo.runner.Run(ctx, repo.Root, "log", "-1", "--format=%B")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "\nc\n") {
		t.Errorf("combined message = %q, want c in body", out)
	}
}

func TestInteractiveRebaseEditStopContinueAmends(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b")
	ctx := context.Background()
	plan := planFrom(t, repo, h["a"],
		RebaseStep{Hash: h["a"], Action: RebaseEdit},
		RebaseStep{Hash: h["b"], Action: RebasePick},
	)
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatalf("edit stop should not error: %v", err)
	}
	if op, _ := repo.OperationState(ctx); op != OpRebase {
		t.Fatalf("operation = %q, want rebase stopped", op)
	}
	subject, editing, err := repo.RebaseEditStop(ctx)
	if err != nil || !editing || subject != "a" {
		t.Errorf("RebaseEditStop = %q,%v,%v, want a,true,nil", subject, editing, err)
	}
	// A second interactive rebase refuses while one is in progress.
	if err := repo.InteractiveRebase(ctx, plan); err == nil {
		t.Error("interactive rebase during a rebase accepted")
	}
	// Amend a's content, stage it, Continue: git folds the staged
	// change into a, then picks b.
	write(t, dir, "a.txt", "a edited\n")
	runGit(t, dir, "add", "a.txt")
	if err := repo.ContinueOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a,b" {
		t.Errorf("subjects = %v", got)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "a edited\n" {
		t.Errorf("a.txt = %q, want edited content kept", data)
	}
	out, err := repo.runner.Run(ctx, dir, "show", "HEAD~1:a.txt")
	if err != nil || string(out) != "a edited\n" {
		t.Errorf("a commit content = %q err=%v, want amend folded in", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "headlane-rebase")); !os.IsNotExist(err) {
		t.Error("rebase state not cleaned after Continue finished it")
	}
}

// conflictRepo: base a=1, then a=2, then a=3 — dropping the middle
// commit conflicts.
func conflictRepo(t *testing.T) (string, *Repo, map[string]string) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "a.txt", "1\n")
	commitAll(t, dir, "base")
	write(t, dir, "a.txt", "2\n")
	commitAll(t, dir, "two")
	write(t, dir, "a.txt", "3\n")
	commitAll(t, dir, "three")
	write(t, dir, "c.txt", "c\n")
	commitAll(t, dir, "c")
	repo := openRepo(t, dir)
	hashes := map[string]string{}
	commits, _ := repo.Log(context.Background(), 0)
	for _, c := range commits {
		hashes[c.Subject] = c.Hash
	}
	return dir, repo, hashes
}

func TestInteractiveRebaseConflictAbortRestores(t *testing.T) {
	dir, repo, h := conflictRepo(t)
	ctx := context.Background()
	origHead := repo.Head
	plan := planFrom(t, repo, h["two"],
		RebaseStep{Hash: h["two"], Action: RebaseDrop},
		RebaseStep{Hash: h["three"], Action: RebasePick},
		RebaseStep{Hash: h["c"], Action: RebasePick},
	)
	if err := repo.InteractiveRebase(ctx, plan); err == nil {
		t.Fatal("conflicting rebase should return git's error")
	}
	if op, _ := repo.OperationState(ctx); op != OpRebase {
		t.Fatalf("operation = %q, want rebase in progress", op)
	}
	if _, editing, _ := repo.RebaseEditStop(ctx); editing {
		t.Error("conflict stop reported as edit stop")
	}
	if err := repo.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if repo.Head != origHead {
		t.Errorf("HEAD after abort = %s, want original %s", repo.Head, origHead)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,two,three,c" {
		t.Errorf("subjects after abort = %v", got)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "3\n" {
		t.Errorf("a.txt after abort = %q, want 3", data)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "headlane-rebase")); !os.IsNotExist(err) {
		t.Error("rebase state not cleaned after Abort")
	}
}

func TestInteractiveRebaseConflictResolveContinueKeepsReword(t *testing.T) {
	dir, repo, h := conflictRepo(t)
	ctx := context.Background()
	plan := planFrom(t, repo, h["two"],
		RebaseStep{Hash: h["two"], Action: RebaseDrop},
		RebaseStep{Hash: h["three"], Action: RebasePick},
		RebaseStep{Hash: h["c"], Action: RebaseReword, Message: "c renamed"},
	)
	if err := repo.InteractiveRebase(ctx, plan); err == nil {
		t.Fatal("expected conflict")
	}
	write(t, dir, "a.txt", "3\n")
	runGit(t, dir, "add", "a.txt")
	if err := repo.ContinueOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,three,c renamed" {
		t.Errorf("subjects = %v, want reword after conflict applied", got)
	}
}

func TestInteractiveRebaseMergeInRangeRefused(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "a\n")
	commitAll(t, dir, "base")
	runGit(t, dir, "switch", "-c", "feature")
	write(t, dir, "f.txt", "f\n")
	commitAll(t, dir, "feature")
	runGit(t, dir, "switch", "main")
	write(t, dir, "m.txt", "m\n")
	commitAll(t, dir, "main work")
	runGit(t, dir, "merge", "--no-edit", "feature")
	repo := openRepo(t, dir)
	ctx := context.Background()
	commits, _ := repo.Log(ctx, 0)
	var base string
	for _, c := range commits {
		if c.Subject == "base" {
			base = c.Hash
		}
	}
	rng, err := repo.InteractiveRebaseRange(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(rng.Merges) != 1 {
		t.Fatalf("merges = %v, want the merge commit reported", rng.Merges)
	}
	origHead := repo.Head
	var steps []RebaseStep
	for _, c := range rng.Commits {
		steps = append(steps, RebaseStep{Hash: c.Hash, Action: RebasePick})
	}
	err = repo.InteractiveRebase(ctx, RebasePlan{Base: rng.Base, Steps: steps})
	if err == nil || !strings.Contains(err.Error(), "merge commit") {
		t.Errorf("merge range error = %v, want refusal naming the merge", err)
	}
	if repo.Head != origHead {
		t.Error("HEAD moved on refused merge rebase")
	}
}

func TestInteractiveRebasePushedDetection(t *testing.T) {
	dir, repo, h := linearRepo(t, "a")
	ctx := context.Background()
	bare := filepath.Join(t.TempDir(), "remote.git")
	runGit(t, dir, "init", "--bare", bare)
	runGit(t, dir, "remote", "add", "origin", bare)
	runGit(t, dir, "push", "-u", "origin", "main")
	write(t, dir, "local.txt", "local\n")
	commitAll(t, dir, "local")
	repo = openRepo(t, dir)
	commits, _ := repo.Log(ctx, 0)
	var local string
	for _, c := range commits {
		if c.Subject == "local" {
			local = c.Hash
		}
	}
	rng, err := repo.InteractiveRebaseRange(ctx, h["base"])
	if err != nil {
		t.Fatal(err)
	}
	if !rng.Pushed[h["base"]] || !rng.Pushed[h["a"]] {
		t.Errorf("pushed = %v, want base and a pushed", rng.Pushed)
	}
	if rng.Pushed[local] {
		t.Error("unpushed local commit reported pushed")
	}
}

func TestInteractiveRebaseDirtyRefusedUntrackedKept(t *testing.T) {
	dir, repo, h := linearRepo(t, "a", "b")
	ctx := context.Background()
	origHead := repo.Head
	write(t, dir, "a.txt", "dirty\n")
	rng, err := repo.InteractiveRebaseRange(ctx, h["a"])
	if err != nil {
		t.Fatal(err)
	}
	if rng.DirtyTracked != 1 {
		t.Errorf("DirtyTracked = %d, want 1", rng.DirtyTracked)
	}
	plan := RebasePlan{Base: rng.Base, Steps: []RebaseStep{
		{Hash: h["a"], Action: RebaseReword, Message: "a2"},
		{Hash: h["b"], Action: RebasePick},
	}}
	err = repo.InteractiveRebase(ctx, plan)
	if err == nil || !strings.Contains(err.Error(), "stash") {
		t.Errorf("dirty error = %v, want refusal naming stash", err)
	}
	if repo.Head != origHead {
		t.Error("HEAD moved on dirty refusal")
	}
	// Clean the tracked change, leave an untracked file: allowed,
	// and the untracked file survives.
	runGit(t, dir, "checkout", "--", "a.txt")
	write(t, dir, "notes.txt", "notes\n")
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Error("untracked file lost")
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "base,a2,b" {
		t.Errorf("subjects = %v", got)
	}
}

func TestInteractiveRebaseRootAndDetached(t *testing.T) {
	dir, repo, h := linearRepo(t, "a")
	ctx := context.Background()
	rng, err := repo.InteractiveRebaseRange(ctx, h["base"])
	if err != nil {
		t.Fatal(err)
	}
	if rng.Base != "" {
		t.Errorf("root range Base = %q, want empty (--root)", rng.Base)
	}
	plan := RebasePlan{Steps: []RebaseStep{
		{Hash: h["base"], Action: RebaseReword, Message: "root renamed"},
		{Hash: h["a"], Action: RebasePick},
	}}
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, repo); strings.Join(got, ",") != "root renamed,a" {
		t.Errorf("subjects = %v", got)
	}
	// Detached HEAD: range reports it, rebase rewrites HEAD only.
	runGit(t, dir, "switch", "--detach", "HEAD")
	repo = openRepo(t, dir)
	commits, _ := repo.Log(ctx, 0)
	var aHash string
	for _, c := range commits {
		if c.Subject == "a" {
			aHash = c.Hash
		}
	}
	rng, err = repo.InteractiveRebaseRange(ctx, aHash)
	if err != nil {
		t.Fatal(err)
	}
	if !rng.Detached {
		t.Error("detached HEAD not reported")
	}
	plan = RebasePlan{Base: rng.Base, Steps: []RebaseStep{
		{Hash: aHash, Action: RebaseReword, Message: "a detached"},
	}}
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if repo.Branch != "" || headSubject(t, repo) != "a detached" {
		t.Errorf("branch=%q head=%q, want detached a detached", repo.Branch, headSubject(t, repo))
	}
}

func TestInteractiveRebaseRangeNonAncestorRefused(t *testing.T) {
	_, repo, _, _, feature := logRepo(t)
	_, err := repo.InteractiveRebaseRange(context.Background(), feature.Hash)
	if err == nil || !strings.Contains(err.Error(), "not an ancestor") {
		t.Errorf("error = %v, want non-ancestor refusal", err)
	}
}

func TestValidateRebasePlan(t *testing.T) {
	a := strings.Repeat("a", 40)
	b := strings.Repeat("b", 40)
	rangeHashes := []string{a, b}
	cases := []struct {
		name  string
		steps []RebaseStep
		want  string
	}{
		{"first squash", []RebaseStep{
			{Hash: a, Action: RebaseSquash}, {Hash: b, Action: RebasePick}}, "into nothing"},
		{"first kept squash after drop", []RebaseStep{
			{Hash: a, Action: RebaseDrop}, {Hash: b, Action: RebaseFixup}}, "into nothing"},
		{"drop all", []RebaseStep{
			{Hash: a, Action: RebaseDrop}, {Hash: b, Action: RebaseDrop}}, "drop every commit"},
		{"missing", []RebaseStep{
			{Hash: a, Action: RebasePick}}, "missing"},
		{"duplicate", []RebaseStep{
			{Hash: a, Action: RebasePick}, {Hash: a, Action: RebasePick}}, "not in the rebase range"},
		{"reword empty", []RebaseStep{
			{Hash: a, Action: RebaseReword, Message: "  "},
			{Hash: b, Action: RebasePick}}, "needs a message"},
		{"unknown action", []RebaseStep{
			{Hash: a, Action: "frobnicate"}, {Hash: b, Action: RebasePick}}, "unknown rebase action"},
		{"flag hash", []RebaseStep{
			{Hash: "--root", Action: RebasePick}, {Hash: b, Action: RebasePick}}, "not a commit hash"},
	}
	for _, tc := range cases {
		err := ValidateRebasePlan(tc.steps, rangeHashes, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want containing %q", tc.name, err, tc.want)
		}
	}
	if err := ValidateRebasePlan([]RebaseStep{
		{Hash: b, Action: RebasePick}, {Hash: a, Action: RebaseSquash},
	}, rangeHashes, nil); err != nil {
		t.Errorf("valid reordered plan refused: %v", err)
	}
}

func TestInteractiveRebasePathWithSpaceAndQuoteKeepsAuthorDate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "re po's")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	write(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "base", "--date=2020-01-02T03:04:05+00:00")
	write(t, dir, "b.txt", "b\n")
	commitAll(t, dir, "b")
	repo := openRepo(t, dir)
	ctx := context.Background()
	commits, _ := repo.Log(ctx, 0)
	var base Commit
	for _, c := range commits {
		if c.Subject == "base" {
			base = c
		}
	}
	plan := planFrom(t, repo, base.Hash,
		RebaseStep{Hash: base.Hash, Action: RebaseReword, Message: "base renamed"},
		RebaseStep{Hash: repo.Head, Action: RebasePick},
	)
	if err := repo.InteractiveRebase(ctx, plan); err != nil {
		t.Fatal(err)
	}
	out, err := repo.runner.Run(ctx, dir, "log", "--reverse", "--format=%s %aI", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "base renamed 2020-01-02T03:04:05+00:00") {
		t.Errorf("log = %q, want author date preserved through reword", out)
	}
}
