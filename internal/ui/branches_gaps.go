package mainpage

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Branch-popup gaps against IntelliJ/Rebased: favourite (starred)
// branches, grouping local branches by prefix, updating a
// non-current branch fast-forward-only from its upstream, and
// deleting merged branches in bulk. Favourites and the grouping
// toggle persist in settings (config.Settings); batch push is
// deliberately not here — Push… already covers the current
// branch, and pushing many branches at once needs its own
// per-branch upstream/force story before it can be honest.
//
// Dialog/menu state for this file lives in branchGapsState, keyed
// by *App in a package-level sync.Map, instead of App fields:
// mainpage.go owns the App struct and this file must not grow it
// from the side. The version signal is read by branchesMenu so
// toggling a favourite or the grouping (plain settings fields,
// not signals) rebuilds the open popup.

type branchGapsState struct {
	version       *ui.Signal[int]
	mergedOpen    *ui.Signal[bool]
	mergedLoading *ui.Signal[bool]
	mergedNote    *ui.Signal[string]
	mergedList    *ui.Signal[[]mergedRow]
	confirmOpen   *ui.Signal[bool]
	checks        map[string]*ui.Signal[bool]
	gen           int // merged-list load generation guard
}

var branchGapsStates sync.Map // *App -> *branchGapsState

func (a *App) branchGaps() *branchGapsState {
	st, _ := branchGapsStates.LoadOrStore(a, &branchGapsState{
		version:       ui.NewSignal(0),
		mergedOpen:    ui.NewSignal(false),
		mergedLoading: ui.NewSignal(false),
		mergedNote:    ui.NewSignal(""),
		mergedList:    ui.NewSignalFunc[[]mergedRow](nil, nil),
		confirmOpen:   ui.NewSignal(false),
		checks:        map[string]*ui.Signal[bool]{},
	})
	return st.(*branchGapsState)
}

func (st *branchGapsState) bump() { st.version.Set(st.version.Peek() + 1) }

// repoRoot is the settings key for per-repository state
// (favourites): the open repository's root, falling back to the
// last loaded root path before a repo is open.
func (a *App) repoRoot() string {
	if a.repo != nil && a.repo.Root != "" {
		return a.repo.Root
	}
	return a.rootPath.Peek()
}

// --- pure helpers (tested headless) ---

// branchPrefix is the grouping prefix: the part before the first
// '/', or "" for an unprefixed branch (main, feature).
func branchPrefix(name string) string {
	prefix, _, found := strings.Cut(name, "/")
	if !found {
		return ""
	}
	return prefix
}

type branchGroup struct {
	Prefix   string // "" for unprefixed branches
	Branches []git.Branch
}

// groupBranches groups locals by prefix, keeping first-appearance
// order of both groups and the branches inside them (git's order
// in, grouped order out — no re-sorting the user did not ask for).
func groupBranches(branches []git.Branch) []branchGroup {
	var groups []branchGroup
	index := map[string]int{}
	for _, b := range branches {
		prefix := branchPrefix(b.Name)
		i, ok := index[prefix]
		if !ok {
			i = len(groups)
			index[prefix] = i
			groups = append(groups, branchGroup{Prefix: prefix})
		}
		groups[i].Branches = append(groups[i].Branches, b)
	}
	return groups
}

func isFavourite(favourites []string, name string) bool {
	for _, fav := range favourites {
		if fav == name {
			return true
		}
	}
	return false
}

// favouriteBranches resolves starred names against the loaded
// locals, in starred order; a starred branch that no longer
// exists is skipped (its star survives in settings).
func favouriteBranches(list git.BranchList, favourites []string) []git.Branch {
	var out []git.Branch
	for _, name := range favourites {
		if b, ok := findLocal(list, name); ok {
			out = append(out, b)
		}
	}
	return out
}

// mergedRow is one row of the Delete Merged Branches dialog.
type mergedRow struct {
	Name      string
	Protected bool
}

// mergedRows builds dialog rows from the engine's merged list:
// trimmed, de-duplicated, order preserved, the current branch
// excluded (it is merged into itself by definition and can never
// be deleted), protected branches flagged so the dialog can keep
// them unchecked and disabled.
func mergedRows(names []string, current string, isProtected func(string) bool) []mergedRow {
	var rows []mergedRow
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || name == current || seen[name] {
			continue
		}
		seen[name] = true
		rows = append(rows, mergedRow{
			Name:      name,
			Protected: isProtected != nil && isProtected(name),
		})
	}
	return rows
}

