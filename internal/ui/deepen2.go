package mainpage

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Deepen-shallow batch 2 UI: repository maintenance (commit-graph
// opt-in write, shallow/partial state, author index), project-tree
// file operations, folder sync plan, batch branch push/update,
// three-pane per-hunk stage/unstage, extract hunks, Local History
// labels + directory restore. Engine: git/deepen2_*.go. Nothing
// here modifies the repository silently: commit-graph writes only
// from the explicit button or the Settings opt-in, sync deletes
// only rows the user checked after seeing the list.

func (a *App) deepen2Dialogs() {
	a.repoMaintDialog()
	a.treeOpsDialog()
	a.folderSyncDialog()
	a.batchBranchDialog()
	a.extractHunksDialog()
}

// --- repository maintenance ---

func (a *App) openRepoMaint() {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	a.refreshRepoMaint()
	a.rmOpen.Set(true)
}

func (a *App) refreshRepoMaint() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	var lines []string
	if info, err := a.repo.CommitGraphInfo(ctx); err == nil {
		if info.Exists {
			lines = append(lines, fmt.Sprintf(
				"Commit-graph: present (%s, %s, updated %s). Log walks use it automatically.",
				fmtSize(info.Size), map[bool]string{true: "chained", false: "single file"}[info.Chained],
				info.ModTime.Local().Format("2006-01-02 15:04")))
		} else {
			lines = append(lines, "Commit-graph: not written. Writing it speeds up "+
				"Log loading on large repositories (50k commits: first page "+
				"~690ms → ~130ms in our probe) and adds a file under "+
				".git/objects/info — Headlane never writes it without your say-so.")
		}
	}
	if sh, err := a.repo.ShallowInfo(ctx); err == nil && sh.Shallow {
		lines = append(lines, fmt.Sprintf(
			"Shallow clone: HEAD history depth %d, %d boundary commit(s), remote %s.",
			sh.Depth, sh.Boundary, sh.Remote))
		a.rmShallow.Set(true)
	} else {
		lines = append(lines, "Not a shallow clone.")
		a.rmShallow.Set(false)
	}
	if pc, err := a.repo.PartialCloneInfo(ctx); err == nil && pc.Partial {
		lines = append(lines, fmt.Sprintf(
			"Partial clone: promisor remote %s, filter %s (display only — "+
				"missing objects are fetched by git on demand).",
			pc.PromisorRemote, pc.Filter))
	}
	if authors, err := a.repo.Authors(ctx); err == nil {
		lines = append(lines, fmt.Sprintf(
			"Author index: %d author(s) across all refs (cached in "+
				".git/headlane, refreshed when refs move). The Log User "+
				"filter lists all of them.", len(authors)))
		a.authorIndex = authors
	}
	a.rmNote.Set(strings.Join(lines, "\n"))
}

func (a *App) doWriteCommitGraph() {
	repo := a.repo
	a.runOp("Writing commit-graph", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.WriteCommitGraph(ctx); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Commit-graph written", after: func(error) bool {
			a.refreshRepoMaint()
			return false
		}}, nil
	})
}

func (a *App) doUnshallow() {
	repo := a.repo
	a.runOp("Fetching full history (unshallow)", remoteTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.Unshallow(ctx); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Clone is no longer shallow", after: func(error) bool {
			a.refreshRepoMaint()
			return false
		}}, nil
	})
}

func (a *App) doDeepen() {
	n, err := strconv.Atoi(strings.TrimSpace(a.rmDeepen.Peek()))
	if err != nil || n <= 0 {
		a.rmNote.Set("Deepen by: enter a positive number of commits.")
		return
	}
	repo := a.repo
	a.runOp(fmt.Sprintf("Deepening history by %d", n), remoteTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.Deepen(ctx, n); err != nil {
				return opResult{}, err
			}
			return opResult{status: fmt.Sprintf("Deepened by %d commit(s)", n),
				after: func(error) bool { a.refreshRepoMaint(); return false }}, nil
		})
}

