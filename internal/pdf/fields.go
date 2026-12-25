package pdf

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode/utf16"

	"codeberg.org/go-pdf/fpdf"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
	"golang.org/x/text/encoding/charmap"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/layout"
)

// Field flags of ISO 32000, 12.7.
const (
	flagReadOnly  = 1 << 0
	flagRequired  = 1 << 1
	flagMultiline = 1 << 12
	flagPassword  = 1 << 13
	flagNoOff     = 1 << 14
	flagRadio     = 1 << 15
	flagCombo     = 1 << 17
)

// Form fields use the standard font Helvetica, because viewers need all of its
// characters while somebody types. Its usual encoding covers Western Europe;
// the unused codes below 32 are assigned to more Latin letters.
var extraGlyphs = []struct {
	r    rune
	name string
}{
	{'Ğ', "Gbreve"}, {'ğ', "gbreve"}, {'İ', "Idotaccent"}, {'ı', "dotlessi"}, {'Ş', "Scedilla"}, {'ş', "scedilla"},
	{'Ą', "Aogonek"}, {'ą', "aogonek"}, {'Ć', "Cacute"}, {'ć', "cacute"}, {'Ę', "Eogonek"}, {'ę', "eogonek"},
	{'Ł', "Lslash"}, {'ł', "lslash"}, {'Ń', "Nacute"}, {'ń', "nacute"}, {'Ś', "Sacute"}, {'ś', "sacute"},
	{'Ź', "Zacute"}, {'ź', "zacute"}, {'Ż', "Zdotaccent"}, {'ż', "zdotaccent"}, {'Č', "Ccaron"}, {'č', "ccaron"},
	{'Ě', "Ecaron"}, {'ě', "ecaron"}, {'Ř', "Rcaron"}, {'ř', "rcaron"},
}

var extraCodes = func() map[rune]byte {
	m := map[rune]byte{}
	code := byte(1)
	for _, g := range extraGlyphs {
		for code == '\t' || code == '\n' || code == '\r' {
			code++
		}
		m[g.r] = code
		code++
	}
	return m
}()

func encode(s string) ([]byte, error) {
	var out []byte
	for _, r := range s {
		if c, ok := extraCodes[r]; ok {
			out = append(out, c)
			continue
		}
		c, ok := charmap.Windows1252.EncodeRune(r)
		if !ok || r < 32 && r != '\n' {
			return nil, fmt.Errorf("character %q (U+%04X) is not supported in form fields", r, r)
		}
		out = append(out, c)
	}
	return out, nil
}

// text returns a PDF text string.
func text(s string) types.Object {
	ascii := true
	for _, r := range s {
		if r < 32 || r > 126 {
			ascii = false
		}
	}
	if ascii {
		if e, err := types.Escape(s); err == nil {
			return types.StringLiteral(*e)
		}
	}
	b := []byte{0xFE, 0xFF}
	for _, u := range utf16.Encode([]rune(s)) {
		b = append(b, byte(u>>8), byte(u))
	}
	return types.NewHexLiteral(b)
}

func rgb(c css.Color) string {
	return fmt.Sprintf("%.3f %.3f %.3f", float64(c.R)/255, float64(c.G)/255, float64(c.B)/255)
}

type form struct {
	ctx     *model.Context
	metrics *fpdf.Fpdf // for the widths of Helvetica
	font    types.IndirectRef
	dingbat types.IndirectRef
	pageH   float64
	fields  types.Array
	radios  map[string]types.Dict
}

// finish adds the form fields to a PDF file and writes it to w.
func finish(w io.Writer, file []byte, pageH float64, fields []placed) error {
	c := context.Background()
	ctx, err := api.ReadContext(c, bytes.NewReader(file), model.NewStatelessConfiguration())
	if err != nil {
		return fmt.Errorf("pdf: %w", err)
	}
	if err := ctx.EnsurePageCount(); err != nil {
		return fmt.Errorf("pdf: %w", err)
	}
	if err := fixAnnotations(c, ctx); err != nil {
		return fmt.Errorf("pdf: %w", err)
	}
	if len(fields) > 0 {
		if err := addFields(c, ctx, pageH, fields); err != nil {
			return err
		}
	}
	if err := api.WriteContext(c, ctx, w); err != nil {
		return fmt.Errorf("pdf: %w", err)
	}
	return nil
}

