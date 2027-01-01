package fonts

import (
	"math"
	"testing"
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
}
