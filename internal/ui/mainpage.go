// Package mainpage is Headlane's main window: the Rebased-shaped Git
// main page (top bar, activity rail, Commit panel, project tree, Log
// table, Changes outline, commit details, diff, draggable splits),
// wired to internal/git against a real local repository.
//
// This step is read-only: it opens a repository and shows its real
// Log, branches state, working-tree changes, project files, and the
// selected commit's files and diff. Commit/stage/push operations are
// not wired yet, so those controls are disabled rather than fake.
// The layout and operations follow Rebased, which is the product
// definition; nothing here invents a different interaction.
package mainpage

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// loadTimeout bounds one batch of git calls so a hung git (credential
// prompt, dead network filesystem) surfaces as an error, not a freeze.
const loadTimeout = 30 * time.Second

type App struct {
	dir  string // repository path as given on the command line
	repo *git.Repo

	// Signals the view binds to. Data loads run synchronously on the
	// UI goroutine (initial load, refresh click, selection watch), so
	// plain fields below need no locking.
	errMsg      *ui.Signal[string]
	project     *ui.Signal[string]
	branchLabel *ui.Signal[string]
	headShort   *ui.Signal[string]
	rootPath    *ui.Signal[string]
	commits     *ui.Signal[[]git.Commit]
	tracked     *ui.Signal[[]git.Change] // Changes list (tracked)
	untracked   *ui.Signal[[]git.Change] // Unversioned Files list
	treeRoots   *ui.Signal[[]treeNode]
	outline     *ui.Signal[[]outlineNode]
	outlineOpen *ui.Set[string] // expanded outline directories
	detailLine  *ui.Signal[string]

	badges      map[string]string // path -> status badge letter
	checked     map[string]*ui.Signal[bool]
	commitFiles []git.FileChange // files of the selected commit

	sort         *ui.Signal[ui.SortOrder]
	selected     *ui.Signal[string] // selected commit hash
	selectedFile *ui.Signal[string] // selected file in the Changes outline

	leftW     *ui.Signal[float32]
	leftSplit *ui.Signal[float32]
	rightPct  *ui.Signal[float32]
	detailPct *ui.Signal[float32] // Changes over details; Rebased 0.7

	msg  *ui.Signal[string]
	leaf *ui.Signal[string]

	diff *editor.DiffState
}

// NewApp opens the repository at dir (a working tree or any directory
// inside one) and loads its data. A failure to open — not a git
// repository, git missing — is kept as an error message for the view;
// the app still starts and shows it instead of crashing or falling
// back to fake data.
func NewApp(dir string) *App {
	a := &App{
		dir:          dir,
		errMsg:       ui.NewSignal(""),
		project:      ui.NewSignal(projectName(dir)),
		branchLabel:  ui.NewSignal(""),
		headShort:    ui.NewSignal(""),
		rootPath:     ui.NewSignal(dir),
		commits:      ui.NewSignalFunc[[]git.Commit](nil, nil),
		tracked:      ui.NewSignalFunc[[]git.Change](nil, nil),
		untracked:    ui.NewSignalFunc[[]git.Change](nil, nil),
		treeRoots:    ui.NewSignalFunc[[]treeNode](nil, nil),
		outline:      ui.NewSignalFunc[[]outlineNode](nil, nil),
		outlineOpen:  ui.NewSet[string](),
		detailLine:   ui.NewSignal(""),
		badges:       map[string]string{},
		checked:      map[string]*ui.Signal[bool]{},
		sort:         ui.NewSignal(ui.SortOrder{}),
		selected:     ui.NewSignal(""),
		selectedFile: ui.NewSignal(""),
		leftW:        ui.NewSignal[float32](430),
		leftSplit:    ui.NewSignal[float32](54),
		rightPct:     ui.NewSignal[float32](60),
		detailPct:    ui.NewSignal[float32](70),
		msg:          ui.NewSignal(""),
		leaf:         ui.NewSignal(""),
		diff: &editor.DiffState{
			Old: editor.NewBuffer(""), New: editor.NewBuffer(""),
			Layout: editor.DiffUnified,
		},
	}
	a.load()
	return a
}

func projectName(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	return filepath.Base(abs)
}

