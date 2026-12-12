package git

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Mixed/multi-range line selection, line discard, and the
// no-trailing-newline marker matrix. Every case asserts exact
// index bytes (git show :a.txt) and exact worktree bytes: a
// marker placed wrong shows up as a glued or split last line,
// which substring checks would miss.

// lineOpCase is one real-repo scenario: base is committed, then
// modified becomes the worktree (stage/discard) or the index and
// worktree (unstage). wantIndex/wantWork are the exact bytes
// after the operation.
type lineOpCase struct {
	name     string
	base     string
	modified string
	op       string // "stage", "unstage" or "discard"
	sel      LineSelection
	wantIdx  string
	wantWork string
}

func runLineOpCase(t *testing.T, tc lineOpCase) {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "a.txt", tc.base)
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", tc.modified)
	kind := WorkingUnstaged
	if tc.op == "unstage" {
		runGit(t, dir, "add", "a.txt")
		kind = WorkingStaged
	}
	c, ok := statusOf(t, repo, "a.txt")
	if !ok {
		t.Fatalf("%s: a.txt not in status", tc.name)
	}
	wd, err := repo.WorkingDiff(ctx, c, kind)
	if err != nil {
		t.Fatal(err)
	}
	if wd.WholeOnly != "" {
		t.Fatalf("%s: wholeOnly = %q, want partial allowed", tc.name, wd.WholeOnly)
	}
	switch tc.op {
	case "stage":
		err = repo.StageLinesSelection(ctx, c, tc.sel, wd.Fingerprint)
	case "unstage":
		err = repo.UnstageLinesSelection(ctx, c, tc.sel, wd.Fingerprint)
	case "discard":
		err = repo.DiscardLinesSelection(ctx, c, tc.sel, wd.Fingerprint)
	default:
		t.Fatalf("unknown op %q", tc.op)
	}
	if err != nil {
		t.Fatalf("%s %s %v: %v", tc.name, tc.op, tc.sel, err)
	}
	if got := indexContent(t, dir, "a.txt"); got != tc.wantIdx {
		t.Errorf("%s %s: index = %q, want %q", tc.name, tc.op, got, tc.wantIdx)
	}
	if got := readFile(t, dir, "a.txt"); got != tc.wantWork {
		t.Errorf("%s %s: worktree = %q, want %q", tc.name, tc.op, got, tc.wantWork)
	}
}

func oldSel(ranges ...[2]int) LineSelection { return LineSelection{Old: ranges} }
func newSel(ranges ...[2]int) LineSelection { return LineSelection{New: ranges} }
func bothSel(oldR, newR [][2]int) LineSelection {
	return LineSelection{Old: oldR, New: newR}
}

