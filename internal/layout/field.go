package layout

import (
	"bytes"
	"math"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/fonts"
)

const (
	arrowWidth  = 12 // room for the arrow of a drop-down list
	arrowOffset = 9  // from the left end of the arrow to the edge of the field
)

// fieldWidth returns the preferred content width of a form control.
func (e *engine) fieldWidth(b *box) float64 {
	f, size := b.field, b.style.FontSize
	switch f.Type {
	case FieldText:
		return float64(f.cols) * size * 0.55
	case FieldSelect:
		w := 0.0
		face := e.face(b.style)
		for _, o := range f.Options {
			w = math.Max(w, e.textWidth(face, size, o.Label)*1.05)
			// The field itself uses Helvetica.
			label, err := fonts.EncodeHelvetica(o.Label)
			if err != nil {
				e.problems.add("field %q: %v", f.Name, err)
			}
			w = math.Max(w, fonts.HelveticaWidth(label, size))
		}
		return w + arrowWidth
	default: // the others get their size from CSS
		return 0
	}
}

func (e *engine) layoutField(b *box, x, y, w float64) float64 {
	f, s := b.field, b.style
	face := e.face(s)
	line := lineHeight(s, face)
	content := 0.0
	switch {
	case f.Multiline:
		content = float64(f.rows) * line
	case f.Type == FieldText || f.Type == FieldSelect:
		content = line
	}
	extra := e.edgesY(b)
	h := content + extra
	if !s.Height.Auto {
		h = math.Max(h, e.boxSize(s, s.Height, 0, extra))
		if f.Type == FieldCheckbox || f.Type == FieldRadio || f.Type == FieldSignature || f.Multiline {
			h = e.boxSize(s, s.Height, 0, extra)
		}
	}
	if !s.MinHeight.Auto {
		h = math.Max(h, e.boxSize(s, s.MinHeight, 0, extra))
	}
	if (f.Type == FieldText || f.Type == FieldSelect) && !f.Multiline && math.IsNaN(e.baseline) {
		e.baseline = y + (h-(face.Ascent+face.Descent)*s.FontSize)/2 + face.Ascent*s.FontSize
	}

	border := e.borderOf(b)
	if f.Type == FieldRadio {
		// Draw a circle in place of the box.
		deco := &e.ops[len(e.ops)-1]
		deco.Color, deco.border = css.Transparent, [4]Border{}
		r := math.Min(w, h) / 2
		if !s.Background.Transparent {
			e.ops = append(e.ops, Op{Kind: OpCircle, X: x + w/2, Y: y + h/2, W: r, Color: s.Background})
		}
		if bw := border[top].Width; bw > 0 {
			e.ops = append(e.ops, Op{Kind: OpCircle, X: x + w/2, Y: y + h/2, W: r - bw/2, H: bw,
				Color: border[top].Color, Outline: true})
		}
	}
	if f.Type == FieldSelect {
		e.ops = append(e.ops, Op{Kind: OpArrow, X: x + w - border[right].Width - arrowOffset, Y: y + h/2 - 1.5, W: 5.5, H: 3.2, Color: s.Color})
	}
	op := Op{
		Kind: OpField, X: x + border[left].Width, Y: y + border[top].Width,
		W: w - border[left].Width - border[right].Width, H: h - border[top].Width - border[bottom].Width, Field: f,
	}
	if op.W < 1 || op.H < 1 {
		e.problems.add("field %q has no size", f.Name)
	}
	e.ops = append(e.ops, op)
	return y + h - e.edge(b, bottom)
}

// checkValues reports values that would be cut off at the edge of their field.
func checkValues(doc *Document, p *problems) {
	const tolerance = 0.01
	for _, ops := range doc.Pages {
		for _, op := range ops {
			f := op.Field
			if op.Kind != OpField || f.Type != FieldText && f.Type != FieldSelect {
				continue
			}
			shown := f.Value
			room := op.W - 2*fonts.FieldPadding
			if f.Type == FieldSelect {
				room = op.W - fonts.FieldPadding - arrowOffset
				for _, o := range f.Options {
					if o.Value == f.Value {
						shown = o.Label
					}
				}
			}
			lines, err := fonts.FieldLines(shown, f.Multiline, f.FontSize, op.W)
			if err != nil {
				p.add("field %q: %v", f.Name, err)
				continue
			}
			// Empty lines at the end do not matter.
			for len(lines) > 0 && len(bytes.TrimSpace(lines[len(lines)-1])) == 0 {
				lines = lines[:len(lines)-1]
			}
			width := 0.0
			for _, ln := range lines {
				width = math.Max(width, fonts.HelveticaWidth(bytes.TrimRight(ln, " "), f.FontSize))
			}
			if width > room+tolerance {
				p.add("the value of field %q does not fit: it is %.1fpt wide, but the field has room for %.1fpt",
					f.Name, width, math.Max(0, room))
			}
			if !f.Multiline || len(lines) == 0 {
				continue
			}
			// Fields are drawn up to 1pt from their lower edge.
			free := op.H - 1 - fonts.FieldPadding - f.FontSize*(fonts.FieldAscent+fonts.FieldDescent)
			fit := 0
			if free >= -tolerance {
				fit = 1 + int((free+tolerance)/(f.FontSize*fonts.FieldLead))
			}
			if len(lines) > fit {
				p.add("the value of field %q does not fit: it has more lines (%d) than the field has room for (%d)",
					f.Name, len(lines), fit)
			}
		}
	}
}
