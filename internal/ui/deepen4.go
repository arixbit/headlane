package mainpage

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Deepen-shallow batch 4 UI: apply/append chunk from a commit,
// editable staged side, incoming check + reset-to-remote,
// external merge tool + per-type tool rules, blame display
// toggles, protected-branch block mode, Log search index opt-in,
// dialog width persistence. Engine: git/deepen4_*.go, settings:
// config/deepen4.go (stored under the "deepen4" key; saveSettings
// writes it after Settings so neither clobbers the other).

type d4State struct {
	settings config.Deepen4Settings
	loaded   bool

	// settings dialog signals
	protectedMode *ui.Signal[string]
	mergeCmd      *ui.Signal[string]
	toolRules     *ui.Signal[string] // one per line: pattern | diff | merge
	blameAuthor   *ui.Signal[bool]
	blameDate     *ui.Signal[bool]
	blameHash     *ui.Signal[bool]
	blameMoves    *ui.Signal[bool]
	blameCopies   *ui.Signal[bool]
	indexOptIn    *ui.Signal[bool]
	indexNote     *ui.Signal[string]

	// chunk dialog
	chunkOpen   *ui.Signal[bool]
	chunkCommit *ui.Signal[string]
	chunkPath   *ui.Signal[string]
	chunkHunks  *ui.Signal[[]git.Hunk]
	chunkFP     string
	chunkNote   *ui.Signal[string]

	// staged edit dialog
	stagedOpen    *ui.Signal[bool]
	stagedPath    *ui.Signal[string]
	stagedText    *ui.Signal[string]
	stagedFP      string
	stagedNote    *ui.Signal[string]
	stagedConfirm *ui.Signal[bool]

	// incoming / reset dialog
	incomingOpen  *ui.Signal[bool]
	incomingNote  *ui.Signal[string]
	resetStash    *ui.Signal[bool]
	resetConfirm  *ui.Signal[bool]
	incomingLabel *ui.Signal[string] // status-bar indicator text

	// external merge
	mergePath *ui.Signal[string]
}

func (a *App) d4s() *d4State {
	if a.d4 == nil {
		d := config.DefaultDeepen4()
		a.d4 = &d4State{
			settings:      d,
			protectedMode: ui.NewSignal(string(d.ProtectedMode)),
			mergeCmd:      ui.NewSignal(""),
			toolRules:     ui.NewSignal(""),
			blameAuthor:   ui.NewSignal(true),
			blameDate:     ui.NewSignal(true),
			blameHash:     ui.NewSignal(true),
			blameMoves:    ui.NewSignal(true),
			blameCopies:   ui.NewSignal(true),
			indexOptIn:    ui.NewSignal(false),
			indexNote:     ui.NewSignal(""),
			chunkOpen:     ui.NewSignal(false),
			chunkCommit:   ui.NewSignal(""),
			chunkPath:     ui.NewSignal(""),
			chunkHunks:    ui.NewSignalFunc[[]git.Hunk](nil, nil),
			chunkNote:     ui.NewSignal(""),
			stagedOpen:    ui.NewSignal(false),
			stagedPath:    ui.NewSignal(""),
			stagedText:    ui.NewSignal(""),
			stagedNote:    ui.NewSignal(""),
			stagedConfirm: ui.NewSignal(false),
			incomingOpen:  ui.NewSignal(false),
			incomingNote:  ui.NewSignal(""),
			resetStash:    ui.NewSignal(true),
			resetConfirm:  ui.NewSignal(false),
			incomingLabel: ui.NewSignal(""),
			mergePath:     ui.NewSignal(""),
		}
	}
	return a.d4
}

