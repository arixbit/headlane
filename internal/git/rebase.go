package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Interactive rebase, IntelliJ's "Interactively Rebase from Here…":
// the commits from the selected one to HEAD, oldest first, each with
// an action (Pick / Reword / Edit / Squash / Fixup / Drop) and a
// reorderable order. This rewrites history, so the guards are the
// feature: a dirty tracked tree is refused with the reason (never
// silently stashed), merge commits in the range are refused rather
// than silently flattened, commits already on a remote are reported
// so the dialog can warn before rewriting them, and a conflict or an
// Edit stop leaves the rebase in progress under the same
// Continue/Abort banner as every other operation — Abort restores
// the original HEAD exactly.
//
// Execution drives real `git rebase -i` non-interactively. The todo
// list is written to a file under .git/headlane-rebase/ and a
// generated sequence-editor script copies it over git's todo; the
// editor is pinned to `true` so a squash's combined message is
// accepted as git composed it. Reword, and a squash group with an
// edited combined message, are expressed as pick/squash followed by
// a `break` todo line: git stops there, the engine amends the
// message itself (`commit --amend --only -F <file>`, so staged work
// is never swept in and no message content ever reaches a shell),
// then continues — a drive loop that runs until the rebase
// finishes, conflicts, or stops at an Edit step for the user. The
// pending-message queue persists in the state directory while the
// rebase is stopped, so a reword after a conflict still lands when
// the user resolves and Continues; the directory is removed when
// the rebase finishes or is aborted, and a stale one from a rebase
// finished in a terminal is overwritten by the next run, which the
// no-operation guard makes safe.

// RebaseAction is one row's instruction in the interactive rebase
// dialog, IntelliJ's action set.
type RebaseAction string

const (
	RebasePick   RebaseAction = "pick"
	RebaseReword RebaseAction = "reword"
	RebaseEdit   RebaseAction = "edit"
	RebaseSquash RebaseAction = "squash"
	RebaseFixup  RebaseAction = "fixup"
	RebaseDrop   RebaseAction = "drop"
)

// RebaseStep is one commit in the plan, in the order it will be
// applied (oldest first before any reorder). Message is the new
// message for Reword (required), and for Squash/Fixup the edited
// final message of its squash group ("" keeps git's combined
// message; when several steps of one group carry a message the last
// non-empty one wins, as it is the group's final word). Message is
// ignored for Pick/Edit/Drop.
type RebaseStep struct {
	Hash    string
	Action  RebaseAction
	Message string
}

// RebasePlan is a validated-in-InteractiveRebase rewrite: Base is
// the commit before the range ("" rebases from the root, --root),
// Steps must be exactly the range's commits, each once, in apply
// order.
type RebasePlan struct {
	Base  string
	Steps []RebaseStep
	// Onto is the new parent for the replayed range (a hash or a
	// ref name, resolved to a commit before git sees it); ""
	// replays onto Base as usual. The range itself is still
	// Base..HEAD — Onto only moves where it lands.
	Onto string
	// Autosquash folds pick steps whose subject starts with
	// fixup!/squash!/amend! into their target commit, git's
	// --autosquash rearrangement (AutosquashSteps) applied
	// before validation. Steps the user already gave an action
	// are respected as-is.
	Autosquash bool
	// UpdateRefs moves branch pointers that point at commits in
	// the range to the rewritten equivalents (--update-refs), so
	// a stacked branch follows its base instead of being left on
	// the old history.
	UpdateRefs bool
	// KeepEmpty keeps empty commits: ones that were empty to
	// begin with and ones that become empty when replayed onto
	// a base that already contains their change
	// (--keep-empty --empty=keep). Without it, originally
	// empty commits are still kept (git's interactive
	// default) but a commit that becomes empty stops the
	// rebase in progress for Continue/Abort.
	KeepEmpty bool
}

