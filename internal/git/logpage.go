package git

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Log pagination, full-history search, and ignored-directory listing:
// the engine pieces behind a Log that loads in pages instead of
// whole, searches history that was never loaded, and a file watcher
// that does not descend into ignored trees.

// LogPageDefaultLimit is the page size LogPage uses for limit <= 0.
const LogPageDefaultLimit = 500

// SearchLogDefaultLimit is the result cap SearchLog uses for
// LogQuery.Limit <= 0.
const SearchLogDefaultLimit = 1000

// logAllLimit stands in for "no limit" when Log delegates to
// LogPage: far beyond any real history, small enough for git's
// own argument parsing.
const logAllLimit = 1 << 30

// logRevs is the revision set the Log shows: every branch, remote
// branch and tag, plus HEAD itself for a detached checkout. HEAD
// is omitted when the repository has no commits yet (an unborn
// HEAD would make git log fail; the ref globs alone are empty
// then, or still list other branches after an orphan checkout).
func (r *Repo) logRevs() []string {
	revs := []string{"--branches", "--remotes", "--tags"}
	if r.Head != "" {
		revs = append(revs, "HEAD")
	}
	return revs
}

// LogPage is one page of raw branch-history commits: no stash
// rows (see StashRows and SpliceStashes for those).
type LogPage struct {
	Commits []Commit
	// Total is the commit count of the whole revision set, so a
	// caller can size a scrollbar or decide whether to page on.
	Total int
	// Offset echoes the requested offset (clamped at 0).
	Offset int
	// HasMore reports whether commits exist past this page:
	// Offset+len(Commits) < Total.
	HasMore bool
}

// LogPage returns the page of history starting at offset (0 is the
// newest commit), at most limit commits, in the same --topo-order
// Log uses, over the same revision set (branches, remotes, tags,
// HEAD). limit <= 0 means LogPageDefaultLimit; offset < 0 clamps
// to 0. An offset past the end returns an empty page with the
// real Total and HasMore false; an empty repository returns a
// zero Total page, not an error. Stash rows are not included and
// do not count toward Total: splice them in with StashRows and
// SpliceStashes.
func (r *Repo) LogPage(ctx context.Context, offset, limit int) (LogPage, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = LogPageDefaultLimit
	}
	page := LogPage{Offset: offset}

	out, err := r.runner.Run(ctx, r.Root,
		append([]string{"rev-list", "--count"}, r.logRevs()...)...)
	if err != nil {
		return LogPage{}, err
	}
	total, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return LogPage{}, fmt.Errorf("git rev-list --count: bad count %q", strings.TrimSpace(string(out)))
	}
	page.Total = total
	if total == 0 || offset >= total {
		return page, nil
	}

	args := []string{"log", "--topo-order",
		"--skip=" + strconv.Itoa(offset), "-" + strconv.Itoa(limit)}
	args = append(args, r.logRevs()...)
	args = append(args, logFormat)
	out, err = r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return LogPage{}, err
	}
	commits, err := ParseLog(out)
	if err != nil {
		return LogPage{}, err
	}
	page.Commits = commits
	page.HasMore = offset+len(commits) < total
	return page, nil
}

