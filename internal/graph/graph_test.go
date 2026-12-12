package graph

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/arixbit/headlane/internal/git"
)

// commits builds a newest-first list from "hash:parent1,parent2"
// specs; a bare hash is a root.
func commits(specs ...string) []git.Commit {
	var out []git.Commit
	for _, spec := range specs {
		c := git.Commit{Hash: spec}
		for i, ch := range spec {
			if ch == ':' {
				c.Hash = spec[:i]
				rest := spec[i+1:]
				start := 0
				for j := 0; j <= len(rest); j++ {
					if j == len(rest) || rest[j] == ',' {
						c.Parents = append(c.Parents, rest[start:j])
						start = j + 1
					}
				}
				break
			}
		}
		out = append(out, c)
	}
	return out
}

func segs(row Row, kind SegKind) []Seg {
	var out []Seg
	for _, s := range row.Segs {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}

func TestLinear(t *testing.T) {
	l := Compute(commits("c:b", "b:a", "a"), "c")
	if !l.Valid || l.Lanes != 1 {
		t.Fatalf("layout = %+v, want valid 1 lane", l)
	}
	for i, row := range l.Rows {
		if row.Node != 0 || row.Color != 0 {
			t.Errorf("row %d node=%d color=%d, want lane 0 color 0", i, row.Node, row.Color)
		}
	}
	if !l.Rows[0].Head || l.Rows[1].Head {
		t.Errorf("head flags = %v,%v", l.Rows[0].Head, l.Rows[1].Head)
	}
	// Tip has no incoming; root has no outgoing.
	if n := len(segs(l.Rows[0], In)); n != 0 {
		t.Errorf("tip In segs = %d, want 0", n)
	}
	if n := len(segs(l.Rows[1], In)); n != 1 {
		t.Errorf("middle In segs = %d, want 1", n)
	}
	if n := len(segs(l.Rows[2], Out)); n != 0 {
		t.Errorf("root Out segs = %d, want 0", n)
	}
}

func TestBranchAndMerge(t *testing.T) {
	// m merges f into main: m - b - a, f - a.
	l := Compute(commits("m:b,f", "f:a", "b:a", "a"), "m")
	if !l.Valid || l.Lanes != 2 {
		t.Fatalf("layout = %+v, want valid 2 lanes", l)
	}
	if l.Rows[0].Node != 0 {
		t.Errorf("merge node lane = %d, want 0 (HEAD lane)", l.Rows[0].Node)
	}
	outs := segs(l.Rows[0], Out)
	if len(outs) != 2 || outs[0].Lane != 0 || outs[1].Lane != 1 {
		t.Fatalf("merge outs = %+v, want lanes 0 and 1", outs)
	}
	if outs[0].Color == outs[1].Color {
		t.Errorf("merge parents share color %d, want distinct branch colors", outs[0].Color)
	}
	// f sits in lane 1, b in lane 0 passing f's lane beside it.
	if l.Rows[1].Node != 1 || l.Rows[2].Node != 0 {
		t.Errorf("nodes f=%d b=%d, want 1 and 0", l.Rows[1].Node, l.Rows[2].Node)
	}
	if pass := segs(l.Rows[1], Pass); len(pass) != 1 || pass[0].Lane != 0 {
		t.Errorf("f pass = %+v, want lane 0 through", pass)
	}
	// Both lanes converge on a; node takes the leftmost, lane 1 closes.
	ins := segs(l.Rows[3], In)
	if l.Rows[3].Node != 0 || len(ins) != 2 {
		t.Errorf("root node=%d ins=%+v, want node 0 with 2 incoming", l.Rows[3].Node, ins)
	}
	// Branch color is stable: f's node color is the merge edge's color.
	if l.Rows[1].Color != outs[1].Color {
		t.Errorf("f color %d != merge edge color %d", l.Rows[1].Color, outs[1].Color)
	}
}

func TestParallelBranchesHeadNotNewest(t *testing.T) {
	// feature tip x is newer than HEAD b; HEAD's lane is still 0,
	// and nothing draws in lane 0 above b's row.
	l := Compute(commits("x:a", "b:a", "a"), "b")
	if l.Rows[0].Node != 1 {
		t.Errorf("x node = %d, want 1 (lane 0 reserved for HEAD)", l.Rows[0].Node)
	}
	for _, s := range l.Rows[0].Segs {
		if s.Lane == 0 {
			t.Errorf("segment in reserved lane above HEAD: %+v", s)
		}
	}
	if l.Rows[1].Node != 0 || !l.Rows[1].Head {
		t.Errorf("HEAD row = %+v, want node 0 head", l.Rows[1])
	}
	if n := len(segs(l.Rows[1], In)); n != 0 {
		t.Errorf("HEAD In segs = %d, want 0 (nothing above in its lane)", n)
	}
	if l.Rows[2].Node != 0 || len(segs(l.Rows[2], In)) != 2 {
		t.Errorf("root row = %+v, want convergence into lane 0", l.Rows[2])
	}
}

func TestOctopus(t *testing.T) {
	l := Compute(commits("m:a,b,c", "c:r", "b:r", "a:r", "r"), "m")
	if !l.Valid || l.Lanes != 3 {
		t.Fatalf("layout lanes=%d valid=%v, want 3 lanes", l.Lanes, l.Valid)
	}
	outs := segs(l.Rows[0], Out)
	if len(outs) != 3 {
		t.Fatalf("octopus outs = %+v, want 3", outs)
	}
	colors := map[int]bool{}
	for _, o := range outs {
		colors[o.Color] = true
	}
	if len(colors) != 3 {
		t.Errorf("octopus colors = %+v, want 3 distinct", outs)
	}
	if ins := segs(l.Rows[4], In); len(ins) != 3 || l.Rows[4].Node != 0 {
		t.Errorf("root ins = %+v node=%d, want 3 into lane 0", ins, l.Rows[4].Node)
	}
}

func TestTruncatedWindowAndMultipleRoots(t *testing.T) {
	// b's parent is outside the window; z is an unrelated root
	// (orphan branch). b's lane must run off the bottom, not close.
	l := Compute(commits("z", "b:missing", "a:missing"), "b")
	if !l.Valid {
		t.Fatal("truncated window must stay valid")
	}
	// a is a second tip whose parent is also missing: first
	// parent inherits its own lane, so two lanes run off the
	// bottom toward the same absent commit — truncated history
	// drawn as truncated, not closed or merged on a guess.
	outs := segs(l.Rows[1], Out)
	if len(outs) != 1 {
		t.Fatalf("b outs = %+v, want 1 running down", outs)
	}
	aOuts := segs(l.Rows[2], Out)
	if len(aOuts) != 1 || aOuts[0].Lane != l.Rows[2].Node {
		t.Errorf("a outs = %+v, want one straight down its own lane %d",
			aOuts, l.Rows[2].Node)
	}
	if n := len(segs(l.Rows[0], Out)); n != 0 {
		t.Errorf("orphan root outs = %d, want 0", n)
	}
}

func TestCrissCross(t *testing.T) {
	// m1 merges b into a-line, m2 merges a into b-line; both over r.
	l := Compute(commits("m1:a,b", "m2:b,a", "a:r", "b:r", "r"), "m1")
	if !l.Valid {
		t.Fatal("criss-cross must be valid")
	}
	// m2's first parent b already has a lane from m1; m2 joins it
	// rather than duplicating, and its second parent a joins the
	// lane m1's first parent opened. No lane waits twice for a hash.
	if l.Lanes > 3 {
		t.Errorf("lanes = %d, want at most 3 for criss-cross", l.Lanes)
	}
	// Every non-root row has an Out per parent.
	for i, want := range []int{2, 2, 1, 1, 0} {
		if got := len(segs(l.Rows[i], Out)); got != want {
			t.Errorf("row %d outs = %d, want %d", i, got, want)
		}
	}
	if ins := segs(l.Rows[4], In); len(ins) == 0 {
		t.Error("root should have incoming lanes")
	}
}

func TestSortedOrderInvalid(t *testing.T) {
	// Parent above child (date ascending / author sort): invalid,
	// so the UI draws nodes only instead of lying edges.
	l := Compute(commits("a", "b:a", "c:b"), "c")
	if l.Valid {
		t.Fatal("parent-above-child order must be invalid")
	}
	// Empty and single-commit lists are trivially valid.
	if l := Compute(nil, ""); !l.Valid || l.Lanes != 0 {
		t.Errorf("empty layout = %+v", l)
	}
	if l := Compute(commits("a"), "a"); !l.Valid || l.Lanes != 1 {
		t.Errorf("single layout = %+v", l)
	}
	// HEAD absent from the list reserves nothing.
	l = Compute(commits("b:a", "a"), "elsewhere")
	if l.Rows[0].Node != 0 {
		t.Errorf("node = %d, want 0 when HEAD not loaded", l.Rows[0].Node)
	}
}

// TestGraphAgainstRealRepo builds a real multi-branch history and
// checks the layout the engine's Log feeds it: merge, side branch
// tip newer than HEAD, orphan root.
func TestGraphAgainstRealRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=alice", "GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=alice", "GIT_COMMITTER_EMAIL=alice@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "alice")
	run("config", "user.email", "alice@example.com")
	write("a.txt", "a\n")
	run("add", ".")
	run("commit", "-m", "root")
	run("checkout", "-b", "feature")
	write("f.txt", "f\n")
	run("add", ".")
	run("commit", "-m", "feature work")
	run("checkout", "main")
	write("b.txt", "b\n")
	run("add", ".")
	run("commit", "-m", "main work")
	run("merge", "--no-ff", "-m", "merge feature", "feature")
	// Unmerged side branch with a tip after HEAD, plus an orphan.
	run("checkout", "-b", "side")
	write("s.txt", "s\n")
	run("add", ".")
	run("commit", "-m", "side work")
	run("checkout", "main")
	run("checkout", "--orphan", "orphan")
	run("rm", "-rf", ".")
	write("o.txt", "o\n")
	run("add", ".")
	run("commit", "-m", "orphan root")
	run("checkout", "main")

	repo, err := git.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	log, err := repo.Log(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	subjects := map[string]bool{}
	for _, c := range log {
		subjects[c.Subject] = true
	}
	for _, want := range []string{
		"root", "feature work", "main work", "merge feature",
		"side work", "orphan root",
	} {
		if !subjects[want] {
			t.Errorf("log missing %q (all refs should load); got %v", want, subjects)
		}
	}
	l := Compute(log, repo.Head)
	if !l.Valid {
		t.Fatal("real repo layout invalid")
	}
	if l.Lanes < 2 {
		t.Errorf("lanes = %d, want at least 2", l.Lanes)
	}
	for i, c := range log {
		if c.Hash == repo.Head && (l.Rows[i].Node != 0 || !l.Rows[i].Head) {
			t.Errorf("HEAD row node=%d head=%v, want lane 0", l.Rows[i].Node, l.Rows[i].Head)
		}
		if len(c.Parents) > 1 && len(segs(l.Rows[i], Out)) != len(c.Parents) {
			t.Errorf("merge %q outs = %d, want %d",
				c.Subject, len(segs(l.Rows[i], Out)), len(c.Parents))
		}
	}
}

func TestFirstParentLaneWinsConvergence(t *testing.T) {
	// m merges f; g is also a child of f (first parent). At f's row
	// the lane from g (first-parent) goes straight, the merge lane
	// curves in — f sits on g's line, not the merge edge's.
	l := Compute(commits("m:b,f", "g:f", "f:a", "b:a", "a"), "m")
	f := l.Rows[2]
	if f.Node != l.Rows[1].Node {
		t.Errorf("f node lane = %d, want g's lane %d", f.Node, l.Rows[1].Node)
	}
	if ins := segs(f, In); len(ins) != 2 {
		t.Errorf("f ins = %+v, want both lanes converging", ins)
	}
}
