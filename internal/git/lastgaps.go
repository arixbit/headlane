package git

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The last parity gaps, engine side: three-pane compare (HEAD /
// index / working tree for one file), folder comparison with a
// copy-one-file act, splitting files out of the HEAD commit,
// stash-versus-working-tree diff, and IntelliJ-style local history
// snapshots under .git/headlane/localhistory. Same rules as the
// rest of the engine: real git plumbing through the runner (the
// caller's context is the timeout), nothing discarded silently,
// git's own refusal verbatim where git is the judge.

// validRepoPath is validPath plus the shapes a single file path
// must never take here: the repository root itself and control
// characters (a NUL would truncate the git argument).
func validRepoPath(path string) bool {
	if !validPath(path) || filepath.Clean(path) == "." {
		return false
	}
	for _, r := range path {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// ThreePane is one file's three versions: HEAD, the index
// (staged), and the working tree. A missing side has Exists
// false and empty content; a binary side (NUL or invalid UTF-8
// in the first 8000 bytes, git's sniff window — isBinaryChunk,
// applied to all three sides alike) sets Binary and its content
// is emptied rather than rendered as garbage — the other sides
// keep their text.
type ThreePane struct {
	Path          string
	Head          string
	Staged        string
	Working       string
	HeadExists    bool
	StagedExists  bool
	WorkingExists bool
	Binary        bool
}

// ThreePaneCompare loads path at HEAD, in the index, and in the
// working tree. Any side over the 4 MiB diff guard refuses the
// whole compare with ErrFileTooLarge naming the side, and a
// submodule/directory side refuses likewise — there is no text
// to pane. A conflicted index (stages 1-3, no stage 0) is the
// index reader's error, naming the stage.
func (r *Repo) ThreePaneCompare(ctx context.Context, path string) (ThreePane, error) {
	result := ThreePane{Path: path}
	if !validRepoPath(path) {
		return result, fmt.Errorf("three-pane compare: bad path %q", path)
	}
	// A path that is a directory in HEAD or the index (a type
	// change to a working-tree file) has no text side: git show
	// would hand back a tree listing as if it were content.
	if _, err := r.runner.Run(ctx, r.Root,
		"rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		out, err := r.runner.Run(ctx, r.Root,
			"ls-tree", "-z", "HEAD", "--", literal(path))
		if err != nil {
			return result, err
		}
		if meta, _, _ := strings.Cut(string(out), "\t"); len(out) > 0 {
			if fields := strings.Fields(meta); len(fields) >= 2 && fields[1] == "tree" {
				return result, fmt.Errorf(
					"%s is a directory in HEAD — no three-pane text compare", path)
			}
		}
	}
	out, err := r.runner.Run(ctx, r.Root,
		"ls-files", "-s", "-z", "--", literal(path))
	if err != nil {
		return result, err
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		if _, entryPath, found := strings.Cut(entry, "\t"); found && entryPath != path {
			return result, fmt.Errorf(
				"%s is a directory in the index — no three-pane text compare", path)
		}
	}
	head, err := r.headSide(ctx, path)
	if err != nil {
		return result, err
	}
	staged, err := r.indexSide(ctx, path)
	if err != nil {
		return result, err
	}
	working, err := r.worktreeSide(path)
	if err != nil {
		return result, err
	}
	sides := []struct {
		name string
		side blobSide
	}{
		{"HEAD", head}, {"index", staged}, {"working tree", working},
	}
	for _, s := range sides {
		if s.side.gitlink {
			return result, fmt.Errorf(
				"%s is a submodule or directory in the %s — no three-pane text compare",
				path, s.name)
		}
	}
	var tooLarge []string
	for _, s := range sides {
		if s.side.tooLarge {
			tooLarge = append(tooLarge, s.name)
		}
	}
	if len(tooLarge) > 0 {
		return result, fmt.Errorf("%s: %w (%s side over 4 MiB)",
			path, ErrFileTooLarge, strings.Join(tooLarge, ", "))
	}
	// Binary is per side (isBinaryChunk): only the binary side's
	// content is emptied, so a text HEAD beside a binary working
	// copy still shows what HEAD holds.
	pane := func(side blobSide) (string, bool) {
		if isBinaryChunk(side.text) {
			result.Binary = true
			return "", side.exists
		}
		return side.text, side.exists
	}
	result.Head, result.HeadExists = pane(head)
	result.Staged, result.StagedExists = pane(staged)
	result.Working, result.WorkingExists = pane(working)
	return result, nil
}

// FolderEntry is one path in a folder comparison. Status is
// "only-left", "only-right", "different" or "same"; a missing
// side's size is 0 (Status, not size, says which sides exist).
type FolderEntry struct {
	Rel       string // slash-separated, relative to both roots
	Status    string
	LeftSize  int64
	RightSize int64
}

// maxFolderEntries caps a folder comparison: beyond it the
// caller is comparing trees no dialog can usefully show, and
// hashing them all would hang the UI.
const maxFolderEntries = 20000

type folderFile struct {
	size int64
	hash [sha256.Size]byte
}

// walkFolder hashes every file and symlink under root, keyed by
// slash-relative path. .git entries are skipped at any depth
// (a nested repository's internals are not folder content),
// symlinks are never followed — the link target is the content,
// so two links to the same target compare same and a link
// against a regular file compares different — and directories
// themselves get no entry (an empty directory is invisible to
// the comparison, and CopyFolderFile creates parents as needed).
// Content is hashed, never judged by size or mtime alone;
// permission bits are not compared.
func walkFolder(root string) (map[string]folderFile, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("not a folder: %s", root)
	}
	files := map[string]folderFile{}
	var walk func(dir, prefix string) error
	walk = func(dir, prefix string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == ".git" {
				continue
			}
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			full := filepath.Join(dir, name)
			info, err := os.Lstat(full)
			if err != nil {
				return err
			}
			if info.IsDir() {
				if err := walk(full, rel); err != nil {
					return err
				}
				continue
			}
			if len(files) >= maxFolderEntries {
				return fmt.Errorf(
					"folder comparison exceeds %d entries: %s", maxFolderEntries, root)
			}
			file, err := hashFolderFile(full, info)
			if err != nil {
				return err
			}
			files[rel] = file
		}
		return nil
	}
	if err := walk(root, ""); err != nil {
		return nil, err
	}
	return files, nil
}

