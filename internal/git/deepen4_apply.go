package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Deepen-shallow batch 4, engine only: applying one chunk of a
// commit's diff to the working tree (IntelliJ's Apply Chunk /
// Append Chunk), editing the staged side of a diff in place,
// checking the remote for incoming commits without fetching and
// resetting to the upstream, and interactive rebase that keeps
// merge commits (--rebase-merges) instead of refusing them.
//
// Same rules as the rest of the engine: names and hashes are
// validated before git runs, every operation re-reads fresh state
// and refuses on a stale fingerprint, nothing is staged, stashed
// or discarded silently, and git's own errors come back verbatim
// with the tree left as git left it. The UI wiring is the
// caller's; protected-branch warnings are the caller's too.

// --- shared helpers -------------------------------------------------

// indexEntry is one `git ls-files -s` row for a path.
type indexEntry struct {
	mode  string
	hash  string
	stage int
}

// indexStageEntries lists the index rows for path: none when the path
// is not in the index, one at stage 0 normally, several (stages
// 1-3) when it is unmerged.
func (r *Repo) indexStageEntries(ctx context.Context, path string) ([]indexEntry, error) {
	out, err := r.runner.Run(ctx, r.Root, "ls-files", "-s", "-z", "--", literal(path))
	if err != nil {
		return nil, err
	}
	var entries []indexEntry
	for _, record := range strings.Split(string(out), "\x00") {
		if record == "" {
			continue
		}
		meta, _, found := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			return nil, fmt.Errorf("git ls-files: malformed entry %q", record)
		}
		stage, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, fmt.Errorf("git ls-files: bad stage in %q", record)
		}
		entries = append(entries, indexEntry{mode: fields[0], hash: fields[1], stage: stage})
	}
	return entries, nil
}

// singleIndexEntry is indexStageEntries for operations that need one
// settled entry: an unmerged path is refused with the reason.
func (r *Repo) singleIndexEntry(ctx context.Context, path string) (indexEntry, bool, error) {
	entries, err := r.indexStageEntries(ctx, path)
	if err != nil {
		return indexEntry{}, false, err
	}
	if len(entries) == 0 {
		return indexEntry{}, false, nil
	}
	if len(entries) > 1 || entries[0].stage != 0 {
		return indexEntry{}, false, fmt.Errorf(
			"%s is unmerged in the index — resolve the conflict first", path)
	}
	return entries[0], true, nil
}

// restoreIndexEntry puts path's index entry back to entry (or
// removes it when exists is false). It is how a --3way chunk
// apply, which stages its result, is returned to unstaged: the
// working tree keeps the merged content, the index keeps exactly
// what it had before.
func (r *Repo) restoreIndexEntry(ctx context.Context, path string, entry indexEntry, exists bool) error {
	if !exists {
		_, err := r.runner.Run(ctx, r.Root,
			"rm", "--cached", "-f", "--ignore-unmatch", "--", literal(path))
		return err
	}
	_, err := r.runner.Run(ctx, r.Root, "update-index", "--add",
		"--cacheinfo", entry.mode+","+entry.hash+","+path)
	return err
}