// selectedMerged is the checked, deletable subset. A protected
// row is excluded even if its checkbox somehow reads checked:
// protection is enforced here, not only by the disabled widget.
func selectedMerged(rows []mergedRow, checked map[string]bool) []string {
	var out []string
	for _, row := range rows {
		if !row.Protected && checked[row.Name] {
			out = append(out, row.Name)
		}
	}
	return out
}

// mergedConfirmText lists what the confirm is about to delete,
// naming every branch up to a cap so a long list stays readable.
func mergedConfirmText(names []string) string {
	const cap = 20
	listed := names
	suffix := ""
	if len(names) > cap {
		listed = names[:cap]
		suffix = fmt.Sprintf("\n…and %d more", len(names)-cap)
	}
	return fmt.Sprintf(
		"Delete %d merged branch(es)? They are fully merged, so no commits are lost.\n\n%s%s",
		len(names), strings.Join(listed, "\n"), suffix)
}

// --- favourites / grouping toggles ---

func (a *App) toggleFavourite(name string) {
	root := a.repoRoot()
	if root == "" {
		return
	}
	a.settings.ToggleFavourite(root, name)
	a.saveSettings()
	a.branchGaps().bump()
}

func (a *App) toggleGroupByPrefix() {
	a.settings.BranchGroupByPrefix = !a.settings.BranchGroupByPrefix
	a.saveSettings()
	a.branchGaps().bump()
}

// dropFavourites unstars branches deleted from inside Headlane,
// so a later branch reusing the name does not silently inherit
// the star. Branches deleted elsewhere keep theirs (see config).
func (a *App) dropFavourites(names []string) {
	root := a.repoRoot()
	if root == "" || len(names) == 0 {
		return
	}
	changed := false
	for _, name := range names {
		if isFavourite(a.settings.Favourites(root), name) {
			a.settings.ToggleFavourite(root, name)
			changed = true
		}
	}
	if changed {
		a.saveSettings()
		a.branchGaps().bump()
	}
}

// renameFavourite moves a star across an in-app rename.
func (a *App) renameFavourite(from, to string) {
	root := a.repoRoot()
	if root == "" || !isFavourite(a.settings.Favourites(root), from) {
		return
	}
	a.settings.ToggleFavourite(root, from)
	if !isFavourite(a.settings.Favourites(root), to) {
		a.settings.ToggleFavourite(root, to)
	}
	a.saveSettings()
	a.branchGaps().bump()
}

// doUpdateBranchFF fast-forwards a non-current branch to its
// upstream (fetch + ff-only, engine-side). A diverged branch is
// git's refusal in the banner — never a merge or reset behind
// the user's back. HEAD does not move, so selection stays put.
func (a *App) doUpdateBranchFF(b git.Branch) {
	repo := a.repo
	a.runOp("Updating "+b.Name, remoteTimeout, func(ctx context.Context) (opResult, error) {
		msg, err := repo.UpdateBranchFF(ctx, b.Name)
		if err != nil {
			return opResult{}, err
		}
		if msg = strings.TrimSpace(msg); msg == "" {
			msg = "Updated " + b.Name + " to " + b.Upstream
		}
		return opResult{status: msg}, nil
	})
}

func updateFFTooltip(b git.Branch) string {
	switch {
	case b.Current:
		return "The current branch updates via Update Project…"
	case b.Upstream == "":
		return "No upstream configured for '" + b.Name + "'"
	case b.UpstreamGone:
		return "Upstream " + b.Upstream + " is gone"
	default:
		return "Fetch and fast-forward '" + b.Name + "' to " + b.Upstream
	}
}

// --- Delete Merged Branches dialog ---

func (st *branchGapsState) checkFor(row mergedRow) *ui.Signal[bool] {
	sig, ok := st.checks[row.Name]
	if !ok {
		sig = ui.NewSignal(!row.Protected)
		st.checks[row.Name] = sig
	}
	return sig
}

// mergedSelection reads the live checkbox state (subscribing the
// caller to every box) and returns the deletable names.
func (a *App) mergedSelection() []string {
	st := a.branchGaps()
	rows := st.mergedList.Get()
	checked := make(map[string]bool, len(rows))
	for _, row := range rows {
		checked[row.Name] = st.checkFor(row).Get()
	}
	return selectedMerged(rows, checked)
}

