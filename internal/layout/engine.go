package layout

import (
	"math"
	"slices"
	"strings"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/fonts"
)

const eps = 0.01

// OpKind is the type of a drawing operation.
type OpKind int

// The types of drawing operations.
const (
	OpRect OpKind = iota
	OpText
	OpImage
	OpField
	OpLink
	OpTarget
	OpCircle
	OpArrow
	opBox // split into OpRect by paginate
)

// Op is a drawing operation. X and Y are the top left corner, in points from
// the top left of the page, except for OpText, where Y is the baseline, and
// OpCircle, where they are the center and W is the radius.
type Op struct {
	Kind       OpKind
	X, Y, W, H float64
	Color      css.Color
	Outline    bool // OpCircle: stroke instead of fill

	Text  string
	Face  *fonts.Face
	Size  float64
	Image *Image
	Field *Field
	Ref   string // OpLink: URL or #id; OpTarget: id

	border [4]Border
}

// engine lays out boxes on one endless page. In paged mode, content that
// cannot be split is moved down to the next multiple of the page height.
type engine struct {
	fonts    *fonts.Set
	problems *problems
	lang     string
	ops      []Op
	paged    bool
	pageH    float64

	pageNumber, pageCount string // for counters

	marker   *pendingMarker
	baseline float64 // of the first line laid out since it was last reset to NaN
	lead     float64 // height of the last table up to its first possible page break
	heights  map[sizeKey]measured
	widths   map[*box][2]float64
	borders  map[*box][4]Border // resolved borders of collapsed tables
}

type pendingMarker struct {
	text  string
	style *Style
	x     float64 // right edge
}

type sizeKey struct {
	b *box
	w float64
}

type measured struct{ height, baseline, lead float64 }

func (e *engine) page(y float64) int {
	if !e.paged {
		return 0
	}
	return max(0, int(math.Floor((y+eps)/e.pageH)))
}

func (e *engine) offset(y float64) float64 { return y - float64(e.page(y))*e.pageH }

// nextPage returns the start of the next page, or y if it already is a start.
func (e *engine) nextPage(y float64) float64 {
	if !e.paged || e.offset(y) <= eps {
		return y
	}
	return float64(e.page(y)+1) * e.pageH
}

// fit returns the position for unsplittable content of height h.
func (e *engine) fit(y, h float64) float64 {
	if e.paged && e.offset(y)+h > e.pageH+eps {
		return e.nextPage(y)
	}
	return y
}

// advance adds a margin, which is cut off at the end of a page.
func (e *engine) advance(y, margin float64) float64 {
	if e.paged && e.page(y+margin) > e.page(y) {
		return e.nextPage(y)
	}
	return y + margin
}

func (e *engine) borderOf(b *box) [4]Border {
	if r, ok := e.borders[b]; ok {
		return r
	}
	return b.style.Border
}

func (e *engine) edge(b *box, side int) float64 {
	return b.style.Padding[side] + e.borderOf(b)[side].Width
}

func (e *engine) edgesX(b *box) float64 { return e.edge(b, left) + e.edge(b, right) }
func (e *engine) edgesY(b *box) float64 { return e.edge(b, top) + e.edge(b, bottom) }

func marginX(s *Style) float64 { return s.Margin[left].Value + s.Margin[right].Value }

// trial runs fn without keeping what it draws.
func (e *engine) trial(paged bool, fn func()) {
	n, wasPaged, marker, baseline := len(e.ops), e.paged, e.marker, e.baseline
	e.paged, e.marker = paged && wasPaged, nil
	fn()
	e.ops, e.paged, e.marker, e.baseline = e.ops[:n], wasPaged, marker, baseline
}

// measure returns the height of a box, ignoring page breaks, and the position
// of its first baseline.
func (e *engine) measure(b *box, w float64) measured {
	key := sizeKey{b, w}
	if m, ok := e.heights[key]; ok {
		return m
	}
	var m measured
	e.trial(false, func() {
		e.baseline, e.lead = math.NaN(), 0
		m.height = e.layout(b, 0, 0, w, 0)
		m.baseline, m.lead = e.baseline, e.lead
	})
	e.heights[key] = m
	return m
}

func (e *engine) boxSize(s *Style, l css.Length, base, extra float64) float64 {
	v := l.Resolve(base, 0)
	if !s.BorderBox {
		v += extra
	}
	return math.Max(v, extra)
}