// The selection model is literal, as it already was for a
// replaced line: selected additions are inserted, unselected
// deletions are kept, so staging only the addition of a
// replacement keeps both lines. The same-text cases below (a
// line that only gains/loses its newline, appearing as -x/+x)
// follow that model too; staging both sides is the newline
// change on its own.
func TestLineSelectionNoNewlineMatrix(t *testing.T) {
	// Last line replaced, no newline on either side:
	//   one / two / -three\ / +THREE\
	repBase, repMod := "one\ntwo\nthree", "one\ntwo\nTHREE"
	// Addition after a no-newline last line (it gains a newline):
	//   one / -two\ / +two / +three
	addBase, addMod := "one\ntwo", "one\ntwo\nthree\n"
	// Last line loses its newline: one / -two / +two\
	loseBase, loseMod := "one\ntwo\n", "one\ntwo"
	// Last line gains its newline: one / -two\ / +two
	gainBase, gainMod := "one\ntwo", "one\ntwo\n"
	// Earlier change in the same hunk as an untouched no-newline
	// last line: -one / +ONE / two / three\
	earlyBase, earlyMod := "one\ntwo\nthree", "ONE\ntwo\nTHREE"

	cases := []lineOpCase{
		// Replaced last line, both sides no newline.
		{"replace stage addition only", repBase, repMod, "stage",
			newSel([2]int{2, 2}), "one\ntwo\nthree\nTHREE", repMod},
		{"replace stage deletion only", repBase, repMod, "stage",
			oldSel([2]int{2, 2}), "one\ntwo\n", repMod},
		{"replace stage both", repBase, repMod, "stage",
			bothSel([][2]int{{2, 2}}, [][2]int{{2, 2}}), repMod, repMod},
		{"replace unstage addition only", repBase, repMod, "unstage",
			newSel([2]int{2, 2}), "one\ntwo\n", repMod},
		{"replace unstage deletion only", repBase, repMod, "unstage",
			oldSel([2]int{2, 2}), "one\ntwo\nthree\nTHREE", repMod},
		{"replace unstage both", repBase, repMod, "unstage",
			bothSel([][2]int{{2, 2}}, [][2]int{{2, 2}}), repBase, repMod},
		{"replace discard addition only", repBase, repMod, "discard",
			newSel([2]int{2, 2}), repBase, "one\ntwo\n"},
		{"replace discard deletion only", repBase, repMod, "discard",
			oldSel([2]int{2, 2}), repBase, "one\ntwo\nthree\nTHREE"},
		{"replace discard both", repBase, repMod, "discard",
			bothSel([][2]int{{2, 2}}, [][2]int{{2, 2}}), repBase, repBase},

		// Addition after a no-newline last line.
		{"append stage appended line only", addBase, addMod, "stage",
			newSel([2]int{2, 2}), addMod, addMod},
		{"append stage re-added line only", addBase, addMod, "stage",
			newSel([2]int{1, 1}), "one\ntwo\ntwo\n", addMod},
		{"append stage deletion only", addBase, addMod, "stage",
			oldSel([2]int{1, 1}), "one\n", addMod},
		{"append stage deletion and appended", addBase, addMod, "stage",
			bothSel([][2]int{{1, 1}}, [][2]int{{2, 2}}), "one\nthree\n", addMod},
		{"append stage newline gain only", addBase, addMod, "stage",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}), "one\ntwo\n", addMod},
		{"append stage all", addBase, addMod, "stage",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 2}}), addMod, addMod},
		{"append unstage appended only", addBase, addMod, "unstage",
			newSel([2]int{2, 2}), "one\ntwo\n", addMod},
		{"append unstage re-added only", addBase, addMod, "unstage",
			newSel([2]int{1, 1}), "one\nthree\n", addMod},
		{"append unstage deletion only", addBase, addMod, "unstage",
			oldSel([2]int{1, 1}), "one\ntwo\ntwo\nthree\n", addMod},
		{"append unstage deletion and appended", addBase, addMod, "unstage",
			bothSel([][2]int{{1, 1}}, [][2]int{{2, 2}}), "one\ntwo\ntwo\n", addMod},
		{"append unstage all", addBase, addMod, "unstage",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 2}}), addBase, addMod},
		{"append discard appended only", addBase, addMod, "discard",
			newSel([2]int{2, 2}), addBase, "one\ntwo\n"},
		{"append discard all", addBase, addMod, "discard",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 2}}), addBase, addBase},

		// Losing the trailing newline.
		{"lose stage addition only", loseBase, loseMod, "stage",
			newSel([2]int{1, 1}), "one\ntwo\ntwo", loseMod},
		{"lose stage deletion only", loseBase, loseMod, "stage",
			oldSel([2]int{1, 1}), "one\n", loseMod},
		{"lose stage both", loseBase, loseMod, "stage",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}), loseMod, loseMod},
		{"lose unstage addition only", loseBase, loseMod, "unstage",
			newSel([2]int{1, 1}), "one\n", loseMod},
		{"lose unstage deletion only", loseBase, loseMod, "unstage",
			oldSel([2]int{1, 1}), "one\ntwo\ntwo", loseMod},
		{"lose unstage both", loseBase, loseMod, "unstage",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}), loseBase, loseMod},
		{"lose discard both", loseBase, loseMod, "discard",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}), loseBase, loseBase},

		// Gaining the trailing newline.
		{"gain stage addition only", gainBase, gainMod, "stage",
			newSel([2]int{1, 1}), "one\ntwo\ntwo\n", gainMod},
		{"gain stage deletion only", gainBase, gainMod, "stage",
			oldSel([2]int{1, 1}), "one\n", gainMod},
		{"gain stage both", gainBase, gainMod, "stage",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}), gainMod, gainMod},
		{"gain unstage addition only", gainBase, gainMod, "unstage",
			newSel([2]int{1, 1}), "one\n", gainMod},
		{"gain unstage deletion only", gainBase, gainMod, "unstage",
			oldSel([2]int{1, 1}), "one\ntwo\ntwo\n", gainMod},
		{"gain unstage both", gainBase, gainMod, "unstage",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}), gainBase, gainMod},
		{"gain discard both", gainBase, gainMod, "discard",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}), gainBase, gainBase},

		// Neither side of the last line selected, but another
		// change in the same hunk is: the context marker must
		// survive on the untouched last line.
		{"early stage first line both", earlyBase, earlyMod, "stage",
			bothSel([][2]int{{0, 0}}, [][2]int{{0, 0}}),
			"ONE\ntwo\nthree", earlyMod},
		{"early stage first addition only", earlyBase, earlyMod, "stage",
			newSel([2]int{0, 0}), "one\nONE\ntwo\nthree", earlyMod},
		{"early stage last both only", earlyBase, earlyMod, "stage",
			bothSel([][2]int{{2, 2}}, [][2]int{{2, 2}}),
			"one\ntwo\nTHREE", earlyMod},
		{"early unstage first line both", earlyBase, earlyMod, "unstage",
			bothSel([][2]int{{0, 0}}, [][2]int{{0, 0}}),
			"one\ntwo\nTHREE", earlyMod},
		{"early discard first line both", earlyBase, earlyMod, "discard",
			bothSel([][2]int{{0, 0}}, [][2]int{{0, 0}}),
			earlyBase, "one\ntwo\nTHREE"},

		// Pure deletion of the no-newline last line, and pure
		// addition of one.
		{"delete last stage", "one\ntwo", "one\n", "stage",
			oldSel([2]int{1, 1}), "one\n", "one\n"},
		{"delete last unstage", "one\ntwo", "one\n", "unstage",
			oldSel([2]int{1, 1}), "one\ntwo", "one\n"},
		{"delete last discard", "one\ntwo", "one\n", "discard",
			oldSel([2]int{1, 1}), "one\ntwo", "one\ntwo"},
		{"add last stage", "one\n", "one\ntwo", "stage",
			newSel([2]int{1, 1}), "one\ntwo", "one\ntwo"},
		{"add last unstage", "one\n", "one\ntwo", "unstage",
			newSel([2]int{1, 1}), "one\n", "one\ntwo"},
		{"add last discard", "one\n", "one\ntwo", "discard",
			newSel([2]int{1, 1}), "one\n", "one\n"},

		// Deletion before an untouched no-newline context line.
		{"delete middle stage", "one\ntwo\nthree", "one\nthree", "stage",
			oldSel([2]int{1, 1}), "one\nthree", "one\nthree"},
		{"delete middle unstage", "one\ntwo\nthree", "one\nthree", "unstage",
			oldSel([2]int{1, 1}), "one\ntwo\nthree", "one\nthree"},
		{"delete middle discard", "one\ntwo\nthree", "one\nthree", "discard",
			oldSel([2]int{1, 1}), "one\ntwo\nthree", "one\ntwo\nthree"},

		// Tracked empty file gaining/losing its only line,
		// without a newline.
		{"empty stage addition", "", "x", "stage",
			newSel([2]int{0, 0}), "x", "x"},
		{"empty unstage addition", "", "x", "unstage",
			newSel([2]int{0, 0}), "", "x"},
		{"to-empty stage deletion", "x", "", "stage",
			oldSel([2]int{0, 0}), "", ""},
		{"to-empty unstage deletion", "x", "", "unstage",
			oldSel([2]int{0, 0}), "x", ""},
		{"to-empty discard deletion", "x", "", "discard",
			oldSel([2]int{0, 0}), "x", "x"},

		// Single-line file, no context lines in the hunk.
		{"single replace stage addition only", "three", "THREE", "stage",
			newSel([2]int{0, 0}), "three\nTHREE", "THREE"},
		{"single replace unstage deletion only", "three", "THREE", "unstage",
			oldSel([2]int{0, 0}), "three\nTHREE", "THREE"},
		{"single append stage appended only", "two", "two\nthree\n", "stage",
			newSel([2]int{1, 1}), "two\nthree\n", "two\nthree\n"},

		// CRLF file whose last line has no terminator: the
		// split context line gains a bare \n (its original
		// bytes had no \r to keep).
		{"crlf replace stage addition only", "one\r\ntwo", "one\r\nTWO", "stage",
			newSel([2]int{1, 1}), "one\r\ntwo\nTWO", "one\r\nTWO"},
		{"crlf replace stage both", "one\r\ntwo", "one\r\nTWO", "stage",
			bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}),
			"one\r\nTWO", "one\r\nTWO"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runLineOpCase(t, tc) })
	}
}

