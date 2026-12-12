// Package mainpage is Headlane's main window: the Rebased-shaped Git
// main page (top bar, activity rail, Commit panel, project tree, Log
// table, Changes outline, commit details, diff, draggable splits).
//
// Scaffold state: data is still the spike's fake commits. Wiring it to
// internal/git against a real repository is the next step; the layout
// and operations follow Rebased, which is the product definition.
package mainpage

import (
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type commit struct {
	id      int
	hash    string
	subject string
	author  string
	date    string
}

type App struct {
	commits []commit

	sort     *ui.Signal[ui.SortOrder]
	selected *ui.Signal[int] // commit id

	leftW     *ui.Signal[float32]
	leftSplit *ui.Signal[float32]
	rightPct  *ui.Signal[float32]
	detailPct *ui.Signal[float32] // Changes over details; Rebased 0.7

	checked []*ui.Signal[bool]
	msg     *ui.Signal[string]
	leaf    *ui.Signal[string]

	diff *editor.DiffState
}

var changeFiles = []string{
	"internal/git/log.go", "internal/git/status.go", "ui/main.go",
	"ui/panels/commit.go", "README.md", "go.mod",
}

func NewApp() *App {
	a := &App{
		sort:      ui.NewSignal(ui.SortOrder{}),
		selected:  ui.NewSignal(0),
		leftW:     ui.NewSignal[float32](430),
		leftSplit: ui.NewSignal[float32](54),
		rightPct:  ui.NewSignal[float32](60),
		detailPct: ui.NewSignal[float32](70),
		msg:       ui.NewSignal(""),
		leaf:      ui.NewSignal("example/ui/main.go"),
	}
	for _, on := range []bool{true, true, true, false, true, false} {
		a.checked = append(a.checked, ui.NewSignal(on))
	}
	a.commits = fakeCommits(10000)
	old := "package git\n\nfunc Log(limit int) []Commit {\n\treturn run(\"log\", \"--oneline\")\n}\n"
	neu := "package git\n\nfunc Log(limit int) []Commit {\n\targs := []string{\"log\", \"--format=%H%x00%s\"}\n\tif limit > 0 {\n\t\targs = append(args, fmt.Sprintf(\"-%d\", limit))\n\t}\n\treturn run(args...)\n}\n"
	ob, nb := editor.NewBuffer(old), editor.NewBuffer(neu)
	if lang := editor.LanguageForText("log.go", neu); lang != nil {
		ob.SetLanguage(lang)
		nb.SetLanguage(lang)
	}
	a.diff = &editor.DiffState{Old: ob, New: nb, Layout: editor.DiffUnified}
	return a
}

func fakeCommits(n int) []commit {
	subjects := []string{
		"feat(log): virtualize commit table", "fix(commit): keep selection after refresh",
		"refactor(git): parse status in one pass", "feat(diff): word-level inline highlight",
		"fix(tree): show modified badge on files", "chore: bump dependencies",
		"feat(stash): group by directory", "fix(merge): preserve conflict markers",
	}
	authors := []string{"alice", "bob", "carol", "dave"}
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	out := make([]commit, n)
	for i := range out {
		out[i] = commit{
			id:      i,
			hash:    fmt.Sprintf("%07x", 0xa000000+i*7919),
			subject: fmt.Sprintf("%s (#%d)", subjects[i%len(subjects)], n-i),
			author:  authors[i%len(authors)],
			date:    base.Add(-time.Duration(i) * 37 * time.Minute).Format("2006-01-02 15:04"),
		}
	}
	return out
}

// sorted returns commits in header-sort order. MyGo reports the sort;
// the app owns the data order.
func (a *App) sorted() []commit {
	order := a.sort.Get()
	if order.Column == "" {
		return a.commits
	}
	rows := slices.Clone(a.commits)
	key := func(c commit) string {
		switch order.Column {
		case "Author":
			return c.author
		case "Date":
			return c.date
		default:
			return c.subject
		}
	}
	slices.SortStableFunc(rows, func(x, y commit) int {
		d := strings.Compare(key(x), key(y))
		if order.Descending {
			return -d
		}
		return d
	})
	return rows
}

func (a *App) current() commit {
	id := a.selected.Get()
	if id < 0 || id >= len(a.commits) {
		return commit{subject: "Select a commit to view Changes"}
	}
	return a.commits[id]
}

var (
	fill    = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	muted   = s.TextColor(s.Palette.TextMuted)
	oneLine = s.SingleLine(true)
)

func (a *App) View() {
	ui.Current().SetTheme(ui.DarkTheme())
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		a.topBar()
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

func (a *App) topBar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(42), s.Padding(0, 10), s.Gap(8), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Button("example ▾").Key("project").Label("Project example")
		ui.Button("↙").Key("update").Label("Update Project")
		ui.Button("↗").Key("push").Label("Push")
		ui.Button("⎇ main ▾").Key("branch").Label("Branch main")
		ui.Text("Headlane · fake data").Style(s.FontSize(12), muted)
		ui.Box().Style(s.Grow(1))
		ui.Button("⌕").Key("search").Label("Search")
		ui.Button("⚙").Key("settings").Label("Settings")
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
		panelHeader("Commit", "◧", "↻", "+", "▾", "—")
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 8), s.Height(28), s.Align(s.Center)).Children(func() {
			ui.Textf("Changes  %d files", len(changeFiles)).Style(s.FontSize(12), s.FontWeight(s.Bold))
			ui.Box().Style(s.Grow(1))
			ui.Text("6 modified").Style(s.FontSize(11), muted)
		})
		ui.List(changeFiles, func(f string) string { return f }, func(f string, _ ui.ListRow) {
			i := slices.Index(changeFiles, f)
			ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Checkbox(a.checked[i], "").Label("Stage " + f)
				ui.Text(f).Style(s.FontSize(12), oneLine, s.Grow(1))
				ui.Text("M").Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(s.Palette.Accent))
			})
		}).RowHeight(24).Label("Changed files").Style(s.Height(150), s.Width(s.Fill))
		ui.Text("Unversioned Files").Style(s.FontSize(12), muted, s.Padding(0, 8))
		ui.TextArea(a.msg).Placeholder("Commit message").Label("Commit message").
			Style(s.Height(72), s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.PrimaryButton("Commit").Key("commit")
			ui.Button("Commit and Push…").Key("commit-push")
			ui.Box().Style(s.Grow(1))
			ui.Button("⚙").Key("commit-gear").Label("Commit options")
		})
	})
}