// load (re)reads the repository: HEAD/branch, Log, status, tracked
// files. On failure the previous data stays and the error shows in
// the banner; on success the banner clears. Selection survives a
// refresh when the commit is still there.
func (a *App) load() {
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()

	repo, err := git.Open(ctx, a.dir)
	if err != nil {
		a.errMsg.Set(fmt.Sprintf("Cannot open %s: %v", a.dir, err))
		return
	}
	commits, err := repo.Log(ctx, 0)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	changes, err := repo.Status(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	files, err := repo.TrackedFiles(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}

	a.repo = repo
	a.errMsg.Set("")
	a.project.Set(projectName(repo.Root))
	a.rootPath.Set(repo.Root)
	if repo.Branch != "" {
		a.branchLabel.Set(repo.Branch)
	} else if repo.Head != "" {
		a.branchLabel.Set(shortHash(repo.Head) + " (detached)")
	} else {
		a.branchLabel.Set("(no commits)")
	}
	a.headShort.Set(shortHash(repo.Head))
	a.commits.Set(commits)

	var tracked, untracked []git.Change
	a.badges = map[string]string{}
	for _, c := range changes {
		a.badges[c.Path] = string(c.Code())
		if c.Untracked() {
			untracked = append(untracked, c)
		} else {
			tracked = append(tracked, c)
		}
		a.checkedSignal(c.Path).Set(c.Staged())
	}
	a.tracked.Set(tracked)
	a.untracked.Set(untracked)
	a.treeRoots.Set(buildTree(a.project.Peek(), files, untracked))

	if !slices.ContainsFunc(commits, func(c git.Commit) bool {
		return c.Hash == a.selected.Peek()
	}) {
		if len(commits) > 0 {
			a.selected.Set(commits[0].Hash)
		} else {
			a.selected.Set("")
		}
	}
}

func shortHash(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

func (a *App) checkedSignal(path string) *ui.Signal[bool] {
	sig, ok := a.checked[path]
	if !ok {
		sig = ui.NewSignal(false)
		a.checked[path] = sig
	}
	return sig
}

// sorted returns commits in header-sort order. MyGo reports the sort;
// the app owns the data order.
func (a *App) sorted() []git.Commit {
	rows := a.commits.Get()
	order := a.sort.Get()
	if order.Column == "" {
		return rows
	}
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(x, y git.Commit) int {
		var d int
		switch order.Column {
		case "Author":
			d = strings.Compare(x.Author, y.Author)
		case "Date":
			d = x.Date.Compare(y.Date)
		default:
			d = strings.Compare(x.Subject, y.Subject)
		}
		if order.Descending {
			return -d
		}
		return d
	})
	return rows
}

// current is the selected commit, or the zero Commit when none is.
func (a *App) current() git.Commit {
	hash := a.selected.Get()
	for _, c := range a.commits.Get() {
		if c.Hash == hash {
			return c
		}
	}
	return git.Commit{}
}

// loadCommitFiles fills the Changes outline for the selected commit
// and selects its first file, which in turn loads the diff.
func (a *App) loadCommitFiles(hash string) {
	a.commitFiles = nil
	a.outline.Set(nil)
	if a.repo == nil || hash == "" {
		a.selectedFile.Set("")
		return
	}
	commit := a.current()
	if commit.Hash == "" {
		a.selectedFile.Set("")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	files, err := a.repo.CommitFiles(ctx, commit)
	if err != nil {
		a.errMsg.Set(err.Error())
		a.selectedFile.Set("")
		return
	}
	a.commitFiles = files
	a.outline.Set(buildOutline(files))
	// Open every directory so the selected file is visible; the user
	// can collapse from there, as in Rebased's Changes tree.
	var dirs []string
	for _, f := range files {
		parts := strings.Split(f.Path, "/")
		for depth := 1; depth < len(parts); depth++ {
			dirs = append(dirs, strings.Join(parts[:depth], "/"))
		}
	}
	a.outlineOpen.Replace(dirs...)
	if len(files) > 0 {
		a.selectedFile.Set(files[0].Path)
	} else {
		a.selectedFile.Set("")
	}
}

// loadDiff shows the selected file's content before/after the
// selected commit. An added file has an empty old side, a deleted
// file an empty new side; binary content says so instead of
// rendering garbage.
func (a *App) loadDiff() {
	commit := a.current()
	path := a.selectedFile.Peek()
	var file *git.FileChange
	for i := range a.commitFiles {
		if a.commitFiles[i].Path == path {
			file = &a.commitFiles[i]
			break
		}
	}
	if a.repo == nil || commit.Hash == "" || file == nil {
		a.diff.Old.Reset("")
		a.diff.New.Reset("")
		a.detailLine.Set("")
		return
	}
	if file.Binary {
		a.diff.Old.Reset("")
		a.diff.New.Reset("Binary file — no text diff.\n")
		a.detailLine.Set(file.Path + "  binary")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	oldText, newText := "", ""
	if len(commit.Parents) > 0 {
		oldPath := file.Path
		if file.OrigPath != "" {
			oldPath = file.OrigPath
		}
		content, _, err := a.repo.FileAt(ctx, commit.Parents[0], oldPath)
		if err != nil {
			a.errMsg.Set(err.Error())
			return
		}
		oldText = content
	}
	content, _, err := a.repo.FileAt(ctx, commit.Hash, file.Path)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	newText = content

	if len(oldText) > 4<<20 || len(newText) > 4<<20 {
		a.diff.Old.Reset("")
		a.diff.New.Reset("File too large for a text diff.\n")
		a.detailLine.Set(file.Path + "  too large")
		return
	}
	if !utf8.ValidString(oldText) || !utf8.ValidString(newText) ||
		strings.ContainsRune(oldText, 0) || strings.ContainsRune(newText, 0) {
		a.diff.Old.Reset("")
		a.diff.New.Reset("Binary file — no text diff.\n")
		a.detailLine.Set(file.Path + "  binary")
		return
	}
	a.diff.Old.Reset(oldText)
	a.diff.New.Reset(newText)
	if lang := editor.LanguageForText(file.Path, newText); lang != nil {
		a.diff.Old.SetLanguage(lang)
		a.diff.New.SetLanguage(lang)
	}
	a.detailLine.Set(fmt.Sprintf("%s  +%d −%d", file.Path, file.Added, file.Deleted))
}

var (
	fill    = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	muted   = s.TextColor(s.Palette.TextMuted)
	oneLine = s.SingleLine(true)
)

func (a *App) View() {
	ui.Current().SetTheme(ui.DarkTheme())
	// Selection drives the inspector: commit -> its files, file -> diff.
	ui.Watch(func() string { return a.selected.Get() },
		func(hash, _ string) { a.loadCommitFiles(hash) })
	ui.Watch(func() string { return a.selected.Get() + "\x00" + a.selectedFile.Get() },
		func(_, _ string) { a.loadDiff() })
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		a.topBar()
		a.errorBanner()
		ui.Row().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
			a.activityRail()
			ui.Split(a.leftW, a.leftColumn, func() {
				ui.SplitPercent(a.rightPct, a.logPanel, a.inspector).
					Limits(ui.SplitLimits{FirstMin: 360, SecondMin: 300}).Style(fill)
			}).Limits(ui.SplitLimits{FirstMin: 300, FirstMax: 640}).
				Style(s.Grow(1), s.Height(s.Fill))
		})
		a.statusBar()
	})
}

