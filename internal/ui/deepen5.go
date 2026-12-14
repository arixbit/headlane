package mainpage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Deepen-shallow batch 5 UI: long-tail settings (confirmations,
// fetch/push defaults, commit cleanup, presentation depth),
// rebase graph preview, shelve per-file diff, changelist move
// shortcuts, three-pane in-pane editing, per-repo layout,
// search-index auto-refresh. Engine: git/deepen5_*.go, settings:
// config/deepen5.go (stored under the "deepen5" key; saveSettings
// writes deepen4 then deepen5 after Settings).

type d5State struct {
	settings config.Deepen5Settings
	loaded   bool

	// settings dialog signals (selects carry display labels)
	confirmForce  *ui.Signal[bool]
	confirmDelete *ui.Signal[bool]
	confirmRoll   *ui.Signal[bool]
	confirmStash  *ui.Signal[bool]
	fetchPrune    *ui.Signal[bool]
	fetchTags     *ui.Signal[string]
	pushTags      *ui.Signal[string]
	pushUpstream  *ui.Signal[bool]
	cleanup       *ui.Signal[string]
	tabWidth      *ui.Signal[string]
	fontSize      *ui.Signal[string]
	laneWidth     *ui.Signal[string]
	graphTheme    *ui.Signal[string]
	refStyle      *ui.Signal[string]
	showGraph     *ui.Signal[bool]
	showAuthor    *ui.Signal[bool]
	showDate      *ui.Signal[bool]
	density       *ui.Signal[string]
	indexAuto     *ui.Signal[bool]

	// shelve per-file diff dialog
	shelfDiffOpen  *ui.Signal[bool]
	shelfDiffTitle *ui.Signal[string]
	shelfDiffText  *ui.Signal[string]

	// three-pane editing fingerprints (stale-save guards)
	tpStagedFP  string
	tpWorkingFP string
	tpBinary    bool

	lastRepoRoot string // for per-repo layout save/restore
	indexBusy    bool
}

func (a *App) d5s() *d5State {
	if a.d5 == nil {
		d := config.DefaultDeepen5()
		a.d5 = &d5State{
			settings:       d,
			confirmForce:   ui.NewSignal(true),
			confirmDelete:  ui.NewSignal(true),
			confirmRoll:    ui.NewSignal(true),
			confirmStash:   ui.NewSignal(true),
			fetchPrune:     ui.NewSignal(false),
			fetchTags:      ui.NewSignal("None"),
			pushTags:       ui.NewSignal("None"),
			pushUpstream:   ui.NewSignal(false),
			cleanup:        ui.NewSignal("Default"),
			tabWidth:       ui.NewSignal("4"),
			fontSize:       ui.NewSignal("12"),
			laneWidth:      ui.NewSignal("14"),
			graphTheme:     ui.NewSignal("Default"),
			refStyle:       ui.NewSignal("Pill"),
			showGraph:      ui.NewSignal(true),
			showAuthor:     ui.NewSignal(true),
			showDate:       ui.NewSignal(true),
			density:        ui.NewSignal("Comfortable"),
			indexAuto:      ui.NewSignal(false),
			shelfDiffOpen:  ui.NewSignal(false),
			shelfDiffTitle: ui.NewSignal(""),
			shelfDiffText:  ui.NewSignal(""),
		}
	}
	return a.d5
}

func (a *App) loadDeepen5() {
	d := a.d5s()
	if path := settingsFile(); path != "" {
		if loaded, err := config.LoadDeepen5From(path); err == nil {
			d.settings = loaded
		}
	}
	d.loaded = true
	a.writeDeepen5Signals()
	a.applyEditorTabWidth()
}

func (a *App) saveDeepen5() {
	d := a.d5s()
	if path := settingsFile(); path != "" {
		_ = config.SaveDeepen5To(path, d.settings)
	}
}

var (
	d5FetchTagsOptions = []string{"None", "All"}
	d5PushTagsOptions  = []string{"None", "All", "Current"}
	d5CleanupOptions   = []string{"Default", "Strip", "Whitespace", "Verbatim"}
	d5GraphOptions     = []string{"Default", "Colorblind", "Muted", "Vivid"}
	d5RefOptions       = []string{"Pill", "Plain", "Bracket"}
	d5DensityOptions   = []string{"Comfortable", "Compact"}
)

func d5Label(value string, options []string) string {
	for _, o := range options {
		if strings.EqualFold(o, value) {
			return o
		}
	}
	return options[0]
}

func d5Value(label string) string { return strings.ToLower(strings.TrimSpace(label)) }

func (a *App) writeDeepen5Signals() {
	d := a.d5s()
	st := d.settings
	d.confirmForce.Set(st.ConfirmForcePush)
	d.confirmDelete.Set(st.ConfirmDeleteBranch)
	d.confirmRoll.Set(st.ConfirmRollback)
	d.confirmStash.Set(st.ConfirmDropStash)
	d.fetchPrune.Set(st.FetchPruneDefault)
	d.fetchTags.Set(d5Label(st.FetchTagsDefault, d5FetchTagsOptions))
	d.pushTags.Set(d5Label(st.PushTagsDefault, d5PushTagsOptions))
	d.pushUpstream.Set(st.PushSetUpstreamDefault)
	d.cleanup.Set(d5Label(st.CommitCleanup, d5CleanupOptions))
	d.tabWidth.Set(strconv.Itoa(st.DiffTabWidth))
	d.fontSize.Set(strconv.Itoa(st.UIFontSize))
	d.laneWidth.Set(strconv.Itoa(st.GraphLaneWidth))
	d.graphTheme.Set(d5Label(st.GraphColorTheme, d5GraphOptions))
	d.refStyle.Set(d5Label(st.RefLabelStyle, d5RefOptions))
	d.showGraph.Set(st.LogShowGraph)
	d.showAuthor.Set(st.LogShowAuthor)
	d.showDate.Set(st.LogShowDate)
	d.density.Set(d5Label(st.RowDensity, d5DensityOptions))
	d.indexAuto.Set(st.SearchIndexAutoRefresh)
}

func (a *App) collectDeepen5() {
	d := a.d5s()
	st := &d.settings
	st.ConfirmForcePush = d.confirmForce.Peek()
	st.ConfirmDeleteBranch = d.confirmDelete.Peek()
	st.ConfirmRollback = d.confirmRoll.Peek()
	st.ConfirmDropStash = d.confirmStash.Peek()
	st.FetchPruneDefault = d.fetchPrune.Peek()
	st.FetchTagsDefault = d5Value(d.fetchTags.Peek())
	st.PushTagsDefault = d5Value(d.pushTags.Peek())
	st.PushSetUpstreamDefault = d.pushUpstream.Peek()
	st.CommitCleanup = d5Value(d.cleanup.Peek())
	st.DiffTabWidth, _ = strconv.Atoi(strings.TrimSpace(d.tabWidth.Peek()))
	st.UIFontSize, _ = strconv.Atoi(strings.TrimSpace(d.fontSize.Peek()))
	st.GraphLaneWidth, _ = strconv.Atoi(strings.TrimSpace(d.laneWidth.Peek()))
	st.GraphColorTheme = d5Value(d.graphTheme.Peek())
	st.RefLabelStyle = d5Value(d.refStyle.Peek())
	st.LogShowGraph = d.showGraph.Peek()
	st.LogShowAuthor = d.showAuthor.Peek()
	st.LogShowDate = d.showDate.Peek()
	st.RowDensity = d5Value(d.density.Peek())
	st.SearchIndexAutoRefresh = d.indexAuto.Peek()
	d.settings = d.settings.Normalized()
	a.applyEditorTabWidth()
	a.applyLogColumns()
}

// applyEditorTabWidth pushes DiffTabWidth into the editor states
// that exist (diff/file/three-pane surfaces).
func (a *App) applyEditorTabWidth() {
	w := a.d5s().settings.DiffTabWidth
	if a.tpHead != nil {
		a.tpHead.TabSize = w
		a.tpStaged.TabSize = w
		a.tpWorking.TabSize = w
	}
	if a.fvEditor != nil {
		a.fvEditor.TabSize = w
	}
}

// applyLogColumns shows/hides Log columns via table layout widths
// (cells also blank themselves in mainpage when hidden).
func (a *App) applyLogColumns() {
	st := a.d5s().settings
	widths := map[string]float32{"Author": 110, "Date": 130}
	if !st.LogShowAuthor {
		widths["Author"] = 1
	}
	if !st.LogShowDate {
		widths["Date"] = 1
	}
	if st.LogShowGraph {
		widths["Graph"] = graphColumnWidth(a.graphLayout.Lanes)
	} else {
		widths["Graph"] = 1
	}
	a.tableLayout.Set(ui.TableLayout{Widths: widths})
}

// --- settings section ---

func (a *App) deepen5SettingsSection() {
	d := a.d5s()
	ui.Text(a.lt("Confirmations")).Style(s.FontSize(12), s.FontWeight(s.Bold))
	ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Checkbox(d.confirmForce, a.L("Force push")).Label("Confirm force push")
		ui.Checkbox(d.confirmDelete, a.L("Delete branch")).Label("Confirm delete branch")
		ui.Checkbox(d.confirmRoll, a.L("Rollback")).Label("Confirm rollback")
		ui.Checkbox(d.confirmStash, a.L("Drop stash")).Label("Confirm drop stash")
	})
	ui.Text(a.lt("Turning a confirmation off skips that dialog entirely — the operation runs immediately. Protected-branch Block mode still refuses.")).Style(s.FontSize(11), muted)
	ui.Text(a.lt("Sync defaults")).Style(s.FontSize(12), s.FontWeight(s.Bold))
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Checkbox(d.fetchPrune, a.L("Fetch prune")).Label("Fetch prune by default")
		ui.Text(a.lt("Fetch tags")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(d.fetchTags, d5FetchTagsOptions).Label("Fetch tags default")
		ui.Text(a.lt("Push tags")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(d.pushTags, d5PushTagsOptions).Label("Push tags default")
		ui.Checkbox(d.pushUpstream, a.L("Set upstream")).Label("Push set upstream by default")
	})
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(a.lt("Commit message cleanup")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(d.cleanup, d5CleanupOptions).Label("Commit cleanup mode")
		ui.Checkbox(d.indexAuto, a.L("Auto-refresh search index")).Label("Auto-refresh search index")
	})
	ui.Text(a.lt("Graph and Log presentation")).Style(s.FontSize(12), s.FontWeight(s.Bold))
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(a.lt("Graph colours")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(d.graphTheme, d5GraphOptions).Label("Graph colour theme")
		ui.Text(a.lt("Ref labels")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(d.refStyle, d5RefOptions).Label("Ref label style")
		ui.Text(a.lt("Row density")).Style(s.FontSize(12), muted, oneLine)
		ui.Select(d.density, d5DensityOptions).Label("Row density")
	})
	ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Checkbox(d.showGraph, a.L("Graph column")).Label("Show graph column")
		ui.Checkbox(d.showAuthor, a.L("Author column")).Label("Show author column")
		ui.Checkbox(d.showDate, a.L("Date column")).Label("Show date column")
	})
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(a.lt("Tab width")).Style(s.FontSize(12), muted, oneLine)
		ui.TextInput(d.tabWidth).Label("Diff tab width").Style(s.Width(48))
		ui.Text(a.lt("UI font size")).Style(s.FontSize(12), muted, oneLine)
		ui.TextInput(d.fontSize).Label("UI font size").Style(s.Width(48))
		ui.Text(a.lt("Lane width")).Style(s.FontSize(12), muted, oneLine)
		ui.TextInput(d.laneWidth).Label("Graph lane width").Style(s.Width(48))
	})
	ui.Text(a.lt("Row density and UI font size apply to the Log on next launch; columns, graph colours and ref labels apply immediately.")).Style(s.FontSize(11), muted)
}

