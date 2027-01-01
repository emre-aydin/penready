package penready

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"slices"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/f64"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/encoding/charmap"
)

// This file is a small PDF renderer for tests. It works from the finished file
// and knows only what penready writes. Anything else is an error, so that
// nothing is missing from the picture without notice.

// matrix is a PDF transformation matrix [a b c d e f].
type matrix [6]float64

// mul returns the matrix that applies m first and then n.
func (m matrix) mul(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[1]*n[2], m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2], m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4], m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

type point struct{ x, y float64 }

func (m matrix) apply(p point) point {
	return point{m[0]*p.x + m[2]*p.y + m[4], m[1]*p.x + m[3]*p.y + m[5]}
}

// path is a list of closed or open polygons; curves are flattened.
type path [][]point

func (p *path) move(a point) { *p = append(*p, []point{a}) }

func (p *path) line(a point) {
	last := len(*p) - 1
	(*p)[last] = append((*p)[last], a)
}

func (p *path) cubic(b, c, d point) {
	sub := (*p)[len(*p)-1]
	a := sub[len(sub)-1]
	const steps = 12
	for i := 1; i <= steps; i++ {
		t := float64(i) / steps
		u := 1 - t
		f := [4]float64{u * u * u, 3 * u * u * t, 3 * u * t * t, t * t * t}
		p.line(point{f[0]*a.x + f[1]*b.x + f[2]*c.x + f[3]*d.x, f[0]*a.y + f[1]*b.y + f[2]*c.y + f[3]*d.y})
	}
}

func (p path) transform(m matrix) path {
	out := make(path, len(p))
	for i, sub := range p {
		for _, a := range sub {
			out[i] = append(out[i], m.apply(a))
		}
	}
	return out
}

// glyphs is a font, ready for drawing.
type glyphs struct {
	font    *sfnt.Font
	buf     sfnt.Buffer
	twoByte bool
	gid     func(code int) (sfnt.GlyphIndex, error)
	width   func(code int) (float64, error) // at size 1
	// squeeze makes each outline as wide as its advance. It is used for
	// Helvetica, which is not embedded and has to be replaced.
	squeeze bool
	cache   map[int]path
}

func (g *glyphs) outline(code int) (path, error) {
	if p, ok := g.cache[code]; ok {
		return p, nil
	}
	id, err := g.gid(code)
	if err != nil {
		return nil, err
	}
	upem := fixed.I(int(g.font.UnitsPerEm()))
	segments, err := g.font.LoadGlyph(&g.buf, id, upem, nil)
	if err != nil {
		return nil, err
	}
	var p path
	at := func(a fixed.Point26_6) point {
		return point{float64(a.X) / float64(upem), -float64(a.Y) / float64(upem)}
	}
	for _, s := range segments {
		switch s.Op {
		case sfnt.SegmentOpMoveTo:
			p.move(at(s.Args[0]))
		case sfnt.SegmentOpLineTo:
			p.line(at(s.Args[0]))
		case sfnt.SegmentOpQuadTo:
			sub := p[len(p)-1]
			a, b, c := sub[len(sub)-1], at(s.Args[0]), at(s.Args[1])
			p.cubic(point{a.x + (b.x-a.x)*2/3, a.y + (b.y-a.y)*2/3}, point{c.x + (b.x-c.x)*2/3, c.y + (b.y-c.y)*2/3}, c)
		default:
			return nil, errors.New("unexpected cubic curve in a TrueType font")
		}
	}
	if g.squeeze {
		w, err := g.width(code)
		if err != nil {
			return nil, err
		}
		a, err := g.font.GlyphAdvance(&g.buf, id, upem, font.HintingNone)
		if err != nil {
			return nil, err
		}
		p = p.transform(matrix{w * float64(upem) / float64(a), 0, 0, 1, 0, 0})
	}
	g.cache[code] = p
	return p, nil
}

