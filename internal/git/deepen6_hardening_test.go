package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Batch 6 hardening: fuzz targets for the parsers that consume
// git's output (status, log, numstat, patch, blame, conflict
// chunks), corrupt-state recovery for the .git/headlane files
// (changelists, shelf meta, search index), and boundary tests
// for the huge/binary guards. The fuzz invariants are the
// parsers' contracts: never panic, and where the format
// round-trips, parse -> re-serialise -> parse is the identity,
// so a parser cannot silently drop or invent fields.

func FuzzParseStatus(f *testing.F) {
	seeds := []string{
		"",
		" M internal/git/git.go\x00",
		"A  new file.txt\x00?? untracked.md\x00",
		"R  renamed.txt\x00old name.txt\x00",
		"C  copy.txt\x00orig.txt\x00 M other.go\x00",
		"UU conflicted.txt\x00DD both-deleted.txt\x00",
		" M path with spaces and \ttab.txt\x00",
		" M ünïcode/文件.go\x00",
		"R  only-new.txt\x00",     // rename missing original
		"R  only-new.txt",         // rename, no NUL at all
		"x",                       // too short
		"ab",                      // too short
		"abc",                     // too short (no path)
		"abcd",                    // entry[2] != ' '
		" M ",                     // path is a single space
		"\x00\x00\x00",            // only separators
		" M a.txt\x00garbage\x00", // malformed second entry
		"RM renamed+modified\x00old\x00",
		"?? .gitignore\x00!! ignored.log\x00",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, out []byte) {
		changes, err := ParseStatus(out)
		if err != nil {
			return
		}
		// Round-trip: re-serialise in porcelain -z form and
		// reparse to the identical list.
		var b strings.Builder
		for _, c := range changes {
			b.WriteByte(c.Index)
			b.WriteByte(c.Worktree)
			b.WriteByte(' ')
			b.WriteString(c.Path)
			b.WriteByte(0)
			if c.Index == 'R' || c.Index == 'C' || c.Worktree == 'R' || c.Worktree == 'C' {
				b.WriteString(c.OrigPath)
				b.WriteByte(0)
			}
		}
		again, err := ParseStatus([]byte(b.String()))
		if err != nil {
			t.Fatalf("reparse of %q failed: %v (from %q)", b.String(), err, out)
		}
		if len(again) != len(changes) {
			t.Fatalf("round-trip count %d != %d (from %q)", len(again), len(changes), out)
		}
		for i := range changes {
			if again[i] != changes[i] {
				t.Fatalf("round-trip entry %d = %+v, want %+v (from %q)", i, again[i], changes[i], out)
			}
			if changes[i].Path == "" {
				t.Fatalf("entry %d has empty path (from %q)", i, out)
			}
		}
	})
}

func FuzzParseLog(f *testing.F) {
	rec := func(fields ...string) string { return strings.Join(fields, "\x00") + "\x1e\n" }
	seeds := []string{
		"",
		"\x1e\n\x1e\n",
		rec("abc123", "abc", "feat: subject | with separators", "alice", "alice@example.com",
			"2026-12-12T10:00:00+08:00", "def456 789aaa", "HEAD -> main, tag: v1", "G",
			"Alice <alice@example.com>", "body line\nsecond line\n"),
		rec("def456", "def", "root commit", "bob", "bob@example.com",
			"2026-12-11T09:00:00+08:00", "", "", "N", "", ""),
		rec("abc", "abc", "subject with \x1f and ünïcode 文件", "作者", "a@b.c",
			"2026-01-01T00:00:00Z", "p1", "", "E", "", "body\n\n- bullet\n"),
		"only\x00three\x00fields\x1e\n",
		rec("a", "a", "s", "n", "e", "not-a-date", "", "", "N", "", ""),
		rec("a", "a", "s", "n", "e", "2026-13-45T99:99:99+08:00", "", "", "N", "", ""),
		rec("a", "a", "s", "n", "e", "2026-01-01T00:00:00.123456789+08:00", "p1  p2", "", "N", "", "trailing\n\n\n"),
		"\n\n" + rec("a", "a", "s", "n", "e", "2026-01-01T00:00:00Z", "", "", "N", "", ""),
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, out []byte) {
		commits, err := ParseLog(out)
		if err != nil {
			return
		}
		var b strings.Builder
		for _, c := range commits {
			fields := []string{
				c.Hash, c.Short, c.Subject, c.Author, c.AuthorEmail,
				c.Date.Format(time.RFC3339Nano),
				strings.Join(c.Parents, " "), c.Refs, c.Signature, c.Signer, c.Body,
			}
			b.WriteString(strings.Join(fields, "\x00"))
			b.WriteString("\x1e\n")
		}
		again, err := ParseLog([]byte(b.String()))
		if err != nil {
			t.Fatalf("reparse failed: %v (from %q)", err, out)
		}
		if len(again) != len(commits) {
			t.Fatalf("round-trip count %d != %d (from %q)", len(again), len(commits), out)
		}
		for i := range commits {
			a, c := again[i], commits[i]
			if a.Hash != c.Hash || a.Short != c.Short || a.Subject != c.Subject ||
				a.Author != c.Author || a.AuthorEmail != c.AuthorEmail ||
				a.Refs != c.Refs || a.Signature != c.Signature || a.Signer != c.Signer ||
				a.Body != c.Body || !reflect.DeepEqual(a.Parents, c.Parents) ||
				!a.Date.Equal(c.Date) {
				t.Fatalf("round-trip commit %d = %+v, want %+v (from %q)", i, a, c, out)
			}
		}
	})
}