// loadDeepen4 reads the deepen4 settings block; failure = defaults.
func (a *App) loadDeepen4() {
	d := a.d4s()
	if path := settingsFile(); path != "" {
		if loaded, err := config.LoadDeepen4From(path); err == nil {
			d.settings = loaded
		}
	}
	d.loaded = true
	d.protectedMode.Set(string(d.settings.ProtectedMode))
	d.mergeCmd.Set(d.settings.ExternalMergeCommand)
	d.toolRules.Set(toolRulesText(d.settings.ToolRules))
	d.blameAuthor.Set(d.settings.BlameShowAuthor)
	d.blameDate.Set(d.settings.BlameShowDate)
	d.blameHash.Set(d.settings.BlameShowHash)
	d.indexOptIn.Set(d.settings.LogIndexOptIn)
	if d.settings.BlameIgnoreWhitespace {
		a.fvIgnoreWS.Set(true)
	}
}

// saveDeepen4 persists the deepen4 block. Must run AFTER
// settings.SaveTo (which would drop the key).
func (a *App) saveDeepen4() {
	d := a.d4s()
	if path := settingsFile(); path != "" {
		_ = config.SaveDeepen4To(path, d.settings)
	}
}

// collectDeepen4 folds the settings-dialog signals into settings.
func (a *App) collectDeepen4() {
	d := a.d4s()
	d.settings.ProtectedMode = config.ProtectedMode(d.protectedMode.Peek())
	d.settings.ExternalMergeCommand = strings.TrimSpace(d.mergeCmd.Peek())
	d.settings.ToolRules = parseToolRules(d.toolRules.Peek())
	d.settings.BlameShowAuthor = d.blameAuthor.Peek()
	d.settings.BlameShowDate = d.blameDate.Peek()
	d.settings.BlameShowHash = d.blameHash.Peek()
	d.settings.BlameIgnoreWhitespace = a.fvIgnoreWS.Peek()
	d.settings.LogIndexOptIn = d.indexOptIn.Peek()
	d.settings = d.settings.Normalized()
}

func toolRulesText(rules []config.ToolRuleSetting) string {
	var lines []string
	for _, r := range rules {
		lines = append(lines, r.Pattern+" | "+r.DiffCommand+" | "+r.MergeCommand)
	}
	return strings.Join(lines, "\n")
}

func parseToolRules(text string) []config.ToolRuleSetting {
	var rules []config.ToolRuleSetting
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Split(line, "|")
		if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
			continue
		}
		rule := config.ToolRuleSetting{Pattern: strings.TrimSpace(parts[0])}
		if len(parts) > 1 {
			rule.DiffCommand = strings.TrimSpace(parts[1])
		}
		if len(parts) > 2 {
			rule.MergeCommand = strings.TrimSpace(parts[2])
		}
		rules = append(rules, rule)
	}
	return rules
}

// toolRuleFor resolves the per-type external tool rule for a path.
func (a *App) toolRuleFor(path string) (git.ToolRule, bool) {
	var rules []git.ToolRule
	for _, r := range a.d4s().settings.ToolRules {
		rules = append(rules, git.ToolRule{
			Pattern: r.Pattern, DiffCommand: r.DiffCommand,
			MergeCommand: r.MergeCommand})
	}
	return git.MatchToolRule(rules, path)
}

// protectedBlocked reports whether branch is protected AND the
// enforcement mode is block (Settings). Callers at destructive
// entry points refuse with protectedBlockNote instead of warning.
func (a *App) protectedBlocked(branch string) bool {
	return branch != "" && a.settings.IsProtected(branch) &&
		a.d4s().settings.ProtectedMode == config.ProtectedBlock
}

func (a *App) protectedBlockNote(branch string) string {
	return fmt.Sprintf("'%s' is a protected branch and Settings → "+
		"Protected branches is set to Block — this operation is refused. "+
		"Switch it to Warn in Settings to allow it with a warning.", branch)
}

// dialogWidth returns the remembered width for a dialog, applying
// the stored size (MyGo beta.11 dialogs have no resize callback,
// so width is adjusted with the −/+ buttons and persisted).
func (a *App) dialogWidth(name string, def int) float32 {
	if sz, ok := a.d4s().settings.DialogSizes[name]; ok && sz[0] >= 320 {
		return float32(sz[0])
	}
	return float32(def)
}