// fixAnnotations turns the links of a page into indirect objects, as required
// by the PDF standard. fpdf writes them directly into the page.
func fixAnnotations(c context.Context, ctx *model.Context) error {
	for i := 1; i <= ctx.PageCount; i++ {
		page, _, _, err := ctx.PageDict(c, i, false)
		if err != nil {
			return err
		}
		old, ok := page.Find("Annots")
		if !ok {
			continue
		}
		annots, err := ctx.DereferenceArray(old)
		if err != nil {
			return err
		}
		for j, a := range annots {
			if d, ok := a.(types.Dict); ok {
				ref, err := ctx.IndRefForNewObject(d)
				if err != nil {
					return err
				}
				annots[j] = *ref
			}
		}
		page["Annots"] = annots
	}
	return nil
}

func addFields(c context.Context, ctx *model.Context, pageH float64, fields []placed) error {
	f := &form{ctx: ctx, pageH: pageH, radios: map[string]types.Dict{}, metrics: fpdf.New("P", "pt", "A4", "")}

	differences := types.Array{}
	next := byte(0)
	for _, g := range extraGlyphs {
		if code := extraCodes[g.r]; code != next {
			differences = append(differences, types.Integer(code))
			next = code
		}
		differences = append(differences, types.Name(g.name))
		next++
	}
	font, err := ctx.IndRefForNewObject(types.Dict{
		"Type": types.Name("Font"), "Subtype": types.Name("Type1"), "BaseFont": types.Name("Helvetica"),
		"Encoding": types.Dict{
			"Type": types.Name("Encoding"), "BaseEncoding": types.Name("WinAnsiEncoding"), "Differences": differences,
		},
	})
	if err != nil {
		return err
	}
	dingbat, err := ctx.IndRefForNewObject(types.Dict{
		"Type": types.Name("Font"), "Subtype": types.Name("Type1"), "BaseFont": types.Name("ZapfDingbats"),
	})
	if err != nil {
		return err
	}
	f.font, f.dingbat = *font, *dingbat

	for _, fd := range fields {
		if err := f.add(c, fd); err != nil {
			return fmt.Errorf("field %q: %w", fd.Name, err)
		}
	}
	root, err := ctx.Catalog()
	if err != nil {
		return err
	}
	// SigFlags is left out: it is optional, and some tools take it as a sign
	// that the document has already been signed.
	acro := types.Dict{
		"Fields": f.fields,
		"DA":     types.StringLiteral("/Helv 10 Tf 0 g"),
		"DR":     types.Dict{"Font": types.Dict{"Helv": f.font, "ZaDb": f.dingbat}},
	}
	root["AcroForm"] = acro
	return nil
}

func (f *form) stream(w, h float64, content string) (types.Object, error) {
	sd, err := f.ctx.NewStreamDictForBuf([]byte(content))
	if err != nil {
		return nil, err
	}
	sd.InsertName("Type", "XObject")
	sd.InsertName("Subtype", "Form")
	sd.Insert("BBox", types.Array{types.Integer(0), types.Integer(0), types.Float(w), types.Float(h)})
	sd.Insert("Resources", types.Dict{"Font": types.Dict{"Helv": f.font}})
	if err := sd.Encode(); err != nil {
		return nil, err
	}
	ref, err := f.ctx.IndRefForNewObject(*sd)
	if err != nil {
		return nil, err
	}
	return *ref, nil
}