// --- search index auto-refresh (opt-in) ---

// maybeAutoRefreshIndex rebuilds a stale index in the background
// when the user opted into both the index and auto-refresh. It
// never creates an index that does not exist.
func (a *App) maybeAutoRefreshIndex() {
	d := a.d5s()
	if a.repo == nil || !a.d4s().settings.LogIndexOptIn ||
		!d.settings.SearchIndexAutoRefresh || d.indexBusy {
		return
	}
	d.indexBusy = true
	repo := a.repo
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
		defer cancel()
		_, refreshed, err := repo.RefreshSearchIndexIfStale(ctx)
		d.indexBusy = false
		if err == nil && refreshed {
			a.opStatus.Set(a.L("Search index refreshed"))
		}
	}()
}

// --- per-repo layout ---

// storeRepoLayout records the current frame state under root.
// switchRepo calls it before resetting, so the outgoing
// repository's tabs/tool window survive the switch.
func (a *App) storeRepoLayout(root string) {
	if root == "" {
		return
	}
	d := a.d5s()
	if d.settings.RepoLayouts == nil {
		d.settings.RepoLayouts = map[string]config.RepoLayout{}
	}
	leftTool := a.leftTool.Peek()
	if leftTool == "" {
		leftTool = "none"
	}

	d.settings.RepoLayouts[root] = config.RepoLayout{
		Tab: a.leaf.Peek(), LeftSplit: a.leftSplit.Peek(),
		RightPct: a.rightPct.Peek(), DetailPct: a.detailPct.Peek(),
		SelectedCommit:   a.selected.Peek(),
		LeftTool:         leftTool,
		EditorTabs:       a.tabStates(),
		ActiveTab:        a.activeTab.Peek(),
		BranchesWidth:    a.branchesW.Peek(),
		CommitGroupByDir: a.commitGroupByDir.Peek(),
	}
	d.settings = d.settings.Normalized()
	a.saveSettings()
}

