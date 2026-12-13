package mainpage

import (
	"context"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// The merge tool, IntelliJ/Rebased shape: a Conflicts dialog lists
// every unmerged file with Accept Yours / Accept Theirs / Merge…,
// and Merge… opens the three-pane editor as an editor tab
// (editor.go) — left is stage 2, center
// is the result (the working-tree file as git left it: auto-merged
// parts in place, conflict chunks carrying their markers), right
// is stage 3. Pane headers name the actual sides, because in a
// rebase stage 2/3 swap their everyday meaning.
//
// Safety rules, matching the engine: Cancel writes nothing; Apply
// writes the result and stages it, and refuses while markers
// remain unless the user explicitly confirms applying with them;
// Accept Yours/Theirs always confirms naming the side that wins
// and the side that is discarded. Binary, symlink, gitlink,
// deleted-side and over-4MB conflicts have no text editor — Merge…
// is disabled with the reason and the side choice is the way.
//
// MyGo beta.11 limit, stated plainly (re-verified in deepen
// batch 3 against the module source): editor.State exposes
// ScrollTo/ScrollY/SetScrollY/SetScrollX but no scroll-change
// callback (no OnScroll* on State; Element.OnScroll is a wheel
// event, not a position, and would miss scrollbar drags,
// keyboard and caret scrolling), so free scrolling cannot be
// mirrored across panes reliably. Next/Previous conflict
// scrolls all three panes to the chunk instead. Revisit if a
// future MyGo adds a scroll callback to editor.State.

var (
	chunkOursColor   = s.RGBA(0x2e, 0x7d, 0x32, 0.35) // green tint, left
	chunkTheirsColor = s.RGBA(0x15, 0x65, 0xc0, 0.35) // blue tint, right
	chunkResultColor = s.RGBA(0xb7, 0x1c, 0x1c, 0.40) // red tint, unresolved center
)

// conflictedChanges is the Changes list's unmerged subset.
func (a *App) conflictedChanges() []git.Change {
	var out []git.Change
	for _, c := range a.tracked.Get() {
		if c.Conflicted() {
			out = append(out, c)
		}
	}
	return out
}

// openConflicts loads the conflict list (kinds + side labels from
// the engine) and opens the Conflicts dialog.
func (a *App) openConflicts() {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	conflicts, err := a.repo.Conflicts(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.conflictList.Set(conflicts)
	a.pruneResolved()
	a.conflictsOpen.Set(true)
}

// openMerge opens one conflict's merge editor tab. A conflict
// that is not text-editable still opens — showing why, with the
// side choices — rather than dead-ending the click.
func (a *App) openMerge(path string) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	a.conflictsOpen.Set(false)
	a.openEditorTab(editorTab{kind: tabMerge, path: path})
}

// loadMerge loads one conflict into the three panes behind its tab.
func (a *App) loadMerge(path string) {
	if a.repo == nil || a.busy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	detail, err := a.repo.ConflictDetail(ctx, path)
	if err != nil {
		a.errMsg.Set(err.Error())
		a.load() // the list was stale; show the truth
		return
	}
	a.mergeDetail = detail
	a.mergeRev.Set(a.mergeRev.Peek() + 1)
	a.mergeChunk.Set(0)
	a.mergeLeft.Buffer.Reset(detail.Ours.Content)
	a.mergeRight.Buffer.Reset(detail.Theirs.Content)
	a.mergeCenter.Buffer.Reset(detail.Worktree)
	if lang := editor.LanguageForText(path, detail.Worktree); lang != nil {
		a.mergeLeft.Buffer.SetLanguage(lang)
		a.mergeCenter.Buffer.SetLanguage(lang)
		a.mergeRight.Buffer.SetLanguage(lang)
	}
	a.refreshMergeHighlights()
	a.mergeOpen.Set(true)
	a.scrollToChunk(0)
}

// mergeChunks parses the center result as it stands now — after
// chunk accepts and hand edits alike. A parse error is returned
// for the UI to show; Apply stays blocked on it.
func (a *App) mergeChunks() ([]git.Chunk, error) {
	chunks, err := git.ParseChunks(a.mergeCenter.Buffer.String())
	if err != nil {
		return nil, err
	}
	return git.ConflictsIn(chunks), nil
}

// unresolved is the center's remaining conflict count, -1 when the
// markers are malformed.
func (a *App) unresolved() int {
	chunks, err := a.mergeChunks()
	if err != nil {
		return -1
	}
	return len(chunks)
}

// refreshMergeHighlights recomputes the chunk line backgrounds in
// all three panes from the center's current markers. Side ranges
// are found by locating each chunk's side text in that side's
// content in order — the chunk text came from there, so it is
// present unless the user rewrote the markers by hand, in which
// case that chunk simply gets no side highlight.
func (a *App) refreshMergeHighlights() {
	chunks, err := a.mergeChunks()
	if err != nil {
		a.mergeCenter.LineBackgrounds = nil
		a.mergeCenter.Refresh()
		return
	}
	var center []editor.LineBackground
	for _, c := range chunks {
		center = append(center, editor.LineBackground{
			First: c.StartLine, Last: c.EndLine, Color: chunkResultColor,
		})
	}
	a.mergeCenter.LineBackgrounds = center
	a.mergeCenter.Refresh()
	a.mergeLeft.LineBackgrounds = sideBackgrounds(a.mergeDetail.Ours.Content, chunks, true)
	a.mergeLeft.Refresh()
	a.mergeRight.LineBackgrounds = sideBackgrounds(a.mergeDetail.Theirs.Content, chunks, false)
	a.mergeRight.Refresh()
	if n := len(chunks); n == 0 {
		a.mergeChunk.Set(0)
	} else if a.mergeChunk.Peek() >= n {
		a.mergeChunk.Set(n - 1)
	}
}

func sideBackgrounds(content string, chunks []git.Chunk, ours bool) []editor.LineBackground {
	var out []editor.LineBackground
	searchFrom := 0
	for _, c := range chunks {
		text := c.Theirs
		color := chunkTheirsColor
		if ours {
			text = c.Ours
			color = chunkOursColor
		}
		if text == "" {
			continue // this side deleted the chunk's lines; nothing to paint
		}
		idx := strings.Index(content[searchFrom:], text)
		if idx < 0 {
			continue
		}
		start := searchFrom + idx
		searchFrom = start + len(text)
		first := strings.Count(content[:start], "\n")
		last := first + strings.Count(strings.TrimSuffix(text, "\n"), "\n")
		out = append(out, editor.LineBackground{First: first, Last: last, Color: color})
	}
	return out
}

// scrollToChunk moves all three panes to conflict index i — the
// synchronized navigation MyGo's editor API allows.
func (a *App) scrollToChunk(i int) {
	chunks, err := a.mergeChunks()
	if err != nil || len(chunks) == 0 {
		return
	}
	i = max(0, min(i, len(chunks)-1))
	a.mergeChunk.Set(i)
	chunk := chunks[i]
	a.mergeCenter.ScrollTo(max(0, chunk.StartLine-2))
	a.mergeCenter.GoTo(editor.Pos{Line: chunk.StartLine})
	if line, ok := sideLine(a.mergeDetail.Ours.Content, chunks, i, true); ok {
		a.mergeLeft.ScrollTo(max(0, line-2))
	}
	if line, ok := sideLine(a.mergeDetail.Theirs.Content, chunks, i, false); ok {
		a.mergeRight.ScrollTo(max(0, line-2))
	}
	a.rebaselineMergeScroll()
}

func sideLine(content string, chunks []git.Chunk, index int, ours bool) (int, bool) {
	searchFrom := 0
	for i, c := range chunks {
		text := c.Theirs
		if ours {
			text = c.Ours
		}
		if text == "" {
			if i == index {
				return 0, false
			}
			continue
		}
		idx := strings.Index(content[searchFrom:], text)
		if idx < 0 {
			if i == index {
				return 0, false
			}
			continue
		}
		start := searchFrom + idx
		searchFrom = start + len(text)
		if i == index {
			return strings.Count(content[:start], "\n"), true
		}
	}
	return 0, false
}

// acceptChunk resolves the current chunk as ours, theirs or both,
// in the center only — nothing touches disk until Apply.
func (a *App) acceptChunk(choice git.Choice) {
	content := a.mergeCenter.Buffer.String()
	next, err := git.ResolveChunk(content, a.mergeChunk.Peek(), choice)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	a.mergeCenter.Buffer.Set(next)
	a.refreshMergeHighlights()
	a.scrollToChunk(a.mergeChunk.Peek())
}

// applyMerge is Apply: write the center result and stage it. With
// markers remaining it asks first — applying them is a deliberate
// choice, never an accident — and malformed markers block it
// outright (the engine would refuse anyway).
func (a *App) applyMerge() {
	if a.busy.Peek() {
		return
	}
	if _, err := a.mergeChunks(); err != nil {
		a.errMsg.Set("Fix the conflict markers first: " + err.Error())
		return
	}
	if a.unresolved() > 0 {
		a.mergeApplyOpen.Set(true)
		return
	}
	a.doApplyMerge(false)
}

func (a *App) doApplyMerge(allowMarkers bool) {
	path := a.mergeDetail.Path
	result := a.mergeCenter.Buffer.String()
	repo := a.repo
	a.closeEditorTab("merge:" + path)
	a.runOp("Applying resolution", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.ApplyResolution(ctx, path, result, allowMarkers); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Resolved " + path,
			after: func(err error) bool {
				if err == nil {
					a.advanceAfterResolve(path)
				}
				return false
			}}, nil
	})
}