// state is the part of the graphics state that q saves.
type state struct {
	ctm          matrix
	fill, stroke color.RGBA
	lineWidth    float64
	lineCap      int
	lineJoin     int
	clip         image.Rectangle
	font         *glyphs
	fontSize     float64
}

type renderer struct {
	doc   *document
	img   *image.RGBA
	fonts map[pdfRef]*glyphs
}

// renderPages draws all pages of a PDF with the given number of pixels per point.
func renderPages(doc *document, scale float64) ([]*image.RGBA, error) {
	r := &renderer{doc: doc, fonts: map[pdfRef]*glyphs{}}
	if doc.root["AcroForm"] != nil {
		// Nothing in the file is drawn with the Helvetica of the form, but
		// viewers use it while somebody types, so it must be valid.
		form, err := doc.dict(doc.root["AcroForm"])
		if err != nil {
			return nil, err
		}
		dr, err := doc.dict(form["DR"])
		if err != nil {
			return nil, err
		}
		if _, err := r.font(dr, "Helv"); err != nil {
			return nil, fmt.Errorf("form font: %w", err)
		}
	}
	var out []*image.RGBA
	for i, page := range doc.pages {
		content, err := r.stream(page["Contents"])
		if err != nil {
			return nil, err
		}
		resources, err := doc.dict(page["Resources"])
		if err != nil {
			return nil, err
		}
		box, err := doc.numbers(page["MediaBox"])
		if err != nil || len(box) != 4 {
			return nil, fmt.Errorf("page %d has the size %v", i+1, page["MediaBox"])
		}
		r.img = image.NewRGBA(image.Rect(0, 0, int(math.Round((box[2]-box[0])*scale)), int(math.Round((box[3]-box[1])*scale))))
		draw.Draw(r.img, r.img.Rect, image.White, image.Point{}, draw.Src)
		s := state{
			ctm:       matrix{scale, 0, 0, -scale, -box[0] * scale, box[3] * scale},
			fill:      color.RGBA{A: 255},
			stroke:    color.RGBA{A: 255},
			lineWidth: 1, clip: r.img.Rect,
		}
		if err := r.run(content, resources, s); err != nil {
			return nil, fmt.Errorf("page %d: %w", i+1, err)
		}
		if err := r.annotations(page, s); err != nil {
			return nil, fmt.Errorf("page %d: %w", i+1, err)
		}
		out = append(out, r.img)
	}
	return out, nil
}

func (r *renderer) annotations(page pdfDict, s state) error {
	annots, err := r.doc.array(page["Annots"])
	if err != nil {
		return err
	}
	for _, o := range annots {
		d, err := r.doc.dict(o)
		if err != nil {
			return err
		}
		switch d["Subtype"] {
		case pdfName("Link"):
			// Without this entry, viewers draw a frame around the link.
			if b, err := r.doc.numbers(d["Border"]); err != nil || len(b) != 3 || b[2] != 0 {
				return fmt.Errorf("a link has the border %v", d["Border"])
			}
		case pdfName("Widget"):
			if err := r.widget(d, s); err != nil {
				return fmt.Errorf("field: %w", err)
			}
		default:
			return fmt.Errorf("annotation %v is not supported", d["Subtype"])
		}
	}
	return nil
}

