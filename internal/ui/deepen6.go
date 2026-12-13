package mainpage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Deepen-shallow batch 6 UI: shelve export/import (buttons in the
// Unshelve dialog, changelist.go), the Log search-index build
// offer for large repositories, and the staged-side hunk state
// the three-pane per-hunk unstage buttons use (deepen2.go /
// lastgaps.go). Engine: git/deepen6.go.
//
// Engine API (git/deepen6.go): ExportShelfFile /
// ImportShelfFile move a shelf as one zip archive
// (git.ShelfArchiveFileName suggests the save-dialog name);
// IndexBuildOffer is the read-only probe behind the banner.
// The archive format and its import validation are the
// engine's; errors land in the banner verbatim.
//
// Dialog/banner state lives in d6State keyed by *App in a
// package-level sync.Map, like branchGapsState: mainpage.go owns
// the App struct and this file must not grow it from the side.
// deepen6Dialogs is registered from lastGapsDialogs (the column
// the other dialog groups register in), so the index-offer
// banner renders as a row under the top bar.

type d6State struct {
	// tpStagedDiff is the HEAD → Index diff behind the
	// three-pane "Unstage hunk" buttons; a.tpDiff stays the
	// Index → Working Tree side behind "Stage hunk".
	tpStagedDiff git.WorkingDiff

	// Shelf export overwrite confirmation. The native save
	// dialog normally confirms overwrites itself, but the
	// injected/headless picker does not, and the chosen path
	// can have appeared since the dialog closed — so an
	// existing destination always asks here before writing.
	exportConfirmOpen *ui.Signal[bool]
	exportPath        string
	exportShelfID     string
	exportShelfName   string

	// Log search-index offer banner.
	offerVisible *ui.Signal[bool]
	offerRoot    string // repository the visible offer is for
	offerTotal   int    // its commit count, for the banner text
	// offerChecked is "root\x00total" of the last eligibility
	// check, so the reactive banner condition checks each
	// repository state once instead of on every frame.
	offerChecked string
	// offerSessionDismissed is "Not now" per repository root,
	// this session only; "Don't ask again" persists beside
	// settings.json (see indexOfferDismissedPath).
	offerSessionDismissed map[string]bool
}

var d6States sync.Map // *App -> *d6State

func (a *App) d6s() *d6State {
	st, _ := d6States.LoadOrStore(a, &d6State{
		exportConfirmOpen:     ui.NewSignal(false),
		offerVisible:          ui.NewSignal(false),
		offerSessionDismissed: map[string]bool{},
	})
	return st.(*d6State)
}

// deepen6Dialogs registers the batch-6 surfaces: the index-offer
// banner row and the shelf-export overwrite confirmation.
func (a *App) deepen6Dialogs() {
	d := a.d6s()
	// The condition reads opened/logTotal/rootPath, so opening
	// (or switching) a repository re-runs the eligibility
	// check; checkIndexOffer itself is guarded to once per
	// repository state and does no I/O below the threshold.
	ui.Show(func() bool {
		a.checkIndexOffer()
		return d.offerVisible.Get()
	}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), barWrap,
			s.Align(s.Center), s.Background(s.Palette.Surface),
			s.BorderColor(s.Palette.Border),
			s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(func() string {
				_ = a.presRev.Get()
				return fmt.Sprintf(a.L("This repository has %d commits. "+
					"Build the Log search index to make text search faster? "+
					"It writes .git/headlane/searchindex.json and only "+
					"runs when you say so."), d.offerTotal)
			}).Style(s.FontSize(12), s.Grow(1), shrinky)
			ui.PrimaryButton(a.lt("Build search index")).Style(shrinky).
				Key("index-offer-build").Label("Build the Log search index").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.buildIndexFromOffer)
			ui.Button(a.lt("Not now")).Key("index-offer-later").
				Label("Dismiss the search index offer for now").
				OnClick(a.dismissIndexOfferSession)
			ui.Button(a.lt("Don't ask again for this repository")).
				Key("index-offer-never").
				Label("Never offer the search index for this repository").
				OnClick(a.dismissIndexOfferForever)
		})
	})
	ui.AlertDialog(d.exportConfirmOpen,
		func() string {
			return fmt.Sprintf(a.L("Overwrite %s?"),
				filepath.Base(d.exportPath))
		},
		func() string {
			return fmt.Sprintf(a.L("%s already exists. Exporting shelf "+
				"'%s' will replace it."), d.exportPath, d.exportShelfName)
		},
		ui.AlertButton{Label: a.L("Cancel")},
		ui.AlertButton{Label: a.L("Overwrite"), Destructive: true,
			OnClick: func() {
				a.doExportShelf(d.exportPath, d.exportShelfID,
					d.exportShelfName)
			}})
}

// --- shelve export / import ---