// width returns the border box width of b in a container of width avail.
func (e *engine) width(b *box, avail float64, shrink bool) float64 {
	s := b.style
	extra := e.edgesX(b)
	inner := avail - marginX(s)
	var w float64
	switch {
	case !s.Width.Auto:
		w = e.boxSize(s, s.Width, avail, extra)
	case shrink || b.kind == kindImage || b.kind == kindField || b.kind == kindTable:
		m := e.minMax(b)
		w = math.Max(m[0], math.Min(m[1], inner))
		if b.kind == kindTable || b.kind == kindImage {
			w = math.Min(w, inner)
		}
	default:
		w = inner
	}
	if !s.MaxWidth.Auto {
		w = math.Min(w, e.boxSize(s, s.MaxWidth, avail, extra))
	}
	if !s.MinWidth.Auto {
		w = math.Max(w, e.boxSize(s, s.MinWidth, avail, extra))
	}
	return math.Max(w, 0)
}

// minMax returns the smallest and the preferred border box width.
func (e *engine) minMax(b *box) [2]float64 {
	if m, ok := e.widths[b]; ok {
		return m
	}
	s := b.style
	extra := e.edgesX(b)
	var lo, hi float64
	switch b.kind {
	case kindImage:
		hi = float64(b.image.Width) * 0.75
		if !s.Height.Auto && b.image.Height > 0 {
			hi = s.Height.Value * float64(b.image.Width) / float64(b.image.Height)
		}
		lo = hi
	case kindField:
		hi = e.fieldWidth(b)
		lo = hi
	case kindTable:
		lo, hi = e.tableMinMax(b)
	case kindFlex:
		for i, c := range b.children {
			m := e.minMax(c)
			gap := marginX(c.style)
			if i > 0 {
				gap += s.Gap
			}
			lo += m[0] + gap
			hi += m[1] + gap
		}
	default:
		for i := 0; i < len(b.children); {
			if b.children[i].inline() {
				j := i
				for j < len(b.children) && b.children[j].inline() {
					j++
				}
				l, h := e.inlineMinMax(b.children[i:j])
				lo, hi = math.Max(lo, l), math.Max(hi, h)
				i = j
				continue
			}
			c := b.children[i]
			m := e.minMax(c)
			lo = math.Max(lo, m[0]+marginX(c.style))
			hi = math.Max(hi, m[1]+marginX(c.style))
			i++
		}
	}
	lo, hi = lo+extra, hi+extra
	if !s.Width.Auto && !s.Width.Percent {
		lo = e.boxSize(s, s.Width, 0, extra)
		hi = lo
	}
	if !s.MaxWidth.Auto && !s.MaxWidth.Percent {
		m := e.boxSize(s, s.MaxWidth, 0, extra)
		lo, hi = math.Min(lo, m), math.Min(hi, m)
	}
	if !s.MinWidth.Auto && !s.MinWidth.Percent {
		m := e.boxSize(s, s.MinWidth, 0, extra)
		lo, hi = math.Max(lo, m), math.Max(hi, m)
	}
	m := [2]float64{lo, math.Max(lo, hi)}
	e.widths[b] = m
	return m
}

// layout places the border box of b at x, y with width w and returns its
// lower edge. The box is stretched to reach down to minBottom.
func (e *engine) layout(b *box, x, y, w, minBottom float64) float64 {
	s := b.style
	if b.id != "" {
		e.ops = append(e.ops, Op{Kind: OpTarget, X: x, Y: y, Ref: b.id})
	}
	deco := len(e.ops)
	border := e.borderOf(b)
	e.ops = append(e.ops, Op{Kind: opBox, X: x, Y: y, W: w, Color: s.Background, border: border})

	ix, iy := x+e.edge(b, left), y+e.edge(b, top)
	iw := math.Max(0, w-e.edgesX(b))
	pad := e.edge(b, bottom)
	if b.marker != "" {
		e.marker = &pendingMarker{b.marker, s, x - s.FontSize*0.45}
	}

	var end float64
	switch b.kind {
	case kindImage:
		h := iw * float64(b.image.Height) / math.Max(1, float64(b.image.Width))
		if !s.Height.Auto {
			h = math.Max(0, e.boxSize(s, s.Height, 0, e.edgesY(b))-e.edgesY(b))
		}
		if b.image.JPEG != nil || b.image.Pixels != nil {
			e.ops = append(e.ops, Op{Kind: OpImage, X: ix, Y: iy, W: iw, H: h, Image: b.image})
		}
		end = iy + h
	case kindField:
		end = e.layoutField(b, x, y, w)
	case kindTable:
		end = e.layoutTable(b, ix, iy, iw)
	case kindFlex:
		end = e.layoutFlex(b, ix, iy, iw)
	default:
		end = e.flow(b, ix, iy, iw)
	}
	if e.marker != nil && b.marker != "" {
		e.drawMarker(iy + s.FontSize) // the item has no text
	}
	end += pad
	if !s.Height.Auto {
		end = math.Max(end, y+e.boxSize(s, s.Height, 0, e.edgesY(b)))
	}
	if !s.MinHeight.Auto {
		end = math.Max(end, y+e.boxSize(s, s.MinHeight, 0, e.edgesY(b)))
	}
	end = math.Max(end, minBottom)
	e.ops[deco].H = end - y
	return end
}