// rememberRepoLayout stores the outgoing repo's layout and
// restores the incoming repo's (tree leaf, splits, selection,
// editor tabs, tool window). Called from load() when the root
// changes; switchRepo stores before resetting, so the store
// here only covers loads that bypass switchRepo.
func (a *App) rememberRepoLayout(newRoot string) {
	d := a.d5s()
	if d.settings.RepoLayouts == nil {
		d.settings.RepoLayouts = map[string]config.RepoLayout{}
	}
	if d.lastRepoRoot != "" && d.lastRepoRoot != newRoot {
		a.storeRepoLayout(d.lastRepoRoot)
	}
	// Branch visibility lasts only until the repository changes. Never
	// reopen a saved branch list, including layouts from older versions.
	if d.lastRepoRoot != newRoot {
		a.branchesPane.Set(false)
	}
	if layout, ok := d.settings.RepoLayouts[newRoot]; ok && d.lastRepoRoot != newRoot {
		if layout.LeftSplit > 0 {
			a.leftSplit.Set(layout.LeftSplit)
		}
		if layout.RightPct > 0 {
			a.rightPct.Set(layout.RightPct)
		}
		if layout.DetailPct > 0 {
			a.detailPct.Set(layout.DetailPct)
		}
		if layout.Tab != "" {
			a.leaf.Set(layout.Tab)
		}
		if layout.SelectedCommit != "" {
			a.pendingRestoreHash = layout.SelectedCommit
			a.pendingRestoreRepo = newRoot
		}
		a.pendingTabs = layout.EditorTabs
		if a.pendingTabs == nil {
			a.pendingTabs = []config.EditorTabState{}
		}
		a.pendingActiveTab = layout.ActiveTab
		a.pendingTabsRepo = newRoot
		a.pendingLeftTool = layout.LeftTool
		a.pendingCommitGroupDir = layout.CommitGroupByDir
		if layout.BranchesWidth >= 150 && layout.BranchesWidth <= 420 {
			a.branchesW.Set(layout.BranchesWidth)
		}
	}
	d.lastRepoRoot = newRoot
}

