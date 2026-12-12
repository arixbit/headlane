package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Git LFS: detection and the three bulk operations (pull, fetch,
// prune); tracking patterns, locks and pointer-vs-content live
// in lfs_ext.go. Headlane never installs git-lfs, and
// .gitattributes is only ever edited by git-lfs itself at the
// user's explicit Track/Untrack. What the engine
// owes the UI is honesty: whether git-lfs is present, which
// patterns the repo declares, and which tracked files are still
// pointers (content not downloaded), so a pointer is never shown
// as if it were the real file. Pull/fetch stream progress like
// clone; prune is destructive to the local object cache, so the
// caller confirms first and can dry-run.

// ErrLFSNotInstalled reports that `git lfs` is not available.
// LFSPull/Fetch/Prune wrap it with an install hint; LFSStatus
// reports Installed=false instead of erroring, because a repo can
// declare LFS patterns on a machine without the tool.
var ErrLFSNotInstalled = errors.New("git-lfs is not installed")

func lfsNotInstalled() error {
	return fmt.Errorf("%w — install Git LFS (https://git-lfs.com), run `git lfs install`, then retry", ErrLFSNotInstalled)
}

// IsLFSPointer reports whether content is a Git LFS pointer file
// (spec v1): the version line, an oid sha256 line and a size line,
// in a file of at most 1024 bytes. Extra key/value lines (ext-*)
// are allowed; anything else is not a pointer.
func IsLFSPointer(content string) bool {
	if len(content) == 0 || len(content) > 1024 {
		return false
	}
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	if len(lines) < 3 {
		return false
	}
	version := strings.TrimRight(lines[0], "\r")
	if version != "version https://git-lfs.github.com/spec/v1" &&
		version != "version https://hawser.github.com/spec/v1" {
		return false
	}
	var oid, size bool
	for _, line := range lines[1:] {
		line = strings.TrimRight(line, "\r")
		key, value, ok := strings.Cut(line, " ")
		if !ok || key == "" || value == "" {
			return false
		}
		switch key {
		case "oid":
			hex, ok := strings.CutPrefix(value, "sha256:")
			if !ok || len(hex) != 64 {
				return false
			}
			for _, c := range hex {
				if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
					return false
				}
			}
			oid = true
		case "size":
			for _, c := range value {
				if c < '0' || c > '9' {
					return false
				}
			}
			size = true
		}
	}
	return oid && size
}

// LFSStatus is the repo's LFS picture: tool presence, declared
// tracking patterns, and tracked files still holding pointers.
type LFSStatus struct {
	Installed bool
	// Version is the git-lfs version ("3.5.1"), "" when absent.
	Version string
	// Patterns are the filter=lfs patterns from tracked
	// .gitattributes files, as written; a pattern from a
	// subdirectory file is prefixed with that directory.
	Patterns []string
	// PointerFiles are tracked files whose working-tree content
	// is an LFS pointer — the real content is not downloaded.
	PointerFiles []string
}

// lfsPattern is one filter=lfs line with its .gitattributes dir
// ("" for the root), kept for candidate matching.
type lfsPattern struct {
	dir     string
	pattern string
}

// lfsVersion asks git-lfs who it is. Any failure — git reporting
// 'lfs' is not a git command, a broken shim exiting non-zero —
// means not usable, reported as not installed rather than an
// error: the status call still owes patterns and pointers.
func (r *Repo) lfsVersion(ctx context.Context) (string, bool) {
	out, err := r.runner.Run(ctx, r.Root, "lfs", "version")
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	// "git-lfs/3.5.1 (GitHub; darwin arm64; go 1.21.5)"
	if rest, ok := strings.CutPrefix(line, "git-lfs/"); ok {
		if fields := strings.Fields(rest); len(fields) > 0 {
			return fields[0], true
		}
	}
	return line, true
}

// Scan bounds for LFSStatus: a huge repo must not turn a status
// refresh into a full-tree read. check-attr (git core, works
// without git-lfs) decides candidacy; only candidates get their
// head read, and only this many.
const (
	maxLFSAttrFiles   = 128
	maxLFSPointerScan = 5000
)

// LFSStatus reads tool presence, .gitattributes patterns and
// pointer files. Pointer candidates are tracked files git itself
// attributes filter=lfs to, plus files matching a declared
// pattern (a pointer whose attributes were lost still shows when
// its name matches a pattern). A pointer file with neither the
// attribute nor a matching pattern is not reported here — the
// per-file WorkingDiff still flags it. Nothing is downloaded and
// no submodule is entered.
func (r *Repo) LFSStatus(ctx context.Context) (LFSStatus, error) {
	var status LFSStatus
	status.Version, status.Installed = r.lfsVersion(ctx)

	out, err := r.runner.Run(ctx, r.Root, "ls-files", "-s", "-z")
	if err != nil {
		return status, err
	}
	type tracked struct{ mode, path string }
	var files []tracked
	var attrFiles []string
	for _, entry := range strings.Split(string(out), "\x00") {
		if entry == "" {
			continue
		}
		meta, p, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 || fields[2] != "0" {
			continue // conflicted stages are not a status scan's business
		}
		files = append(files, tracked{fields[0], p})
		if path.Base(p) == ".gitattributes" && len(attrFiles) < maxLFSAttrFiles {
			attrFiles = append(attrFiles, p)
		}
	}

	var patterns []lfsPattern
	for _, attrFile := range attrFiles {
		patterns = append(patterns, r.parseLFSAttributes(attrFile)...)
	}
	for _, p := range patterns {
		display := p.pattern
		if p.dir != "" {
			display = p.dir + "/" + strings.TrimPrefix(p.pattern, "/")
		}
		status.Patterns = append(status.Patterns, display)
	}

	// Candidates: regular tracked files only (no gitlinks, no
	// symlinks — a symlink's target text is never a pointer).
	var regular []string
	for _, f := range files {
		if f.mode == "100644" || f.mode == "100755" {
			regular = append(regular, f.path)
		}
	}
	attributed := r.lfsAttributed(ctx, regular)
	scanned := 0
	for _, p := range regular {
		if !attributed[p] && !matchesLFSPattern(patterns, p) {
			continue
		}
		if scanned >= maxLFSPointerScan {
			break
		}
		scanned++
		if r.isPointerFile(p) {
			status.PointerFiles = append(status.PointerFiles, p)
		}
	}
	return status, nil
}

