package pdf

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/fonts"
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

func rgb(c css.Color) string {
	return fmt.Sprintf("%.3f %.3f %.3f", float64(c.R)/255, float64(c.G)/255, float64(c.B)/255)
}

type form struct {
	*file
	pages  []ref
	font   ref              // Helvetica, for typing
	value  func() *embedded // draws the values in the file
	pageH  float64
	fields []string // references
	radios map[string]*radioGroup
	annots map[int][]string // references for each page
}

// radioGroup is the field that a group of radio buttons belongs to.
type radioGroup struct {
	ref
	dict
	flags int
	kids  []string // references
}

// addFields adds form fields to a file. It returns the form and the references
// of the annotations for each page.
func addFields(file *file, pages []ref, pageH float64, fields []placed, value func() *embedded) (acroForm string, annots map[int][]string, err error) {
	f := &form{
		file: file, pages: pages, pageH: pageH, value: value,
		radios: map[string]*radioGroup{}, annots: map[int][]string{},
	}

	var differences []string
	next := byte(0)
	for _, g := range fonts.HelveticaExtras {
		if code := g.Code; code != next {
			differences = append(differences, strconv.Itoa(int(code)))
			next = code
		}
		differences = append(differences, name(g.Name))
		next++
	}
	descriptor := f.add(dict{
		"Type": "/FontDescriptor", "FontName": "/Helvetica", "Flags": "32", "FontBBox": "[-166 -225 1000 931]",
		"ItalicAngle": "0", "Ascent": "718", "Descent": "-207", "CapHeight": "718", "StemV": "88",
	}.String())
	// Without widths, Acrobat draws the extra letters on top of each other.
	f.font = f.add(dict{
		"FirstChar": "0", "LastChar": "255", "Widths": array(numbers(fonts.HelveticaWidths[:]...)), "FontDescriptor": descriptor.String(),
		"Type": "/Font", "Subtype": "/Type1", "BaseFont": "/Helvetica",
		"Encoding": dict{
			"Type": "/Encoding", "BaseEncoding": "/WinAnsiEncoding", "Differences": array(differences...),
		}.String(),
	}.String())
	dingbat := f.add(dict{"Type": "/Font", "Subtype": "/Type1", "BaseFont": "/ZapfDingbats"}.String())

	for _, fd := range fields {
		if err := f.addField(fd); err != nil {
			return "", nil, fmt.Errorf("field %q: %w", fd.Name, err)
		}
	}
	for _, g := range f.radios {
		g.dict["Ff"] = strconv.Itoa(g.flags)
		g.dict["Kids"] = array(g.kids...)
		f.set(g.ref, g.dict.String())
	}
	// SigFlags is left out: it is optional, and some tools take it as a sign
	// that the document has already been signed.
	return dict{
		"Fields": array(f.fields...),
		"DA":     literal("/Helv 10 Tf 0 g"),
		"DR":     dict{"Font": dict{"Helv": f.font.String(), "ZaDb": dingbat.String()}.String()}.String(),
	}.String(), f.annots, nil
}

// appearance adds the drawing of a field with the given size. font is the font
// it uses, or nil.
func (f *form) appearance(w, h float64, content string, font *embedded) string {
	d := dict{"Type": "/XObject", "Subtype": "/Form", "BBox": array(numbers(0, 0, w, h))}
	if font != nil {
		d["Resources"] = dict{"Font": dict{font.face.ID: font.String()}.String()}.String()
	}
	return f.stream(d, []byte(content)).String()
}

func (f *form) addField(fd placed) error {
	y := f.pageH - fd.y - fd.h
	d := dict{
		"Type": "/Annot", "Subtype": "/Widget", "F": "4", "P": f.pages[fd.page-1].String(),
		"Rect": array(numbers(fd.x, y, fd.x+fd.w, y+fd.h)),
	}
	if fd.Label != "" {
		d["TU"] = text(fd.Label)
	}
	flags := 0
	if fd.ReadOnly {
		flags |= flagReadOnly
	}
	if fd.Required {
		flags |= flagRequired
	}

	if fd.Type == layout.FieldRadio {
		group, ok := f.radios[fd.Name]
		if !ok {
			group = &radioGroup{
				ref:   f.reserve(), // written after the last button
				dict:  dict{"FT": "/Btn", "T": text(fd.Name), "V": "/Off"},
				flags: flagRadio | flagNoOff,
			}
			f.radios[fd.Name] = group
			f.fields = append(f.fields, group.ref.String())
		}
		group.flags |= flags
		d["Parent"] = group.ref.String()
		f.button(d, group.dict, fd)
		widget := f.add(d.String()).String()
		group.kids = append(group.kids, widget)
		f.annots[fd.page] = append(f.annots[fd.page], widget)
		return nil
	}

	d["T"] = text(fd.Name)
	switch fd.Type {
	case layout.FieldText, layout.FieldSelect:
		more, err := f.textField(d, fd)
		if err != nil {
			return err
		}
		flags |= more
	case layout.FieldCheckbox:
		d["FT"] = "/Btn"
		f.button(d, d, fd)
	case layout.FieldSignature:
		d["FT"] = "/Sig"
	}
	if flags != 0 {
		d["Ff"] = strconv.Itoa(flags)
	}
	widget := f.add(d.String()).String()
	f.fields = append(f.fields, widget)
	f.annots[fd.page] = append(f.annots[fd.page], widget)
	return nil
}