// --- rebase graph preview ---

// rebasePreviewText renders the resulting lane order from the
// engine preview: one line per step, dropped struck by label,
// squash/fixup folded into their group head.
func (a *App) rebasePreviewText() string {
	if a.repo == nil || len(a.rebaseRows.Get()) == 0 {
		return ""
	}
	// Steps from Peek: rebaseSteps() reads Get, which is fine in
	// a reactive text func.
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	preview, err := a.repo.PreviewInteractiveRebase(ctx, a.rebaseRange.Base, a.rebaseSteps())
	if err != nil {
		return a.L("Preview unavailable") + ": " + err.Error()
	}
	var b strings.Builder
	b.WriteString(a.L("Resulting history (oldest first):"))
	for _, step := range preview {
		marker := "●"
		if step.Dropped {
			marker = "✕"
		} else if step.FoldedInto != "" {
			marker = "↳"
		}
		fmt.Fprintf(&b, "\n%s %s %s", marker, step.Action, step.Subject)
		if step.FoldedInto != "" {
			fmt.Fprintf(&b, " (%s %s)", a.L("folds into"), shortHash(step.FoldedInto))
		}
	}
	return b.String()
}

// --- shelve per-file diff ---

func (a *App) openShelfFileDiff(path string) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	sh := a.selectedShelf()
	if sh.ID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	diff, err := a.repo.ShelfFileDiff(ctx, sh.ID, path)
	d := a.d5s()
	d.shelfDiffTitle.Set(sh.Name + " — " + path)
	if err != nil {
		d.shelfDiffText.Set(err.Error())
	} else {
		d.shelfDiffText.Set(diff)
	}
	d.shelfDiffOpen.Set(true)
}