func (r *renderer) widget(d pdfDict, s state) error {
	if d["AP"] == nil {
		if d["FT"] == pdfName("Sig") {
			return nil // empty signature fields have no appearance
		}
		return errors.New("no appearance")
	}
	ap, err := r.doc.dict(d["AP"])
	if err != nil {
		return err
	}
	ref := ap["N"]
	if states, ok := r.doc.get(ref).(pdfDict); ok {
		as, _ := d["AS"].(pdfName)
		if ref, ok = states[string(as)]; !ok {
			return fmt.Errorf("no appearance for the state %q", as)
		}
	}
	form, err := r.doc.stream(ref)
	if err != nil {
		return err
	}
	if form == nil {
		return errors.New("the appearance is missing")
	}
	content, err := form.content()
	if err != nil {
		return err
	}
	rect, err := r.doc.numbers(d["Rect"])
	if err != nil {
		return err
	}
	box, err := r.doc.numbers(form.pdfDict["BBox"])
	if err != nil {
		return err
	}
	if len(rect) != 4 || len(box) != 4 || box[2] <= box[0] || box[3] <= box[1] {
		return fmt.Errorf("rectangle %v, box %v", rect, box)
	}
	sx, sy := (rect[2]-rect[0])/(box[2]-box[0]), (rect[3]-rect[1])/(box[3]-box[1])
	s.ctm = matrix{sx, 0, 0, sy, rect[0] - box[0]*sx, rect[1] - box[1]*sy}.mul(s.ctm)
	s.clip = s.clip.Intersect(pixels(rectangle(box[0], box[1], box[2]-box[0], box[3]-box[1]).transform(s.ctm)))
	resources, err := r.doc.dict(form.pdfDict["Resources"])
	if err != nil {
		return err
	}
	return r.run(content, resources, s)
}

func rectangle(x, y, w, h float64) path {
	return path{{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}}}
}

// bounds returns the corners of a path.
func bounds(p path) (x0, y0, x1, y1 float64) {
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, sub := range p {
		for _, a := range sub {
			x0, y0, x1, y1 = min(x0, a.x), min(y0, a.y), max(x1, a.x), max(y1, a.y)
		}
	}
	return x0, y0, x1, y1
}

// pixels returns the nearest whole pixels of a clipping rectangle.
func pixels(p path) image.Rectangle {
	x0, y0, x1, y1 := bounds(p)
	return image.Rect(int(math.Round(x0)), int(math.Round(y0)), int(math.Round(x1)), int(math.Round(y1)))
}

// fill draws a path that is already in pixels.
func (r *renderer) fill(p path, c color.RGBA, clip image.Rectangle) {
	x0, y0, x1, y1 := bounds(p)
	if !(x0 < x1 && y0 < y1) {
		return
	}
	box := image.Rect(int(math.Floor(x0)), int(math.Floor(y0)), int(math.Ceil(x1)), int(math.Ceil(y1)))
	visible := box.Intersect(clip)
	if visible.Empty() {
		return
	}
	origin := matrix{1, 0, 0, 1, -float64(box.Min.X), -float64(box.Min.Y)}
	mask := coverage(p.transform(origin), box.Dx(), box.Dy())
	draw.DrawMask(r.img, visible, image.NewUniform(c), image.Point{}, mask, visible.Min.Sub(box.Min), draw.Over)
}

// coverage returns how much of each pixel is inside of a path, which must fit
// into the size. Every edge adds the area to its right within its row, with the
// sign of its direction, so that the sums from left to right are the coverage.
func coverage(p path, w, h int) *image.Alpha {
	stride := w + 2
	area := make([]float64, stride*h)
	for _, sub := range p {
		for i, b := range sub {
			a, sign := sub[(i+len(sub)-1)%len(sub)], 1.0
			if a.y > b.y {
				a, b, sign = b, a, -1
			}
			if a.y == b.y {
				continue
			}
			slope := (b.x - a.x) / (b.y - a.y)
			for y := int(a.y); y < h && float64(y) < b.y; y++ {
				y0, y1 := max(a.y, float64(y)), min(b.y, float64(y+1))
				x0, x1 := a.x+(y0-a.y)*slope, a.x+(y1-a.y)*slope
				if x0 > x1 {
					x0, x1 = x1, x0
				}
				row, height := area[y*stride:(y+1)*stride], sign*(y1-y0)
				for x := max(int(x0), 0); x < w && (float64(x) < x1 || x == int(x0)); x++ {
					// The part of the edge in this column, and its middle.
					part, middle := 1.0, x0
					if x1 > x0 {
						from, to := max(x0, float64(x)), min(x1, float64(x+1))
						part, middle = (to-from)/(x1-x0), (from+to)/2
					}
					right := float64(x+1) - middle
					row[x] += height * part * right
					row[x+1] += height * part * (1 - right)
				}
			}
		}
	}
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := range h {
		sum := 0.0
		for x := range w {
			sum += area[y*stride+x]
			mask.Pix[y*mask.Stride+x] = uint8(math.Round(255 * min(math.Abs(sum), 1)))
		}
	}
	return mask
}