// AutosquashSteps is git's --autosquash rearrangement as a pure
// transform of a plan: a pick step whose commit subject starts
// with "fixup! ", "squash! " or "amend! " (prefixes may repeat —
// the outermost one decides the action, all of them are stripped
// for matching) moves to immediately after the earliest earlier
// commit in commits whose subject the remainder matches exactly
// or is a prefix of, and its action becomes fixup (fixup! and
// amend!) or squash (squash!). An amend! step's Message becomes
// its commit's body, the replacement message ("" when the body is
// empty); a squash! step keeps its Message as-is ("" lets git
// compose the combined message). A fixup!/squash!/amend! commit
// whose remainder matches no earlier commit in the range — or
// whose earliest match is not a kept step of the plan — stays in
// place with its planned action, as does every step the user
// already gave a non-pick action. Relative order is otherwise
// preserved; several fixups for one target keep their plan order
// after it. The input slice is not modified.
func AutosquashSteps(steps []RebaseStep, commits []Commit) []RebaseStep {
	byHash := make(map[string]Commit, len(commits))
	commitIndex := make(map[string]int, len(commits))
	for i, c := range commits {
		if _, seen := byHash[c.Hash]; !seen {
			byHash[c.Hash] = c
			commitIndex[c.Hash] = i
		}
	}
	stepIndex := make(map[string]int, len(steps))
	for i, step := range steps {
		if _, seen := stepIndex[step.Hash]; !seen {
			stepIndex[step.Hash] = i
		}
	}
	// moved[i] is the transformed step i; anchor[i] is the step
	// index it moves after, -1 when it stays in place.
	moved := make([]RebaseStep, len(steps))
	anchor := make([]int, len(steps))
	children := make(map[int][]int)
	for i, step := range steps {
		moved[i] = step
		anchor[i] = -1
		if step.Action != RebasePick {
			continue
		}
		commit, ok := byHash[step.Hash]
		if !ok {
			continue
		}
		action, remainder, ok := autosquashPrefix(commit.Subject)
		if !ok || remainder == "" {
			continue
		}
		// The earliest earlier commit the remainder matches is
		// the target — even when that commit cannot take the
		// fold (dropped, or not in the plan): folding into a
		// later same-subject commit instead would rewrite the
		// wrong commit, so the step then stays in place.
		target := -1
		for _, earlier := range commits[:commitIndex[step.Hash]] {
			if earlier.Subject == remainder ||
				strings.HasPrefix(earlier.Subject, remainder) {
				if j, inPlan := stepIndex[earlier.Hash]; inPlan &&
					steps[j].Action != RebaseDrop {
					target = j
				}
				break
			}
		}
		if target < 0 {
			continue
		}
		moved[i].Action = action
		if strings.HasPrefix(commit.Subject, "amend! ") {
			moved[i].Message = commit.Body
		}
		anchor[i] = target
		children[target] = append(children[target], i)
	}
	// Emit the unmoved steps in plan order, each followed by the
	// steps anchored to it (recursively, so a fixup of a moved
	// commit follows it to its new home). Anchors always point
	// at an earlier commit, so the walk cannot cycle; the
	// visited guard only covers malformed input.
	out := make([]RebaseStep, 0, len(steps))
	visited := make([]bool, len(steps))
	var emit func(i int)
	emit = func(i int) {
		if visited[i] {
			return
		}
		visited[i] = true
		out = append(out, moved[i])
		for _, child := range children[i] {
			emit(child)
		}
	}
	for i := range steps {
		if anchor[i] < 0 {
			emit(i)
		}
	}
	for i := range steps {
		emit(i)
	}
	return out
}

// autosquashPrefix strips repeated fixup!/squash!/amend! prefixes
// from a subject, reporting the action the outermost prefix
// implies and the remainder to match against target subjects.
func autosquashPrefix(subject string) (RebaseAction, string, bool) {
	action := RebaseAction("")
	rest := subject
	for {
		switch {
		case strings.HasPrefix(rest, "fixup! "):
			if action == "" {
				action = RebaseFixup
			}
			rest = rest[len("fixup! "):]
		case strings.HasPrefix(rest, "squash! "):
			if action == "" {
				action = RebaseSquash
			}
			rest = rest[len("squash! "):]
		case strings.HasPrefix(rest, "amend! "):
			if action == "" {
				action = RebaseFixup
			}
			rest = rest[len("amend! "):]
		default:
			return action, rest, action != ""
		}
	}
}

