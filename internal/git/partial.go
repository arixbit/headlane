package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Partial staging, the Commit-panel single-file diff, and Rollback:
// the IntelliJ local-changes operations that act below whole-file
// granularity. The engine is generated unified patches applied with
// real git (`git apply --cached` to stage, `--cached --reverse` to
// unstage, `--reverse` on the worktree to discard a hunk), so the
// index git ends up with is exactly the index a terminal user would
// get from `git add -p` — hooks, filters and attributes included.
//
// Honesty bounds, stated where the UI can show them:
//   - Whole-file only: new/deleted files, renames/copies, mode or
//     type changes, binary files, files over the diff size guard,
//     untracked files, and conflicted paths. Staging those is the
//     checkbox; there is no hunk machinery to pretend otherwise.
//   - Line-level selection stages/unstages/discards the selected
//     added and deleted lines together: a LineSelection carries
//     ranges on both sides at once (global 0-based line numbers, so
//     a range may span hunks), and the gutter accumulates old-side
//     and new-side drags into one selection. Hunks at a file
//     without a trailing newline work too: the transform re-derives
//     "\ No newline at end of file" markers from which line ends
//     up last on each side of the generated patch, splitting a
//     context line into -/+ when it gains or loses its newline
//     (selecting only an addition after a no-newline last line).
//   - Every hunk/line operation re-reads the diff and checks a
//     fingerprint of what the user saw. If the file changed under
//     the open diff, the operation refuses instead of applying a
//     patch to lines the user never reviewed.

// maxDiffBytes is the text-diff size guard, the same 4 MiB the
// inspector already applies to commit diffs.
const maxDiffBytes = 4 << 20

// An LFS pointer side makes a working diff whole-file only: the
// lines are pointer plumbing (oid, size), and staging some of
// them would write a pointer that names no real object.
const (
	lfsPointerWholeOnly = "Git LFS pointer — stage or unstage the whole file"
	lfsPointerNote      = "Git LFS pointer — the real content is stored by Git LFS, not shown in this diff."
)

// PartiallyStaged reports whether the change has both a staged and
// an unstaged part — some of it is in the index, more edits are in
// the worktree. The Commit panel shows this as a mixed checkbox.
func (c Change) PartiallyStaged() bool {
	return c.Staged() && c.Worktree != ' ' && c.Worktree != 0 && !c.Conflicted()
}

// WorkingKind is which pair of versions a working diff compares.
type WorkingKind int

const (
	// WorkingUnstaged compares the index against the working tree:
	// what checking the box would add, hunk by hunk.
	WorkingUnstaged WorkingKind = iota
	// WorkingStaged compares HEAD against the index: what a commit
	// would take right now.
	WorkingStaged
)

// Hunk is one @@ block of a working diff.
type Hunk struct {
	Index    int
	Header   string // the @@ line, verbatim
	OldStart int    // 1-based, as in the header
	OldCount int
	NewStart int
	NewCount int
	Added    int
	Deleted  int
	// Lines are the hunk body lines verbatim (leading ' ', '+',
	// '-' or '\'), without the trailing newline. A CRLF file's
	// lines keep their '\r': the patch machinery needs it byte
	// exact, and display code trims it.
	Lines []string
	// Fingerprint identifies this exact hunk text; operations
	// refuse when the file no longer produces it.
	Fingerprint string
}

// WorkingDiff is one changed file's diff for the Commit panel.
type WorkingDiff struct {
	Path string
	Kind WorkingKind
	// OldLabel/NewLabel name the sides ("Index", "Working Tree",
	// "HEAD") so staged and unstaged are never confused.
	OldLabel string
	NewLabel string
	OldText  string
	NewText  string
	Hunks    []Hunk
	// Binary or TooLarge: no text diff, no hunks; Note says why.
	Binary   bool
	TooLarge bool
	// LFSPointer: either side is a Git LFS pointer, so the text
	// shown is the pointer, not the real content. Whole-file
	// only (WholeOnly says so); the pointer text stays visible.
	LFSPointer bool
	Note       string
	// WholeOnly is why hunk/line operations are unavailable
	// ("" when they are available).
	WholeOnly string
	// Fingerprint identifies the whole patch text the user saw;
	// line operations check it before applying.
	Fingerprint string
}

// rawPatch is a parsed single-file unified diff.
type rawPatch struct {
	header []string // lines before the first @@
	hunks  []Hunk
	raw    string
}

func fingerprint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// wholeOnlyReason reads the patch header (and the change) for the
// shapes partial staging refuses.
func wholeOnlyReason(c Change, header []string) string {
	if c.Conflicted() {
		return "conflicted file — resolve the conflict first"
	}
	if c.Untracked() {
		return "untracked file — stage the whole file"
	}
	for _, line := range header {
		switch {
		case strings.HasPrefix(line, "new file mode"):
			return "new file — stage or unstage the whole file"
		case strings.HasPrefix(line, "deleted file mode"):
			return "deleted file — stage or unstage the whole file"
		case strings.HasPrefix(line, "rename from"), strings.HasPrefix(line, "rename to"):
			return "renamed file — stage or unstage the whole file"
		case strings.HasPrefix(line, "copy from"), strings.HasPrefix(line, "copy to"):
			return "copied file — stage or unstage the whole file"
		case strings.HasPrefix(line, "old mode"), strings.HasPrefix(line, "new mode"):
			return "mode or type change — stage or unstage the whole file"
		case strings.HasPrefix(line, "Binary files"), strings.HasPrefix(line, "GIT binary patch"):
			return "binary file — stage or unstage the whole file"
		}
	}
	return ""
}