// StashRows returns the stash entries as Log rows, newest first:
// StashRef set, Subject the stash message, Refs cleared (the
// decoration would only repeat the stash ref), Parents trimmed to
// the base commit alone so the index and untracked-files commits
// never enter the graph. No stashes is an empty list, not an
// error. Splice the rows into a commit list with SpliceStashes.
func (r *Repo) StashRows(ctx context.Context) ([]Commit, error) {
	stashes, err := r.Stashes(ctx)
	if err != nil {
		return nil, err
	}
	if len(stashes) == 0 {
		return nil, nil
	}
	// Full commit details for the stash commits themselves;
	// --no-walk keeps their parents (index/untracked commits and
	// the base's history) out of the result.
	hashes := make([]string, 0, len(stashes))
	for _, s := range stashes {
		hashes = append(hashes, s.Hash)
	}
	args := append([]string{"log", "--no-walk", logFormat}, hashes...)
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, err
	}
	details, err := ParseLog(out)
	if err != nil {
		return nil, err
	}
	byHash := make(map[string]Commit, len(details))
	for _, c := range details {
		byHash[c.Hash] = c
	}

	rows := make([]Commit, 0, len(stashes))
	for _, s := range stashes {
		row, ok := byHash[s.Hash]
		if !ok {
			continue // stash vanished between the two reads
		}
		row.StashRef = s.Ref
		if s.Message != "" {
			row.Subject = s.Message
		}
		row.Refs = ""
		if len(row.Parents) > 1 {
			row.Parents = row.Parents[:1]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// SpliceStashes inserts stash rows (from StashRows, newest first)
// into commits: each row sits immediately above its base commit,
// several stashes on one base newest first, recursively — a stash
// taken on a detached stash commit sits above that stash row,
// which sits above its own base. A stash whose base is outside
// commits (cut off by paging, or no longer on any branch) is
// appended at the end, newest first. A stash commit already in
// commits (a branch or tag points at it) is not duplicated: its
// existing row gains the StashRef and the stash subject and loses
// its extra parents, so the graph never sees the index commit.
// Neither input slice is modified.
func SpliceStashes(commits, stashRows []Commit) []Commit {
	out := make([]Commit, len(commits))
	copy(out, commits)
	present := make(map[string][]int, len(out))
	for i, c := range out {
		present[c.Hash] = append(present[c.Hash], i)
	}

	// Stash rows grouped by base commit, in input order (newest
	// stash first), so stash@{0} lands above stash@{1}.
	byBase := make(map[string][]Commit)
	var rows []Commit // every inserted row, newest first
	for _, row := range stashRows {
		if len(row.Parents) > 1 {
			row.Parents = row.Parents[:1]
		}
		if idxs, ok := present[row.Hash]; ok {
			// Already listed via a branch/tag: mark that row
			// rather than showing the stash twice.
			for _, i := range idxs {
				out[i].StashRef = row.StashRef
				out[i].Subject = row.Subject
				if len(out[i].Parents) > 1 {
					out[i].Parents = out[i].Parents[:1]
				}
			}
			continue
		}
		rows = append(rows, row)
		base := ""
		if len(row.Parents) > 0 {
			base = row.Parents[0]
		}
		byBase[base] = append(byBase[base], row)
	}

	// Emit each commit preceded by the stashes based on it,
	// recursively. The emitted set is also the cycle guard: a
	// stash based on itself through a loop is emitted once.
	emitted := make(map[string]bool, len(rows))
	result := make([]Commit, 0, len(out)+len(rows))
	var emit func(c Commit)
	emit = func(c Commit) {
		for _, child := range byBase[c.Hash] {
			if !emitted[child.Hash] {
				emitted[child.Hash] = true
				emit(child)
			}
		}
		result = append(result, c)
	}
	for _, c := range out {
		emit(c)
	}
	// Bases outside the listed history: append at the end,
	// newest stash first.
	for _, row := range rows {
		if !emitted[row.Hash] {
			emitted[row.Hash] = true
			emit(row)
		}
	}
	return result
}

// LogQuery is a full-history Log search. Zero fields do not
// filter. The filters combine with AND; Text's fields (message,
// author name, hash prefix) combine with OR.
type LogQuery struct {
	// Text matches against the commit message (subject and
	// body) and the author, and — when it is 4–40 hex
	// characters resolving to one commit — against that
	// commit's hash prefix. By default it is a case-insensitive
	// fixed string matched against the message and the author
	// name (never the email); Regex and CaseSensitive change
	// that, below.
	Text string
	// Regex treats Text as an extended regular expression
	// (git --extended-regexp) instead of a fixed string. The
	// message pattern matches subject and body; the author
	// pattern matches git's whole "Name <email>" header, so it
	// can anchor on the name ("^Alice") or reach the email
	// ("@example\\.com>") — unlike the fixed-string author
	// match, which is restricted to the name. Hash-prefix
	// matching still applies, but only when Text is plain hex:
	// a pattern that merely starts with hex digits is a pattern,
	// not a hash. An invalid pattern is an error naming it.
	Regex bool
	// CaseSensitive makes Text matching case-sensitive: the
	// fixed string or regex must match message and author in
	// the case typed. The default (false) is case-insensitive.
	// Hash prefixes stay case-insensitive either way — hex has
	// no case to preserve.
	CaseSensitive bool
	// Author is an exact author-name match (case-sensitive).
	Author string
	// Branch limits history to one branch: a local branch name,
	// or a remote branch's short name ("origin/main"). "" is the
	// whole Log revision set (branches, remotes, tags, HEAD).
	// Mutually exclusive with Range.
	Branch string
	// Range limits history to a revision range with rev-list
	// semantics: "A..B" is the commits reachable from B but not
	// from A, "A...B" the symmetric difference (reachable from
	// either, not from their merge bases). Both endpoints are
	// required and must resolve to commits — branch and tag
	// names, hashes, HEAD~2 and the like; an unresolvable or
	// malformed range is an error naming it, never a silent
	// empty result. Mutually exclusive with Branch, since both
	// define the revision set.
	Range string
	// Path limits history to commits touching one repository
	// path: a file, or a directory meaning everything under it,
	// as a slash-separated path relative to the repository root
	// ("internal/git/logpage.go", "internal/git"). The path is
	// matched literally (no glob or pathspec magic) and need not
	// exist in the working tree — a deleted file's history is
	// the usual reason to ask. Absolute paths and paths escaping
	// the repository ("../x") are errors. Note git's history
	// simplification applies, as with git log -- path: merges
	// that brought in no change to the path may be skipped.
	Path string
	// Since limits to commits committed at or after this time
	// (git's --since, which reads the committer date).
	Since time.Time
	// Limit caps the result count; <= 0 means
	// SearchLogDefaultLimit.
	Limit int
}

// SearchLog searches the whole history, not just a loaded page,
// and returns raw commits (no stash rows) newest first in
// --topo-order, at most q.Limit of them. Range replaces the
// revision set and Path restricts to commits touching a path;
// both combine with the other filters by AND, hash-prefix Text
// included — a hash outside the range, or whose commit did not
// touch the path, does not match.
//
// A hash-prefix Text only matches when the prefix resolves to a
// single commit that is reachable from the searched revision set
// and passes the other filters; an ambiguous prefix matches no
// hash (message and author matching still apply), and an
// unreachable commit is not pulled in. Merge order for Text's
// three fields is the history's own topo order: matches are
// ordered by their position in the filtered history, so a child
// still sits above its parent.
func (r *Repo) SearchLog(ctx context.Context, q LogQuery) ([]Commit, error) {
	// Validate a regex up front so a malformed pattern is a
	// clear error naming it, not git's plumbing complaint
	// midway through the merged queries. Go's RE2 and git's
	// POSIX extended regexps differ at the edges (RE2 rejects
	// backreferences, POSIX has no \d or (?i)); a pattern RE2
	// accepts but git rejects still comes back as git's error
	// verbatim from the query that uses it.
	if q.Regex && q.Text != "" {
		if _, err := regexp.Compile(q.Text); err != nil {
			return nil, fmt.Errorf("invalid search regex %q: %w", q.Text, err)
		}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = SearchLogDefaultLimit
	}
	if q.Range != "" && q.Branch != "" {
		return nil, fmt.Errorf("log search: Range %q and Branch %q both define the revision set; set only one",
			q.Range, q.Branch)
	}
	pathSpec, err := validateLogPath(q.Path)
	if err != nil {
		return nil, err
	}
	var revs []string
	if q.Range != "" {
		revs, err = r.searchRangeRevs(ctx, q.Range)
	} else {
		revs, err = r.searchRevs(ctx, q.Branch)
	}
	if err != nil {
		return nil, err
	}

	// filterArgs are the AND filters every query shares. The
	// author pattern anchors to the name part of git's
	// "Name <email>" author header ("^Name <"), which is an
	// exact name match; a bare "^Name$" would never match.
	var filterArgs []string
	if q.Author != "" {
		filterArgs = append(filterArgs, "--author=^"+posixQuoteMeta(q.Author)+" <")
	}
	if !q.Since.IsZero() {
		filterArgs = append(filterArgs, "--since="+q.Since.Format(time.RFC3339))
	}

	// runLog is one topo-ordered query over revs. cap <= 0 means
	// uncapped.
	runLog := func(cap int, extra ...string) ([]Commit, error) {
		args := []string{"log", "--topo-order"}
		if cap > 0 {
			args = append(args, "-"+strconv.Itoa(cap))
		}
		args = append(args, extra...)
		args = append(args, revs...)
		args = append(args, logFormat)
		if pathSpec != "" {
			args = append(args, "--", pathSpec)
		}
		out, err := r.runner.Run(ctx, r.Root, args...)
		if err != nil {
			return nil, err
		}
		return ParseLog(out)
	}

	if q.Text == "" {
		return runLog(limit, filterArgs...)
	}

	// Text search. Message, author name and hash are separate
	// git queries whose matches merge below; git has no single
	// pattern that covers all three (multiple --author patterns
	// OR together, and -F would make an author pattern a fixed
	// string too).
	//
	// When an exact Author filter is set and Text is a fixed
	// string, the author-name field is decided by the filter
	// alone: if the author name contains the text (in the case
	// the query asks for), every filtered commit matches and the
	// answer is just the filtered history; if it does not, no
	// commit matches through its author name. A regex cannot be
	// decided from the name alone — it matches the whole
	// "Name <email>" header, anchors and email included — so
	// the regex author query below runs and is filtered in Go.
	if q.Author != "" && !q.Regex {
		author, text := q.Author, q.Text
		if !q.CaseSensitive {
			author, text = strings.ToLower(author), strings.ToLower(text)
		}
		if strings.Contains(author, text) {
			return runLog(limit, filterArgs...)
		}
	}

	// Message: subject and body, fixed-string unless Regex,
	// case-insensitive unless CaseSensitive. The Author filter
	// cannot ride along (-F would freeze its pattern, -i would
	// loosen its case, --extended-regexp would change its
	// quoting), so with an Author filter this query is uncapped
	// and the filter is applied to the rows in Go below;
	// without one it caps at limit, which is enough — a commit
	// in the final top-limit ranks no lower among message
	// matches than overall.
	msgCap := limit
	if q.Author != "" {
		msgCap = 0
	}
	msgArgs := []string{"--grep=" + q.Text}
	if q.Regex {
		msgArgs = append(msgArgs, "--extended-regexp")
	} else {
		msgArgs = append(msgArgs, "-F")
	}
	if !q.CaseSensitive {
		msgArgs = append(msgArgs, "-i")
	}
	if !q.Since.IsZero() {
		msgArgs = append(msgArgs, "--since="+q.Since.Format(time.RFC3339))
	}
	msgMatches, err := runLog(msgCap, msgArgs...)
	if err != nil {
		return nil, err
	}
	if q.Author != "" {
		kept := msgMatches[:0]
		for _, c := range msgMatches {
			if c.Author == q.Author {
				kept = append(kept, c)
			}
		}
		msgMatches = kept
	}

	// Author: a fixed string is a substring of the name part
	// only, restricted so the text cannot match an email
	// address, and skipped when the text contains "<" (a name
	// never does, and the pattern could then reach into the
	// email) or when an Author filter is set (decided above). A
	// regex is matched against the whole "Name <email>" header
	// as typed, "<" and all; with an Author filter it cannot
	// ride in the same query (multiple --author patterns OR
	// together), so like the message query it runs uncapped and
	// the exact filter is applied to the rows in Go.
	var authorMatches []Commit
	if q.Regex || (q.Author == "" && !strings.Contains(q.Text, "<")) {
		var authorArgs []string
		if q.Regex {
			authorArgs = []string{"--author=" + q.Text, "--extended-regexp"}
		} else {
			authorArgs = []string{
				"--author=^[^<]*" + posixQuoteMeta(q.Text) + "[^<]*<",
			}
		}
		if !q.CaseSensitive {
			authorArgs = append(authorArgs, "-i")
		}
		if !q.Since.IsZero() {
			authorArgs = append(authorArgs, "--since="+q.Since.Format(time.RFC3339))
		}
		authorCap := limit
		if q.Author != "" {
			authorCap = 0 // regex only; fixed string decided above
		}
		authorMatches, err = runLog(authorCap, authorArgs...)
		if err != nil {
			return nil, err
		}
		if q.Author != "" {
			kept := authorMatches[:0]
			for _, c := range authorMatches {
				if c.Author == q.Author {
					kept = append(kept, c)
				}
			}
			authorMatches = kept
		}
	}

	// Hash prefix: resolve it now; reachability and the other
	// filters decide below whether it joins the result. Only
	// plain hex counts, in regex mode too — isHexPrefix is the
	// whole test, so a pattern with regex syntax never resolves
	// as a hash.
	hashMatch := ""
	if isHexPrefix(q.Text) {
		out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet",
			strings.ToLower(q.Text)+"^{commit}")
		if err == nil {
			hashMatch = strings.TrimSpace(string(out))
		}
		// A failed resolve (unknown or ambiguous prefix) is not
		// an error: the text simply matches no hash.
	}

	// One field's matches alone are already in topo order and
	// capped; only a genuine merge (two fields, or a hash match
	// joining other matches) needs the spine walk below. On a
	// large history each walk is the expensive part, so the
	// common single-field search does not pay for a third one.
	if hashMatch == "" {
		switch {
		case len(authorMatches) == 0:
			return capCommits(msgMatches, limit), nil
		case len(msgMatches) == 0:
			return capCommits(authorMatches, limit), nil
		}
	}

	matches := make(map[string]Commit, len(msgMatches)+len(authorMatches))
	for _, list := range [][]Commit{msgMatches, authorMatches} {
		for _, c := range list {
			if _, ok := matches[c.Hash]; !ok {
				matches[c.Hash] = c
			}
		}
	}
	if hashMatch != "" {
		if _, ok := matches[hashMatch]; !ok {
			row, ok, err := r.hashMatchRow(ctx, hashMatch, revs, filterArgs, pathSpec, q.Range != "")
			if err != nil {
				return nil, err
			}
			if !ok {
				// Unreachable or filtered out: the hash
				// field contributes nothing.
				if len(authorMatches) == 0 {
					return capCommits(msgMatches, limit), nil
				}
				if len(msgMatches) == 0 {
					return capCommits(authorMatches, limit), nil
				}
			} else if len(matches) == 0 {
				return []Commit{row}, nil
			} else {
				matches[hashMatch] = row
			}
		}
	}

	// The spine: hashes of the whole filtered history in topo
	// order. Walking it and picking matches gives the merged
	// result the history's own order, deduplicated.
	args := []string{"log", "--topo-order", "--format=%H"}
	args = append(args, filterArgs...)
	args = append(args, revs...)
	if pathSpec != "" {
		args = append(args, "--", pathSpec)
	}
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, err
	}

	var result []Commit
	for _, hash := range strings.Fields(string(out)) {
		if c, ok := matches[hash]; ok {
			result = append(result, c)
			if len(result) >= limit {
				break
			}
		}
	}
	return result, nil
}

