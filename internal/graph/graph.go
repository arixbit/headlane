// Package graph assigns commit-graph lanes for the Log's Graph
// column: which lane each commit's node sits in, and which edges
// pass through, enter, or leave its row. It is pure layout over
// commit parent data — no drawing, no git calls — so the algorithm
// is unit-testable and precomputed once per load/refresh, never
// per frame.
//
// The model is the classic one IntelliJ/Rebased and gitk draw: a
// lane is a slot waiting for one specific commit below. Walking
// commits newest first, a commit takes the leftmost lane waiting
// for it (other waiting lanes curve into its node and close); its
// first parent inherits its lane; each further parent either joins
// a lane already waiting for it or opens a new lane curving out of
// the node. A commit no lane waits for is a tip and opens a lane.
// Colors follow the waiting expectation, not the slot, so a branch
// keeps its color down its whole length and a reused slot starts a
// new color instead of impersonating the branch that closed there.
package graph

import "github.com/arixbit/headlane/internal/git"

// SegKind is how an edge crosses one row.
type SegKind int

const (
	// Pass is a lane waiting for a commit further down: a vertical
	// line through the whole row. Lane is the slot.
	Pass SegKind = iota
	// In is a lane waiting for this row's commit: from Lane at the
	// row's top edge into the node. Lane == the node's lane is the
	// straight continuation from the child above.
	In
	// Out is an edge from the node to Lane at the row's bottom
	// edge, toward one of the commit's parents. Lane == the node's
	// lane is the first-parent continuation straight down.
	Out
)

// Seg is one edge segment in one row.
type Seg struct {
	Kind  SegKind
	Lane  int // slot at the row edge (top for Pass/In, bottom for Out)
	Color int // color index, stable along a branch
}

// Row is one commit's graph cell.
type Row struct {
	Node  int // lane slot of the commit's node
	Color int // the node's color index
	Head  bool
	Segs  []Seg
}

// Layout is the graph for a whole commit list, row i for commit i.
type Layout struct {
	Rows []Row
	// Lanes is the widest the graph ever gets: the number of slots
	// the column must fit.
	Lanes int
	// Valid is false when the commit order cannot carry a graph:
	// some parent sits above its child (sorting by author or by
	// date ascending does this), so edges between rows would lie.
	// Rows is still filled (nodes only meaningful), but the caller
	// must not draw the segments. A parent absent from the list —
	// outside the loaded window, or a shallow clone's boundary —
	// is not invalid: its lane simply runs off the bottom.
	Valid bool
}

// lane is one slot's expectation while walking.
type lane struct {
	expect  string // hash this lane waits for, "" when free
	color   int
	started bool // a segment has been drawn into it from above
	first   bool // expectation arrived via a first-parent edge
}

// Compute lays out commits, which must be newest first. head is the
// HEAD hash ("" if none): its lane is reserved as slot 0 before the
// walk, so the current branch runs down the left edge the way
// IntelliJ draws it, even when another branch's tip is newer. Rows
// above HEAD draw nothing in slot 0 — the reservation is invisible
// until HEAD's own row, never a line from nowhere.
func Compute(commits []git.Commit, head string) Layout {
	index := make(map[string]int, len(commits))
	for i, c := range commits {
		if _, dup := index[c.Hash]; !dup {
			index[c.Hash] = i
		}
	}
	valid := true
	for i, c := range commits {
		for _, p := range c.Parents {
			if j, ok := index[p]; ok && j < i {
				valid = false
			}
		}
	}

	var lanes []lane
	nextColor := 0
	if _, ok := index[head]; ok && head != "" {
		lanes = append(lanes, lane{expect: head, color: nextColor, first: true})
		nextColor++
	}
	// alloc takes the leftmost free slot (never exclude, the node's
	// own slot mid-row: a merge edge into the slot the node sits in
	// would read as first-parent continuation), or appends a slot.
	alloc := func(expect string, exclude int) int {
		for i := range lanes {
			if i != exclude && lanes[i].expect == "" {
				lanes[i] = lane{expect: expect, color: nextColor, started: true}
				nextColor++
				return i
			}
		}
		lanes = append(lanes, lane{expect: expect, color: nextColor, started: true})
		nextColor++
		return len(lanes) - 1
	}
	waiting := func(hash string) int {
		for i := range lanes {
			if lanes[i].expect == hash {
				return i
			}
		}
		return -1
	}

	layout := Layout{Rows: make([]Row, len(commits)), Valid: valid}
	for i, c := range commits {
		var row Row
		row.Head = c.Hash == head && head != ""

		// Lanes waiting for this commit converge on its node; a
		// lane that arrived via a first-parent edge wins over one
		// opened by a merge edge, leftmost breaks ties, the rest
		// close into the node.
		node := -1
		for l := range lanes {
			if lanes[l].expect != c.Hash {
				continue
			}
			if node < 0 || (lanes[l].first && !lanes[node].first) {
				node = l
			}
			// The reserved HEAD lane has drawn nothing above
			// HEAD's row, so it gets no incoming segment either.
			if lanes[l].started {
				row.Segs = append(row.Segs, Seg{Kind: In, Lane: l, Color: lanes[l].color})
			}
		}
		if node < 0 {
			// A tip: a branch head, or the top of the loaded window.
			node = alloc(c.Hash, -1)
		}
		row.Node, row.Color = node, lanes[node].color
		lanes[node].started = true
		for _, seg := range row.Segs {
			if seg.Lane != node {
				lanes[seg.Lane].expect = ""
			}
		}

		// Lanes waiting for commits further down pass through.
		// The reserved HEAD lane before HEAD's row is not started
		// and draws nothing.
		for l := range lanes {
			if l != node && lanes[l].expect != "" && lanes[l].started {
				row.Segs = append(row.Segs, Seg{Kind: Pass, Lane: l, Color: lanes[l].color})
			}
		}

		// Parents: first parent always inherits the node's lane,
		// even when another lane already waits for it — two lanes
		// then wait for the same commit and converge on its row,
		// which is how the main line stays straight through a
		// merge instead of bending into the merged branch's lane.
		// Further parents join a waiting lane or open a new one.
		// A root commit closes its lane at the node. A parent
		// outside the list keeps its lane running off the bottom
		// of the last row — truncated history, drawn as such.
		continued := false
		seen := map[string]bool{}
		for j, p := range c.Parents {
			if seen[p] {
				continue
			}
			seen[p] = true
			if j == 0 {
				lanes[node].expect = p
				lanes[node].first = true
				continued = true
				row.Segs = append(row.Segs, Seg{Kind: Out, Lane: node, Color: row.Color})
			} else if e := waiting(p); e >= 0 && e != node {
				row.Segs = append(row.Segs, Seg{Kind: Out, Lane: e, Color: lanes[e].color})
				lanes[e].started = true
			} else {
				e := alloc(p, node)
				row.Segs = append(row.Segs, Seg{Kind: Out, Lane: e, Color: lanes[e].color})
			}
		}
		if !continued {
			lanes[node].expect = ""
		}

		layout.Rows[i] = row
		if len(lanes) > layout.Lanes {
			layout.Lanes = len(lanes)
		}
	}
	return layout
}