// parseLFSAttributes extracts filter=lfs patterns from one tracked
// .gitattributes (working-tree copy). A missing or unreadable file
// contributes nothing; macros ([attr]…) and comments are skipped,
// and within a line the last filter= assignment wins, as in git.
func (r *Repo) parseLFSAttributes(attrFile string) []lfsPattern {
	full := filepath.Join(r.Root, filepath.FromSlash(attrFile))
	f, err := os.Open(full)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil
	}
	dir := path.Dir(attrFile)
	if dir == "." {
		dir = ""
	}
	var out []lfsPattern
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[attr]") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		filter := ""
		for _, attr := range fields[1:] {
			if value, ok := strings.CutPrefix(attr, "filter="); ok {
				filter = value
			} else if attr == "-filter" || attr == "!filter" {
				filter = ""
			}
		}
		if filter == "lfs" {
			out = append(out, lfsPattern{dir: dir, pattern: fields[0]})
		}
	}
	return out
}

// lfsAttributed asks git core which paths carry filter=lfs, via
// check-attr --stdin -z. Failure (old git, odd paths) returns an
// empty set; pattern matching still nominates candidates.
func (r *Repo) lfsAttributed(ctx context.Context, paths []string) map[string]bool {
	result := map[string]bool{}
	if len(paths) == 0 {
		return result
	}
	capture, err := runGitCapture(ctx, r.Root, strings.Join(paths, "\x00")+"\x00",
		"check-attr", "-z", "--stdin", "filter")
	if err != nil || capture.exitCode != 0 {
		return result
	}
	fields := strings.Split(capture.stdout, "\x00")
	// Triples of path, attr, value.
	for i := 0; i+2 < len(fields); i += 3 {
		if fields[i+2] == "lfs" {
			result[fields[i]] = true
		}
	}
	return result
}

// matchesLFSPattern is the candidate net for pointers whose
// attribute is missing. It approximates gitattributes matching
// (path.Match, no ** semantics); check-attr is authoritative.
func matchesLFSPattern(patterns []lfsPattern, p string) bool {
	for _, pattern := range patterns {
		rel := p
		if pattern.dir != "" {
			rest, ok := strings.CutPrefix(p, pattern.dir+"/")
			if !ok {
				continue
			}
			rel = rest
		}
		pat := strings.TrimPrefix(pattern.pattern, "/")
		if ok, _ := path.Match(pat, rel); ok {
			return true
		}
		if !strings.Contains(pat, "/") {
			if ok, _ := path.Match(pat, path.Base(rel)); ok {
				return true
			}
		}
	}
	return false
}

// isPointerFile reads only the head of the working-tree file: a
// pointer is at most 1024 bytes, so 1025 bytes decide it.
func (r *Repo) isPointerFile(p string) bool {
	full := filepath.Join(r.Root, filepath.FromSlash(p))
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(full)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1025))
	if err != nil {
		return false
	}
	return IsLFSPointer(string(data))
}

// LFSPull downloads LFS objects for the current checkout and
// materialises pointer files (git lfs pull), streaming progress.
// Without git-lfs it returns ErrLFSNotInstalled with an install
// hint instead of git's "not a git command".
func (r *Repo) LFSPull(ctx context.Context, progress func(string)) error {
	if _, ok := r.lfsVersion(ctx); !ok {
		return lfsNotInstalled()
	}
	return runStreamingLines(ctx, r.Root, []string{"lfs", "pull"}, progress)
}

// LFSFetch downloads LFS objects for the current ref without
// touching the working tree (git lfs fetch), streaming progress.
func (r *Repo) LFSFetch(ctx context.Context, progress func(string)) error {
	if _, ok := r.lfsVersion(ctx); !ok {
		return lfsNotInstalled()
	}
	return runStreamingLines(ctx, r.Root, []string{"lfs", "fetch"}, progress)
}

// LFSPrune deletes local LFS objects git-lfs considers no longer
// needed and returns its output verbatim. That is a cache
// deletion the caller confirms first; dryRun reports what would
// go without deleting anything.
func (r *Repo) LFSPrune(ctx context.Context, dryRun bool) (string, error) {
	if _, ok := r.lfsVersion(ctx); !ok {
		return "", lfsNotInstalled()
	}
	args := []string{"lfs", "prune"}
	if dryRun {
		args = append(args, "--dry-run")
	}
	capture, err := runGitCapture(ctx, r.Root, "", args...)
	if err != nil {
		return "", err
	}
	if capture.exitCode != 0 {
		return "", capture.verbatimError(args)
	}
	return capture.combined(), nil
}
