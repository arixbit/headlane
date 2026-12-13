package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Opt-in Log search index: an inverted index over commit
// subject, body and author, persisted as
// .git/headlane/searchindex.json, so a text search on a large
// history is a map lookup instead of a full git log walk.
//
// Nothing here runs automatically. The index is built only when
// BuildSearchIndex is called explicitly (a Settings action the
// user opted into, like WriteCommitGraph); opening a repository
// or searching never builds it behind the user's back.
// RefreshSearchIndexIfStale (deepen5_index.go) is the opt-in
// auto-refresh half: it rebuilds an existing, stale index when
// the caller — having the user's opt-in — asks, and never
// creates one. SearchLogIndexed serves only a fresh index and reports
// usedIndex=false otherwise — missing, corrupt, oversized,
// wrong version, or stale — so the caller falls back to
// SearchLog and the answer is never silently out of date.
//
// Freshness is a fingerprint of everything the indexed rows
// depend on: HEAD's oid and symbolic target, every ref and its
// peeled target, and the worktree .mailmap (author names in the
// stored rows are mailmap-rewritten). Any commit, branch, tag,
// checkout or mailmap edit makes the index stale; it is then
// ignored until it is rebuilt (explicitly, or by an
// opted-in RefreshSearchIndexIfStale). Stash entries are not
// indexed: like SearchLog, results are raw branch-history
// commits with no stash rows spliced in.
//
// Query semantics (index v2) are substring AND,
// case-insensitive: the query splits into whitespace-separated
// terms, and every term must appear as a substring of the
// commit's subject, body or author (name or email) — "fix"
// matches "fixes". There is no regex, hash-prefix, branch,
// path or date filter here. A term of 3+ runes is answered
// from trigram postings plus substring verification; an
// all-CJK term of any length from unigram/bigram postings
// (CJK text has no word spacing) plus verification. A shorter
// non-CJK term, a tokenless query, or a bare hex hash-prefix
// reports usedIndex=false so the caller falls back to
// SearchLog rather than answering a different question than
// was asked. See deepen5_index.go.

const (
	// MaxSearchIndexCommits caps BuildSearchIndex: a history
	// larger than this is refused with ErrSearchIndexTooLarge
	// rather than writing an index whose build cost and memory
	// dwarf the searches it would speed up.
	MaxSearchIndexCommits = 300_000
	// MaxSearchIndexBytes caps the persisted index file. A
	// build that would exceed it is refused (nothing written);
	// a file found larger than this on disk is treated as
	// unusable, never loaded into memory.
	MaxSearchIndexBytes = 64 << 20

	searchIndexVersion = 2
	searchIndexName    = "searchindex.json"
)

// ErrSearchIndexTooLarge is BuildSearchIndex refusing a history
// past the commit or byte cap; the wrapped message names which
// cap and the measured size.
var ErrSearchIndexTooLarge = errors.New("search index too large")

// SearchIndexStats describes a built index: how many commits,
// distinct tokens and distinct trigrams it holds, the
// persisted file's size, and when it was built. Reused counts
// the commits whose tokenization a build carried over from
// the previous index unchanged (0 for a first build and for
// status reads of an existing index).
type SearchIndexStats struct {
	Commits  int
	Tokens   int
	Trigrams int
	Reused   int
	Bytes    int64
	BuiltAt  time.Time
}

// searchIndexFile is the persisted form. Version gates format
// changes: a file of any other version is ignored, not migrated
// (rebuilding is the migration; a v1 file is simply unusable
// until the user rebuilds). Commits are stored whole, in
// the Log's --topo-order, so a hit needs no second git call and
// results keep history order; Postings maps each token to the
// ascending indices of commits containing it, and Trigrams
// (v2) does the same for each lowercase trigram of the indexed
// fields, for substring candidate generation.
type searchIndexFile struct {
	Version     int              `json:"version"`
	Fingerprint string           `json:"fingerprint"`
	BuiltAt     time.Time        `json:"builtAt"`
	Commits     []Commit         `json:"commits"`
	Postings    map[string][]int `json:"postings"`
	Trigrams    map[string][]int `json:"trigrams"`
}

func (f *searchIndexFile) stats(bytes int64) SearchIndexStats {
	return SearchIndexStats{
		Commits:  len(f.Commits),
		Tokens:   len(f.Postings),
		Trigrams: len(f.Trigrams),
		Bytes:    bytes,
		BuiltAt:  f.BuiltAt,
	}
}