// searchRevs resolves a LogQuery.Branch to revision arguments:
// "" is the Log revision set; a name resolves to refs/heads/<name>
// first, then refs/remotes/<name>, and errors naming the branch
// when neither exists. A name that could be read as a flag or
// smuggle revision syntax is rejected before git sees it.
func (r *Repo) searchRevs(ctx context.Context, branch string) ([]string, error) {
	if branch == "" {
		return r.logRevs(), nil
	}
	if strings.HasPrefix(branch, "-") ||
		strings.Contains(branch, "..") || strings.Contains(branch, "@{") ||
		strings.ContainsFunc(branch, func(c rune) bool {
			return unicode.IsSpace(c) || unicode.IsControl(c)
		}) {
		return nil, fmt.Errorf("invalid branch name: %q", branch)
	}
	for _, ref := range []string{"refs/heads/" + branch, "refs/remotes/" + branch} {
		if _, err := r.runner.Run(ctx, r.Root,
			"rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil {
			return []string{ref}, nil
		}
	}
	return nil, fmt.Errorf("branch %q not found (looked for refs/heads/%s and refs/remotes/%s)",
		branch, branch, branch)
}

// searchRangeRevs validates a LogQuery.Range and resolves it to
// one revision argument built from full hashes ("<hashA>..<hashB>"
// or "<hashA>...<hashB>"), so no endpoint syntax — flags, pathspec
// colons, further ranges — can smuggle itself into the log query
// that consumes it. Both endpoints are required; each must
// resolve to a commit.
func (r *Repo) searchRangeRevs(ctx context.Context, rangeText string) ([]string, error) {
	sep := ".."
	if strings.Contains(rangeText, "...") {
		sep = "..."
	}
	left, right, ok := strings.Cut(rangeText, sep)
	if !ok || left == "" || right == "" {
		return nil, fmt.Errorf("invalid log range %q: want A..B or A...B with both endpoints", rangeText)
	}
	resolve := func(endpoint string) (string, error) {
		if strings.HasPrefix(endpoint, "-") || strings.Contains(endpoint, "..") ||
			strings.ContainsFunc(endpoint, func(c rune) bool {
				return unicode.IsSpace(c) || unicode.IsControl(c)
			}) {
			return "", fmt.Errorf("invalid log range %q: bad endpoint %q", rangeText, endpoint)
		}
		out, err := r.runner.Run(ctx, r.Root,
			"rev-parse", "--verify", "--quiet", endpoint+"^{commit}")
		if err != nil {
			return "", fmt.Errorf("invalid log range %q: %q does not resolve to a commit",
				rangeText, endpoint)
		}
		return strings.TrimSpace(string(out)), nil
	}
	leftHash, err := resolve(left)
	if err != nil {
		return nil, err
	}
	rightHash, err := resolve(right)
	if err != nil {
		return nil, err
	}
	return []string{leftHash + sep + rightHash}, nil
}

