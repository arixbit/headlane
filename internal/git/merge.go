package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The merge tool's engine half: reading a conflict's three stages,
// parsing the conflict markers git left in the working tree, and
// writing a resolution back. The rules that matter are IntelliJ's:
// neither side is ever lost silently, nothing is marked resolved
// except by an explicit Apply / Accept, and a result that still
// carries conflict markers is refused unless the caller explicitly
// confirmed applying it that way.

// MaxMergeBytes is the text-editor size guard, the same 4MB the diff
// view uses: bigger files resolve by choosing a side, not by loading
// three copies into editors.
const MaxMergeBytes = 4 << 20

// ConflictSide is one stage of an unmerged path. Present is false
// when that side deleted (or never added) the file — the
// delete/modify and add/add shapes.
type ConflictSide struct {
	Present bool
	Mode    string // git mode: 100644, 100755, 120000, 160000
	Content string // blob bytes as a string; empty when absent or too large to load
	Size    int64  // blob size in bytes, known even when Content was not loaded
}

// Conflict is one unmerged path with everything the merge tool
// shows: the three stages, the working-tree file as git left it
// (auto-merged parts plus conflict markers), and honest labels for
// the two sides. Ours/Theirs are git's stage 2 / stage 3 — during a
// rebase those swap their everyday meaning (stage 2 is the branch
// being rebased onto, stage 3 is your commit being replayed), so
// the labels name the actual commits instead of trusting the words.
type Conflict struct {
	Path      string
	Base      ConflictSide // stage 1, absent in add/add
	Ours      ConflictSide // stage 2
	Theirs    ConflictSide // stage 3
	Worktree  string       // working-tree content, "" when absent or too large to load
	HasWork   bool         // the file exists in the working tree
	WorkSize  int64        // working-tree size, known even when not loaded
	Operation Operation    // merge/rebase/cherry-pick/revert, "" for stash pop and friends
	// OursLabel / TheirsLabel name the sides for the pane headers,
	// e.g. "main (current)" vs "feature (incoming)", or in a rebase
	// "main (onto — stage 2)" vs "'feature' commit abc1234 (yours, replayed)".
	OursLabel   string
	TheirsLabel string
}

// Kind names the conflict shape for the Conflicts dialog:
// "content", "add/add", "deleted by them", "deleted by us",
// "added by us", "added by them", "both deleted".
func (c Conflict) Kind() string {
	switch {
	case c.Base.Present && c.Ours.Present && c.Theirs.Present:
		return "content"
	case !c.Base.Present && c.Ours.Present && c.Theirs.Present:
		return "add/add"
	case c.Base.Present && c.Ours.Present && !c.Theirs.Present:
		return "modified by us, deleted by them"
	case c.Base.Present && !c.Ours.Present && c.Theirs.Present:
		return "deleted by us, modified by them"
	case !c.Base.Present && c.Ours.Present:
		return "added by us"
	case !c.Base.Present && c.Theirs.Present:
		return "added by them"
	default:
		return "both deleted"
	}
}

// Binary reports whether any side (or the working tree) is not
// text: binary conflicts resolve by choosing a side, never in the
// text editor. Symlinks and gitlinks count too — their "content"
// is a target path / a commit, and writing it as a regular file
// would corrupt the entry.
func (c Conflict) Binary() bool {
	for _, side := range []ConflictSide{c.Base, c.Ours, c.Theirs} {
		if side.Present && side.Mode != "100644" && side.Mode != "100755" {
			return true
		}
		if side.Present && !isText(side.Content) {
			return true
		}
	}
	return c.HasWork && !isText(c.Worktree)
}

func isText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// TooLarge reports whether any side exceeds the editor guard.
func (c Conflict) TooLarge() bool {
	for _, side := range []ConflictSide{c.Base, c.Ours, c.Theirs} {
		if side.Size > MaxMergeBytes || int64(len(side.Content)) > MaxMergeBytes {
			return true
		}
	}
	return c.WorkSize > MaxMergeBytes || int64(len(c.Worktree)) > MaxMergeBytes
}

// Editable reports whether the three-pane text editor can open this
// conflict: both sides present as text (a deleted side is a choice,
// not an edit) and within the size guard.
func (c Conflict) Editable() bool {
	// HasWork matters: with the working-tree file deleted by hand,
	// the center would open empty and Apply could write that empty
	// result over both sides. That shape is a side choice.
	return c.Ours.Present && c.Theirs.Present && c.HasWork &&
		!c.Binary() && !c.TooLarge()
}

