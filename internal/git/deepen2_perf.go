package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Performance and repository-shape engine pieces: commit-graph
// inspection and explicit writing, a cached author index, a
// short-TTL status cache, a cached signature-verdict batch API,
// and shallow / partial-clone state with deepen and unshallow.
//
// Nothing here runs automatically. In particular the commit-graph
// is only ever written when WriteCommitGraph is called explicitly
// (a UI button, a settings action): opening a repository, loading
// the Log and refreshing status never write one behind the user's
// back, however much it would speed those operations up.

// gitPath resolves a path inside the git directory the way git
// itself does (git rev-parse --git-path), so per-worktree and
// common-directory files land where git puts them in linked
// worktrees and submodules too.
func (r *Repo) gitPath(ctx context.Context, rel string) (string, error) {
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--git-path", rel)
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	return filepath.Clean(p), nil
}

// headOID is HEAD's current commit hash, read fresh (the Repo's
// Head field is the value at Open time and goes stale when a
// commit lands outside this process). "" when HEAD is unborn.
func (r *Repo) headOID(ctx context.Context) string {
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// headlaneCacheFile is one cache file under .git/headlane (the
// per-worktree state directory changelists and shelves already
// use). The directory is created by writers, never by readers.
func (r *Repo) headlaneCacheFile(ctx context.Context, name string) (string, error) {
	dir, err := r.headlaneDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// readCacheJSON loads a cache file into v. A missing or corrupt
// cache is not an error: it reports false and the caller
// recomputes, because a cache must never be able to break the
// operation it accelerates.
func readCacheJSON(file string, v any) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	return json.Unmarshal(data, v) == nil
}

// writeCacheJSON persists a cache file atomically, best effort:
// failures are swallowed by design (see readCacheJSON) — the
// caller already has the real answer, only the next call's speed
// is at stake.
func writeCacheJSON(file string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	_ = atomicWriteFile(file, append(data, '\n'), 0o644)
}

// --- Commit-graph -------------------------------------------------

// CommitGraphInfo describes the repository's commit-graph file(s):
// whether one exists, where, how large, and how fresh. It is the
// read side of a "commit-graph: present, 1.2 MB, written 3 days
// ago — Rewrite" settings row.
type CommitGraphInfo struct {
	// Exists reports whether git has a commit-graph to read: the
	// single file, a chain, or both.
	Exists bool
	// Path is the single commit-graph file, or the chain
	// directory when Chained. When no graph exists it is still
	// the path the single file would occupy.
	Path string
	// Size is the total bytes of the graph file(s) on disk.
	Size int64
	// ModTime is the newest graph file's modification time, the
	// zero time when no graph exists.
	ModTime time.Time
	// Chained reports a split commit-graph chain
	// (objects/info/commit-graphs/), the form incremental writes
	// produce.
	Chained bool
}

// CommitGraphInfo stats the commit-graph without touching it. A
// repository with no graph is Exists false, not an error.
func (r *Repo) CommitGraphInfo(ctx context.Context) (CommitGraphInfo, error) {
	single, err := r.gitPath(ctx, "objects/info/commit-graph")
	if err != nil {
		return CommitGraphInfo{}, err
	}
	info := CommitGraphInfo{Path: single}
	if st, err := os.Stat(single); err == nil && !st.IsDir() {
		info.Exists = true
		info.Size += st.Size()
		info.ModTime = st.ModTime()
	}
	chainDir, err := r.gitPath(ctx, "objects/info/commit-graphs")
	if err != nil {
		return CommitGraphInfo{}, err
	}
	entries, err := os.ReadDir(chainDir)
	if err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if name != "commit-graph-chain" && !strings.HasSuffix(name, ".graph") {
				continue
			}
			st, err := entry.Info()
			if err != nil || st.IsDir() {
				continue
			}
			if name == "commit-graph-chain" {
				info.Chained = true
				info.Path = chainDir
			}
			info.Exists = true
			info.Size += st.Size()
			if st.ModTime().After(info.ModTime) {
				info.ModTime = st.ModTime()
			}
		}
	}
	return info, nil
}

