package fonts

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math/bits"
	"slices"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Info describes a face for the PDF. The lengths are per unit of font size.
type Info struct {
	Name        string     // PostScript name, may be empty
	Bounds      [4]float64 // left, bottom, right and top of all characters
	CapHeight   float64
	ItalicAngle float64 // in degrees, negative if the text leans to the right
	FixedPitch  bool
}

// Info returns the description of a face.
func (f *Face) Info() (Info, error) {
	upem := fixed.I(int(f.font.UnitsPerEm()))
	size := func(v fixed.Int26_6) float64 { return float64(v) / float64(upem) }
	m, err := f.font.Metrics(&f.buf, upem, font.HintingNone)
	if err != nil {
		return Info{}, err
	}
	b, err := f.font.Bounds(&f.buf, upem, font.HintingNone)
	if err != nil {
		return Info{}, err
	}
	info := Info{
		Bounds:    [4]float64{size(b.Min.X), -size(b.Max.Y), size(b.Max.X), -size(b.Min.Y)},
		CapHeight: size(m.CapHeight),
	}
	if name, err := f.font.Name(&f.buf, sfnt.NameIDPostScript); err == nil {
		info.Name = name
	}
	if post := f.font.PostTable(); post != nil {
		info.ItalicAngle, info.FixedPitch = post.ItalicAngle, post.IsFixedPitch
	}
	return info, nil
}

// Flags of the parts of a composite glyph.
const (
	partWords    = 1 << 0
	partScale    = 1 << 3
	partMore     = 1 << 5
	partScaleXY  = 1 << 6
	partScale2x2 = 1 << 7
)

var (
	errFont   = errors.New("the font file is damaged")
	bigEndian = binary.BigEndian
)

// Subset returns a TrueType font with only the glyphs of the given characters:
// the glyph 1 is for the first one, and so on. It has the tables that a font in
// a PDF needs, and none to look up characters or names.
func (f *Face) Subset(chars []rune) ([]byte, error) {
	src, err := parseTables(f.Data)
	if err != nil {
		return nil, err
	}

	glyphs := []int{0} // numbers in the original font
	numbers := map[int]int{0: 0}
	add := func(glyph int) int {
		numbers[glyph] = len(glyphs)
		glyphs = append(glyphs, glyph)
		return numbers[glyph]
	}
	for _, r := range chars {
		g, err := f.font.GlyphIndex(&f.buf, r)
		if err != nil {
			return nil, err
		}
		if g == 0 {
			return nil, fmt.Errorf("font %q has no character %q (U+%04X)", f.Family, r, r)
		}
		add(int(g)) // twice, if two characters look the same
	}

	var glyf, loca, hmtx []byte
	for i := 0; i < len(glyphs); i++ {
		loca = bigEndian.AppendUint32(loca, uint32(len(glyf)))
		metric, err := src.metric(glyphs[i])
		if err != nil {
			return nil, err
		}
		hmtx = append(hmtx, metric...)
		outline, err := src.outline(glyphs[i])
		if err != nil {
			return nil, err
		}
		outline = slices.Clone(outline)
		// Composite glyphs consist of others, which are needed, too.
		err = eachPart(outline, func(part []byte) {
			old := int(bigEndian.Uint16(part))
			n, ok := numbers[old]
			if !ok {
				n = add(old)
			}
			bigEndian.PutUint16(part, uint16(n))
		})
		if err != nil {
			return nil, err
		}
		glyf = append(glyf, outline...)
		glyf = append(glyf, make([]byte, -len(glyf)&3)...)
	}
	loca = bigEndian.AppendUint32(loca, uint32(len(glyf)))
	if len(glyphs) > 0xFFFF {
		return nil, fmt.Errorf("font %q: too many different characters", f.Family)
	}

	head, hhea, maxp := slices.Clone(src.head), slices.Clone(src.hhea), slices.Clone(src.maxp)
	bigEndian.PutUint32(head[8:], 0)  // checksum, see below
	bigEndian.PutUint16(head[50:], 1) // loca has 32 bits per glyph
	bigEndian.PutUint16(hhea[34:], uint16(len(glyphs)))
	bigEndian.PutUint16(maxp[4:], uint16(len(glyphs)))
	out := map[string][]byte{
		"head": head, "hhea": hhea, "maxp": maxp, "hmtx": hmtx, "loca": loca, "glyf": glyf,
	}
	for _, tag := range []string{"cvt ", "fpgm", "prep"} { // for hinting
		if t := src.all[tag]; len(t) > 0 {
			out[tag] = t
		}
	}
	return assemble(out), nil
}

