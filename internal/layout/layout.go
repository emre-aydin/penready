// Package layout turns HTML into positioned drawing operations, page by page.
package layout

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/fonts"
)

// Document is the result of laying out a page.
type Document struct {
	Width, Height float64 // page size in points
	Title, Lang   string
	Pages         [][]Op
}

// Error lists everything that is not supported or wrong in a document.
type Error struct{ Problems []string }

func (e *Error) Error() string {
	if len(e.Problems) == 1 {
		return e.Problems[0]
	}
	return fmt.Sprintf("%d problems:\n  - %s", len(e.Problems), strings.Join(e.Problems, "\n  - "))
}

type pageBox struct {
	w, h   float64
	margin [4]float64
}

const mm = 72 / 25.4

var pageSizes = map[string][2]float64{
	"a3": {297 * mm, 420 * mm}, "a4": {210 * mm, 297 * mm}, "a5": {148 * mm, 210 * mm},
	"letter": {612, 792}, "legal": {612, 1008},
}

func (b *builder) pageBox() pageBox {
	pg := pageBox{w: pageSizes["a4"][0], h: pageSizes["a4"][1], margin: [4]float64{20 * mm, 20 * mm, 20 * mm, 20 * mm}}
	scratch := rootStyle()
	for i := range scratch.Margin {
		scratch.Margin[i] = css.Pt(pg.margin[i])
	}
	for _, d := range b.page {
		if d.Property == "size" {
			if !pg.setSize(d.Value) {
				b.problems.add("css: @page size: %s is not supported", d.Value)
			}
			continue
		}
		if !strings.HasPrefix(d.Property, "margin") {
			b.problems.add("css: property %q is not supported in @page", d.Property)
			continue
		}
		if err := scratch.apply(d, 12, 12); err != nil {
			b.problems.add("css: %v (in @page)", err)
		}
	}
	for i, m := range scratch.Margin {
		pg.margin[i] = m.Value
	}
	return pg
}

func (p *pageBox) setSize(v string) bool {
	landscape := false
	var lengths []float64
	for f := range strings.FieldsSeq(strings.ToLower(v)) {
		if s, ok := pageSizes[f]; ok {
			lengths = append(lengths, s[0], s[1])
			continue
		}
		switch f {
		case "landscape":
			landscape = true
		case "portrait":
		default:
			l, err := css.ParseLength(f, 12, 12)
			if err != nil || l.Auto || l.Percent || l.Value < 36 {
				return false
			}
			lengths = append(lengths, l.Value)
		}
	}
	switch len(lengths) {
	case 0:
	case 1:
		p.w, p.h = lengths[0], lengths[0]
	case 2:
		p.w, p.h = lengths[0], lengths[1]
	default:
		return false
	}
	if landscape && p.w < p.h {
		p.w, p.h = p.h, p.w
	}
	return true
}

func findTag(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && n.Data == tag {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := findTag(c, tag); f != nil {
			return f
		}
	}
	return nil
}