// newContext reports whether margins of children stay inside the box.
func newContext(b *box) bool {
	return b.kind != kindBlock || b.style.Display == "inline-block" || b.tag == "body"
}

func firstBlock(b *box) *box {
	for _, c := range b.children {
		if blank(c) {
			continue
		}
		if c.inline() {
			return nil
		}
		return c
	}
	return nil
}

func lastBlock(b *box) *box {
	for _, c := range slices.Backward(b.children) {
		if !blank(c) {
			if c.inline() {
				return nil
			}
			return c
		}
	}
	return nil
}

func collapsesTop(b *box) bool {
	return !newContext(b) && b.style.edge(top) == 0
}

func collapsesBottom(b *box) bool {
	return !newContext(b) && b.style.edge(bottom) == 0 && b.style.Height.Auto && b.style.MinHeight.Auto
}

func marginTop(b *box) float64 {
	m := b.style.Margin[top].Value
	if c := firstBlock(b); c != nil && collapsesTop(b) {
		m = math.Max(m, marginTop(c))
	}
	return m
}

func marginBottom(b *box) float64 {
	m := b.style.Margin[bottom].Value
	if c := lastBlock(b); c != nil && collapsesBottom(b) {
		m = math.Max(m, marginBottom(c))
	}
	return m
}

// flow lays out the children of a block container.
func (e *engine) flow(parent *box, x, y, w float64) float64 {
	margin := 0.0
	first := true
	for i := 0; i < len(parent.children); {
		c := parent.children[i]
		if c.inline() {
			j := i
			for j < len(parent.children) && parent.children[j].inline() {
				j++
			}
			lines := e.breakLines(parent.children[i:j], w)
			if len(lines) > 0 {
				y = e.placeLines(lines, parent.style, x, e.advance(y, margin), w)
				margin, first = 0, false
			}
			i = j
			continue
		}
		i++
		m := math.Max(margin, marginTop(c))
		if first && collapsesTop(parent) {
			m = 0 // already part of the margin of the parent
		}
		first = false
		y = e.advance(y, m)
		if e.breakBefore(c) {
			y = e.nextPage(y)
		}
		cw := e.width(c, w, false)
		y = e.keep(c, parent.children[i:], y, w, cw)

		cx := x + c.style.Margin[left].Value
		free := w - cw - marginX(c.style)
		if ml, mr := c.style.Margin[left].Auto, c.style.Margin[right].Auto; free > 0 && ml {
			if mr {
				free /= 2
			}
			cx += free
		}
		y = e.layout(c, cx, y, cw, 0)
		margin = marginBottom(c)
		if e.breakAfter(c) {
			y, margin = e.nextPage(y), 0
		}
	}
	if collapsesBottom(parent) {
		return y
	}
	return e.advance(y, margin)
}

// keep moves y to the next page if c must not be split or separated from what
// follows.
func (e *engine) keep(c *box, rest []*box, y, w, cw float64) float64 {
	if !e.paged {
		return y
	}
	need := 0.0
	if c.style.KeepInside || c.kind == kindImage || c.kind == kindField {
		need = e.measure(c, cw).height
	}
	if c.style.KeepNext {
		need = e.measure(c, cw).height
		for _, next := range rest {
			if blank(next) {
				continue
			}
			follow := 2 * lineHeight(next.style, nil)
			if !next.inline() {
				m := e.measure(next, e.width(next, w, false))
				h, margin := m.height, math.Max(marginTop(next), marginBottom(c))
				if next.kind != kindTable && !next.style.KeepInside && !next.style.KeepNext {
					h = math.Min(h, 3*next.style.FontSize)
				} else if next.kind == kindTable && !next.style.KeepInside {
					h = math.Min(h, 6*next.style.FontSize)
					if lead := e.edge(next, top) + m.lead; need+margin+lead <= e.pageH {
						h = math.Max(h, lead)
					}
				}
				follow = h + margin
			}
			need += follow
			break
		}
	}
	if need > e.pageH {
		return y
	}
	return e.fit(y, need)
}

