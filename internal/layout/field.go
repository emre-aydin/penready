package layout

import (
	"math"

	"github.com/emre-aydin/penready/internal/css"
)

const arrowWidth = 12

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
			w = math.Max(w, e.textWidth(face, size, o.Label))
		}
		return w*1.05 + arrowWidth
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
		e.ops = append(e.ops, Op{Kind: OpArrow, X: x + w - border[right].Width - 9, Y: y + h/2 - 1.5, W: 5.5, H: 3.2, Color: s.Color})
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
