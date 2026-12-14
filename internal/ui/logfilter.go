package mainpage

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The Log toolbar filters, IntelliJ/Rebased shape: a Branch filter
// (commits reachable from that branch), a User filter, a Date
// filter, and text search over subject, body, author and hash.
// Filtering searches the full history through git (SearchLog), not
// just the loaded Log page — a match older than the page is found,
// as in IntelliJ. While any filter is active the Graph column draws nodes only:
// lanes computed over the full history would connect rows that are
// no longer adjacent, and lanes recomputed over the filtered subset
// would pretend hidden commits do not exist. That is the same
// honesty rule as a sort order that puts parents above children.
// Clearing every filter restores the full Log and its lanes.

// Filter sentinels. Branch and author names cannot contain spaces
// in a way that collides here: git ref names forbid spaces, and an
// author literally named "All users" would be indistinguishable —
// accepted, as IntelliJ's own "All" entries have the same shape.
const (
	allBranches = "All branches"
	allUsers    = "All users"
	allDates    = "All dates"
)

var dateFilterOptions = []string{
	allDates, "Last 7 days", "Last 30 days", "Last 90 days", "Last year",
}

// logFilterActive reports whether any Log filter is narrowing the
// list; it decides the nodes-only graph and the result count.
func (a *App) logFilterActive() bool {
	return strings.TrimSpace(a.logQuery.Get()) != "" ||
		a.logBranch.Get() != allBranches ||
		a.logAuthor.Get() != allUsers ||
		a.logDate.Get() != allDates ||
		strings.TrimSpace(a.logRange.Get()) != "" ||
		strings.TrimSpace(a.logPath.Get()) != ""
}

func (a *App) clearLogFilter() {
	a.logQuery.Set("")
	a.logRegex.Set(false)
	a.logCase.Set(false)
	a.logBranch.Set(allBranches)
	a.logAuthor.Set(allUsers)
	a.logDate.Set(allDates)
	a.logRange.Set("")
	a.logPath.Set("")
	a.filterGen++
	a.filterResults.Set(nil)
}

// scheduleFilterSearch debounces filter edits (typing) into one
// full-history git query; runFilterSearch is the immediate form
// (load refresh, tests). A generation counter drops stale results
// when edits outrun a slow query.
func (a *App) scheduleFilterSearch() {
	if a.filterTimer != nil {
		a.filterTimer.Stop()
	}
	if !a.logFilterActive() {
		a.filterGen++
		a.filterResults.Set(nil)
		return
	}
	if a.post == nil {
		a.runFilterSearch()
		return
	}
	a.filterTimer = time.AfterFunc(250*time.Millisecond, func() {
		a.post(a.runFilterSearch)
	})
}

func (a *App) runFilterSearch() {
	if a.repo == nil || !a.logFilterActive() {
		return
	}
	a.filterGen++
	gen := a.filterGen
	query := git.LogQuery{
		Text:          strings.TrimSpace(a.logQuery.Peek()),
		Regex:         a.logRegex.Peek(),
		CaseSensitive: a.logCase.Peek(),
		Limit:         1000,
		Range:         strings.TrimSpace(a.logRange.Peek()),
		Path:          strings.TrimSpace(a.logPath.Peek()),
	}
	if b := a.logBranch.Peek(); b != allBranches {
		query.Branch = b
	}
	if u := a.logAuthor.Peek(); u != allUsers {
		query.Author = u
	}
	switch a.logDate.Peek() {
	case "Last 7 days":
		query.Since = time.Now().AddDate(0, 0, -7)
	case "Last 30 days":
		query.Since = time.Now().AddDate(0, 0, -30)
	case "Last 90 days":
		query.Since = time.Now().AddDate(0, 0, -90)
	case "Last year":
		query.Since = time.Now().AddDate(-1, 0, 0)
	}
	repo := a.repo
	stashRows := a.stashRows
	apply := func(results []git.Commit, err error) {
		if gen != a.filterGen {
			return // a newer edit superseded this query
		}
		if err != nil {
			a.errMsg.Set(err.Error())
			return
		}
		// Stash entries match in memory (they are not on any
		// branch for git log to find): text/author/date only.
		var stashes []git.Commit
		for _, row := range stashRows {
			if query.Author != "" && row.Author != query.Author {
				continue
			}
			if !query.Since.IsZero() && row.Date.Before(query.Since) {
				continue
			}
			if query.Text != "" &&
				!commitMatchesQuery(row, query.Text, query.Regex, query.CaseSensitive) {
				continue
			}
			stashes = append(stashes, row)
		}
		a.filterResults.Set(git.SpliceStashes(results, stashes))
	}
	indexOptIn := a.d4s().settings.LogIndexOptIn
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()
		// Opt-in inverted index: only for plain text search with
		// no other filters (the index covers subject/body/author
		// whole tokens); stale/missing index falls back to the
		// full-history walk, never to wrong results.
		if indexOptIn && query.Text != "" && !query.Regex &&
			query.Branch == "" && query.Author == "" && query.Range == "" &&
			query.Path == "" && query.Since.IsZero() {
			if indexed, used, ierr := repo.SearchLogIndexed(ctx, query.Text, 500); ierr == nil && used {
				if a.post != nil {
					a.post(func() { apply(indexed, nil) })
				} else {
					apply(indexed, nil)
				}
				return
			}
		}
		results, err := repo.SearchLog(ctx, query)
		if a.post != nil {
			a.post(func() { apply(results, err) })
		} else {
			apply(results, err)
		}
	}
	if a.post != nil {
		go run()
	} else {
		run()
	}
}