// stageEntry is one `git ls-files -u` record.
type stageEntry struct {
	mode, oid string
	stage     int
}

// unmergedStages groups ls-files -u output by path.
func (r *Repo) unmergedStages(ctx context.Context) (map[string]map[int]stageEntry, []string, error) {
	out, err := r.runner.Run(ctx, r.Root, "ls-files", "-u", "-z")
	if err != nil {
		return nil, nil, err
	}
	byPath := map[string]map[int]stageEntry{}
	var order []string
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		meta, path, ok := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, nil, fmt.Errorf("git ls-files -u: malformed record %q", rec)
		}
		stage, err := strconv.Atoi(fields[2])
		if err != nil || stage < 1 || stage > 3 {
			return nil, nil, fmt.Errorf("git ls-files -u: bad stage in %q", rec)
		}
		if _, seen := byPath[path]; !seen {
			byPath[path] = map[int]stageEntry{}
			order = append(order, path)
		}
		byPath[path][stage] = stageEntry{mode: fields[0], oid: fields[1], stage: stage}
	}
	sort.Strings(order)
	return byPath, order, nil
}

// Conflicts lists every unmerged path, sorted, without loading blob
// contents — the Conflicts dialog's rows. Kind comes from which
// stages exist.
func (r *Repo) Conflicts(ctx context.Context) ([]Conflict, error) {
	byPath, order, err := r.unmergedStages(ctx)
	if err != nil {
		return nil, err
	}
	op, err := r.OperationState(ctx)
	if err != nil {
		return nil, err
	}
	ours, theirs := r.sideLabels(ctx, op)
	var conflicts []Conflict
	for _, path := range order {
		c := Conflict{Path: path, Operation: op, OursLabel: ours, TheirsLabel: theirs}
		for stage, side := range map[int]*ConflictSide{1: &c.Base, 2: &c.Ours, 3: &c.Theirs} {
			if e, ok := byPath[path][stage]; ok {
				side.Present = true
				side.Mode = e.mode
			}
		}
		conflicts = append(conflicts, c)
	}
	return conflicts, nil
}