// loadPatch runs git diff for the change and parses it. An empty
// diff (the file stopped differing on that side) is no hunks, not
// an error.
func (r *Repo) loadPatch(ctx context.Context, c Change, kind WorkingKind) (rawPatch, error) {
	args := []string{"diff", "--no-color", "-U3"}
	if kind == WorkingStaged {
		args = append(args, "--cached")
	}
	args = append(args, "--")
	args = append(args, c.pathspecs()...)
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return rawPatch{}, err
	}
	return parsePatch(string(out))
}

var errMalformedPatch = errors.New("git diff: malformed patch")

// parsePatch splits a single-file unified diff into header and
// hunks, byte-preserving body lines (CRLF keeps its '\r', the
// no-newline marker stays attached to its line).
func parsePatch(raw string) (rawPatch, error) {
	p := rawPatch{raw: raw}
	if strings.TrimSpace(raw) == "" {
		return p, nil
	}
	lines := strings.Split(raw, "\n")
	// A trailing newline makes a final empty element that is not a
	// patch line.
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	i := 0
	for i < len(lines) && !strings.HasPrefix(lines[i], "@@ ") {
		p.header = append(p.header, lines[i])
		i++
	}
	for i < len(lines) {
		header := lines[i]
		h, err := parseHunkHeader(header)
		if err != nil {
			return rawPatch{}, err
		}
		h.Index = len(p.hunks)
		i++
		oldLeft, newLeft := h.OldCount, h.NewCount
		for i < len(lines) && (oldLeft > 0 || newLeft > 0 ||
			strings.HasPrefix(lines[i], "\\")) {
			line := lines[i]
			if line == "" {
				// git writes a context empty line as " " in
				// theory, but some versions strip the space;
				// an empty body line is context either way.
				line = " "
			}
			switch line[0] {
			case ' ':
				oldLeft--
				newLeft--
			case '-':
				oldLeft--
				h.Deleted++
			case '+':
				newLeft--
				h.Added++
			case '\\':
				// "\ No newline at end of file": belongs to
				// the previous line, counts for neither side.
			default:
				return rawPatch{}, fmt.Errorf("%w: unexpected line %q", errMalformedPatch, line)
			}
			h.Lines = append(h.Lines, line)
			i++
		}
		if oldLeft != 0 || newLeft != 0 {
			return rawPatch{}, fmt.Errorf("%w: hunk %q counts do not add up", errMalformedPatch, header)
		}
		h.Fingerprint = fingerprint(header + "\n" + strings.Join(h.Lines, "\n"))
		p.hunks = append(p.hunks, h)
	}
	return p, nil
}

func parseHunkHeader(line string) (Hunk, error) {
	// @@ -oldStart[,oldCount] +newStart[,newCount] @@ [context]
	fields := strings.Fields(line)
	if len(fields) < 4 || fields[0] != "@@" || fields[3] != "@@" {
		return Hunk{}, fmt.Errorf("%w: bad hunk header %q", errMalformedPatch, line)
	}
	parse := func(s string, sign byte) (int, int, error) {
		if len(s) < 2 || s[0] != sign {
			return 0, 0, fmt.Errorf("%w: bad hunk range %q", errMalformedPatch, s)
		}
		start, count := s[1:], 1
		if before, after, ok := strings.Cut(start, ","); ok {
			start = before
			n, err := strconv.Atoi(after)
			if err != nil {
				return 0, 0, fmt.Errorf("%w: bad hunk count %q", errMalformedPatch, s)
			}
			count = n
		}
		n, err := strconv.Atoi(start)
		if err != nil {
			return 0, 0, fmt.Errorf("%w: bad hunk start %q", errMalformedPatch, s)
		}
		return n, count, nil
	}
	var h Hunk
	var err error
	h.Header = line
	if h.OldStart, h.OldCount, err = parse(fields[1], '-'); err != nil {
		return Hunk{}, err
	}
	if h.NewStart, h.NewCount, err = parse(fields[2], '+'); err != nil {
		return Hunk{}, err
	}
	return h, nil
}

// blobSide is one side's content with the guards applied.
type blobSide struct {
	text     string
	exists   bool
	tooLarge bool
	gitlink  bool
}