// BuildSearchIndex builds (or rebuilds) the index over the Log
// revision set — every branch, remote branch and tag, plus
// HEAD — and persists it atomically under .git/headlane. It is
// the only writer, and it runs only when called: the caller is
// responsible for the user's opt-in. A history over
// MaxSearchIndexCommits, or an index that would exceed
// MaxSearchIndexBytes, is refused with ErrSearchIndexTooLarge
// and nothing is written (a previous index, if any, is left as
// it was; its fingerprint decides whether it is still usable).
func (r *Repo) BuildSearchIndex(ctx context.Context) (SearchIndexStats, error) {
	if err := ctx.Err(); err != nil {
		return SearchIndexStats{}, err
	}
	// Fingerprint first: if refs move while the log runs, the
	// stored fingerprint is the older one and the result reads
	// as stale afterwards instead of fresh-but-wrong.
	fingerprint, err := r.searchIndexFingerprint(ctx)
	if err != nil {
		return SearchIndexStats{}, err
	}
	revs := r.searchIndexRevs(ctx)
	out, err := r.runner.Run(ctx, r.Root,
		append([]string{"rev-list", "--count"}, revs...)...)
	if err != nil {
		return SearchIndexStats{}, err
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return SearchIndexStats{}, fmt.Errorf("git rev-list --count: bad count %q", strings.TrimSpace(string(out)))
	}
	if count > MaxSearchIndexCommits {
		return SearchIndexStats{}, fmt.Errorf(
			"%w: %d commits exceeds the %d-commit cap; log search stays unindexed",
			ErrSearchIndexTooLarge, count, MaxSearchIndexCommits)
	}

	var commits []Commit
	if count > 0 {
		args := append([]string{"log", "--topo-order"}, revs...)
		args = append(args, logFormat)
		out, err = r.runner.Run(ctx, r.Root, args...)
		if err != nil {
			return SearchIndexStats{}, err
		}
		if commits, err = ParseLog(out); err != nil {
			return SearchIndexStats{}, err
		}
	}

	// Reuse the previous index's tokenization for commits
	// whose indexed text is unchanged, so a refresh after one
	// new commit does not re-tokenize the whole history. An
	// unusable previous index (missing, corrupt, older
	// version) simply means no reuse.
	var reuse searchIndexReuse
	if old, _, ok, _ := r.loadSearchIndex(ctx); ok {
		reuse = newSearchIndexReuse(old)
	}
	file := searchIndexFile{
		Version:     searchIndexVersion,
		Fingerprint: fingerprint,
		BuiltAt:     time.Now().UTC(),
		Commits:     commits,
		Postings:    make(map[string][]int),
		Trigrams:    make(map[string][]int),
	}
	reused := 0
	for i, c := range commits {
		tokens, trigrams, wasReused := reuse.forCommit(c)
		if wasReused {
			reused++
		}
		for _, token := range tokens {
			file.Postings[token] = append(file.Postings[token], i)
		}
		for _, tri := range trigrams {
			file.Trigrams[tri] = append(file.Trigrams[tri], i)
		}
	}
	data, err := json.Marshal(file)
	if err != nil {
		return SearchIndexStats{}, fmt.Errorf("search index: encode: %w", err)
	}
	data = append(data, '\n')
	if int64(len(data)) > MaxSearchIndexBytes {
		return SearchIndexStats{}, fmt.Errorf(
			"%w: %d commits would need %d bytes, over the %d-byte cap; log search stays unindexed",
			ErrSearchIndexTooLarge, len(commits), len(data), MaxSearchIndexBytes)
	}

	path, err := r.headlaneCacheFile(ctx, searchIndexName)
	if err != nil {
		return SearchIndexStats{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return SearchIndexStats{}, fmt.Errorf("search index: create %s: %w", filepath.Dir(path), err)
	}
	if err := atomicWriteFile(path, data, 0o644); err != nil {
		return SearchIndexStats{}, fmt.Errorf("search index: write %s: %w", path, err)
	}
	if info, err := os.Stat(path); err == nil {
		cacheSearchIndex(path, info, &file)
	}
	stats := file.stats(int64(len(data)))
	stats.Reused = reused
	return stats, nil
}

// SearchIndexStatus reports the persisted index and whether it
// is fresh (its fingerprint still matches the repository). No
// index, a corrupt one, an oversized one, or one of another
// format version all report zero stats, fresh=false, nil error:
// the remedy in every case is the same explicit rebuild, and a
// cache must never break the surface that displays it. A stale
// but readable index reports its real stats with fresh=false,
// so the UI can say "index from Tuesday, 12k commits — stale".
func (r *Repo) SearchIndexStatus(ctx context.Context) (SearchIndexStats, bool, error) {
	file, bytes, ok, err := r.loadSearchIndex(ctx)
	if err != nil || !ok {
		return SearchIndexStats{}, false, err
	}
	fresh, err := r.searchIndexFresh(ctx, file)
	if err != nil {
		return SearchIndexStats{}, false, err
	}
	return file.stats(bytes), fresh, nil
}

// SearchLogIndexed answers a substring-AND query from the
// index, newest first in the Log's topo order, at most limit
// commits (limit <= 0 means SearchLogDefaultLimit). Terms are
// whitespace-separated and case-insensitive; each must be a
// substring of the commit's subject, body or author. usedIndex
// is false — with no results and no error — whenever the index
// cannot honestly answer: missing, corrupt, oversized, wrong
// version, stale, a tokenless query, a bare hash-prefix, or a
// non-CJK term under 3 runes (no trigram to look up; all-CJK
// terms of any length are answered from bigram/unigram
// postings). The caller then falls back to SearchLog. A fresh
// index with no matches returns usedIndex=true and no commits;
// that emptiness is the answer, not a fallback signal.
func (r *Repo) SearchLogIndexed(ctx context.Context, query string, limit int) ([]Commit, bool, error) {
	return r.searchLogIndexed(ctx, query, limit)
}

// DeleteSearchIndex removes the persisted index — the opt-out
// half of the Settings action. No index is not an error.
func (r *Repo) DeleteSearchIndex(ctx context.Context) error {
	path, err := r.headlaneCacheFile(ctx, searchIndexName)
	if err != nil {
		return err
	}
	evictSearchIndex(path)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("search index: remove %s: %w", path, err)
	}
	return nil
}