func hashFolderFile(full string, info os.FileInfo) (folderFile, error) {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return folderFile{}, err
		}
		return folderFile{
			size: int64(len(target)),
			hash: sha256.Sum256([]byte("symlink\x00" + target)),
		}, nil
	case info.Mode().IsRegular():
		f, err := os.Open(full)
		if err != nil {
			return folderFile{}, err
		}
		defer f.Close()
		h := sha256.New()
		h.Write([]byte("file\x00"))
		size, err := io.Copy(h, f)
		if err != nil {
			return folderFile{}, err
		}
		var sum [sha256.Size]byte
		copy(sum[:], h.Sum(nil))
		return folderFile{size: size, hash: sum}, nil
	default:
		// A fifo, socket or device: opening it could block
		// forever, so its type is its identity — same type
		// compares same, anything else different, size 0.
		return folderFile{
			hash: sha256.Sum256([]byte("other\x00" + info.Mode().Type().String())),
		}, nil
	}
}

// CompareFolders compares two directory trees recursively,
// sorted by Rel. It only reads; CopyFolderFile is the act that
// resolves a difference.
func CompareFolders(left, right string) ([]FolderEntry, error) {
	leftFiles, err := walkFolder(left)
	if err != nil {
		return nil, err
	}
	rightFiles, err := walkFolder(right)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(leftFiles)+len(rightFiles))
	var rels []string
	for rel := range leftFiles {
		seen[rel] = true
		rels = append(rels, rel)
	}
	for rel := range rightFiles {
		if !seen[rel] {
			rels = append(rels, rel)
		}
	}
	if len(rels) > maxFolderEntries {
		return nil, fmt.Errorf(
			"folder comparison exceeds %d entries", maxFolderEntries)
	}
	slices.Sort(rels)
	entries := make([]FolderEntry, 0, len(rels))
	for _, rel := range rels {
		l, inLeft := leftFiles[rel]
		r, inRight := rightFiles[rel]
		entry := FolderEntry{Rel: rel, LeftSize: l.size, RightSize: r.size}
		switch {
		case !inRight:
			entry.Status = "only-left"
		case !inLeft:
			entry.Status = "only-right"
		case l.hash == r.hash:
			entry.Status = "same"
		default:
			entry.Status = "different"
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// cleanFolderRel validates a CopyFolderFile relative path: it
// must already be clean (no ".", "..", doubled or trailing
// separators to second-guess), relative, and free of ".."
// segments under either separator — the copy must not escape
// either root.
func cleanFolderRel(rel string) error {
	if rel == "" || rel == "." || path.Clean(rel) != rel ||
		strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") ||
		filepath.IsAbs(filepath.FromSlash(rel)) ||
		(len(rel) >= 2 && rel[1] == ':') {
		return fmt.Errorf("not a clean relative path: %q", rel)
	}
	for _, segment := range strings.FieldsFunc(rel, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if segment == ".." {
			return fmt.Errorf("not a clean relative path: %q", rel)
		}
	}
	return nil
}

// checkNoSymlinkParents refuses a copy whose parent chain under
// root passes through a symlink: CompareFolders never follows
// links, so a path it listed cannot legitimately live behind
// one, and following it could write outside the root.
func checkNoSymlinkParents(root, rel string) error {
	dir := path.Dir(rel)
	if dir == "." {
		return nil
	}
	current := root
	for _, segment := range strings.Split(dir, "/") {
		current = filepath.Join(current, segment)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil // deeper components cannot exist either
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf(
				"%s under %s is a symlink — refusing to copy through it",
				segment, root)
		}
		if !info.IsDir() {
			return fmt.Errorf("not a folder: %s", current)
		}
	}
	return nil
}

// CopyFolderFile copies rel from srcRoot to dstRoot, creating
// parent directories. The write is atomic (temp file in the
// destination directory, then rename; with overwrite off, a
// hard link claims the name so an existing file — including one
// that appears mid-copy — is never replaced). Permissions are
// preserved; a symlink source is recreated as a symlink with
// the same target, never followed.
func CopyFolderFile(srcRoot, dstRoot, rel string, overwrite bool) error {
	if err := cleanFolderRel(rel); err != nil {
		return err
	}
	if srcRoot == "" || dstRoot == "" {
		return errors.New("copy: both folders are required")
	}
	if err := checkNoSymlinkParents(srcRoot, rel); err != nil {
		return err
	}
	if err := checkNoSymlinkParents(dstRoot, rel); err != nil {
		return err
	}
	src := filepath.Join(srcRoot, filepath.FromSlash(rel))
	dst := filepath.Join(dstRoot, filepath.FromSlash(rel))
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if srcInfo.IsDir() {
		return fmt.Errorf("copy: %s is a directory", rel)
	}
	if srcInfo.Mode()&os.ModeSymlink == 0 && !srcInfo.Mode().IsRegular() {
		return fmt.Errorf("copy: %s is not a regular file or symlink", rel)
	}
	if dstInfo, err := os.Lstat(dst); err == nil {
		if !overwrite {
			return fmt.Errorf(
				"%s already exists in %s — overwrite is off", rel, dstRoot)
		}
		if dstInfo.IsDir() {
			return fmt.Errorf("copy: %s in %s is a directory", rel, dstRoot)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	if srcInfo.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if !overwrite {
			// Symlink creation itself is the atomic claim.
			if err := os.Symlink(target, dst); err != nil {
				if errors.Is(err, os.ErrExist) {
					return fmt.Errorf(
						"%s already exists in %s — overwrite is off", rel, dstRoot)
				}
				return err
			}
			return nil
		}
		tmp, err := tempSiblingName(filepath.Dir(dst))
		if err != nil {
			return err
		}
		if err := os.Symlink(target, tmp); err != nil {
			return err
		}
		defer os.Remove(tmp)
		return os.Rename(tmp, dst)
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".headlane-copy-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(srcInfo.Mode().Perm()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if overwrite {
		return os.Rename(tmpName, dst)
	}
	if err := os.Link(tmpName, dst); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf(
				"%s already exists in %s — overwrite is off", rel, dstRoot)
		}
		return err
	}
	return nil
}