func (a *App) repoMaintDialog() {
	ui.Dialog(a.rmOpen, func(panel ui.Element) {
		panel.Style(s.Width(640))
		ui.Text(a.lt("Repository Maintenance")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.rmNote).Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Write Commit-Graph")).Key("rm-write-graph").
				Label("Write git commit-graph file").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.doWriteCommitGraph)
			ui.Text(func() string {
				if a.settings.CommitGraphOptIn {
					return "Opt-in is on (Settings): Headlane may refresh it after fetches."
				}
				return "Opt-in is off (Settings): only this button writes it."
			}).Style(s.FontSize(11), muted)
		})
		ui.Show(a.rmShallow.Get, func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Button(a.L("Unshallow (fetch full history)")).Key("rm-unshallow").
					Label("Fetch full history").
					Disabled(func() bool { return a.busy.Get() }).
					OnClick(a.doUnshallow)
				ui.TextInput(a.rmDeepen).Placeholder("100").
					Label("Deepen by commits").Style(s.Width(80))
				ui.Button(a.L("Deepen")).Key("rm-deepen").Label("Deepen shallow history").
					Disabled(func() bool { return a.busy.Get() }).
					OnClick(a.doDeepen)
			})
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.PrimaryButton(a.L("Close")).Key("rm-close").
				Label("Close repository maintenance").
				OnClick(func() { a.rmOpen.Set(false) })
		})
	})
}

// maybeRefreshCommitGraph runs after a fetch when the user opted
// in (Settings). Without the opt-in it does nothing — the object
// store is never modified silently.
func (a *App) maybeRefreshCommitGraph() {
	if !a.settings.CommitGraphOptIn || a.repo == nil {
		return
	}
	repo := a.repo
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		_ = repo.WriteCommitGraph(ctx) // best-effort speed, never an error surface
	}()
}

// --- project-tree file operations ---

func (a *App) openTreeOps(path string, isDir bool) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	a.toPath, a.toIsDir = path, isDir
	a.toRename.Set(path)
	a.toNewName.Set("")
	a.toNote.Set("")
	a.toOpen.Set(true)
}

func (a *App) treeOpsTitle() string {
	if a.toPath == "" {
		return "Repository root"
	}
	if a.toIsDir {
		return "Folder: " + a.toPath
	}
	return "File: " + a.toPath
}

func (a *App) doTreeRename() {
	repo, old := a.repo, a.toPath
	dst := strings.TrimSpace(a.toRename.Peek())
	a.runOp("Renaming "+old, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.RenamePath(ctx, old, dst); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Renamed " + old + " → " + dst,
			after: func(error) bool { a.toOpen.Set(false); return false }}, nil
	})
}

func (a *App) doTreeDelete() {
	repo, path, isDir := a.repo, a.toPath, a.toIsDir
	a.runOp("Deleting "+path, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.DeletePath(ctx, path, isDir); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Deleted " + path + " (tracked deletions are staged)",
			after: func(error) bool { a.toOpen.Set(false); return false }}, nil
	})
}

func (a *App) doTreeNew(folder bool) {
	name := strings.TrimSpace(a.toNewName.Peek())
	if name == "" {
		a.toNote.Set("Enter a name first.")
		return
	}
	path := name
	if a.toIsDir && a.toPath != "" {
		path = a.toPath + "/" + name
	} else if !a.toIsDir && a.toPath != "" {
		if i := strings.LastIndex(a.toPath, "/"); i >= 0 {
			path = a.toPath[:i+1] + name
		}
	}
	repo := a.repo
	a.runOp("Creating "+path, writeTimeout, func(ctx context.Context) (opResult, error) {
		var err error
		if folder {
			err = repo.NewFolder(path)
		} else {
			err = repo.NewFile(path)
		}
		if err != nil {
			return opResult{}, err
		}
		return opResult{status: "Created " + path,
			after: func(error) bool { a.toOpen.Set(false); return false }}, nil
	})
}

func (a *App) doOpenExternalEditor() {
	if a.repo == nil {
		return
	}
	if strings.TrimSpace(a.settings.ExternalEditorCommand) == "" {
		a.toNote.Set("No external editor configured — set one in Settings " +
			"(e.g. code {file}).")
		return
	}
	if err := a.repo.OpenInExternalEditor(
		a.settings.ExternalEditorCommand, a.toPath); err != nil {
		a.toNote.Set(err.Error())
		return
	}
	a.toOpen.Set(false)
}