// Layout lays out a document. If anything in it is not supported, it returns
// an *Error that lists all problems.
func Layout(src Source, set *fonts.Set) (*Document, error) {
	p := &problems{}
	for _, msg := range src.Problems {
		p.add("%s", msg)
	}
	b := &builder{
		files: src.Files, fonts: set, problems: p, labels: map[string]string{}, names: map[string]FieldType{},
		ids: map[string]bool{}, radios: map[string]bool{}, checked: map[string]bool{}, readOnly: map[string]bool{},
		images: map[string]*Image{}, rootSize: 12,
	}
	b.addSheet(userAgentCSS, 0)
	b.scan(src.Root)
	page := b.pageBox()

	// Elements in <head> other than those handled by scan are not allowed.
	if head := findTag(src.Root, "head"); head != nil {
		for c := head.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && !allowedTags[c.Data] {
				b.build(c, rootStyle(), "")
			}
		}
	}
	root := b.styleFor(findTag(src.Root, "html"), rootStyle())
	body := b.build(findTag(src.Root, "body"), root, "")
	if body == nil {
		p.add("the document has no visible body")
	}
	if body == nil || len(p.list) > 0 {
		return nil, &Error{p.list}
	}

	newEngine := func() *engine {
		return &engine{
			fonts: set, problems: p, lang: strings.ToLower(b.lang), baseline: math.NaN(),
			heights: map[sizeKey]measured{}, widths: map[*box][2]float64{}, borders: map[*box][4]Border{},
			pageNumber: "?", pageCount: "?",
		}
	}
	width := page.w - page.margin[left] - page.margin[right]
	repeatedHeight := func(bx *box) float64 {
		if bx == nil {
			return 0
		}
		e := newEngine()
		e.pageNumber, e.pageCount = "99", "99"
		return e.measure(bx, e.width(bx, width, false)).height + marginTop(bx) + marginBottom(bx)
	}
	headerH, footerH := repeatedHeight(b.header), repeatedHeight(b.footer)

	e := newEngine()
	e.paged = true
	e.pageH = page.h - page.margin[top] - page.margin[bottom] - headerH - footerH
	if e.pageH < 36 || width < 36 {
		p.add("the page margins, header and footer leave no room for content")
		return nil, &Error{p.list}
	}
	e.layout(body, body.style.Margin[left].Value, e.advance(0, body.style.Margin[top].Value),
		e.width(body, width, false), 0)

	doc := &Document{Width: page.w, Height: page.h, Title: b.title, Lang: b.lang}
	doc.Pages = e.paginate(page.margin[left], page.margin[top]+headerH)
	for i := range doc.Pages {
		for _, r := range []struct {
			box *box
			y   float64
		}{{b.header, page.margin[top]}, {b.footer, page.h - page.margin[bottom] - footerH}} {
			if r.box == nil {
				continue
			}
			he := newEngine()
			he.pageNumber, he.pageCount = strconv.Itoa(i+1), strconv.Itoa(len(doc.Pages))
			he.layout(r.box, r.box.style.Margin[left].Value, marginTop(r.box), he.width(r.box, width, false), 0)
			doc.Pages[i] = append(doc.Pages[i], he.paginate(page.margin[left], r.y)[0]...)
		}
	}
	checkLinks(doc, p)
	checkBounds(doc, p)
	checkValues(doc, p)
	checkOverlaps(doc, p)
	if len(p.list) > 0 {
		return nil, &Error{p.list}
	}
	return doc, nil
}

func checkLinks(doc *Document, p *problems) {
	targets := map[string]bool{}
	for _, ops := range doc.Pages {
		for _, op := range ops {
			if op.Kind == OpTarget {
				targets[op.Ref] = true
			}
		}
	}
	for _, ops := range doc.Pages {
		for _, op := range ops {
			if id, ok := strings.CutPrefix(op.Ref, "#"); ok && op.Kind == OpLink && !targets[id] {
				p.add("link to %q has no target", op.Ref)
			}
		}
	}
}

// checkBounds reports content that would be cut off at the edge of the paper.
func checkBounds(doc *Document, p *problems) {
	const tolerance = 0.5
	for i, ops := range doc.Pages {
		boxes, other := "", false
		for _, op := range ops {
			x0, y0, x1, y1 := op.X, op.Y, op.X+op.W, op.Y+op.H
			what := "a box, border or background"
			switch op.Kind {
			case OpText:
				if strings.TrimSpace(op.Text) == "" {
					continue
				}
				y0, y1 = op.Y-op.Size*op.Face.Ascent, op.Y+op.Size*op.Face.Descent
				what = fmt.Sprintf("the text %q", shorten(collapse(op.Text)))
			case OpImage:
				what = "an image"
			case OpField:
				what = fmt.Sprintf("the field %q", op.Field.Name)
			case OpRect:
			default:
				continue
			}
			var edge string
			switch {
			case x0 < -tolerance:
				edge = "left"
			case x1 > doc.Width+tolerance:
				edge = "right"
			case y0 < -tolerance:
				edge = "top"
			case y1 > doc.Height+tolerance:
				edge = "bottom"
			default:
				continue
			}
			msg := fmt.Sprintf("page %d: %s runs off the %s edge of the page", i+1, what, edge)
			if op.Kind == OpRect {
				boxes = msg
				continue
			}
			other = true
			p.add("%s", msg)
		}
		// Boxes have no name, so mention them only if nothing else is wrong.
		if boxes != "" && !other {
			p.add("%s", boxes)
		}
	}
}

