package git

import (
	"context"
	"sort"
	"strings"
	"unicode"
)

// Search index v2: substring queries over the v1 inverted
// index. Alongside the whole-token postings (still what CJK
// terms use — unigrams+bigrams, since CJK text has no word
// spacing), the persisted file carries trigram postings over
// the lowercased subject, body, author name and author email.
// A query is whitespace-separated terms, ANDed; each term is a
// case-insensitive substring of one of those fields. A term of
// 3+ runes generates candidates by intersecting its trigrams'
// posting lists, and every candidate is then verified by a
// real substring test on the stored commit text, so trigram
// collisions never invent a hit. An all-CJK term of any length
// generates candidates from its unigram/bigram postings and is
// verified the same way. A non-CJK term under 3 runes has no
// trigram to look up, so the whole query declines
// (usedIndex=false) and the caller falls back to SearchLog —
// the index never answers a narrower question than was asked.
//
// RefreshSearchIndexIfStale is the engine half of opt-in
// auto-refresh: it rebuilds only an index the user already
// built (opted into) that has gone stale, reusing the
// tokenization of commits whose indexed text is unchanged.
// It never creates an index where none exists; that stays the
// explicit BuildSearchIndex action.

// commitSearchText is the lowercased text a substring term is
// verified against: subject, body, author name and email,
// newline-joined so a term (which by construction contains no
// whitespace) can never match across a field boundary.
func commitSearchText(c Commit) string {
	return strings.ToLower(strings.Join(
		[]string{c.Subject, c.Body, c.Author, c.AuthorEmail}, "\n"))
}

// commitTrigrams is the distinct trigram set one commit is
// indexed under, per field (no cross-field trigrams: a term
// cannot span fields, so they would only bloat the file).
func commitTrigrams(c Commit) []string {
	seen := map[string]bool{}
	var trigrams []string
	for _, field := range []string{c.Subject, c.Body, c.Author, c.AuthorEmail} {
		runes := []rune(strings.ToLower(field))
		for i := 0; i+3 <= len(runes); i++ {
			tri := string(runes[i : i+3])
			if !seen[tri] {
				seen[tri] = true
				trigrams = append(trigrams, tri)
			}
		}
	}
	return trigrams
}

// searchLogIndexed is SearchLogIndexed's implementation; see
// its doc comment in deepen4_index.go for the contract.
func (r *Repo) searchLogIndexed(ctx context.Context, query string, limit int) ([]Commit, bool, error) {
	if limit <= 0 {
		limit = SearchLogDefaultLimit
	}
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 || isHexPrefix(strings.TrimSpace(query)) {
		return nil, false, nil
	}
	// Decide answerability before touching disk: a term the
	// index cannot generate candidates for declines the whole
	// query, however fresh the index is.
	for _, term := range terms {
		if !indexableTerm(term) {
			return nil, false, nil
		}
	}
	file, _, ok, err := r.loadSearchIndex(ctx)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	fresh, err := r.searchIndexFresh(ctx, file)
	if err != nil {
		return nil, false, err
	}
	if !fresh {
		return nil, false, nil
	}

	// Intersect each term's candidates, then verify every term
	// as a substring of the stored text. Posting lists are
	// ascending, so survivors stay in history order.
	var hits []int
	for i, term := range terms {
		candidates := termCandidates(file, term)
		if len(candidates) == 0 {
			return nil, true, nil
		}
		if i == 0 {
			hits = candidates
		} else {
			hits = intersectPostings([][]int{hits, candidates})
			if len(hits) == 0 {
				return nil, true, nil
			}
		}
	}
	commits := make([]Commit, 0, min(len(hits), limit))
	for _, idx := range hits {
		text := commitSearchText(file.Commits[idx])
		match := true
		for _, term := range terms {
			if !strings.Contains(text, term) {
				match = false
				break
			}
		}
		if match {
			commits = append(commits, file.Commits[idx])
			if len(commits) >= limit {
				break
			}
		}
	}
	return commits, true, nil
}

// indexableTerm reports whether the index can generate
// candidates for one lowercased term: an all-CJK term (any
// length, via unigram/bigram postings) or a term of 3+ runes
// (via trigrams) that contains at least one letter or digit.
// A punctuation-only term declines, as tokenless queries did
// in v1.
func indexableTerm(term string) bool {
	runes := []rune(term)
	alnum := false
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			alnum = true
			break
		}
	}
	if !alnum {
		return false
	}
	return len(runes) >= 3 || isCJKRun(runes) && allCJK(runes)
}

func allCJK(runes []rune) bool {
	for _, r := range runes {
		if !isCJK(r) {
			return false
		}
	}
	return len(runes) > 0
}