// parallel lays out boxes side by side. They all start at y and, if they are
// stretched, all end at the lower edge that is returned.
func (e *engine) parallel(items []*box, xs, ws []float64, y, minHeight float64, align func(*box) string) float64 {
	end := y + minHeight
	split := false
	for i, b := range items {
		h := e.measure(b, ws[i]).height
		if e.paged && e.offset(y)+h > e.pageH+eps {
			split = true
			e.trial(true, func() { end = math.Max(end, e.layout(b, xs[i], y, ws[i], 0)) })
		} else {
			end = math.Max(end, y+h)
		}
	}
	for i, b := range items {
		at, stretch := y, 0.0
		free := end - y - e.measure(b, ws[i]).height
		switch a := align(b); {
		case a == "stretch":
			stretch = end
		case split || free <= 0:
		case a == "center":
			at += free / 2
		case a == "flex-end":
			at += free
		}
		e.layout(b, xs[i], at, ws[i], stretch)
	}
	return end
}

func (e *engine) layoutFlex(b *box, x, y, w float64) float64 {
	n := len(b.children)
	if n == 0 {
		return y
	}
	base, lo, ws, xs := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	total := b.style.Gap * float64(n-1)
	for i, c := range b.children {
		s := c.style
		m := e.minMax(c)
		lo[i], base[i] = m[0], m[1]
		if !s.Basis.Auto {
			base[i] = math.Max(e.edgesX(c), e.boxSize(s, s.Basis, w, e.edgesX(c)))
		} else if !s.Width.Auto {
			base[i] = e.width(c, w, false)
			lo[i] = math.Min(lo[i], base[i])
		}
		if s.Basis.Percent || s.Width.Percent {
			lo[i] = math.Min(lo[i], base[i])
		}
		if !s.MinWidth.Auto {
			lo[i] = e.boxSize(s, s.MinWidth, w, e.edgesX(c))
		}
		total += marginX(s)
	}
	// Distribute free space; items that hit their minimum are taken out.
	frozen := make([]bool, n)
	sum := total
	for i := range base {
		sum += math.Max(base[i], lo[i])
	}
	growing := sum < w
	for {
		free, weight := w-total, 0.0
		for i, c := range b.children {
			if frozen[i] {
				free -= ws[i]
				continue
			}
			free -= base[i]
			if growing {
				weight += c.style.Grow
			} else {
				weight += c.style.Shrink * base[i]
			}
		}
		again := false
		for i, c := range b.children {
			if frozen[i] {
				continue
			}
			ws[i] = base[i]
			if weight > 0 {
				if growing {
					ws[i] += free * c.style.Grow / math.Max(weight, 1)
				} else if free < 0 {
					ws[i] += free * c.style.Shrink * base[i] / weight
				}
			}
			if ws[i] < lo[i]-eps {
				ws[i], frozen[i], again = lo[i], true, true
			}
		}
		if !again {
			break
		}
	}
	free := w - total
	autos := 0
	for i, c := range b.children {
		free -= ws[i]
		for _, side := range []int{left, right} {
			if c.style.Margin[side].Auto {
				autos++
			}
		}
	}
	gap, at := b.style.Gap, x
	auto := 0.0
	if free > 0 {
		switch {
		case autos > 0:
			auto = free / float64(autos)
		case b.style.Justify == "flex-end":
			at += free
		case b.style.Justify == "center":
			at += free / 2
		case b.style.Justify == "space-between" && n > 1:
			gap += free / float64(n-1)
		}
	}
	for i, c := range b.children {
		at += c.style.Margin[left].Value
		if c.style.Margin[left].Auto {
			at += auto
		}
		xs[i] = at
		at += ws[i] + c.style.Margin[right].Value + gap
		if c.style.Margin[right].Auto {
			at += auto
		}
	}
	return e.parallel(b.children, xs, ws, y, 0, func(c *box) string {
		if b.style.AlignItems == "stretch" && (c.kind == kindImage || c.kind == kindField || !c.style.Height.Auto) {
			return "flex-start"
		}
		return b.style.AlignItems
	})
}

func (e *engine) face(s *Style) *fonts.Face {
	f, err := e.fonts.Find(s.Families, s.Bold, s.Italic)
	if err != nil {
		e.problems.add("%v", err)
		f, _ = e.fonts.Find([]string{fonts.DefaultFamily}, s.Bold, s.Italic)
	}
	return f
}

func (e *engine) textWidth(f *fonts.Face, size float64, text string) float64 {
	w, err := f.Width(text)
	if err != nil {
		e.problems.add("text %q: %v", shorten(text), err)
	}
	return w * size
}

func shorten(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 40 {
		return string(r[:37]) + "..."
	}
	return string(r)
}

func lineHeight(s *Style, f *fonts.Face) float64 {
	switch {
	case s.LineAbsolute > 0:
		return s.LineAbsolute
	case s.LineFactor > 0:
		return s.LineFactor * s.FontSize
	case f != nil:
		return (f.Ascent + f.Descent) * s.FontSize
	}
	return 1.2 * s.FontSize
}
