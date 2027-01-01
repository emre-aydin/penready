// Package pdf writes a laid out document as a PDF file with form fields.
package pdf

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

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
	f := &file{}
	f.root = f.reserve()
	tree := f.reserve()
	resources := f.reserve() // the same for all pages
	d := &drawer{
		file: f, height: doc.Height,
		fonts: map[*fonts.Face]*embedded{}, images: map[*layout.Image]picture{}, targets: map[string]target{},
		fieldFace: set.Field(),
	}
	for range doc.Pages {
		d.pages = append(d.pages, f.reserve())
	}
	anchorFace, err := set.Find([]string{fonts.DefaultFamily}, false, false)
	if err != nil {
		return err
	}

	pages := make([]dict, len(doc.Pages))
	for i, ops := range doc.Pages {
		d.content.Reset()
		d.transparent = false
		for _, op := range ops {
			if err := d.draw(i+1, op); err != nil {
				return fmt.Errorf("pdf: %w", err)
			}
			if op.Kind == layout.OpField && op.Field.Anchor != "" {
				// E-signature platforms search the text of the page for this
				// string. It is there, but too small and too white to be seen.
				d.text(layout.Op{X: op.X, Y: op.Y + op.H - 1, Text: op.Field.Anchor, Face: anchorFace, Size: 1,
					Color: css.Color{R: 255, G: 255, B: 255}})
			}
		}
		pages[i] = dict{
			"Type": "/Page", "Parent": tree.String(), "MediaBox": array(numbers(0, 0, doc.Width, doc.Height)),
			"Resources": resources.String(), "Contents": f.compressed(dict{}, d.content.Bytes()).String(),
		}
		if d.transparent {
			// Mix the colors in RGB, also for printing.
			pages[i]["Group"] = dict{"Type": "/Group", "S": "/Transparency", "CS": "/DeviceRGB"}.String()
		}
	}

	catalog := dict{"Type": "/Catalog", "Pages": tree.String()}
	if doc.Lang != "" {
		catalog["Lang"] = text(doc.Lang)
	}
	if err := d.interactive(catalog, pages); err != nil {
		return err
	}
	f.set(f.root, catalog.String())
	kids := make([]string, len(pages))
	for i, page := range pages {
		f.set(d.pages[i], page.String())
		kids[i] = d.pages[i].String()
	}
	f.set(tree, dict{"Type": "/Pages", "Kids": array(kids...), "Count": strconv.Itoa(len(kids))}.String())
	if err := d.setResources(resources); err != nil {
		return fmt.Errorf("pdf: %w", err)
	}

	now := literal(time.Now().UTC().Format("D:20060102150405Z"))
	info := dict{"Producer": "(penready)", "Creator": "(penready)", "CreationDate": now, "ModDate": now}
	if doc.Title != "" {
		info["Title"] = text(doc.Title)
	}
	f.info = f.add(info.String())
	return f.writeTo(w)
}

// setResources writes the fonts and the list of fonts and images.
func (d *drawer) setResources(r ref) error {
	fontNames, imageNames := dict{}, dict{}
	for _, e := range d.fontList {
		if err := d.embed(e); err != nil {
			return fmt.Errorf("font %q: %w", e.face.Family, err)
		}
		fontNames[e.face.ID] = e.String()
	}
	for _, p := range d.images {
		imageNames[p.name] = p.String()
	}
	d.set(r, dict{"Font": fontNames.String(), "XObject": imageNames.String()}.String())
	return nil
}