// tempSiblingName is a not-yet-existing path beside the
// destination, for the temp-then-rename writes that cannot use
// CreateTemp (a symlink temp must not pre-exist as a file).
func tempSiblingName(dir string) (string, error) {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return filepath.Join(dir, ".headlane-tmp-"+hex.EncodeToString(raw[:])), nil
}

// atomicWriteFile writes data to dest via a temp file in the
// same directory plus rename, creating parents, so a crash
// mid-write leaves the old file or the new one, never a torn
// half. Callers that must not follow a symlink check the target
// first: rename replaces the link itself.
func atomicWriteFile(dest string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".headlane-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}

// ExtractFromHead splits the HEAD commit: the named paths leave
// the commit and stay behind as unstaged working-tree changes,
// and whatever remains is recommitted with the original message
// and author (name, email and author date; the committer is the
// configured user, as in any rewrite). It returns the remaining
// commit's hash, or "" when nothing remained — HEAD is then the
// parent and the extracted changes are simply uncommitted.
//
// The tree and index must be clean (untracked files count: an
// extracted addition could land on one), HEAD must be a
// non-merge commit with a parent, and every path must be part
// of the HEAD commit — all validated before anything moves.
// The mechanics are a soft reset to the parent (the commit's
// changes return staged, the tree untouched) and unstaging the
// extracted paths; a rename's original path unstages with it,
// so the remaining commit does not keep the deletion half. If
// the recommit fails (a hook, signing), the state is left
// exactly there — reset done, remainder staged, extracted work
// unstaged — and git's error returns verbatim: nothing is lost,
// and the user can fix the cause and commit by hand.
func (r *Repo) ExtractFromHead(ctx context.Context, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", errors.New("extract: no paths given")
	}
	seen := map[string]bool{}
	var extracted []string
	for _, p := range paths {
		if !validRepoPath(p) {
			return "", fmt.Errorf("extract: bad path %q", p)
		}
		if !seen[p] {
			seen[p] = true
			extracted = append(extracted, p)
		}
	}
	if err := r.guardNoOperation(ctx, "extract from HEAD"); err != nil {
		return "", err
	}
	r.refreshHead(ctx)
	if r.Head == "" {
		return "", errors.New(
			"nothing to extract from: this repository has no commits yet")
	}
	out, err := r.runner.Run(ctx, r.Root, "log", "-1", "--format=%P", "HEAD")
	if err != nil {
		return "", err
	}
	parents := strings.Fields(string(out))
	switch {
	case len(parents) == 0:
		return "", fmt.Errorf(
			"cannot extract from root commit %s — it has no parent to split against",
			short(r.Head))
	case len(parents) > 1:
		return "", fmt.Errorf(
			"cannot extract from merge commit %s — use Reset instead", short(r.Head))
	}
	parent := parents[0]

	changes, err := r.Status(ctx)
	if err != nil {
		return "", err
	}
	if len(changes) > 0 {
		names := make([]string, 0, len(changes))
		for _, c := range changes {
			names = append(names, c.Path)
		}
		shown := names
		suffix := ""
		if len(names) > 5 {
			shown = names[:5]
			suffix = fmt.Sprintf(" and %d more", len(names)-5)
		}
		return "", fmt.Errorf(
			"cannot extract from HEAD: the working tree is not clean (%s%s) — commit or stash first",
			strings.Join(shown, ", "), suffix)
	}

	// What the HEAD commit touched, renames named by their new
	// path with the original kept beside it. Pathspecs are
	// never built from these names without literal(), and the
	// extracted paths are validated against this set, so a
	// flag-shaped path is refused here, before git sees it.
	out, err = r.runner.Run(ctx, r.Root,
		"diff", "--name-status", "-z", "-M", parent, r.Head)
	if err != nil {
		return "", err
	}
	inCommit := map[string]bool{}
	renameOrig := map[string]string{}
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); {
		status := fields[i]
		if status == "" {
			i++
			continue
		}
		if status[0] == 'R' || status[0] == 'C' {
			if i+2 >= len(fields) {
				return "", fmt.Errorf("git diff --name-status: malformed record %q", status)
			}
			orig, renamed := fields[i+1], fields[i+2]
			inCommit[renamed] = true
			if status[0] == 'R' {
				renameOrig[renamed] = orig
			}
			i += 3
			continue
		}
		if i+1 >= len(fields) {
			return "", fmt.Errorf("git diff --name-status: malformed record %q", status)
		}
		inCommit[fields[i+1]] = true
		i += 2
	}
	for _, p := range extracted {
		if !inCommit[p] {
			return "", fmt.Errorf(
				"cannot extract %s: it is not part of HEAD commit %s", p, short(r.Head))
		}
	}

	// The original author and message, captured before HEAD
	// moves. The message goes back through a file with
	// --cleanup=verbatim so it survives byte-exact.
	out, err = r.runner.Run(ctx, r.Root,
		"log", "-1", "--format=%an%x00%ae%x00%aI%x00%B", "HEAD")
	if err != nil {
		return "", err
	}
	parts := strings.SplitN(string(out), "\x00", 4)
	if len(parts) != 4 {
		return "", fmt.Errorf("git log: malformed author record %q", out)
	}
	authorName, authorEmail, authorDate := parts[0], parts[1], parts[2]
	message := strings.TrimRight(parts[3], "\n")

	if _, err := r.runner.Run(ctx, r.Root, "reset", "--soft", parent); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	unstage := []string{"restore", "--staged", "--"}
	for _, p := range extracted {
		unstage = append(unstage, literal(p))
		if orig, ok := renameOrig[p]; ok {
			unstage = append(unstage, literal(orig))
		}
	}
	if _, err := r.runner.Run(ctx, r.Root, unstage...); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	staged, err := r.StagedFiles(ctx)
	if err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	if len(staged) == 0 {
		// Everything was extracted: no remaining commit, HEAD
		// stays at the parent, the work is uncommitted.
		r.refreshHead(ctx)
		return "", nil
	}

	gitDir, err := r.gitDir(ctx)
	if err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	msgFile, err := os.CreateTemp(gitDir, "headlane-extract-*.msg")
	if err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	msgName := msgFile.Name()
	defer os.Remove(msgName)
	body := message
	if body != "" {
		body += "\n"
	}
	if _, err := msgFile.WriteString(body); err != nil {
		msgFile.Close()
		r.refreshHead(ctx)
		return "", err
	}
	if err := msgFile.Close(); err != nil {
		r.refreshHead(ctx)
		return "", err
	}
	args := []string{"commit",
		"--author", authorName + " <" + authorEmail + ">",
		"-F", msgName, "--cleanup=verbatim"}
	if message == "" {
		args = append(args, "--allow-empty-message")
	}
	env := []string{"GIT_AUTHOR_DATE=" + authorDate}
	if _, err := r.runEnv(ctx, env, args...); err != nil {
		// Left as reset + staged on purpose (see the doc
		// comment): the error is git's, verbatim.
		r.refreshHead(ctx)
		return "", err
	}
	out, err = r.runner.Run(ctx, r.Root, "rev-parse", "HEAD")
	if err != nil {
		r.refreshHead(ctx)
		return "", fmt.Errorf("committed, but reading HEAD failed: %w", err)
	}
	r.Head = strings.TrimSpace(string(out))
	return r.Head, nil
}