// headSide reads path at HEAD (or OrigPath for a rename's old side).
func (r *Repo) headSide(ctx context.Context, path string) (blobSide, error) {
	if r.Head == "" {
		if out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
			r.Head = strings.TrimSpace(string(out))
		} else {
			return blobSide{}, nil // no commits yet: HEAD side is empty
		}
	}
	out, err := r.runner.Run(ctx, r.Root, "ls-tree", "-z", "-l", "HEAD", "--", literal(path))
	if err != nil {
		return blobSide{}, err
	}
	if len(out) == 0 {
		return blobSide{}, nil
	}
	// "<mode> <type> <hash> <size>\t<path>"
	meta, _, _ := strings.Cut(string(out), "\t")
	fields := strings.Fields(meta)
	if len(fields) >= 2 && fields[1] == "commit" {
		return blobSide{exists: true, gitlink: true}, nil
	}
	if len(fields) >= 4 {
		if size, err := strconv.ParseInt(fields[3], 10, 64); err == nil && size > maxDiffBytes {
			return blobSide{exists: true, tooLarge: true}, nil
		}
	}
	content, ok, err := r.FileAt(ctx, "HEAD", path)
	if err != nil || !ok {
		return blobSide{exists: ok}, err
	}
	return blobSide{text: content, exists: true}, nil
}

// indexSide reads the staged (stage 0) content of path.
func (r *Repo) indexSide(ctx context.Context, path string) (blobSide, error) {
	out, err := r.runner.Run(ctx, r.Root, "ls-files", "-s", "-z", "--", literal(path))
	if err != nil {
		return blobSide{}, err
	}
	if len(out) == 0 {
		return blobSide{}, nil
	}
	// "<mode> <hash> <stage>\t<path>"; a conflicted path has
	// stages 1-3 and no stage 0 — the caller refuses those first.
	meta, _, _ := strings.Cut(string(out), "\t")
	fields := strings.Fields(meta)
	if len(fields) >= 3 && fields[2] != "0" {
		return blobSide{}, fmt.Errorf("%s is conflicted (index stage %s) — resolve the conflict first", path, fields[2])
	}
	if len(fields) >= 1 && fields[0] == "160000" {
		return blobSide{exists: true, gitlink: true}, nil
	}
	if sizeOut, err := r.runner.Run(ctx, r.Root, "cat-file", "-s", ":"+path); err == nil {
		if size, err := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64); err == nil && size > maxDiffBytes {
			return blobSide{exists: true, tooLarge: true}, nil
		}
	}
	content, err := r.runner.Run(ctx, r.Root, "show", ":"+path)
	if err != nil {
		return blobSide{}, err
	}
	return blobSide{text: string(content), exists: true}, nil
}

// worktreeSide reads the working-tree content: a symlink's target
// text (what git diffs), never the followed file.
func (r *Repo) worktreeSide(path string) (blobSide, error) {
	full := filepath.Join(r.Root, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return blobSide{}, nil
	}
	if err != nil {
		return blobSide{}, err
	}
	if info.IsDir() {
		// A submodule checkout (or a directory where a file was).
		return blobSide{exists: true, gitlink: true}, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(full)
		if err != nil {
			return blobSide{}, err
		}
		return blobSide{text: target, exists: true}, nil
	}
	if info.Size() > maxDiffBytes {
		return blobSide{exists: true, tooLarge: true}, nil
	}
	content, err := os.ReadFile(full)
	if err != nil {
		return blobSide{}, err
	}
	return blobSide{text: string(content), exists: true}, nil
}

func isBinaryText(s string) bool {
	return strings.ContainsRune(s, 0) || !utf8.ValidString(s)
}

// binarySniffBytes is git's own binary-detection window
// (buffer_is_binary checks the first 8000 bytes).
const binarySniffBytes = 8000

// isBinaryChunk is the display-side binary test: NUL or invalid
// UTF-8 inside the first binarySniffBytes, like git. A NUL deep
// in an otherwise text file does not empty a whole pane/preview
// the way isBinaryText would — that whole-content test stays
// for write paths (staged-content edit, local-history snapshot)
// where refusing late binary bytes is the safe side. A multi-byte
// rune straddling the window edge is not invalid UTF-8.
func isBinaryChunk(s string) bool {
	chunk := s[:min(len(s), binarySniffBytes)]
	if strings.IndexByte(chunk, 0) >= 0 {
		return true
	}
	if len(s) > binarySniffBytes {
		// Drop an incomplete trailing rune cut by the window.
		for i := 1; i <= 3 && i <= len(chunk); i++ {
			tail := chunk[len(chunk)-i:]
			if utf8.RuneStart(tail[0]) && !utf8.FullRuneInString(tail) {
				chunk = chunk[:len(chunk)-i]
				break
			}
		}
	}
	return !utf8.ValidString(chunk)
}