// A no-newline hunk in a later hunk, selected together with a
// change in an earlier hunk in one mixed operation; and the
// marker hunk left entirely alone while the earlier hunk stages.
func TestLineSelectionNoNewlineAcrossHunks(t *testing.T) {
	base := strings.TrimSuffix(numberedFile(20), "\n")
	mod := replaceLine(numberedFile(20), 2, "changed 2")
	mod = strings.TrimSuffix(replaceLine(mod, 20, "changed 20"), "\n")
	onlyFirst := replaceLine(base+"\n", 2, "changed 2")
	onlyFirst = strings.TrimSuffix(onlyFirst, "\n")
	both := mod
	runLineOpCase(t, lineOpCase{
		name: "stage first hunk only, marker hunk untouched",
		base: base, modified: mod, op: "stage",
		sel:      bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}),
		wantIdx:  onlyFirst,
		wantWork: mod,
	})
	runLineOpCase(t, lineOpCase{
		name: "stage both hunks mixed",
		base: base, modified: mod, op: "stage",
		sel:      bothSel([][2]int{{1, 1}, {19, 19}}, [][2]int{{1, 1}, {19, 19}}),
		wantIdx:  both,
		wantWork: mod,
	})
	runLineOpCase(t, lineOpCase{
		name: "discard last addition only across hunks",
		base: base, modified: mod, op: "discard",
		sel:     newSel([2]int{19, 19}),
		wantIdx: base,
		// Worktree keeps changed 2, loses changed 20, and the
		// last line is gone rather than restored (deletion not
		// selected): line 19 ends the file with its newline.
		wantWork: strings.TrimSuffix(onlyFirst, "line 20"),
	})
}

