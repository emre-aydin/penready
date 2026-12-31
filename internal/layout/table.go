package layout

import (
	"math"
	"slices"
	"strings"

	"github.com/emre-aydin/penready/internal/css"
)

type tableRow struct {
	box, group *box
	cells      []*box
	head       bool
	// first and last are the rows that cells with rowspan join with this one.
	first, last int
	// Page breaks set on the row, or on the row group that it starts or ends.
	breakBefore, breakAfter, keepNext bool
	// keep is the number of rows from this one on that break-inside: avoid
	// keeps together. It is only set on the first of them.
	keep int
}

type table struct {
	rows  []tableRow
	heads int // rows of the header, which come first
	cols  int
	grid  [][]*box // the cell at each row and column, or nil
}

// startsAbove reports whether a place is covered by a cell of a row above.
func (t *table) startsAbove(r, col int) bool {
	return r > 0 && t.grid[r][col] != nil && t.grid[r][col] == t.grid[r-1][col]
}

// table collects the rows in display order and resolves collapsed borders.
func (e *engine) table(b *box) *table {
	t := &table{}
	var head, body, foot []tableRow
	addRow := func(dst *[]tableRow, r, group *box) {
		for _, c := range r.children {
			t.cols = max(t.cols, c.col+c.colspan)
		}
		*dst = append(*dst, tableRow{box: r, group: group, cells: r.children,
			head:        group != nil && group.style.Display == "table-header-group",
			breakBefore: r.style.BreakBefore, breakAfter: r.style.BreakAfter, keepNext: r.style.KeepNext})
	}
	for _, c := range b.children {
		if c.kind == kindRow {
			addRow(&body, c, nil)
			continue
		}
		dst := &body
		switch c.style.Display {
		case "table-header-group":
			dst = &head
		case "table-footer-group":
			dst = &foot
		}
		for _, r := range c.children {
			addRow(dst, r, c)
		}
		if n := len(c.children); n > 0 {
			rows := (*dst)[len(*dst)-n:]
			rows[0].breakBefore = rows[0].breakBefore || c.style.BreakBefore
			rows[n-1].breakAfter = rows[n-1].breakAfter || c.style.BreakAfter
			rows[n-1].keepNext = rows[n-1].keepNext || c.style.KeepNext
			if c.style.KeepInside {
				start := 0
				for i := range rows {
					if i+1 == n || rows[i].breakAfter || rows[i+1].breakBefore {
						rows[start].keep = i + 1 - start
						start = i + 1
					}
				}
			}
		}
	}
	t.heads = len(head)
	t.rows = append(append(head, body...), foot...)
	t.grid = make([][]*box, len(t.rows))
	for r := range t.rows {
		t.grid[r] = make([]*box, t.cols)
	}
	first, last := 0, 0
	for r := range t.rows {
		if r > last {
			first, last = r, r
		}
		for _, c := range t.rows[r].cells {
			last = max(last, r+c.rowspan-1)
			for i := range c.rowspan {
				for k := range c.colspan {
					t.grid[r+i][c.col+k] = c
				}
			}
		}
		for i := first; i <= last; i++ {
			t.rows[i].first, t.rows[i].last = first, last
		}
	}
	if b.style.Collapse {
		if _, done := e.borders[b]; !done {
			e.collapseBorders(b, t)
		}
	}
	return t
}

func wider(a, b Border) Border {
	if b.Width > a.Width {
		return b
	}
	return a
}

// collapseBorders gives every border between two cells to only one of them:
// to the cell on the left, or to the cell above.
func (e *engine) collapseBorders(b *box, t *table) {
	outer := b.style.Border
	e.borders[b] = [4]Border{}
	grid := t.grid
	for r, row := range t.rows {
		for _, c := range row.cells {
			res := c.style.Border
			first, next := c.col, c.col+c.colspan
			below := r + c.rowspan
			if first == 0 {
				res[left] = wider(res[left], outer[left])
			} else {
				res[left] = Border{}
			}
			if next >= t.cols {
				res[right] = wider(res[right], outer[right])
			} else {
				for i := r; i < below; i++ {
					if n := grid[i][next]; n != nil {
						res[right] = wider(res[right], n.style.Border[left])
					}
				}
			}
			if r == 0 {
				res[top] = wider(res[top], outer[top])
			} else {
				res[top] = Border{}
				// The row above may be shorter than this one.
				if grid[r-1][first] == nil {
					res[top] = c.style.Border[top]
				}
			}
			if below == len(t.rows) {
				res[bottom] = wider(res[bottom], outer[bottom])
			} else {
				for col := first; col < next; col++ {
					if n := grid[below][col]; n != nil {
						res[bottom] = wider(res[bottom], n.style.Border[top])
					}
				}
			}
			e.borders[c] = res
		}
	}
}