// FuzzParseNumstat is the diff parser: `git diff --numstat -z`.
func FuzzParseNumstat(f *testing.F) {
	seeds := []string{
		"",
		"3\t1\tinternal/git/git.go\x00",
		"-\t-\timage.png\x00",
		"0\t0\tempty.txt\x00",
		"5\t2\t\x00old name.txt\x00new name.txt\x00",
		"-\t-\t\x00old.bin\x00new.bin\x00",
		"10\t0\tpath\twith\ttabs.txt\x00",
		"1\t1\tünïcode/文件.go\x00",
		"garbage\x00",
		"1\t2\x00",
		"x\ty\tfile.txt\x00",
		"-5\t3\tnegative.txt\x00",
		"99999999999999999999\t1\thuge.txt\x00",
		"1\t1\t\x00only-orig.txt\x00",
		"\x00\x00",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, out []byte) {
		files, err := ParseNumstat(out)
		if err != nil {
			return
		}
		var b strings.Builder
		for _, fc := range files {
			if fc.Binary {
				b.WriteString("-\t-\t")
			} else {
				b.WriteString(itoa(fc.Added))
				b.WriteByte('\t')
				b.WriteString(itoa(fc.Deleted))
				b.WriteByte('\t')
			}
			if fc.OrigPath != "" || fc.Path == "" {
				// Rename form: empty path, then orig, then new.
				b.WriteByte(0)
				b.WriteString(fc.OrigPath)
				b.WriteByte(0)
				b.WriteString(fc.Path)
				b.WriteByte(0)
			} else {
				b.WriteString(fc.Path)
				b.WriteByte(0)
			}
		}
		again, err := ParseNumstat([]byte(b.String()))
		if err != nil {
			t.Fatalf("reparse of %q failed: %v (from %q)", b.String(), err, out)
		}
		if len(again) != len(files) {
			t.Fatalf("round-trip count %d != %d (from %q)", len(again), len(files), out)
		}
		for i := range files {
			if again[i] != files[i] {
				t.Fatalf("round-trip file %d = %+v, want %+v (from %q)", i, again[i], files[i], out)
			}
		}
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

// FuzzParsePatch is the unified-diff parser behind partial
// staging: a miscount here stages lines the user never saw.
func FuzzParsePatch(f *testing.F) {
	seeds := []string{
		"",
		"   \n\n",
		"diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,3 +1,3 @@\n one\n-two\n+TWO\n three\n",
		"diff --git a/a.txt b/a.txt\nnew file mode 100644\n--- /dev/null\n+++ b/a.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n",
		"diff --git a/a.txt b/a.txt\ndeleted file mode 100644\n--- a/a.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-one\n",
		"diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n",
		"diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@ func ctx\n a\n-b\n+c\n@@ -10,1 +10,1 @@\n-x\n+y\n",
		"diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,1 +1,1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file\n",
		"diff --git a/a.txt b/a.txt\nBinary files a/a.txt and b/a.txt differ\n",
		"@@ -1,999999999 +1,999999999 @@\n x\n", // absurd counts: error, no alloc
		"@@ -1,-1 +1,-1 @@\n",                   // negative counts
		"@@ --1,1 +-1,1 @@\n-x\n+y\n",           // negative starts
		"@@ -0,0 +0,0 @@\n",                     // empty hunk
		"@@ -1,2 +1,1 @@\n a\n",                 // counts do not add up
		"@@ -1,1 +1,1 @@\n?bogus line\n",        // unexpected body line
		"@@ nonsense @@\n x\n",
		"diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,3 +1,3 @@\r\n one\r\n-two\r\n+TWO\r\n three\r\n",
		"header only, no hunks\nsecond header line\n",
		"@@ -1,1 +1,2 @@\n ctx\n+added\ntrailing garbage\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		p, err := parsePatch(raw)
		if err != nil {
			return
		}
		if p.raw != raw {
			t.Fatalf("raw not preserved: %q != %q", p.raw, raw)
		}
		for i, h := range p.hunks {
			if h.Index != i {
				t.Fatalf("hunk %d Index = %d", i, h.Index)
			}
			added, deleted, context := 0, 0, 0
			for _, line := range h.Lines {
				if line == "" {
					t.Fatalf("hunk %d has empty body line (parser normalises to \" \")", i)
				}
				switch line[0] {
				case '+':
					added++
				case '-':
					deleted++
				case ' ':
					context++
				case '\\':
				default:
					t.Fatalf("hunk %d body line %q has bad prefix", i, line)
				}
			}
			if added != h.Added || deleted != h.Deleted {
				t.Fatalf("hunk %d Added/Deleted = %d/%d, recount %d/%d", i, h.Added, h.Deleted, added, deleted)
			}
			if context+deleted != h.OldCount || context+added != h.NewCount {
				t.Fatalf("hunk %d counts old/new = %d/%d, body gives %d/%d",
					i, h.OldCount, h.NewCount, context+deleted, context+added)
			}
			if want := fingerprint(h.Header + "\n" + strings.Join(h.Lines, "\n")); h.Fingerprint != want {
				t.Fatalf("hunk %d fingerprint = %q, want %q", i, h.Fingerprint, want)
			}
		}
		// Round-trip: header + hunks re-serialised reparse to
		// the same header and hunks.
		var lines []string
		lines = append(lines, p.header...)
		for _, h := range p.hunks {
			lines = append(lines, h.Header)
			lines = append(lines, h.Lines...)
		}
		rebuilt := ""
		if len(lines) > 0 {
			rebuilt = strings.Join(lines, "\n") + "\n"
		}
		again, err := parsePatch(rebuilt)
		if err != nil {
			t.Fatalf("reparse of rebuilt %q failed: %v (from %q)", rebuilt, err, raw)
		}
		if len(again.header) != len(p.header) || len(again.hunks) != len(p.hunks) {
			t.Fatalf("round-trip header/hunks = %d/%d, want %d/%d (from %q)",
				len(again.header), len(again.hunks), len(p.header), len(p.hunks), raw)
		}
		for i := range p.header {
			if again.header[i] != p.header[i] {
				t.Fatalf("round-trip header %d = %q, want %q", i, again.header[i], p.header[i])
			}
		}
		for i := range p.hunks {
			if !reflect.DeepEqual(again.hunks[i], p.hunks[i]) {
				t.Fatalf("round-trip hunk %d = %+v, want %+v (from %q)", i, again.hunks[i], p.hunks[i], raw)
			}
		}
	})
}

func FuzzParseBlame(f *testing.F) {
	hash := strings.Repeat("a", 40)
	zero := strings.Repeat("0", 40)
	seeds := []string{
		"",
		hash + " 1 1 1\nauthor alice\nauthor-time 1765000000\nsummary first\nfilename a.txt\n\tline one\n",
		zero + " 1 2\nauthor Not Committed Yet\nsummary Version of a.txt from a.txt\nfilename a.txt\n\tuncommitted\n",
		hash + " 5 5 2\nauthor bob\nboundary\nfilename old.txt\n\tboundary line\n" +
			hash + " 6 6\nauthor bob\nfilename old.txt\n\tsecond\n",
		"\tcontent without header\n",
		hash + " 1 1 1\nauthor alice\n", // truncated block
		"author alice\n\torphan\n",
		hash + " x y 1\n\tbad numbers\n",
		hash + " -1 -2 1\nauthor a\n\tnegative lines\n",
		strings.Repeat("A", 40) + " 1 1 1\n\tuppercase hash is not a header\n",
		hash + " 1 1 1\nauthor-time notanumber\nunknown-key whatever\n\tcontent with \ttabs\n",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, out []byte) {
		lines, err := ParseBlame(out)
		if err != nil {
			return
		}
		for i, l := range lines {
			if len(l.Hash) != 40 || !isHex(l.Hash) {
				t.Fatalf("line %d hash %q not 40 lower-hex", i, l.Hash)
			}
			if strings.Contains(l.Content, "\n") {
				t.Fatalf("line %d content contains newline: %q", i, l.Content)
			}
			if want := strings.Trim(l.Hash, "0") == ""; l.Uncommitted != want {
				t.Fatalf("line %d Uncommitted = %v, want %v", i, l.Uncommitted, want)
			}
		}
		// Round-trip through a minimal porcelain rendering.
		var b strings.Builder
		for _, l := range lines {
			b.WriteString(l.Hash + " " + itoa(l.OrigLine) + " " + itoa(l.Line) + " 1\n")
			b.WriteString("author " + l.Author + "\n")
			if y := l.Date.Year(); y >= 1970 && y <= 2100 {
				b.WriteString("author-time " + itoa(int(l.Date.Unix())) + "\n")
			}
			b.WriteString("summary " + l.Summary + "\n")
			b.WriteString("filename " + l.OrigPath + "\n")
			if l.Boundary {
				b.WriteString("boundary\n")
			}
			b.WriteString("\t" + l.Content + "\n")
		}
		again, err := ParseBlame([]byte(b.String()))
		if err != nil {
			t.Fatalf("reparse failed: %v (from %q)", err, out)
		}
		if len(again) != len(lines) {
			t.Fatalf("round-trip count %d != %d (from %q)", len(again), len(lines), out)
		}
		for i := range lines {
			a, l := again[i], lines[i]
			if a.Hash != l.Hash || a.Author != l.Author || a.Summary != l.Summary ||
				a.OrigPath != l.OrigPath || a.OrigLine != l.OrigLine || a.Line != l.Line ||
				a.Content != l.Content || a.Uncommitted != l.Uncommitted || a.Boundary != l.Boundary {
				t.Fatalf("round-trip line %d = %+v, want %+v (from %q)", i, a, l, out)
			}
		}
	})
}