// WriteCommitGraph runs git commit-graph write --reachable: every
// commit reachable from any ref (and HEAD) goes into the graph,
// which then speeds up rev-list, log and merge-base walks. It is
// explicit-only by design — no other engine call invokes it, and
// the UI must not call it on open or refresh; writing can take a
// while on a large history and the user asked for it or they did
// not. An empty repository succeeds and writes nothing useful.
func (r *Repo) WriteCommitGraph(ctx context.Context) error {
	_, err := r.runner.Run(ctx, r.Root, "commit-graph", "write", "--reachable")
	return err
}

// --- Author index -------------------------------------------------

// AuthorInfo is one author identity and its commit count, as git
// shortlog groups them: by name and email together, after mailmap
// rewriting.
type AuthorInfo struct {
	Name  string
	Email string
	Count int
}

type authorsCache struct {
	Version     int               `json:"version"`
	Fingerprint string            `json:"fingerprint"`
	Authors     []authorCacheItem `json:"authors"`
}

type authorCacheItem struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Count int    `json:"count"`
}

// Authors returns every author in the repository's history with
// commit counts, most commits first (git shortlog -sne --all, so
// every ref counts — including refs/stash when a stash exists,
// which is git's --all semantics, kept rather than second-guessed).
// It backs a Log author filter that lists the whole history's
// authors, not just the loaded page's.
//
// The result is cached in .git/headlane/authors.json keyed by a
// fingerprint of HEAD, every ref's target (for-each-ref, peeled
// tags included) and the worktree .mailmap: any commit, branch,
// tag or mailmap change changes the fingerprint and the stale
// cache is ignored and overwritten. A missing or corrupt cache is
// recomputed silently, and a cache write failure never fails the
// call. mailmap.file / mailmap.blob config changes are the one
// input the fingerprint does not cover. An empty repository
// returns an empty list, not an error.
func (r *Repo) Authors(ctx context.Context) ([]AuthorInfo, error) {
	fingerprint, err := r.authorsFingerprint(ctx)
	if err != nil {
		return nil, err
	}
	file, fileErr := r.headlaneCacheFile(ctx, "authors.json")
	if fileErr == nil {
		var cache authorsCache
		if readCacheJSON(file, &cache) && cache.Version == 1 &&
			cache.Fingerprint == fingerprint {
			authors := make([]AuthorInfo, 0, len(cache.Authors))
			for _, a := range cache.Authors {
				authors = append(authors, AuthorInfo(a))
			}
			return authors, nil
		}
	}

	out, err := r.runner.Run(ctx, r.Root, "shortlog", "-sne", "--all")
	if err != nil {
		return nil, err
	}
	authors, err := parseShortlog(out)
	if err != nil {
		return nil, err
	}
	if fileErr == nil {
		cache := authorsCache{Version: 1, Fingerprint: fingerprint}
		for _, a := range authors {
			cache.Authors = append(cache.Authors, authorCacheItem(a))
		}
		writeCacheJSON(file, cache)
	}
	return authors, nil
}

// authorsFingerprint hashes everything shortlog --all reads: HEAD
// (which --all includes beyond the refs), every ref and its peeled
// target, and the .mailmap that rewrites the names it prints.
func (r *Repo) authorsFingerprint(ctx context.Context) (string, error) {
	refs, err := r.runner.Run(ctx, r.Root, "for-each-ref",
		"--format=%(refname)%00%(objectname)%00%(*objectname)")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write([]byte(r.headOID(ctx)))
	h.Write([]byte{0})
	h.Write(refs)
	if mailmap, err := os.ReadFile(filepath.Join(r.Root, ".mailmap")); err == nil {
		h.Write([]byte{0})
		h.Write(mailmap)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// parseShortlog parses `git shortlog -sne` output: one
// "  count\tName <email>" line per author, in git's order.
func parseShortlog(out []byte) ([]AuthorInfo, error) {
	authors := []AuthorInfo{}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		countText, rest, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, fmt.Errorf("git shortlog: malformed line %q", line)
		}
		count, err := strconv.Atoi(strings.TrimSpace(countText))
		if err != nil {
			return nil, fmt.Errorf("git shortlog: bad count in line %q", line)
		}
		author := AuthorInfo{Count: count}
		if i := strings.LastIndex(rest, " <"); i >= 0 && strings.HasSuffix(rest, ">") {
			author.Name = rest[:i]
			author.Email = rest[i+2 : len(rest)-1]
		} else {
			author.Name = strings.TrimSpace(rest)
		}
		authors = append(authors, author)
	}
	return authors, nil
}