// outline returns the area that a stroked path covers. Corners are round.
func outline(p path, width float64, roundCap bool) path {
	var out path
	disc := func(c point) {
		var d []point
		for i := range 24 {
			sin, cos := math.Sincos(float64(i) * math.Pi / 12)
			d = append(d, point{c.x + cos*width/2, c.y + sin*width/2})
		}
		out = append(out, d)
	}
	for _, sub := range p {
		for i, b := range sub {
			if roundCap || i > 0 && i < len(sub)-1 {
				disc(b)
			}
			if i == 0 {
				continue
			}
			a := sub[i-1]
			n := math.Hypot(b.x-a.x, b.y-a.y)
			if n == 0 {
				continue
			}
			dx, dy := (b.x-a.x)/n*width/2, (b.y-a.y)/n*width/2
			// Same direction as the discs, so that overlaps add up.
			out = append(out, []point{{a.x + dy, a.y - dx}, {b.x + dy, b.y - dx}, {b.x - dy, b.y + dx}, {a.x - dy, a.y + dx}})
		}
	}
	return out
}

// run executes a content stream.
func (r *renderer) run(content []byte, resources pdfDict, s state) error {
	tokens, err := scan(content)
	if err != nil {
		return err
	}
	var (
		stack   []state
		args    []any
		p       path
		corners bool // p has straight lines
		clip    bool
		text    matrix // text matrix
	)
	for _, tok := range tokens {
		op, ok := tok.(operator)
		if !ok {
			args = append(args, tok)
			continue
		}
		want, known := operands[string(op)]
		if !known {
			return fmt.Errorf("operator %s is not supported", op)
		}
		if len(args) != len(want) {
			return fmt.Errorf("operator %s has the operands %v", op, args)
		}
		var n []float64
		var name, str string
		for i, a := range args {
			switch a := a.(type) {
			case float64:
				ok = want[i] == 'n'
				n = append(n, a)
			case pdfName:
				ok = want[i] == '/'
				name = string(a)
			case string:
				ok = want[i] == 's'
				str = a
			}
			if !ok {
				return fmt.Errorf("operator %s has the operands %v", op, args)
			}
		}
		args = nil

		switch op {
		case "q":
			stack = append(stack, s)
		case "Q":
			if len(stack) == 0 {
				return errors.New("operator Q without q")
			}
			s, stack = stack[len(stack)-1], stack[:len(stack)-1]
		case "cm":
			s.ctm = matrix(n).mul(s.ctm)
		case "w":
			s.lineWidth = n[0]
		case "J":
			s.lineCap = int(n[0])
		case "j":
			s.lineJoin = int(n[0])
		case "g":
			s.fill = rgba(n[0], n[0], n[0])
		case "G":
			s.stroke = rgba(n[0], n[0], n[0])
		case "rg":
			s.fill = rgba(n[0], n[1], n[2])
		case "RG":
			s.stroke = rgba(n[0], n[1], n[2])
		case "m":
			p.move(point{n[0], n[1]})
		case "l", "c", "h":
			if len(p) == 0 {
				return fmt.Errorf("operator %s without m", op)
			}
			switch op {
			case "l":
				p.line(point{n[0], n[1]})
				corners = true
			case "c":
				p.cubic(point{n[0], n[1]}, point{n[2], n[3]}, point{n[4], n[5]})
			case "h":
				p.line(p[len(p)-1][0])
			}
		case "re":
			p = append(p, rectangle(n[0], n[1], n[2], n[3])...)
		case "W":
			clip = true
		case "f", "S", "n":
			switch op {
			case "f":
				r.fill(p.transform(s.ctm), s.fill, s.clip)
			case "S":
				if corners && s.lineJoin != 1 || s.lineCap > 1 {
					return fmt.Errorf("line join %d and cap %d are not supported", s.lineJoin, s.lineCap)
				}
				r.fill(outline(p, s.lineWidth, s.lineCap == 1).transform(s.ctm), s.stroke, s.clip)
			}
			if clip {
				if len(p) != 1 || len(p[0]) != 4 || corners {
					return errors.New("only rectangles are supported for clipping")
				}
				s.clip = s.clip.Intersect(pixels(p.transform(s.ctm)))
			}
			p, corners, clip = nil, false, false
		case "Do":
			if err := r.image(resources, name, s); err != nil {
				return fmt.Errorf("image %s: %w", name, err)
			}
		case "BT":
			text = matrix{1, 0, 0, 1, 0, 0}
		case "ET", "BMC", "EMC":
		case "Tf":
			if s.font, err = r.font(resources, name); err != nil {
				return fmt.Errorf("font %s: %w", name, err)
			}
			s.fontSize = n[0]
		case "Td":
			text = matrix{1, 0, 0, 1, n[0], n[1]}.mul(text)
		case "Tm":
			text = matrix(n)
		case "Tj":
			if text, err = r.text(str, text, s); err != nil {
				return err
			}
		}
	}
	if len(stack) > 0 || len(args) > 0 {
		return errors.New("the content ends too early")
	}
	return nil
}