// runGitStdin runs git with stdin fed verbatim (hash-object
// --stdin) and returns stdout. It mirrors runGitCapture's
// verbatim error shape but honours a configured git binary
// (Settings GitPath) when the runner carries one.
func (r *Repo) runGitStdin(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	bin := "git"
	if er, ok := r.runner.(ExecRunner); ok && er.Binary != "" {
		bin = er.Binary
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = r.Root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if out := strings.TrimSpace(stdout.String()); out != "" && out != msg {
			if msg != "" {
				msg += "\n"
			}
			msg += out
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

// --- 1. apply / append one chunk of a commit ------------------------

// ChunkMode is how ApplyCommitChunk takes a hunk into the
// working tree: apply it in place, or append its added lines to
// the end of the file.
type ChunkMode int

const (
	// ChunkApply applies the hunk patch to the working tree at
	// its context position (plain git apply, --3way fallback).
	ChunkApply ChunkMode = iota
	// ChunkAppend appends the hunk's added lines to the end of
	// the working file, wherever they originally belonged.
	ChunkAppend
)

// commitChunkPatch is one file's parsed diff in one commit,
// with the fingerprint the caller reviewed.
type commitChunkPatch struct {
	patch       rawPatch
	fingerprint string
	commit      string // resolved full hash
}

// CommitFileHunks returns the hunks commit changed in path,
// diffed against the commit's first parent (against the empty
// tree for a root commit; for a merge commit the first parent is
// the branch it landed on, the same side CommitFiles shows).
// The fingerprint identifies this exact patch: pass it back to
// ApplyCommitChunk, which re-reads and refuses when it no longer
// matches. A path the commit did not change, a binary file, a
// rename/copy, a mode or type change, a symlink/submodule, an
// LFS pointer and a file over the diff size guard are refused
// with the reason — there is no chunk machinery for those, and
// pretending otherwise would corrupt them.
func (r *Repo) CommitFileHunks(ctx context.Context, commit, path string) ([]Hunk, string, error) {
	loaded, err := r.loadCommitChunkPatch(ctx, commit, path)
	if err != nil {
		return nil, "", err
	}
	return loaded.patch.hunks, loaded.fingerprint, nil
}

func (r *Repo) loadCommitChunkPatch(ctx context.Context, commit, path string) (commitChunkPatch, error) {
	if err := validHash(commit); err != nil {
		return commitChunkPatch{}, err
	}
	if !validPath(path) {
		return commitChunkPatch{}, fmt.Errorf("commit chunk: bad path %q", path)
	}
	out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", commit+"^{commit}")
	if err != nil {
		return commitChunkPatch{}, fmt.Errorf("commit %s does not resolve to a commit", commit)
	}
	resolved := strings.TrimSpace(string(out))
	out, err = r.runner.Run(ctx, r.Root, "log", "-1", "--format=%P", resolved)
	if err != nil {
		return commitChunkPatch{}, err
	}
	parents := strings.Fields(strings.TrimSpace(string(out)))
	parent := ""
	if len(parents) > 0 {
		parent = parents[0]
	}

	// The raw diff over the whole commit decides the shapes
	// chunk apply refuses. It runs without a pathspec on
	// purpose: a pathspec limited to the new name can hide the
	// rename pairing and present a rename as a plain addition.
	var rawArgs []string
	if parent == "" {
		rawArgs = []string{"diff-tree", "--root", "--no-commit-id", "-r",
			"--raw", "-z", "-M", "--no-abbrev", resolved}
	} else {
		rawArgs = []string{"diff", "--raw", "-z", "-M", "--no-abbrev", parent, resolved}
	}
	rawOut, err := r.runner.Run(ctx, r.Root, rawArgs...)
	if err != nil {
		return commitChunkPatch{}, err
	}
	entry, found, err := rawDiffEntry(rawOut, path)
	if err != nil {
		return commitChunkPatch{}, err
	}
	if !found {
		return commitChunkPatch{}, fmt.Errorf(
			"%s was not changed in commit %s", path, resolved[:7])
	}
	if reason := chunkRefusal(entry); reason != "" {
		return commitChunkPatch{}, fmt.Errorf(
			"cannot apply a chunk of %s from %s: %s", path, resolved[:7], reason)
	}

	// Size and LFS guards on both sides, like WorkingDiff.
	for _, rev := range []string{parent, resolved} {
		if rev == "" {
			continue
		}
		side, err := r.treeSide(ctx, rev, path)
		if err != nil {
			return commitChunkPatch{}, err
		}
		if side.tooLarge {
			return commitChunkPatch{}, fmt.Errorf(
				"cannot apply a chunk of %s from %s: file over 4 MiB — take the whole file instead",
				path, resolved[:7])
		}
		if side.exists && IsLFSPointer(side.text) {
			return commitChunkPatch{}, fmt.Errorf(
				"cannot apply a chunk of %s from %s: %s",
				path, resolved[:7], lfsPointerWholeOnly)
		}
	}

	var diffArgs []string
	if parent == "" {
		diffArgs = []string{"diff-tree", "--root", "--no-commit-id", "-r",
			"--no-color", "--full-index", "-U3", "-M", resolved, "--", literal(path)}
	} else {
		diffArgs = []string{"diff", "--no-color", "--full-index", "-U3", "-M",
			parent, resolved, "--", literal(path)}
	}
	diffOut, err := r.runner.Run(ctx, r.Root, diffArgs...)
	if err != nil {
		return commitChunkPatch{}, err
	}
	patch, err := parsePatch(string(diffOut))
	if err != nil {
		return commitChunkPatch{}, err
	}
	for _, line := range patch.header {
		if strings.HasPrefix(line, "Binary files") ||
			strings.HasPrefix(line, "GIT binary patch") {
			return commitChunkPatch{}, fmt.Errorf(
				"cannot apply a chunk of %s from %s: binary file — take the whole file instead",
				path, resolved[:7])
		}
	}
	return commitChunkPatch{
		patch:       patch,
		fingerprint: fingerprint(resolved + "\x00" + path + "\x00" + patch.raw),
		commit:      resolved,
	}, nil
}

// rawEntry is one `git diff --raw -z` record.
type rawEntry struct {
	oldMode, newMode string
	status           byte
	path, origPath   string
}

// rawDiffEntry finds path's record in raw -z output. A rename
// whose original is path counts as found (with origPath set) so
// the caller refuses it as a rename instead of reporting the
// file unchanged.
func rawDiffEntry(out []byte, path string) (rawEntry, bool, error) {
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); i++ {
		record := fields[i]
		if record == "" {
			continue
		}
		// ":100644 100644 <old> <new> M" then path field(s).
		meta := strings.Fields(strings.TrimPrefix(record, ":"))
		if len(meta) != 5 || len(meta[4]) == 0 {
			return rawEntry{}, false, fmt.Errorf("git diff --raw: malformed record %q", record)
		}
		entry := rawEntry{oldMode: meta[0], newMode: meta[1], status: meta[4][0]}
		if entry.status == 'R' || entry.status == 'C' {
			if i+2 >= len(fields) {
				return rawEntry{}, false, fmt.Errorf("git diff --raw: rename without paths in %q", record)
			}
			entry.origPath, entry.path = fields[i+1], fields[i+2]
			i += 2
		} else {
			if i+1 >= len(fields) {
				return rawEntry{}, false, fmt.Errorf("git diff --raw: record without path %q", record)
			}
			entry.path = fields[i+1]
			i++
		}
		if entry.path == path || entry.origPath == path {
			return entry, true, nil
		}
	}
	return rawEntry{}, false, nil
}

// chunkRefusal is why a raw diff entry has no chunk machinery,
// "" when it does. Additions and deletions pass (their modes
// are 000000 on one side); a mode change between two real modes
// does not.
func chunkRefusal(entry rawEntry) string {
	switch entry.status {
	case 'R':
		return "renamed file — take the whole file instead"
	case 'C':
		return "copied file — take the whole file instead"
	case 'T':
		return "type change — take the whole file instead"
	}
	for _, mode := range []string{entry.oldMode, entry.newMode} {
		switch mode {
		case "120000":
			return "symlink — take the whole file instead"
		case "160000":
			return "submodule — take the whole entry instead"
		}
	}
	if entry.oldMode != "000000" && entry.newMode != "000000" &&
		entry.oldMode != entry.newMode {
		return "mode change — take the whole file instead"
	}
	return ""
}

// treeSide reads path at rev with the size guard, for the LFS
// check. A missing path is exists=false, not an error.
func (r *Repo) treeSide(ctx context.Context, rev, path string) (blobSide, error) {
	out, err := r.runner.Run(ctx, r.Root, "ls-tree", "-z", "-l", rev, "--", literal(path))
	if err != nil {
		return blobSide{}, err
	}
	if len(out) == 0 {
		return blobSide{}, nil
	}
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
	content, ok, err := r.FileAt(ctx, rev, path)
	if err != nil || !ok {
		return blobSide{exists: ok}, err
	}
	return blobSide{text: content, exists: true}, nil
}

// buildChunkPatch assembles a one-hunk patch from the commit
// diff header. Unlike buildPatch it keeps the index line: the
// --3way fallback finds the preimage blob through it. The plain
// apply ignores it.
func buildChunkPatch(header []string, hunk Hunk) (string, error) {
	var b strings.Builder
	seenOld, seenNew := false, false
	for _, line := range header {
		switch {
		case strings.HasPrefix(line, "diff --git "),
			strings.HasPrefix(line, "index "),
			// Without the new/deleted mode line git apply
			// reads --- /dev/null as a file to modify, not a
			// creation. (Mode-change lines never reach here:
			// chunkRefusal refused them.)
			strings.HasPrefix(line, "new file mode "),
			strings.HasPrefix(line, "deleted file mode "):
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
	b.WriteString(hunk.Header + "\n")
	for _, line := range hunk.Lines {
		b.WriteString(line + "\n")
	}
	return b.String(), nil
}

// applyChunkPatch writes the patch to a private temp file and
// runs git apply with flags, returning git's stdout (the --3way
// check reports "cleanly" vs "with conflicts" there).
func (r *Repo) applyChunkPatch(ctx context.Context, patch string, flags ...string) (string, error) {
	f, err := os.CreateTemp("", "headlane-chunk-*.patch")
	if err != nil {
		return "", err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.WriteString(patch); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	args := append([]string{"apply", "--whitespace=nowarn"}, flags...)
	args = append(args, name)
	return r.runGitCombined(ctx, args...)
}

// runGitCombined runs git and returns stdout and stderr
// together: git apply --check --3way reports "with conflicts"
// on stderr while exiting 0, and the runner's stdout-only
// success path would hide exactly the signal the caller needs.
// Errors keep the runner's verbatim shape.
func (r *Repo) runGitCombined(ctx context.Context, args ...string) (string, error) {
	bin := "git"
	if er, ok := r.runner.(ExecRunner); ok && er.Binary != "" {
		bin = er.Binary
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = r.Root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	combined := strings.TrimSpace(stderr.String())
	if out := strings.TrimSpace(stdout.String()); out != "" && out != combined {
		if combined != "" {
			combined += "\n"
		}
		combined += out
	}
	if err != nil {
		if combined == "" {
			combined = err.Error()
		}
		return combined, fmt.Errorf("git %s: %s", strings.Join(args, " "), combined)
	}
	return combined, nil
}

// ApplyCommitChunk takes one hunk of CommitFileHunks into the
// working tree. The fingerprint must be the one CommitFileHunks
// returned for this commit and path; a stale one refuses
// (ErrDiffChanged) before anything is touched. The result is
// never staged: ChunkApply is a plain git apply, and when that
// fails and the --3way fallback succeeds the index entry is
// restored to exactly what it was, because --3way stages its
// result. A chunk already present in the working tree, a
// --3way conflict, and every other git refusal come back as an
// error with the working tree untouched — conflicts are
// surfaced, never written as markers over the user's file.
// ChunkAppend requires the working file to exist and appends
// the hunk's added lines at its end. Refused mid-operation and
// on an unmerged path, where the index holds conflict stages.
func (r *Repo) ApplyCommitChunk(ctx context.Context, commit, path string,
	hunkIndex int, fp string, mode ChunkMode) error {
	if mode != ChunkApply && mode != ChunkAppend {
		return fmt.Errorf("unknown chunk mode %d", int(mode))
	}
	if err := r.guardNoOperation(ctx, "apply a chunk"); err != nil {
		return err
	}
	loaded, err := r.loadCommitChunkPatch(ctx, commit, path)
	if err != nil {
		return err
	}
	if fp == "" || fp != loaded.fingerprint {
		return ErrDiffChanged
	}
	if hunkIndex < 0 || hunkIndex >= len(loaded.patch.hunks) {
		return fmt.Errorf("chunk %d does not exist in %s at %s (%d chunk(s)) — refresh and review again",
			hunkIndex, path, loaded.commit[:7], len(loaded.patch.hunks))
	}
	hunk := loaded.patch.hunks[hunkIndex]
	entry, entryExists, err := r.singleIndexEntry(ctx, path)
	if err != nil {
		return err
	}
	if entryExists && (entry.mode == "120000" || entry.mode == "160000") {
		return fmt.Errorf("cannot apply a chunk to %s: it is a symlink/submodule in the index", path)
	}
	if mode == ChunkAppend {
		return r.appendChunk(path, hunk)
	}
	return r.applyChunk(ctx, path, loaded, hunk, entry, entryExists)
}

func (r *Repo) applyChunk(ctx context.Context, path string, loaded commitChunkPatch,
	hunk Hunk, entry indexEntry, entryExists bool) error {
	full := filepath.Join(r.Root, filepath.FromSlash(path))
	if info, err := os.Lstat(full); err == nil {
		if info.IsDir() {
			return fmt.Errorf("cannot apply a chunk to %s: it is a directory in the working tree", path)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("cannot apply a chunk to %s: it is a symlink in the working tree", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	patch, err := buildChunkPatch(loaded.patch.header, hunk)
	if err != nil {
		return err
	}
	// Already present is its own honest answer, not a generic
	// patch failure — and the --3way fallback would happily
	// "merge" it into a no-op success, hiding that nothing was
	// taken. A reverse check that passes is exactly "the
	// chunk's result is already in the working tree".
	if _, err := r.applyChunkPatch(ctx, patch, "--check", "--reverse"); err == nil {
		return fmt.Errorf("chunk %d of %s is already present in the working tree — nothing was applied",
			hunk.Index, path)
	}
	if _, err := r.applyChunkPatch(ctx, patch); err == nil {
		return nil
	} else {
		plainErr := err
		// Plain apply is atomic for one file, so the tree is
		// untouched; the --3way fallback merges against the
		// preimage blob named in the index line. Pre-check it:
		// a conflicting --3way would write markers and unmerged
		// index stages over the user's file, so a conflict is
		// surfaced as an error here instead, tree untouched.
		out, checkErr := r.applyChunkPatch(ctx, patch, "--check", "--3way")
		if checkErr != nil {
			return fmt.Errorf("chunk %d of %s does not apply: %v (three-way fallback: %v)",
				hunk.Index, path, plainErr, checkErr)
		}
		if strings.Contains(out, "with conflicts") {
			return fmt.Errorf(
				"chunk %d of %s conflicts with the working tree — nothing was applied; take the whole file or edit by hand",
				hunk.Index, path)
		}
		if _, err := r.applyChunkPatch(ctx, patch, "--3way"); err != nil {
			return err
		}
		// --3way staged its result; put the index entry back.
		if err := r.restoreIndexEntry(ctx, path, entry, entryExists); err != nil {
			return fmt.Errorf(
				"chunk %d of %s was applied to the working tree, but restoring its index entry failed, so the result is staged: %w",
				hunk.Index, path, err)
		}
		return nil
	}
}

// appendChunk appends the hunk's added lines to the working
// file. The file must exist as a regular text file; a missing
// newline at its end is supplied before the first appended
// line, and a no-newline marker on the hunk's last added line
// is honoured at the new end of file.
func (r *Repo) appendChunk(path string, hunk Hunk) error {
	var added []string
	lastAddedNoNL := false
	for i, line := range hunk.Lines {
		if !strings.HasPrefix(line, "+") {
			continue
		}
		added = append(added, line[1:])
		lastAddedNoNL = i+1 < len(hunk.Lines) &&
			strings.HasPrefix(hunk.Lines[i+1], "\\")
	}
	if len(added) == 0 {
		return fmt.Errorf("chunk %d of %s adds no lines — there is nothing to append",
			hunk.Index, path)
	}
	full := filepath.Join(r.Root, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cannot append a chunk to %s: the file does not exist in the working tree", path)
	}
	if err != nil {
		return err
	}
	if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("cannot append a chunk to %s: it is not a regular file in the working tree", path)
	}
	if info.Size() > maxDiffBytes {
		return fmt.Errorf("cannot append a chunk to %s: file over 4 MiB", path)
	}
	content, err := os.ReadFile(full)
	if err != nil {
		return err
	}
	if isBinaryText(string(content)) {
		return fmt.Errorf("cannot append a chunk to %s: binary file", path)
	}
	if IsLFSPointer(string(content)) {
		return fmt.Errorf("cannot append a chunk to %s: %s", path, lfsPointerWholeOnly)
	}
	var b strings.Builder
	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		b.WriteString("\n")
	}
	for i, line := range added {
		b.WriteString(line)
		if i < len(added)-1 || !lastAddedNoNL {
			b.WriteString("\n")
		}
	}
	f, err := os.OpenFile(full, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// --- 2. editable staged side ----------------------------------------

// StagedFingerprint identifies staged content for
// WriteStagedContent's stale check: fingerprint the content
// StagedContent returned, pass it back as expectedFingerprint.
func StagedFingerprint(content string) string {
	return fingerprint("headlane-staged\x00" + content)
}

// stagedEntry reads path's index entry and blob content with
// the editable-side guards: the path must be in the index at
// stage 0 as a regular file, not a symlink, gitlink,
// intent-to-add entry, skip-worktree/assume-unchanged entry
// (rewriting the entry would silently clear those bits), binary
// blob, LFS pointer or over-size file.
func (r *Repo) stagedEntry(ctx context.Context, path string) (indexEntry, string, error) {
	if !validPath(path) {
		return indexEntry{}, "", fmt.Errorf("staged content: bad path %q", path)
	}
	entry, exists, err := r.singleIndexEntry(ctx, path)
	if err != nil {
		return indexEntry{}, "", err
	}
	if !exists {
		return indexEntry{}, "", fmt.Errorf(
			"%s is not in the index — there is no staged side to edit", path)
	}
	switch entry.mode {
	case "100644", "100755":
	case "120000":
		return indexEntry{}, "", fmt.Errorf("%s is a symlink in the index — its staged side is not editable text", path)
	case "160000":
		return indexEntry{}, "", fmt.Errorf("%s is a submodule in the index — its staged side is not editable text", path)
	case "0":
		return indexEntry{}, "", fmt.Errorf("%s is an intent-to-add entry — stage real content first", path)
	default:
		return indexEntry{}, "", fmt.Errorf("%s has index mode %s — its staged side is not editable text", path, entry.mode)
	}
	out, err := r.runner.Run(ctx, r.Root, "ls-files", "-v", "-z", "--", literal(path))
	if err != nil {
		return indexEntry{}, "", err
	}
	if record := strings.TrimRight(string(out), "\x00"); len(record) > 0 {
		tag := record[0]
		if tag == 'S' {
			return indexEntry{}, "", fmt.Errorf("%s is skip-worktree in the index — clear that bit before editing its staged side", path)
		}
		if tag >= 'a' && tag <= 'z' {
			return indexEntry{}, "", fmt.Errorf("%s is assume-unchanged in the index — clear that bit before editing its staged side", path)
		}
	}
	sizeOut, err := r.runner.Run(ctx, r.Root, "cat-file", "-s", entry.hash)
	if err != nil {
		return indexEntry{}, "", err
	}
	if size, err := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64); err == nil &&
		size > maxDiffBytes {
		return indexEntry{}, "", fmt.Errorf("%s is over 4 MiB in the index — its staged side is not editable here", path)
	}
	content, err := r.runner.Run(ctx, r.Root, "cat-file", "-p", entry.hash)
	if err != nil {
		return indexEntry{}, "", err
	}
	if isBinaryText(string(content)) {
		return indexEntry{}, "", fmt.Errorf("%s is binary in the index — its staged side is not editable text", path)
	}
	if IsLFSPointer(string(content)) {
		return indexEntry{}, "", fmt.Errorf("%s: %s", path, lfsPointerWholeOnly)
	}
	return entry, string(content), nil
}

// StagedContent returns path's staged (index) content — the
// editable side of the HEAD→Index diff. Guards are
// stagedEntry's: unmerged, symlink, gitlink, binary, LFS
// pointer and over-size entries are refused with the reason.
func (r *Repo) StagedContent(ctx context.Context, path string) (string, error) {
	_, content, err := r.stagedEntry(ctx, path)
	return content, err
}

// WriteStagedContent replaces path's staged content with
// content, leaving the working tree untouched: the new blob is
// written with hash-object -w --stdin (verbatim, no clean
// filter — the index holds cleaned content by definition) and
// the index entry is pointed at it with update-index
// --cacheinfo, preserving the entry's mode. expectedFingerprint
// must be StagedFingerprint of the content the caller loaded;
// if the index changed since, the write refuses
// (ErrDiffChanged) and the index keeps the newer content. The
// fingerprint covers content, so a mode-only change since load
// is preserved rather than detected. Binary, LFS-pointer and
// over-size replacement content is refused, as are the
// stagedEntry shapes and any write mid-operation.
func (r *Repo) WriteStagedContent(ctx context.Context, path, content, expectedFingerprint string) error {
	if err := r.guardNoOperation(ctx, "edit the staged side"); err != nil {
		return err
	}
	if len(content) > maxDiffBytes {
		return fmt.Errorf("staged content for %s is over 4 MiB — not written", path)
	}
	if isBinaryText(content) {
		return fmt.Errorf("staged content for %s is binary — not written", path)
	}
	if IsLFSPointer(content) {
		return fmt.Errorf("staged content for %s is an LFS pointer — not written", path)
	}
	entry, current, err := r.stagedEntry(ctx, path)
	if err != nil {
		return err
	}
	if expectedFingerprint == "" || expectedFingerprint != StagedFingerprint(current) {
		return ErrDiffChanged
	}
	out, err := r.runGitStdin(ctx, content, "hash-object", "-w", "--stdin")
	if err != nil {
		return err
	}
	hash := strings.TrimSpace(string(out))
	if err := validHash(hash); err != nil {
		return fmt.Errorf("git hash-object returned %q, not a blob hash", hash)
	}
	if _, err := r.runner.Run(ctx, r.Root, "update-index", "--add",
		"--cacheinfo", entry.mode+","+hash+","+path); err != nil {
		return err
	}
	// Verify the entry landed as written; a silent mismatch
	// would leave the UI showing content the index does not hold.
	after, exists, err := r.singleIndexEntry(ctx, path)
	if err != nil {
		return err
	}
	if !exists || after.hash != hash || after.mode != entry.mode {
		return fmt.Errorf("writing the staged side of %s did not land as expected (index holds %s %s)",
			path, after.mode, after.hash)
	}
	return nil
}

// --- 3. incoming check and reset to upstream ------------------------

// IncomingInfo is CheckIncoming's verdict for the current
// branch's upstream, asked of the remote itself.
type IncomingInfo struct {
	Remote   string // upstream remote name
	Branch   string // branch on the remote
	Upstream string // "origin/main"
	// LocalHash is HEAD; RemoteHash is the remote branch's tip
	// as ls-remote just reported it.
	LocalHash  string
	RemoteHash string
	// HasIncoming reports commits on the remote branch that
	// HEAD does not contain.
	HasIncoming bool
	// Diverged reports both sides holding commits the other
	// lacks, on the evidence available locally (see
	// CheckIncoming for the not-yet-fetched case).
	Diverged bool
	// BehindKnown is how many commits the remote-tracking ref
	// holds that HEAD does not, when the tracking ref already
	// matches the remote tip; -1 when it does not, because the
	// incoming commits have not been fetched and cannot be
	// counted locally.
	BehindKnown int
}

// CheckIncoming asks the upstream remote where its branch stands
// (git ls-remote) without fetching: no objects move, no
// remote-tracking ref changes, the working tree is untouched.
// HasIncoming compares the remote tip against HEAD. BehindKnown
// counts only when the tracking ref already equals the remote
// tip; otherwise it is -1, unknown until a fetch. Diverged is
// exact when the remote tip object exists locally; when it has
// never been fetched, it is inferred from HEAD against the
// tracking ref (local commits past the tracking ref plus a
// moved remote read as diverged) and BehindKnown=-1 marks the
// uncertainty. No current branch, no upstream, and a remote
// branch that no longer exists are errors, with the info filled
// in as far as it got.
func (r *Repo) CheckIncoming(ctx context.Context) (IncomingInfo, error) {
	info := IncomingInfo{BehindKnown: -1}
	r.refreshHead(ctx)
	push, err := r.PushInfo(ctx)
	if err != nil {
		return info, err
	}
	info.LocalHash = r.Head
	if r.Branch == "" || r.Head == "" {
		return info, ErrNoBranch
	}
	if push.Upstream == "" {
		return info, fmt.Errorf(
			"branch %s has no upstream — set one before checking for incoming commits", r.Branch)
	}
	info.Remote, info.Branch, info.Upstream = push.UpstreamRemote, push.UpstreamBranch, push.Upstream
	if info.Remote != "." {
		if err := r.knownRemote(ctx, info.Remote); err != nil {
			return info, err
		}
	}
	out, err := r.runner.Run(ctx, r.Root,
		"ls-remote", info.Remote, "refs/heads/"+info.Branch)
	if err != nil {
		return info, err
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return info, fmt.Errorf(
			"upstream branch %s no longer exists on remote %s", info.Branch, info.Remote)
	}
	if err := validHash(fields[0]); err != nil {
		return info, fmt.Errorf("git ls-remote returned %q, not a commit hash", fields[0])
	}
	info.RemoteHash = fields[0]

	tracking := trackingRef(info.Remote, info.Branch)
	trackingHash := ""
	if out, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", tracking+"^{commit}"); err == nil {
		trackingHash = strings.TrimSpace(string(out))
	}
	if trackingHash != "" && trackingHash == info.RemoteHash {
		count, err := r.revListCount(ctx, "HEAD.."+tracking)
		if err != nil {
			return info, err
		}
		info.BehindKnown = count
	}

	if info.RemoteHash == info.LocalHash {
		return info, nil
	}
	if r.objectExists(ctx, info.RemoteHash) {
		// The remote tip is in the local object store, so
		// ancestry answers exactly.
		if r.ancestorOf(ctx, info.RemoteHash, "HEAD") {
			return info, nil // local is strictly ahead
		}
		info.HasIncoming = true
		info.Diverged = !r.ancestorOf(ctx, "HEAD", info.RemoteHash)
		return info, nil
	}
	// Never fetched: the remote tip cannot be an ancestor of
	// HEAD (its object would be here), so something is incoming.
	info.HasIncoming = true
	if trackingHash != "" && !r.ancestorOf(ctx, "HEAD", trackingHash) &&
		trackingHash != info.LocalHash {
		// Local commits the tracking ref does not contain,
		// and the remote moved past that ref: diverged on the
		// available evidence.
		info.Diverged = true
	}
	return info, nil
}

// trackingRef is the local ref that mirrors remote/branch: the
// remote-tracking ref, or the local branch itself for a
// "." (local-branch) upstream.
func trackingRef(remote, branch string) string {
	if remote == "." {
		return "refs/heads/" + branch
	}
	return "refs/remotes/" + remote + "/" + branch
}

func (r *Repo) revListCount(ctx context.Context, rev string) (int, error) {
	out, err := r.runner.Run(ctx, r.Root, "rev-list", "--count", rev)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("git rev-list: bad count %q", out)
	}
	return n, nil
}

func (r *Repo) objectExists(ctx context.Context, hash string) bool {
	_, err := r.runner.Run(ctx, r.Root, "cat-file", "-e", hash+"^{commit}")
	return err == nil
}

// ancestorOf is isAncestor (gaps.go) as a plain predicate: a
// git failure answering "no" is the conservative read here.
func (r *Repo) ancestorOf(ctx context.Context, ancestor, descendant string) bool {
	ok, err := r.isAncestor(ctx, ancestor, descendant)
	return err == nil && ok
}

// ResetToRemote fetches the current branch's upstream and resets
// the branch hard to it — IntelliJ's "reset to remote" escape
// hatch. Local commits past the upstream are left behind (the
// reflog still holds them); that is the operation the caller
// confirmed, and protected-branch warnings are the caller's.
//
// A dirty tree (staged, unstaged or untracked — reset --hard
// would clobber an untracked file standing where the upstream
// has a tracked one) is refused when stashFirst is false.
// When stashFirst is true the changes are stashed first,
// untracked included, the entry is kept, and its selector
// ("stash@{0}") is returned so the caller can name it; a clean
// tree returns "". The fetch runs before any stash, so an
// unreachable remote leaves the tree exactly as it was. A
// failure after stashing returns the stash selector with the
// error: the work is in that entry, never silently dropped.
func (r *Repo) ResetToRemote(ctx context.Context, stashFirst bool) (string, error) {
	if err := r.guardNoOperation(ctx, "reset to the upstream"); err != nil {
		return "", err
	}
	r.refreshHead(ctx)
	push, err := r.PushInfo(ctx)
	if err != nil {
		return "", err
	}
	if r.Branch == "" || r.Head == "" {
		return "", ErrNoBranch
	}
	if push.Upstream == "" {
		return "", fmt.Errorf(
			"branch %s has no upstream — set one before resetting to it", r.Branch)
	}
	remote, branch := push.UpstreamRemote, push.UpstreamBranch
	if remote != "." {
		if err := r.knownRemote(ctx, remote); err != nil {
			return "", err
		}
	}
	dirty, err := r.dirtyCount(ctx)
	if err != nil {
		return "", err
	}
	if dirty > 0 && !stashFirst {
		return "", fmt.Errorf(
			"%d local change(s) — commit or stash them before resetting to %s; nothing was discarded",
			dirty, push.Upstream)
	}

	// Fetch first, with an explicit refspec so the tracking ref
	// is the fetched tip even if fetch refspecs were customised.
	target := trackingRef(remote, branch)
	if remote == "." {
		if _, err := r.runner.Run(ctx, r.Root,
			"fetch", ".", "refs/heads/"+branch); err != nil {
			return "", err
		}
		target = "FETCH_HEAD"
	} else if _, err := r.runner.Run(ctx, r.Root, "fetch", remote,
		"+refs/heads/"+branch+":"+target); err != nil {
		return "", err
	}

	// Re-check: the tree the reset is about to clobber is the
	// one standing now, not the one from before the fetch.
	dirty, err = r.dirtyCount(ctx)
	if err != nil {
		return "", err
	}
	stashRef := ""
	if dirty > 0 {
		if !stashFirst {
			return "", fmt.Errorf(
				"%d local change(s) appeared while fetching — nothing was discarded", dirty)
		}
		message := fmt.Sprintf("Headlane reset to %s", push.Upstream)
		if err := r.StashPush(ctx, message, true, false); err != nil {
			return "", err
		}
		top, err := r.topStash(ctx)
		if err != nil {
			return "", fmt.Errorf("changes were stashed before resetting to %s, but reading the stash back failed: %w",
				push.Upstream, err)
		}
		stashRef = top.Ref
	}
	if _, err := r.runner.Run(ctx, r.Root, "reset", "--hard", target); err != nil {
		r.refreshHead(ctx)
		if stashRef != "" {
			return stashRef, fmt.Errorf(
				"reset to %s failed; your changes are kept in %s: %w",
				push.Upstream, stashRef, err)
		}
		return "", err
	}
	r.refreshHead(ctx)
	return stashRef, nil
}

// dirtyCount counts every status entry, untracked included.
func (r *Repo) dirtyCount(ctx context.Context) (int, error) {
	changes, err := r.Status(ctx)
	if err != nil {
		return 0, err
	}
	for _, c := range changes {
		if c.Conflicted() {
			return 0, fmt.Errorf("resolve conflicts first: %s is unmerged", c.Path)
		}
	}
	return len(changes), nil
}

// --- 4. interactive rebase keeping merges ---------------------------

// InteractiveRebaseMerges is InteractiveRebase for a range that
// contains merge commits: instead of refusing them (or
// flattening them, git's default without --rebase-merges), it
// generates a label/reset/merge -C todo list that replays each
// side branch as its own segment and recreates every merge with
// its original message and two parents. The plan shape is the
// same RebasePlan: Base is the commit before the range ("" for
// --root), Steps are exactly Base..HEAD, each once.
//
// Actions: non-merge commits may pick, drop or reword (reword
// is pick+break, amended by the same drive loop as
// InteractiveRebase, so conflicts and Continue/Abort behave the
// same). Merge commits must pick — dropping or rewording a
// merge, and squash/fixup/edit anywhere (squashing across a
// merge has no honest meaning here), are refused with the
// reason, as are Autosquash and UpdateRefs, which this todo
// generation does not express yet. KeepEmpty and Onto are
// honoured. Reordering is honoured within one branch segment;
// moving a commit across a merge it belongs to (before the
// merge that contains it, or a post-merge commit before its
// merge) is refused rather than silently reordered back.
//
// Topology bounds, refused as complex rather than guessed at:
// octopus merges (more than two parents), a Base that is not on
// HEAD's first-parent chain when no Onto is given, a merge whose
// second parent's segment forks from a commit that has not been
// replayed yet when the merge is reached (criss-cross shapes),
// and any range commit no first-parent segment covers. A merge
// whose second parent is outside the range merges that original
// commit directly — its history is not replayed, which is what
// the plan's step list says. A dirty tracked tree is refused,
// never stashed.
func (r *Repo) InteractiveRebaseMerges(ctx context.Context, plan RebasePlan) error {
	if err := r.guardNoOperation(ctx, "start an interactive rebase"); err != nil {
		return err
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return errors.New("no commits yet — nothing to rebase")
	}
	if plan.Autosquash {
		return errors.New("autosquash is not supported when the rebase keeps merges — fold fixup commits in a separate rebase")
	}
	if plan.UpdateRefs {
		return errors.New("update-refs is not supported when the rebase keeps merges — move stacked branches by hand afterwards")
	}
	base := plan.Base
	if base != "" {
		// Resolve to the full hash: chain forks are full
		// hashes, and a short base would never equal one.
		resolved, err := r.resolveCommitRev(ctx, base)
		if err != nil {
			return fmt.Errorf("rebase base %q: %v", plan.Base, err)
		}
		base = resolved
	}
	commits, err := r.mergeRangeCommits(ctx, base)
	if err != nil {
		return err
	}
	if len(commits) == 0 {
		return errors.New("nothing to rebase")
	}
	onto := ""
	if strings.TrimSpace(plan.Onto) != "" {
		onto, err = r.resolveCommitRev(ctx, strings.TrimSpace(plan.Onto))
		if err != nil {
			return fmt.Errorf("rebase onto %q: %v", plan.Onto, err)
		}
		for _, c := range commits {
			if c.Hash == onto {
				return fmt.Errorf("rebase onto %s is inside the range being rewritten", onto[:7])
			}
		}
	}
	steps, stepIndex, err := validateMergeRebaseSteps(plan.Steps, commits)
	if err != nil {
		return err
	}
	changes, err := r.Status(ctx)
	if err != nil {
		return err
	}
	dirty := 0
	for _, c := range changes {
		if !c.Untracked() {
			dirty++
		}
	}
	if dirty > 0 {
		return fmt.Errorf(
			"%d tracked local change(s) — commit or stash them before an interactive rebase; nothing was stashed for you",
			dirty)
	}

	builder, err := newMergeTodoBuilder(commits, steps, stepIndex, base, onto)
	if err != nil {
		return err
	}
	lines, messages, err := builder.build()
	if err != nil {
		return err
	}

	dir, err := r.rebaseStateDir(ctx)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "todo"),
		[]byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	if err := writePendingMessages(dir, messages); err != nil {
		return err
	}
	seq := filepath.Join(dir, "sequence-editor.sh")
	script := "#!/bin/sh\ncp \"$(dirname \"$0\")/todo\" \"$1\"\n"
	if err := os.WriteFile(seq, []byte(script), 0o755); err != nil {
		return err
	}
	args := []string{"rebase", "-i", "--rebase-merges"}
	if plan.KeepEmpty {
		args = append(args, "--keep-empty", "--empty=keep")
	}
	if onto != "" {
		args = append(args, "--onto", onto)
	}
	if base == "" {
		args = append(args, "--root")
	} else {
		args = append(args, base)
	}
	env := []string{
		"GIT_SEQUENCE_EDITOR=" + shellQuote(seq),
		"GIT_EDITOR=true",
	}
	_, runErr := r.runEnv(ctx, env, args...)
	return r.driveRebase(ctx, runErr)
}

// mergeRangeCommits lists Base..HEAD (all of HEAD for a root
// plan) oldest first in topo order, so every parent in the
// range precedes its children — the order the dialog shows and
// the step list is validated against.
func (r *Repo) mergeRangeCommits(ctx context.Context, base string) ([]Commit, error) {
	rev := "HEAD"
	if base != "" {
		if err := validHash(base); err != nil {
			return nil, err
		}
		if _, err := r.runner.Run(ctx, r.Root,
			"merge-base", "--is-ancestor", base, "HEAD"); err != nil {
			return nil, fmt.Errorf("rebase base %s is not an ancestor of HEAD", base[:7])
		}
		rev = base + "..HEAD"
	}
	out, err := r.runner.Run(ctx, r.Root,
		"log", "--reverse", "--topo-order", rev, logFormat)
	if err != nil {
		return nil, err
	}
	return ParseLog(out)
}

// validateMergeRebaseSteps checks the plan against the range:
// exactly the range's commits each once, merges pick-only,
// squash/fixup/edit refused, reword carrying a message, at
// least one commit kept, no octopus, and no step moved across
// a merge boundary. Returns steps keyed by hash and each
// step's plan position, which segment emission honours for
// reordering within a segment.
func validateMergeRebaseSteps(steps []RebaseStep, commits []Commit) (map[string]RebaseStep, map[string]int, error) {
	if len(steps) == 0 {
		return nil, nil, errors.New("nothing to rebase")
	}
	byHash := make(map[string]Commit, len(commits))
	for _, c := range commits {
		byHash[c.Hash] = c
		if len(c.Parents) > 2 {
			return nil, nil, fmt.Errorf(
				"commit %s is an octopus merge (%d parents) — rebase keeping merges refuses it rather than guessing its topology",
				c.Hash[:7], len(c.Parents))
		}
	}
	byStep := make(map[string]RebaseStep, len(steps))
	stepIndex := make(map[string]int, len(steps))
	kept := 0
	for i, step := range steps {
		if err := validHash(step.Hash); err != nil {
			return nil, nil, err
		}
		commit, inRange := byHash[step.Hash]
		if !inRange {
			return nil, nil, fmt.Errorf("commit %s is not in the rebase range (or appears twice)", step.Hash[:7])
		}
		if _, dup := byStep[step.Hash]; dup {
			return nil, nil, fmt.Errorf("commit %s appears twice in the rebase plan", step.Hash[:7])
		}
		isMerge := len(commit.Parents) > 1
		switch step.Action {
		case RebasePick:
		case RebaseDrop, RebaseReword:
			if isMerge {
				return nil, nil, fmt.Errorf(
					"merge commit %s cannot be %s in a rebase that keeps merges — it must pick, or rebase from after it",
					step.Hash[:7], map[RebaseAction]string{
						RebaseDrop: "dropped", RebaseReword: "reworded",
					}[step.Action])
			}
			if step.Action == RebaseReword && strings.TrimSpace(step.Message) == "" {
				return nil, nil, fmt.Errorf("reword of %s needs a message", step.Hash[:7])
			}
		case RebaseSquash, RebaseFixup:
			return nil, nil, fmt.Errorf(
				"%s of %s is not supported when the rebase keeps merges — squash in a separate rebase of one branch segment",
				step.Action, step.Hash[:7])
		case RebaseEdit:
			return nil, nil, fmt.Errorf(
				"edit of %s is not supported when the rebase keeps merges", step.Hash[:7])
		default:
			return nil, nil, fmt.Errorf("unknown rebase action %q", step.Action)
		}
		byStep[step.Hash] = step
		stepIndex[step.Hash] = i
		if step.Action != RebaseDrop {
			kept++
		}
	}
	for _, c := range commits {
		if _, ok := byStep[c.Hash]; !ok {
			return nil, nil, fmt.Errorf("commit %s is missing from the rebase plan", c.Hash[:7])
		}
	}
	if kept == 0 {
		return nil, nil, errors.New("cannot drop every commit — at least one must be kept")
	}
	// No step crosses a merge boundary: everything a merge
	// contains precedes it, everything after a merge follows it.
	// Reordering inside one segment stays legal.
	for _, c := range commits {
		if len(c.Parents) <= 1 {
			continue
		}
		for ancestor := range rangeAncestors(c, byHash) {
			if stepIndex[ancestor] > stepIndex[c.Hash] {
				return nil, nil, fmt.Errorf(
					"commit %s cannot move after merge %s it belongs to — reorder within one branch segment only",
					ancestor[:7], c.Hash[:7])
			}
		}
		for _, other := range commits {
			if other.Hash == c.Hash {
				continue
			}
			if _, descendant := rangeAncestors(other, byHash)[c.Hash]; descendant &&
				stepIndex[other.Hash] < stepIndex[c.Hash] {
				return nil, nil, fmt.Errorf(
					"commit %s cannot move before merge %s it follows — reorder within one branch segment only",
					other.Hash[:7], c.Hash[:7])
			}
		}
	}
	return byStep, stepIndex, nil
}

// rangeAncestors is every ancestor of c that is itself in the
// range (byHash), c excluded.
func rangeAncestors(c Commit, byHash map[string]Commit) map[string]bool {
	seen := map[string]bool{}
	stack := append([]string(nil), c.Parents...)
	for len(stack) > 0 {
		hash := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		parent, inRange := byHash[hash]
		if !inRange || seen[hash] {
			continue
		}
		seen[hash] = true
		stack = append(stack, parent.Parents...)
	}
	return seen
}

// mergeChain is one first-parent segment of the range: the main
// chain from HEAD, or the side chain a merge's second parent
// leads. commits is oldest first; fork is the first parent of
// the oldest commit ("" for a root).
type mergeChain struct {
	commits []Commit
	fork    string
}

// mergeTodoBuilder decomposes the range into first-parent
// chains and emits the label/reset/merge todo list.
type mergeTodoBuilder struct {
	byHash    map[string]Commit
	steps     map[string]RebaseStep
	stepIndex map[string]int
	base      string
	onto      string
	main      *mergeChain
	side      map[string]*mergeChain // merge hash -> second-parent chain, nil when outside/assigned
	forkPoint map[string]bool        // commits needing a fork label after replay
	lines     []string
	messages  []string
	emitted   map[string]bool
}

func newMergeTodoBuilder(commits []Commit, steps map[string]RebaseStep,
	stepIndex map[string]int, base, onto string) (*mergeTodoBuilder, error) {
	b := &mergeTodoBuilder{
		byHash:    make(map[string]Commit, len(commits)),
		steps:     steps,
		stepIndex: stepIndex,
		base:      base,
		onto:      onto,
		side:      map[string]*mergeChain{},
		forkPoint: map[string]bool{},
		emitted:   map[string]bool{},
	}
	for _, c := range commits {
		b.byHash[c.Hash] = c
	}
	head := commits[len(commits)-1]
	// HEAD is the newest topo commit only if it is the range
	// tip; find it as the commit no other range commit has as
	// parent and that reaches all others — in practice the
	// caller validated Base..HEAD, so the tip is the one whose
	// hash the walk starts from: the last commit is HEAD in
	// topo order for a single-tip range.
	assigned := map[string]bool{}
	walk := func(tip string) *mergeChain {
		var reversed []Commit
		for hash := tip; ; {
			commit, inRange := b.byHash[hash]
			if !inRange || assigned[hash] {
				break
			}
			assigned[hash] = true
			reversed = append(reversed, commit)
			if len(commit.Parents) == 0 {
				break
			}
			hash = commit.Parents[0]
		}
		chain := &mergeChain{}
		for i := len(reversed) - 1; i >= 0; i-- {
			chain.commits = append(chain.commits, reversed[i])
		}
		if len(chain.commits) > 0 && len(chain.commits[0].Parents) > 0 {
			chain.fork = chain.commits[0].Parents[0]
		}
		return chain
	}
	b.main = walk(head.Hash)
	if len(b.main.commits) == 0 {
		return nil, errors.New("rebase range has no main chain to HEAD")
	}
	if base != "" && onto == "" && b.main.fork != base {
		return nil, fmt.Errorf(
			"rebase base %s is not on HEAD's first-parent chain — rebase keeping merges needs a mainline base (or an onto)",
			base[:7])
	}
	// Discover side chains breadth-first: every merge in a
	// chain claims its second parent's first-parent segment.
	queue := []*mergeChain{b.main}
	for len(queue) > 0 {
		chain := queue[0]
		queue = queue[1:]
		for _, c := range chain.commits {
			if len(c.Parents) <= 1 {
				continue
			}
			second := c.Parents[1]
			if _, inRange := b.byHash[second]; !inRange {
				b.side[c.Hash] = nil // merges the original commit
				continue
			}
			if assigned[second] {
				// Already replayed as part of another segment;
				// the merge takes its fork label.
				b.side[c.Hash] = nil
				b.forkPoint[second] = true
				continue
			}
			side := walk(second)
			b.side[c.Hash] = side
			if _, forkInRange := b.byHash[side.fork]; forkInRange {
				b.forkPoint[side.fork] = true
			}
			queue = append(queue, side)
		}
	}
	for _, c := range commits {
		if !assigned[c.Hash] {
			return nil, fmt.Errorf(
				"commit %s is not on any first-parent segment of the range — topology too complex to rebase keeping merges",
				c.Hash[:7])
		}
	}
	return b, nil
}

func (b *mergeTodoBuilder) build() ([]string, []string, error) {
	b.lines = append(b.lines, "label onto")
	reset := "onto"
	if b.base == "" && b.onto == "" {
		reset = "[new root]"
	}
	if err := b.emitChain(b.main, reset); err != nil {
		return nil, nil, err
	}
	return b.lines, b.messages, nil
}

// emitChain replays one segment from resetArg. Consecutive
// non-merge commits emit in plan order, so reordering within
// the segment is honoured; a merge is a barrier — label the
// resume point, replay the side segment, reset back, merge.
func (b *mergeTodoBuilder) emitChain(chain *mergeChain, resetArg string) error {
	b.lines = append(b.lines, "reset "+resetArg)
	var pending []Commit
	flush := func() {
		sort.SliceStable(pending, func(i, j int) bool {
			return b.stepIndex[pending[i].Hash] < b.stepIndex[pending[j].Hash]
		})
		for _, c := range pending {
			step := b.steps[c.Hash]
			switch step.Action {
			case RebaseDrop:
				b.lines = append(b.lines, "drop "+c.Hash)
			case RebaseReword:
				b.lines = append(b.lines, "pick "+c.Hash, "break")
				b.messages = append(b.messages, step.Message)
			default: // pick
				b.lines = append(b.lines, "pick "+c.Hash)
			}
			b.emitted[c.Hash] = true
			if b.forkPoint[c.Hash] {
				b.lines = append(b.lines, "label fork-"+shortHashOf(c.Hash))
			}
		}
		pending = nil
	}
	for _, c := range chain.commits {
		if len(c.Parents) > 1 {
			flush()
			if err := b.emitMerge(c); err != nil {
				return err
			}
			b.emitted[c.Hash] = true
			if b.forkPoint[c.Hash] {
				b.lines = append(b.lines, "label fork-"+shortHashOf(c.Hash))
			}
			continue
		}
		pending = append(pending, c)
	}
	flush()
	return nil
}

func (b *mergeTodoBuilder) emitMerge(c Commit) error {
	resume := "resume-" + shortHashOf(c.Hash)
	b.lines = append(b.lines, "label "+resume)
	second := c.Parents[1]
	var sideLabel string
	if side := b.side[c.Hash]; side != nil && len(side.commits) > 0 {
		resetArg, err := b.sideResetArg(side)
		if err != nil {
			return err
		}
		if err := b.emitChain(side, resetArg); err != nil {
			return err
		}
		sideLabel = "side-" + shortHashOf(c.Hash)
		b.lines = append(b.lines, "label "+sideLabel)
	} else if _, inRange := b.byHash[second]; inRange {
		if !b.emitted[second] {
			return fmt.Errorf(
				"merge %s takes its second parent %s from a segment that has not been replayed yet — topology too complex to rebase keeping merges",
				c.Hash[:7], second[:7])
		}
		sideLabel = "fork-" + shortHashOf(second)
	} else {
		// Second parent outside the range: label the original
		// commit; its history is not replayed.
		sideLabel = "side-" + shortHashOf(c.Hash)
		b.lines = append(b.lines, "reset "+second, "label "+sideLabel)
	}
	b.lines = append(b.lines, "reset "+resume, "merge -C "+c.Hash+" "+sideLabel)
	return nil
}

// sideResetArg is where a side segment starts: onto when it
// forked from the base, its fork label when it forked from a
// commit inside the range (which must already be replayed), a
// new root for a root segment, or the original fork commit
// when the fork is outside the range.
func (b *mergeTodoBuilder) sideResetArg(side *mergeChain) (string, error) {
	switch {
	case side.fork == "":
		if b.onto != "" {
			return "onto", nil
		}
		return "[new root]", nil
	case b.base != "" && side.fork == b.base:
		return "onto", nil
	default:
		if _, inRange := b.byHash[side.fork]; inRange {
			if !b.emitted[side.fork] {
				return "", fmt.Errorf(
					"side branch forks from %s, which has not been replayed yet when its merge is reached — topology too complex to rebase keeping merges",
					side.fork[:7])
			}
			return "fork-" + shortHashOf(side.fork), nil
		}
		return side.fork, nil
	}
}
