package mainpage

import (
	"context"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Interactive rebase dialog, IntelliJ's "Interactively Rebase from
// Here…": the commits from the chosen one to HEAD, oldest first
// (the order they will be applied), each with an action drop-down
// (Pick / Reword / Edit / Squash / Fixup / Drop) and up/down
// reorder buttons and drag-reorder (MyGo List.Reorder, beta.11;
// buttons/keyboard remain for accessibility). Selecting
// a Reword/Squash row opens its message editor below the list; a
// squash message left untouched keeps git's combined message, an
// edited one becomes the group's final message. Warnings are
// IntelliJ's: pushed commits in the range are named before history
// is rewritten, merge commits and a dirty tracked tree refuse with
// the reason and Start disabled — nothing is stashed silently.
// Conflicts and Edit stops land in the existing Continue/Abort
// banner, which names an Edit stop as editing.

var rebaseActionLabels = []string{"Pick", "Reword", "Edit", "Squash", "Fixup", "Drop"}

// rebaseRow is one dialog row: the commit, its chosen action, and
// its message (the original until edited in the editor below).
type rebaseRow struct {
	commit  git.Commit
	action  *ui.Signal[string]
	message *ui.Signal[string]
	pushed  bool
}

func (row rebaseRow) originalMessage() string {
	if row.commit.Body != "" {
		return row.commit.Subject + "\n\n" + row.commit.Body
	}
	return row.commit.Subject
}

// openInteractiveRebase loads the range from c to HEAD and opens
// the dialog. presetReword is Edit Commit Message on a non-HEAD
// commit: that row starts as Reword, selected, message ready.
func (a *App) openInteractiveRebase(c git.Commit, presetReword bool) {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	rng, err := a.repo.InteractiveRebaseRange(ctx, c.Hash)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.rebaseRange = rng
	rows := make([]rebaseRow, 0, len(rng.Commits))
	for _, commit := range rng.Commits {
		action := "Pick"
		if presetReword && commit.Hash == c.Hash {
			action = "Reword"
		}
		row := rebaseRow{
			commit: commit,
			action: ui.NewSignal(action),
			pushed: rng.Pushed[commit.Hash],
		}
		row.message = ui.NewSignal(row.originalMessage())
		rows = append(rows, row)
	}
	a.rebaseRows.Set(rows)
	a.rebaseOnto.Set("")
	a.rebaseAutosquash.Set(false)
	a.rebaseUpdateRefs.Set(false)
	a.rebaseKeepEmpty.Set(false)
	a.selectRebaseRow(c.Hash)
	a.rebaseOpen.Set(true)
}

// selectRebaseRow makes hash the row whose message the editor
// shows, loading its current message text.
func (a *App) selectRebaseRow(hash string) {
	a.rebaseSel.Set(hash)
	for _, row := range a.rebaseRows.Peek() {
		if row.commit.Hash == hash {
			a.rebaseMsg.Set(row.message.Peek())
			return
		}
	}
}

func (a *App) selectedRebaseRow() (rebaseRow, bool) {
	for _, row := range a.rebaseRows.Get() {
		if row.commit.Hash == a.rebaseSel.Get() {
			return row, true
		}
	}
	return rebaseRow{}, false
}

// moveRebaseRow swaps a row with its neighbour — the reorder
// gesture (IntelliJ drags; buttons are MyGo's equivalent).
func (a *App) moveRebaseRow(hash string, delta int) {
	rows := append([]rebaseRow(nil), a.rebaseRows.Peek()...)
	for i, row := range rows {
		if row.commit.Hash != hash {
			continue
		}
		j := i + delta
		if j < 0 || j >= len(rows) {
			return
		}
		rows[i], rows[j] = rows[j], rows[i]
		a.rebaseRows.Set(rows)
		a.selectRebaseRow(hash)
		return
	}
}

// rebaseSteps is the plan the dialog currently describes. A squash
// message counts only when edited away from the commit's own —
// untouched means git's combined message.
func (a *App) rebaseSteps() []git.RebaseStep {
	var steps []git.RebaseStep
	for _, row := range a.rebaseRows.Get() {
		action := git.RebaseAction(strings.ToLower(row.action.Get()))
		step := git.RebaseStep{Hash: row.commit.Hash, Action: action}
		switch action {
		case git.RebaseReword:
			step.Message = row.message.Get()
		case git.RebaseSquash, git.RebaseFixup:
			if row.message.Get() != row.originalMessage() {
				step.Message = row.message.Get()
			}
		}
		steps = append(steps, step)
	}
	return steps
}

// rebaseState is whether Start can run, and the reason shown either
// way — the same validation the engine re-runs against fresh git
// state, plus the range facts (merges, dirty tree) that refuse.
func (a *App) rebaseState() (bool, string) {
	rng := a.rebaseRange
	if a.protectedBlocked(a.currentBranch()) {
		return false, a.protectedBlockNote(a.currentBranch())
	}
	if len(rng.Merges) > 0 {
		// --rebase-merges path: merge commits must stay Pick;
		// squash/fixup/edit/autosquash/update-refs are refused
		// by the engine with the reason.
		for _, step := range a.rebaseSteps() {
			switch step.Action {
			case git.RebaseSquash, git.RebaseFixup, git.RebaseEdit:
				return false, "With merge commits in the range (--rebase-merges), only Pick/Drop/Reword are supported — squash/fixup/edit would flatten or break the merge topology."
			}
		}
		if a.rebaseAutosquash.Get() || a.rebaseUpdateRefs.Get() {
			return false, "Autosquash and update-refs are not supported with merge commits in the range — turn them off."
		}
	}
	if rng.DirtyTracked > 0 {
		return false, fmt.Sprintf(
			"%d tracked local change(s) — commit or stash them first (Stash… in the Commit panel); nothing is stashed for you.",
			rng.DirtyTracked)
	}
	if onto := strings.TrimSpace(a.rebaseOnto.Get()); onto != "" &&
		(strings.HasPrefix(onto, "-") || strings.ContainsAny(onto, " \t\n")) {
		return false, "Onto must be a branch, tag, or commit hash."
	}
	var hashes []string
	for _, c := range rng.Commits {
		hashes = append(hashes, c.Hash)
	}
	merges := rng.Merges
	if len(merges) > 0 {
		merges = nil // --rebase-merges path validates in the engine
	}
	if err := git.ValidateRebasePlan(a.rebaseSteps(), hashes, merges); err != nil {
		return false, err.Error()
	}
	if len(rng.Merges) > 0 {
		return true, "Merge commits in range: --rebase-merges keeps the topology (Pick/Drop/Reword only); Abort restores the original HEAD."
	}
	return true, "Rewrites the commits above; Abort restores the original HEAD."
}

// rebaseWarning is the pushed/detached warning line, "" when the
// range is purely local history on a branch.
func (a *App) rebaseWarning() string {
	pushed := 0
	for _, row := range a.rebaseRows.Get() {
		if row.pushed && row.action.Get() != "Drop" {
			pushed++
		}
	}
	var parts []string
	if pushed > 0 {
		parts = append(parts, fmt.Sprintf(
			"%d commit(s) already pushed — rewriting them will need a force push and rewrites history others may have pulled",
			pushed))
	}
	if warning := a.protectedWarning(a.currentBranch()); warning != "" {
		parts = append(parts, strings.TrimSuffix(warning, ". ")+
			" — interactive rebase rewrites it")
	}
	if a.rebaseRange.Detached {
		parts = append(parts,
			"HEAD is detached — the rebase rewrites HEAD itself and moves no branch")
	}
	return strings.Join(parts, "; ")
}

func (a *App) doInteractiveRebase() {
	if ok, _ := a.rebaseState(); !ok {
		return
	}
	plan := git.RebasePlan{
		Base:       a.rebaseRange.Base,
		Steps:      a.rebaseSteps(),
		Onto:       strings.TrimSpace(a.rebaseOnto.Peek()),
		Autosquash: a.rebaseAutosquash.Peek(),
		UpdateRefs: a.rebaseUpdateRefs.Peek(),
		KeepEmpty:  a.rebaseKeepEmpty.Peek(),
	}
	a.rebaseOpen.Set(false)
	repo := a.repo
	hasMerges := len(a.rebaseRange.Merges) > 0
	a.runOp("Interactive rebase", writeTimeout, func(ctx context.Context) (opResult, error) {
		var err error
		if hasMerges {
			err = repo.InteractiveRebaseMerges(ctx, plan)
		} else {
			err = repo.InteractiveRebase(ctx, plan)
		}
		if err != nil {
			return opResult{}, err
		}
		// An Edit stop returns success with the rebase still in
		// progress; say so instead of claiming it finished.
		if op, err := repo.OperationState(ctx); err == nil && op == git.OpRebase {
			kind, subject := repo.RebaseStop(ctx)
			if kind == "edit" {
				return opResult{
					status:     "Rebase stopped for editing at '" + subject + "' — Continue or Abort",
					selectHead: true,
				}, nil
			}
			return opResult{status: "Rebase in progress — Continue or Abort", selectHead: true}, nil
		}
		return opResult{status: "Interactive rebase finished", selectHead: true}, nil
	})
}

// isAncestorOfHead reports whether hash is in HEAD's own history,
// walking parents through the loaded Log — the menu's enablement
// check; the engine re-verifies against git.
func (a *App) isAncestorOfHead(hash string) bool {
	if a.repo == nil || a.repo.Head == "" {
		return false
	}
	parents := map[string][]string{}
	for _, c := range a.commits.Peek() {
		parents[c.Hash] = c.Parents
	}
	seen := map[string]bool{}
	stack := []string{a.repo.Head}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == hash {
			return true
		}
		if seen[cur] {
			continue
		}
		seen[cur] = true
		stack = append(stack, parents[cur]...)
	}
	return false
}