func (f *form) add(c context.Context, fd placed) error {
	page, pageRef, _, err := f.ctx.PageDict(c, fd.page, false)
	if err != nil {
		return err
	}
	y := f.pageH - fd.y - fd.h
	d := types.Dict{
		"Type": types.Name("Annot"), "Subtype": types.Name("Widget"), "F": types.Integer(4), "P": *pageRef,
		"Rect": types.Array{types.Float(fd.x), types.Float(y), types.Float(fd.x + fd.w), types.Float(y + fd.h)},
	}
	flags := 0
	if fd.ReadOnly {
		flags |= flagReadOnly
	}
	if fd.Required {
		flags |= flagRequired
	}
	field := d // the dictionary with the field properties
	switch fd.Type {
	case layout.FieldText, layout.FieldSelect:
		flags, err = f.textField(d, fd, flags)
	case layout.FieldCheckbox:
		d["FT"] = types.Name("Btn")
		err = f.button(d, d, fd)
	case layout.FieldRadio:
		flags |= flagRadio | flagNoOff
		group, ok := f.radios[fd.Name]
		if !ok {
			group = types.Dict{"FT": types.Name("Btn"), "Kids": types.Array{}, "V": types.Name("Off")}
			f.radios[fd.Name] = group
		}
		field = group
		err = f.button(d, group, fd)
	case layout.FieldSignature:
		d["FT"] = types.Name("Sig")
	}
	if err != nil {
		return err
	}
	label := fd.Label
	if fd.Type == layout.FieldRadio {
		if label != "" {
			d["TU"] = text(label)
		}
		label = ""
		if old, ok := field["Ff"].(types.Integer); ok {
			flags |= old.Value()
		}
	}
	field["T"] = text(fd.Name)
	if label != "" {
		field["TU"] = text(label)
	}
	if flags != 0 {
		field["Ff"] = types.Integer(flags)
	}

	ref, err := f.ctx.IndRefForNewObject(d)
	if err != nil {
		return err
	}
	if fd.Type == layout.FieldRadio {
		kids := field["Kids"].(types.Array)
		var parent types.Object
		if len(kids) == 0 {
			p, err := f.ctx.IndRefForNewObject(field)
			if err != nil {
				return err
			}
			parent = *p
			f.fields = append(f.fields, *p)
		} else {
			first, err := f.ctx.DereferenceDict(kids[0])
			if err != nil {
				return err
			}
			parent = first["Parent"]
		}
		d["Parent"] = parent
		field["Kids"] = append(kids, *ref)
	} else {
		f.fields = append(f.fields, *ref)
	}

	annots := types.Array{}
	if old, ok := page.Find("Annots"); ok {
		if annots, err = f.ctx.DereferenceArray(old); err != nil {
			return err
		}
	}
	page["Annots"] = append(annots, *ref)
	page["Tabs"] = types.Name("R") // tab order: rows, then columns
	return nil
}

func (f *form) textField(d types.Dict, fd placed, flags int) (int, error) {
	d["FT"] = types.Name("Tx")
	shown := fd.Value
	if fd.Type == layout.FieldSelect {
		d["FT"] = types.Name("Ch")
		flags |= flagCombo
		options := types.Array{}
		for _, o := range fd.Options {
			if _, err := encode(o.Label); err != nil {
				return 0, err
			}
			options = append(options, types.Array{text(o.Value), text(o.Label)})
			if o.Value == fd.Value {
				shown = o.Label
			}
		}
		d["Opt"] = options
	}
	if fd.Multiline {
		flags |= flagMultiline
	}
	if fd.Password {
		flags |= flagPassword
	}
	if fd.MaxLength > 0 {
		d["MaxLen"] = types.Integer(fd.MaxLength)
		if n := len([]rune(fd.Value)); n > fd.MaxLength {
			return 0, fmt.Errorf("the value has %d characters, more than maxlength=%d", n, fd.MaxLength)
		}
	}
	if fd.Value != "" {
		d["V"] = text(fd.Value)
		d["DV"] = text(fd.Value)
	}
	quad := map[string]int{"center": 1, "right": 2}[fd.Align]
	if quad != 0 {
		d["Q"] = types.Integer(quad)
	}
	style := fmt.Sprintf("/Helv %.2f Tf %s rg", fd.FontSize, rgb(fd.Color))
	d["DA"] = types.StringLiteral(style)

	var content strings.Builder
	content.WriteString(fmt.Sprintf("/Tx BMC q 1 1 %.2f %.2f re W n BT %s ", fd.w-2, fd.h-2, style))
	lines, err := f.wrap(shown, fd)
	if err != nil {
		return 0, err
	}
	size := fd.FontSize
	lead := size * 1.156
	y := (fd.h-size)/2 + size*0.22
	if fd.Multiline {
		y = fd.h - 2 - size*0.93
	}
	for _, ln := range lines {
		x := 2.0
		if quad != 0 {
			x = (fd.w - f.width(ln, size)) * float64(quad) / 2
			if quad == 2 {
				x -= 2
			}
		}
		content.WriteString(fmt.Sprintf("1 0 0 1 %.2f %.2f Tm <%X> Tj ", x, y, ln))
		y -= lead
	}
	ap, err := f.stream(fd.w, fd.h, content.String()+"ET Q EMC")
	if err != nil {
		return 0, err
	}
	d["AP"] = types.Dict{"N": ap}
	return flags, nil
}