func (a *App) adjustDialogWidth(name string, delta int) {
	d := a.d4s()
	if d.settings.DialogSizes == nil {
		d.settings.DialogSizes = map[string][2]int{}
	}
	cur := int(a.dialogWidth(name, 620))
	next := cur + delta
	if next < 360 {
		next = 360
	}
	if next > 1400 {
		next = 1400
	}
	d.settings.DialogSizes[name] = [2]int{next, 0}
	d.settings = d.settings.Normalized()
	a.saveSettings()
	a.saveDeepen4()
	// Force dialog rebuild by toggling its open signal is left to
	// the caller; width applies on next open.
}

// --- settings section ---

func (a *App) deepen4SettingsSection() {
	d := a.d4s()
	ui.Text(a.lt("Protected branch enforcement")).Style(s.FontSize(12), s.FontWeight(s.Bold))
	ui.RadioGroup(func() {
		ui.Radio(d.protectedMode, string(config.ProtectedWarn),
			a.L("Warn inside the confirmation (default)")).Label("Protected branches warn")
		ui.Radio(d.protectedMode, string(config.ProtectedBlock),
			a.L("Block force push / hard reset / delete / rebase outright")).Label("Protected branches block")
	})
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(a.lt("External merge")).Style(s.FontSize(12), muted, oneLine)
		ui.TextInput(d.mergeCmd).
			Placeholder("code --merge {local} {remote} {base} {merged}").
			Label("External merge command").Style(s.Grow(1))
	})
	ui.Text(a.lt("External tool rules by file type — one per line: pattern | diff command | merge command (first match wins; empty command falls back to the defaults above)")).
		Style(s.FontSize(11), muted)
	ui.TextArea(d.toolRules).Placeholder("*.png | open {local} {remote} |\nsrc/** | code --diff {local} {remote} | code --merge {local} {remote} {base} {merged}").
		Label("External tool rules").Style(s.Height(44), s.Width(s.Fill))
	ui.Text(a.lt("Annotate columns")).Style(s.FontSize(12), s.FontWeight(s.Bold))
	ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Checkbox(d.blameAuthor, a.L("Author")).Label("Show blame author").
			OnClick(func() { d.blameAuthor.Set(!d.blameAuthor.Peek()) })
		ui.Checkbox(d.blameDate, a.L("Date")).Label("Show blame date").
			OnClick(func() { d.blameDate.Set(!d.blameDate.Peek()) })
		ui.Checkbox(d.blameHash, a.L("Revision")).Label("Show blame revision").
			OnClick(func() { d.blameHash.Set(!d.blameHash.Peek()) })
		ui.Checkbox(d.blameMoves, a.L("Detect moves (-M)")).Label("Blame detect moves").
			OnClick(func() { d.blameMoves.Set(!d.blameMoves.Peek()); a.loadFileView() })
		ui.Checkbox(d.blameCopies, a.L("Detect copies (-C)")).Label("Blame detect copies").
			OnClick(func() { d.blameCopies.Set(!d.blameCopies.Peek()); a.loadFileView() })
	})
	ui.Checkbox(d.indexOptIn,
		a.L("Log search index (opt-in: builds .git/headlane/searchindex.json; text search then answers from the index while refs are unchanged)")).
		Label("Log search index opt-in").
		OnClick(func() { d.indexOptIn.Set(!d.indexOptIn.Peek()) })
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Button(a.lt("Build / refresh search index")).Key("settings-build-index").
			Label("Build search index").
			Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
			OnClick(a.doBuildSearchIndex)
		ui.Button(a.lt("Delete search index")).Key("settings-delete-index").
			Label("Delete search index").
			Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
			OnClick(a.doDeleteSearchIndex)
		ui.Text(d.indexNote).Style(s.FontSize(11), muted, oneLine, s.Grow(1))
	})
	ui.Text(a.lt("Dialog widths are remembered per dialog (−/+ in the dialog; MyGo dialogs cannot be drag-resized yet).")).
		Style(s.FontSize(11), muted)
}