// StashDiffVsWorking is the patch from a stash's tree to the
// working tree as it stands now (`git diff <stash> --`): what
// applying the stash would have to reconcile, and how far the
// tree has moved since. Untracked files are not in it — git
// diff against a commit never lists them. A patch over the
// 4 MiB diff guard refuses with ErrFileTooLarge instead of
// handing the UI a string it cannot render.
func (r *Repo) StashDiffVsWorking(ctx context.Context, ref string) (string, error) {
	if err := validStashRef(ref); err != nil {
		return "", err
	}
	out, err := r.runner.Run(ctx, r.Root, "diff", "--no-color", ref, "--")
	if err != nil {
		return "", err
	}
	if len(out) > maxDiffBytes {
		return "", fmt.Errorf("stash diff %s against the working tree: %w (%d bytes, over 4 MiB)",
			ref, ErrFileTooLarge, len(out))
	}
	return string(out), nil
}

// StashFilesVsWorking is StashDiffVsWorking's file list, with
// the line counts FileChange carries everywhere else (numstat,
// renames detected) rather than bare name-status letters.
func (r *Repo) StashFilesVsWorking(ctx context.Context, ref string) ([]FileChange, error) {
	if err := validStashRef(ref); err != nil {
		return nil, err
	}
	out, err := r.runner.Run(ctx, r.Root,
		"diff", "-M", "--numstat", "-z", ref, "--")
	if err != nil {
		return nil, err
	}
	return ParseNumstat(out)
}

