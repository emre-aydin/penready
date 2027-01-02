package fonts

import (
	"bytes"
	"fmt"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// HelveticaExtra is a letter that the usual encoding of Helvetica lacks.
type HelveticaExtra struct {
	Rune rune
	Name string
	like byte // a letter with the same width
	Code byte
}

// HelveticaExtras are the letters added to Helvetica, in the order of their
// codes.
//
// Form fields use the standard font Helvetica, because viewers need all of its
// characters while somebody types. Its usual encoding covers Western Europe;
// the unused codes below 32 are assigned to more Latin letters. Acrobat knows İ
// only as Idot, not as Idotaccent.
var HelveticaExtras = func() []HelveticaExtra {
	extras := []HelveticaExtra{
		{'Ğ', "Gbreve", 'G', 0}, {'ğ', "gbreve", 'g', 0}, {'İ', "Idot", 'I', 0}, {'ı', "dotlessi", 'I', 0}, {'Ş', "Scedilla", 'S', 0}, {'ş', "scedilla", 's', 0},
		{'Ą', "Aogonek", 'A', 0}, {'ą', "aogonek", 'a', 0}, {'Ć', "Cacute", 'C', 0}, {'ć', "cacute", 'c', 0}, {'Ę', "Eogonek", 'E', 0}, {'ę', "eogonek", 'e', 0},
		{'Ł', "Lslash", 'L', 0}, {'ł', "lslash", 'l', 0}, {'Ń', "Nacute", 'N', 0}, {'ń', "nacute", 'n', 0}, {'Ś', "Sacute", 'S', 0}, {'ś', "sacute", 's', 0},
		{'Ź', "Zacute", 'Z', 0}, {'ź', "zacute", 'z', 0}, {'Ż', "Zdotaccent", 'Z', 0}, {'ż', "zdotaccent", 'z', 0}, {'Č', "Ccaron", 'C', 0}, {'č', "ccaron", 'c', 0},
		{'Ě', "Ecaron", 'E', 0}, {'ě', "ecaron", 'e', 0}, {'Ř', "Rcaron", 'R', 0}, {'ř', "rcaron", 'r', 0},
	}
	code := byte(1)
	for i := range extras {
		for code == '\t' || code == '\n' || code == '\r' {
			code++
		}
		extras[i].Code = code
		code++
	}
	return extras
}()

var extraCodes = func() map[rune]byte {
	m := map[rune]byte{}
	for _, g := range HelveticaExtras {
		m[g.Rune] = g.Code
	}
	return m
}()

// HelveticaWidths has the width of each code at size 1000, or 0 if it is not
// used.
var HelveticaWidths = func() (widths [256]float64) {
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
	for _, g := range HelveticaExtras {
		widths[g.Code] = widths[g.like]
	}
	return widths
}()

// EncodeHelvetica returns the codes of the characters in a form field. It
// fails for characters that form fields cannot show.
func EncodeHelvetica(s string) ([]byte, error) {
	var out []byte
	for _, r := range s {
		if c, ok := extraCodes[r]; ok {
			out = append(out, c)
			continue
		}
		c, ok := charmap.Windows1252.EncodeRune(r)
		if !ok || r < 32 && r != '\n' || r == 127 {
			return nil, fmt.Errorf("character %q (U+%04X) is not supported in form fields", r, r)
		}
		out = append(out, c)
	}
	return out, nil
}

// DecodeHelvetica returns the characters of codes from EncodeHelvetica.
func DecodeHelvetica(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		if c > 0 && c < 32 && c != '\n' {
			for _, g := range HelveticaExtras {
				if g.Code == c {
					s.WriteRune(g.Rune)
				}
			}
			continue
		}
		s.WriteRune(charmap.Windows1252.DecodeByte(c))
	}
	return s.String()
}

// HelveticaWidth returns the width of encoded text.
func HelveticaWidth(b []byte, size float64) (w float64) {
	for _, c := range b {
		w += HelveticaWidths[c]
	}
	return w * size / 1000
}

// The position of text in form fields. The last three are per unit of font
// size.
const (
	FieldPadding = 2 // points between the edge of the field and the text
	FieldAscent  = 0.93
	FieldDescent = 0.212
	FieldLead    = 1.156 // from one baseline to the next
)

// FieldLines returns the encoded lines of text in a form field of the given
// width.
func FieldLines(s string, multiline bool, size, width float64) ([][]byte, error) {
	enc, err := EncodeHelvetica(s)
	if err != nil || len(enc) == 0 {
		return nil, err
	}
	if !multiline {
		if bytes.IndexByte(enc, '\n') >= 0 {
			return nil, fmt.Errorf("a line break is not supported in a single-line field")
		}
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
			if i > 0 && HelveticaWidth(next, size) > width-2*FieldPadding {
				lines = append(lines, cur)
				next = word
			}
			cur = next
		}
		lines = append(lines, cur)
	}
	return lines, nil
}