// focusLogSearch is the top-bar Search button and Cmd/Ctrl+F: the
// search field lives in the Log toolbar, as in IntelliJ where the
// Log's own search is the commit search.
// focusLogSearch is Search (top bar / ⌘F): the Log tab comes
// forward and its search field takes focus after the mount.
func (a *App) focusLogSearch() {
	a.showLogTab()
	if a.post != nil {
		a.post(func() {
			if a.logSearchEl != nil {
				a.logSearchEl.Focus()
			}
		})
	} else if a.logSearchEl != nil {
		a.logSearchEl.Focus()
	}
}

// branchFilterOptions is All branches plus every local and remote
// branch, the choices IntelliJ's Branch filter offers.
func (a *App) branchFilterOptions() []string {
	list := a.branchList.Get()
	options := []string{allBranches}
	for _, b := range list.Local {
		options = append(options, b.Name)
	}
	for _, rb := range list.Remote {
		options = append(options, rb.Name)
	}
	return options
}

// authorFilterOptions is All users plus every author in the
// author index (git shortlog --all, cached in .git/headlane —
// deepen2), falling back to the loaded Log page before the index
// has been read.
func (a *App) authorFilterOptions() []string {
	seen := map[string]bool{}
	options := []string{allUsers}
	for _, au := range a.authorIndex {
		if au.Name != "" && !seen[au.Name] {
			seen[au.Name] = true
			options = append(options, au.Name)
		}
	}
	for _, c := range a.commits.Get() {
		if c.Author != "" && !seen[c.Author] {
			seen[c.Author] = true
			options = append(options, c.Author)
		}
	}
	if cur := a.logAuthor.Peek(); cur != allUsers && !seen[cur] {
		options = append(options, cur)
	}
	slices.Sort(options[1:])
	return options
}

// filtered returns the loaded commits the active filters keep, in
// Log order. Stash entries are commits here too: text search finds
// them by message and stash ref, the branch filter keeps a stash
// only when its base is reachable from the branch (the stash commit
// itself is on no branch).
func (a *App) filtered() []git.Commit {
	commits := a.commits.Get()
	if !a.logFilterActive() {
		return commits
	}
	if results := a.filterResults.Get(); results != nil {
		return results
	}
	// Query still in flight (or headless without a run yet): the
	// loaded page filtered in memory is the interim view, replaced
	// by full-history results when they land.
	return filterCommits(commits, a.branchList.Peek(), logFilter{
		query:         strings.TrimSpace(a.logQuery.Peek()),
		regex:         a.logRegex.Peek(),
		caseSensitive: a.logCase.Peek(),
		branch:        a.logBranch.Peek(),
		author:        a.logAuthor.Peek(),
		date:          a.logDate.Peek(),
	}, time.Now())
}

type logFilter struct {
	query, branch, author, date string
	regex, caseSensitive        bool
}

func filterCommits(commits []git.Commit, branches git.BranchList,
	f logFilter, now time.Time) []git.Commit {
	var reachable map[string]bool
	if f.branch != "" && f.branch != allBranches {
		reachable = reachableFrom(commits, branchTip(branches, f.branch))
	}
	var since time.Time
	switch f.date {
	case "Last 7 days":
		since = now.AddDate(0, 0, -7)
	case "Last 30 days":
		since = now.AddDate(0, 0, -30)
	case "Last 90 days":
		since = now.AddDate(0, 0, -90)
	case "Last year":
		since = now.AddDate(-1, 0, 0)
	}
	var kept []git.Commit
	for _, c := range commits {
		if reachable != nil && !reachable[c.Hash] &&
			!(c.StashRef != "" && len(c.Parents) > 0 && reachable[c.Parents[0]]) {
			continue
		}
		if f.author != "" && f.author != allUsers && c.Author != f.author {
			continue
		}
		if !since.IsZero() && c.Date.Before(since) {
			continue
		}
		if f.query != "" && !commitMatchesQuery(c, f.query, f.regex, f.caseSensitive) {
			continue
		}
		kept = append(kept, c)
	}
	return kept
}