// loadSearchIndex reads and validates the persisted index.
// ok=false (with nil error) covers every unusable shape —
// missing, oversized, corrupt, wrong version — because the
// caller's response is identical: fall back / offer a rebuild.
func (r *Repo) loadSearchIndex(ctx context.Context) (file *searchIndexFile, bytes int64, ok bool, err error) {
	path, err := r.headlaneCacheFile(ctx, searchIndexName)
	if err != nil {
		return nil, 0, false, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, false, nil // missing (or unreadable): unusable
	}
	if info.Size() > MaxSearchIndexBytes {
		return nil, 0, false, nil
	}
	if cached := cachedSearchIndex(path, info); cached != nil {
		return cached, info.Size(), true, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, false, nil
	}
	var decoded searchIndexFile
	if json.Unmarshal(data, &decoded) != nil || decoded.Version != searchIndexVersion {
		return nil, 0, false, nil
	}
	// Posting indices must address stored commits; a file that
	// fails this is corrupt however clean its JSON was.
	for _, postings := range []map[string][]int{decoded.Postings, decoded.Trigrams} {
		for _, list := range postings {
			for _, idx := range list {
				if idx < 0 || idx >= len(decoded.Commits) {
					return nil, 0, false, nil
				}
			}
		}
	}
	cacheSearchIndex(path, info, &decoded)
	return &decoded, info.Size(), true, nil
}

// The parsed index is cached in memory keyed by file path and
// validated by size+mtime, so repeated searches do not re-parse
// up to 64MiB of JSON each time; freshness against the
// repository is still checked per call via the fingerprint.
// Cached files are shared and must be treated as read-only —
// SearchLogIndexed only reads postings and copies Commit values
// out. One entry per repository ever searched, as with the
// status cache.
type searchIndexCacheEntry struct {
	size int64
	mod  time.Time
	file *searchIndexFile
}

var searchIndexCache = struct {
	sync.Mutex
	entries map[string]searchIndexCacheEntry
}{entries: make(map[string]searchIndexCacheEntry)}

func cachedSearchIndex(path string, info os.FileInfo) *searchIndexFile {
	searchIndexCache.Lock()
	defer searchIndexCache.Unlock()
	if entry, ok := searchIndexCache.entries[path]; ok &&
		entry.size == info.Size() && entry.mod.Equal(info.ModTime()) {
		return entry.file
	}
	return nil
}

func cacheSearchIndex(path string, info os.FileInfo, file *searchIndexFile) {
	searchIndexCache.Lock()
	defer searchIndexCache.Unlock()
	searchIndexCache.entries[path] = searchIndexCacheEntry{
		size: info.Size(), mod: info.ModTime(), file: file,
	}
}

func evictSearchIndex(path string) {
	searchIndexCache.Lock()
	defer searchIndexCache.Unlock()
	delete(searchIndexCache.entries, path)
}

func (r *Repo) searchIndexFresh(ctx context.Context, file *searchIndexFile) (bool, error) {
	fingerprint, err := r.searchIndexFingerprint(ctx)
	if err != nil {
		return false, err
	}
	return fingerprint == file.Fingerprint, nil
}