// WorkingDiff loads the change's diff on the requested side pair,
// with the binary/large guards the inspector already uses.
func (r *Repo) WorkingDiff(ctx context.Context, c Change, kind WorkingKind) (WorkingDiff, error) {
	wd := WorkingDiff{Path: c.Path, Kind: kind}
	if c.Conflicted() {
		if kind == WorkingStaged {
			wd.OldLabel, wd.NewLabel = "HEAD", "Index"
		} else {
			wd.OldLabel, wd.NewLabel = "Index", "Working Tree"
		}
		wd.WholeOnly = "conflicted file — resolve the conflict first"
		wd.Note = "Conflicted — resolve it before staging or rolling back."
		return wd, nil
	}
	var oldSide, newSide blobSide
	var err error
	switch kind {
	case WorkingStaged:
		wd.OldLabel, wd.NewLabel = "HEAD", "Index"
		oldPath := c.Path
		if c.OrigPath != "" {
			oldPath = c.OrigPath
		}
		if oldSide, err = r.headSide(ctx, oldPath); err != nil {
			return wd, err
		}
		if newSide, err = r.indexSide(ctx, c.Path); err != nil {
			return wd, err
		}
	default:
		wd.OldLabel, wd.NewLabel = "Index", "Working Tree"
		if c.Untracked() {
			wd.OldLabel = "(untracked)"
		} else if oldSide, err = r.indexSide(ctx, c.Path); err != nil {
			return wd, err
		}
		if newSide, err = r.worktreeSide(c.Path); err != nil {
			return wd, err
		}
	}
	if oldSide.gitlink || newSide.gitlink {
		wd.Binary = true
		wd.Note = "Submodule — no text diff."
		wd.WholeOnly = "submodule — stage or unstage the whole entry"
		return wd, nil
	}
	if oldSide.tooLarge || newSide.tooLarge {
		wd.TooLarge = true
		wd.Note = "File too large for a text diff."
		wd.WholeOnly = "file over 4 MiB — stage or unstage the whole file"
		return wd, nil
	}
	wd.OldText, wd.NewText = oldSide.text, newSide.text
	// An LFS pointer diff is pointer plumbing, not content:
	// staging half of it would corrupt the pointer, so it is
	// whole-file only — but the pointer text itself stays
	// visible, labelled, never hidden behind a placeholder.
	wd.LFSPointer = IsLFSPointer(oldSide.text) || IsLFSPointer(newSide.text)
	if c.Untracked() {
		wd.WholeOnly = "untracked file — stage the whole file"
		if wd.LFSPointer {
			wd.WholeOnly = lfsPointerWholeOnly
			wd.Note = lfsPointerNote
		} else if isBinaryText(wd.NewText) {
			wd.Binary = true
			wd.Note = "Binary file — no text diff."
			// Raw side stays for image diff.
		}
		return wd, nil
	}
	patch, err := r.loadPatch(ctx, c, kind)
	if err != nil {
		return wd, err
	}
	wd.Hunks = patch.hunks
	wd.Fingerprint = fingerprint(patch.raw)
	wd.WholeOnly = wholeOnlyReason(c, patch.header)
	if wd.LFSPointer {
		wd.WholeOnly = lfsPointerWholeOnly
		wd.Note = lfsPointerNote
	}
	if isBinaryText(wd.OldText) || isBinaryText(wd.NewText) ||
		strings.Contains(patch.raw, "Binary files ") {
		wd.Binary = true
		wd.Note = "Binary file — no text diff."
		// Raw sides stay for image diff; the UI renders them
		// as images or as the binary placeholder, never text.
		wd.Hunks = nil
		if wd.WholeOnly == "" {
			wd.WholeOnly = "binary file — stage or unstage the whole file"
		}
	}
	return wd, nil
}

// buildPatch assembles a one-hunk (or transformed-hunks) patch from
// the original header. Only diff/---/+++ lines carry over: the
// index line's blob hashes describe the whole-file change and would
// be wrong for a partial one.
func buildPatch(header []string, hunks []Hunk) (string, error) {
	var b strings.Builder
	seenOld, seenNew := false, false
	for _, line := range header {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			b.WriteString(line + "\n")
		case strings.HasPrefix(line, "--- "):
			b.WriteString(line + "\n")
			seenOld = true
		case strings.HasPrefix(line, "+++ "):
			b.WriteString(line + "\n")
			seenNew = true
		}
	}
	if !seenOld || !seenNew {
		return "", fmt.Errorf("%w: patch header lacks ---/+++ lines", errMalformedPatch)
	}
	for _, h := range hunks {
		b.WriteString(h.Header + "\n")
		for _, line := range h.Lines {
			b.WriteString(line + "\n")
		}
	}
	return b.String(), nil
}

// applyPatch writes the patch to a private temp file and runs
// git apply with the given flags. The patch never enters the
// repository, and the temp file is removed either way.
func (r *Repo) applyPatch(ctx context.Context, patch string, flags ...string) error {
	f, err := os.CreateTemp("", "headlane-*.patch")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.WriteString(patch); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	args := append([]string{"apply", "--whitespace=nowarn"}, flags...)
	args = append(args, name)
	_, err = r.runner.Run(ctx, r.Root, args...)
	return err
}

var ErrDiffChanged = errors.New("the file changed since this diff was loaded — refresh and review again")

// refuseLFSPointer guards the hunk/line operations the way
// WorkingDiff labels them: if either side of the diff is an LFS
// pointer, partial staging refuses instead of applying a patch
// to pointer lines. Re-read at operation time, like the
// fingerprint check, so a file that became a pointer since the
// diff was loaded is still refused.
func (r *Repo) refuseLFSPointer(ctx context.Context, c Change, kind WorkingKind) error {
	var oldSide, newSide blobSide
	var err error
	if kind == WorkingStaged {
		oldPath := c.Path
		if c.OrigPath != "" {
			oldPath = c.OrigPath
		}
		if oldSide, err = r.headSide(ctx, oldPath); err != nil {
			return err
		}
		if newSide, err = r.indexSide(ctx, c.Path); err != nil {
			return err
		}
	} else {
		if oldSide, err = r.indexSide(ctx, c.Path); err != nil {
			return err
		}
		if newSide, err = r.worktreeSide(c.Path); err != nil {
			return err
		}
	}
	if IsLFSPointer(oldSide.text) || IsLFSPointer(newSide.text) {
		return fmt.Errorf("cannot partially stage %s: %s", c.Path, lfsPointerWholeOnly)
	}
	return nil
}