func (a *App) doBuildSearchIndex() {
	repo := a.repo
	if repo == nil {
		return
	}
	a.runOp("Building search index", writeTimeout, func(ctx context.Context) (opResult, error) {
		stats, err := repo.BuildSearchIndex(ctx)
		if err != nil {
			return opResult{}, err
		}
		return opResult{status: fmt.Sprintf("Search index: %d commits, %d tokens",
			stats.Commits, stats.Tokens), statusOnly: true, after: func(error) bool {
			a.d4s().indexNote.Set(fmt.Sprintf("%d commits · %d tokens · %s",
				stats.Commits, stats.Tokens, fmtSize(stats.Bytes)))
			return false
		}}, nil
	})
}

func (a *App) doDeleteSearchIndex() {
	repo := a.repo
	if repo == nil {
		return
	}
	a.runOp("Deleting search index", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.DeleteSearchIndex(ctx); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Search index deleted", statusOnly: true, after: func(error) bool {
			a.d4s().indexNote.Set("No index — text search walks history.")
			return false
		}}, nil
	})
}

// --- apply / append chunk ---

func (a *App) openChunkDialog(commit, path string) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	d := a.d4s()
	if commit == "" || commit == "HEAD" {
		commit = a.selected.Peek()
		if commit == "" {
			commit = a.repo.Head
		}
	}
	if path == "" && len(a.commitFiles) > 0 {
		path = a.commitFiles[0].Path
	}
	d.chunkCommit.Set(commit)
	d.chunkPath.Set(path)
	a.refreshChunkHunks()
	d.chunkOpen.Set(true)
}

func (a *App) refreshChunkHunks() {
	d := a.d4s()
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	hunks, fp, err := a.repo.CommitFileHunks(ctx,
		strings.TrimSpace(d.chunkCommit.Peek()), strings.TrimSpace(d.chunkPath.Peek()))
	if err != nil {
		d.chunkHunks.Set(nil)
		d.chunkNote.Set(err.Error())
		return
	}
	d.chunkHunks.Set(hunks)
	d.chunkFP = fp
	d.chunkNote.Set(fmt.Sprintf("%d chunk(s) in %s at %s. Apply puts the chunk "+
		"into the working tree (never staged); Append adds its added lines to the end of the file.",
		len(hunks), d.chunkPath.Peek(), shortHash(d.chunkCommit.Peek())))
}

func (a *App) doApplyChunk(index int, mode git.ChunkMode) {
	d := a.d4s()
	commit, path, fp := strings.TrimSpace(d.chunkCommit.Peek()),
		strings.TrimSpace(d.chunkPath.Peek()), d.chunkFP
	repo := a.repo
	verb := "Applying chunk"
	if mode == git.ChunkAppend {
		verb = "Appending chunk"
	}
	a.runOp(verb, writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.ApplyCommitChunk(ctx, commit, path, index, fp, mode); err != nil {
			return opResult{}, err
		}
		return opResult{status: verb + " done — see Changes", after: func(error) bool {
			a.refreshChunkHunks()
			return false
		}}, nil
	})
}

// --- editable staged side ---

func (a *App) openStagedEdit(path string) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	d := a.d4s()
	if path == "" {
		path = a.wdSelected.Peek()
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	content, err := a.repo.StagedContent(ctx, path)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	d.stagedPath.Set(path)
	d.stagedText.Set(content)
	d.stagedFP = git.StagedFingerprint(content)
	d.stagedNote.Set("Editing the INDEX version of " + path +
		" — Save writes it back to the index only; the working tree file is untouched. " +
		"If the index changes meanwhile, Save refuses instead of overwriting.")
	d.stagedOpen.Set(true)
}

func (a *App) doSaveStaged() {
	d := a.d4s()
	path, text, fp := d.stagedPath.Peek(), d.stagedText.Peek(), d.stagedFP
	repo := a.repo
	a.runOp("Writing staged content", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.WriteStagedContent(ctx, path, text, fp); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Staged version of " + path + " updated", after: func(error) bool {
			d.stagedOpen.Set(false)
			return false
		}}, nil
	})
}

// --- incoming / reset to remote ---

func (a *App) openIncoming() {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	d := a.d4s()
	d.incomingNote.Set("Checking the remote without fetching…")
	d.incomingOpen.Set(true)
	go a.checkIncoming()
}