// --- three-pane in-pane editing ---

// tpSaveStaged writes the Index pane back to the index;
// tpSaveWorking writes the Working Tree pane to disk. Both are
// fingerprint-guarded by the content loadThreePane read.
func (a *App) tpSaveStaged() {
	if a.repo == nil || a.busy.Peek() || a.d5s().tpBinary {
		return
	}
	repo, path := a.repo, a.tpPath
	content := a.tpStaged.Buffer.String()
	fp := a.d5s().tpStagedFP
	a.runOp("Saving staged version of "+path, writeTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.WriteStagedContent(ctx, path, content, fp); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Staged version saved: " + path,
				after: func(error) bool {
					if a.tpOpen.Peek() {
						a.loadThreePane(path)
					}
					return false
				}}, nil
		})
}

func (a *App) tpSaveWorking() {
	if a.repo == nil || a.busy.Peek() || a.d5s().tpBinary {
		return
	}
	repo, path := a.repo, a.tpPath
	content := a.tpWorking.Buffer.String()
	fp := a.d5s().tpWorkingFP
	a.runOp("Saving "+path, writeTimeout,
		func(ctx context.Context) (opResult, error) {
			full := filepath.Join(repo.Root, filepath.FromSlash(path))
			if fp != "" {
				current, err := os.ReadFile(full)
				if err != nil {
					return opResult{}, err
				}
				if git.StagedFingerprint(string(current)) != fp {
					return opResult{}, fmt.Errorf(
						"%s changed on disk since the compare opened; reopen it before saving", path)
				}
			}
			info, err := os.Stat(full)
			mode := os.FileMode(0o644)
			if err == nil {
				mode = info.Mode().Perm()
			}
			if err := atomicWriteUI(full, []byte(content), mode); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Saved " + path,
				after: func(error) bool {
					if a.tpOpen.Peek() {
						a.loadThreePane(path)
					}
					return false
				}}, nil
		})
}

func atomicWriteUI(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".headlane-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// --- dialogs ---

func (a *App) deepen5Dialogs() {
	d := a.d5s()
	ui.Dialog(d.shelfDiffOpen, func(panel ui.Element) {
		panel.Style(s.Width(a.dialogWidth("shelf-diff", 760)), s.Height(560))
		ui.Text(d.shelfDiffTitle).Style(s.FontSize(14), s.FontWeight(s.Bold), oneLine)
		ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
			ui.Text(d.shelfDiffText).Style(s.FontSize(11))
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.PrimaryButton(a.lt("Close")).Key("shelf-diff-close").
				Label("Close shelf file diff").
				OnClick(func() { d.shelfDiffOpen.Set(false) })
		})
	})
}

func pushTagsDefault(value string) string {
	switch value {
	case "all":
		return string(git.PushTagsAll)
	case "current":
		return string(git.PushTagsCurrent)
	default:
		return string(git.PushTagsNone)
	}
}

// moveSelectedToAdjacentChangelist moves the Changes selection
// to the next/previous changelist (cycling), the keyboard
// equivalent of the row menu's Move to Changelist.
func (a *App) moveSelectedToAdjacentChangelist(delta int) {
	targets := a.rollbackTargetsForMenu()
	lists := a.clState.Lists
	if len(targets) == 0 || len(lists) < 2 || a.busy.Peek() {
		return
	}
	current := a.clState.ListOf(targets[0].Path)
	idx := 0
	for i, l := range lists {
		if l.ID == current {
			idx = i
			break
		}
	}
	next := lists[(idx+delta+len(lists))%len(lists)]
	a.moveToChangelist(targets, next.ID)
}

// askDropStash is the Drop entry point honouring the
// ConfirmDropStash setting.
func (a *App) askDropStash() {
	if !a.d5s().settings.ConfirmDropStash {
		a.doDropStash()
		return
	}
	a.dropStashOpen.Set(true)
}