// commitMatchesQuery is the in-memory text search (interim view
// and stash rows; the authoritative full-history search is
// git.SearchLog with the same options): subject, body, author,
// full and short hash, decorations and stash ref. Regex mode is
// an extended regex; an invalid pattern matches nothing here and
// SearchLog reports the error.
func commitMatchesQuery(c git.Commit, query string, regex, caseSensitive bool) bool {
	fields := []string{
		c.Subject, c.Body, c.Author, c.Hash, c.Short, c.Refs, c.StashRef,
	}
	if regex {
		pattern := query
		if !caseSensitive {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return false
		}
		for _, field := range fields {
			if re.MatchString(field) {
				return true
			}
		}
		return false
	}
	if caseSensitive {
		for _, field := range fields {
			if strings.Contains(field, query) {
				return true
			}
		}
		return false
	}
	lower := strings.ToLower(query)
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), lower) {
			return true
		}
	}
	return false
}

// branchTip resolves a filter branch name to its tip hash, "" when
// the branch vanished since the filter was chosen (then nothing is
// reachable and the count says so, rather than silently unfiltering).
func branchTip(list git.BranchList, name string) string {
	for _, b := range list.Local {
		if b.Name == name {
			return b.Head
		}
	}
	for _, rb := range list.Remote {
		if rb.Name == name {
			return rb.Head
		}
	}
	return ""
}

// reachableFrom walks parent links from tip over the loaded Log.
func reachableFrom(commits []git.Commit, tip string) map[string]bool {
	parents := make(map[string][]string, len(commits))
	for _, c := range commits {
		parents[c.Hash] = c.Parents
	}
	seen := map[string]bool{}
	stack := []string{tip}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == "" || seen[cur] {
			continue
		}
		seen[cur] = true
		stack = append(stack, parents[cur]...)
	}
	return seen
}

// logToolbar is the filter row under the Log header: Branch, User
// and Date selects, the search field, and — while a filter is
// active — the result count and a way back to the full Log.
func (a *App) logToolbar() {
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 6), s.Gap(3), s.Align(s.Center), barWrap,
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		a.logSearchEl = ui.SearchField(a.logQuery)
		a.logSearchEl.Placeholder("Search").Label("Search commits").
			Style(s.Basis(94), s.Shrink(1), s.MinWidth(80))
		ui.Button(".*").Label("Regex search").Tooltip(a.L("Regex search")).
			Style(toolbarIcon, s.Width(22), s.When(a.logRegex.Get, s.TextColor(s.Palette.Accent), s.Background(s.Palette.Border))).
			OnClick(func() { a.logRegex.Set(!a.logRegex.Peek()) })
		ui.Button("Aa").Label("Case-sensitive search").Tooltip(a.L("Case-sensitive search")).
			Style(toolbarIcon, s.Width(22), s.When(a.logCase.Get, s.TextColor(s.Palette.Accent), s.Background(s.Palette.Border))).
			OnClick(func() { a.logCase.Set(!a.logCase.Peek()) })
		ui.Select(a.logBranch, a.branchFilterOptions).Label("Branch filter").
			Style(s.Basis(106), s.Shrink(1), s.MinWidth(76), s.FontSize(11), s.Padding(0, 4))
		ui.Select(a.logAuthor, a.authorFilterOptions).Label("User filter").
			Style(s.Basis(88), s.Shrink(1), s.MinWidth(76), s.FontSize(11), s.Padding(0, 4))
		ui.Select(a.logDate, dateFilterOptions).Label("Date filter").
			Style(s.Basis(88), s.Shrink(1), s.MinWidth(76), s.FontSize(11), s.Padding(0, 4))
		ui.TextInput(a.logRange).Placeholder("Range").Tooltip("Revision range (main..HEAD)").
			Label("Revision range filter").Style(s.Basis(60), s.Shrink(1), s.MinWidth(56))
		ui.TextInput(a.logPath).Placeholder("path/").
			Label("Path filter").Style(s.Basis(50), s.Shrink(1), s.MinWidth(48))
		ui.Button("→").Key("log-goto").Label("Go to hash or ref").Tooltip(a.L("Go to…")).Style(toolbarIcon).
			Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
			OnClick(a.openGoTo)
		ui.Button("↻").Key("log-refresh").Label("Refresh log").Tooltip(a.L("Refresh log")).Style(toolbarIcon).
			Disabled(a.busy.Get).OnClick(a.load)
		ui.Show(a.logFilterActive, func() {
			ui.Text(func() string {
				return fmt.Sprintf("%d matches in full history",
					len(a.filtered()))
			}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent), oneLine, shrinky)
			ui.Button(a.L("Clear filters")).Key("log-clear-filters").Style(shrinky).
				Label("Clear filters").OnClick(a.clearLogFilter)
		})
	})
}
