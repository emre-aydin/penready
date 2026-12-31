package fonts

import (
	"slices"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

func find(t *testing.T) *Face {
	t.Helper()
	set, err := NewSet()
	if err != nil {
		t.Fatal(err)
	}
	face, err := set.Find([]string{DefaultFamily}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	return face
}

func TestSubset(t *testing.T) {
	face := find(t)
	chars := []rune("aé éİ") // é twice, and glyphs that consist of others
	data, err := face.Subset(chars)
	if err != nil {
		t.Fatal(err)
	}
	if sum := checksum(data); sum != 0xB1B0AFBA {
		t.Errorf("the checksum of the file is %08X", sum)
	}
	old, err := parseTables(face.Data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseTables(data)
	if err != nil {
		t.Fatal(err)
	}
	count := int(bigEndian.Uint16(got.maxp[4:]))
	if count < len(chars)+1 || count > 20 {
		t.Errorf("%d glyphs", count)
	}

	// same reports whether two glyphs are the same, including their parts.
	var same func(a, b int) bool
	same = func(a, b int) bool {
		var outlines [2][]byte
		var parts [2][]int
		for i, g := range []struct {
			*tables
			n int
		}{{old, a}, {got, b}} {
			outline, err := g.outline(g.n)
			if err != nil {
				t.Fatal(err)
			}
			outlines[i] = slices.Clone(outline)
			if err := eachPart(outlines[i], func(p []byte) {
				parts[i] = append(parts[i], int(bigEndian.Uint16(p)))
				p[0], p[1] = 0, 0
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Glyphs may be followed by padding.
		n := min(len(outlines[0]), len(outlines[1]))
		if !slices.Equal(outlines[0][:n], outlines[1][:n]) || len(outlines[1])-n > 3 || len(parts[0]) != len(parts[1]) {
			return false
		}
		for i := range parts[0] {
			if !same(parts[0][i], parts[1][i]) {
				return false
			}
		}
		return true
	}
	for i, r := range chars {
		g, err := face.font.GlyphIndex(&face.buf, r)
		if err != nil {
			t.Fatal(err)
		}
		if !same(int(g), i+1) {
			t.Errorf("%q has another outline", r)
		}
		a, errA := old.metric(int(g))
		b, errB := got.metric(i + 1)
		if errA != nil || errB != nil || !slices.Equal(a, b) {
			t.Errorf("%q has the metrics %v, want %v", r, b, a)
		}
	}
	if _, err := face.Subset([]rune{'漢'}); err == nil {
		t.Error("no error for a missing character")
	}
}

// FuzzSubset checks that damaged fonts are errors and never a panic.
func FuzzSubset(f *testing.F) {
	f.Add(300, byte(0xFF), len(goregular.TTF))
	f.Add(20, byte(0x7F), 5000)
	f.Fuzz(func(_ *testing.T, at int, value byte, size int) {
		data := slices.Clone(goregular.TTF)
		if at < 0 || at >= len(data) || size < 0 || size > len(data) {
			return
		}
		data[at] = value
		set := &Set{families: map[string][]*Face{}}
		if set.add("x", false, false, data[:size]) == nil {
			face := set.families["x"][0]
			_, _ = face.Subset([]rune("aé"))
			_, _ = face.Info()
		}
	})
}