// askAcceptSide opens the whole-file side confirm, naming both
// sides so the discarded one is explicit.
func (a *App) askAcceptSide(path string, side git.Side) {
	if a.busy.Peek() {
		return
	}
	// Labels come from the loaded detail when it matches, else from
	// the Conflicts list row.
	detail := a.mergeDetail
	if detail.Path != path {
		for _, c := range a.conflictList.Peek() {
			if c.Path == path {
				detail = c
				break
			}
		}
	}
	a.acceptPath = path
	a.acceptSide = side
	a.acceptDetail = detail
	a.acceptOpen.Set(true)
}

func (a *App) doAcceptSide() {
	path, side := a.acceptPath, a.acceptSide
	repo := a.repo
	a.acceptOpen.Set(false)
	a.closeEditorTab("merge:" + path)
	a.conflictsOpen.Set(false)
	a.runOp("Accepting side", writeTimeout, func(ctx context.Context) (opResult, error) {
		if err := repo.AcceptSide(ctx, path, side); err != nil {
			return opResult{}, err
		}
		return opResult{status: "Resolved " + path,
			after: func(err error) bool {
				if err == nil {
					a.advanceAfterResolve(path)
				}
				return false
			}}, nil
	})
}

// mergeDialogs renders the Conflicts list, the three-pane editor,
// and the two confirms (apply-with-markers, accept-side).
func (a *App) mergeDialogs() {
	a.conflictsDialog()
	ui.AlertDialog(a.mergeApplyOpen,
		func() string {
			return fmt.Sprintf("Apply with %d unresolved conflict(s)?", a.unresolved())
		},
		func() string {
			return "The result still contains conflict markers. Applying writes it as-is and marks " +
				a.mergeDetail.Path + " resolved; the markers become part of the file."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Apply Anyway", Destructive: true,
			OnClick: func() { a.doApplyMerge(true) }})
	ui.AlertDialog(a.acceptOpen,
		func() string {
			winner, _ := a.acceptLabels()
			return fmt.Sprintf("Accept %s for %s?", winner, a.acceptPath)
		},
		func() string {
			_, loser := a.acceptLabels()
			return "The whole file becomes that side and is marked resolved. " +
				"The other side (" + loser + ") is discarded for this file."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Accept", Destructive: true, OnClick: a.doAcceptSide})
}

// acceptLabels is (winning side, losing side) for the confirm.
func (a *App) acceptLabels() (string, string) {
	if a.acceptSide == git.SideTheirs {
		return a.acceptDetail.TheirsLabel, a.acceptDetail.OursLabel
	}
	return a.acceptDetail.OursLabel, a.acceptDetail.TheirsLabel
}

func (a *App) conflictsDialog() {
	ui.Dialog(a.conflictsOpen, func(panel ui.Element) {
		panel.Style(s.Width(760))
		ui.Text(a.lt("Conflicts")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			return fmt.Sprintf("%d conflicted file(s). Merge… opens the three-pane editor; "+
				"Accept takes one side whole.", len(a.conflictList.Get()))
		}).Style(s.FontSize(12), muted)
		ui.List(a.conflictList, func(c git.Conflict) string { return c.Path },
			func(c git.Conflict, _ ui.ListRow) {
				ui.Row().Style(s.Height(30), s.Padding(0, 4), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(c.Path).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(c.Kind()).Style(s.FontSize(11), muted, oneLine)
					ui.Button(a.L("Accept Yours")).Key("accept-ours-" + c.Path).
						Label("Accept Yours " + c.Path).
						OnClick(func() { a.askAcceptSide(c.Path, git.SideOurs) })
					ui.Button(a.L("Accept Theirs")).Key("accept-theirs-" + c.Path).
						Label("Accept Theirs " + c.Path).
						OnClick(func() { a.askAcceptSide(c.Path, git.SideTheirs) })
					ui.Button(a.L("External Merge")).Key("ext-merge-" + c.Path).
						Label("External merge tool " + c.Path).
						Disabled(func() bool { return a.busy.Get() }).
						OnClick(func() { a.doExternalMerge(c.Path) })
					ui.PrimaryButton(a.L("Merge…")).Key("merge-" + c.Path).
						Label("Merge " + c.Path).
						OnClick(func() { a.openMerge(c.Path) })
				})
			}).RowHeight(30).Label("Conflicted files").
			Style(s.Height(240), s.Width(s.Fill))
		ui.Show(func() bool { return len(a.resolvedList.Get()) > 0 }, func() {
			ui.Text(a.lt("Resolved in this session — Revert Resolution makes a file conflicted again")).
				Style(s.FontSize(11), muted, oneLine)
			ui.List(a.resolvedList, func(p string) string { return p },
				func(p string, _ ui.ListRow) {
					ui.Row().Style(s.Height(28), s.Padding(0, 4), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(p).Style(s.FontSize(12), oneLine, s.Grow(1))
						ui.Button(a.L("Revert Resolution…")).Key("revert-resolution-" + p).
							Label("Revert resolution of " + p).
							Disabled(func() bool { return a.busy.Get() }).
							OnClick(func() { a.askRevertResolution(p) })
					})
				}).RowHeight(28).Label("Resolved files").
				Style(s.Height(84), s.Width(s.Fill))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Apply Non-Conflicting Changes")).Key("conflicts-apply-nonconflicting").
				Label("Apply non-conflicting changes").
				Disabled(func() bool { return a.busy.Get() }).
				OnClick(a.doApplyNonConflicting)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Close")).Key("conflicts-close").
				OnClick(func() { a.conflictsOpen.Set(false) })
		})
	})
}

