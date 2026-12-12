package git

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Git LFS depth: tracking patterns, file locking, and the
// pointer-vs-content comparison. Track/untrack edit .gitattributes
// through git-lfs itself (the file then needs committing like any
// change, and already-committed files are NOT converted — that is
// `git lfs migrate`, deliberately not offered: it rewrites
// history). Locks talk to the LFS server through git-lfs; a
// server without locking answers with its own error, verbatim.
// Every operation refuses up front when git-lfs is missing, with
// the install hint, instead of git's "not a git command".

func validLFSPattern(pattern string) (string, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return "", fmt.Errorf("enter a pattern to track, e.g. *.bin or assets/**")
	}
	if strings.HasPrefix(pattern, "-") {
		return "", fmt.Errorf("pattern cannot start with '-': %q", pattern)
	}
	if strings.ContainsAny(pattern, "\n\r\x00") {
		return "", fmt.Errorf("pattern contains control characters: %q", pattern)
	}
	return pattern, nil
}

func validLFSPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("enter a file path inside this repository")
	}
	if strings.HasPrefix(p, "-") || strings.ContainsAny(p, "\n\r\x00") {
		return "", fmt.Errorf("bad LFS file path: %q", p)
	}
	clean := path.Clean(filepath.ToSlash(p))
	if clean == "." || path.IsAbs(clean) || clean == ".." ||
		strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("LFS path must stay inside the repository: %q", p)
	}
	return clean, nil
}

// lfsRun is one captured `git lfs …` call with the missing-tool
// gate and verbatim errors.
func (r *Repo) lfsRun(ctx context.Context, args ...string) (string, error) {
	if _, ok := r.lfsVersion(ctx); !ok {
		return "", lfsNotInstalled()
	}
	full := append([]string{"lfs"}, args...)
	capture, err := runGitCapture(ctx, r.Root, "", full...)
	if err != nil {
		return "", err
	}
	if capture.exitCode != 0 {
		return "", capture.verbatimError(full)
	}
	return capture.combined(), nil
}

// LFSTrack adds pattern to .gitattributes (git lfs track) and
// returns git-lfs's output. The .gitattributes change is a
// working-tree change to commit; files already committed are
// not converted (no migrate — see the file header).
func (r *Repo) LFSTrack(ctx context.Context, pattern string) (string, error) {
	pattern, err := validLFSPattern(pattern)
	if err != nil {
		return "", err
	}
	return r.lfsRun(ctx, "track", pattern)
}

// LFSUntrack removes pattern from .gitattributes (git lfs
// untrack). Files already stored in LFS stay in LFS; only
// future commits of matching files stop being pointers.
func (r *Repo) LFSUntrack(ctx context.Context, pattern string) (string, error) {
	pattern, err := validLFSPattern(pattern)
	if err != nil {
		return "", err
	}
	return r.lfsRun(ctx, "untrack", pattern)
}

// LFSLockEntry is one file lock on the LFS server.
type LFSLockEntry struct {
	ID       string
	Path     string
	Owner    string
	LockedAt string // as the server reported it, "" when absent
}

// LFSLocks lists the locks the LFS server holds (git lfs locks
// --json, falling back to the text form on a git-lfs too old for
// --json). A remote without LFS locking is git-lfs's error
// verbatim — the caller shows it as "locks unavailable", never
// as an empty list pretending nobody holds a lock.
func (r *Repo) LFSLocks(ctx context.Context) ([]LFSLockEntry, error) {
	if _, ok := r.lfsVersion(ctx); !ok {
		return nil, lfsNotInstalled()
	}
	capture, err := runGitCapture(ctx, r.Root, "", "lfs", "locks", "--json")
	if err != nil {
		return nil, err
	}
	if capture.exitCode == 0 {
		return parseLFSLocksJSON(capture.stdout)
	}
	jsonErr := capture.verbatimError([]string{"lfs", "locks", "--json"})
	// Old git-lfs: --json is an unknown flag. Retry in text form;
	// any other failure (no locking on the server, auth) would
	// fail the same way, and the JSON attempt's error is the
	// one to show then.
	text, err := r.lfsRun(ctx, "locks")
	if err != nil {
		return nil, jsonErr
	}
	return parseLFSLocksText(text), nil
}