func FuzzParseChunks(f *testing.F) {
	seeds := []string{
		"",
		"plain text\nno conflicts\n",
		"before\n<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>> feature\nafter\n",
		"<<<<<<< HEAD\nours\n||||||| base\nbase\n=======\ntheirs\n>>>>>>> feature\n",
		"<<<<<<<\nours\n=======\ntheirs\n>>>>>>>\n",
		"<<<<<<<<< HEAD\nours\n=========\ntheirs\n>>>>>>>>> feature\n",
		"<<<<<<< HEAD\nunterminated\n",
		"=======\nseparator outside\n",
		">>>>>>> feature\nend outside\n",
		"<<<<<<< HEAD\n<<<<<<< nested\n=======\nx\n>>>>>>> y\n",
		"<<<< not a marker\n=======x not either\n",
		"a\r\n<<<<<<< HEAD\r\nours\r\n=======\r\ntheirs\r\n>>>>>>> f\r\nb\r\n",
		"no trailing newline conflict\n<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>> f",
		"<<<<<<< HEAD\n=======\n>>>>>>> f\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, content string) {
		chunks, err := ParseChunks(content)
		if err != nil {
			return
		}
		if content == "" {
			if len(chunks) != 0 {
				t.Fatalf("empty content gave %d chunks", len(chunks))
			}
			return
		}
		// Chunks partition the content exactly: contiguous,
		// ordered, covering [0, len) with no gap or overlap —
		// the property ResolveChunk's byte splicing relies on.
		pos := 0
		for i, c := range chunks {
			if c.Start != pos {
				t.Fatalf("chunk %d Start = %d, want %d (gap/overlap)", i, c.Start, pos)
			}
			if c.End < c.Start || c.End > len(content) {
				t.Fatalf("chunk %d span [%d,%d) outside content len %d", i, c.Start, c.End, len(content))
			}
			if !c.Conflict && c.Text != content[c.Start:c.End] {
				t.Fatalf("common chunk %d Text != content span", i)
			}
			if c.Conflict {
				span := content[c.Start:c.End]
				if !strings.Contains(span, c.Ours) || !strings.Contains(span, c.Theirs) {
					t.Fatalf("conflict chunk %d sides not inside its span", i)
				}
			}
			pos = c.End
		}
		if pos != len(content) {
			t.Fatalf("chunks cover [0,%d), content is %d bytes", pos, len(content))
		}
		// Resolving one conflict leaves exactly the others.
		if n := len(ConflictsIn(chunks)); n > 0 {
			resolved, err := ResolveChunk(content, 0, AcceptOurs)
			if err != nil {
				t.Fatalf("ResolveChunk on parsed content: %v", err)
			}
			left, err := UnresolvedCount(resolved)
			if err != nil {
				t.Fatalf("resolved content does not reparse: %v", err)
			}
			if left != n-1 {
				t.Fatalf("after resolving 1 of %d conflicts, %d remain", n, left)
			}
		}
	})
}