func (a *App) treeOpsDialog() {
	ui.Dialog(a.toOpen, func(panel ui.Element) {
		panel.Style(s.Width(560))
		ui.Text(func() string { return a.treeOpsTitle() }).
			Style(s.FontSize(14), s.FontWeight(s.Bold), oneLine)
		ui.Text("Tracked renames/deletes are staged (git mv / git rm); "+
			"untracked files move on disk. Nothing overwrites.").
			Style(s.FontSize(11), muted)
		ui.Show(func() bool { return a.toPath != "" }, func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.TextInput(a.toRename).Label("New path").Style(s.Grow(1))
				ui.Button(a.L("Rename / Move")).Key("to-rename").
					Label("Rename or move").Disabled(func() bool { return a.busy.Get() }).
					OnClick(a.doTreeRename)
			})
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(a.toNewName).Placeholder("new-file.txt").
				Label("New file or folder name").Style(s.Grow(1))
			ui.Button(a.L("New File")).Key("to-new-file").Label("Create new file").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() { a.doTreeNew(false) })
			ui.Button(a.L("New Folder")).Key("to-new-folder").Label("Create new folder").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() { a.doTreeNew(true) })
		})
		ui.Text(a.toNote).Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Show(func() bool { return a.toPath != "" && !a.toIsDir }, func() {
				ui.Button(a.L("Open in External Editor")).Key("to-editor").
					Label("Open in external editor").OnClick(a.doOpenExternalEditor)
			})
			ui.Show(func() bool { return a.toPath != "" }, func() {
				ui.Button(a.L("Delete…")).Key("to-delete").Label("Delete").
					Disabled(func() bool { return a.busy.Get() }).
					OnClick(func() { a.toDeleteOpen.Set(true) })
			})
			ui.Box().Style(s.Grow(1))
			ui.PrimaryButton(a.L("Close")).Key("to-close").Label("Close file operations").
				OnClick(func() { a.toOpen.Set(false) })
		})
	})
	ui.AlertDialog(a.toDeleteOpen,
		func() string { return "Delete " + a.toPath + "?" },
		func() string {
			if a.toIsDir {
				return "The folder and everything in it will be deleted. " +
					"Tracked deletions are staged (recoverable from the index " +
					"until committed); untracked files are removed from disk " +
					"and cannot be recovered."
			}
			return "Tracked files are removed with git rm (staged, " +
				"recoverable until committed); an untracked file is removed " +
				"from disk and cannot be recovered. A file with uncommitted " +
				"edits is refused by git, never discarded."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Delete", Destructive: true, OnClick: a.doTreeDelete})
}

// --- folder sync ---

func (a *App) openFolderSync() {
	left := strings.TrimSpace(a.fcLeft.Peek())
	right := strings.TrimSpace(a.fcRight.Peek())
	if left == "" || right == "" {
		a.fcNote.Set("Both folders are needed before sync.")
		return
	}
	plan, err := git.FolderSyncPlan(left, right)
	if err != nil {
		a.fcNote.Set("Sync plan failed: " + err.Error())
		return
	}
	a.fsPlan = plan
	a.fsChecks = map[int]*ui.Signal[bool]{}
	for i, act := range plan.Actions {
		// Copies pre-checked; deletes and conflicts never are.
		a.fsChecks[i] = ui.NewSignal(
			act.Kind == git.SyncCopyLeftToRight || act.Kind == git.SyncCopyRightToLeft)
	}
	a.fsNote.Set(fmt.Sprintf("%d action(s). Newer file wins; equal-time "+
		"differences are conflicts and are never applied. Tick a delete "+
		"row only if you mean it — deletes are listed again before applying.",
		len(plan.Actions)))
	a.fsOpen.Set(true)
}

func (a *App) fsCheck(i int) *ui.Signal[bool] {
	sig, ok := a.fsChecks[i]
	if !ok {
		sig = ui.NewSignal(false)
		a.fsChecks[i] = sig
	}
	return sig
}

func syncKindLabel(k git.SyncKind) string {
	switch k {
	case git.SyncCopyLeftToRight:
		return "copy →"
	case git.SyncCopyRightToLeft:
		return "copy ←"
	case git.SyncDeleteLeft:
		return "delete left"
	case git.SyncDeleteRight:
		return "delete right"
	default:
		return "conflict"
	}
}

func (a *App) fsSelected() []int {
	var out []int
	for i := range a.fsPlan.Actions {
		if sig := a.fsChecks[i]; sig != nil && sig.Peek() {
			out = append(out, i)
		}
	}
	return out
}

func (a *App) fsDeleteList() []string {
	var out []string
	for _, i := range a.fsSelected() {
		act := a.fsPlan.Actions[i]
		if act.Kind == git.SyncDeleteLeft || act.Kind == git.SyncDeleteRight {
			out = append(out, syncKindLabel(act.Kind)+": "+act.Rel)
		}
	}
	return out
}

func (a *App) askFolderSync() {
	if len(a.fsSelected()) == 0 {
		a.fsNote.Set("Nothing checked.")
		return
	}
	a.fsConfirmOpen.Set(true)
}

func (a *App) doFolderSync() {
	plan, sel := a.fsPlan, a.fsSelected()
	n, err := git.ApplyFolderSync(plan, sel)
	if err != nil {
		a.fsNote.Set(fmt.Sprintf("Applied %d, then: %v", n, err))
		return
	}
	a.fsOpen.Set(false)
	a.runFolderCompare()
	a.fcNote.Set(fmt.Sprintf("Sync applied %d action(s). ", n) + a.fcNote.Peek())
}

func (a *App) folderSyncDialog() {
	ui.Dialog(a.fsOpen, func(panel ui.Element) {
		panel.Style(s.Width(760), s.Height(600))
		ui.Text(a.lt("Synchronize Folders")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.fsNote).Style(s.FontSize(11), muted)
		rows := ui.NewMemoFunc(func() []int {
			out := make([]int, len(a.fsPlan.Actions))
			for i := range out {
				out[i] = i
			}
			return out
		}, nil)
		ui.List(rows, func(i int) string { return strconv.Itoa(i) },
			func(i int, _ ui.ListRow) {
				act := a.fsPlan.Actions[i]
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Checkbox(a.fsCheck(i), act.Rel).
						Label("Sync " + act.Rel).
						Disabled(act.Kind == git.SyncConflict)
					ui.Box().Style(s.Grow(1))
					ui.Text(syncKindLabel(act.Kind)).
						Style(s.FontSize(11), muted, oneLine)
					ui.Text(act.Reason).Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(24).Label("Sync actions").
			Style(s.Height(360), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("fs-cancel").Label("Cancel sync").
				OnClick(func() { a.fsOpen.Set(false) })
			ui.PrimaryButton("Apply Checked…").Key("fs-apply").
				Label("Apply checked sync actions").OnClick(a.askFolderSync)
		})
	})
	ui.AlertDialog(a.fsConfirmOpen,
		func() string {
			return fmt.Sprintf("Apply %d sync action(s)?", len(a.fsSelected()))
		},
		func() string {
			body := "Copies overwrite the older side."
			if dels := a.fsDeleteList(); len(dels) > 0 {
				body += "\n\nThese will be DELETED:\n" + strings.Join(dels, "\n")
			} else {
				body += " Nothing is deleted."
			}
			return body
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Apply", Destructive: true, OnClick: a.doFolderSync})
}

// --- batch branches ---

func (a *App) openBatchBranches() {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	a.bbChecks = map[string]*ui.Signal[bool]{}
	for _, b := range a.branchList.Peek().Local {
		a.bbChecks[b.Name] = ui.NewSignal(false)
	}
	if a.bbRemote.Peek() == "" {
		a.bbRemote.Set("origin")
	}
	a.bbNote.Set("Push uses explicit refspecs, never force, and does not " +
		"set upstreams. Update is fast-forward only; diverged branches " +
		"are reported, not merged.")
	a.bbOpen.Set(true)
}

func (a *App) bbCheck(name string) *ui.Signal[bool] {
	sig, ok := a.bbChecks[name]
	if !ok {
		sig = ui.NewSignal(false)
		a.bbChecks[name] = sig
	}
	return sig
}

func (a *App) bbSelected() []string {
	var out []string
	for _, b := range a.branchList.Peek().Local {
		if sig := a.bbChecks[b.Name]; sig != nil && sig.Peek() {
			out = append(out, b.Name)
		}
	}
	return out
}

func (a *App) doBatchBranches(push bool) {
	names := a.bbSelected()
	if len(names) == 0 {
		a.bbNote.Set("Check at least one branch.")
		return
	}
	repo, remote := a.repo, strings.TrimSpace(a.bbRemote.Peek())
	verb := "Updating"
	if push {
		verb = "Pushing"
	}
	a.runOp(fmt.Sprintf("%s %d branch(es)", verb, len(names)), remoteTimeout,
		func(ctx context.Context) (opResult, error) {
			var done []string
			var err error
			if push {
				done, err = repo.PushBranches(ctx, remote, names)
			} else {
				done, err = repo.UpdateBranchesFF(ctx, names)
			}
			status := fmt.Sprintf("%s %d of %d branch(es): %s",
				verb, len(done), len(names), strings.Join(done, ", "))
			if err != nil {
				return opResult{status: status, after: func(error) bool {
					a.bbNote.Set(status + "\n" + err.Error())
					return true // shown in dialog, not banner
				}}, err
			}
			return opResult{status: status, after: func(error) bool {
				a.bbOpen.Set(false)
				return false
			}}, nil
		})
}

func (a *App) batchBranchDialog() {
	ui.Dialog(a.bbOpen, func(panel ui.Element) {
		panel.Style(s.Width(560), s.Height(560))
		ui.Text(a.lt("Batch Branch Operations")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.bbNote).Style(s.FontSize(11), muted)
		rows := ui.NewMemoFunc(func() []git.Branch {
			return a.branchList.Get().Local
		}, nil)
		ui.List(rows, func(b git.Branch) string { return b.Name },
			func(b git.Branch, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Checkbox(a.bbCheck(b.Name), b.Name).
						Label("Select branch " + b.Name)
					if b.Current {
						ui.Text(a.lt("(current)")).Style(s.FontSize(11), muted, oneLine)
					}
					ui.Box().Style(s.Grow(1))
					if b.Upstream != "" {
						ui.Text(fmt.Sprintf("%s ↑%d ↓%d", b.Upstream, b.Ahead, b.Behind)).
							Style(s.FontSize(11), muted, oneLine)
					}
				})
			}).RowHeight(24).Label("Local branches").
			Style(s.Height(300), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Remote")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.bbRemote).Label("Push remote").Style(s.Width(140))
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Update (ff-only)")).Key("bb-update").
				Label("Update checked branches fast-forward only").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() { a.doBatchBranches(false) })
			ui.PrimaryButton("Push Checked").Key("bb-push").
				Label("Push checked branches").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() { a.doBatchBranches(true) })
			ui.Button(a.L("Close")).Key("bb-close").Label("Close batch branches").
				OnClick(func() { a.bbOpen.Set(false) })
		})
	})
}