// --- Status cache -------------------------------------------------

// StatusCacheTTL bounds how long StatusCached may serve a status
// without re-running git status.
const StatusCacheTTL = 2 * time.Second

// statusCacheNow is the cache's clock, replaceable in tests.
var statusCacheNow = time.Now

type statusCacheEntry struct {
	indexPath   string
	fingerprint string
	// valid distinguishes "cached clean tree" (changes nil,
	// which is what Status returns for one) from "no cache".
	valid   bool
	changes []Change
	at      time.Time
	hits    int64
	misses  int64
}

// The status cache is package-level, keyed by worktree root, so
// every Repo opened on the same tree shares it (the UI reopens
// the Repo on refresh; a per-Repo cache would never hit). It
// holds one entry per root ever queried — bounded by the number
// of repositories opened in a session.
var statusCache = struct {
	sync.Mutex
	entries map[string]*statusCacheEntry
}{entries: make(map[string]*statusCacheEntry)}

// StatusCached is Status with a short-lived cache for callers
// that ask in bursts (watcher refreshes, panel redraws): within
// StatusCacheTTL of the last computation it returns that result
// instead of re-running git status — unless the fingerprint moved,
// in which case it recomputes immediately. The fingerprint is
// HEAD's oid (read fresh) plus the index file's size and mtime,
// so a commit, checkout, stage or unstage anywhere invalidates
// at once.
//
// What the fingerprint cannot see is a bare worktree edit (or a
// .gitignore change): no file content is hashed, because hashing
// the inputs costs what git status costs. A worktree-only change
// is therefore visible at most StatusCacheTTL late. Callers that
// need the exact current answer — after their own operation, or
// before committing — must use Status, or call
// InvalidateStatusCache first. The returned slice is a copy;
// mutating it cannot poison the cache.
func (r *Repo) StatusCached(ctx context.Context) ([]Change, error) {
	fingerprint, err := r.statusFingerprint(ctx)
	if err != nil {
		return nil, err
	}
	now := statusCacheNow()

	statusCache.Lock()
	entry := statusCache.entries[r.Root]
	if entry != nil && entry.valid &&
		entry.fingerprint == fingerprint &&
		now.Sub(entry.at) < StatusCacheTTL {
		entry.hits++
		changes := append([]Change(nil), entry.changes...)
		statusCache.Unlock()
		return changes, nil
	}
	if entry == nil {
		entry = &statusCacheEntry{}
		statusCache.entries[r.Root] = entry
	}
	entry.misses++
	statusCache.Unlock()

	changes, err := r.Status(ctx)
	if err != nil {
		return nil, err
	}
	// Re-read the fingerprint after the status run: git status
	// itself refreshes the index's stat cache, rewriting the
	// index file, so the pre-run fingerprint would mismatch on
	// the very next call and the cache would never hit. The
	// stored fingerprint is the post-run one; a stage landing
	// during the run itself is then visible at most one TTL
	// late, the same bound bare worktree edits already have.
	if after, err := r.statusFingerprint(ctx); err == nil {
		fingerprint = after
	}
	statusCache.Lock()
	entry.fingerprint = fingerprint
	entry.valid = true
	entry.changes = append([]Change(nil), changes...)
	entry.at = statusCacheNow()
	statusCache.Unlock()
	return changes, nil
}

// statusFingerprint is HEAD's oid plus the index file's identity
// (size and mtime; "none" before the first stage creates it).
// The index path is resolved once per root and kept in the entry.
func (r *Repo) statusFingerprint(ctx context.Context) (string, error) {
	statusCache.Lock()
	entry := statusCache.entries[r.Root]
	indexPath := ""
	if entry != nil {
		indexPath = entry.indexPath
	}
	statusCache.Unlock()

	if indexPath == "" {
		resolved, err := r.gitPath(ctx, "index")
		if err != nil {
			return "", err
		}
		indexPath = resolved
		statusCache.Lock()
		entry = statusCache.entries[r.Root]
		if entry == nil {
			entry = &statusCacheEntry{}
			statusCache.entries[r.Root] = entry
		}
		entry.indexPath = indexPath
		statusCache.Unlock()
	}

	indexID := "none"
	if st, err := os.Stat(indexPath); err == nil {
		indexID = fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
	}
	return r.headOID(ctx) + "|" + indexID, nil
}