func (b *box) spacing() float64 {
	if b.style.Collapse {
		return 0
	}
	return b.style.BorderSpacing
}

type column struct {
	lo, hi  float64
	fixed   float64 // points, 0 if not set
	percent float64 // 0 if not set
}

func (e *engine) columns(b *box, t *table) []column {
	cols := make([]column, t.cols)
	gap := b.spacing()
	for pass := range 2 { // cells that span columns come second
		for _, row := range t.rows {
			for _, c := range row.cells {
				if (c.colspan > 1) != (pass == 1) {
					continue
				}
				m := e.minMax(c)
				span := cols[c.col : c.col+c.colspan]
				if c.colspan == 1 {
					col := &span[0]
					col.lo, col.hi = math.Max(col.lo, m[0]), math.Max(col.hi, m[1])
					if w := c.style.Width; w.Percent {
						col.percent = math.Max(col.percent, w.Value)
					} else if !w.Auto {
						col.fixed = math.Max(col.fixed, m[1])
					}
					continue
				}
				var lo, hi float64
				for _, col := range span {
					lo, hi = lo+col.lo, hi+col.hi
				}
				inner := gap * float64(c.colspan-1)
				for k := range span {
					share := 1 / float64(c.colspan)
					if hi > 0 {
						share = span[k].hi / hi
					}
					span[k].lo += math.Max(0, m[0]-inner-lo) * share
					span[k].hi += math.Max(0, m[1]-inner-hi) * share
				}
			}
		}
	}
	for i := range cols {
		cols[i].hi = math.Max(cols[i].hi, cols[i].lo)
	}
	return cols
}

func (e *engine) tableMinMax(b *box) (lo, hi float64) {
	t := e.table(b)
	for _, c := range e.columns(b, t) {
		lo, hi = lo+c.lo, hi+c.hi
	}
	gaps := b.spacing() * float64(t.cols+1)
	return lo + gaps, hi + gaps
}

func distribute(cols []column, w float64) []float64 {
	ws := make([]float64, len(cols))
	rest := w
	var lo, hi float64
	for i, c := range cols {
		switch {
		case c.percent > 0:
			ws[i] = math.Max(c.lo, w*c.percent/100)
		case c.fixed > 0:
			ws[i] = math.Max(c.lo, c.fixed)
		default:
			lo, hi = lo+c.lo, hi+c.hi
			continue
		}
		rest -= ws[i]
	}
	var sum float64
	for i, c := range cols {
		if c.percent == 0 && c.fixed == 0 {
			switch {
			case rest >= hi && hi > 0:
				ws[i] = c.hi * rest / hi
			case hi == 0:
				ws[i] = 0
			case rest > lo && hi > lo:
				ws[i] = c.lo + (c.hi-c.lo)*(rest-lo)/(hi-lo)
			default:
				ws[i] = c.lo
			}
		}
		sum += ws[i]
	}
	// Too narrow even for the minimum, or nothing to stretch: scale.
	if sum > 0 && math.Abs(sum-w) > eps {
		for i := range ws {
			ws[i] *= w / sum
		}
	}
	return ws
}

