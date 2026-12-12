package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Blame (Annotate) and per-file history — IntelliJ's "who wrote
// this line" and "how did this file evolve" surfaces.
//
// Blame runs `git blame --line-porcelain -M -C`: -M follows lines
// moved within the file, -C lines copied from other files in the
// same commit, matching the move/copy detection IntelliJ's
// Annotate enables. IgnoreWhitespace (-w) is an explicit option,
// off by default as in IntelliJ. A working-tree blame includes
// uncommitted lines (zero hash, Uncommitted set); a revision blame
// annotates the file as of that commit, following it back through
// renames (the porcelain filename field is the name at the
// attributing commit).
//
// File history is `git log --follow -M` with numstat, so a rename
// chain reads as one file's history with the name it had at each
// commit. RestoreFile is IntelliJ's Get: replace the working-tree
// file with a revision's content. It is destructive, so the UI
// confirms first; the engine only refuses nonsense (bad rev,
// escaping path) and writes atomically.

const maxBlameBytes = 4 << 20

var (
	ErrBinaryFile   = errors.New("binary file")
	ErrFileTooLarge = errors.New("file too large")
)

// BlameLine is one annotated line.
type BlameLine struct {
	Hash    string // attributing commit, all-zero when uncommitted
	Author  string
	Date    time.Time
	Summary string
	// OrigPath is the file's name at the attributing commit
	// (differs after a rename).
	OrigPath string
	OrigLine int // 1-based line in the attributing commit
	Line     int // 1-based line in the blamed version
	Content  string
	// Uncommitted marks working-tree lines no commit owns yet.
	Uncommitted bool
	Boundary    bool
}

// Short is the abbreviated attributing hash, "" when uncommitted.
func (l BlameLine) Short() string {
	if l.Uncommitted || len(l.Hash) < 7 {
		return ""
	}
	return l.Hash[:7]
}

// BlameOptions are Annotate's toggles.
type BlameOptions struct {
	IgnoreWhitespace bool // -w
}

func validRev(rev string) bool {
	if rev == "" || strings.HasPrefix(rev, "-") {
		return false
	}
	for _, r := range rev {
		if r == ' ' || r == '\x00' || r == '\n' {
			return false
		}
	}
	return true
}

func validPath(path string) bool {
	if path == "" || filepath.IsAbs(path) {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(path))
	return clean != ".." && !strings.HasPrefix(clean, "../")
}

// Blame annotates path. rev "" blames the working tree (including
// uncommitted lines); otherwise rev is a commit whose version of
// path is annotated. Binary and over-4MiB files are refused with
// ErrBinaryFile / ErrFileTooLarge instead of rendering garbage.
func (r *Repo) Blame(ctx context.Context, rev, path string, opts BlameOptions) ([]BlameLine, error) {
	if !validPath(path) {
		return nil, fmt.Errorf("blame: bad path %q", path)
	}
	if rev != "" && !validRev(rev) {
		return nil, fmt.Errorf("blame: bad revision %q", rev)
	}
	if err := r.checkBlameable(ctx, rev, path); err != nil {
		return nil, err
	}
	args := []string{"blame", "--line-porcelain", "-M", "-C"}
	if opts.IgnoreWhitespace {
		args = append(args, "-w")
	}
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "--", path)
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, err
	}
	return ParseBlame(out)
}

// checkBlameable enforces the binary/large guards before blame
// reads the whole file into memory.
func (r *Repo) checkBlameable(ctx context.Context, rev, path string) error {
	var size int64
	var sample []byte
	if rev == "" {
		full := filepath.Join(r.Root, filepath.FromSlash(path))
		info, err := os.Stat(full)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return fmt.Errorf("blame: %s is a directory", path)
		}
		size = info.Size()
		if size > maxBlameBytes {
			return fmt.Errorf("%s: %w (%d bytes)", path, ErrFileTooLarge, size)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		sample = data
	} else {
		out, err := r.runner.Run(ctx, r.Root, "cat-file", "-s", rev+":"+path)
		if err != nil {
			return err
		}
		size, err = strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if err != nil {
			return fmt.Errorf("blame: bad size for %s at %s", path, rev)
		}
		if size > maxBlameBytes {
			return fmt.Errorf("%s at %s: %w (%d bytes)", path, rev, ErrFileTooLarge, size)
		}
		content, ok, err := r.FileAt(ctx, rev, path)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("blame: %s does not exist at %s", path, rev)
		}
		sample = []byte(content)
	}
	if !utf8.Valid(sample) || strings.IndexByte(string(sample), 0) >= 0 {
		return fmt.Errorf("%s: %w", path, ErrBinaryFile)
	}
	return nil
}

// ParseBlame parses `git blame --line-porcelain` output. Each
// block opens with "<hash> <orig-line> <final-line> <count>",
// carries key/value headers, and ends with the content line
// prefixed by a tab. Content may contain anything except a
// newline, including leading tabs.
func ParseBlame(out []byte) ([]BlameLine, error) {
	var lines []BlameLine
	var cur *BlameLine
	for _, raw := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(raw, "\t") {
			if cur == nil {
				return nil, fmt.Errorf("git blame: content without header")
			}
			cur.Content = raw[1:]
			lines = append(lines, *cur)
			cur = nil
			continue
		}
		if raw == "" {
			continue
		}
		fields := strings.Split(raw, " ")
		// The group-size field is present on a group's first
		// line and may be omitted on the rest.
		if (len(fields) == 3 || len(fields) == 4) && len(fields[0]) == 40 && isHex(fields[0]) {
			orig, err1 := strconv.Atoi(fields[1])
			final, err2 := strconv.Atoi(fields[2])
			if err1 != nil || err2 != nil {
				return nil, fmt.Errorf("git blame: bad header %q", raw)
			}
			cur = &BlameLine{
				Hash: fields[0], OrigLine: orig, Line: final,
				Uncommitted: strings.Trim(fields[0], "0") == "",
			}
			continue
		}
		if cur == nil {
			return nil, fmt.Errorf("git blame: header without commit %q", raw)
		}
		key, value, _ := strings.Cut(raw, " ")
		switch key {
		case "author":
			cur.Author = value
		case "author-time":
			if sec, err := strconv.ParseInt(value, 10, 64); err == nil {
				cur.Date = time.Unix(sec, 0)
			}
		case "summary":
			cur.Summary = value
		case "filename":
			cur.OrigPath = value
		case "boundary":
			cur.Boundary = true
		}
	}
	if cur != nil {
		return nil, fmt.Errorf("git blame: truncated block for line %d", cur.Line)
	}
	return lines, nil
}