// A hunk header claiming absurd counts errors out instead of
// allocating or looping on the claim.
func TestParsePatchAbsurdCounts(t *testing.T) {
	for _, raw := range []string{
		"@@ -1,999999999 +1,999999999 @@\n x\n",
		"@@ -1,2147483647 +1,2147483647 @@\n",
		"@@ -99999999999999999999,1 +1,1 @@\n-x\n+y\n",
	} {
		if _, err := parsePatch(raw); err == nil {
			t.Errorf("parsePatch(%q) succeeded, want malformed error", raw)
		}
	}
}

// --- Corrupt .git/headlane state ---------------------------------

func d6HeadlaneFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, ".git", "headlane", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func d6AssertUnchanged(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("load modified %s:\n got %q\nwant %q", path, got, want)
	}
}

// Corrupt changelists.json: Default state plus an error naming
// the file and the consequence (saving overwrites), file itself
// untouched by the load.
func TestChangelistCorruptVariants(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	corrupt := map[string]string{
		"truncated":        `{"version":1,"lists":[{"id":"default"`,
		"not json":         `{nope`,
		"top array":        `[{"id":"default"}]`,
		"lists wrong type": `{"version":1,"lists":"default"}`,
		"assign wrong":     `{"version":1,"assignments":["a.txt"]}`,
		"version wrong":    `{"version":"one","lists":[]}`,
		"list elem wrong":  `{"version":1,"lists":["default"]}`,
		"bom":              "\xef\xbb\xbf{\"version\":1}",
		"trailing garbage": `{"version":1} xyz`,
	}
	for name, content := range corrupt {
		t.Run(name, func(t *testing.T) {
			path := d6HeadlaneFile(t, dir, "changelists.json", content)
			state, err := repo.LoadChangelists(ctx)
			if err == nil || !strings.Contains(err.Error(), "corrupt") ||
				!strings.Contains(err.Error(), "changelists.json") ||
				!strings.Contains(err.Error(), "saving will overwrite") {
				t.Fatalf("err = %v, want corrupt+file+overwrite named", err)
			}
			if !reflect.DeepEqual(state, DefaultChangelistState()) {
				t.Fatalf("state = %+v, want Default fallback", state)
			}
			d6AssertUnchanged(t, path, content)
		})
	}

	// Null / empty object repair to Default with no error:
	// normalize rebuilds every invariant.
	for name, content := range map[string]string{"null": `null`, "empty object": `{}`} {
		t.Run(name, func(t *testing.T) {
			d6HeadlaneFile(t, dir, "changelists.json", content)
			state, err := repo.LoadChangelists(ctx)
			if err != nil {
				t.Fatalf("err = %v, want nil (repairable)", err)
			}
			if state.ActiveID != DefaultChangelistID || len(state.Lists) != 1 ||
				state.Assignments == nil || state.Version != 1 {
				t.Fatalf("state = %+v, want repaired Default", state)
			}
		})
	}
}