// errorBanner is the empty/error state surface: not a repository,
// empty repository problems, git missing or failing. It never hides
// behind fake data.
func (a *App) errorBanner() {
	ui.Show(func() bool { return a.errMsg.Get() != "" }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center),
			s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border),
			s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(a.errMsg).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
			ui.Box().Style(s.Grow(1))
			ui.Button("Retry").Key("retry").OnClick(a.load)
		})
	})
}

func (a *App) topBar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(42), s.Padding(0, 10), s.Gap(8), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Button(func() string { return a.project.Get() + " ▾" }).Key("project").
			Label(func() string { return "Project " + a.project.Get() })
		ui.Button("↙").Key("update").Label("Update Project").Disabled(true)
		ui.Button("↗").Key("push").Label("Push").Disabled(true)
		ui.Button(func() string { return "⎇ " + a.branchLabel.Get() + " ▾" }).Key("branch").
			Label(func() string { return "Branch " + a.branchLabel.Get() })
		ui.Text(a.rootPath).Style(s.FontSize(12), muted, oneLine)
		ui.Box().Style(s.Grow(1))
		ui.Button("⌕").Key("search").Label("Search").Disabled(true)
		ui.Button("⚙").Key("settings").Label("Settings").Disabled(true)
	})
}

func (a *App) activityRail() {
	ui.Column().Style(s.Width(44), s.Height(s.Fill), s.Padding(8, 0), s.Gap(6), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 1, 0, 0)).Children(func() {
		for _, it := range []struct{ icon, label string }{
			{"☰", "Commit"}, {"▦", "Project"}, {"⎇", "Git"},
		} {
			ui.Button(it.icon).Key("rail-" + it.label).Label(it.label).Style(s.Width(34))
		}
		ui.Box().Style(s.Grow(1))
		ui.Button(">_").Key("rail-terminal").Label("Terminal").Style(s.Width(34))
		ui.Button("⎇").Key("rail-log").Label("Log").Style(s.Width(34))
	})
}