// mergePanel is the three-pane merge editor tab. For a conflict
// that cannot be text-edited it shows the reason and the side
// choices instead of panes. Cancel closes the tab and writes
// nothing.
func (a *App) mergePanel() {
	ui.Column().Style(fill, s.Padding(8), s.Gap(6),
		s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), barWrap).Children(func() {
			ui.Text(func() string { return "Merge: " + a.mergeDetail.Path }).
				Style(s.FontSize(14), s.FontWeight(s.Bold), oneLine, s.Grow(1), shrinky)
			ui.Text(func() string {
				_ = a.mergeCenter.Version() // follow center edits
				_ = a.mergeRev.Get()
				switch n := a.unresolved(); {
				case !a.mergeDetail.Editable():
					return a.mergeDetail.Kind()
				case n < 0:
					return "conflict markers are malformed"
				case n == 0:
					return "all conflicts resolved"
				default:
					return fmt.Sprintf("%d unresolved conflict(s) — chunk %d",
						n, min(a.mergeChunk.Get()+1, n))
				}
			}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent), oneLine)
		})
		ui.Show(func() bool { _ = a.mergeRev.Get(); return a.mergeDetail.Editable() }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), barWrap).Children(func() {
				ui.Button(a.L("↑ Previous Conflict")).Style(shrinky).Key("merge-prev").
					Disabled(func() bool { return a.unresolved() <= 0 }).
					OnClick(func() { a.scrollToChunk(a.mergeChunk.Peek() - 1) })
				ui.Button(a.L("↓ Next Conflict")).Key("merge-next").
					Disabled(func() bool { return a.unresolved() <= 0 }).
					OnClick(func() { a.scrollToChunk(a.mergeChunk.Peek() + 1) })
				ui.Box().Style(s.Grow(1))
				ui.Button(a.L("Accept Left Chunk")).Key("merge-accept-left").
					Disabled(func() bool { return a.unresolved() <= 0 }).
					OnClick(func() { a.acceptChunk(git.AcceptOurs) })
				ui.Button(a.L("Accept Both")).Key("merge-accept-both").
					Disabled(func() bool { return a.unresolved() <= 0 }).
					OnClick(func() { a.acceptChunk(git.AcceptBoth) })
				ui.Button(a.L("Accept Right Chunk")).Key("merge-accept-right").
					Disabled(func() bool { return a.unresolved() <= 0 }).
					OnClick(func() { a.acceptChunk(git.AcceptTheirs) })
			})
			ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.Gap(6), s.Align(s.Stretch)).Children(func() {
				a.mergePane(func() string { _ = a.mergeRev.Get(); return "Left — " + a.mergeDetail.OursLabel }, a.mergeLeft, "merge-left")
				a.mergePane(func() string { return "Result (editable)" }, a.mergeCenter, "merge-center")
				a.mergePane(func() string { _ = a.mergeRev.Get(); return "Right — " + a.mergeDetail.TheirsLabel }, a.mergeRight, "merge-right")
			})
		}, func() {
			ui.Text(func() string { return a.mergeBlockedReason() }).
				Style(s.FontSize(12), muted)
			ui.Box().Style(s.Grow(1))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), barWrap).Children(func() {
			ui.Button(a.L("Accept Yours (whole file)")).Style(shrinky).Key("merge-accept-yours").
				Label(func() string { _ = a.mergeRev.Get(); return "Accept Yours " + a.mergeDetail.Path }).
				OnClick(func() { a.askAcceptSide(a.mergeDetail.Path, git.SideOurs) })
			ui.Button(a.L("Accept Theirs (whole file)")).Key("merge-accept-theirs").
				Label(func() string { _ = a.mergeRev.Get(); return "Accept Theirs " + a.mergeDetail.Path }).
				OnClick(func() { a.askAcceptSide(a.mergeDetail.Path, git.SideTheirs) })
			ui.Button(a.L("Next Conflict File")).Key("merge-next-file").
				Label("Open the next conflicted file without resolving this one").
				Disabled(func() bool {
					return a.busy.Get() || len(a.conflictPaths()) < 2
				}).
				OnClick(a.openNextConflictFile)
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Cancel")).Key("merge-cancel").
				OnClick(func() { a.closeEditorTab("merge:" + a.mergeDetail.Path) })
			ui.PrimaryButton(a.L("Apply")).Key("merge-apply").
				Disabled(func() bool {
					_ = a.mergeCenter.Version()
					return !a.mergeDetail.Editable() || a.unresolved() < 0
				}).
				OnClick(a.applyMerge)
		})
	})
}