// exportSelectedShelf is the Unshelve dialog's Export… button:
// pick a destination with the native save dialog (the patch
// export pattern), confirm when it already exists, then write.
// The shared saveFile picker filters to patch/diff extensions;
// "All files" is not offered there, so on some systems the
// dialog may append or insist on a patch-like suffix after the
// ".headlane-shelf.zip" name — the content is the engine's zip
// archive either way, and Import… reads it back regardless of
// name (its picker offers All files).
func (a *App) exportSelectedShelf() {
	sh := a.selectedShelf()
	if a.busy.Peek() || a.repo == nil || sh.ID == "" {
		return
	}
	name := git.ShelfArchiveFileName(sh)
	save := func() {
		path, err := a.saveFile(a.L("Export Shelf"), name)
		done := func() {
			switch {
			case err != nil:
				a.errMsg.Set("Save dialog: " + err.Error())
			case path == "":
				// Cancelled; nothing written, nothing claimed.
			default:
				a.confirmExportShelf(path, sh.ID, sh.Name)
			}
		}
		if a.post != nil {
			a.post(done)
		} else {
			done()
		}
	}
	if a.post != nil {
		go save()
	} else {
		save()
	}
}

// confirmExportShelf writes straight away to a fresh path and
// asks first when the destination already exists.
func (a *App) confirmExportShelf(path, id, name string) {
	if _, err := os.Stat(path); err == nil {
		d := a.d6s()
		d.exportPath, d.exportShelfID, d.exportShelfName = path, id, name
		d.exportConfirmOpen.Set(true)
		return
	}
	a.doExportShelf(path, id, name)
}

// doExportShelf writes the archive through the engine's atomic
// form (temp file beside the destination + rename), so a failed
// export leaves any earlier export intact.
func (a *App) doExportShelf(path, id, name string) {
	if a.busy.Peek() || a.repo == nil || path == "" || id == "" {
		return
	}
	repo := a.repo
	a.runOp("Exporting shelf", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.ExportShelfFile(ctx, id, path); err != nil {
				return opResult{}, err
			}
			return opResult{statusOnly: true, status: fmt.Sprintf(
				"Exported shelf '%s' to %s", name, path)}, nil
		})
}

// importShelf is the Unshelve dialog's Import… button: pick a
// shelf file, hand it to the engine, then refresh the list with
// the imported shelf selected. Validation (format, paths, size)
// is the engine's; its error lands in the banner verbatim and
// no shelf is claimed.
func (a *App) importShelf() {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.pickPatchFile(a.L("Import Shelf"), func(path string) {
		a.doImportShelf(path)
	})
}

func (a *App) doImportShelf(path string) {
	if a.busy.Peek() || a.repo == nil || path == "" {
		return
	}
	repo := a.repo
	var imported git.Shelf
	a.runOp("Importing shelf", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			shelf, err := repo.ImportShelfFile(ctx, path)
			if err != nil {
				return opResult{}, err
			}
			imported = shelf
			return opResult{statusOnly: true,
				status: "Imported shelf: " + shelf.Name,
				after: func(err error) bool {
					if err == nil && a.unshelveOpen.Peek() {
						a.refreshShelfList()
						if imported.ID != "" {
							a.shelfSelected.Set(imported.ID)
							a.loadShelfPreview()
						}
					}
					return false
				}}, nil
		})
}

// --- Log search-index build offer ---

// indexOfferThreshold is the engine probe's large-history
// threshold; the banner's cheap pre-gate uses the loaded Log
// total against it so small repositories never pay for the
// probe at all.
const indexOfferThreshold = git.LargeRepoCommitThreshold

// shouldOfferIndex is the pure eligibility rule, mirroring
// git.IndexBuildOffer.OfferSearchIndex plus dismissal: large
// history, no fresh index (missing, corrupt or stale — a stale
// one is offered a refresh), within the engine's build cap,
// not dismissed.
func shouldOfferIndex(total int, freshIndex, dismissed bool) bool {
	return total >= indexOfferThreshold &&
		total <= git.MaxSearchIndexCommits &&
		!freshIndex && !dismissed
}

// indexOfferDismissedPath is where "Don't ask again" persists:
// a small JSON map beside settings.json, keyed by repository
// root. It is deliberately not a key inside settings.json —
// Settings.SaveTo drops unknown keys (the deepen4/5 blocks
// survive only because saveSettings rewrites them), and this
// file has no such rewrite hook. "" when no settings path
// resolves; dismissal then lasts the session only.
func indexOfferDismissedPath() string {
	path := settingsFile()
	if path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(path), "index-offer-dismissed.json")
}