// InvalidateStatusCache drops this worktree's cached status so
// the next StatusCached recomputes. The UI calls it after its own
// mutating operations and on watcher events it knows are real;
// hit/miss counters survive, for diagnostics.
func (r *Repo) InvalidateStatusCache() {
	statusCache.Lock()
	defer statusCache.Unlock()
	if entry := statusCache.entries[r.Root]; entry != nil {
		entry.valid = false
		entry.changes = nil
		entry.fingerprint = ""
		entry.at = time.Time{}
	}
}

// StatusCacheStats reports this worktree's StatusCached hit and
// miss counts since the process started (0, 0 when never asked).
func (r *Repo) StatusCacheStats() (hits, misses int64) {
	statusCache.Lock()
	defer statusCache.Unlock()
	if entry := statusCache.entries[r.Root]; entry != nil {
		return entry.hits, entry.misses
	}
	return 0, 0
}

// --- Signature verdict cache --------------------------------------

// SignatureInfo is one commit's signature verdict: git's %G? code
// (see Commit.Signature) and the signer %GS reported.
type SignatureInfo struct {
	Hash   string
	Code   string
	Signer string
}

// Badge is the one-glyph Log mark for this verdict, as
// Commit.SignatureBadge.
func (s SignatureInfo) Badge() string {
	return Commit{Signature: s.Code, Signer: s.Signer}.SignatureBadge()
}

// Description is the honest sentence behind the badge, as
// Commit.SignatureDescription.
func (s SignatureInfo) Description() string {
	return Commit{Signature: s.Code, Signer: s.Signer}.SignatureDescription()
}

type sigCache struct {
	Version int                      `json:"version"`
	Entries map[string]sigCacheEntry `json:"entries"`
}

type sigCacheEntry struct {
	Code   string `json:"code"`
	Signer string `json:"signer,omitempty"`
}

// cacheableSignatureCode reports whether a %G? verdict is
// definitive enough to cache against the immutable commit hash.
// E (cannot be checked — key missing) is not: importing the key
// can turn it into a real verdict, so it is re-asked every time.
// The rest are cached as first checked; note a key can expire or
// be revoked after a G/U verdict is cached, so the cache is a
// record of the verdict when first seen, and deleting
// .git/headlane/sigcache.json forces a recheck.
func cacheableSignatureCode(code string) bool {
	switch code {
	case "G", "B", "U", "X", "Y", "R", "N":
		return true
	}
	return false
}

func isFullHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// SignaturesFor returns the signature verdict for each commit in
// hashes, keyed by full commit hash. Inputs may be full hashes
// (the Log's, the common case) or anything rev-parse resolves to
// a commit — a short hash, a branch, HEAD~2 — which is resolved
// first so the cache key is always the immutable full hash.
// Duplicates collapse. An unresolvable input is an error naming
// it; an empty input returns an empty map without calling git.
//
// Definitive verdicts (see cacheableSignatureCode) persist in
// .git/headlane/sigcache.json, so a page of already-seen commits
// costs no gpg subprocesses at all; only the uncached remainder
// is queried, in one git log --no-walk batch. E verdicts are
// never cached. A missing or corrupt cache is recomputed
// silently and a cache write failure never fails the call. The
// Log's own per-row Signature field is unchanged — this batch
// API is for callers decorating commits they already hold.
func (r *Repo) SignaturesFor(ctx context.Context, hashes []string) (map[string]SignatureInfo, error) {
	result := make(map[string]SignatureInfo, len(hashes))
	if len(hashes) == 0 {
		return result, nil
	}

	// Resolve to full hashes, deduplicated, input order kept.
	var full []string
	seen := make(map[string]bool, len(hashes))
	for _, hash := range hashes {
		resolved, err := r.resolveCommitHash(ctx, hash)
		if err != nil {
			return nil, err
		}
		if !seen[resolved] {
			seen[resolved] = true
			full = append(full, resolved)
		}
	}

	file, fileErr := r.headlaneCacheFile(ctx, "sigcache.json")
	cache := sigCache{Version: 1, Entries: map[string]sigCacheEntry{}}
	if fileErr == nil {
		readCacheJSON(file, &cache)
		if cache.Entries == nil {
			cache.Entries = map[string]sigCacheEntry{}
		}
		cache.Version = 1
	}

	var uncached []string
	for _, hash := range full {
		if entry, ok := cache.Entries[hash]; ok && cacheableSignatureCode(entry.Code) {
			result[hash] = SignatureInfo{Hash: hash, Code: entry.Code, Signer: entry.Signer}
		} else {
			uncached = append(uncached, hash)
		}
	}

	newDefinitive := false
	for start := 0; start < len(uncached); start += 200 {
		end := min(start+200, len(uncached))
		args := append([]string{"log", "--no-walk",
			"--format=%H%x00%G?%x00%GS%x1e"}, uncached[start:end]...)
		out, err := r.runner.Run(ctx, r.Root, args...)
		if err != nil {
			return nil, err
		}
		found := 0
		for _, record := range strings.Split(string(out), "\x1e") {
			record = strings.Trim(record, "\n")
			if record == "" {
				continue
			}
			fields := strings.Split(record, "\x00")
			if len(fields) != 3 {
				return nil, fmt.Errorf("git log signature query: malformed record %q", record)
			}
			found++
			info := SignatureInfo{Hash: fields[0], Code: fields[1], Signer: fields[2]}
			result[info.Hash] = info
			if cacheableSignatureCode(info.Code) {
				cache.Entries[info.Hash] = sigCacheEntry{Code: info.Code, Signer: info.Signer}
				newDefinitive = true
			}
		}
		if found != end-start {
			return nil, fmt.Errorf("git log signature query: got %d verdicts for %d commits",
				found, end-start)
		}
	}
	if newDefinitive && fileErr == nil {
		writeCacheJSON(file, cache)
	}
	return result, nil
}