func (a *App) checkIncoming() {
	repo := a.repo
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()
	info, err := repo.CheckIncoming(ctx)
	finish := func() {
		d := a.d4s()
		if err != nil {
			d.incomingNote.Set(err.Error())
			d.incomingLabel.Set("")
			return
		}
		switch {
		case !info.HasIncoming:
			d.incomingNote.Set(fmt.Sprintf("'%s' is up to date with %s (%s). Nothing incoming — checked via ls-remote, nothing was fetched.",
				info.Branch, info.Upstream, shortHash(info.RemoteHash)))
			d.incomingLabel.Set("")
		case info.Diverged:
			d.incomingNote.Set(fmt.Sprintf("'%s' and %s have diverged (local %s, remote %s). Update by merge/rebase, or reset to the remote below.",
				info.Branch, info.Upstream, shortHash(info.LocalHash), shortHash(info.RemoteHash)))
			d.incomingLabel.Set("⇣ incoming (diverged)")
		default:
			behind := "an unknown number of"
			if info.BehindKnown >= 0 {
				behind = strconv.Itoa(info.BehindKnown)
			}
			d.incomingNote.Set(fmt.Sprintf("%s has %s new commit(s) not in '%s' (remote %s). Nothing was fetched yet — Update fetches and integrates.",
				info.Upstream, behind, info.Branch, shortHash(info.RemoteHash)))
			d.incomingLabel.Set("⇣ incoming")
		}
	}
	if a.post != nil {
		a.post(finish)
	} else {
		finish()
	}
}

func (a *App) doResetToRemote() {
	d := a.d4s()
	if branch := a.currentBranch(); a.protectedBlocked(branch) {
		a.errMsg.Set(a.protectedBlockNote(branch))
		return
	}
	stash := d.resetStash.Peek()
	repo := a.repo
	d.incomingOpen.Set(false)
	a.runOp("Resetting to remote", remoteTimeout, func(ctx context.Context) (opResult, error) {
		selector, err := repo.ResetToRemote(ctx, stash)
		if err != nil {
			if selector != "" {
				return opResult{}, fmt.Errorf("%w (your changes are kept in %s)", err, selector)
			}
			return opResult{}, err
		}
		status := "Reset to remote"
		if selector != "" {
			status += " — local changes kept in " + selector + " (Unstash… to restore)"
		}
		return opResult{status: status, selectHead: true, after: func(error) bool {
			a.d4s().incomingLabel.Set("")
			return false
		}}, nil
	})
}

// --- external merge ---

func (a *App) doExternalMerge(path string) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	command := strings.TrimSpace(a.d4s().settings.ExternalMergeCommand)
	if rule, ok := a.toolRuleFor(path); ok && strings.TrimSpace(rule.MergeCommand) != "" {
		command = strings.TrimSpace(rule.MergeCommand)
	}
	if command == "" {
		a.errMsg.Set("No external merge command configured — set one in Settings (External merge, or a tool rule for this file type).")
		return
	}
	repo := a.repo
	a.runOp("Launching external merge tool", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.LaunchExternalMerge(ctx, command, path); err != nil {
			return opResult{}, err
		}
		return opResult{status: "External merge tool launched for " + path +
			" — review the result, then Mark as Resolved", statusOnly: true}, nil
	})
}

// --- dialogs ---