// RebaseRange is what the dialog shows for "rebase from here": the
// commits that would be rewritten and the facts the warnings need.
type RebaseRange struct {
	// Base is the parent of the oldest commit, "" when the range
	// starts at a root commit (the plan then uses --root).
	Base string
	// Commits are oldest first, selected commit through HEAD.
	Commits []Commit
	// Pushed holds the hashes already reachable from a
	// remote-tracking branch — rewriting them needs a force push
	// and rewrites history others may have pulled.
	Pushed map[string]bool
	// Merges holds the merge commits in the range; interactive
	// rebase here refuses them instead of flattening silently.
	Merges []string
	// DirtyTracked counts staged/unstaged tracked changes, which
	// refuse the rebase until committed or stashed.
	DirtyTracked int
	// Detached reports a detached HEAD: the rebase rewrites HEAD
	// itself and moves no branch.
	Detached bool
}

// InteractiveRebaseRange resolves "from hash to HEAD" for the
// dialog. hash must be an ancestor of HEAD (the current branch's
// own history is what gets rewritten); anything else is refused
// with the reason.
func (r *Repo) InteractiveRebaseRange(ctx context.Context, hash string) (RebaseRange, error) {
	var rng RebaseRange
	if err := validHash(hash); err != nil {
		return rng, err
	}
	if r.Head == "" {
		return rng, errors.New("no commits yet — nothing to rebase")
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"merge-base", "--is-ancestor", hash, "HEAD"); err != nil {
		return rng, fmt.Errorf(
			"%s is not an ancestor of HEAD — interactive rebase rewrites the current branch from a commit in its own history",
			hash[:min(7, len(hash))])
	}
	// The range is hash^..HEAD, or all of HEAD when hash is a root.
	commits, err := r.rangeCommits(ctx, hash)
	if err != nil {
		return rng, err
	}
	if len(commits) == 0 || commits[0].Hash != hash {
		return rng, fmt.Errorf("%s is not the oldest commit of its range to HEAD", hash[:7])
	}
	rng.Commits = commits
	if len(commits[0].Parents) > 0 {
		rng.Base = commits[0].Parents[0]
	}
	for _, c := range commits {
		if len(c.Parents) > 1 {
			rng.Merges = append(rng.Merges, c.Hash)
		}
	}
	// Pushed = reachable from any remote-tracking branch. The
	// complement (HEAD --not --remotes) is the unpushed set.
	rng.Pushed = map[string]bool{}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-list", "HEAD", "--not", "--remotes")
	if err != nil {
		return rng, err
	}
	unpushed := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			unpushed[line] = true
		}
	}
	for _, c := range commits {
		if !unpushed[c.Hash] {
			rng.Pushed[c.Hash] = true
		}
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return rng, err
	}
	for _, c := range changes {
		if !c.Untracked() {
			rng.DirtyTracked++
		}
	}
	rng.Detached = r.Branch == ""
	return rng, nil
}

// rangeCommits lists hash..HEAD oldest first, hash included. When
// hash has a parent the range is parent..HEAD; a root hash ranges
// over all of HEAD (its history is the branch's, merges included —
// the caller reports them).
func (r *Repo) rangeCommits(ctx context.Context, hash string) ([]Commit, error) {
	rev := "HEAD"
	if out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", hash+"^"); err == nil &&
		strings.TrimSpace(string(out)) != "" {
		rev = hash + "^..HEAD"
	}
	out, err := r.runner.Run(ctx, r.Root,
		"log", "--reverse", rev, logFormat)
	if err != nil {
		return nil, err
	}
	return ParseLog(out)
}

// planRangeCommits is rangeCommits for a plan's Base: Base..HEAD,
// or all of HEAD for a root plan.
func (r *Repo) planRangeCommits(ctx context.Context, base string) ([]Commit, error) {
	rev := "HEAD"
	if base != "" {
		if err := validHash(base); err != nil {
			return nil, err
		}
		if _, err := r.runner.Run(ctx, r.Root,
			"merge-base", "--is-ancestor", base, "HEAD"); err != nil {
			return nil, fmt.Errorf("rebase base %s is not an ancestor of HEAD", base[:7])
		}
		rev = base + "..HEAD"
	}
	out, err := r.runner.Run(ctx, r.Root,
		"log", "--reverse", rev, logFormat)
	if err != nil {
		return nil, err
	}
	return ParseLog(out)
}