// resolveCommitHash turns one SignaturesFor input into a full
// commit hash. A full hash is trusted as-is (the log query then
// judges whether it names a commit); anything else goes through
// rev-parse, with flag-shaped and whitespace-bearing inputs
// refused before git sees them.
func (r *Repo) resolveCommitHash(ctx context.Context, hash string) (string, error) {
	if isFullHash(hash) {
		return strings.ToLower(hash), nil
	}
	if hash == "" || strings.HasPrefix(hash, "-") ||
		strings.ContainsFunc(hash, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return "", fmt.Errorf("invalid commit hash: %q", hash)
	}
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", hash+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("commit %q not found", hash)
	}
	return strings.TrimSpace(string(out)), nil
}

// --- Shallow and partial clones -----------------------------------

// ShallowInfo describes a shallow clone's current shape.
type ShallowInfo struct {
	// Shallow reports whether history is truncated at a shallow
	// boundary (git rev-parse --is-shallow-repository).
	Shallow bool
	// Depth is the visible first-parent depth of HEAD — how many
	// commits of first-parent history are present — which is the
	// clone's depth as deepened so far. 0 when not shallow (the
	// full depth is then just the history) or HEAD is unborn.
	Depth int
	// Boundary is the number of shallow-boundary commits
	// (.git/shallow lines): 1 for a plain --depth clone, more
	// after fetching other branches shallowly.
	Boundary int
	// Remote is the remote deepen/unshallow would fetch from by
	// git's defaults: the current branch's remote, else origin,
	// else the first remote. "" when the repository has none.
	Remote string
}

// IsShallow reports whether this is a shallow clone.
func (r *Repo) IsShallow(ctx context.Context) (bool, error) {
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

// ShallowInfo reads the shallow state; a complete repository is
// Shallow false with the Remote still resolved, not an error.
func (r *Repo) ShallowInfo(ctx context.Context) (ShallowInfo, error) {
	shallow, err := r.IsShallow(ctx)
	if err != nil {
		return ShallowInfo{}, err
	}
	info := ShallowInfo{Shallow: shallow, Remote: r.fetchRemote(ctx)}
	if !shallow {
		return info, nil
	}
	if boundary, err := r.gitPath(ctx, "shallow"); err == nil {
		if data, err := os.ReadFile(boundary); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.TrimSpace(line) != "" {
					info.Boundary++
				}
			}
		}
	}
	if r.headOID(ctx) != "" {
		out, err := r.runner.Run(ctx, r.Root,
			"rev-list", "--first-parent", "--count", "HEAD")
		if err != nil {
			return ShallowInfo{}, err
		}
		depth, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			return ShallowInfo{}, fmt.Errorf("git rev-list --count: bad count %q",
				strings.TrimSpace(string(out)))
		}
		info.Depth = depth
	}
	return info, nil
}