// tables are the parts of a TrueType file.
type tables struct {
	all              map[string][]byte
	head, hhea, maxp []byte
}

func parseTables(data []byte) (*tables, error) {
	t := &tables{all: map[string][]byte{}}
	if len(data) < 12 {
		return nil, errFont
	}
	count := int(bigEndian.Uint16(data[4:]))
	if len(data) < 12+16*count {
		return nil, errFont
	}
	for i := range count {
		entry := data[12+16*i:]
		body, err := part(data, int(bigEndian.Uint32(entry[8:])), int(bigEndian.Uint32(entry[12:])))
		if err != nil {
			return nil, err
		}
		t.all[string(entry[:4])] = body
	}
	t.head, t.hhea, t.maxp = t.all["head"], t.all["hhea"], t.all["maxp"]
	if len(t.head) < 54 || len(t.hhea) < 36 || len(t.maxp) < 6 {
		return nil, errFont
	}
	return t, nil
}

// part returns n bytes of b.
func part(b []byte, at, n int) ([]byte, error) {
	if at < 0 || n < 0 || at > len(b) || n > len(b)-at {
		return nil, errFont
	}
	return b[at : at+n], nil
}

// outline returns the entry of a glyph in the table glyf.
func (t *tables) outline(glyph int) ([]byte, error) {
	if glyph >= int(bigEndian.Uint16(t.maxp[4:])) {
		return nil, errFont
	}
	var from, to int
	if bigEndian.Uint16(t.head[50:]) == 0 {
		b, err := part(t.all["loca"], 2*glyph, 4)
		if err != nil {
			return nil, err
		}
		from, to = 2*int(bigEndian.Uint16(b)), 2*int(bigEndian.Uint16(b[2:]))
	} else {
		b, err := part(t.all["loca"], 4*glyph, 8)
		if err != nil {
			return nil, err
		}
		from, to = int(bigEndian.Uint32(b)), int(bigEndian.Uint32(b[4:]))
	}
	return part(t.all["glyf"], from, to-from)
}

// metric returns the advance and the left side bearing of a glyph.
func (t *tables) metric(glyph int) ([]byte, error) {
	hmtx, count := t.all["hmtx"], int(bigEndian.Uint16(t.hhea[34:]))
	if glyph < count {
		return part(hmtx, 4*glyph, 4)
	}
	// The remaining glyphs have the same advance as the last one.
	advance, err := part(hmtx, 4*(count-1), 2)
	if err != nil {
		return nil, err
	}
	bearing, err := part(hmtx, 4*count+2*(glyph-count), 2)
	return slices.Concat(advance, bearing), err
}

// eachPart calls do with the glyph number of each part of a composite glyph.
func eachPart(outline []byte, do func([]byte)) error {
	if len(outline) == 0 {
		return nil // for example a space
	}
	if len(outline) < 10 {
		return errFont
	}
	if int16(bigEndian.Uint16(outline)) >= 0 {
		return nil // a simple glyph
	}
	for at, flags := 10, partMore; flags&partMore != 0; {
		b, err := part(outline, at, 4)
		if err != nil {
			return err
		}
		flags = int(bigEndian.Uint16(b))
		do(b[2:])
		at += 6
		if flags&partWords != 0 {
			at += 2
		}
		switch {
		case flags&partScale != 0:
			at += 2
		case flags&partScaleXY != 0:
			at += 4
		case flags&partScale2x2 != 0:
			at += 8
		}
	}
	return nil
}

// assemble writes a TrueType file.
func assemble(tables map[string][]byte) []byte {
	n := len(tables)
	log := bits.Len(uint(n)) - 1
	out := []byte{0, 1, 0, 0}
	for _, v := range []int{n, 16 << log, log, 16*n - 16<<log} {
		out = bigEndian.AppendUint16(out, uint16(v))
	}
	var body []byte
	head := 0
	for _, tag := range slices.Sorted(maps.Keys(tables)) {
		t := tables[tag]
		at := 12 + 16*n + len(body)
		if tag == "head" {
			head = at
		}
		body = append(body, t...)
		body = append(body, make([]byte, -len(body)&3)...)
		out = append(out, tag...)
		for _, v := range []uint32{checksum(body[at-12-16*n:]), uint32(at), uint32(len(t))} {
			out = bigEndian.AppendUint32(out, v)
		}
	}
	out = append(out, body...)
	bigEndian.PutUint32(out[head+8:], 0xB1B0AFBA-checksum(out))
	return out
}

// checksum adds up b, which has a multiple of 4 bytes.
func checksum(b []byte) (sum uint32) {
	for ; len(b) > 0; b = b[4:] {
		sum += bigEndian.Uint32(b)
	}
	return sum
}