// resolveCommitRev resolves a revision the user typed or picked — a
// hash, a branch or tag name, HEAD~2 — to the full hash of the
// commit it names, so only a plain hash ever reaches a later git
// command. A flag-shaped revision is refused outright; anything
// that does not resolve to a commit is git's error, verbatim.
func (r *Repo) resolveCommitRev(ctx context.Context, rev string) (string, error) {
	if err := validRevOperand(rev); err != nil {
		return "", fmt.Errorf("not a commit revision: %v", err)
	}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	hash := strings.TrimSpace(string(out))
	if err := validHash(hash); err != nil {
		return "", fmt.Errorf("revision %q resolved to %q, not a commit hash", rev, hash)
	}
	return hash, nil
}

// ValidateRebasePlan checks a plan against the range it claims to
// rewrite, without touching the repository: exactly the range's
// commits each once, no merge commits, a first kept commit that
// does not squash into nothing, at least one commit kept, and a
// message where Reword needs one. The dialog runs the same checks
// live (via the range it loaded) and the engine re-runs them here
// against fresh git state, so a stale dialog cannot rewrite the
// wrong history.
func ValidateRebasePlan(steps []RebaseStep, rangeHashes []string, merges []string) error {
	if len(steps) == 0 {
		return errors.New("nothing to rebase")
	}
	if len(merges) > 0 {
		return fmt.Errorf(
			"the range contains merge commit %s — interactive rebase here refuses merges rather than flattening them silently; rebase from a commit after the merge",
			merges[0][:min(7, len(merges[0]))])
	}
	want := map[string]int{}
	for _, h := range rangeHashes {
		want[h]++
	}
	kept := 0
	for i, step := range steps {
		if err := validHash(step.Hash); err != nil {
			return err
		}
		if want[step.Hash] == 0 {
			return fmt.Errorf("commit %s is not in the rebase range (or appears twice)", step.Hash[:7])
		}
		want[step.Hash]--
		switch step.Action {
		case RebasePick, RebaseEdit, RebaseDrop:
		case RebaseReword:
			if strings.TrimSpace(step.Message) == "" {
				return fmt.Errorf("reword of %s needs a message", step.Hash[:7])
			}
		case RebaseSquash, RebaseFixup:
			if kept == 0 {
				return fmt.Errorf(
					"%s cannot %s into nothing — the first kept commit must be pick, reword or edit (step %d)",
					step.Hash[:7], step.Action, i+1)
			}
		default:
			return fmt.Errorf("unknown rebase action %q", step.Action)
		}
		if step.Action != RebaseDrop {
			kept++
		}
	}
	for h, n := range want {
		if n > 0 {
			return fmt.Errorf("commit %s is missing from the rebase plan", h[:7])
		}
	}
	if kept == 0 {
		return errors.New("cannot drop every commit — at least one must be kept")
	}
	return nil
}

