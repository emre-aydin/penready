package layout

import (
	"math"
	"strings"
	"unicode"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/fonts"
)

// piece is a part of a line: a run of text in one style, or an inline box.
type piece struct {
	text  string
	style *Style
	face  *fonts.Face
	href  string
	atom  *box
	id    string // target of links; no content
	w     float64
	bg    css.Color // of the inline elements around the text

	space bool // collapsible space
	brk   bool // forced line break
	split bool // the line may break after this piece
}

type line struct {
	pieces []piece
	w      float64
	last   bool // last line of a paragraph, not justified
}

func (e *engine) transform(s *Style, text string) string {
	switch s.Transform {
	case "uppercase":
		if strings.HasPrefix(e.lang, "tr") || strings.HasPrefix(e.lang, "az") {
			return strings.ToUpperSpecial(unicode.TurkishCase, text)
		}
		return strings.ToUpper(text)
	case "lowercase":
		if strings.HasPrefix(e.lang, "tr") || strings.HasPrefix(e.lang, "az") {
			return strings.ToLowerSpecial(unicode.TurkishCase, text)
		}
		return strings.ToLower(text)
	}
	return text
}

func isSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' }

// pieces flattens inline boxes. Runs of white space become one space piece.
func (e *engine) pieces(boxes []*box) []piece {
	var out []piece
	var walk func(b *box, bg css.Color)
	walk = func(b *box, bg css.Color) {
		if b.id != "" && b.kind == kindInline {
			out = append(out, piece{id: b.id, style: b.style})
		}
		switch b.kind {
		case kindText:
			from := len(out)
			e.textPieces(b, &out)
			for i := range out[from:] {
				out[from+i].bg = bg
			}
		case kindBreak:
			out = append(out, piece{brk: true, style: b.style, face: e.face(b.style)})
		case kindInline:
			// Backgrounds are not inherited, but they lie behind the
			// contents of an element, also behind nested elements.
			if !b.style.Background.Transparent {
				bg = b.style.Background
			}
			for _, c := range b.children {
				walk(c, bg)
			}
		default:
			out = append(out, piece{atom: b, style: b.style, href: b.href})
		}
	}
	for _, b := range boxes {
		walk(b, css.Transparent)
	}
	return out
}

func (e *engine) textPieces(b *box, out *[]piece) {
	text := b.text
	switch b.counter {
	case "page":
		text = e.pageNumber
	case "pages":
		text = e.pageCount
	}
	if text == "" {
		return
	}
	if b.counter != "" && text == "?" {
		e.problems.add("page numbers can only be used in a data-page-header or data-page-footer")
	}
	s := b.style
	face := e.face(s)
	add := func(t string, split bool) {
		t = e.transform(s, t)
		*out = append(*out, piece{text: t, style: s, face: face, href: b.href, w: e.textWidth(face, s.FontSize, t), split: split})
	}
	pre := s.WhiteSpace == "pre"
	keepBreaks := pre || s.WhiteSpace == "pre-line"
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\u00ad", "")
	if pre {
		text = strings.TrimSuffix(strings.ReplaceAll(text, "\t", "    "), "\n")
	}
	start := 0
	flush := func(end int, split bool) {
		if end > start {
			add(text[start:end], split)
		}
	}
	for i, r := range text {
		switch {
		case r == '\n' && keepBreaks:
			flush(i, false)
			*out = append(*out, piece{brk: true, style: s, face: face})
			start = i + 1
		case isSpace(r) && !pre:
			flush(i, false)
			start = i + 1
			if s.WhiteSpace == "nowrap" {
				*out = append(*out, piece{text: " ", style: s, face: face, href: b.href, w: e.textWidth(face, s.FontSize, " "), space: true, split: false})
			} else {
				*out = append(*out, piece{text: " ", style: s, face: face, href: b.href, w: e.textWidth(face, s.FontSize, " "), space: true, split: true})
			}
		case (r == '-' || r == '–' || r == '—' || r == '\u200b') && !pre && s.WhiteSpace != "nowrap" && i > start:
			end := i + len(string(r))
			if r == '\u200b' {
				flush(i, true)
			} else {
				flush(end, true)
			}
			start = end
		}
	}
	flush(len(text), false)
}

func (e *engine) atomWidth(b *box, avail float64) float64 {
	return e.width(b, avail, true) + marginX(b.style)
}

func visible(p piece) bool { return p.id == "" }

