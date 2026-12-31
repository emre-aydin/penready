// Package pdf writes a laid out document as a PDF file with form fields.
package pdf

import (
	"bytes"
	"fmt"
	"io"
	"slices"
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

	d := &drawer{Fpdf: f, fonts: map[string]bool{}, images: map[*layout.Image]string{}, targets: map[string]target{}}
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
	out, err := parse(buf.Bytes())
	if err != nil {
		return fmt.Errorf("pdf: %w", err)
	}
	if err := d.interactive(out, doc); err != nil {
		return err
	}
	return out.writeTo(w)
}

// interactive adds what is not drawn: the language, links and form fields.
func (d *drawer) interactive(out *file, doc *layout.Document) error {
	if doc.Lang != "" {
		// fpdf does not escape the language.
		if err := out.extend(out.root, "Catalog", dict{"Lang": text(doc.Lang)}); err != nil {
			return fmt.Errorf("pdf: %w", err)
		}
	}
	// fpdf writes links directly into the page, but the PDF standard requires
	// annotations to be objects of their own.
	annots := map[int][]string{}
	for _, l := range d.links {
		y := doc.Height - l.Y
		a := dict{
			"Type": "/Annot", "Subtype": "/Link", "Border": "[0 0 0]", "Rect": numbers(l.X, y-l.H, l.X+l.W, y),
		}
		if id, ok := strings.CutPrefix(l.Ref, "#"); ok {
			t, ok := d.targets[id]
			if !ok {
				return fmt.Errorf("pdf: the link target %q is missing", id)
			}
			a["Dest"] = fmt.Sprintf("[%s /XYZ 0 %.2f null]", page(t.page), doc.Height-t.y)
		} else {
			a["A"] = dict{"S": "/URI", "URI": literal(l.Ref)}.String()
		}
		annots[l.page] = append(annots[l.page], out.add(a.String()).String())
	}
	var fields map[int][]string
	if len(d.fields) > 0 {
		var err error
		if fields, err = addFields(out, doc.Height, d.fields); err != nil {
			return err
		}
	}
	for n := 1; n <= len(doc.Pages); n++ {
		all := slices.Concat(annots[n], fields[n])
		if len(all) == 0 {
			continue
		}
		entries := dict{"Annots": array(all...)}
		if len(fields[n]) > 0 {
			entries["Tabs"] = "/R" // tab order: rows, then columns
		}
		if err := out.extend(page(n), "Page", entries); err != nil {
			return fmt.Errorf("pdf: %w", err)
		}
	}
	return nil
}

// link is a link on a page.
type link struct {
	layout.Op
	page int // from 1
}

// target is a position that links lead to.
type target struct {
	page int // from 1
	y    float64
}

type drawer struct {
	*fpdf.Fpdf
	fonts   map[string]bool
	images  map[*layout.Image]string
	links   []link
	targets map[string]target
	fields  []placed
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
		d.links = append(d.links, link{op, page})
	case layout.OpTarget:
		d.targets[op.Ref] = target{page, op.Y}
	case layout.OpField:
		d.fields = append(d.fields, placed{op.Field, page, op.X, op.Y, op.W, op.H})
	}
}