// checkOverlaps reports fields and images that cover something else, because
// they are wider than the place they are in.
func checkOverlaps(doc *Document, p *problems) {
	const tolerance = 0.5
	type item struct {
		what           string
		solid          bool // a field or image
		x0, y0, x1, y1 float64
	}
	for i, ops := range doc.Pages {
		var items []item
		for _, op := range ops {
			it := item{solid: true, x0: op.X, y0: op.Y, x1: op.X + op.W, y1: op.Y + op.H}
			switch op.Kind {
			case OpField:
				it.what = fmt.Sprintf("the field %q", op.Field.Name)
			case OpImage:
				it.what = "an image"
			case OpText:
				if strings.TrimSpace(op.Text) == "" {
					continue
				}
				// Only the height of capital letters, because lines may be
				// close to each other.
				it.solid, it.y0, it.y1 = false, op.Y-0.7*op.Size, op.Y
				it.what = fmt.Sprintf("the text %q", shorten(collapse(op.Text)))
			default:
				continue
			}
			items = append(items, it)
		}
		for j, a := range items {
			for k, b := range items {
				if !a.solid || k == j || b.solid && k < j {
					continue // the pair is looked at the other way around
				}
				if math.Min(a.x1, b.x1)-math.Max(a.x0, b.x0) > tolerance &&
					math.Min(a.y1, b.y1)-math.Max(a.y0, b.y0) > tolerance {
					p.add("page %d: %s overlaps %s", i+1, a.what, b.what)
				}
			}
		}
	}
}

// paginate cuts the endless page into pages.
func (e *engine) paginate(dx, dy float64) [][]Op {
	pages := [][]Op{nil}
	put := func(page int, op Op) {
		for len(pages) <= page {
			pages = append(pages, nil)
		}
		op.X += dx
		op.Y += dy
		pages[page] = append(pages[page], op)
	}
	for _, op := range e.ops {
		first := e.page(op.Y)
		if op.Kind == OpText {
			// The baseline may be below the page only for broken line heights.
			first = e.page(op.Y - 2*eps)
		}
		if op.Kind != opBox {
			op.Y -= float64(first) * e.pageH
			put(first, op)
			continue
		}
		end := op.Y + op.H
		last := max(first, e.page(end-2*eps))
		for p := first; p <= last; p++ {
			start := float64(p) * e.pageH
			y0, y1 := op.Y, end
			if p > first {
				y0 = start
			}
			if p < last {
				y1 = start + e.pageH
			}
			rect := func(x, y, w, h float64, c css.Color) {
				if w > 0 && h > 0 && !c.Transparent {
					put(p, Op{Kind: OpRect, X: x, Y: y - start, W: w, H: h, Color: c})
				}
			}
			b := op.border
			rect(op.X, y0, op.W, y1-y0, op.Color)
			rect(op.X, y0, b[left].Width, y1-y0, b[left].Color)
			rect(op.X+op.W-b[right].Width, y0, b[right].Width, y1-y0, b[right].Color)
			if p == first {
				rect(op.X, y0, op.W, b[top].Width, b[top].Color)
			}
			if p == last {
				rect(op.X, y1-b[bottom].Width, op.W, b[bottom].Width, b[bottom].Color)
			}
		}
	}
	return pages
}