func (e *engine) breakLines(boxes []*box, w float64) []line {
	var lines []line
	var cur, word []piece
	var curW, wordW float64
	content := false // the current line has content other than spaces

	flush := func(last bool) {
		for len(cur) > 0 && cur[len(cur)-1].space {
			curW -= cur[len(cur)-1].w
			cur = cur[:len(cur)-1]
		}
		lines = append(lines, line{pieces: cur, w: curW, last: last})
		cur, curW, content = nil, 0, false
	}
	endWord := func() {
		if len(word) == 0 {
			return
		}
		if content && curW+wordW > w+eps {
			flush(false)
		}
		for _, p := range word {
			// A word that is wider than the line is broken anywhere.
			for p.text != "" && curW+p.w > w+eps && wordW > w+eps {
				head, tail := e.cut(p, w-curW, !content)
				if head.text != "" {
					cur, curW, content = append(cur, head), curW+head.w, true
				}
				if tail.text == "" {
					p = tail
					break
				}
				flush(false)
				p = tail
			}
			if p.text != "" || p.atom != nil || p.id != "" {
				cur, curW = append(cur, p), curW+p.w
				content = content || visible(p)
			}
		}
		word, wordW = nil, 0
	}
	for _, p := range e.pieces(boxes) {
		switch {
		case p.brk:
			endWord()
			cur = append(cur, piece{style: p.style, face: p.face}) // gives an empty line its height
			flush(true)
		case p.space && p.split:
			endWord()
			if content && !cur[len(cur)-1].space {
				cur, curW = append(cur, p), curW+p.w
			}
		case p.space: // nowrap
			if len(word) == 0 && !content || len(word) > 0 && word[len(word)-1].space {
				continue
			}
			word, wordW = append(word, p), wordW+p.w
		case p.atom != nil:
			if p.style.WhiteSpace != "nowrap" {
				endWord()
			}
			p.w = e.atomWidth(p.atom, w)
			word, wordW = append(word, p), wordW+p.w
			if p.style.WhiteSpace != "nowrap" {
				endWord()
			}
		default:
			word, wordW = append(word, p), wordW+p.w
			if p.split {
				endWord()
			}
		}
	}
	endWord()
	for _, p := range cur {
		if visible(p) && !p.space {
			flush(true)
			break
		}
	}
	if len(lines) > 0 {
		lines[len(lines)-1].last = true
	}
	return lines
}

// cut splits a piece so that the first part fits into w. If force is set, the
// first part has at least one character.
func (e *engine) cut(p piece, w float64, force bool) (head, tail piece) {
	head, tail = p, p
	runes := []rune(p.text)
	used, n := 0.0, 0
	for n < len(runes) {
		rw := e.textWidth(p.face, p.style.FontSize, string(runes[n]))
		if used+rw > w+eps && !(force && n == 0) {
			break
		}
		used += rw
		n++
	}
	head.text, head.w = string(runes[:n]), used
	tail.text = string(runes[n:])
	tail.w = e.textWidth(p.face, p.style.FontSize, tail.text)
	return head, tail
}

func (e *engine) inlineMinMax(boxes []*box) (lo, hi float64) {
	var word, ln, trailing float64
	endWord := func() { lo, word = math.Max(lo, word), 0 }
	for _, p := range e.pieces(boxes) {
		switch {
		case p.brk:
			endWord()
			hi, ln, trailing = math.Max(hi, ln-trailing), 0, 0
		case p.space && p.split:
			endWord()
			if ln > 0 && trailing == 0 {
				ln, trailing = ln+p.w, p.w
			}
		case p.atom != nil:
			endWord()
			m := e.minMax(p.atom)
			mx := marginX(p.style)
			lo = math.Max(lo, m[0]+mx)
			ln, trailing = ln+m[1]+mx, 0
		default:
			word, ln, trailing = word+p.w, ln+p.w, 0
			if p.split {
				endWord()
			}
		}
	}
	endWord()
	return lo, math.Max(hi, ln-trailing)
}

// extent returns how far a piece reaches above and below the baseline of the
// line, and the shift of its own baseline (positive is up).
func (e *engine) extent(p piece, parent *Style) (above, below, shift float64) {
	if p.atom != nil {
		b := p.atom
		m := e.measure(b, p.w-marginX(b.style))
		mt, mb := b.style.Margin[top].Value, b.style.Margin[bottom].Value
		h := m.height + mt + mb
		switch {
		case b.style.VAlign == "middle":
			above = h/2 + parent.FontSize*0.27
		case b.style.VAlign == "baseline" && !math.IsNaN(m.baseline):
			above = m.baseline + mt
		default:
			above = h
		}
		return above, h - above, 0
	}
	size := p.style.FontSize
	lh := lineHeight(p.style, p.face)
	asc, desc := p.face.Ascent*size, p.face.Descent*size
	above = (lh-asc-desc)/2 + asc
	below = lh - above
	switch p.style.VAlign {
	case "super":
		shift = parent.FontSize * 0.35
	case "sub":
		shift = -parent.FontSize * 0.18
	}
	return above + shift, below - shift, shift
}