// freshHunk re-reads the diff and returns the hunk the user saw,
// refusing when it is gone or different.
func (r *Repo) freshHunk(ctx context.Context, c Change, kind WorkingKind, index int, fp string) (rawPatch, Hunk, error) {
	if c.Conflicted() {
		return rawPatch{}, Hunk{}, fmt.Errorf("cannot partially stage %s: it is conflicted — resolve the conflict first", c.Path)
	}
	patch, err := r.loadPatch(ctx, c, kind)
	if err != nil {
		return rawPatch{}, Hunk{}, err
	}
	if reason := wholeOnlyReason(c, patch.header); reason != "" {
		return rawPatch{}, Hunk{}, fmt.Errorf("cannot partially stage %s: %s", c.Path, reason)
	}
	if err := r.refuseLFSPointer(ctx, c, kind); err != nil {
		return rawPatch{}, Hunk{}, err
	}
	if index < 0 || index >= len(patch.hunks) || patch.hunks[index].Fingerprint != fp {
		return rawPatch{}, Hunk{}, ErrDiffChanged
	}
	return patch, patch.hunks[index], nil
}

// StageHunk stages one hunk of the unstaged (index → worktree)
// diff. The rest of the file stays unstaged; a commit takes exactly
// the staged snapshot.
func (r *Repo) StageHunk(ctx context.Context, c Change, index int, fp string) error {
	patch, hunk, err := r.freshHunk(ctx, c, WorkingUnstaged, index, fp)
	if err != nil {
		return err
	}
	text, err := buildPatch(patch.header, []Hunk{hunk})
	if err != nil {
		return err
	}
	return r.applyPatch(ctx, text, "--cached")
}

// UnstageHunk removes one hunk from the index (HEAD → index diff),
// leaving the worktree untouched.
func (r *Repo) UnstageHunk(ctx context.Context, c Change, index int, fp string) error {
	patch, hunk, err := r.freshHunk(ctx, c, WorkingStaged, index, fp)
	if err != nil {
		return err
	}
	text, err := buildPatch(patch.header, []Hunk{hunk})
	if err != nil {
		return err
	}
	return r.applyPatch(ctx, text, "--cached", "--reverse")
}

// DiscardHunk reverts one unstaged hunk in the working tree. The
// index is untouched, so a partially staged file keeps its staged
// part. Irreversible: the caller confirms first.
func (r *Repo) DiscardHunk(ctx context.Context, c Change, index int, fp string) error {
	patch, hunk, err := r.freshHunk(ctx, c, WorkingUnstaged, index, fp)
	if err != nil {
		return err
	}
	text, err := buildPatch(patch.header, []Hunk{hunk})
	if err != nil {
		return err
	}
	return r.applyPatch(ctx, text, "--reverse")
}

// LineSide is which side of the diff a line selection is on.
type LineSide int

const (
	LineOld LineSide = iota // deleted lines live here
	LineNew                 // added lines live here
)

// LineSelection is a set of selected changed lines on both sides
// of a diff at once: Old ranges name deleted lines by their
// 0-based line number in the diff's old side, New ranges name
// added lines by their 0-based line number in the new side.
// Ranges are inclusive, global (not per-hunk, so one range may
// span hunks), and may overlap or arrive unsorted — Normalized
// canonicalises them. Selecting a range that covers context
// lines is fine; only the changed lines inside it act.
type LineSelection struct {
	Old [][2]int
	New [][2]int
}

// Empty reports whether no range is selected on either side.
func (s LineSelection) Empty() bool {
	return len(s.Old) == 0 && len(s.New) == 0
}

// Normalized validates the ranges and returns them sorted with
// overlapping or adjacent ranges merged, so a selection built up
// from several gutter drags acts exactly once per line.
func (s LineSelection) Normalized() (LineSelection, error) {
	norm := func(ranges [][2]int, side string) ([][2]int, error) {
		var out [][2]int
		for _, r := range ranges {
			if r[0] < 0 || r[1] < r[0] {
				return nil, fmt.Errorf("invalid %s line range %d-%d", side, r[0], r[1])
			}
			out = append(out, r)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i][0] != out[j][0] {
				return out[i][0] < out[j][0]
			}
			return out[i][1] < out[j][1]
		})
		merged := out[:0]
		for _, r := range out {
			if n := len(merged); n > 0 && r[0] <= merged[n-1][1]+1 {
				if r[1] > merged[n-1][1] {
					merged[n-1][1] = r[1]
				}
				continue
			}
			merged = append(merged, r)
		}
		return merged, nil
	}
	var err error
	if s.Old, err = norm(s.Old, "old"); err != nil {
		return LineSelection{}, err
	}
	if s.New, err = norm(s.New, "new"); err != nil {
		return LineSelection{}, err
	}
	return s, nil
}