// operands has the types of the operands: n number, / name, s string.
var operands = map[string]string{
	"q": "", "Q": "", "cm": "nnnnnn", "w": "n", "J": "n", "j": "n", "g": "n", "G": "n", "rg": "nnn", "RG": "nnn",
	"m": "nn", "l": "nn", "c": "nnnnnn", "h": "", "re": "nnnn", "W": "", "f": "", "S": "", "n": "", "Do": "/",
	"BT": "", "ET": "", "BMC": "/", "EMC": "", "Tf": "/n", "Td": "nn", "Tm": "nnnnnn", "Tj": "s",
}

func rgba(r, g, b float64) color.RGBA {
	c := func(v float64) uint8 { return uint8(math.Round(255 * min(max(v, 0), 1))) }
	return color.RGBA{c(r), c(g), c(b), 255}
}

func (r *renderer) text(str string, m matrix, s state) (matrix, error) {
	if s.font == nil {
		return m, errors.New("text without a font")
	}
	var codes []int
	if s.font.twoByte {
		if len(str)%2 != 0 {
			return m, fmt.Errorf("text %q has an odd length", str)
		}
		for i := 0; i < len(str); i += 2 {
			codes = append(codes, int(str[i])<<8|int(str[i+1]))
		}
	} else {
		for i := range len(str) {
			codes = append(codes, int(str[i]))
		}
	}
	for _, code := range codes {
		p, err := s.font.outline(code)
		if err != nil {
			return m, fmt.Errorf("character code %d: %w", code, err)
		}
		w, err := s.font.width(code)
		if err != nil {
			return m, fmt.Errorf("character code %d: %w", code, err)
		}
		size := matrix{s.fontSize, 0, 0, s.fontSize, 0, 0}
		r.fill(p.transform(size.mul(m).mul(s.ctm)), s.fill, s.clip)
		m = matrix{1, 0, 0, 1, w * s.fontSize, 0}.mul(m)
	}
	return m, nil
}

// resource looks up a reference, for example to a font, by its name.
func (r *renderer) resource(resources pdfDict, category, name string) (pdfRef, error) {
	d, err := r.doc.dict(resources[category])
	if err != nil {
		return 0, err
	}
	ref, ok := d[name].(pdfRef)
	if !ok {
		return ref, errors.New("not in the resources")
	}
	return ref, nil
}