func (a *App) leftColumn() {
	ui.SplitVerticalPercent(a.leftSplit, a.commitPanel, a.projectTree).Style(fill)
}

func panelHeader(title string, tools ...string) {
	ui.Row().Style(s.Width(s.Fill), s.Height(32), s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine)
		ui.Box().Style(s.Grow(1))
		for _, tool := range tools {
			ui.Button(tool).Key(title + "-" + tool).Label(title + " " + tool)
		}
	})
}

func (a *App) commitPanel() {
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(32), s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text("Commit").Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine)
			ui.Box().Style(s.Grow(1))
			ui.Button("◧").Key("Commit-◧").Label("Commit ◧")
			ui.Button("↻").Key("Commit-↻").Label("Refresh changes").OnClick(a.load)
			ui.Button("+").Key("Commit-+").Label("Commit +")
			ui.Button("▾").Key("Commit-▾").Label("Commit ▾")
			ui.Button("—").Key("Commit-—").Label("Commit —")
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 8), s.Height(28), s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("Changes  %d files", len(a.tracked.Get()))
			}).Style(s.FontSize(12), s.FontWeight(s.Bold))
			ui.Box().Style(s.Grow(1))
			ui.Text(func() string {
				return fmt.Sprintf("%d modified", len(a.tracked.Get()))
			}).Style(s.FontSize(11), muted)
		})
		ui.List(a.tracked, func(c git.Change) string { return c.Path },
			func(c git.Change, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
					// Read-only step: the box shows staged state and
					// cannot be toggled until staging is wired.
					ui.Checkbox(a.checkedSignal(c.Path), "").Label("Stage " + c.Path).Disabled(true)
					ui.Text(c.Path).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text(string(c.Code())).Style(s.FontSize(11), s.FontWeight(s.Bold),
						s.TextColor(s.Palette.Accent))
				})
			}).RowHeight(24).Label("Changed files").Style(s.Height(150), s.Width(s.Fill))
		ui.Text(func() string {
			return fmt.Sprintf("Unversioned Files  %d", len(a.untracked.Get()))
		}).Style(s.FontSize(12), muted, s.Padding(0, 8))
		ui.List(a.untracked, func(c git.Change) string { return c.Path },
			func(c git.Change, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Checkbox(a.checkedSignal(c.Path), "").Label("Stage " + c.Path).Disabled(true)
					ui.Text(c.Path).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Text("?").Style(s.FontSize(11), s.FontWeight(s.Bold), muted)
				})
			}).RowHeight(24).Label("Unversioned files").Style(s.Height(72), s.Width(s.Fill))
		ui.TextArea(a.msg).Placeholder("Commit message").Label("Commit message").
			Style(s.Height(72), s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Gap(8), s.Align(s.Center)).Children(func() {
			// Read-only step: committing is not wired yet.
			ui.PrimaryButton("Commit").Key("commit").Disabled(true)
			ui.Button("Commit and Push…").Key("commit-push").Disabled(true)
			ui.Box().Style(s.Grow(1))
			ui.Button("⚙").Key("commit-gear").Label("Commit options").Disabled(true)
		})
	})
}

// treeNode is one project-tree row: the repository root, a directory,
// or a file. Path is repository-relative (the root's is the project
// name) and doubles as the row key.
type treeNode struct {
	path string
	name string
	kids []treeNode
}

// buildTree nests tracked files plus untracked paths under the
// project root, directories before files at each level.
func buildTree(project string, files []string, untracked []git.Change) []treeNode {
	paths := slices.Clone(files)
	for _, c := range untracked {
		if !slices.Contains(paths, c.Path) {
			paths = append(paths, c.Path)
		}
	}
	slices.Sort(paths)
	root := treeNode{path: project, name: project}
	for _, p := range paths {
		insertPath(&root, p)
	}
	sortTree(root.kids)
	return []treeNode{root}
}