// Mixed added+deleted in one operation, multiple ranges per
// side, unsorted and overlapping ranges.
func TestLineSelectionMixedAndMultiRange(t *testing.T) {
	base := numberedFile(12)
	// Add a/b after line 3, delete line 6, add c after line 9,
	// delete line 11.
	mod := strings.Replace(base, "line 3\n", "line 3\nadded a\nadded b\n", 1)
	mod = strings.Replace(mod, "line 6\n", "", 1)
	mod = strings.Replace(mod, "line 9\n", "line 9\nadded c\n", 1)
	mod = strings.Replace(mod, "line 11\n", "", 1)
	// New-side lines (0-based): added a=3, added b=4, added c=10.
	// Old-side lines: line 6=5, line 11=10.

	// Stage added a + delete line 6 + added c, in one operation,
	// ranges unsorted with an overlap on the new side.
	want := strings.Replace(base, "line 3\n", "line 3\nadded a\n", 1)
	want = strings.Replace(want, "line 6\n", "", 1)
	want = strings.Replace(want, "line 9\n", "line 9\nadded c\n", 1)
	runLineOpCase(t, lineOpCase{
		name: "stage mixed multi-range", base: base, modified: mod, op: "stage",
		sel: bothSel([][2]int{{5, 5}},
			[][2]int{{10, 10}, {3, 3}, {3, 3}}),
		wantIdx: want, wantWork: mod,
	})
	// Unstage the same selection from a fully staged file:
	// index keeps added b and the line-11 deletion only.
	wantUn := strings.Replace(base, "line 3\n", "line 3\nadded b\n", 1)
	wantUn = strings.Replace(wantUn, "line 11\n", "", 1)
	runLineOpCase(t, lineOpCase{
		name: "unstage mixed multi-range", base: base, modified: mod, op: "unstage",
		sel: bothSel([][2]int{{5, 5}},
			[][2]int{{3, 3}, {10, 10}}),
		wantIdx: wantUn, wantWork: mod,
	})
	// Discard added b + the line-11 deletion: worktree keeps
	// added a, added c and the line-6 deletion.
	wantDisc := strings.Replace(base, "line 3\n", "line 3\nadded a\n", 1)
	wantDisc = strings.Replace(wantDisc, "line 6\n", "", 1)
	wantDisc = strings.Replace(wantDisc, "line 9\n", "line 9\nadded c\n", 1)
	runLineOpCase(t, lineOpCase{
		name: "discard mixed multi-range", base: base, modified: mod, op: "discard",
		sel: bothSel([][2]int{{10, 10}},
			[][2]int{{4, 4}}),
		wantIdx: base, wantWork: wantDisc,
	})
	// One wide range per side spanning everything (global line
	// numbers across hunks) stages the whole change.
	runLineOpCase(t, lineOpCase{
		name: "stage wide ranges spanning hunks", base: base, modified: mod, op: "stage",
		sel:      bothSel([][2]int{{0, 11}}, [][2]int{{0, 12}}),
		wantIdx:  mod,
		wantWork: mod,
	})
}