func rangePicked(ranges [][2]int, line int) bool {
	for _, r := range ranges {
		if line >= r[0] && line <= r[1] {
			return true
		}
	}
	return false
}

// outLine is one line of a transformed hunk before markers are
// placed. srcNoNL/dstNoNL record that this line, if it ends up
// last on the patch's source/destination side, has no trailing
// newline there — inherited from a "\ No newline at end of
// file" marker on the original line it came from. A line that is
// not last on a side always has its newline on that side.
type outLine struct {
	prefix  byte // ' ', '-' or '+'
	text    string
	srcNoNL bool
	dstNoNL bool
}

// transformLines builds the patch that applies exactly the
// selected line changes, in one of two directions:
//
//   - forward (inverse=false, staging): source is the diff's old
//     side, destination is old-plus-selected. Selected deletions
//     stay deletions, selected additions stay additions,
//     unselected deletions become context (they stay), unselected
//     additions drop out (they are not taken).
//   - inverse (unstaging and discarding): source is the diff's
//     new side as it stands (index, or worktree for discard),
//     destination is new-minus-selected. A selected addition
//     becomes a deletion, a selected deletion is re-added,
//     unselected additions become context (they stay),
//     unselected deletions drop out (absent on both sides). It
//     cannot reuse the forward patch with --reverse: that patch's
//     destination is old-plus-selected, which the index — holding
//     the unselected staged changes too — does not match.
//
// No-newline markers are re-derived, not copied: a marker goes
// after the last source line when it lacks a newline in the
// source, and after the last destination line when it lacks one
// in the destination (one marker when a context line is both).
// A context line whose newline status differs between the sides
// — the classic case is selecting only an addition after a
// no-newline last line, which gains its newline in the
// destination — splits into a -/+ pair of the same text so each
// side's status is expressible. Hunk headers are recounted and
// their destination starts shifted by what earlier transformed
// hunks gained or lost; a hunk with no selected change drops
// out entirely.
func transformLines(patch rawPatch, sel LineSelection, inverse bool) ([]Hunk, error) {
	sel, err := sel.Normalized()
	if err != nil {
		return nil, err
	}
	var out []Hunk
	selected := 0
	delta := 0 // net line shift from earlier transformed hunks
	for _, h := range patch.hunks {
		oldLine, newLine := h.OldStart-1, h.NewStart-1
		var lines []outLine
		changed := false
		for i := 0; i < len(h.Lines); i++ {
			line := h.Lines[i]
			if strings.HasPrefix(line, "\\") {
				continue // marker: consumed with its line below
			}
			marker := i+1 < len(h.Lines) && strings.HasPrefix(h.Lines[i+1], "\\")
			text := line[1:]
			switch line[0] {
			case ' ':
				lines = append(lines, outLine{' ', text, marker, marker})
				oldLine++
				newLine++
			case '-':
				picked := rangePicked(sel.Old, oldLine)
				switch {
				case picked && !inverse:
					lines = append(lines, outLine{prefix: '-', text: text, srcNoNL: marker})
					changed = true
					selected++
				case picked && inverse:
					// Re-adding a staged/discarded deletion.
					lines = append(lines, outLine{prefix: '+', text: text, dstNoNL: marker})
					changed = true
					selected++
				case !inverse:
					// Not taken: the line stays, so it is
					// context here.
					lines = append(lines, outLine{' ', text, marker, marker})
				}
				// Inverse + unpicked: absent from the source
				// before and after; the line drops out.
				oldLine++
			case '+':
				picked := rangePicked(sel.New, newLine)
				switch {
				case picked && !inverse:
					lines = append(lines, outLine{prefix: '+', text: text, dstNoNL: marker})
					changed = true
					selected++
				case picked && inverse:
					// Removing a staged/discarded addition.
					lines = append(lines, outLine{prefix: '-', text: text, srcNoNL: marker})
					changed = true
					selected++
				case inverse:
					// Stays: context.
					lines = append(lines, outLine{' ', text, marker, marker})
				}
				// Forward + unpicked: not in the destination
				// snapshot; the line drops out.
				newLine++
			}
		}
		if !changed {
			continue
		}
		lines = splitContextNewlines(lines)
		// Place markers and count sides.
		lastSrc, lastDst := -1, -1
		for i, l := range lines {
			if l.prefix != '+' {
				lastSrc = i
			}
			if l.prefix != '-' {
				lastDst = i
			}
		}
		var body []string
		oldCount, newCount := 0, 0
		for i, l := range lines {
			if l.prefix != '+' {
				oldCount++
			}
			if l.prefix != '-' {
				newCount++
			}
			body = append(body, string(l.prefix)+l.text)
			if (i == lastSrc && l.srcNoNL) || (i == lastDst && l.dstNoNL) {
				body = append(body, "\\ No newline at end of file")
			}
		}
		// Starts name where the hunk anchors on each side. The
		// source side keeps the original start (old side
		// forward, new side inverse); the destination side
		// shifts by the net lines earlier hunks gained or lost.
		// A side with no lines names the line before the
		// insertion/deletion point: when the original hunk had
		// lines on that side, its start names the first of
		// them, so step back one.
		srcStart, dstStart := h.OldStart, h.OldStart+delta
		origSrcCount := h.OldCount
		if inverse {
			srcStart, dstStart = h.NewStart, h.NewStart+delta
			origSrcCount = h.NewCount
		}
		if oldCount == 0 && srcStart > 0 && origSrcCount > 0 {
			srcStart--
		}
		if newCount == 0 && dstStart > 0 {
			dstStart--
		}
		out = append(out, Hunk{
			Header:   fmt.Sprintf("@@ -%d,%d +%d,%d @@", srcStart, oldCount, dstStart, newCount),
			OldStart: srcStart, OldCount: oldCount,
			NewStart: dstStart, NewCount: newCount,
			Lines: body,
		})
		delta += newCount - oldCount
	}
	if selected == 0 {
		return nil, errors.New("no changed lines are selected — select added lines on the new side or deleted lines on the old side")
	}
	return out, nil
}

