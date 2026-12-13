package mainpage

import (
	"github.com/arixbit/headlane/internal/git"
	"github.com/arixbit/headlane/internal/graph"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// logRow is one Log table row: the commit plus its precomputed
// graph cell. valid is false when the displayed order cannot carry
// edges (a parent above its child, as author sort or date-ascending
// produces); the cell then draws the node alone rather than lanes
// that would connect the wrong rows. Date-descending and the
// default topo order keep the graph, as in Rebased/IntelliJ where
// the graph belongs to the chronological log.
type logRow struct {
	commit git.Commit
	row    graph.Row
	lanes  int
	valid  bool
}

// displayRows is the Log in header-sort order with lanes laid out
// for that order. It runs when commits or sort change (a memo),
// never per frame; painting a cell is then just its segments.
func (a *App) displayRows() []logRow {
	commits := a.sorted()
	head := ""
	if a.repo != nil {
		head = a.repo.Head
	}
	layout := a.graphLayout
	if a.sort.Get().Column != "" || len(layout.Rows) != len(commits) {
		layout = graph.Compute(commits, head)
	}
	// A filtered Log draws nodes only: the hidden commits are what
	// the lanes connect through, so edges would join wrong rows.
	valid := layout.Valid && !a.logFilterActive()
	rows := make([]logRow, len(commits))
	a.display = make(map[string]logRow, len(commits))
	for i, c := range commits {
		rows[i] = logRow{
			commit: c, row: layout.Rows[i],
			lanes: layout.Lanes, valid: valid,
		}
		a.display[c.Hash] = rows[i]
	}
	return rows
}

// graphColumnWidth fits the lane count: 14pt per lane plus margins,
// clamped so a linear history stays narrow and a many-branch one
// cannot eat the Description column (spacing shrinks instead).
func graphColumnWidth(lanes int) float32 {
	return graphColumnWidthFor(lanes, 14)
}

func graphColumnWidthFor(lanes, laneWidth int) float32 {
	if laneWidth <= 0 {
		laneWidth = 14
	}
	w := float32(24 + max(lanes-1, 0)*laneWidth)
	return min(max(w, 36), 240)
}

// Lane colors, GitHub-dark flavored to sit on the dark theme; a
// branch keeps its color for its whole length (graph assigns color
// by expectation, not slot), cycling only past eight live branches.
var laneColors = []s.Color{
	s.Hex("#6cb6ff"), s.Hex("#e5534b"), s.Hex("#57ab5a"), s.Hex("#d29922"),
	s.Hex("#bc8cff"), s.Hex("#39c5cf"), s.Hex("#f778ba"), s.Hex("#ffa657"),
}

func laneColor(color int) s.Color {
	return laneColors[((color%len(laneColors))+len(laneColors))%len(laneColors)]
}

// laneColorFor is laneColor in a configured graph colour theme
// (Settings, deepen5); an empty palette keeps the default.
func laneColorFor(palette []string, color int) s.Color {
	if len(palette) == 0 {
		return laneColor(color)
	}
	return s.Hex(palette[((color%len(palette))+len(palette))%len(palette)])
}

// graphCell draws one row's lanes with the Painter: pass-through
// verticals, curves into the node from lanes that waited for this
// commit, curves out toward its parents, and the node itself —
// HEAD larger and ringed, the way IntelliJ marks the current
// commit. The closure looks the row up by hash at paint time, so a
// refresh that re-lanes the same commit never paints stale edges
// from a reused cell.
func (a *App) graphCell(captured logRow) {
	hash := captured.commit.Hash
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).
		Draw(func(p *ui.Painter, r ui.Rect) {
			row := captured
			if current, ok := a.display[hash]; ok {
				row = current
			}
			drawGraphRowThemed(p, r, row, a.d5s().settings.GraphColors(), a.d5s().settings.GraphLaneWidth)
		})
}

func drawGraphRow(p *ui.Painter, r ui.Rect, row logRow) {
	drawGraphRowThemed(p, r, row, nil, 14)
}

func drawGraphRowThemed(p *ui.Painter, r ui.Rect, row logRow, palette []string, laneWidth int) {
	const pad = 12
	spacing := float32(laneWidth)
	if spacing <= 0 {
		spacing = 14
	}
	if row.lanes > 1 {
		spacing = min(spacing, (r.W-pad-8)/float32(row.lanes-1))
		spacing = max(spacing, 4)
	}
	x := func(lane int) float32 { return r.X + pad + float32(lane)*spacing }
	cy := r.Y + r.H/2
	nodeX := x(row.row.Node)
	if !row.valid {
		nodeX = x(0)
	} else {
		for _, seg := range row.row.Segs {
			color := laneColorFor(palette, seg.Color)
			path := &ui.Path{}
			switch seg.Kind {
			case graph.Pass:
				p.Line(x(seg.Lane), r.Y, x(seg.Lane), r.Y+r.H, 2, color)
			case graph.In:
				if seg.Lane == row.row.Node {
					p.Line(nodeX, r.Y, nodeX, cy, 2, color)
				} else {
					// Down the waiting lane, bend, drop into the node.
					path.MoveTo(x(seg.Lane), r.Y).
						CubeTo(x(seg.Lane), cy, nodeX, r.Y, nodeX, cy)
					p.StrokePath(path, 2, color)
				}
			case graph.Out:
				if seg.Lane == row.row.Node {
					p.Line(nodeX, cy, nodeX, r.Y+r.H, 2, color)
				} else {
					path.MoveTo(nodeX, cy).
						CubeTo(nodeX, r.Y+r.H, x(seg.Lane), cy, x(seg.Lane), r.Y+r.H)
					p.StrokePath(path, 2, color)
				}
			}
		}
	}
	radius := float32(4)
	if row.row.Head {
		radius = 5
		p.Border(ui.Rect{X: nodeX - 7.5, Y: cy - 7.5, W: 15, H: 15},
			s.Hex("#e6edf3"), 1.5, 7.5)
	}
	p.Fill(ui.Rect{
		X: nodeX - radius, Y: cy - radius, W: radius * 2, H: radius * 2,
	}, laneColorFor(palette, row.row.Color), radius)
}