// interactive adds what is not drawn: links and form fields.
func (d *drawer) interactive(catalog dict, pages []dict) error {
	annots := map[int][]string{}
	for _, l := range d.links {
		y := d.height - l.Y
		a := dict{
			"Type": "/Annot", "Subtype": "/Link", "Border": "[0 0 0]", "Rect": array(numbers(l.X, y-l.H, l.X+l.W, y)),
		}
		if id, ok := strings.CutPrefix(l.Ref, "#"); ok {
			t, ok := d.targets[id]
			if !ok {
				return fmt.Errorf("pdf: the link target %q is missing", id)
			}
			a["Dest"] = array(d.pages[t.page-1].String(), "/XYZ", numbers(0, d.height-t.y), "null")
		} else {
			a["A"] = dict{"S": "/URI", "URI": literal(l.Ref)}.String()
		}
		// The PDF standard requires annotations to be objects of their own.
		annots[l.page] = append(annots[l.page], d.add(a.String()).String())
	}
	var fields map[int][]string
	if len(d.fields) > 0 {
		var err error
		if catalog["AcroForm"], fields, err = addFields(d.file, d.pages, d.height, d.fields, func() *embedded { return d.font(d.fieldFace) }); err != nil {
			return err
		}
	}
	for i, page := range pages {
		if all := slices.Concat(annots[i+1], fields[i+1]); len(all) > 0 {
			page["Annots"] = array(all...)
		}
		if len(fields[i+1]) > 0 {
			page["Tabs"] = "/R" // tab order: rows, then columns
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

// picture is an image in the file.
type picture struct {
	ref
	name        string
	transparent bool
}

type drawer struct {
	*file
	height      float64 // of a page
	pages       []ref
	content     bytes.Buffer // of the current page
	transparent bool         // the current page has transparent images
	fonts       map[*fonts.Face]*embedded
	fontList    []*embedded // in the order of their first use
	images      map[*layout.Image]picture
	links       []link
	targets     map[string]target
	fields      []placed
	fieldFace   *fonts.Face // draws the values of form fields
}

// printf adds a line to the content of the page.
func (d *drawer) printf(format string, args ...any) {
	fmt.Fprintf(&d.content, format+"\n", args...)
}

func (d *drawer) text(op layout.Op) {
	if op.Text == "" {
		return
	}
	e := d.font(op.Face)
	d.printf("%s rg BT %s %s Tf %s Td %s Tj ET",
		rgb(op.Color), name(op.Face.ID), numbers(op.Size), numbers(op.X, d.height-op.Y), e.encode(op.Text))
}

// font returns the embedded font for a face, and adds it on first use.
func (d *drawer) font(face *fonts.Face) *embedded {
	e, ok := d.fonts[face]
	if !ok {
		e = &embedded{ref: d.reserve(), face: face, codes: map[rune]int{}}
		d.fonts[face] = e
		d.fontList = append(d.fontList, e)
	}
	return e
}

// circle returns the path of a circle, made of four curves.
func circle(x, y, r float64) string {
	k := r * 0.5523
	return numbers(x+r, y) + " m " +
		numbers(x+r, y+k, x+k, y+r, x, y+r) + " c " + numbers(x-k, y+r, x-r, y+k, x-r, y) + " c " +
		numbers(x-r, y-k, x-k, y-r, x, y-r) + " c " + numbers(x+k, y-r, x+r, y-k, x+r, y) + " c h"
}

// draw draws one operation. Each sets all colors and sizes that it uses.
func (d *drawer) draw(page int, op layout.Op) error {
	y := d.height - op.Y // PDF pages start at the bottom
	switch op.Kind {
	case layout.OpRect:
		d.printf("%s rg %s re f", rgb(op.Color), numbers(op.X, y-op.H, op.W, op.H))
	case layout.OpText:
		d.text(op)
	case layout.OpCircle:
		if op.Outline {
			d.printf("%s RG %s w %s S", rgb(op.Color), numbers(op.H), circle(op.X, y, op.W))
		} else {
			d.printf("%s rg %s f", rgb(op.Color), circle(op.X, y, op.W))
		}
	case layout.OpArrow:
		d.printf("%s rg %s m %s l %s l h f", rgb(op.Color),
			numbers(op.X, y), numbers(op.X+op.W, y), numbers(op.X+op.W/2, y-op.H))
	case layout.OpImage:
		if op.W <= 0 || op.H <= 0 {
			return nil
		}
		p, ok := d.images[op.Image]
		if !ok {
			r, transparent, err := d.addImage(op.Image)
			if err != nil {
				return err
			}
			p = picture{r, fmt.Sprintf("i%d", len(d.images)+1), transparent}
			d.images[op.Image] = p
		}
		d.transparent = d.transparent || p.transparent
		m := orientations[op.Image.Orientation]
		d.printf("q %s cm %s Do Q", numbers(m[0]*op.W, m[1]*op.H, m[2]*op.W, m[3]*op.H,
			op.X+m[4]*op.W, y-op.H+m[5]*op.H), name(p.name))
	case layout.OpLink:
		d.links = append(d.links, link{op, page})
	case layout.OpTarget:
		d.targets[op.Ref] = target{page, op.Y}
	case layout.OpField:
		d.fields = append(d.fields, placed{op.Field, page, op.X, op.Y, op.W, op.H})
	}
	return nil
}