func isHex(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// FileHistoryEntry is one commit that touched a file, following
// renames: Path is the name at that commit, OrigPath the name
// before a rename in that commit.
type FileHistoryEntry struct {
	Commit   Commit
	Path     string
	OrigPath string
	Added    int
	Deleted  int
	Binary   bool
}

// FileHistory returns commits touching path, newest first,
// following renames. rev "" starts at HEAD; a commit rev starts
// history there (the Log file entry point, where path is the name
// at that commit). limit <= 0 means 200. hasMore reports older
// entries beyond the limit.
func (r *Repo) FileHistory(ctx context.Context, rev, path string, limit int) ([]FileHistoryEntry, bool, error) {
	if !validPath(path) {
		return nil, false, fmt.Errorf("file history: bad path %q", path)
	}
	if rev != "" && !validRev(rev) {
		return nil, false, fmt.Errorf("file history: bad revision %q", rev)
	}
	if limit <= 0 {
		limit = 200
	}
	args := []string{"log", "--follow", "-M",
		"--format=%x1e%H%x00%h%x00%s%x00%an%x00%ae%x00%aI%x00%P",
		"--numstat", "-z", "-n", strconv.Itoa(limit + 1)}
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "--", path)
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, false, err
	}
	entries, err := ParseFileHistory(out, path)
	if err != nil {
		return nil, false, err
	}
	if len(entries) > limit {
		return entries[:limit], true, nil
	}
	return entries, false, nil
}

// ParseFileHistory parses the FileHistory log output. Each record
// is RS, seven NUL-separated header fields, then numstat -z records
// for the followed file. path is the queried name, used to seed
// the name-at-commit tracking across renames (a merge commit may
// carry no numstat; its entry keeps the tracked name).
func ParseFileHistory(out []byte, path string) ([]FileHistoryEntry, error) {
	var entries []FileHistoryEntry
	current := path
	for _, record := range strings.Split(string(out), "\x1e") {
		if strings.Trim(record, "\n\x00") == "" {
			continue
		}
		// Seven header fields, then the numstat bytes. SplitN keeps
		// the numstat (with its own NULs) intact in the tail.
		parts := strings.SplitN(record, "\x00", 8)
		if len(parts) < 7 {
			return nil, fmt.Errorf("git log --follow: malformed record %q", record)
		}
		date, err := time.Parse(time.RFC3339, parts[5])
		if err != nil {
			return nil, fmt.Errorf("git log --follow: bad date %q: %w", parts[5], err)
		}
		// Parents is the last header field; with no numstat
		// (a merge) it may carry the record's trailing newline.
		parents := strings.Fields(parts[6])
		entry := FileHistoryEntry{
			Commit: Commit{
				Hash: parts[0], Short: parts[1], Subject: parts[2],
				Author: parts[3], AuthorEmail: parts[4],
				Date: date, Parents: parents,
			},
			Path: current,
		}
		if len(parts) == 8 {
			files, err := ParseNumstat([]byte(strings.TrimPrefix(parts[7], "\n")))
			if err != nil {
				return nil, err
			}
			if len(files) > 0 {
				f := files[0]
				entry.Path = f.Path
				entry.OrigPath = f.OrigPath
				entry.Added, entry.Deleted, entry.Binary = f.Added, f.Deleted, f.Binary
				if f.OrigPath != "" {
					current = f.OrigPath
				} else {
					current = f.Path
				}
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// RestoreFile replaces the working-tree file at destPath with the
// content of srcPath at rev (IntelliJ's Get from Revision). When
// the file does not exist at rev, destPath is removed — that is
// what getting that version means. The write is atomic (temp file
// in the same directory + rename) and preserves the executable
// bit from the tree. Callers confirm first: uncommitted changes
// to destPath are lost.
func (r *Repo) RestoreFile(ctx context.Context, rev, srcPath, destPath string) error {
	if !validRev(rev) {
		return fmt.Errorf("restore: bad revision %q", rev)
	}
	if !validPath(srcPath) || !validPath(destPath) {
		return fmt.Errorf("restore: bad path %q -> %q", srcPath, destPath)
	}
	content, ok, err := r.FileAt(ctx, rev, srcPath)
	if err != nil {
		return err
	}
	dest := filepath.Join(r.Root, filepath.FromSlash(destPath))
	if !ok {
		if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	mode := os.FileMode(0o644)
	if out, err := r.runner.Run(ctx, r.Root, "ls-tree", "-z", rev, "--", ":(literal)"+srcPath); err == nil {
		// "<mode> <type> <hash>\t<path>"
		if fields := strings.Fields(string(out)); len(fields) > 0 && fields[0] == "100755" {
			mode = 0o755
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".headlane-restore-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}