// width returns the width of encoded text in Helvetica.
func (f *form) width(b []byte, size float64) float64 {
	b = bytes.Clone(b)
	for i, c := range b {
		if c < 32 {
			b[i] = 'n' // close enough for the extra letters
		}
	}
	f.metrics.SetFont("Helvetica", "", size)
	return f.metrics.GetStringWidth(string(b))
}

func (f *form) wrap(s string, fd placed) ([][]byte, error) {
	enc, err := encode(s)
	if err != nil || len(enc) == 0 {
		return nil, err
	}
	if !fd.Multiline {
		return [][]byte{enc}, nil
	}
	var lines [][]byte
	for par := range bytes.SplitSeq(enc, []byte("\n")) {
		var cur []byte
		for i, word := range bytes.Split(par, []byte(" ")) {
			next := word
			if i > 0 {
				next = append(append(bytes.Clone(cur), ' '), word...)
			}
			if i > 0 && f.width(next, fd.FontSize) > fd.w-4 {
				lines = append(lines, cur)
				next = word
			}
			cur = next
		}
		lines = append(lines, cur)
	}
	return lines, nil
}

// button sets the appearance of a check box or radio button. The value goes to
// field, which for radio buttons is the dictionary of the group.
func (f *form) button(d, field types.Dict, fd placed) error {
	w, h := fd.w, fd.h
	var on, symbol string
	color := rgb(fd.Color)
	if fd.Type == layout.FieldRadio {
		symbol = "l"
		r := math.Min(w, h) * 0.27
		k := r * 0.5523
		cx, cy := w/2, h/2
		on = fmt.Sprintf("q %s rg %.3f %.3f m %.3f %.3f %.3f %.3f %.3f %.3f c %.3f %.3f %.3f %.3f %.3f %.3f c "+
			"%.3f %.3f %.3f %.3f %.3f %.3f c %.3f %.3f %.3f %.3f %.3f %.3f c f Q", color,
			cx+r, cy, cx+r, cy+k, cx+k, cy+r, cx, cy+r, cx-k, cy+r, cx-r, cy+k, cx-r, cy,
			cx-r, cy-k, cx-k, cy-r, cx, cy-r, cx+k, cy-r, cx+r, cy-k, cx+r, cy)
	} else {
		symbol = "4"
		on = fmt.Sprintf("q %s RG %.3f w 1 J 1 j %.3f %.3f m %.3f %.3f l %.3f %.3f l S Q", color,
			math.Min(w, h)*0.14, w*0.2, h*0.5, w*0.42, h*0.25, w*0.82, h*0.78)
	}
	onRef, err := f.stream(w, h, on)
	if err != nil {
		return err
	}
	offRef, err := f.stream(w, h, "q Q")
	if err != nil {
		return err
	}
	state := types.Name(fd.Value)
	if fd.Type == layout.FieldCheckbox {
		// Apple's PDFKit loses the tick when it saves a check box whose "on"
		// state has another name. The value goes to Opt instead.
		state = "Yes"
		if fd.Value != "on" {
			field["Opt"] = types.Array{text(fd.Value)}
		}
	}
	d["AP"] = types.Dict{"N": types.Dict{string(state): onRef, "Off": offRef}}
	d["MK"] = types.Dict{"CA": types.StringLiteral(symbol)}
	d["DA"] = types.StringLiteral("/ZaDb 0 Tf " + color + " rg")
	d["AS"] = types.Name("Off")
	if fd.Type == layout.FieldCheckbox {
		field["V"] = types.Name("Off")
	}
	if fd.Checked {
		d["AS"] = state
		field["V"] = state
	}
	return nil
}