// searchIndexRevs is the Log revision set, with HEAD decided by
// a fresh read: Repo.Head is the Open-time value, and a
// repository opened empty then committed to (or detached)
// outside this process must still index HEAD.
func (r *Repo) searchIndexRevs(ctx context.Context) []string {
	revs := []string{"--branches", "--remotes", "--tags"}
	if r.headOID(ctx) != "" {
		revs = append(revs, "HEAD")
	}
	return revs
}

// searchIndexFingerprint hashes everything the stored rows
// depend on: HEAD's oid, HEAD's symbolic target (a checkout of
// the same commit changes the "HEAD -> branch" decoration),
// every ref with its peeled target, and the .mailmap that
// rewrites author names. mailmap.file / mailmap.blob config is
// not covered, as with the authors cache.
func (r *Repo) searchIndexFingerprint(ctx context.Context) (string, error) {
	refs, err := r.runner.Run(ctx, r.Root, "for-each-ref",
		"--format=%(refname)%00%(objectname)%00%(*objectname)")
	if err != nil {
		return "", err
	}
	symbolic := ""
	head := ""
	if out, err := r.runner.Run(ctx, r.Root,
		"symbolic-ref", "--quiet", "HEAD"); err == nil {
		symbolic = strings.TrimSpace(string(out))
		// HEAD's oid is the symbolic target's ref target, read
		// from the for-each-ref output above instead of a third
		// git process; an unborn branch simply has no entry.
		for _, line := range strings.Split(string(refs), "\n") {
			if name, oid, ok := strings.Cut(line, "\x00"); ok && name == symbolic {
				head, _, _ = strings.Cut(oid, "\x00")
				break
			}
		}
	} else {
		head = r.headOID(ctx) // detached HEAD
	}
	h := sha256.New()
	h.Write([]byte(head))
	h.Write([]byte{0})
	h.Write([]byte(symbolic))
	h.Write([]byte{0})
	h.Write(refs)
	if mailmap, err := os.ReadFile(filepath.Join(r.Root, ".mailmap")); err == nil {
		h.Write([]byte{0})
		h.Write(mailmap)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// commitTokens is the distinct token set one commit is indexed
// under: subject, body, author name and author email.
func commitTokens(c Commit) []string {
	seen := map[string]bool{}
	var tokens []string
	for _, field := range []string{c.Subject, c.Body, c.Author, c.AuthorEmail} {
		for _, token := range indexTokens(field) {
			if !seen[token] {
				seen[token] = true
				tokens = append(tokens, token)
			}
		}
	}
	return tokens
}

// queryTokens tokenizes a query the way indexTokens tokenizes a
// document, except a CJK run of 2+ characters yields bigrams
// only: the bigram already implies its unigrams, and requiring
// both would only add posting lists to intersect.
func queryTokens(query string) []string {
	seen := map[string]bool{}
	var tokens []string
	for _, run := range tokenRuns(query) {
		var parts []string
		if isCJKRun(run) && len(run) > 1 {
			for i := 0; i+1 < len(run); i++ {
				parts = append(parts, string(run[i:i+2]))
			}
		} else {
			parts = indexTokens(string(run))
		}
		for _, token := range parts {
			if !seen[token] {
				seen[token] = true
				tokens = append(tokens, token)
			}
		}
	}
	return tokens
}

// indexTokens splits text into lowercase tokens: maximal runs
// of letters/digits, with a CJK run expanded to its unigrams
// and adjacent bigrams (Chinese/Japanese/Korean text has no
// spaces to split on). Tokens are capped at 64 runes — a longer
// run is truncated, which can only merge two pathological
// tokens, never invent a match for a normal query.
func indexTokens(text string) []string {
	var tokens []string
	for _, run := range tokenRuns(text) {
		if isCJKRun(run) {
			for i, r := range run {
				tokens = append(tokens, string(r))
				if i+1 < len(run) {
					tokens = append(tokens, string(run[i:i+2]))
				}
			}
			continue
		}
		if len(run) > 64 {
			run = run[:64]
		}
		tokens = append(tokens, string(run))
	}
	return tokens
}

// tokenRuns splits text into lowercase letter/digit runs, with
// CJK characters always in runs of their own so a mixed
// "fix登录bug" yields "fix", "登录", "bug".
func tokenRuns(text string) [][]rune {
	var runs [][]rune
	var cur []rune
	curCJK := false
	flush := func() {
		if len(cur) > 0 {
			runs = append(runs, cur)
			cur = nil
		}
	}
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		cjk := isCJK(r)
		if len(cur) > 0 && cjk != curCJK {
			flush()
		}
		curCJK = cjk
		cur = append(cur, unicode.ToLower(r))
	}
	flush()
	return runs
}

func isCJKRun(run []rune) bool {
	return len(run) > 0 && isCJK(run[0])
}

// isCJK covers the Han, Hiragana, Katakana and Hangul blocks —
// the scripts written without word spaces.
func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}