// --- extract hunks from HEAD ---

func (a *App) openExtractHunks(c git.Commit, path string) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	hunks, err := a.repo.CommitHunks(ctx, c.Hash, path)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.ehTarget, a.ehPath = c, path
	a.ehHunks.Set(hunks)
	a.ehChecks = map[int]*ui.Signal[bool]{}
	for i := range hunks {
		a.ehChecks[i] = ui.NewSignal(false)
	}
	a.ehOpen.Set(true)
}

func (a *App) ehCheck(i int) *ui.Signal[bool] {
	sig, ok := a.ehChecks[i]
	if !ok {
		sig = ui.NewSignal(false)
		a.ehChecks[i] = sig
	}
	return sig
}

func (a *App) doExtractHunks() {
	var idx []int
	for i := range a.ehHunks.Peek() {
		if sig := a.ehChecks[i]; sig != nil && sig.Peek() {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return
	}
	repo, path := a.repo, a.ehPath
	a.ehOpen.Set(false)
	a.runOp("Extracting hunks from "+path, writeTimeout,
		func(ctx context.Context) (opResult, error) {
			hash, err := repo.ExtractHunksFromHead(ctx, path, idx)
			if err != nil {
				return opResult{}, err
			}
			return opResult{status: fmt.Sprintf(
				"Extracted %d hunk(s) of %s — unstaged; remaining commit %s",
				len(idx), path, shortHash(hash)), selectHead: true}, nil
		})
}

func (a *App) extractHunksDialog() {
	ui.Dialog(a.ehOpen, func(panel ui.Element) {
		panel.Style(s.Width(640), s.Height(520))
		ui.Text(func() string {
			_ = a.presRev.Get()
			return fmt.Sprintf(a.L("Extract Hunks — %s (%s)"),
				a.ehPath, a.ehTarget.Short)
		}).Style(s.FontSize(14), s.FontWeight(s.Bold), oneLine)
		ui.Text(a.lt("Checked hunks leave the HEAD commit and return unstaged; "+
			"the rest is recommitted with the same message and author. "+
			"The working tree must be clean.")).
			Style(s.FontSize(11), muted)
		rows := ui.NewMemoFunc(func() []int {
			out := make([]int, len(a.ehHunks.Get()))
			for i := range out {
				out[i] = i
			}
			return out
		}, nil)
		ui.List(rows, func(i int) string { return strconv.Itoa(i) },
			func(i int, _ ui.ListRow) {
				h := a.ehHunks.Peek()[i]
				ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(8),
					s.Align(s.Center)).Children(func() {
					ui.Checkbox(a.ehCheck(i),
						fmt.Sprintf(a.L("Hunk %d"), i+1)).
						Label(fmt.Sprintf("Extract hunk %d", i+1))
					ui.Text(h.Header).Style(s.FontSize(11), muted, oneLine)
				})
			}).RowHeight(24).Label("Hunks in this file").
			Style(s.Height(300), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("eh-cancel").Label("Cancel extract hunks").
				OnClick(func() { a.ehOpen.Set(false) })
			ui.PrimaryButton(a.lt("Extract Checked Hunks")).Key("eh-confirm").
				Label("Extract checked hunks").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.doExtractHunks)
		})
	})
}