// splitContextNewlines rewrites context lines whose trailing
// newline exists on one side of the transformed patch but not
// the other into a -/+ pair of the same text. That happens when
// a no-newline last line stops being last (an addition after it
// is taken, so it gains a newline in the destination) or the
// mirror image. A context line that is last on both sides with
// the same status stays context and takes a single marker.
func splitContextNewlines(lines []outLine) []outLine {
	lastSrc, lastDst := -1, -1
	for i, l := range lines {
		if l.prefix != '+' {
			lastSrc = i
		}
		if l.prefix != '-' {
			lastDst = i
		}
	}
	var out []outLine
	for i, l := range lines {
		if l.prefix == ' ' {
			srcHasNL := !(l.srcNoNL && i == lastSrc)
			dstHasNL := !(l.dstNoNL && i == lastDst)
			if srcHasNL != dstHasNL {
				out = append(out,
					outLine{prefix: '-', text: l.text, srcNoNL: !srcHasNL},
					outLine{prefix: '+', text: l.text, dstNoNL: !dstHasNL})
				continue
			}
		}
		out = append(out, l)
	}
	return out
}

// freshPatch re-reads the diff and checks the whole-patch
// fingerprint the user reviewed.
func (r *Repo) freshPatch(ctx context.Context, c Change, kind WorkingKind, fp string) (rawPatch, error) {
	if c.Conflicted() {
		return rawPatch{}, fmt.Errorf("cannot partially stage %s: it is conflicted — resolve the conflict first", c.Path)
	}
	patch, err := r.loadPatch(ctx, c, kind)
	if err != nil {
		return rawPatch{}, err
	}
	if reason := wholeOnlyReason(c, patch.header); reason != "" {
		return rawPatch{}, fmt.Errorf("cannot partially stage %s: %s", c.Path, reason)
	}
	if err := r.refuseLFSPointer(ctx, c, kind); err != nil {
		return rawPatch{}, err
	}
	if fingerprint(patch.raw) != fp {
		return rawPatch{}, ErrDiffChanged
	}
	return patch, nil
}

// StageLinesSelection stages exactly the selected lines of the
// unstaged diff — added and deleted ranges together, in one
// operation. The fingerprint, whole-file and LFS guards are the
// freshPatch ones every line operation shares.
func (r *Repo) StageLinesSelection(ctx context.Context, c Change, sel LineSelection, fp string) error {
	patch, err := r.freshPatch(ctx, c, WorkingUnstaged, fp)
	if err != nil {
		return err
	}
	hunks, err := transformLines(patch, sel, false)
	if err != nil {
		return err
	}
	text, err := buildPatch(patch.header, hunks)
	if err != nil {
		return err
	}
	return r.applyPatch(ctx, text, "--cached")
}

// UnstageLinesSelection removes exactly the selected lines from
// the index, leaving the worktree untouched.
func (r *Repo) UnstageLinesSelection(ctx context.Context, c Change, sel LineSelection, fp string) error {
	patch, err := r.freshPatch(ctx, c, WorkingStaged, fp)
	if err != nil {
		return err
	}
	hunks, err := transformLines(patch, sel, true)
	if err != nil {
		return err
	}
	text, err := buildPatch(patch.header, hunks)
	if err != nil {
		return err
	}
	// Forward, not --reverse: transformLines already built the
	// index-to-index-minus-selected patch (see its comment). The
	// header's ---/+++ still name the file; git apply --cached
	// checks content, not which side the names came from.
	return r.applyPatch(ctx, text, "--cached")
}

// DiscardLinesSelection reverts exactly the selected lines in
// the working tree: the inverse transform builds the
// worktree-to-worktree-minus-selected patch and applies it
// forward to the worktree (not --cached), so the index — and
// any staged part of the file — is untouched. Irreversible:
// the caller confirms first, naming that.
func (r *Repo) DiscardLinesSelection(ctx context.Context, c Change, sel LineSelection, fp string) error {
	patch, err := r.freshPatch(ctx, c, WorkingUnstaged, fp)
	if err != nil {
		return err
	}
	hunks, err := transformLines(patch, sel, true)
	if err != nil {
		return err
	}
	text, err := buildPatch(patch.header, hunks)
	if err != nil {
		return err
	}
	return r.applyPatch(ctx, text)
}