func insertPath(parent *treeNode, path string) {
	parts := strings.Split(path, "/")
	node := parent
	for i, part := range parts {
		childPath := strings.Join(parts[:i+1], "/")
		idx := slices.IndexFunc(node.kids, func(n treeNode) bool { return n.path == childPath })
		if idx < 0 {
			node.kids = append(node.kids, treeNode{path: childPath, name: part})
			idx = len(node.kids) - 1
		}
		node = &node.kids[idx]
	}
}

func sortTree(nodes []treeNode) {
	slices.SortStableFunc(nodes, func(x, y treeNode) int {
		xDir, yDir := len(x.kids) > 0, len(y.kids) > 0
		if xDir != yDir {
			if xDir {
				return -1
			}
			return 1
		}
		return strings.Compare(x.name, y.name)
	})
	for i := range nodes {
		sortTree(nodes[i].kids)
	}
}

func (a *App) projectTree() {
	expanded := []string{a.project.Peek()}
	if roots := a.treeRoots.Peek(); len(roots) > 0 {
		for _, kid := range roots[0].kids {
			if len(kid.kids) > 0 {
				expanded = append(expanded, kid.path)
			}
		}
	}
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		panelHeader("Project", "+", "◎", "▾", "⋮", "—")
		ui.Tree(a.treeRoots, func(n treeNode) string { return n.path },
			func(n treeNode) []treeNode { return n.kids },
			func(n treeNode, _ ui.TreeRow) {
				label := n.name
				if badge := a.badges[n.path]; badge != "" {
					label += "   " + badge
				}
				ui.Text(label).Style(s.FontSize(12), oneLine)
			}).Select(a.leaf).
			Expanded(ui.NewSet(expanded...)).
			Label("Project files").Style(s.Grow(1), s.Width(s.Fill))
	})
}

func (a *App) logPanel() {
	rows := ui.NewMemoFunc(a.sorted, nil)
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text("Log").Style(s.FontSize(12), s.FontWeight(s.Bold))
			ui.Text(func() string {
				return "Branch: " + a.branchLabel.Get() + "  User: all  Date: all"
			}).Style(s.FontSize(12), muted, oneLine)
			ui.Box().Style(s.Grow(1))
			ui.Text(func() string {
				return fmt.Sprintf("%d commits", len(a.commits.Get()))
			}).Style(s.FontSize(12), muted)
			ui.Button("↻").Key("log-refresh").Label("Refresh log").OnClick(a.load)
		})
		ui.Show(func() bool {
			return a.repo != nil && len(a.commits.Get()) == 0
		}, func() {
			ui.Text("No commits yet").Style(s.FontSize(12), muted, s.Padding(8, 10))
		})
		cols := []ui.TableColumn{
			{Title: "Graph", Width: 56, Fixed: true},
			{Title: "Description", Sortable: true},
			{Title: "Author", Width: 110, Sortable: true},
			{Title: "Date", Width: 130, Sortable: true},
		}
		ui.Table(rows, func(c git.Commit) string { return c.Hash }, cols,
			func(c git.Commit, col int) {
				switch col {
				case 0:
					// Character placeholder; the real branch graph is
					// Canvas work. Merge/root shape is real, lanes are not.
					graph := "●─"
					if len(c.Parents) > 1 {
						graph = "●─╮"
					} else if len(c.Parents) == 0 {
						graph = "●"
					}
					ui.Text(graph).Style(s.Font("monospace"), s.FontSize(12),
						s.TextColor(s.Palette.Accent), oneLine)
				case 1:
					ui.Text(description(c)).Style(s.FontSize(12), oneLine)
				case 2:
					ui.Text(c.Author).Style(s.FontSize(12), oneLine)
				case 3:
					ui.Text(c.Date.Local().Format("2006-01-02 15:04")).
						Style(s.FontSize(12), muted, oneLine)
				}
			}).Sort(a.sort).Select(a.selected).RowHeight(24).
			RowLabel(func(c git.Commit) string { return c.Subject }).
			Label("Commit log").Style(s.Grow(1), s.Width(s.Fill))
	})
}