func (a *App) rebaseDialogs() {
	ui.Dialog(a.rebaseOpen, func(panel ui.Element) {
		panel.Style(s.Width(680))
		// Keyboard reorder: the parent/child bindings (Alt+Up/
		// Down by default) move the selected step while this
		// modal dialog is open — window shortcuts are held by
		// the modal layer, so they are registered here. The
		// binding is read when the dialog content builds; a
		// keymap change applies from the next open.
		if b := a.effectiveBinding("parent"); !b.none {
			ui.Shortcut(b.mods, b.key, func() {
				a.moveRebaseRow(a.rebaseSel.Peek(), -1)
			})
		}
		if b := a.effectiveBinding("child"); !b.none {
			ui.Shortcut(b.mods, b.key, func() {
				a.moveRebaseRow(a.rebaseSel.Peek(), 1)
			})
		}
		ui.Text(a.lt("Interactive Rebase")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			branch := a.branchLabel.Get()
			return fmt.Sprintf("Commits to rebase on '%s', oldest first — the order they will be applied. Select a row to edit its message; %s / %s moves the selected row.",
				branch,
				a.effectiveBinding("parent").display(),
				a.effectiveBinding("child").display())
		}).Style(s.FontSize(12), muted)
		ui.List(a.rebaseRows, func(row rebaseRow) string { return row.commit.Hash },
			func(row rebaseRow, _ ui.ListRow) {
				ui.Row().Style(s.Height(30), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if a.rebaseSel.Get() == row.commit.Hash {
							return "▸"
						}
						return " "
					}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
					ui.Select(row.action, rebaseActionLabels).
						Label("Action for " + row.commit.Subject)
					ui.Text(row.commit.Short).Style(s.FontSize(11), muted, oneLine)
					ui.Button(row.commit.Subject).
						Key("rebase-row-" + row.commit.Hash).
						Label("Select " + row.commit.Subject).
						OnClick(func() { a.selectRebaseRow(row.commit.Hash) })
					ui.Box().Style(s.Grow(1))
					ui.Show(func() bool { return row.pushed }, func() {
						ui.Text(a.lt("pushed")).Style(s.FontSize(11),
							s.TextColor(s.Palette.Accent), oneLine)
					})
					ui.Button("↑").Key("rebase-up-" + row.commit.Hash).
						Label("Move up " + row.commit.Subject).
						OnClick(func() { a.moveRebaseRow(row.commit.Hash, -1) })
					ui.Button("↓").Key("rebase-down-" + row.commit.Hash).
						Label("Move down " + row.commit.Subject).
						OnClick(func() { a.moveRebaseRow(row.commit.Hash, 1) })
				})
			}).RowHeight(30).Reorder(func(rows []int, to int) {
			a.rebaseRows.Set(ui.MoveItems(a.rebaseRows.Peek(), rows, to))
		}).Label("Commits to rebase").
			Style(s.Height(240), s.Width(s.Fill))
		ui.Show(func() bool {
			row, ok := a.selectedRebaseRow()
			return ok && (row.action.Get() == "Reword" || row.action.Get() == "Squash")
		}, func() {
			ui.Text(func() string {
				row, _ := a.selectedRebaseRow()
				if row.action.Get() == "Squash" {
					return "Combined message for the squash group — edit it to replace git's combined message, leave it to keep git's."
				}
				return "New message for '" + row.commit.Subject + "'."
			}).Style(s.FontSize(12), muted)
			ui.TextArea(a.rebaseMsg).Placeholder("Commit message").
				Label("Rebase commit message").
				Style(s.Height(80), s.Width(s.Fill))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Onto:")).Style(s.FontSize(12), muted)
			ui.TextInput(a.rebaseOnto).
				Placeholder("Optional — branch, tag, or hash to replay onto").
				Label("Rebase onto").Style(s.Grow(1))
		})
		ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Checkbox(a.rebaseAutosquash, "Autosquash fixup!/squash!").
				Label("Autosquash")
			ui.Checkbox(a.rebaseUpdateRefs, "Update stacked branches").
				Label("Update refs")
			ui.Checkbox(a.rebaseKeepEmpty, "Keep empty commits").
				Label("Keep empty")
		})
		ui.Show(func() bool { return a.rebaseWarning() != "" }, func() {
			ui.Text(func() string { return a.rebaseWarning() }).
				Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		})
		ui.Text(func() string {
			_, reason := a.rebaseState()
			return reason
		}).Style(s.FontSize(12), muted)
		ui.Text(func() string { return a.rebasePreviewText() }).
			Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.lt("Cancel")).Key("rebase-cancel").
				OnClick(func() { a.rebaseOpen.Set(false) })
			ui.PrimaryButton(a.lt("Start Rebasing")).Key("rebase-start").
				Disabled(func() bool {
					ok, _ := a.rebaseState()
					return a.busy.Get() || !ok
				}).OnClick(a.doInteractiveRebase)
		})
	})
}