// --- three-pane per-hunk stage/unstage ---

// tpHunkRows lists the unstaged (Index → Working Tree) hunks of
// the compared file for the per-hunk buttons under the panes.
// Whole-file-only shapes (new/deleted/rename/binary/conflicted…)
// list none: the Stage All button is their route, and the
// WorkingDiff WholeOnly reason is why.
func (a *App) tpHunkRows() []int {
	c, ok := a.tpChange()
	if !ok || a.repo == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	wd, err := a.repo.WorkingDiff(ctx, c, git.WorkingUnstaged)
	if err != nil || wd.WholeOnly != "" {
		return nil
	}
	a.tpDiff = wd
	out := make([]int, len(wd.Hunks))
	for i := range out {
		out[i] = i
	}
	return out
}

// tpStagedHunkRows is the staged-side twin: the HEAD → Index
// hunks behind the "Unstage hunk" buttons, kept in d6State so
// the two sides' diffs (and their per-hunk fingerprints) never
// overwrite each other.
func (a *App) tpStagedHunkRows() []int {
	c, ok := a.tpChange()
	if !ok || a.repo == nil || !hasStaged(c) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	wd, err := a.repo.WorkingDiff(ctx, c, git.WorkingStaged)
	if err != nil || wd.WholeOnly != "" {
		return nil
	}
	a.d6s().tpStagedDiff = wd
	out := make([]int, len(wd.Hunks))
	for i := range out {
		out[i] = i
	}
	return out
}