// InteractiveRebase executes the plan. A clean run rewrites the
// branch (or detached HEAD) and returns nil. An Edit stop also
// returns nil with the rebase left in progress — check
// OperationState / RebaseEditStop. A conflict returns git's error
// with the rebase in progress for the Continue/Abort banner; Abort
// restores the original HEAD exactly.
func (r *Repo) InteractiveRebase(ctx context.Context, plan RebasePlan) error {
	if err := r.guardNoOperation(ctx, "start an interactive rebase"); err != nil {
		return err
	}
	if r.Head == "" {
		return errors.New("no commits yet — nothing to rebase")
	}
	commits, err := r.planRangeCommits(ctx, plan.Base)
	if err != nil {
		return err
	}
	steps := plan.Steps
	if plan.Autosquash {
		steps = AutosquashSteps(steps, commits)
	}
	var hashes, merges []string
	for _, c := range commits {
		hashes = append(hashes, c.Hash)
		if len(c.Parents) > 1 {
			merges = append(merges, c.Hash)
		}
	}
	if err := ValidateRebasePlan(steps, hashes, merges); err != nil {
		return err
	}
	onto := ""
	if strings.TrimSpace(plan.Onto) != "" {
		onto, err = r.resolveCommitRev(ctx, strings.TrimSpace(plan.Onto))
		if err != nil {
			return fmt.Errorf("rebase onto %q: %v", plan.Onto, err)
		}
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return err
	}
	dirty := 0
	for _, c := range changes {
		if !c.Untracked() {
			dirty++
		}
	}
	if dirty > 0 {
		return fmt.Errorf(
			"%d tracked local change(s) — commit or stash them before an interactive rebase; nothing was stashed for you",
			dirty)
	}

	var updateRefs map[int][]string
	if plan.UpdateRefs {
		updateRefs, err = r.updateRefLines(ctx, steps)
		if err != nil {
			return err
		}
	}

	dir, err := r.rebaseStateDir(ctx)
	if err != nil {
		return err
	}
	// Fresh state: the guard above proved no operation is running,
	// so anything here is stale from a rebase finished elsewhere.
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	messages, err := r.writeRebaseTodo(dir, steps, updateRefs)
	if err != nil {
		return err
	}
	if err := writePendingMessages(dir, messages); err != nil {
		return err
	}
	seq := filepath.Join(dir, "sequence-editor.sh")
	script := "#!/bin/sh\ncp \"$(dirname \"$0\")/todo\" \"$1\"\n"
	if err := os.WriteFile(seq, []byte(script), 0o755); err != nil {
		return err
	}
	args := []string{"rebase", "-i"}
	if plan.UpdateRefs {
		args = append(args, "--update-refs")
	}
	if plan.KeepEmpty {
		// --keep-empty alone only covers commits that were
		// empty to begin with (already the interactive
		// default); --empty=keep is what keeps a commit that
		// becomes empty when replayed, instead of stopping.
		args = append(args, "--keep-empty", "--empty=keep")
	}
	if onto != "" {
		args = append(args, "--onto", onto)
	}
	if plan.Base == "" {
		args = append(args, "--root")
	} else {
		args = append(args, plan.Base)
	}
	env := []string{
		"GIT_SEQUENCE_EDITOR=" + shellQuote(seq),
		"GIT_EDITOR=true",
	}
	_, runErr := r.runEnv(ctx, env, args...)
	return r.driveRebase(ctx, runErr)
}

// driveRebase runs the break/amend/continue loop after a rebase
// command (the initial run, or a Continue). It returns when the
// rebase finishes (nil, state cleaned), conflicts (git's error,
// state kept for Continue/Abort), or stops at an Edit step (nil,
// state kept, banner owns it). A break stop amends the next
// pending message and continues; an amend failure (a hook, say)
// returns its error with the rebase still stopped at the break, so
// Continue retries and Abort remains available.
func (r *Repo) driveRebase(ctx context.Context, runErr error) error {
	for i := 0; ; i++ {
		op, err := r.OperationState(ctx)
		if err != nil {
			r.refreshHead(ctx)
			return runErr
		}
		if op == OpNone {
			r.refreshHead(ctx)
			r.cleanupRebaseState(ctx)
			return runErr
		}
		if runErr != nil {
			// Conflict (or another stop git reported as an
			// error): the banner owns it from here.
			r.refreshHead(ctx)
			return runErr
		}
		kind, _ := r.RebaseStop(ctx)
		if kind != "break" {
			// Edit stop, or a stop we do not drive: the user
			// Continues or Aborts from the banner.
			r.refreshHead(ctx)
			return nil
		}
		if i > 10000 {
			r.refreshHead(ctx)
			return errors.New("interactive rebase stopped too many times; Abort to restore the original HEAD")
		}
		if err := r.applyPendingMessage(ctx); err != nil {
			r.refreshHead(ctx)
			return err
		}
		_, runErr = r.runEnv(ctx, []string{"GIT_EDITOR=true"},
			"-c", "core.editor=true", "rebase", "--continue")
	}
}

// continueRebase is ContinueOperation's rebase half: from a break
// stop it amends first (driveRebase does), from a conflict or Edit
// stop it runs git's --continue (which folds staged Edit changes
// into the commit and commits a resolved conflict), then drives
// any following breaks.
func (r *Repo) continueRebase(ctx context.Context) error {
	if kind, _ := r.RebaseStop(ctx); kind == "break" {
		return r.driveRebase(ctx, nil)
	}
	_, err := r.runEnv(ctx, []string{"GIT_EDITOR=true"},
		"-c", "core.editor=true", "rebase", "--continue")
	return r.driveRebase(ctx, err)
}