// Hand-edited invariants are repaired, not fatal: duplicate IDs
// keep the first, Default is reinserted, a dangling active ID
// and dangling assignments fall back to Default. A future
// version number is currently accepted as-is (no version gate —
// pinned so adding one is a deliberate change).
func TestChangelistNormalizeRepairs(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	content := `{
		"version": 999,
		"activeId": "gone",
		"lists": [
			{"id": "work", "name": "Work", "message": "draft"},
			{"id": "work", "name": "Duplicate", "message": "lost"},
			{"id": "", "name": "No ID"},
			{"id": "blank", "name": "  "}
		],
		"assignments": {"a.txt": "work", "b.txt": "gone", "c.txt": "blank"}
	}`
	d6HeadlaneFile(t, dir, "changelists.json", content)
	state, err := repo.LoadChangelists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Version != 999 {
		t.Errorf("version = %d, want 999 accepted as-is", state.Version)
	}
	if state.ActiveID != DefaultChangelistID {
		t.Errorf("active = %q, want Default fallback", state.ActiveID)
	}
	if len(state.Lists) != 3 || state.Lists[0].ID != DefaultChangelistID {
		t.Fatalf("lists = %+v, want Default prepended + work + blank", state.Lists)
	}
	if work, ok := state.List("work"); !ok || work.Name != "Work" || work.Message != "draft" {
		t.Errorf("work list = %+v, want first duplicate kept", work)
	}
	if blank, ok := state.List("blank"); !ok || blank.Name != "blank" {
		t.Errorf("blank list = %+v, want name repaired to ID", blank)
	}
	if state.Assignments["a.txt"] != "work" || state.Assignments["b.txt"] != DefaultChangelistID ||
		state.Assignments["c.txt"] != "blank" {
		t.Errorf("assignments = %v, want dangling -> Default, valid kept", state.Assignments)
	}
}