func (r *renderer) font(resources pdfDict, name string) (*glyphs, error) {
	ref, err := r.resource(resources, "Font", name)
	if err != nil {
		return nil, err
	}
	if g, ok := r.fonts[ref]; ok {
		return g, nil
	}
	d, err := r.doc.dict(ref)
	if err != nil {
		return nil, err
	}
	var g *glyphs
	switch {
	case d["Subtype"] == pdfName("Type0") && d["Encoding"] == pdfName("Identity-H"):
		g, err = r.embeddedFont(d)
	case d["Subtype"] == pdfName("Type1") && d["BaseFont"] == pdfName("Helvetica"):
		g, err = r.helvetica(d)
	default:
		err = fmt.Errorf("not supported: %v", d)
	}
	if err != nil {
		return nil, err
	}
	g.cache = map[int]path{}
	r.fonts[ref] = g
	return g, nil
}

func (r *renderer) stream(o any) ([]byte, error) {
	s, err := r.doc.stream(o)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errors.New("a stream is missing")
	}
	return s.content()
}

func (r *renderer) embeddedFont(d pdfDict) (*glyphs, error) {
	list, err := r.doc.array(d["DescendantFonts"])
	if err != nil || len(list) != 1 {
		return nil, fmt.Errorf("descendant fonts %v: %w", list, err)
	}
	cid, err := r.doc.dict(list[0])
	if err != nil {
		return nil, err
	}
	descriptor, err := r.doc.dict(cid["FontDescriptor"])
	if err != nil {
		return nil, err
	}
	file, err := r.stream(descriptor["FontFile2"])
	if err != nil {
		return nil, err
	}
	f, err := sfnt.Parse(completeFont(file))
	if err != nil {
		return nil, err
	}
	if cid["CIDToGIDMap"] != pdfName("Identity") {
		return nil, fmt.Errorf("the glyph map %v is not supported", cid["CIDToGIDMap"])
	}
	widths, err := r.widths(cid["W"])
	if err != nil {
		return nil, err
	}
	return &glyphs{
		font: f, twoByte: true,
		gid: func(code int) (sfnt.GlyphIndex, error) {
			if code == 0 || code >= f.NumGlyphs() {
				return 0, errors.New("not in the embedded font")
			}
			return sfnt.GlyphIndex(code), nil
		},
		width: func(code int) (float64, error) {
			w, ok := widths[code]
			if !ok {
				return 0, errors.New("no width in the PDF")
			}
			return w / 1000, nil
		},
	}, nil
}

// completeFont adds the tables cmap and post to a TrueType file. Fonts in a PDF
// do not need them, but the sfnt package does.
func completeFont(file []byte) []byte {
	type table struct {
		tag  string
		at   int
		size int
	}
	const added = 2
	count := int(binary.BigEndian.Uint16(file[4:]))
	var tables []table
	for i := range count {
		e := file[12+16*i:]
		at, size := binary.BigEndian.Uint32(e[8:]), binary.BigEndian.Uint32(e[12:])
		tables = append(tables, table{string(e[:4]), int(at) + 16*added, int(size)})
	}
	body := bytes.Clone(file[12+16*count:])
	add := func(tag string, data []byte) {
		tables = append(tables, table{tag, 12 + 16*(count+added) + len(body), len(data)})
		body = append(body, data...)
	}
	// One list of characters in format 6, which is empty.
	add("cmap", []byte{0, 0, 0, 1, 0, 3, 0, 1, 0, 0, 0, 12, 0, 6, 0, 10, 0, 0, 0, 0, 0, 0, 0, 0})
	add("post", append([]byte{0, 3}, make([]byte, 30)...)) // version 3, without names
	slices.SortFunc(tables, func(a, b table) int { return strings.Compare(a.tag, b.tag) })

	out := bytes.Clone(file[:12])
	binary.BigEndian.PutUint16(out[4:], uint16(len(tables)))
	for _, t := range tables {
		out = append(out, t.tag...)
		for _, v := range []int{0, t.at, t.size} {
			out = binary.BigEndian.AppendUint32(out, uint32(v))
		}
	}
	return append(out, body...)
}