// validateLogPath turns a LogQuery.Path into a literal pathspec,
// or "" for no path filter. The path must be relative to the
// repository root and stay inside it; leading '-' and ':' are
// refused so the value can never be read as a flag or as pathspec
// magic, and the :(literal) prefix keeps glob characters in a
// real file name literal.
func validateLogPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "-") ||
		strings.HasPrefix(p, ":") ||
		strings.ContainsFunc(p, unicode.IsControl) ||
		(len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\') &&
			(p[0] >= 'a' && p[0] <= 'z' || p[0] >= 'A' && p[0] <= 'Z')) {
		return "", fmt.Errorf("invalid log path %q: want a path relative to the repository root", p)
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("invalid log path %q: want a file or directory inside the repository", p)
	}
	return ":(literal)" + clean, nil
}

// hashMatchRow fetches a hash-prefix match's Log row when the
// commit is in the searched set and passes the Author/Since
// filters; ok is false when it is not or does not. The filters
// ride on the --no-walk query itself (git applies --author and
// --since to the named commit). Membership in the plain revision
// set is a rev-list count of what the commit reaches that revs
// do not: zero exactly when revs reach the commit. With a Range
// or a Path that shortcut does not hold (a range is not a
// reachability set, and --no-walk ignores pathspecs), so
// membership is read off the searched set itself — a rev-list of
// revs with the pathspec, scanned for the hash. That walk is the
// price of a hash-prefix search combined with Range/Path, and
// only that combination pays it.
func (r *Repo) hashMatchRow(ctx context.Context, hash string, revs, filterArgs []string, pathSpec string, ranged bool) (Commit, bool, error) {
	args := []string{"log", "--no-walk"}
	args = append(args, filterArgs...)
	args = append(args, logFormat, hash)
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return Commit{}, false, err
	}
	commits, err := ParseLog(out)
	if err != nil {
		return Commit{}, false, err
	}
	if len(commits) == 0 {
		return Commit{}, false, nil
	}
	if len(commits) != 1 {
		return Commit{}, false, fmt.Errorf("git log --no-walk %s: got %d commits, want 1", hash, len(commits))
	}
	if pathSpec == "" && !ranged {
		args = append([]string{"rev-list", "--count", hash, "--not"}, revs...)
		out, err = r.runner.Run(ctx, r.Root, args...)
		if err != nil {
			return Commit{}, false, err
		}
		if strings.TrimSpace(string(out)) != "0" {
			return Commit{}, false, nil
		}
		return commits[0], true, nil
	}
	args = append([]string{"rev-list"}, revs...)
	if pathSpec != "" {
		args = append(args, "--", pathSpec)
	}
	out, err = r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return Commit{}, false, err
	}
	for _, line := range strings.Fields(string(out)) {
		if line == hash {
			return commits[0], true, nil
		}
	}
	return Commit{}, false, nil
}