func (e *engine) layoutTable(b *box, x, y, w float64) float64 {
	t := e.table(b)
	if t.cols == 0 {
		return y
	}
	gap := b.spacing()
	ws := distribute(e.columns(b, t), math.Max(1, w-gap*float64(t.cols+1)))
	xs := make([]float64, t.cols+1)
	xs[0] = x + gap
	for i, cw := range ws {
		xs[i+1] = xs[i] + cw + gap
	}
	type geometry struct {
		xs, ws []float64
		h      float64
	}
	geo := make([]geometry, len(t.rows))
	type span struct {
		row  int
		cell *box
		w    float64
	}
	var spans []span
	for r, row := range t.rows {
		g := &geo[r]
		for _, c := range row.cells {
			cw := xs[c.col+c.colspan] - xs[c.col] - gap
			g.xs = append(g.xs, xs[c.col])
			g.ws = append(g.ws, cw)
			if c.rowspan == 1 {
				g.h = math.Max(g.h, e.measure(c, cw).height)
			} else {
				spans = append(spans, span{r, c, cw})
			}
		}
		if !row.box.style.Height.Auto {
			g.h = math.Max(g.h, row.box.style.Height.Value)
		}
	}
	// height returns the height of rows with the gaps between them.
	height := func(first, last int) float64 {
		h := gap * float64(last-first)
		for _, g := range geo[first : last+1] {
			h += g.h
		}
		return h
	}
	// Make rows higher if a cell with rowspan needs it, small ones first.
	slices.SortStableFunc(spans, func(a, b span) int { return a.cell.rowspan - b.cell.rowspan })
	for _, s := range spans {
		last := s.row + s.cell.rowspan - 1
		missing := e.measure(s.cell, s.w).height - height(s.row, last)
		if missing <= 0 {
			continue
		}
		rows := geo[s.row : last+1]
		sum := height(s.row, last) - gap*float64(len(rows)-1)
		for i := range rows {
			share := 1 / float64(len(rows))
			if sum > 0 {
				share = rows[i].h / sum
			}
			rows[i].h += missing * share
		}
	}
	var headH float64
	heads := t.heads
	for r, row := range t.rows {
		if row.head {
			headH += geo[r].h + gap
		}
	}
	draw := func(r int, y float64) float64 {
		row, g := t.rows[r], geo[r]
		joined := row.first < row.last
		bg := row.box.style.Background
		if bg.Transparent && row.group != nil {
			bg = row.group.style.Background
		}
		if row.box.id != "" {
			e.ops = append(e.ops, Op{Kind: OpTarget, X: x, Y: y, Ref: row.box.id})
		}
		var under []int
		for col := 0; col < t.cols; {
			// Leave out the places of cells that belong to a row above.
			from := col
			for col < t.cols && !t.startsAbove(r, col) {
				col++
			}
			if col > from {
				under = append(under, len(e.ops))
				e.ops = append(e.ops, Op{Kind: opBox, X: xs[from], Y: y, W: xs[col] - gap - xs[from], Color: bg})
			}
			col++
		}
		for i, c := range row.cells {
			if c.rowspan > 1 {
				e.ops = append(e.ops, Op{Kind: opBox, X: g.xs[i], Y: y, W: g.ws[i], H: height(r, r+c.rowspan-1), Color: bg})
			}
		}
		if gap == 0 {
			// One background for neighbors of the same color, because
			// viewers show a thin line between rectangles that only touch.
			for i := 0; i < len(row.cells); {
				j := i + 1
				bg := row.cells[i].style.Background
				for j < len(row.cells) && row.cells[j].style.Background == bg && row.cells[j-1].rowspan == 1 &&
					row.cells[j].rowspan == 1 && row.cells[j].col == row.cells[j-1].col+row.cells[j-1].colspan {
					j++
				}
				if j > i+1 && !bg.Transparent {
					under = append(under, len(e.ops))
					e.ops = append(e.ops, Op{Kind: opBox, X: g.xs[i], Y: y, W: g.xs[j-1] + g.ws[j-1] - g.xs[i], Color: bg})
				}
				i = j
			}
		}
		end := y + g.h
		if joined {
			// These rows are never split, so each cell has a fixed height.
			for i, c := range row.cells {
				e.row([]*box{c}, g.xs[i:i+1], g.ws[i:i+1], y, height(r, r+c.rowspan-1))
			}
		} else {
			end = e.row(row.cells, g.xs, g.ws, y, g.h)
		}
		for _, i := range under {
			e.ops[i].H = end - y
		}
		return end
	}

	// next returns the start of the row after r, which ends at y.
	next := func(r int, y float64) float64 {
		if r+1 < len(t.rows) && t.rows[r].breakAfter {
			return e.nextPage(y)
		}
		return y + gap
	}

	repeat := heads > 0 && headH < e.pageH/2
	// fits reports whether rows of height h from row r on fit on one page,
	// with everything that has to be above them.
	fits := func(r int, h float64) bool {
		if !t.rows[r].head && (repeat || r == heads) {
			h += headH
		}
		if r <= heads {
			h += e.edge(b, top) + gap
		}
		return h <= e.pageH+eps
	}
	// unit returns the last row that must not be separated from row r. A row
	// group that is higher than a page is split.
	unit := func(r int) int {
		if last := r + t.rows[r].keep - 1; last > t.rows[r].last && fits(r, height(r, last)) {
			return last
		}
		return t.rows[r].last
	}
	// needed returns the height that has to be free on the page for row r.
	needed := func(r int) float64 {
		end := unit(r)
		if n := end + 1; n < len(t.rows) && t.rows[end].keepNext {
			for _, last := range []int{unit(n), t.rows[n].last} {
				if h := height(r, last); fits(r, h) {
					return h
				}
			}
		}
		return height(r, end)
	}
	// Keep the header with the first row.
	start := needed(0)
	if heads > 0 && len(t.rows) > heads {
		if with := headH + needed(heads); with <= e.pageH {
			start = math.Max(start, with)
		}
	}

	y += gap
	for r, row := range t.rows {
		if r < row.last && row.breakAfter || r > row.first && row.breakBefore {
			e.problems.add("a page break between rows that are joined by rowspan is not supported")
		}
		if r > row.first {
			// Rows that are joined by a cell stay together.
			y = next(r, draw(r, y))
			continue
		}
		if row.first < row.last && e.paged {
			total := height(r, row.last)
			if !row.head && repeat {
				total += headH // it is repeated
			}
			if total > e.pageH+eps {
				e.problems.add("table rows that are joined by rowspan are higher than a page: %d rows from %q on",
					row.last-r+1, shorten(collapse(boxText(row.box))))
			}
		}
		need := start
		if r > 0 {
			need = needed(r)
		}
		if row.breakBefore && r > 0 && r != heads { // else see breakBefore
			y = e.nextPage(y)
		}
		missingLine := false
		if e.paged {
			before := e.page(y)
			if need <= e.pageH {
				y = e.fit(y, need)
			}
			if r > 0 && !row.head && (e.page(y) > before || e.offset(y) <= eps) {
				if repeat {
					from := len(e.ops)
					for h := range heads {
						y = draw(h, y) + gap
					}
					e.repeatedHeader(from)
				} else {
					missingLine = true
				}
			}
		}
		at := y
		y = next(r, draw(r, y))
		if missingLine && b.style.Collapse {
			// The line above this row was drawn on the previous page.
			for _, c := range row.cells {
				if line := c.style.Border[top]; line.line {
					first := c.col
					e.ops = append(e.ops, Op{Kind: OpRect, X: xs[first], Y: at,
						W: xs[first+c.colspan] - xs[first], H: line.Width, Color: line.Color})
				}
			}
		}
	}
	e.lead = gap + start
	return y
}