// description prefixes the subject with branch/tag labels from git's
// decoration, the way the Log shows where branches point.
func description(c git.Commit) string {
	var labels []string
	for _, ref := range strings.Split(c.Refs, ", ") {
		ref = strings.TrimPrefix(ref, "HEAD -> ")
		if ref == "" || ref == "HEAD" {
			continue
		}
		labels = append(labels, ref)
	}
	if len(labels) == 0 {
		return c.Subject
	}
	return strings.Join(labels, "  ") + "  " + c.Subject
}

// outlineNode is one Changes-outline row: a directory grouping the
// selected commit's files, or a file with its line counts.
type outlineNode struct {
	path string
	name string
	file *git.FileChange // nil for directories
	kids []outlineNode
}

func buildOutline(files []git.FileChange) []outlineNode {
	var roots []outlineNode
	for i := range files {
		parts := strings.Split(files[i].Path, "/")
		nodes := &roots
		for depth, part := range parts {
			path := strings.Join(parts[:depth+1], "/")
			idx := slices.IndexFunc(*nodes, func(n outlineNode) bool { return n.path == path })
			if idx < 0 {
				*nodes = append(*nodes, outlineNode{path: path, name: part})
				idx = len(*nodes) - 1
			}
			if depth == len(parts)-1 {
				(*nodes)[idx].file = &files[i]
			}
			nodes = &(*nodes)[idx].kids
		}
	}
	return roots
}

func (a *App) inspector() {
	ui.SplitVerticalPercent(a.detailPct, a.changesOutline, a.detailsAndDiff).Style(fill)
}

func (a *App) changesOutline() {
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 0, 1)).Children(func() {
		panelHeader("Changes", "◧", "↩", "▾")
		cols := []ui.TableColumn{{Title: "Name"}, {Title: "±", Width: 70, Align: s.End}}
		ui.OutlineTable(a.outline, func(n outlineNode) string { return n.path },
			func(n outlineNode) []outlineNode { return n.kids }, cols,
			func(n outlineNode, col int) {
				if col == 0 {
					ui.Text(n.name).Style(s.FontSize(12), oneLine)
				} else if n.file != nil {
					if n.file.Binary {
						ui.Text("binary").Style(s.FontSize(11), muted, oneLine)
					} else {
						ui.Textf("+%d −%d", n.file.Added, n.file.Deleted).
							Style(s.FontSize(11), muted, oneLine)
					}
				}
			}).Select(a.selectedFile).
			Expanded(a.outlineOpen).
			Label("Changed files").Style(s.Grow(1), s.Width(s.Fill))
	})
}

func (a *App) detailsAndDiff() {
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 1)).Children(func() {
		panelHeader("Commit Details")
		ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(3)).Children(func() {
			ui.Text(func() string {
				if c := a.current(); c.Hash != "" {
					return c.Subject
				}
				return "Select a commit to view Changes"
			}).Style(s.FontSize(13), s.FontWeight(s.Bold), oneLine)
			ui.Text(func() string {
				c := a.current()
				if c.Hash == "" {
					return ""
				}
				return fmt.Sprintf("%s  ·  %s  ·  %s", c.Short, c.Author,
					c.Date.Local().Format("2006-01-02 15:04"))
			}).Style(s.FontSize(11), muted, oneLine)
			ui.Show(func() bool { return a.current().Body != "" }, func() {
				ui.Text(func() string { return a.current().Body }).
					Style(s.FontSize(11), muted)
			})
			ui.Text(a.detailLine).Style(s.FontSize(11), muted, oneLine)
		})
		editor.DiffView(a.diff).Label("Diff").Style(s.Grow(1), s.Width(s.Fill))
	})
}

func (a *App) statusBar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 10), s.Gap(14), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Text(func() string { return "⎇ " + a.branchLabel.Get() }).Style(s.FontSize(11))
		ui.Text(func() string {
			return fmt.Sprintf("%d modified", len(a.tracked.Get()))
		}).Style(s.FontSize(11), muted)
		ui.Text(func() string {
			commits := a.commits.Get()
			for i, c := range commits {
				if c.Hash == a.selected.Get() {
					return fmt.Sprintf("selected commit %d / %d", i+1, len(commits))
				}
			}
			return fmt.Sprintf("%d commits", len(commits))
		}).Style(s.FontSize(11), muted)
		ui.Box().Style(s.Grow(1))
		ui.Text(func() string {
			if a.headShort.Get() == "" {
				return a.project.Get()
			}
			return a.project.Get() + " · HEAD " + a.headShort.Get()
		}).Style(s.FontSize(11), muted, oneLine)
	})
}