// pendingMessages is the queue of reword/squash-group messages
// waiting for their break stops, persisted so it survives conflict
// and Edit stops.
type pendingMessages struct {
	Messages []string `json:"messages"`
}

func writePendingMessages(dir string, messages []string) error {
	data, err := json.Marshal(pendingMessages{Messages: messages})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "pending.json"), data, 0o644)
}

// applyPendingMessage amends HEAD's message with the head of the
// pending queue at a break stop, popping it only after the amend
// succeeds so a hook refusal can be retried with Continue. No
// queue (a break from a terminal rebase) is a no-op: Continue just
// proceeds.
func (r *Repo) applyPendingMessage(ctx context.Context) error {
	dir, err := r.rebaseStateDir(ctx)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(dir, "pending.json"))
	if err != nil {
		return nil
	}
	var pending pendingMessages
	if err := json.Unmarshal(data, &pending); err != nil {
		return fmt.Errorf("interactive rebase state is unreadable (%v); Abort to restore the original HEAD", err)
	}
	if len(pending.Messages) == 0 {
		return nil
	}
	msgPath := filepath.Join(dir, "message-current")
	body := strings.TrimRight(pending.Messages[0], "\n") + "\n"
	if err := os.WriteFile(msgPath, []byte(body), 0o644); err != nil {
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"commit", "--amend", "--only", "-F", msgPath, "--"); err != nil {
		return err
	}
	return writePendingMessages(dir, pending.Messages[1:])
}

// updateRefLines maps a step index to the branch refs an
// --update-refs rebase must move once that step has been
// replayed. Git implements --update-refs by generating
// `update-ref` todo commands, which our sequence editor would
// overwrite with the plan's todo — so the engine generates the
// same commands itself: every local branch pointing at a commit
// in the plan, except branches checked out in a worktree (the
// current branch moves with the rebase itself), placed after
// the squash group the branch's commit ends up in.
func (r *Repo) updateRefLines(ctx context.Context,
	steps []RebaseStep) (map[int][]string, error) {
	trees, err := r.Worktrees(ctx)
	if err != nil {
		return nil, err
	}
	checkedOut := map[string]bool{}
	for _, tree := range trees {
		if tree.Branch != "" {
			checkedOut[tree.Branch] = true
		}
	}
	stepIndex := make(map[string]int, len(steps))
	for i, step := range steps {
		stepIndex[step.Hash] = i
	}
	out, err := r.runner.Run(ctx, r.Root, "for-each-ref",
		"--format=%(refname)%00%(objectname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	lines := map[int][]string{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		ref, hash, found := strings.Cut(line, "\x00")
		if !found {
			return nil, fmt.Errorf("git for-each-ref: malformed line %q", line)
		}
		if checkedOut[strings.TrimPrefix(ref, "refs/heads/")] {
			continue
		}
		i, inPlan := stepIndex[hash]
		if !inPlan {
			continue
		}
		// The branch moves to the commit its tip becomes: the
		// end of the squash group folding into (or containing)
		// the tip, so a branch on a commit that later steps
		// squash into still lands on the combined commit. A
		// dropped tip lands on whatever HEAD is then, as it
		// would had the user edited git's own todo to drop.
		end := i
		if steps[i].Action != RebaseDrop {
			for end+1 < len(steps) &&
				(steps[end+1].Action == RebaseSquash ||
					steps[end+1].Action == RebaseFixup) {
				end++
			}
		}
		lines[end] = append(lines[end], ref)
	}
	return lines, nil
}