// Local history: IntelliJ's per-file snapshots of the working
// tree, kept outside repository history under
// .git/headlane/localhistory/ — one content file per entry plus
// an index.json naming them. Text only and small (1 MiB), the
// 50 newest per path; it is a safety net for uncommitted work,
// not a second version control.

const (
	maxLocalHistoryBytes   = 1 << 20
	maxLocalHistoryPerPath = 50
)

// LocalHistoryEntry is one snapshot of a working-tree file.
type LocalHistoryEntry struct {
	ID    string
	Path  string // repository-relative, slash-separated
	Label string // why it was taken ("before-restore"), "" for a plain snapshot
	Time  time.Time
	Size  int64
}

// localHistoryStored is the index.json shape of an entry; the
// content file is named by ID beside the index.
type localHistoryStored struct {
	ID    string    `json:"id"`
	Path  string    `json:"path"`
	Label string    `json:"label,omitempty"`
	Time  time.Time `json:"time"`
	Size  int64     `json:"size"`
}

func (s localHistoryStored) entry() LocalHistoryEntry {
	return LocalHistoryEntry{
		ID: s.ID, Path: s.Path, Label: s.Label, Time: s.Time, Size: s.Size,
	}
}

type localHistoryIndex struct {
	Version int                  `json:"version"`
	Entries []localHistoryStored `json:"entries"`
}