type treeNode struct {
	path string
	kids []treeNode
}

func (a *App) projectTree() {
	roots := []treeNode{
		{"example", []treeNode{
			{"example/internal", []treeNode{
				{"example/internal/git", []treeNode{
					{"example/internal/git/log.go", nil},
					{"example/internal/git/status.go", nil},
				}},
			}},
			{"example/ui", []treeNode{
				{"example/ui/main.go", nil},
				{"example/ui/panels", []treeNode{
					{"example/ui/panels/commit.go", nil},
				}},
			}},
			{"example/README.md", nil},
			{"example/go.mod", nil},
		}},
	}
	badges := map[string]string{
		"example/internal/git/log.go":    "M",
		"example/internal/git/status.go": "M",
		"example/ui/main.go":             "M",
		"example/ui/panels/commit.go":    "M",
		"example/README.md":              "M↓",
	}
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		panelHeader("Project", "+", "◎", "▾", "⋮", "—")
		ui.Tree(roots, func(n treeNode) string { return n.path }, func(n treeNode) []treeNode { return n.kids },
			func(n treeNode, _ ui.TreeRow) {
				label := n.path[strings.LastIndexByte(n.path, '/')+1:]
				if badge := badges[n.path]; badge != "" {
					label += "   " + badge
				}
				ui.Text(label).Style(s.FontSize(12), oneLine)
			}).Select(a.leaf).
			Expanded(ui.NewSet("example", "example/internal", "example/ui")).
			Label("Project files").Style(s.Grow(1), s.Width(s.Fill))
	})
}