func parseLFSLocksJSON(out string) ([]LFSLockEntry, error) {
	out = strings.TrimSpace(out)
	if out == "" || out == "null" {
		return nil, nil
	}
	var raw []struct {
		ID    string `json:"id"`
		Path  string `json:"path"`
		Owner struct {
			Name string `json:"name"`
		} `json:"owner"`
		LockedAt string `json:"locked_at"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, fmt.Errorf("git lfs locks --json: unreadable output: %w", err)
	}
	locks := make([]LFSLockEntry, 0, len(raw))
	for _, entry := range raw {
		locks = append(locks, LFSLockEntry{
			ID: entry.ID, Path: entry.Path,
			Owner: entry.Owner.Name, LockedAt: entry.LockedAt,
		})
	}
	return locks, nil
}

// parseLFSLocksText reads the human form:
//
//	path/to/file.bin	owner	ID:123
//
// Columns are tab- or space-separated; the ID: field ends the
// line, the path is the first field, the owner is what remains.
func parseLFSLocksText(out string) []LFSLockEntry {
	var locks []LFSLockEntry
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		lock := LFSLockEntry{Path: fields[0]}
		rest := fields[1:]
		if last := rest[len(rest)-1]; strings.HasPrefix(last, "ID:") {
			lock.ID = strings.TrimPrefix(last, "ID:")
			rest = rest[:len(rest)-1]
		}
		lock.Owner = strings.Join(rest, " ")
		locks = append(locks, lock)
	}
	return locks
}

// LFSLock locks path on the LFS server (git lfs lock), so
// others see it is being edited. The file should be LFS-tracked;
// git-lfs says so verbatim when it is not.
func (r *Repo) LFSLock(ctx context.Context, p string) (string, error) {
	p, err := validLFSPath(p)
	if err != nil {
		return "", err
	}
	return r.lfsRun(ctx, "lock", p)
}

// LFSUnlock releases the lock on path (git lfs unlock).
// force releases somebody else's lock — the caller confirms
// first, naming that consequence; without force, unlocking
// another user's lock is git-lfs's refusal verbatim.
func (r *Repo) LFSUnlock(ctx context.Context, p string, force bool) (string, error) {
	p, err := validLFSPath(p)
	if err != nil {
		return "", err
	}
	args := []string{"unlock"}
	if force {
		args = append(args, "--force")
	}
	return r.lfsRun(ctx, append(args, p)...)
}

// LFSContent is the pointer-vs-real comparison for one file:
// what git stores (the pointer) against what the working tree
// holds (the real content, when downloaded).
type LFSContent struct {
	Path string
	// Pointer is the pointer text, from the index (or HEAD when
	// the index has none, or the working tree when only it
	// holds a pointer). PointerFrom says which: "index",
	// "HEAD" or "working tree".
	Pointer     string
	PointerFrom string
	// Real is the working-tree content, bounded at 4 MiB.
	// Empty when the working tree still holds the pointer
	// (content not downloaded) or the content is binary.
	Real string
	// Note explains an empty or truncated Real, "" when Real
	// is the whole text content.
	Note string
	// Binary marks real content that is not text; it is never
	// poured into a text pane.
	Binary bool
}

const maxLFSContentBytes = 4 << 20

// LFSContentDiff reads both sides of an LFS file. The pointer
// side comes from the index blob (git show :path), falling back
// to HEAD, then to a pointer still sitting in the working tree.
// The real side is the working-tree file itself, bounded and
// binary-guarded. A path that is a pointer nowhere is an error
// naming that — there is nothing to compare.
func (r *Repo) LFSContentDiff(ctx context.Context, p string) (LFSContent, error) {
	p, err := validLFSPath(p)
	if err != nil {
		return LFSContent{}, err
	}
	content := LFSContent{Path: p}
	for _, source := range []struct{ name, rev string }{
		{"index", ":" + p}, {"HEAD", "HEAD:" + p},
	} {
		// Size first: a pointer is at most 1024 bytes, and a
		// real blob must never be loaded whole to learn that.
		sizeOut, err := r.runner.Run(ctx, r.Root, "cat-file", "-s", source.rev)
		if err != nil {
			continue
		}
		if size, err := strconv.Atoi(strings.TrimSpace(string(sizeOut))); err != nil || size > 1024 {
			continue
		}
		out, err := r.runner.Run(ctx, r.Root, "show", source.rev)
		if err == nil && IsLFSPointer(string(out)) {
			content.Pointer = string(out)
			content.PointerFrom = source.name
			break
		}
	}

	full := filepath.Join(r.Root, filepath.FromSlash(p))
	info, statErr := os.Lstat(full)
	switch {
	case statErr != nil:
		if content.Pointer == "" {
			return LFSContent{}, fmt.Errorf(
				"%s is not an LFS pointer in the index, HEAD or working tree", p)
		}
		content.Note = "The file is missing from the working tree; " +
			"only the stored pointer can be shown."
		return content, nil
	case !info.Mode().IsRegular():
		content.Note = "The working-tree entry is not a regular file " +
			"(symlink or directory), so no real content is shown."
		if content.Pointer == "" {
			return LFSContent{}, fmt.Errorf(
				"%s is not an LFS pointer in the index or HEAD", p)
		}
		return content, nil
	}

	f, err := os.Open(full)
	if err != nil {
		return LFSContent{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxLFSContentBytes+1))
	if err != nil {
		return LFSContent{}, err
	}
	if IsLFSPointer(string(data)) {
		if content.Pointer == "" {
			content.Pointer = string(data)
			content.PointerFrom = "working tree"
		}
		content.Note = "The working tree still holds the pointer — " +
			"the real content is not downloaded. Pull downloads it."
		return content, nil
	}
	if content.Pointer == "" {
		return LFSContent{}, fmt.Errorf(
			"%s is not an LFS pointer in the index, HEAD or working tree — "+
				"it is not stored in LFS here", p)
	}
	truncated := len(data) > maxLFSContentBytes
	if truncated {
		data = data[:maxLFSContentBytes]
	}
	if bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0 {
		content.Binary = true
		content.Note = fmt.Sprintf(
			"The real content is binary (%d bytes in the working tree); "+
				"only the pointer is shown as text.", info.Size())
		return content, nil
	}
	content.Real = string(data)
	if truncated {
		content.Note = fmt.Sprintf(
			"Real content truncated at 4 MiB (the file is %d bytes).",
			info.Size())
	}
	return content, nil
}