// ConflictDetail loads one conflict fully: the three stage blobs
// and the working-tree file. It errors when the path is not
// unmerged any more (resolved elsewhere since the list was read),
// so the editor never opens on a stale conflict.
func (r *Repo) ConflictDetail(ctx context.Context, path string) (Conflict, error) {
	byPath, _, err := r.unmergedStages(ctx)
	if err != nil {
		return Conflict{}, err
	}
	stages, ok := byPath[path]
	if !ok {
		return Conflict{}, fmt.Errorf("%s is no longer conflicted — refresh and reopen", path)
	}
	op, err := r.OperationState(ctx)
	if err != nil {
		return Conflict{}, err
	}
	ours, theirs := r.sideLabels(ctx, op)
	c := Conflict{Path: path, Operation: op, OursLabel: ours, TheirsLabel: theirs}
	for stage, side := range map[int]*ConflictSide{1: &c.Base, 2: &c.Ours, 3: &c.Theirs} {
		e, ok := stages[stage]
		if !ok {
			continue
		}
		side.Present = true
		side.Mode = e.mode
		if e.mode == "160000" {
			continue // gitlink: the oid is a commit, not a blob to read
		}
		// Size first: a huge blob must not be loaded just to learn
		// it exceeds the editor guard.
		out, err := r.runner.Run(ctx, r.Root, "cat-file", "-s", e.oid)
		if err != nil {
			return Conflict{}, err
		}
		size, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if err != nil {
			return Conflict{}, fmt.Errorf("git cat-file -s: bad size %q", out)
		}
		side.Size = size
		if size > MaxMergeBytes {
			continue
		}
		out, err = r.runner.Run(ctx, r.Root, "cat-file", "blob", e.oid)
		if err != nil {
			return Conflict{}, err
		}
		side.Content = string(out)
	}
	// The working-tree file, read directly: it is what git's merge
	// produced (markers included) plus any hand edits since.
	full, err := r.worktreePath(path)
	if err != nil {
		return Conflict{}, err
	}
	if info, err := os.Stat(full); err == nil {
		c.HasWork = true
		c.WorkSize = info.Size()
		if info.Size() <= MaxMergeBytes {
			data, err := os.ReadFile(full)
			if err != nil {
				return Conflict{}, err
			}
			c.Worktree = string(data)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Conflict{}, err
	}
	return c, nil
}

// worktreePath joins a repository-relative path to the root and
// refuses anything that would escape it — paths come from git, but
// a rename conflict can carry names a plain join should not trust.
func (r *Repo) worktreePath(path string) (string, error) {
	full := filepath.Join(r.Root, filepath.FromSlash(path))
	rel, err := filepath.Rel(r.Root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the repository", path)
	}
	return full, nil
}

// sideLabels names stage 2 and stage 3 for the operation in
// progress. The rebase case is the trap: git's "ours" there is the
// branch you are rebasing onto and "theirs" is your own commit
// being replayed, the opposite of the merge intuition, so the
// labels say exactly that instead of "yours/theirs" alone.
func (r *Repo) sideLabels(ctx context.Context, op Operation) (ours, theirs string) {
	r.refreshHead(ctx)
	current := r.Branch
	if current == "" && r.Head != "" {
		current = short(r.Head) + " (detached)"
	}
	if current == "" {
		current = "HEAD"
	}
	switch op {
	case OpMerge:
		theirs = "incoming"
		if head := r.gitPathFile(ctx, "MERGE_HEAD"); head != "" {
			theirs = r.describeRef(ctx, strings.TrimSpace(head)) + " (incoming)"
		}
		if msg := r.gitPathFile(ctx, "MERGE_MSG"); msg != "" {
			if first, _, _ := strings.Cut(msg, "\n"); strings.HasPrefix(first, "Merge ") {
				theirs = strings.TrimPrefix(first, "Merge ") + " (incoming)"
			}
		}
		return current + " (current)", theirs
	case OpRebase:
		onto := "the branch being rebased onto"
		if data := r.rebaseFile(ctx, "onto"); data != "" {
			onto = r.describeRef(ctx, strings.TrimSpace(data))
		}
		yours := "your commit being replayed"
		if name := r.rebaseFile(ctx, "head-name"); name != "" {
			yours = "'" + strings.TrimPrefix(strings.TrimSpace(name), "refs/heads/") + "' commit being replayed"
		}
		if stopped := r.rebaseFile(ctx, "stopped-sha"); stopped != "" {
			yours += " " + short(strings.TrimSpace(stopped))
		}
		// In a rebase, stage 2 (left) is onto, stage 3 (right) is
		// yours — say so, because every other tool's "ours" here
		// misleads.
		return onto + " (onto — left is not your branch)", yours + " (yours)"
	case OpCherryPick:
		theirs = "cherry-picked commit"
		if head := r.gitPathFile(ctx, "CHERRY_PICK_HEAD"); head != "" {
			theirs = r.describeRef(ctx, strings.TrimSpace(head)) + " (cherry-picked)"
		}
		return current + " (current)", theirs
	case OpRevert:
		theirs = "revert of the commit"
		if head := r.gitPathFile(ctx, "REVERT_HEAD"); head != "" {
			theirs = "revert of " + r.describeRef(ctx, strings.TrimSpace(head))
		}
		return current + " (current)", theirs
	default:
		// Stash pop/apply and anything else that leaves stages
		// without an operation state: stage 3 is the incoming
		// change (the stash), stage 2 is where you stand.
		return current + " (current)", "incoming (stash or other)"
	}
}

func short(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

// describeRef renders a hash as "abc1234 'subject'" when git knows
// it, else the short hash alone. Best-effort: labels must never
// fail the merge tool.
func (r *Repo) describeRef(ctx context.Context, hash string) string {
	if hash == "" {
		return ""
	}
	out, err := r.runner.Run(ctx, r.Root, "log", "-1", "--format=%h %s", hash)
	if err != nil {
		return short(hash)
	}
	return strings.TrimSpace(string(out))
}

// gitPathFile reads a file under the git directory (MERGE_HEAD and
// friends), "" when absent.
func (r *Repo) gitPathFile(ctx context.Context, name string) string {
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--git-path", name)
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(data)
}

func (r *Repo) rebaseFile(ctx context.Context, name string) string {
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if data := r.gitPathFile(ctx, dir+"/"+name); data != "" {
			return data
		}
	}
	return ""
}

// ErrUnresolvedMarkers is ApplyResolution refusing a result that
// still contains conflict markers without explicit confirmation.
var ErrUnresolvedMarkers = errors.New("the result still contains conflict markers")

// ApplyResolution writes result to the working tree and stages it
// (marking the conflict resolved) — IntelliJ's Apply. The write is
// atomic (temp file in the same directory, then rename) and keeps
// the file's mode: the working-tree file's when it exists, else the
// surviving side's executable bit. Line endings and a missing
// final newline survive exactly, because result is written as-is.
//
// It refuses when the path is no longer conflicted (someone
// resolved it since the editor opened — overwriting that silently
// would lose their resolution), and when result still has conflict
// markers unless allowMarkers says the user confirmed exactly that.
func (r *Repo) ApplyResolution(ctx context.Context, path, result string, allowMarkers bool) error {
	detail, err := r.ConflictDetail(ctx, path)
	if err != nil {
		return err
	}
	if detail.Binary() {
		return fmt.Errorf("%s is not a text conflict — accept a side instead", path)
	}
	if !allowMarkers {
		n, err := UnresolvedCount(result)
		if err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w (%d chunk(s) left)", ErrUnresolvedMarkers, n)
		}
	}
	full, err := r.worktreePath(path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(full); err == nil {
		mode = info.Mode().Perm()
	} else if detail.Ours.Mode == "100755" || detail.Theirs.Mode == "100755" {
		mode = 0o755
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), ".headlane-merge-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once renamed
	if _, err := tmp.WriteString(result); err != nil {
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
	if err := os.Rename(tmpName, full); err != nil {
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root, "add", "--", literal(path)); err != nil {
		return fmt.Errorf("wrote the resolution to %s but staging it failed: %w", path, err)
	}
	return nil
}

// Side picks a whole side of a conflict.
type Side int

const (
	SideOurs Side = iota
	SideTheirs
)

// AcceptSide resolves the whole file as one side — IntelliJ's
// Accept Yours / Accept Theirs. A present side is checked out from
// its stage (mode preserved by git) and staged; an absent side
// means that side deleted the file, so accepting it removes the
// file and stages the deletion. The caller confirms with the
// side's label first; this never runs unasked.
func (r *Repo) AcceptSide(ctx context.Context, path string, side Side) error {
	detail, err := r.ConflictDetail(ctx, path)
	if err != nil {
		return err
	}
	chosen := detail.Ours
	flag := "--ours"
	if side == SideTheirs {
		chosen = detail.Theirs
		flag = "--theirs"
	}
	if !chosen.Present {
		// Accepting the deletion: remove the file and stage that.
		// -f because the working tree holds the other side's
		// modification; the confirm dialog already named the loss.
		_, err := r.runner.Run(ctx, r.Root, "rm", "-f", "--", literal(path))
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root, "checkout", flag, "--", literal(path)); err != nil {
		return err
	}
	_, err = r.runner.Run(ctx, r.Root, "add", "--", literal(path))
	return err
}

// Chunk is one piece of a conflicted file: either common text both
// sides agree on (the auto-merged parts, already in the result) or
// one conflict with its two (three, in diff3 style) versions.
// Start/End are byte offsets of the whole chunk in the parsed
// content, markers included, so accepting a side is a splice.
type Chunk struct {
	Conflict bool
	Text     string // common text, when not a conflict
	Ours     string
	Base     string // diff3 base section, "" when absent or empty
	HasBase  bool
	Theirs   string
	// Marker labels as git wrote them ("HEAD", "feature", …).
	OursLabel   string
	TheirsLabel string
	Start, End  int // byte span in the source content
	StartLine   int // 0-based line of Start
	EndLine     int // 0-based line of the last line in the span
}

// splitLines splits s into lines keeping their endings, so joining
// the pieces reproduces s byte for byte — CRLF, a missing final
// newline and all.
func splitLines(s string) []string {
	var lines []string
	for len(s) > 0 {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			lines = append(lines, s)
			break
		}
		lines = append(lines, s[:i+1])
		s = s[i+1:]
	}
	return lines
}

// markerKind reports whether a line is a conflict marker and of
// which kind: '<' ours start, '|' base start (diff3), '='
// separator, '>' theirs end. Git writes seven marker characters
// (more with a larger conflict-marker-size), then a space and a
// label, or nothing. The separator is markers alone. A line of
// marker characters inside file content that does not fit this
// shape is content, not a marker — but one that fits exactly is
// indistinguishable from git's own, which is git's ambiguity too.
func markerKind(line string) (kind byte, label string, ok bool) {
	trimmed := strings.TrimRight(line, "\r\n")
	if len(trimmed) < 7 {
		return 0, "", false
	}
	c := trimmed[0]
	if c != '<' && c != '|' && c != '=' && c != '>' {
		return 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == c {
		n++
	}
	if n < 7 {
		return 0, "", false
	}
	rest := trimmed[n:]
	if c == '=' {
		if rest != "" {
			return 0, "", false
		}
		return c, "", true
	}
	if rest != "" && !strings.HasPrefix(rest, " ") {
		return 0, "", false
	}
	return c, strings.TrimSpace(rest), true
}

// ParseChunks splits conflicted content into common and conflict
// chunks. Malformed markers — an unterminated conflict, a nested
// start, a separator outside a conflict — are an error naming the
// line, never a guess: guessing here could drop a side.
func ParseChunks(content string) ([]Chunk, error) {
	lines := splitLines(content)
	var chunks []Chunk
	offset := 0 // byte offset of lines[i]
	var common strings.Builder
	commonStart, commonLine := 0, 0
	flushCommon := func(end, endLine int) {
		if common.Len() > 0 {
			chunks = append(chunks, Chunk{
				Text: common.String(), Start: commonStart, End: end,
				StartLine: commonLine, EndLine: endLine,
			})
			common.Reset()
		}
	}
	i := 0
	for i < len(lines) {
		kind, label, isMarker := markerKind(lines[i])
		if !isMarker {
			if common.Len() == 0 {
				commonStart, commonLine = offset, i
			}
			common.WriteString(lines[i])
			offset += len(lines[i])
			i++
			continue
		}
		if kind != '<' {
			return nil, fmt.Errorf("conflict marker %q at line %d outside a conflict",
				strings.TrimRight(lines[i], "\r\n"), i+1)
		}
		flushCommon(offset, i-1)
		chunk := Chunk{Conflict: true, OursLabel: label, Start: offset, StartLine: i}
		offset += len(lines[i])
		i++
		// Ours section, then optional diff3 base, separator, theirs.
		section := &chunk.Ours
		seenSep := false
		for {
			if i >= len(lines) {
				return nil, fmt.Errorf("unterminated conflict starting at line %d", chunk.StartLine+1)
			}
			kind, label, isMarker := markerKind(lines[i])
			if isMarker {
				switch {
				case kind == '|' && section == &chunk.Ours && !seenSep:
					chunk.HasBase = true
					section = &chunk.Base
				case kind == '=' && !seenSep:
					seenSep = true
					section = &chunk.Theirs
				case kind == '>' && seenSep:
					chunk.TheirsLabel = label
					offset += len(lines[i])
					chunk.End = offset
					chunk.EndLine = i
					i++
					chunks = append(chunks, chunk)
					goto next
				default:
					return nil, fmt.Errorf("unexpected conflict marker %q at line %d",
						strings.TrimRight(lines[i], "\r\n"), i+1)
				}
				offset += len(lines[i])
				i++
				continue
			}
			*section += lines[i]
			offset += len(lines[i])
			i++
		}
	next:
	}
	flushCommon(offset, len(lines)-1)
	return chunks, nil
}

// ConflictsIn returns just the conflict chunks of parsed content.
func ConflictsIn(chunks []Chunk) []Chunk {
	var out []Chunk
	for _, c := range chunks {
		if c.Conflict {
			out = append(out, c)
		}
	}
	return out
}

// UnresolvedCount is how many conflict chunks remain in content.
func UnresolvedCount(content string) (int, error) {
	chunks, err := ParseChunks(content)
	if err != nil {
		return 0, err
	}
	return len(ConflictsIn(chunks)), nil
}

// Choice is a per-chunk resolution.
type Choice int

const (
	AcceptOurs Choice = iota
	AcceptTheirs
	AcceptBoth // ours, then theirs — IntelliJ's accept-both
)

// ResolveChunk returns content with its index-th conflict chunk
// replaced by the chosen side. Everything else — common text, the
// other chunks, line endings — is byte-identical. AcceptBoth joins
// the sides with a newline when ours does not end with one, so the
// last line of ours and the first of theirs do not glue together.
func ResolveChunk(content string, index int, choice Choice) (string, error) {
	chunks, err := ParseChunks(content)
	if err != nil {
		return "", err
	}
	conflicts := ConflictsIn(chunks)
	if index < 0 || index >= len(conflicts) {
		return "", fmt.Errorf("conflict chunk %d out of range (%d unresolved)", index, len(conflicts))
	}
	chunk := conflicts[index]
	var replacement string
	switch choice {
	case AcceptOurs:
		replacement = chunk.Ours
	case AcceptTheirs:
		replacement = chunk.Theirs
	case AcceptBoth:
		replacement = chunk.Ours
		if replacement != "" && !strings.HasSuffix(replacement, "\n") && chunk.Theirs != "" {
			replacement += "\n"
		}
		replacement += chunk.Theirs
	default:
		return "", fmt.Errorf("unknown chunk choice %d", choice)
	}
	var buf bytes.Buffer
	buf.WriteString(content[:chunk.Start])
	buf.WriteString(replacement)
	buf.WriteString(content[chunk.End:])
	return buf.String(), nil
}