func (a *App) logPanel() {
	rows := ui.NewMemoFunc(a.sorted, nil)
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text("Log").Style(s.FontSize(12), s.FontWeight(s.Bold))
			ui.Text("Branch: main  User: all  Date: all").Style(s.FontSize(12), muted, oneLine)
			ui.Box().Style(s.Grow(1))
			ui.Textf("%d commits", len(a.commits)).Style(s.FontSize(12), muted)
			ui.Button("↻").Key("log-refresh").Label("Refresh log")
		})
		cols := []ui.TableColumn{
			{Title: "Graph", Width: 56, Fixed: true},
			{Title: "Description", Sortable: true},
			{Title: "Author", Width: 110, Sortable: true},
			{Title: "Date", Width: 130, Sortable: true},
		}
		ui.Table(rows, func(c commit) int { return c.id }, cols, func(c commit, col int) {
			switch col {
			case 0:
				// Character placeholder; the real branch graph is Canvas work.
				graph := "●─"
				if c.id%7 == 3 {
					graph = "●─╮"
				} else if c.id%7 == 4 {
					graph = "│ ●"
				}
				ui.Text(graph).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Accent), oneLine)
			case 1:
				label := c.subject
				if c.id == 0 {
					label = "main  " + label
				}
				ui.Text(label).Style(s.FontSize(12), oneLine)
			case 2:
				ui.Text(c.author).Style(s.FontSize(12), oneLine)
			case 3:
				ui.Text(c.date).Style(s.FontSize(12), muted, oneLine)
			}
		}).Sort(a.sort).Select(a.selected).RowHeight(24).
			RowLabel(func(c commit) string { return c.subject }).
			Label("Commit log").Style(s.Grow(1), s.Width(s.Fill))
	})
}

var outlineChildren = map[string][]string{
	"internal": {"internal/git/log.go", "internal/git/status.go"},
	"ui":       {"ui/main.go", "ui/panels/commit.go"},
}

func (a *App) inspector() {
	ui.SplitVerticalPercent(a.detailPct, a.changesOutline, a.detailsAndDiff).Style(fill)
}

func (a *App) changesOutline() {
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 0, 1)).Children(func() {
		panelHeader("Changes", "◧", "↩", "▾")
		cols := []ui.TableColumn{{Title: "Name"}, {Title: "±", Width: 70, Align: s.End}}
		children := func(item string) []string { return outlineChildren[item] }
		ui.OutlineTable([]string{"internal", "ui", "README.md", "go.mod"},
			func(item string) string { return item }, children, cols,
			func(item string, col int) {
				if col == 0 {
					ui.Text(item[strings.LastIndexByte(item, '/')+1:]).Style(s.FontSize(12), oneLine)
				} else if children(item) == nil {
					ui.Text("+12 −3").Style(s.FontSize(11), muted, oneLine)
				}
			}).Select(ui.NewSignal("")).
			Expanded(ui.NewSet("internal", "ui")).
			Label("Changed files").Style(s.Grow(1), s.Width(s.Fill))
	})
}

func (a *App) detailsAndDiff() {
	ui.Column().Style(fill, s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 1)).Children(func() {
		panelHeader("Commit Details")
		ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(3)).Children(func() {
			ui.Text(func() string { return a.current().subject }).
				Style(s.FontSize(13), s.FontWeight(s.Bold), oneLine)
			ui.Text(func() string {
				c := a.current()
				return fmt.Sprintf("%s  ·  %s  ·  %s", c.hash, c.author, c.date)
			}).Style(s.FontSize(11), muted, oneLine)
			ui.Text("internal/git/log.go  +12 −3").Style(s.FontSize(11), muted, oneLine)
		})
		editor.DiffView(a.diff).Label("Diff").Style(s.Grow(1), s.Width(s.Fill))
	})
}

func (a *App) statusBar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 10), s.Gap(14), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Text("⎇ main").Style(s.FontSize(11))
		ui.Text("6 modified").Style(s.FontSize(11), muted)
		ui.Text(func() string {
			return fmt.Sprintf("selected commit %d / %d", a.selected.Get()+1, len(a.commits))
		}).Style(s.FontSize(11), muted)
		ui.Box().Style(s.Grow(1))
		ui.Text(func() string { return "example · HEAD " + a.current().hash }).
			Style(s.FontSize(11), muted, oneLine)
	})
}