func (a *App) deepen4Dialogs() {
	d := a.d4s()
	ui.Dialog(d.chunkOpen, func(panel ui.Element) {
		panel.Style(s.Width(a.dialogWidth("chunk", 640)))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Apply Chunk to Working Tree")).Style(s.FontSize(14), s.FontWeight(s.Bold), s.Grow(1))
			ui.Button("−").Key("chunk-narrower").Label("Narrower dialog").
				OnClick(func() { a.adjustDialogWidth("chunk", -80) })
			ui.Button("+").Key("chunk-wider").Label("Wider dialog").
				OnClick(func() { a.adjustDialogWidth("chunk", 80) })
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(d.chunkCommit).Label("Commit").Style(s.Width(180))
			ui.TextInput(d.chunkPath).Label("File path").Style(s.Grow(1))
			ui.Button(a.lt("Load")).Key("chunk-load").Label("Load chunks").
				OnClick(a.refreshChunkHunks)
		})
		ui.Text(d.chunkNote).Style(s.FontSize(11), muted)
		ui.List(d.chunkHunks, func(h git.Hunk) int { return h.Index },
			func(h git.Hunk, _ ui.ListRow) {
				ui.Row().Style(s.Height(28), s.Padding(0, 8), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(fmt.Sprintf("%s  +%d −%d", h.Header, h.Added, h.Deleted)).
						Style(s.FontSize(11), oneLine, s.Grow(1))
					ui.Button(a.lt("Apply")).Key(fmt.Sprintf("chunk-apply-%d", h.Index)).
						Label(fmt.Sprintf("Apply chunk %d", h.Index+1)).
						Disabled(func() bool { return a.busy.Get() }).
						OnClick(func() { a.doApplyChunk(h.Index, git.ChunkApply) })
					ui.Button(a.lt("Append")).Key(fmt.Sprintf("chunk-append-%d", h.Index)).
						Label(fmt.Sprintf("Append chunk %d", h.Index+1)).
						Disabled(func() bool { return a.busy.Get() || h.Added == 0 }).
						OnClick(func() { a.doApplyChunk(h.Index, git.ChunkAppend) })
				})
			}).RowHeight(28).Label("Commit chunks").Style(s.Height(220), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.lt("Close")).Key("chunk-close").OnClick(func() { d.chunkOpen.Set(false) })
		})
	})
	ui.Dialog(d.stagedOpen, func(panel ui.Element) {
		panel.Style(s.Width(a.dialogWidth("staged", 680)))
		ui.Text(a.lt("Edit Staged Version")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(d.stagedNote).Style(s.FontSize(11), muted)
		ui.TextArea(d.stagedText).Label("Staged content").
			Style(s.Height(320), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.lt("Cancel")).Key("staged-cancel").
				OnClick(func() { d.stagedOpen.Set(false) })
			ui.PrimaryButton(a.lt("Save to Index")).Key("staged-save").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() { d.stagedConfirm.Set(true) })
		})
	})
	ui.AlertDialog(d.stagedConfirm, "Save staged version?",
		"This replaces the index version; the working tree file stays as it is. "+
			"The staged content will differ from both HEAD and the working tree until you commit or stage again.",
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Save to Index", OnClick: a.doSaveStaged})
	ui.Dialog(d.incomingOpen, func(panel ui.Element) {
		panel.Style(s.Width(a.dialogWidth("incoming", 560)))
		ui.Text(a.lt("Incoming Changes")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(d.incomingNote).Style(s.FontSize(12), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.lt("Check again")).Key("incoming-recheck").
				Label("Check incoming again").OnClick(a.checkIncoming)
			ui.Button(a.lt("Update Project…")).Key("incoming-update").
				Label("Update Project").
				OnClick(func() { d.incomingOpen.Set(false); a.openUpdate() })
		})
		ui.Text(a.lt("Reset to remote discards local commits on this branch and makes it exactly match its upstream (fetch + reset --hard).")).
			Style(s.FontSize(11), muted)
		ui.Checkbox(d.resetStash,
			a.L("Stash local changes first (including untracked) and keep the stash entry")).
			Label("Stash before reset").
			OnClick(func() { d.resetStash.Set(!d.resetStash.Peek()) })
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.lt("Close")).Key("incoming-close").
				OnClick(func() { d.incomingOpen.Set(false) })
			ui.Button(a.lt("Reset to Remote…")).Key("incoming-reset").
				Label("Reset to remote").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(func() { d.resetConfirm.Set(true) })
		})
	})
	ui.AlertDialog(d.resetConfirm, "Reset to remote?",
		"Local commits on this branch that are not on the remote will no longer be on the branch "+
			"(they stay in the reflog). Uncommitted changes are stashed first if the checkbox is on; "+
			"otherwise the reset refuses while the tree is dirty.",
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Reset to Remote", Destructive: true, OnClick: a.doResetToRemote})
}