func (a *App) openDeleteMerged() {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	st := a.branchGaps()
	st.gen++
	gen := st.gen
	st.mergedNote.Set("")
	st.mergedList.Set(nil)
	st.checks = map[string]*ui.Signal[bool]{}
	st.mergedLoading.Set(true)
	st.mergedOpen.Set(true)
	repo, current, settings := a.repo, a.currentBranch(), a.settings
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()
		names, err := repo.MergedBranches(ctx)
		apply := func() {
			if gen != st.gen {
				return // superseded by a newer open
			}
			st.mergedLoading.Set(false)
			if err != nil {
				st.mergedNote.Set(err.Error())
				return
			}
			rows := mergedRows(names, current, settings.IsProtected)
			for _, row := range rows {
				st.checkFor(row) // default: checked unless protected
			}
			st.mergedList.Set(rows)
			if len(rows) == 0 {
				st.mergedNote.Set("No branches are fully merged into '" +
					current + "'.")
			}
		}
		if a.post != nil {
			a.post(apply)
		} else {
			apply()
		}
	}
	if a.post != nil {
		go run()
	} else {
		run()
	}
}

func (a *App) doDeleteMerged() {
	st := a.branchGaps()
	names := a.mergedSelection()
	st.confirmOpen.Set(false)
	st.mergedOpen.Set(false)
	if len(names) == 0 {
		return
	}
	repo := a.repo
	var deleted []string
	a.runOp(fmt.Sprintf("Deleting %d merged branch(es)", len(names)),
		writeTimeout, func(ctx context.Context) (opResult, error) {
			var err error
			deleted, err = repo.DeleteBranches(ctx, names)
			after := func(error) bool {
				a.dropFavourites(deleted)
				return false
			}
			if err != nil {
				if len(deleted) > 0 {
					return opResult{after: after}, fmt.Errorf(
						"deleted %d of %d merged branches (%s): %w",
						len(deleted), len(names),
						strings.Join(deleted, ", "), err)
				}
				return opResult{after: after}, err
			}
			n := len(deleted)
			if n == 0 {
				n = len(names)
			}
			return opResult{
				status:     fmt.Sprintf("Deleted %d merged branch(es)", n),
				selectHead: true, after: after,
			}, nil
		})
}

// mergedDeleteDialogs is called from branchDialogs (branches.go).
func (a *App) mergedDeleteDialogs() {
	st := a.branchGaps()
	ui.Dialog(st.mergedOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(a.lt("Delete Merged Branches")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			_ = a.branchList.Get() // resubscribe when branches reload
			return "Local branches fully merged into '" + a.currentBranch() +
				"'. Checked branches are deleted; protected branches " +
				"(Settings) are kept."
		}).Style(s.FontSize(12), muted)
		ui.Show(st.mergedLoading.Get, func() {
			ui.Text(a.lt("Loading merged branches…")).Style(s.FontSize(12), muted)
		})
		ui.Show(func() bool { return st.mergedNote.Get() != "" }, func() {
			ui.Text(st.mergedNote).Style(s.FontSize(12),
				s.TextColor(s.Palette.Accent))
		})
		ui.List(st.mergedList, func(row mergedRow) string { return row.Name },
			func(row mergedRow, _ ui.ListRow) {
				ui.Row().Style(s.Height(26), s.Padding(0, 8), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Checkbox(st.checkFor(row), row.Name).
						Label("Delete " + row.Name).
						Disabled(row.Protected)
					if row.Protected {
						ui.Text(a.lt("protected — kept")).Style(s.FontSize(11), muted)
					}
				})
			}).RowHeight(26).Label("Merged branches").
			Style(s.Height(208), s.Width(s.Fill))
		ui.Text(func() string {
			n := len(a.mergedSelection())
			protected := 0
			for _, row := range st.mergedList.Get() {
				if row.Protected {
					protected++
				}
			}
			text := fmt.Sprintf("%d branch(es) selected", n)
			if protected > 0 {
				text += fmt.Sprintf("; %d protected branch(es) kept", protected)
			}
			return text
		}).Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("merged-delete-cancel").
				OnClick(func() { st.mergedOpen.Set(false) })
			ui.PrimaryButton(func() string {
				return fmt.Sprintf("Delete %d Branch(es)…",
					len(a.mergedSelection()))
			}).Key("merged-delete-confirm").Label("Delete selected merged branches").
				Disabled(func() bool {
					return st.mergedLoading.Get() ||
						len(a.mergedSelection()) == 0
				}).OnClick(func() { st.confirmOpen.Set(true) })
		})
	})
	ui.AlertDialog(st.confirmOpen,
		func() string {
			return fmt.Sprintf("Delete %d merged branch(es)?",
				len(a.mergedSelection()))
		},
		func() string { return mergedConfirmText(a.mergedSelection()) },
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Delete", Destructive: true,
			OnClick: a.doDeleteMerged})
}
