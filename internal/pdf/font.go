package pdf

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/emre-aydin/penready/internal/fonts"
)

// embedded is a font in the file. Its objects are written at the end, when all
// characters are known.
type embedded struct {
	ref
	face  *fonts.Face
	chars []rune
	codes map[rune]int // counted from 1, the same as the glyph in the subset
}

// encode returns text as a string for this font, with two bytes per character.
func (e *embedded) encode(s string) string {
	var b strings.Builder
	b.WriteByte('<')
	for _, r := range s {
		code, ok := e.codes[r]
		if !ok {
			e.chars = append(e.chars, r)
			code = len(e.chars)
			e.codes[r] = code
		}
		fmt.Fprintf(&b, "%04X", code)
	}
	b.WriteByte('>')
	return b.String()
}

// embed writes the objects of a font.
func (f *file) embed(e *embedded) error {
	data, err := e.face.Subset(e.chars)
	if err != nil {
		return err
	}
	info, err := e.face.Info()
	if err != nil {
		return err
	}
	// Subsets have a tag of six letters before their name, which must differ
	// between subsets of the same font.
	hash := sha256.Sum256(data)
	tag := make([]byte, 6)
	for i := range tag {
		tag[i] = 'A' + hash[i]%26
	}
	base := info.Name
	if base == "" {
		base = e.face.Family
	}
	base = name(string(tag) + "+" + base)

	const fixedPitch, symbolic, italic = 1 << 0, 1 << 2, 1 << 6
	flags := symbolic // the usual choice for fonts with their own codes
	if info.FixedPitch {
		flags |= fixedPitch
	}
	if e.face.Italic {
		flags |= italic
	}
	stem := 80 // the real value is not in the font, and only matters for replacements
	if e.face.Bold {
		stem = 140
	}
	box := info.Bounds
	descriptor := f.add(dict{
		"Type": "/FontDescriptor", "FontName": base, "Flags": fmt.Sprint(flags),
		"FontBBox":    array(numbers(1000*box[0], 1000*box[1], 1000*box[2], 1000*box[3])),
		"ItalicAngle": numbers(info.ItalicAngle), "StemV": fmt.Sprint(stem),
		"Ascent": numbers(1000 * e.face.Ascent), "Descent": numbers(-1000 * e.face.Descent),
		"CapHeight": numbers(1000 * info.CapHeight),
		"FontFile2": f.compressed(dict{"Length1": fmt.Sprint(len(data))}, data).String(),
	}.String())

	widths := make([]float64, len(e.chars))
	for i, r := range e.chars {
		w, err := e.face.Width(string(r))
		if err != nil {
			return err
		}
		widths[i] = 1000 * w
	}
	cid := f.add(dict{
		"Type": "/Font", "Subtype": "/CIDFontType2", "BaseFont": base, "FontDescriptor": descriptor.String(),
		"CIDSystemInfo": dict{"Registry": "(Adobe)", "Ordering": "(Identity)", "Supplement": "0"}.String(),
		"CIDToGIDMap":   "/Identity", "W": array("1", array(numbers(widths...))),
	}.String())
	f.set(e.ref, dict{
		"Type": "/Font", "Subtype": "/Type0", "BaseFont": base, "Encoding": "/Identity-H",
		"DescendantFonts": array(cid.String()), "ToUnicode": f.compressed(dict{}, toUnicode(e.chars)).String(),
	}.String())
	return nil
}

// toUnicode returns the program that tells viewers which characters the codes
// stand for. Without it, text could not be searched or copied, and e-signature
// platforms would not find anchors.
func toUnicode(chars []rune) []byte {
	var b strings.Builder
	b.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
		"/CIDSystemInfo <</Registry (Adobe) /Ordering (UCS) /Supplement 0>> def\n" +
		"/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n" +
		"1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	const most = 100 // in one block
	for from := 0; from < len(chars); from += most {
		block := chars[from:min(from+most, len(chars))]
		fmt.Fprintf(&b, "%d beginbfchar\n", len(block))
		for i, r := range block {
			fmt.Fprintf(&b, "<%04X> <", from+i+1)
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, "%04X", u)
			}
			b.WriteString(">\n")
		}
		b.WriteString("endbfchar\n")
	}
	b.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	return []byte(b.String())
}