// fetchRemote resolves the remote a plain git fetch would use:
// the current branch's configured remote, else origin when it
// exists, else the first remote, else "".
func (r *Repo) fetchRemote(ctx context.Context) string {
	if out, err := r.runner.Run(ctx, r.Root,
		"symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		if branch := strings.TrimSpace(string(out)); branch != "" {
			if remote := r.configValue(ctx, "branch."+branch+".remote"); remote != "" {
				return remote
			}
		}
	}
	out, err := r.runner.Run(ctx, r.Root, "remote")
	if err != nil {
		return ""
	}
	remotes := strings.Fields(string(out))
	for _, remote := range remotes {
		if remote == "origin" {
			return remote
		}
	}
	if len(remotes) > 0 {
		return remotes[0]
	}
	return ""
}

// Unshallow fetches the rest of history (git fetch --unshallow,
// from git's default remote), turning a shallow clone complete.
// It refuses a repository that is not shallow, naming that fact,
// instead of relaying git's fatal. Network and credential
// failures come back verbatim; with GIT_TERMINAL_PROMPT=0 a
// credential prompt is an error, never a hang.
func (r *Repo) Unshallow(ctx context.Context) error {
	shallow, err := r.IsShallow(ctx)
	if err != nil {
		return err
	}
	if !shallow {
		return fmt.Errorf("repository is not shallow; nothing to unshallow")
	}
	_, err = r.runner.Run(ctx, r.Root, "fetch", "--unshallow")
	return err
}

// Deepen fetches n more commits of history (git fetch
// --deepen=n, from git's default remote). n must be positive and
// the repository must be shallow — deepening a complete
// repository is refused here rather than silently fetching.
func (r *Repo) Deepen(ctx context.Context, n int) error {
	if n <= 0 {
		return fmt.Errorf("deepen count must be positive, got %d", n)
	}
	shallow, err := r.IsShallow(ctx)
	if err != nil {
		return err
	}
	if !shallow {
		return fmt.Errorf("repository is not shallow; nothing to deepen")
	}
	_, err = r.runner.Run(ctx, r.Root, "fetch", "--deepen="+strconv.Itoa(n))
	return err
}

// PartialCloneInfo describes a partial (blobless/treeless) clone's
// promisor setup, for display. Headlane reads it; it does not
// change filters or fetch missing objects on its own — git
// lazy-fetches those through the promisor remote as operations
// need them.
type PartialCloneInfo struct {
	// Partial reports whether a promisor remote is configured.
	Partial bool
	// PromisorRemote is the promisor remote's name: the
	// extensions.partialclone value when set, else the first
	// remote with promisor=true. "" when not partial.
	PromisorRemote string
	// Filter is that remote's partialclonefilter ("blob:none",
	// "tree:0", …), "" when none is recorded.
	Filter string
}

// PartialCloneInfo reads the promisor configuration
// (remote.<name>.promisor / .partialclonefilter and
// extensions.partialclone). A normal clone is Partial false, not
// an error.
func (r *Repo) PartialCloneInfo(ctx context.Context) (PartialCloneInfo, error) {
	out, err := r.runner.Run(ctx, r.Root, "config", "--list", "-z")
	if err != nil {
		return PartialCloneInfo{}, err
	}
	var info PartialCloneInfo
	var promisors []string
	filters := map[string]string{}
	for _, entry := range strings.Split(string(out), "\x00") {
		key, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			continue
		}
		switch {
		case key == "extensions.partialclone":
			info.PromisorRemote = value
		case strings.HasPrefix(key, "remote.") && strings.HasSuffix(key, ".promisor"):
			if isGitTrue(value) {
				promisors = append(promisors,
					strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".promisor"))
			}
		case strings.HasPrefix(key, "remote.") && strings.HasSuffix(key, ".partialclonefilter"):
			filters[strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".partialclonefilter")] = value
		}
	}
	if info.PromisorRemote == "" && len(promisors) > 0 {
		sort.Strings(promisors)
		info.PromisorRemote = promisors[0]
	}
	info.Partial = info.PromisorRemote != ""
	info.Filter = filters[info.PromisorRemote]
	return info, nil
}

// isGitTrue reads a config boolean the way git does.
func isGitTrue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "yes", "on", "1", "":
		return true
	}
	return false
}