func capCommits(commits []Commit, limit int) []Commit {
	if len(commits) > limit {
		return commits[:limit]
	}
	return commits
}

var hexPrefixPattern = regexp.MustCompile(`^[0-9a-fA-F]{4,40}$`)

func isHexPrefix(text string) bool {
	return hexPrefixPattern.MatchString(text)
}

// posixQuoteMeta escapes s for a POSIX extended regular
// expression, which is what git's --author patterns are. Go's
// regexp.QuoteMeta is wrong here: it writes \+ \? \|, which GNU
// regex reads as operators. Characters ERE treats specially only
// outside a bracket expression are wrapped in one instead.
func posixQuoteMeta(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch c {
		case '.', '*', '[', ']', '^', '$', '\\':
			b.WriteByte('\\')
			b.WriteRune(c)
		case '+', '?', '(', ')', '{', '}', '|':
			b.WriteByte('[')
			b.WriteRune(c)
			b.WriteByte(']')
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// IgnoredDirs returns the ignored directories git collapses to a
// single entry — the topmost directory whose contents are all
// ignored — as cleaned paths relative to the repository root
// ("node_modules", "sub/build"), in git's order. Ignored files
// are not included, and neither is .git. A file watcher skips
// these trees instead of descending into them. Note the collapse
// is git's: a directory containing only ignored content collapses
// to itself even when no ignore pattern names it directly, and a
// collapsed directory may still hold tracked files.
func (r *Repo) IgnoredDirs(ctx context.Context) ([]string, error) {
	out, err := r.runner.Run(ctx, r.Root, "ls-files",
		"--others", "--ignored", "--exclude-standard", "--directory", "-z")
	if err != nil {
		return nil, err
	}
	var dirs []string
	seen := make(map[string]bool)
	for _, entry := range strings.Split(string(out), "\x00") {
		if !strings.HasSuffix(entry, "/") {
			continue
		}
		dir := path.Clean(strings.TrimSuffix(entry, "/"))
		if dir == "." || dir == ".git" || strings.HasPrefix(dir, ".git/") {
			continue
		}
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}