func singleSideSelection(side LineSide, start, end int) LineSelection {
	if side == LineOld {
		return LineSelection{Old: [][2]int{{start, end}}}
	}
	return LineSelection{New: [][2]int{{start, end}}}
}

// StageLines stages only the selected lines of one side of the
// unstaged diff; StageLinesSelection is the mixed form.
func (r *Repo) StageLines(ctx context.Context, c Change, side LineSide, start, end int, fp string) error {
	return r.StageLinesSelection(ctx, c, singleSideSelection(side, start, end), fp)
}

// UnstageLines removes only the selected lines of one side from
// the index; UnstageLinesSelection is the mixed form.
func (r *Repo) UnstageLines(ctx context.Context, c Change, side LineSide, start, end int, fp string) error {
	return r.UnstageLinesSelection(ctx, c, singleSideSelection(side, start, end), fp)
}

// RollbackResult reports what a rollback did, per category, so the
// UI never claims an untracked file was deleted when it was left.
type RollbackResult struct {
	RolledBack    []string // tracked paths restored to HEAD
	Deleted       []string // files removed from the worktree (staged-new, rename target, untracked when chosen)
	LeftUntracked []string // untracked paths kept because deletion was not chosen
}

// Rollback discards uncommitted changes for the given files —
// IntelliJ's Rollback…: tracked files return to HEAD in both index
// and worktree (staged and unstaged parts alike), a staged-new file
// or rename target is removed, a rename's original comes back, a
// deleted file is restored. Untracked files are deleted only when
// deleteUntracked is explicitly true; otherwise they are left and
// reported. Conflicted paths refuse the whole operation before
// anything is touched: rolling back a conflict is a merge decision,
// not a discard. There is no undo and no safety stash; the caller
// confirms with the file list first.
func (r *Repo) Rollback(ctx context.Context, changes []Change, deleteUntracked bool) (RollbackResult, error) {
	var result RollbackResult
	seen := map[string]bool{}
	for _, c := range changes {
		if seen[c.Path] {
			// A staged deletion plus a recreated untracked file
			// at the same path is two status entries; restoring
			// then deleting (or the reverse) would do the
			// opposite of one of them. Refuse the ambiguity.
			return result, fmt.Errorf("cannot roll back %s: it appears twice in the selection (staged deletion and recreated untracked file) — roll back one entry at a time", c.Path)
		}
		seen[c.Path] = true
	}
	var conflicted []string
	for _, c := range changes {
		if c.Conflicted() {
			conflicted = append(conflicted, c.Path)
		}
	}
	if len(conflicted) > 0 {
		return result, fmt.Errorf("cannot roll back conflicted file(s) %s — resolve the conflict first",
			strings.Join(conflicted, ", "))
	}

	var restore []string // paths restored from HEAD in one git call
	var removeIndex []string
	var removeFiles []string
	for _, c := range changes {
		switch {
		case c.Untracked():
			if deleteUntracked {
				removeFiles = append(removeFiles, c.Path)
			} else {
				result.LeftUntracked = append(result.LeftUntracked, c.Path)
			}
		case c.OrigPath != "":
			// Rename/copy: original back from HEAD, new path out
			// of index and worktree.
			restore = append(restore, c.OrigPath)
			removeIndex = append(removeIndex, c.Path)
			removeFiles = append(removeFiles, c.Path)
			result.RolledBack = append(result.RolledBack, c.Path)
		case c.Index == 'A':
			// Staged new file: not in HEAD, so discarding it
			// removes it from index and worktree. (Unchecking
			// the box is the keep-the-file operation.)
			removeIndex = append(removeIndex, c.Path)
			removeFiles = append(removeFiles, c.Path)
			result.RolledBack = append(result.RolledBack, c.Path)
		default:
			restore = append(restore, c.Path)
			result.RolledBack = append(result.RolledBack, c.Path)
		}
	}

	if len(restore) > 0 {
		args := []string{"restore", "--source=HEAD", "--staged", "--worktree", "--"}
		for _, p := range restore {
			args = append(args, literal(p))
		}
		if _, err := r.runner.Run(ctx, r.Root, args...); err != nil {
			return result, err
		}
	}
	if len(removeIndex) > 0 {
		args := []string{"rm", "--cached", "-f", "--ignore-unmatch", "--"}
		for _, p := range removeIndex {
			args = append(args, literal(p))
		}
		if _, err := r.runner.Run(ctx, r.Root, args...); err != nil {
			return result, err
		}
	}
	for _, p := range removeFiles {
		full := filepath.Join(r.Root, filepath.FromSlash(p))
		if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			return result, fmt.Errorf("rolled back, but deleting %s failed: %w", p, err)
		}
		result.Deleted = append(result.Deleted, p)
		r.pruneEmptyDirs(filepath.Dir(full))
	}
	return result, nil
}

// pruneEmptyDirs removes now-empty parent directories up to the
// repository root, so deleting the last untracked file in a new
// folder does not leave the folder behind. Stops at the first
// non-empty directory; never removes the root itself.
func (r *Repo) pruneEmptyDirs(dir string) {
	root := filepath.Clean(r.Root)
	for dir = filepath.Clean(dir); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if err := os.Remove(dir); err != nil {
			return // non-empty or gone: either way, stop
		}
	}
}
