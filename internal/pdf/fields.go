package pdf

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"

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
// the unused codes below 32 are assigned to more Latin letters. Acrobat knows İ
// only as Idot, not as Idotaccent.
var extraGlyphs = []struct {
	r    rune
	name string
	like byte // a letter with the same width in Helvetica
}{
	{'Ğ', "Gbreve", 'G'}, {'ğ', "gbreve", 'g'}, {'İ', "Idot", 'I'}, {'ı', "dotlessi", 'I'}, {'Ş', "Scedilla", 'S'}, {'ş', "scedilla", 's'},
	{'Ą', "Aogonek", 'A'}, {'ą', "aogonek", 'a'}, {'Ć', "Cacute", 'C'}, {'ć', "cacute", 'c'}, {'Ę', "Eogonek", 'E'}, {'ę', "eogonek", 'e'},
	{'Ł', "Lslash", 'L'}, {'ł', "lslash", 'l'}, {'Ń', "Nacute", 'N'}, {'ń', "nacute", 'n'}, {'Ś', "Sacute", 'S'}, {'ś', "sacute", 's'},
	{'Ź', "Zacute", 'Z'}, {'ź', "zacute", 'z'}, {'Ż', "Zdotaccent", 'Z'}, {'ż', "zdotaccent", 'z'}, {'Č', "Ccaron", 'C'}, {'č', "ccaron", 'c'},
	{'Ě', "Ecaron", 'E'}, {'ě', "ecaron", 'e'}, {'Ř', "Rcaron", 'R'}, {'ř', "rcaron", 'r'},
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

// helvetica has the width of each code at size 1000, or 0 if it is not used.
var helvetica = func() (widths [256]float64) {
	copy(widths[32:], []float64{ // 16 characters per line, in the order of Windows-1252
		278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
		556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
		1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
		667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
		333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
		556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584, 350,
		556, 350, 222, 556, 333, 1000, 556, 556, 333, 1000, 667, 333, 1000, 350, 611, 350,
		350, 222, 222, 333, 333, 350, 556, 1000, 333, 1000, 500, 333, 944, 350, 500, 667,
		278, 333, 556, 556, 556, 556, 260, 556, 333, 737, 370, 556, 584, 333, 737, 333,
		400, 584, 333, 333, 333, 556, 537, 278, 333, 333, 365, 556, 834, 834, 834, 611,
		667, 667, 667, 667, 667, 667, 1000, 722, 667, 667, 667, 667, 278, 278, 278, 278,
		722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611,
		556, 556, 556, 556, 556, 556, 889, 500, 556, 556, 556, 556, 278, 278, 278, 278,
		556, 556, 556, 556, 556, 556, 556, 584, 611, 556, 556, 556, 556, 500, 556, 500,
	})
	for _, g := range extraGlyphs {
		widths[extraCodes[g.r]] = widths[g.like]
	}
	return widths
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

func rgb(c css.Color) string {
	return fmt.Sprintf("%.3f %.3f %.3f", float64(c.R)/255, float64(c.G)/255, float64(c.B)/255)
}

type form struct {
	*file
	pages  []ref
	font   ref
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
func addFields(file *file, pages []ref, pageH float64, fields []placed) (acroForm string, annots map[int][]string, err error) {
	f := &form{
		file: file, pages: pages, pageH: pageH,
		radios: map[string]*radioGroup{}, annots: map[int][]string{},
	}

	var differences []string
	next := byte(0)
	for _, g := range extraGlyphs {
		if code := extraCodes[g.r]; code != next {
			differences = append(differences, strconv.Itoa(int(code)))
			next = code
		}
		differences = append(differences, name(g.name))
		next++
	}
	descriptor := f.add(dict{
		"Type": "/FontDescriptor", "FontName": "/Helvetica", "Flags": "32", "FontBBox": "[-166 -225 1000 931]",
		"ItalicAngle": "0", "Ascent": "718", "Descent": "-207", "CapHeight": "718", "StemV": "88",
	}.String())
	// Without widths, Acrobat draws the extra letters on top of each other.
	f.font = f.add(dict{
		"FirstChar": "0", "LastChar": "255", "Widths": array(numbers(helvetica[:]...)), "FontDescriptor": descriptor.String(),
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

// appearance adds the drawing of a field with the given size.
func (f *form) appearance(w, h float64, content string) string {
	return f.stream(dict{
		"Type": "/XObject", "Subtype": "/Form", "BBox": array(numbers(0, 0, w, h)),
		"Resources": dict{"Font": dict{"Helv": f.font.String()}.String()}.String(),
	}, []byte(content)).String()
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
			if _, err := encode(o.Label); err != nil {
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
		d["Q"] = strconv.Itoa(quad)
	}
	style := fmt.Sprintf("/Helv %.2f Tf %s rg", fd.FontSize, rgb(fd.Color))
	d["DA"] = literal(style)

	var content strings.Builder
	fmt.Fprintf(&content, "/Tx BMC q 1 1 %.2f %.2f re W n BT %s ", fd.w-2, fd.h-2, style)
	lines, err := wrap(shown, fd)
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
			x = (fd.w - width(ln, size)) * float64(quad) / 2
			if quad == 2 {
				x -= 2
			}
		}
		fmt.Fprintf(&content, "1 0 0 1 %.2f %.2f Tm <%X> Tj ", x, y, ln)
		y -= lead
	}
	d["AP"] = dict{"N": f.appearance(fd.w, fd.h, content.String()+"ET Q EMC")}.String()
	return flags, nil
}

// width returns the width of encoded text in Helvetica.
func width(b []byte, size float64) (w float64) {
	for _, c := range b {
		w += helvetica[c]
	}
	return w * size / 1000
}

func wrap(s string, fd placed) ([][]byte, error) {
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
			if i > 0 && width(next, fd.FontSize) > fd.w-4 {
				lines = append(lines, cur)
				next = word
			}
			cur = next
		}
		lines = append(lines, cur)
	}
	return lines, nil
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
	d["AP"] = dict{"N": dict{state: f.appearance(w, h, on), "Off": f.appearance(w, h, "q Q")}.String()}.String()
	d["MK"] = dict{"CA": literal(symbol)}.String()
	d["DA"] = literal("/ZaDb 0 Tf " + color + " rg")
	d["AS"] = "/Off"
	if fd.Checked {
		d["AS"] = name(state)
		field["V"] = name(state)
	}
}