// tpStageHunk stages one unstaged hunk. The fingerprint is the
// hunk's own (as in the Changes diff), not the whole patch's:
// the engine re-reads the diff and refuses with ErrDiffChanged
// when that exact hunk is no longer there. After the reload the
// panes re-read from git's truth, so the Index pane shows the
// hunk landed and the button rows recount.
func (a *App) tpStageHunk(i int) {
	c, ok := a.changeFor(a.tpPath)
	if !ok || a.repo == nil || a.busy.Peek() ||
		i < 0 || i >= len(a.tpDiff.Hunks) {
		return
	}
	repo, path, fp := a.repo, a.tpPath, a.tpDiff.Hunks[i].Fingerprint
	a.runOp(fmt.Sprintf("Staging hunk %d of %s", i+1, path), writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.StageHunk(ctx, c, i, fp); err != nil {
				return opResult{}, err
			}
			return opResult{status: fmt.Sprintf("Staged hunk %d of %s", i+1, path),
				statusOnly: true, after: func(error) bool {
					if a.tpOpen.Peek() {
						a.loadThreePane(path)
					}
					return false
				}}, nil
		})
}

// tpUnstageHunk removes one staged hunk from the index (the
// working tree is untouched), fingerprint-guarded exactly like
// tpStageHunk, then reloads the panes.
func (a *App) tpUnstageHunk(i int) {
	c, ok := a.changeFor(a.tpPath)
	diff := a.d6s().tpStagedDiff
	if !ok || a.repo == nil || a.busy.Peek() ||
		i < 0 || i >= len(diff.Hunks) {
		return
	}
	repo, path, fp := a.repo, a.tpPath, diff.Hunks[i].Fingerprint
	a.runOp(fmt.Sprintf("Unstaging hunk %d of %s", i+1, path), writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.UnstageHunk(ctx, c, i, fp); err != nil {
				return opResult{}, err
			}
			return opResult{status: fmt.Sprintf("Unstaged hunk %d of %s", i+1, path),
				statusOnly: true, after: func(error) bool {
					if a.tpOpen.Peek() {
						a.loadThreePane(path)
					}
					return false
				}}, nil
		})
}