func (a *App) mergePane(title func() string, state *editor.State, key string) {
	ui.Column().Style(s.Grow(1), s.Height(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(title).Style(s.FontSize(11), s.FontWeight(s.Bold), muted, oneLine)
		editor.View(state).Key(key).Label(title).
			Style(s.Grow(1), s.Width(s.Fill),
				s.BorderColor(s.Palette.Border), s.BorderWidth(1))
	})
}

// mergeBlockedReason says why this conflict has no text editor and
// what to do instead — never a silent dead end.
func (a *App) mergeBlockedReason() string {
	d := a.mergeDetail
	switch {
	case d.TooLarge():
		return fmt.Sprintf("%s is larger than %d MB on a side — too large for the merge editor. "+
			"Accept Yours or Accept Theirs below, or resolve it in your editor and mark it resolved in Changes.",
			d.Path, git.MaxMergeBytes>>20)
	case d.Binary():
		return d.Path + " is binary (or a symlink/submodule) — there is no text to merge. " +
			"Accept Yours (" + d.OursLabel + ") or Accept Theirs (" + d.TheirsLabel + ") below."
	case !d.HasWork:
		return d.Path + " is missing from the working tree, so there is no result to edit. " +
			"Accept Yours (" + d.OursLabel + ") or Accept Theirs (" + d.TheirsLabel + ") below."
	case !d.Ours.Present:
		return d.Path + " was deleted by " + d.OursLabel + " and modified by " + d.TheirsLabel +
			". Accept Theirs keeps the modified file; Accept Yours accepts the deletion."
	case !d.Theirs.Present:
		return d.Path + " was modified by " + d.OursLabel + " and deleted by " + d.TheirsLabel +
			". Accept Yours keeps the modified file; Accept Theirs accepts the deletion."
	default:
		return d.Path + " cannot be opened in the merge editor. Accept a side below."
	}
}
