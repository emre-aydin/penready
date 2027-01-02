package fonts

import (
	"math"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func TestDecodeHelvetica(t *testing.T) {
	s := "Ayşe Yılmaz, İzmir\nŁódź, Řeka – “€5”"
	for _, g := range HelveticaExtras {
		s += string(g.Rune)
	}
	enc, err := EncodeHelvetica(s)
	if err != nil {
		t.Fatal(err)
	}
	if got := DecodeHelvetica(enc); got != s {
		t.Errorf("got %q, want %q", got, s)
	}
	if _, err := EncodeHelvetica("\x7f"); err == nil {
		t.Error("DEL should not be supported")
	}
	if _, err := FieldLines("a\nb", false, 10, 100); err == nil {
		t.Error("line break should not be allowed in a single-line field")
	}
}

// The values of form fields are measured with the widths of Helvetica, but
// drawn with the field face.
func TestFieldFaceWidths(t *testing.T) {
	set, err := NewSet()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range "AZaz09 İıĞğŞşŁłŘř.,€" {
		enc, err := EncodeHelvetica(string(r))
		if err != nil {
			t.Fatal(err)
		}
		w, err := set.Field().Width(string(r))
		if err != nil {
			t.Fatal(err)
		}
		if want := HelveticaWidth(enc, 1); math.Abs(w-want) > 0.002 {
			t.Errorf("%q: %.3f wide, Helvetica %.3f", r, w, want)
		}
	}
	// Every character that EncodeHelvetica accepts (except newline) must exist
	// in the embedded field font, or subsetting would fail after layout.
	var all []rune
	for b := 32; b < 256; b++ {
		if r := charmap.Windows1252.DecodeByte(byte(b)); r != '\uFFFD' {
			if _, err := EncodeHelvetica(string(r)); err == nil {
				all = append(all, r)
			}
		}
	}
	for _, g := range HelveticaExtras {
		all = append(all, g.Rune)
	}
	if _, err := set.Field().Subset(all); err != nil {
		t.Errorf("field face cannot subset all Helvetica characters: %v", err)
	}
}