func (r *Repo) localHistoryDir(ctx context.Context) (string, error) {
	dir, err := r.headlaneDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "localhistory"), nil
}

// validLocalHistoryID keeps an ID a plain file name: IDs are
// minted here, never free text, and a hand-edited index must
// not point content reads outside the store.
func validLocalHistoryID(id string) bool {
	if !strings.HasPrefix(id, "lh-") || len(id) < 8 {
		return false
	}
	for _, c := range id[3:] {
		if c != '-' && (c < '0' || c > '9') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return true
}

// loadLocalHistory reads the index in append (oldest-first)
// order. A missing index is an empty history; a corrupt one is
// tolerated as empty too — the content files stay on disk,
// orphaned, and the next snapshot starts a fresh index rather
// than failing every local-history call forever. Entries with
// an unusable ID or path (hand-edited) are skipped.
func (r *Repo) loadLocalHistory(ctx context.Context) (string, []localHistoryStored, error) {
	dir, err := r.localHistoryDir(ctx)
	if err != nil {
		return "", nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if errors.Is(err, os.ErrNotExist) {
		return dir, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	var index localHistoryIndex
	if err := json.Unmarshal(data, &index); err != nil {
		return dir, nil, nil
	}
	seen := map[string]bool{}
	var entries []localHistoryStored
	for _, e := range index.Entries {
		if !validLocalHistoryID(e.ID) || !validRepoPath(e.Path) || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		entries = append(entries, e)
	}
	return dir, entries, nil
}

// saveLocalHistory persists the index atomically (temp + rename
// in the same directory), like SaveChangelists.
func saveLocalHistory(dir string, entries []localHistoryStored) error {
	data, err := json.MarshalIndent(
		localHistoryIndex{Version: 1, Entries: entries}, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, "index.json"),
		append(data, '\n'), 0o600)
}

// SnapshotLocalHistory records the current working-tree content
// of path under label. A binary or over-1 MiB file refuses with
// the reason (ErrBinaryFile / ErrFileTooLarge), as do a missing
// file, a directory and a symlink — local history holds text
// the user was editing, not link targets. Content identical to
// the path's latest snapshot dedupes: the latest entry returns
// and nothing new is written. Beyond 50 entries for the path
// the oldest are pruned, content files included.
func (r *Repo) SnapshotLocalHistory(ctx context.Context, path, label string) (LocalHistoryEntry, error) {
	if err := ctx.Err(); err != nil {
		return LocalHistoryEntry{}, err
	}
	if !validRepoPath(path) {
		return LocalHistoryEntry{}, fmt.Errorf("local history: bad path %q", path)
	}
	full := filepath.Join(r.Root, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return LocalHistoryEntry{}, fmt.Errorf(
			"local history: %s does not exist in the working tree: %w", path, os.ErrNotExist)
	}
	if err != nil {
		return LocalHistoryEntry{}, err
	}
	switch {
	case info.IsDir():
		return LocalHistoryEntry{}, fmt.Errorf("local history: %s is a directory", path)
	case info.Mode()&os.ModeSymlink != 0:
		return LocalHistoryEntry{}, fmt.Errorf(
			"local history: %s is a symlink — snapshot the file it points at instead", path)
	case !info.Mode().IsRegular():
		return LocalHistoryEntry{}, fmt.Errorf("local history: %s is not a regular file", path)
	case info.Size() > maxLocalHistoryBytes:
		return LocalHistoryEntry{}, fmt.Errorf(
			"%s: %w (%d bytes, over the 1 MiB local-history limit)",
			path, ErrFileTooLarge, info.Size())
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return LocalHistoryEntry{}, err
	}
	if int64(len(data)) > maxLocalHistoryBytes {
		return LocalHistoryEntry{}, fmt.Errorf(
			"%s: %w (%d bytes, over the 1 MiB local-history limit)",
			path, ErrFileTooLarge, len(data))
	}
	if isBinaryText(string(data)) {
		return LocalHistoryEntry{}, fmt.Errorf("%s: %w", path, ErrBinaryFile)
	}

	dir, entries, err := r.loadLocalHistory(ctx)
	if err != nil {
		return LocalHistoryEntry{}, err
	}
	// Dedupe against the path's latest entry: identical bytes
	// mean nothing changed since that snapshot, whatever label
	// this call carried.
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Path != path {
			continue
		}
		latest, err := os.ReadFile(filepath.Join(dir, entries[i].ID))
		if err == nil && bytes.Equal(latest, data) {
			return entries[i].entry(), nil
		}
		break
	}

	var raw [6]byte
	var id string
	for {
		if _, err := rand.Read(raw[:]); err != nil {
			return LocalHistoryEntry{}, err
		}
		id = fmt.Sprintf("lh-%d-%s", time.Now().UnixNano(), hex.EncodeToString(raw[:]))
		taken := false
		for _, e := range entries {
			if e.ID == id {
				taken = true
				break
			}
		}
		if !taken {
			break
		}
	}
	entry := localHistoryStored{
		ID: id, Path: path, Label: strings.TrimSpace(label),
		Time: time.Now(), Size: int64(len(data)),
	}
	if err := atomicWriteFile(filepath.Join(dir, id), data, 0o600); err != nil {
		return LocalHistoryEntry{}, err
	}
	entries = append(entries, entry)
	// Prune the path's oldest beyond the cap. The index is
	// saved before the pruned content files go, so a failed
	// save leaves the old index pointing at files that exist.
	var pruned []string
	for {
		count := 0
		oldest := -1
		for i, e := range entries {
			if e.Path == path {
				count++
				if oldest < 0 {
					oldest = i
				}
			}
		}
		if count <= maxLocalHistoryPerPath {
			break
		}
		pruned = append(pruned, entries[oldest].ID)
		entries = slices.Delete(entries, oldest, oldest+1)
	}
	if err := saveLocalHistory(dir, entries); err != nil {
		os.Remove(filepath.Join(dir, id))
		return LocalHistoryEntry{}, err
	}
	for _, prunedID := range pruned {
		os.Remove(filepath.Join(dir, prunedID))
	}
	return entry.entry(), nil
}

// ListLocalHistory returns snapshots newest first; path ""
// lists every path's, otherwise only that path's.
func (r *Repo) ListLocalHistory(ctx context.Context, path string) ([]LocalHistoryEntry, error) {
	if path != "" && !validRepoPath(path) {
		return nil, fmt.Errorf("local history: bad path %q", path)
	}
	_, entries, err := r.loadLocalHistory(ctx)
	if err != nil {
		return nil, err
	}
	type indexed struct {
		entry localHistoryStored
		order int
	}
	var matched []indexed
	for i, e := range entries {
		if path == "" || e.Path == path {
			matched = append(matched, indexed{e, i})
		}
	}
	// Newest first; append order breaks timestamp ties, since
	// it is the order the snapshots were actually taken.
	slices.SortFunc(matched, func(a, b indexed) int {
		if c := b.entry.Time.Compare(a.entry.Time); c != 0 {
			return c
		}
		return b.order - a.order
	})
	var result []LocalHistoryEntry
	for _, m := range matched {
		result = append(result, m.entry.entry())
	}
	return result, nil
}

// findLocalHistory resolves an ID to its entry and content.
func (r *Repo) findLocalHistory(ctx context.Context, id string) (localHistoryStored, string, error) {
	if !validLocalHistoryID(id) {
		return localHistoryStored{}, "", fmt.Errorf("no such local history entry: %s", id)
	}
	dir, entries, err := r.loadLocalHistory(ctx)
	if err != nil {
		return localHistoryStored{}, "", err
	}
	for _, e := range entries {
		if e.ID == id {
			data, err := os.ReadFile(filepath.Join(dir, e.ID))
			if err != nil {
				return localHistoryStored{}, "",
					fmt.Errorf("local history entry %s: %w", id, err)
			}
			return e, string(data), nil
		}
	}
	return localHistoryStored{}, "", fmt.Errorf("no such local history entry: %s", id)
}

// LocalHistoryContent returns a snapshot's text.
func (r *Repo) LocalHistoryContent(ctx context.Context, id string) (string, error) {
	_, content, err := r.findLocalHistory(ctx, id)
	return content, err
}

// RestoreLocalHistory writes a snapshot back over its path,
// atomically and preserving the current file's permissions
// (0644 when recreating), creating parent directories. The
// current content is snapshotted first under "before-restore"
// so the restore itself is undoable; a missing current file
// needs no such snapshot, and any other snapshot failure —
// binary or oversized current content — refuses the restore
// with the file untouched rather than destroying work local
// history could not keep. A symlink at the target refuses:
// writing through it would land outside the path the entry
// names. The entry's bytes are read before the before-restore
// snapshot, whose pruning could otherwise delete the very
// entry being restored when it is the path's oldest.
func (r *Repo) RestoreLocalHistory(ctx context.Context, id string) error {
	entry, content, err := r.findLocalHistory(ctx, id)
	if err != nil {
		return err
	}
	dest := filepath.Join(r.Root, filepath.FromSlash(entry.Path))
	perm := os.FileMode(0o644)
	if info, err := os.Lstat(dest); err == nil {
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf(
				"local history: %s is a symlink — refusing to restore through it",
				entry.Path)
		case info.IsDir():
			return fmt.Errorf("local history: %s is a directory", entry.Path)
		case !info.Mode().IsRegular():
			return fmt.Errorf("local history: %s is not a regular file", entry.Path)
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := r.SnapshotLocalHistory(ctx, entry.Path, "before-restore"); err != nil &&
		!errors.Is(err, os.ErrNotExist) {
		return err
	}
	return atomicWriteFile(dest, []byte(content), perm)
}