func loadIndexOfferDismissed(path string) map[string]bool {
	out := map[string]bool{}
	if path == "" {
		return out
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	// Corrupt means "ask again", never a crash: the worst case
	// is one banner the user dismisses once more.
	_ = json.Unmarshal(data, &out)
	if out == nil {
		out = map[string]bool{}
	}
	return out
}

func saveIndexOfferDismissed(path string, dismissed map[string]bool) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(dismissed, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".index-offer-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// checkIndexOffer runs once per repository state (root + commit
// total) from the banner's reactive condition. Below the
// threshold it does no I/O at all, so small repositories never
// pay for the offer. The probe runs off the UI
// thread when there is one (headless it runs inline, like the
// file pickers); a repository switch mid-check discards the
// result instead of offering for the wrong repository.
func (a *App) checkIndexOffer() {
	d := a.d6s()
	if !a.opened.Get() || a.repo == nil {
		if d.offerVisible.Peek() {
			d.offerVisible.Set(false)
		}
		return
	}
	root := a.rootPath.Get()
	total := a.logTotal.Get()
	if root == "" {
		root = a.repo.Root
	}
	key := fmt.Sprintf("%s\x00%d", root, total)
	if d.offerChecked == key {
		return
	}
	d.offerChecked = key
	if d.offerRoot != root && d.offerVisible.Peek() {
		d.offerVisible.Set(false)
	}
	if total < indexOfferThreshold || total > git.MaxSearchIndexCommits ||
		d.offerSessionDismissed[root] {
		return
	}
	if loadIndexOfferDismissed(indexOfferDismissedPath())[root] {
		return
	}
	repo := a.repo
	check := func() {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()
		probe, err := repo.IndexBuildOffer(ctx)
		if err != nil || !probe.OfferSearchIndex {
			// A failed probe is not evidence there is no
			// index; stay quiet rather than nag. A
			// commit-graph-only offer is the Repository
			// Maintenance dialog's business, not this banner's.
			return
		}
		show := func() {
			// Still the same repository, still undismissed?
			if a.repo == nil || a.repo.Root != root ||
				d.offerSessionDismissed[root] {
				return
			}
			d.offerRoot, d.offerTotal = root, probe.Commits
			d.offerVisible.Set(true)
		}
		if a.post != nil {
			a.post(show)
		} else {
			show()
		}
	}
	if a.post != nil {
		go check()
	} else {
		check()
	}
}

// buildIndexFromOffer is the banner's explicit opt-in: record
// the opt-in the Settings checkbox carries, then run the same
// build the Settings button runs. Nothing builds without this
// click (or that button).
func (a *App) buildIndexFromOffer() {
	d := a.d6s()
	d.offerVisible.Set(false)
	if a.repo == nil || a.busy.Peek() {
		return
	}
	d4 := a.d4s()
	if !d4.settings.LogIndexOptIn {
		d4.settings.LogIndexOptIn = true
		d4.indexOptIn.Set(true)
		a.saveSettings()
	}
	a.doBuildSearchIndex()
}

// dismissIndexOfferSession is "Not now": hidden for this
// repository until the app restarts.
func (a *App) dismissIndexOfferSession() {
	d := a.d6s()
	if d.offerRoot != "" {
		d.offerSessionDismissed[d.offerRoot] = true
	}
	d.offerVisible.Set(false)
}

// dismissIndexOfferForever is "Don't ask again for this
// repository": persisted beside settings.json, per root. A
// persistence failure still dismisses for the session and says
// so in the banner instead of pretending it remembered.
func (a *App) dismissIndexOfferForever() {
	d := a.d6s()
	root := d.offerRoot
	d.offerVisible.Set(false)
	if root == "" {
		return
	}
	d.offerSessionDismissed[root] = true
	path := indexOfferDismissedPath()
	dismissed := loadIndexOfferDismissed(path)
	dismissed[root] = true
	if err := saveIndexOfferDismissed(path, dismissed); err != nil {
		a.errMsg.Set("Remembering index-offer dismissal: " + err.Error())
	}
}

// --- changelist drag (MyGo List.DragRows + Element.OnDrop,
// beta.11; audit batch 6 API evidence) ---

// clDragPaths maps dragged row indexes to change paths; header
// rows are not draggable.
func (a *App) clDragPaths(rows []int) []string {
	all := a.clRows.Peek()
	var paths []string
	for _, i := range rows {
		if i >= 0 && i < len(all) && !all[i].header {
			paths = append(paths, all[i].change.Path)
		}
	}
	return paths
}

func (a *App) clDragRows(rows []int) any {
	paths := a.clDragPaths(rows)
	if len(paths) == 0 || a.busy.Peek() {
		return nil
	}
	return paths
}

// dropOnChangelist is a changelist header drop target: dragged
// change paths join that list (same Assign path as the menu).
func (a *App) dropOnChangelist(paths []string, id string) {
	if len(paths) == 0 || a.busy.Peek() {
		return
	}
	var targets []git.Change
	for _, p := range paths {
		if c, ok := a.changeFor(p); ok {
			targets = append(targets, c)
		}
	}
	if len(targets) > 0 {
		a.moveToChangelist(targets, id)
	}
}