// writeRebaseTodo renders the plan as a git todo list in dir and
// returns the pending-message queue in break order. Reword is
// pick+break; a squash group with an edited message breaks after
// the group; the drive loop amends at each break. updateRefs
// (from updateRefLines, nil without --update-refs) adds an
// update-ref command after the step — and after its message
// break, so the branch lands on the amended commit.
func (r *Repo) writeRebaseTodo(dir string, steps []RebaseStep,
	updateRefs map[int][]string) ([]string, error) {
	var lines, messages []string
	for i, step := range steps {
		switch step.Action {
		case RebaseDrop:
			lines = append(lines, "drop "+step.Hash)
		case RebaseReword:
			lines = append(lines, "pick "+step.Hash, "break")
			messages = append(messages, step.Message)
		case RebasePick, RebaseEdit, RebaseSquash, RebaseFixup:
			lines = append(lines, string(step.Action)+" "+step.Hash)
		}
		// An edited squash-group message amends once, after the
		// group's last squash/fixup: amending mid-group would let
		// the next squash combine the edited message with its own.
		if step.Action == RebaseSquash || step.Action == RebaseFixup {
			next := RebaseAction("")
			if i+1 < len(steps) {
				next = steps[i+1].Action
			}
			if next != RebaseSquash && next != RebaseFixup {
				if message := groupMessage(steps, i); message != "" {
					lines = append(lines, "break")
					messages = append(messages, message)
				}
			}
		}
		for _, ref := range updateRefs[i] {
			lines = append(lines, "update-ref "+ref)
		}
	}
	path := filepath.Join(dir, "todo")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return nil, err
	}
	return messages, nil
}

// groupMessage is the edited final message of the squash group
// ending at index end: the last non-empty Message among its
// consecutive squash/fixup steps.
func groupMessage(steps []RebaseStep, end int) string {
	message := ""
	for i := end; i >= 0; i-- {
		if steps[i].Action != RebaseSquash && steps[i].Action != RebaseFixup {
			break
		}
		if message == "" && strings.TrimSpace(steps[i].Message) != "" {
			message = steps[i].Message
		}
	}
	return message
}

// RebaseStop reports how a rebase in progress is stopped: "edit"
// at an Edit step, "break" at a message-amend break, or "" for a
// conflict or any other stop. Subject is HEAD's subject at an Edit
// stop — what the banner needs to say "editing" instead of
// "conflicts resolved". The done file's last instruction is the
// step git stopped after applying.
func (r *Repo) RebaseStop(ctx context.Context) (kind, subject string) {
	op, err := r.OperationState(ctx)
	if err != nil || op != OpRebase {
		return "", ""
	}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--git-path", "rebase-merge/done")
	if err != nil {
		return "", ""
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		// rebase-apply backend or a stop before any step: not a
		// stop we can name.
		return "", ""
	}
	last := ""
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			last = line
		}
	}
	switch {
	case last == "break":
		return "break", ""
	case strings.HasPrefix(last, "edit "):
		out, err := r.runner.Run(ctx, r.Root, "log", "-1", "--format=%s", "HEAD")
		if err != nil {
			return "edit", ""
		}
		return "edit", strings.TrimSpace(string(out))
	}
	return "", ""
}

// RebaseEditStop is RebaseStop's Edit half, for callers that only
// care about the editing banner.
func (r *Repo) RebaseEditStop(ctx context.Context) (subject string, editing bool, err error) {
	kind, subject := r.RebaseStop(ctx)
	return subject, kind == "edit", nil
}

// rebaseStateDir is .git/headlane-rebase for this worktree.
func (r *Repo) rebaseStateDir(ctx context.Context) (string, error) {
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSpace(string(out)), "headlane-rebase"), nil
}

// cleanupRebaseState removes the interactive-rebase state once no
// operation is in progress (finished or aborted). Called by
// Continue/Abort; a no-op while still stopped.
func (r *Repo) cleanupRebaseState(ctx context.Context) {
	if op, err := r.OperationState(ctx); err != nil || op != OpNone {
		return
	}
	if dir, err := r.rebaseStateDir(ctx); err == nil {
		_ = os.RemoveAll(dir)
	}
}

// runEnv runs git with extra environment; a runner without env
// support is an error rather than a silently unpinned editor.
func (r *Repo) runEnv(ctx context.Context, env []string, args ...string) ([]byte, error) {
	er, ok := r.runner.(interface {
		RunEnv(ctx context.Context, dir string, env []string, args ...string) ([]byte, error)
	})
	if !ok {
		return nil, errors.New("git runner does not support environment pinning")
	}
	return er.RunEnv(ctx, r.Root, env, args...)
}

// shellQuote single-quotes s for POSIX shell: the only character
// that cannot appear inside single quotes is the quote itself,
// closed, escaped and reopened.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
