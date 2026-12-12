package mainpage

import (
	"fmt"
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
// Filtering is a view over the loaded Log — it never re-reads git —
// and while any filter is active the Graph column draws nodes only:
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
		a.logDate.Get() != allDates
}

func (a *App) clearLogFilter() {
	a.logQuery.Set("")
	a.logBranch.Set(allBranches)
	a.logAuthor.Set(allUsers)
	a.logDate.Set(allDates)
}

// focusLogSearch is the top-bar Search button and Cmd/Ctrl+F: the
// search field lives in the Log toolbar, as in IntelliJ where the
// Log's own search is the commit search.
func (a *App) focusLogSearch() {
	if a.logSearchEl != nil {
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

// authorFilterOptions is All users plus every author in the Log.
func (a *App) authorFilterOptions() []string {
	seen := map[string]bool{}
	options := []string{allUsers}
	for _, c := range a.commits.Get() {
		if c.Author != "" && !seen[c.Author] {
			seen[c.Author] = true
			options = append(options, c.Author)
		}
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
	return filterCommits(commits, a.branchList.Peek(), logFilter{
		query:  strings.TrimSpace(a.logQuery.Peek()),
		branch: a.logBranch.Peek(),
		author: a.logAuthor.Peek(),
		date:   a.logDate.Peek(),
	}, time.Now())
}

type logFilter struct {
	query, branch, author, date string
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
	query := strings.ToLower(f.query)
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
		if query != "" && !commitMatches(c, query) {
			continue
		}
		kept = append(kept, c)
	}
	return kept
}

// commitMatches is the text search: subject, body, author, full and
// short hash, decorations and stash ref, case-insensitive.
func commitMatches(c git.Commit, queryLower string) bool {
	for _, field := range []string{
		c.Subject, c.Body, c.Author, c.Hash, c.Short, c.Refs, c.StashRef,
	} {
		if strings.Contains(strings.ToLower(field), queryLower) {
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
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(6), s.Align(s.Center),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Text("Branch:").Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.logBranch, a.branchFilterOptions).Label("Branch filter")
		ui.Text("User:").Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.logAuthor, a.authorFilterOptions).Label("User filter")
		ui.Text("Date:").Style(s.FontSize(12), muted, oneLine)
		ui.Select(a.logDate, dateFilterOptions).Label("Date filter")
		a.logSearchEl = ui.SearchField(a.logQuery)
		a.logSearchEl.Placeholder("Search commits").Label("Search commits").
			Style(s.Width(220))
		ui.Show(a.logFilterActive, func() {
			ui.Text(func() string {
				return fmt.Sprintf("%d of %d commits",
					len(a.filtered()), len(a.commits.Get()))
			}).Style(s.FontSize(12), s.TextColor(s.Palette.Accent), oneLine)
			ui.Button("Clear filters").Key("log-clear-filters").
				Label("Clear filters").OnClick(a.clearLogFilter)
		})
	})
}