// --- Local History label + directory restore ---

func (a *App) doLabelLocalHistory() {
	e, ok := a.selectedLocalHistory()
	if !ok || a.repo == nil {
		return
	}
	label := strings.TrimSpace(a.lhLabelText.Peek())
	repo := a.repo
	a.runOp("Labelling snapshot", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.SetLocalHistoryLabel(ctx, e.ID, label); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Snapshot label updated", statusOnly: true,
			after: func(error) bool { a.refreshLocalHistory(); return false }}, nil
	})
}

func (a *App) doRestoreLocalHistoryDir() {
	e, ok := a.selectedLocalHistory()
	if !ok || a.repo == nil {
		return
	}
	dir := ""
	if i := strings.LastIndex(e.Path, "/"); i >= 0 {
		dir = e.Path[:i]
	}
	repo, at := a.repo, e.Time
	a.runOp("Restoring directory from Local History", writeTimeout,
		func(ctx context.Context) (opResult, error) {
			restored, err := repo.RestoreLocalHistoryDir(ctx, dir, at)
			if err != nil {
				return opResult{}, err
			}
			return opResult{status: fmt.Sprintf(
				"Restored %d file(s) under %s to %s (current contents snapshotted first)",
				len(restored), map[string]string{"": "repository root"}[dir]+dir,
				at.Local().Format("2006-01-02 15:04")), statusOnly: true,
				after: func(error) bool { a.refreshLocalHistory(); return false }}, nil
		})
}

// --- external diff presets (Settings) ---

func diffPresetOptions() []string {
	out := []string{"Custom"}
	for _, t := range git.DiffToolPresets() {
		name := t.Name
		if t.Detected {
			name += " (detected)"
		}
		out = append(out, name)
	}
	return out
}

func (a *App) applyDiffPreset() {
	sel := a.settingsDiffPreset.Peek()
	for _, t := range git.DiffToolPresets() {
		if sel == t.Name || sel == t.Name+" (detected)" {
			a.settingsExtDiff.Set(t.Command)
			return
		}
	}
}