// textField sets the entries of a text field or select, and returns its flags.
func (f *form) textField(d dict, fd placed) (flags int, err error) {
	d["FT"] = "/Tx"
	shown := fd.Value
	if fd.Type == layout.FieldSelect {
		d["FT"] = "/Ch"
		flags |= flagCombo
		var options []string
		for _, o := range fd.Options {
			if _, err := fonts.EncodeHelvetica(o.Label); err != nil {
				return 0, err
			}
			options = append(options, array(text(o.Value), text(o.Label)))
			if o.Value == fd.Value {
				shown = o.Label
			}
		}
		d["Opt"] = array(options...)
	}
	if fd.Multiline {
		flags |= flagMultiline
	}
	if fd.Password {
		flags |= flagPassword
	}
	if fd.MaxLength > 0 {
		d["MaxLen"] = strconv.Itoa(fd.MaxLength)
	}
	if fd.Value != "" {
		d["V"] = text(fd.Value)
		d["DV"] = text(fd.Value)
	}
	quad := map[string]int{"center": 1, "right": 2}[fd.Align]
	if quad != 0 {
		d["Q"] = strconv.Itoa(quad)
	}
	d["DA"] = literal(fmt.Sprintf("/Helv %.2f Tf %s rg", fd.FontSize, rgb(fd.Color)))

	// The value is drawn with an embedded font that has the widths of
	// Helvetica. With the Helvetica of the viewer, DocuSign and Poppler leave
	// out İ, because their replacement fonts do not know the name Idot.
	font := f.value()
	var content strings.Builder
	fmt.Fprintf(&content, "/Tx BMC q 1 1 %.2f %.2f re W n BT %s %.2f Tf %s rg ",
		fd.w-2, fd.h-2, name(font.face.ID), fd.FontSize, rgb(fd.Color))
	lines, err := fonts.FieldLines(shown, fd.Multiline, fd.FontSize, fd.w)
	if err != nil {
		return 0, err
	}
	size := fd.FontSize
	lead := size * fonts.FieldLead
	y := (fd.h-size)/2 + size*0.22
	if fd.Multiline {
		y = fd.h - fonts.FieldPadding - size*fonts.FieldAscent
	}
	for _, ln := range lines {
		x := float64(fonts.FieldPadding)
		if quad != 0 {
			x = (fd.w - fonts.HelveticaWidth(ln, size)) * float64(quad) / 2
			if quad == 2 {
				x -= fonts.FieldPadding
			}
		}
		fmt.Fprintf(&content, "1 0 0 1 %.2f %.2f Tm %s Tj ", x, y, font.encode(fonts.DecodeHelvetica(ln)))
		y -= lead
	}
	d["AP"] = dict{"N": f.appearance(fd.w, fd.h, content.String()+"ET Q EMC", font)}.String()
	return flags, nil
}

// button sets the appearance of a checkbox or radio button. The value goes to
// field, which for radio buttons is the dictionary of the group.
func (f *form) button(d, field dict, fd placed) {
	w, h := fd.w, fd.h
	var on, symbol string
	color := rgb(fd.Color)
	if fd.Type == layout.FieldRadio {
		symbol = "l"
		r := math.Min(w, h) * 0.27
		on = fmt.Sprintf("q %s rg %s f Q", color, circle(w/2, h/2, r))
	} else {
		symbol = "4"
		on = fmt.Sprintf("q %s RG %.3f w 1 J 1 j %.3f %.3f m %.3f %.3f l %.3f %.3f l S Q", color,
			math.Min(w, h)*0.14, w*0.2, h*0.5, w*0.42, h*0.25, w*0.82, h*0.78)
	}
	state := fd.Value
	if fd.Type == layout.FieldCheckbox {
		// Apple's PDFKit loses the tick when it saves a checkbox whose "on"
		// state has another name. The value goes to Opt instead.
		state = "Yes"
		if fd.Value != "on" {
			field["Opt"] = array(text(fd.Value))
		}
		field["V"] = "/Off"
	}
	d["AP"] = dict{"N": dict{state: f.appearance(w, h, on, nil), "Off": f.appearance(w, h, "q Q", nil)}.String()}.String()
	d["MK"] = dict{"CA": literal(symbol)}.String()
	d["DA"] = literal("/ZaDb 0 Tf " + color + " rg")
	d["AS"] = "/Off"
	if fd.Checked {
		d["AS"] = name(state)
		field["V"] = name(state)
	}
}
