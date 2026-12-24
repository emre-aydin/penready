// Package pdf writes a laid out document as a PDF file with form fields.
package pdf

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"codeberg.org/go-pdf/fpdf"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/fonts"
	"github.com/emre-aydin/penready/internal/layout"
)

// placed is a form field with its position on a page.
type placed struct {
	*layout.Field
	page       int // from 1
	x, y, w, h float64
}

// Write writes doc to w.
func Write(w io.Writer, doc *layout.Document, set *fonts.Set) error {
	f := fpdf.NewCustom(&fpdf.InitType{
		OrientationStr: "P", UnitStr: "pt", Size: fpdf.SizeType{Wd: doc.Width, Ht: doc.Height},
	})
	f.SetMargins(0, 0, 0)
	f.SetAutoPageBreak(false, 0)
	f.SetTitle(doc.Title, true)
	f.SetCreator("penready", true)
	if doc.Lang != "" {
		f.SetLang(doc.Lang)
	}

	d := &drawer{Fpdf: f, fonts: map[string]bool{}, images: map[*layout.Image]string{}, links: map[string]int{}}
	anchorFace, err := set.Find([]string{fonts.DefaultFamily}, false, false)
	if err != nil {
		return err
	}
	for i, ops := range doc.Pages {
		f.AddPage()
		for _, op := range ops {
			d.draw(i+1, op)
			if op.Kind == layout.OpField && op.Field.Anchor != "" {
				if _, err := anchorFace.Width(op.Field.Anchor); err != nil {
					return fmt.Errorf("data-anchor of %q: %w", op.Field.Name, err)
				}
				// E-signature platforms search the text of the page for this
				// string. It is there, but too small and too white to be seen.
				d.text(layout.Op{X: op.X, Y: op.Y + op.H - 1, Text: op.Field.Anchor, Face: anchorFace, Size: 1,
					Color: css.Color{R: 255, G: 255, B: 255}})
			}
		}
	}
	var buf bytes.Buffer
	if err := f.Output(&buf); err != nil {
		return fmt.Errorf("pdf: %w", err)
	}
	return finish(w, buf.Bytes(), doc.Height, d.fields)
}

type drawer struct {
	*fpdf.Fpdf
	fonts  map[string]bool
	images map[*layout.Image]string
	links  map[string]int
	fields []placed
}

func (d *drawer) linkID(name string) int {
	id, ok := d.links[name]
	if !ok {
		id = d.AddLink()
		d.links[name] = id
	}
	return id
}

func (d *drawer) text(op layout.Op) {
	if !d.fonts[op.Face.ID] {
		d.fonts[op.Face.ID] = true
		d.AddUTF8FontFromBytes(op.Face.ID, "", bytes.Clone(op.Face.Data))
	}
	d.SetFont(op.Face.ID, "", op.Size)
	d.SetTextColor(int(op.Color.R), int(op.Color.G), int(op.Color.B))
	d.Text(op.X, op.Y, op.Text)
}

func (d *drawer) draw(page int, op layout.Op) {
	r, g, b := int(op.Color.R), int(op.Color.G), int(op.Color.B)
	switch op.Kind {
	case layout.OpRect:
		d.SetFillColor(r, g, b)
		d.Rect(op.X, op.Y, op.W, op.H, "F")
	case layout.OpText:
		d.text(op)
	case layout.OpCircle:
		if op.Outline {
			d.SetDrawColor(r, g, b)
			d.SetLineWidth(op.H)
			d.Circle(op.X, op.Y, op.W, "D")
		} else {
			d.SetFillColor(r, g, b)
			d.Circle(op.X, op.Y, op.W, "F")
		}
	case layout.OpArrow:
		d.SetFillColor(r, g, b)
		d.Polygon([]fpdf.PointType{{X: op.X, Y: op.Y}, {X: op.X + op.W, Y: op.Y}, {X: op.X + op.W/2, Y: op.Y + op.H}}, "F")
	case layout.OpImage:
		opt := fpdf.ImageOptions{ImageType: op.Image.Format}
		name, ok := d.images[op.Image]
		if !ok {
			name = fmt.Sprintf("img%d", len(d.images)+1)
			d.images[op.Image] = name
			d.RegisterImageOptionsReader(name, opt, bytes.NewReader(op.Image.Data))
		}
		if op.W > 0 && op.H > 0 {
			d.ImageOptions(name, op.X, op.Y, op.W, op.H, false, opt, 0, "")
		}
	case layout.OpLink:
		if id, ok := strings.CutPrefix(op.Ref, "#"); ok {
			d.Link(op.X, op.Y, op.W, op.H, d.linkID(id))
		} else {
			d.LinkString(op.X, op.Y, op.W, op.H, op.Ref)
		}
	case layout.OpTarget:
		d.SetLink(d.linkID(op.Ref), op.Y, page)
	case layout.OpField:
		d.fields = append(d.fields, placed{op.Field, page, op.X, op.Y, op.W, op.H})
	}
}