// repeatedHeader checks the operations from index from on, which draw a table
// header again on a new page. Fields cannot be repeated, because each name may
// be used only once, and links must lead to the first copy of an id.
func (e *engine) repeatedHeader(from int) {
	kept := e.ops[:from]
	for _, op := range e.ops[from:] {
		switch op.Kind {
		case OpField:
			e.problems.add("the field %q is in a table header that is repeated on the next page, which is not supported",
				op.Field.Name)
		case OpTarget:
			continue
		}
		kept = append(kept, op)
	}
	e.ops = kept
}

// breakBefore reports whether a block has to start on a new page. A break before
// the first row of a table comes before the table, together with the header.
func (e *engine) breakBefore(b *box) bool {
	if b.kind == kindTable {
		t := e.table(b)
		for _, r := range []int{0, t.heads} {
			if r < len(t.rows) && t.rows[r].breakBefore {
				return true
			}
		}
	}
	return b.style.BreakBefore
}

// breakAfter reports whether a page has to end after a block. A break after the
// last row of a table comes after the table.
func (e *engine) breakAfter(b *box) bool {
	if b.kind == kindTable {
		if rows := e.table(b).rows; len(rows) > 0 && rows[len(rows)-1].breakAfter {
			return true
		}
	}
	return b.style.BreakAfter
}

// boxText returns the text in a box.
func boxText(b *box) string {
	var s strings.Builder
	s.WriteString(b.text)
	for _, c := range b.children {
		s.WriteString(boxText(c) + " ")
	}
	return s.String()
}

// row lays out the cells of a row, all with the same height.
func (e *engine) row(cells []*box, xs, ws []float64, y, h float64) float64 {
	fits := !e.paged || e.offset(y)+h <= e.pageH+eps
	placed := make([]*box, len(cells))
	for i, c := range cells {
		placed[i] = c
		share := 0.0
		switch c.style.VAlign {
		case "middle":
			share = 0.5
		case "bottom":
			share = 1
		}
		if share == 0 || !fits {
			continue
		}
		// Align the contents by adding padding above them.
		style := *c.style
		style.Height = css.Auto
		cell := *c
		cell.style = &style
		if br, ok := e.borders[c]; ok {
			e.borders[&cell] = br
		}
		if free := h - e.measure(&cell, ws[i]).height; free > eps {
			style.Padding[top] += free * share
			delete(e.heights, sizeKey{&cell, ws[i]})
		}
		placed[i] = &cell
	}
	from := len(e.ops)
	end := e.parallel(placed, xs, ws, y, h, func(*box) string { return "stretch" })
	e.checkCells(e.ops[from:], xs, ws)
	return end
}

// checkCells reports fields and images that are wider than their table cell.
func (e *engine) checkCells(ops []Op, xs, ws []float64) {
	const tolerance = 0.5
	for _, op := range ops {
		if op.Kind != OpField && op.Kind != OpImage {
			continue
		}
		inside := false
		for i := range xs {
			inside = inside || op.X >= xs[i]-tolerance && op.X+op.W <= xs[i]+ws[i]+tolerance
		}
		switch {
		case inside:
		case op.Kind == OpField:
			e.problems.add("the field %q is wider than its table cell", op.Field.Name)
		default:
			e.problems.add("an image is wider than its table cell")
		}
	}
}