func (e *engine) placeLines(lines []line, parent *Style, x, y, w float64) float64 {
	strut := piece{style: parent, face: e.face(parent)}
	heights := make([][2]float64, len(lines))
	for i, ln := range lines {
		a, d, _ := e.extent(strut, parent)
		for _, p := range ln.pieces {
			if visible(p) {
				pa, pd, _ := e.extent(p, parent)
				a, d = math.Max(a, pa), math.Max(d, pd)
			}
		}
		heights[i] = [2]float64{a, d}
	}
	for i, ln := range lines {
		a, d := heights[i][0], heights[i][1]
		need := a + d
		// Avoid a single line at the start or end of a page.
		if n := len(lines); n >= 4 && (i == 0 || i == n-2) {
			need += heights[i+1][0] + heights[i+1][1]
		}
		if need > e.pageH && e.paged {
			need = a + d
		}
		y = e.fit(y, need)
		if e.paged && a+d > e.pageH+eps {
			e.problems.add("content is higher than a page: %s", describeLine(ln))
		}
		base := y + a
		if math.IsNaN(e.baseline) {
			e.baseline = base
		}
		e.drawMarker(base)
		e.placeLine(ln, parent, x, base, w)
		y += a + d
	}
	return y
}

func describeLine(ln line) string {
	for _, p := range ln.pieces {
		if p.atom != nil {
			return "<" + p.atom.tag + ">"
		}
	}
	return "text"
}

func (e *engine) drawMarker(base float64) {
	m := e.marker
	if m == nil {
		return
	}
	e.marker = nil
	size := m.style.FontSize
	if m.text == "disc" {
		r := size * 0.17
		e.ops = append(e.ops, Op{Kind: OpCircle, X: m.x - r, Y: base - size*0.28, W: r, Color: m.style.Color})
		return
	}
	f := e.face(m.style)
	w := e.textWidth(f, size, m.text)
	e.ops = append(e.ops, Op{Kind: OpText, X: m.x - w, Y: base, W: w, Text: m.text, Face: f, Size: size, Color: m.style.Color})
}

func (e *engine) placeLine(ln line, parent *Style, x, base, w float64) {
	free := w - ln.w
	stretch := 0.0
	switch parent.Align {
	case "right":
		x += free
	case "center":
		x += free / 2
	case "justify":
		if spaces := countSpaces(ln.pieces); !ln.last && spaces > 0 && free > 0 {
			stretch = free / float64(spaces)
		}
	}
	for i := 0; i < len(ln.pieces); {
		p := ln.pieces[i]
		if p.id != "" {
			e.ops = append(e.ops, Op{Kind: OpTarget, X: x, Y: base - parent.FontSize, Ref: p.id})
			i++
			continue
		}
		if p.atom != nil {
			above, _, _ := e.extent(p, parent)
			s := p.atom.style
			bw := p.w - marginX(s)
			ax, ay := x+s.Margin[left].Value, base-above+s.Margin[top].Value
			end := e.layout(p.atom, ax, ay, bw, 0)
			e.link(p.href, ax, ay, bw, end-ay)
			x += p.w
			i++
			continue
		}
		// Join pieces of the same style, so that the PDF has whole phrases.
		text, tw := "", 0.0
		j := i
		for ; j < len(ln.pieces); j++ {
			q := ln.pieces[j]
			if q.atom != nil || q.id != "" || q.style != p.style || q.href != p.href || q.bg != p.bg {
				break
			}
			if stretch > 0 && j > i && (q.space || ln.pieces[j-1].space) {
				break
			}
			text += q.text
			tw += q.w
		}
		if p.space {
			tw += stretch
		}
		e.drawText(p, parent, text, x, base, tw)
		x += tw
		i = j
	}
}

func countSpaces(pieces []piece) int {
	n := 0
	for _, p := range pieces {
		if p.space {
			n++
		}
	}
	return n
}

func (e *engine) drawText(p piece, parent *Style, text string, x, base, w float64) {
	if text == "" {
		return
	}
	s := p.style
	size := s.FontSize
	_, _, shift := e.extent(p, parent)
	base -= shift
	asc, desc := p.face.Ascent*size, p.face.Descent*size
	if !p.bg.Transparent {
		e.ops = append(e.ops, Op{Kind: OpRect, X: x, Y: base - asc, W: w, H: asc + desc, Color: p.bg})
	}
	e.ops = append(e.ops, Op{Kind: OpText, X: x, Y: base, W: w, Text: text, Face: p.face, Size: size, Color: s.Color})
	line := func(y float64) {
		e.ops = append(e.ops, Op{Kind: OpRect, X: x, Y: y, W: w, H: math.Max(0.4, size*0.055), Color: s.Color})
	}
	if s.Underline {
		line(base + size*0.11)
	}
	if s.Strike {
		line(base - size*0.28)
	}
	e.link(p.href, x, base-asc, w, asc+desc)
}

func (e *engine) link(href string, x, y, w, h float64) {
	if href != "" {
		e.ops = append(e.ops, Op{Kind: OpLink, X: x, Y: y, W: w, H: h, Ref: href})
	}
}