// termCandidates is the ascending commit indices that could
// contain term: the intersection of its trigram postings, or
// of its CJK unigram/bigram postings for an all-CJK term.
// Callers verify the substring afterwards; an empty result is
// a definite no-match. term must satisfy indexableTerm.
func termCandidates(file *searchIndexFile, term string) []int {
	runes := []rune(term)
	var lists [][]int
	if allCJK(runes) {
		if len(runes) == 1 {
			lists = append(lists, file.Postings[term])
		} else {
			for i := 0; i+1 < len(runes); i++ {
				lists = append(lists, file.Postings[string(runes[i:i+2])])
			}
		}
	} else {
		seen := map[string]bool{}
		for i := 0; i+3 <= len(runes); i++ {
			tri := string(runes[i : i+3])
			if !seen[tri] {
				seen[tri] = true
				lists = append(lists, file.Trigrams[tri])
			}
		}
	}
	return intersectPostings(lists)
}

// intersectPostings intersects ascending posting lists,
// smallest first; the result is ascending. Any empty (or
// missing) list makes the intersection empty.
func intersectPostings(lists [][]int) []int {
	if len(lists) == 0 {
		return nil
	}
	sorted := make([][]int, len(lists))
	copy(sorted, lists)
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) < len(sorted[j]) })
	if len(sorted[0]) == 0 {
		return nil
	}
	var hits []int
outer:
	for _, idx := range sorted[0] {
		for _, list := range sorted[1:] {
			pos := sort.SearchInts(list, idx)
			if pos >= len(list) || list[pos] != idx {
				continue outer
			}
		}
		hits = append(hits, idx)
	}
	return hits
}

// RefreshSearchIndexIfStale rebuilds the persisted index when
// one exists and its fingerprint no longer matches the
// repository, reporting refreshed=true and the new stats
// (whose Reused counts commits whose tokenization was carried
// over from the old index). No usable index — never built,
// deleted, corrupt, oversized, or an older format version —
// reports zero stats, refreshed=false, nil error: auto-refresh
// maintains an index the user opted into, it never creates
// one. A fresh index reports its stats with refreshed=false.
// A rebuild that fails (over a cap, say) reports
// refreshed=false and the error; the old index file is left as
// BuildSearchIndex leaves it.
func (r *Repo) RefreshSearchIndexIfStale(ctx context.Context) (SearchIndexStats, bool, error) {
	if err := ctx.Err(); err != nil {
		return SearchIndexStats{}, false, err
	}
	file, bytes, ok, err := r.loadSearchIndex(ctx)
	if err != nil || !ok {
		return SearchIndexStats{}, false, err
	}
	fresh, err := r.searchIndexFresh(ctx, file)
	if err != nil {
		return SearchIndexStats{}, false, err
	}
	if fresh {
		return file.stats(bytes), false, nil
	}
	stats, err := r.BuildSearchIndex(ctx)
	if err != nil {
		return SearchIndexStats{}, false, err
	}
	return stats, true, nil
}

// searchIndexReuse is the tokenization cache BuildSearchIndex
// carries over from the previous index: per commit hash, the
// indexed text and its token/trigram sets, recovered by
// inverting the old postings. A commit is reused only when its
// indexed text is byte-identical to the stored one — same hash
// but a mailmap-rewritten author, say, re-tokenizes.
type searchIndexReuse map[string]searchIndexReuseEntry

type searchIndexReuseEntry struct {
	text     string
	tokens   []string
	trigrams []string
}

func newSearchIndexReuse(old *searchIndexFile) searchIndexReuse {
	if old == nil {
		return nil
	}
	reuse := make(searchIndexReuse, len(old.Commits))
	entries := make([]*searchIndexReuseEntry, len(old.Commits))
	for i, c := range old.Commits {
		entry := &searchIndexReuseEntry{text: commitSearchText(c)}
		entries[i] = entry
		reuse[c.Hash] = *entry
	}
	// Invert into the slice first (map values are copies), then
	// publish the filled entries.
	for token, list := range old.Postings {
		for _, idx := range list {
			if idx >= 0 && idx < len(entries) {
				entries[idx].tokens = append(entries[idx].tokens, token)
			}
		}
	}
	for tri, list := range old.Trigrams {
		for _, idx := range list {
			if idx >= 0 && idx < len(entries) {
				entries[idx].trigrams = append(entries[idx].trigrams, tri)
			}
		}
	}
	for i, c := range old.Commits {
		reuse[c.Hash] = *entries[i]
	}
	return reuse
}

// forCommit returns c's token and trigram sets, reused from
// the previous index when its indexed text is unchanged.
func (reuse searchIndexReuse) forCommit(c Commit) (tokens, trigrams []string, reused bool) {
	if entry, ok := reuse[c.Hash]; ok && entry.text == commitSearchText(c) {
		return entry.tokens, entry.trigrams, true
	}
	return commitTokens(c), commitTrigrams(c), false
}