// Discard leaves the index alone: a partially staged file keeps
// its staged part when other lines are discarded.
func TestDiscardLinesKeepsStagedPart(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(10))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	mod := replaceLine(numberedFile(10), 2, "changed 2")
	mod = replaceLine(mod, 9, "changed 9")
	write(t, dir, "a.txt", mod)
	c, _ := statusOf(t, repo, "a.txt")
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	// Stage line 2's change, then discard line 9's from the
	// remaining unstaged diff.
	if err := repo.StageLinesSelection(ctx, c,
		bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}}), wd.Fingerprint); err != nil {
		t.Fatal(err)
	}
	c, _ = statusOf(t, repo, "a.txt")
	wd, err = repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.DiscardLinesSelection(ctx, c,
		bothSel([][2]int{{8, 8}}, [][2]int{{8, 8}}), wd.Fingerprint); err != nil {
		t.Fatal(err)
	}
	want := replaceLine(numberedFile(10), 2, "changed 2")
	if got := indexContent(t, dir, "a.txt"); got != want {
		t.Errorf("index = %q, want staged part kept %q", got, want)
	}
	if got := readFile(t, dir, "a.txt"); got != want {
		t.Errorf("worktree = %q, want %q", got, want)
	}
}

// The guards every line operation shares — stale fingerprint,
// whole-file shapes, LFS pointers — apply to the selection and
// discard forms too, and nothing is touched on refusal.
func TestLineSelectionGuards(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", numberedFile(10))
	commitAll(t, dir, "first")
	repo := openRepo(t, dir)
	ctx := context.Background()
	write(t, dir, "a.txt", replaceLine(numberedFile(10), 2, "changed 2"))
	c, _ := statusOf(t, repo, "a.txt")
	wd, err := repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	sel := bothSel([][2]int{{1, 1}}, [][2]int{{1, 1}})
	// Invalid and empty selections.
	if err := repo.StageLinesSelection(ctx, c,
		LineSelection{New: [][2]int{{3, 2}}}, wd.Fingerprint); err == nil ||
		!strings.Contains(err.Error(), "invalid") {
		t.Errorf("inverted range err = %v", err)
	}
	if err := repo.DiscardLinesSelection(ctx, c,
		LineSelection{}, wd.Fingerprint); err == nil ||
		!strings.Contains(err.Error(), "no changed lines") {
		t.Errorf("empty selection err = %v", err)
	}
	// Stale fingerprint: external edit after the diff loaded.
	write(t, dir, "a.txt", replaceLine(numberedFile(10), 2, "changed differently"))
	if err := repo.DiscardLinesSelection(ctx, c, sel, wd.Fingerprint); !errors.Is(err, ErrDiffChanged) {
		t.Errorf("stale discard err = %v, want ErrDiffChanged", err)
	}
	if err := repo.StageLinesSelection(ctx, c, sel, wd.Fingerprint); !errors.Is(err, ErrDiffChanged) {
		t.Errorf("stale stage err = %v, want ErrDiffChanged", err)
	}
	if got := readFile(t, dir, "a.txt"); !strings.Contains(got, "changed differently") {
		t.Errorf("worktree touched by refused discard: %q", got)
	}

	// Whole-file shape: untracked refuses discard/stage selection.
	write(t, dir, "loose.txt", "loose\n")
	c, _ = statusOf(t, repo, "loose.txt")
	if err := repo.DiscardLinesSelection(ctx, c, newSel([2]int{0, 0}), "x"); err == nil ||
		!strings.Contains(err.Error(), "untracked") {
		t.Errorf("untracked discard err = %v", err)
	}
	// LFS pointer refuses selection stage/discard.
	write(t, dir, "data.bin", lfsPointer)
	runGit(t, dir, "add", "data.bin")
	runGit(t, dir, "commit", "-m", "pointer")
	write(t, dir, "data.bin", strings.Replace(lfsPointer, "size 12345", "size 999", 1))
	c, _ = statusOf(t, repo, "data.bin")
	wd, err = repo.WorkingDiff(ctx, c, WorkingUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.DiscardLinesSelection(ctx, c, sel, wd.Fingerprint); err == nil ||
		!strings.Contains(err.Error(), "LFS pointer") {
		t.Errorf("LFS discard err = %v", err)
	}
	if err := repo.StageLinesSelection(ctx, c, sel, wd.Fingerprint); err == nil ||
		!strings.Contains(err.Error(), "LFS pointer") {
		t.Errorf("LFS stage err = %v", err)
	}

	// Staged-new refuses unstage selection.
	write(t, dir, "new.txt", "new\n")
	runGit(t, dir, "add", "new.txt")
	c, _ = statusOf(t, repo, "new.txt")
	if err := repo.UnstageLinesSelection(ctx, c, newSel([2]int{0, 0}), "x"); err == nil ||
		!strings.Contains(err.Error(), "new file") {
		t.Errorf("staged-new unstage err = %v", err)
	}
}

func TestLineSelectionNormalized(t *testing.T) {
	sel, err := LineSelection{
		Old: [][2]int{{5, 7}, {1, 2}, {3, 4}, {10, 10}},
		New: [][2]int{{2, 2}, {0, 0}},
	}.Normalized()
	if err != nil {
		t.Fatal(err)
	}
	wantOld := [][2]int{{1, 7}, {10, 10}}
	wantNew := [][2]int{{0, 0}, {2, 2}}
	if len(sel.Old) != len(wantOld) || len(sel.New) != len(wantNew) {
		t.Fatalf("normalized = %+v", sel)
	}
	for i := range wantOld {
		if sel.Old[i] != wantOld[i] {
			t.Errorf("old[%d] = %v, want %v", i, sel.Old[i], wantOld[i])
		}
	}
	for i := range wantNew {
		if sel.New[i] != wantNew[i] {
			t.Errorf("new[%d] = %v, want %v", i, sel.New[i], wantNew[i])
		}
	}
	if !(LineSelection{}).Empty() || sel.Empty() {
		t.Error("Empty() wrong")
	}
}