// widths reads the W array of a font: c [w1 w2 ...] or first last w.
func (r *renderer) widths(o any) (map[int]float64, error) {
	a, err := r.doc.array(o)
	if err != nil {
		return nil, err
	}
	out := map[int]float64{}
	for len(a) >= 2 {
		first, ok := a[0].(float64)
		if !ok {
			return nil, fmt.Errorf("unexpected %v in the widths", a[0])
		}
		if list, ok := a[1].(pdfArray); ok {
			ws, err := r.doc.numbers(list)
			if err != nil {
				return nil, err
			}
			for i, w := range ws {
				out[int(first)+i] = w
			}
			a = a[2:]
			continue
		}
		if len(a) < 3 {
			break
		}
		n, err := r.doc.numbers(a[1:3])
		if err != nil {
			return nil, err
		}
		for c := int(first); c <= int(n[0]); c++ {
			out[c] = n[1]
		}
		a = a[3:]
	}
	if len(a) > 0 {
		return nil, errors.New("the list of widths ends too early")
	}
	return out, nil
}

// helvetica returns the Go font with the encoding and widths of Helvetica.
func (r *renderer) helvetica(d pdfDict) (*glyphs, error) {
	f, err := sfnt.Parse(goregular.TTF)
	if err != nil {
		return nil, err
	}
	g := &glyphs{font: f, squeeze: true}
	names := map[string]sfnt.GlyphIndex{}
	for i := range f.NumGlyphs() {
		if name, err := f.GlyphName(&g.buf, sfnt.GlyphIndex(i)); err == nil {
			names[name] = sfnt.GlyphIndex(i)
		}
	}
	// Acrobat knows this name, but not the usual Idotaccent.
	if names["Idot"], err = f.GlyphIndex(&g.buf, 'İ'); err != nil {
		return nil, err
	}
	delete(names, "Idotaccent")
	enc, err := r.doc.dict(d["Encoding"])
	if err != nil {
		return nil, err
	}
	if enc["BaseEncoding"] != pdfName("WinAnsiEncoding") {
		return nil, fmt.Errorf("encoding %v is not supported", enc)
	}
	differences, err := r.doc.array(enc["Differences"])
	if err != nil {
		return nil, err
	}
	named := map[int]string{}
	code := 0
	for _, o := range differences {
		switch o := o.(type) {
		case float64:
			code = int(o)
		case pdfName:
			named[code] = string(o)
			code++
		default:
			return nil, fmt.Errorf("unexpected %v in the encoding", o)
		}
	}
	g.gid = func(code int) (sfnt.GlyphIndex, error) {
		if name, ok := named[code]; ok {
			if id, ok := names[name]; ok {
				return id, nil
			}
			return 0, fmt.Errorf("unknown glyph name %q", name)
		}
		if code < 32 {
			return 0, errors.New("not in the encoding")
		}
		id, err := f.GlyphIndex(&g.buf, charmap.Windows1252.DecodeByte(byte(code)))
		if err == nil && id == 0 {
			err = errors.New("not in the font")
		}
		return id, err
	}
	// Acrobat needs the widths, although the standard makes them optional for
	// Helvetica.
	widths, err := r.doc.numbers(d["Widths"])
	if err != nil {
		return nil, err
	}
	if d["FirstChar"] != 0.0 || d["LastChar"] != 255.0 || len(widths) != 256 || d["FontDescriptor"] == nil {
		return nil, errors.New("Helvetica has no widths")
	}
	g.width = func(code int) (float64, error) {
		if widths[code] <= 0 {
			return 0, errors.New("no width in the PDF")
		}
		return widths[code] / 1000, nil
	}
	return g, nil
}