// One corrupt shelf makes ListShelves fail naming that shelf,
// returning no shelves at all — the good shelf is hidden until
// the corrupt one is dealt with, but its files are untouched.
// (Pinned current behaviour; a skip-and-report variant would be
// a deliberate UX change.)
func TestShelfMetaCorruptVariants(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()

	goodMeta := `{"id":"good1","name":"Good","created":"2026-12-01T10:00:00Z","files":[]}`
	goodPath := filepath.Join(dir, ".git", "headlane", "shelves", "good1", "meta.json")
	if err := os.MkdirAll(filepath.Dir(goodPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goodPath, []byte(goodMeta), 0o644); err != nil {
		t.Fatal(err)
	}
	shelves, err := repo.ListShelves(ctx)
	if err != nil || len(shelves) != 1 || shelves[0].Name != "Good" {
		t.Fatalf("baseline shelves = %+v, %v", shelves, err)
	}

	badDir := filepath.Join(dir, ".git", "headlane", "shelves", "bad1")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	badMeta := filepath.Join(badDir, "meta.json")

	corrupt := map[string]string{
		"truncated":       `{"id":"bad1","name":"Bad`,
		"not json":        `{oops`,
		"top array":       `[]`,
		"name wrong type": `{"id":"bad1","name":42}`,
		"files wrong":     `{"id":"bad1","files":"a.txt"}`,
		"created invalid": `{"id":"bad1","created":"yesterday"}`,
		"mode wrong":      `{"id":"bad1","untracked":[{"path":"x","mode":"rw"}]}`,
	}
	for name, content := range corrupt {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(badMeta, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			shelves, err := repo.ListShelves(ctx)
			if err == nil || !strings.Contains(err.Error(), "bad1") ||
				!strings.Contains(err.Error(), "corrupt") {
				t.Fatalf("err = %v, want shelf bad1 named corrupt", err)
			}
			if shelves != nil {
				t.Fatalf("shelves = %+v, want nil (good shelf hidden, not half-listed)", shelves)
			}
			d6AssertUnchanged(t, badMeta, content)
			d6AssertUnchanged(t, goodPath, goodMeta)
		})
	}

	// Missing meta.json: error names the shelf, not "corrupt"
	// (the shelf directory exists but its record is gone).
	if err := os.Remove(badMeta); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListShelves(ctx); err == nil || !strings.Contains(err.Error(), "bad1") {
		t.Fatalf("missing meta err = %v, want bad1 named", err)
	}

	// Null meta is a nameless shelf, not an error; the ID always
	// comes from the directory name, never the file's claim.
	if err := os.WriteFile(badMeta, []byte(`null`), 0o644); err != nil {
		t.Fatal(err)
	}
	shelves, err = repo.ListShelves(ctx)
	if err != nil || len(shelves) != 2 {
		t.Fatalf("null meta shelves = %+v, %v; want 2 listed", shelves, err)
	}
	if err := os.WriteFile(badMeta,
		[]byte(`{"id":"../../escape","name":"Spoof","created":"2026-12-02T10:00:00Z","files":[]}`),
		0o644); err != nil {
		t.Fatal(err)
	}
	shelves, err = repo.ListShelves(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range shelves {
		if sh.ID == "../../escape" {
			t.Fatalf("meta ID spoofed the shelf ID: %+v", shelves)
		}
		if sh.Name == "Spoof" && sh.ID != "bad1" {
			t.Fatalf("spoof shelf ID = %q, want directory name bad1", sh.ID)
		}
	}
}

// Corrupt search index in every shape: status reports zero /
// not-fresh / nil error and indexed search reports
// usedIndex=false, so callers fall back to SearchLog; the file
// is left alone. A well-formed but stale index reports its real
// stats with fresh=false.
func TestSearchIndexCorruptVariants(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\n")
	commitAll(t, dir, "fix the login bug")
	repo := openRepo(t, dir)
	ctx := context.Background()

	corrupt := map[string]string{
		"truncated":          `{"version":2,"fingerprint":"x","commits":[`,
		"not json":           `{oops`,
		"top array":          `[]`,
		"null":               `null`,
		"empty":              ``,
		"version 1":          `{"version":1,"fingerprint":"x","commits":[],"postings":{},"trigrams":{}}`,
		"version 3":          `{"version":3,"fingerprint":"x","commits":[],"postings":{},"trigrams":{}}`,
		"version wrong type": `{"version":"2","commits":[],"postings":{},"trigrams":{}}`,
		"commits wrong type": `{"version":2,"commits":"all","postings":{},"trigrams":{}}`,
		"postings wrong":     `{"version":2,"commits":[],"postings":[],"trigrams":{}}`,
		"posting oob":        `{"version":2,"fingerprint":"x","commits":[],"postings":{"fix":[0]},"trigrams":{}}`,
		"posting negative":   `{"version":2,"fingerprint":"x","commits":[{}],"postings":{"fix":[-1]},"trigrams":{}}`,
		"trigram oob":        `{"version":2,"fingerprint":"x","commits":[{}],"postings":{},"trigrams":{"fix":[7]}}`,
		"builtAt invalid":    `{"version":2,"builtAt":"yesterday","commits":[],"postings":{},"trigrams":{}}`,
		"bom":                "\xef\xbb\xbf{\"version\":2,\"commits\":[],\"postings\":{},\"trigrams\":{}}",
	}
	for name, content := range corrupt {
		t.Run(name, func(t *testing.T) {
			path := d6HeadlaneFile(t, dir, "searchindex.json", content)
			evictSearchIndex(path)
			stats, fresh, err := repo.SearchIndexStatus(ctx)
			if err != nil || fresh || stats.Commits != 0 {
				t.Fatalf("status = %+v fresh=%v err=%v, want zero/false/nil", stats, fresh, err)
			}
			hits, used, err := repo.SearchLogIndexed(ctx, "login", 0)
			if err != nil || used || len(hits) != 0 {
				t.Fatalf("search hits=%v used=%v err=%v, want fallback signal", hits, used, err)
			}
			d6AssertUnchanged(t, path, content)
		})
	}

	// Well-formed v2, wrong fingerprint: real stats, stale.
	stale := `{"version":2,"fingerprint":"bogus","builtAt":"2026-12-01T10:00:00Z",` +
		`"commits":[{"Hash":"abc","Subject":"fix the login bug"}],` +
		`"postings":{"login":[0]},"trigrams":{"log":[0]}}`
	path := d6HeadlaneFile(t, dir, "searchindex.json", stale)
	evictSearchIndex(path)
	stats, fresh, err := repo.SearchIndexStatus(ctx)
	if err != nil || fresh || stats.Commits != 1 {
		t.Fatalf("stale status = %+v fresh=%v err=%v, want 1 commit, stale, nil", stats, fresh, err)
	}
	if _, used, err := repo.SearchLogIndexed(ctx, "login", 0); err != nil || used {
		t.Fatalf("stale search used=%v err=%v, want fallback", used, err)
	}
	d6AssertUnchanged(t, path, stale)
}

// --- Huge / binary guard boundaries ------------------------------

// Conflict guard boundaries: exactly MaxMergeBytes is editable
// text, one byte over (by recorded size or by loaded content)
// is side-choice only; symlink/gitlink modes and non-UTF-8 /
// NUL content are binary.
func TestConflictGuardBoundaries(t *testing.T) {
	textSide := func(content string) ConflictSide {
		return ConflictSide{Present: true, Mode: "100644", Content: content, Size: int64(len(content))}
	}
	base := Conflict{
		Path: "a.txt", HasWork: true, Worktree: "merged\n", WorkSize: 7,
		Base: textSide("base\n"), Ours: textSide("ours\n"), Theirs: textSide("theirs\n"),
	}
	if base.Binary() || base.TooLarge() || !base.Editable() {
		t.Fatalf("plain text conflict: binary=%v tooLarge=%v editable=%v, want false/false/true",
			base.Binary(), base.TooLarge(), base.Editable())
	}

	exact := base
	exact.Ours = ConflictSide{Present: true, Mode: "100644", Size: MaxMergeBytes}
	exact.WorkSize = MaxMergeBytes
	if exact.TooLarge() {
		t.Error("exactly MaxMergeBytes reported too large")
	}
	over := base
	over.Theirs = ConflictSide{Present: true, Mode: "100755", Size: MaxMergeBytes + 1}
	if !over.TooLarge() || over.Editable() {
		t.Error("MaxMergeBytes+1 by size: want tooLarge and not editable")
	}
	overContent := base
	overContent.Worktree = strings.Repeat("x", MaxMergeBytes+1)
	overContent.WorkSize = 0 // size unknown: content length alone must trip it
	if !overContent.TooLarge() {
		t.Error("MaxMergeBytes+1 by content length not too large")
	}

	for name, mutate := range map[string]func(*Conflict){
		"symlink side": func(c *Conflict) { c.Ours.Mode = "120000" },
		"gitlink side": func(c *Conflict) { c.Theirs.Mode = "160000" },
		"nul in side":  func(c *Conflict) { c.Ours.Content = "a\x00b" },
		"invalid utf8": func(c *Conflict) { c.Theirs.Content = "\xff\xfe" },
		"nul in work":  func(c *Conflict) { c.Worktree = "a\x00b" },
		"utf8 in work": func(c *Conflict) { c.Worktree = "\xc3\x28" },
		"deleted side": func(c *Conflict) { c.Theirs = ConflictSide{} },
		"no worktree":  func(c *Conflict) { c.HasWork = false; c.Worktree = "" },
	} {
		c := base
		mutate(&c)
		if c.Editable() {
			t.Errorf("%s: Editable() = true, want side-choice only", name)
		}
	}
	for _, name := range []string{"symlink side", "gitlink side", "nul in side", "invalid utf8", "nul in work", "utf8 in work"} {
		c := base
		map[string]func(*Conflict){
			"symlink side": func(c *Conflict) { c.Ours.Mode = "120000" },
			"gitlink side": func(c *Conflict) { c.Theirs.Mode = "160000" },
			"nul in side":  func(c *Conflict) { c.Ours.Content = "a\x00b" },
			"invalid utf8": func(c *Conflict) { c.Theirs.Content = "\xff\xfe" },
			"nul in work":  func(c *Conflict) { c.Worktree = "a\x00b" },
			"utf8 in work": func(c *Conflict) { c.Worktree = "\xc3\x28" },
		}[name](&c)
		if !c.Binary() {
			t.Errorf("%s: Binary() = false, want true", name)
		}
	}
}

// worktreeSide cap boundary, sparse files so the test is cheap:
// exactly the cap loads, cap+1 is refused without loading.
func TestWorktreeSideCapBoundary(t *testing.T) {
	dir := t.TempDir()
	repo := &Repo{Root: dir}
	for _, tc := range []struct {
		size     int64
		tooLarge bool
	}{
		{maxDiffBytes - 1, false},
		{maxDiffBytes, false},
		{maxDiffBytes + 1, true},
	} {
		path := filepath.Join(dir, "big.txt")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(tc.size); err != nil {
			t.Fatal(err)
		}
		f.Close()
		side, err := repo.worktreeSide("big.txt")
		if err != nil {
			t.Fatal(err)
		}
		if side.tooLarge != tc.tooLarge || !side.exists {
			t.Errorf("size %d: side = %+v, want tooLarge=%v exists=true", tc.size, side, tc.tooLarge)
		}
		if tc.tooLarge && side.text != "" {
			t.Errorf("size %d: oversized content was loaded (%d bytes)", tc.size, len(side.text))
		}
		if !tc.tooLarge && int64(len(side.text)) != tc.size {
			t.Errorf("size %d: loaded %d bytes", tc.size, len(side.text))
		}
	}
}

// Blame refuses over-cap files on both the working-tree and the
// revision side, naming the size, before reading content.
func TestBlameTooLargeBothSides(t *testing.T) {
	dir := initRepo(t)
	path := filepath.Join(dir, "big.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxBlameBytes + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	commitAll(t, dir, "big")
	repo := openRepo(t, dir)
	ctx := context.Background()
	for _, rev := range []string{"", "HEAD"} {
		_, err := repo.Blame(ctx, rev, "big.txt", BlameOptions{})
		if !errors.Is(err, ErrFileTooLarge) {
			t.Errorf("Blame(rev=%q) err = %v, want ErrFileTooLarge", rev, err)
		}
		if err != nil && !strings.Contains(err.Error(), "big.txt") {
			t.Errorf("Blame(rev=%q) err = %v, want path named", rev, err)
		}
	}
}

// A tracked file turned binary: WorkingDiff reports Binary,
// no hunks, whole-file-only with the reason — never a text diff
// of raw bytes.
func TestWorkingDiffBinaryTracked(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "text\n")
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte{'b', 0, 'n', 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	c, ok := statusOf(t, repo, "a.txt")
	if !ok {
		t.Fatal("a.txt not in status")
	}
	wd, err := repo.WorkingDiff(context.Background(), c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if !wd.Binary || len(wd.Hunks) != 0 || !strings.Contains(wd.WholeOnly, "binary") {
		t.Fatalf("binary working diff = binary %v hunks %d wholeOnly %q",
			wd.Binary, len(wd.Hunks), wd.WholeOnly)
	}
}