func (r *renderer) image(resources pdfDict, name string, s state) error {
	ref, err := r.resource(resources, "XObject", name)
	if err != nil {
		return err
	}
	src, err := r.pixels(ref)
	if err != nil {
		return err
	}
	// An image fills the unit square, with its first row at the top.
	b := src.Bounds()
	m := matrix{1 / float64(b.Dx()), 0, 0, -1 / float64(b.Dy()), 0, 1}.mul(s.ctm)
	dst := r.img.SubImage(s.clip).(*image.RGBA)
	xdraw.CatmullRom.Transform(dst, f64.Aff3{m[0], m[2], m[4], m[1], m[3], m[5]}, src, b, draw.Over, nil)
	return nil
}

func (r *renderer) pixels(o any) (*image.NRGBA, error) {
	sd, err := r.doc.stream(o)
	if err != nil {
		return nil, err
	}
	if sd == nil {
		return nil, errors.New("missing")
	}
	d := sd.pdfDict
	w, _ := d["Width"].(float64)
	h, _ := d["Height"].(float64)
	if w < 1 || h < 1 || d["BitsPerComponent"] != 8.0 || d["Mask"] != nil || d["Decode"] != nil {
		return nil, fmt.Errorf("not supported: %v", d)
	}
	out := image.NewNRGBA(image.Rect(0, 0, int(w), int(h)))
	if d["Filter"] == pdfName("DCTDecode") {
		img, err := jpeg.Decode(bytes.NewReader(sd.raw))
		if err != nil {
			return nil, err
		}
		draw.Draw(out, out.Rect, img, img.Bounds().Min, draw.Src)
	} else if err := r.samples(out, sd); err != nil {
		return nil, err
	}
	if d["SMask"] != nil {
		mask, err := r.pixels(d["SMask"])
		if err != nil {
			return nil, fmt.Errorf("mask: %w", err)
		}
		if mask.Rect != out.Rect {
			return nil, errors.New("the mask has another size")
		}
		for i := 3; i < len(out.Pix); i += 4 {
			out.Pix[i] = mask.Pix[i-1]
		}
	}
	return out, nil
}

func (r *renderer) samples(out *image.NRGBA, sd *pdfStream) error {
	content, err := sd.content()
	if err != nil {
		return err
	}
	n := map[any]int{pdfName("DeviceGray"): 1, pdfName("DeviceRGB"): 3}
	var palette []byte
	size := 0
	if cs, ok := sd.pdfDict["ColorSpace"].(pdfArray); ok {
		if len(cs) != 4 || cs[0] != pdfName("Indexed") || cs[1] != pdfName("DeviceRGB") {
			return fmt.Errorf("color space %v is not supported", cs)
		}
		if palette, err = r.stream(cs[3]); err != nil {
			return err
		}
		size = 1
	} else if name, ok := sd.pdfDict["ColorSpace"].(pdfName); ok {
		size = n[name]
	}
	count := out.Rect.Dx() * out.Rect.Dy()
	if size == 0 || len(content) != size*count {
		return fmt.Errorf("%d bytes for %v", len(content), sd.pdfDict)
	}
	for i := range count {
		v := content[i*size : (i+1)*size]
		if palette != nil {
			at := 3 * int(v[0])
			if at+3 > len(palette) {
				return errors.New("color outside of the palette")
			}
			v = palette[at : at+3]
		}
		if len(v) == 1 {
			v = []byte{v[0], v[0], v[0]}
		}
		copy(out.Pix[4*i:], []byte{v[0], v[1], v[2], 255})
	}
	return nil
}

// scan splits a content stream into tokens.
func scan(b []byte) ([]any, error) {
	l := &lexer{b: b}
	var out []any
	for {
		tok, err := l.next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, tok)
	}
}
