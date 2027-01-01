// Package fonts finds fonts and measures text.
package fonts

import (
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/go-fonts/liberation/liberationsansregular"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/gomonobolditalic"
	"golang.org/x/image/font/gofont/gomonoitalic"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Names of the bundled families.
const (
	DefaultFamily = "Go"
	MonoFamily    = "Go Mono"
)

// Face is one font file.
type Face struct {
	ID              string // unique, usable as a font name in the PDF writer
	Family          string
	Bold, Italic    bool
	Data            []byte
	Ascent, Descent float64 // per unit of font size, both positive

	font     *sfnt.Font
	buf      sfnt.Buffer
	advances map[rune]float64
}

// Set is a collection of faces. It is not safe for concurrent use.
type Set struct {
	families map[string][]*Face
	field    *Face
	n        int
}

// Field returns the face that draws the values of form fields. Liberation Sans
// has the widths of Helvetica, which viewers use while somebody types, but
// unlike the Helvetica of a viewer it is embedded, so no letter goes missing.
func (s *Set) Field() *Face {
	return s.field
}

// NewSet returns a set with the bundled fonts.
func NewSet() (*Set, error) {
	s := &Set{families: map[string][]*Face{}}
	for _, f := range []struct {
		family       string
		bold, italic bool
		data         []byte
	}{
		{DefaultFamily, false, false, goregular.TTF}, {DefaultFamily, true, false, gobold.TTF},
		{DefaultFamily, false, true, goitalic.TTF}, {DefaultFamily, true, true, gobolditalic.TTF},
		{MonoFamily, false, false, gomono.TTF}, {MonoFamily, true, false, gomonobold.TTF},
		{MonoFamily, false, true, gomonoitalic.TTF}, {MonoFamily, true, true, gomonobolditalic.TTF},
	} {
		if err := s.add(f.family, f.bold, f.italic, f.data); err != nil {
			return nil, err
		}
	}
	var err error
	if s.field, err = s.newFace("Liberation Sans", false, false, liberationsansregular.TTF); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Set) add(family string, bold, italic bool, data []byte) error {
	face, err := s.newFace(family, bold, italic, data)
	if err != nil {
		return err
	}
	key := strings.ToLower(family)
	// A later font with the same style replaces an earlier one.
	kept := s.families[key][:0]
	for _, old := range s.families[key] {
		if old.Bold != bold || old.Italic != italic {
			kept = append(kept, old)
		}
	}
	s.families[key] = append(kept, face)
	return nil
}

func (s *Set) newFace(family string, bold, italic bool, data []byte) (*Face, error) {
	f, err := sfnt.Parse(data)
	if err != nil {
		return nil, err
	}
	face := &Face{Family: family, Bold: bold, Italic: italic, Data: data, font: f, advances: map[rune]float64{}}
	upem := fixed.I(int(f.UnitsPerEm()))
	m, err := f.Metrics(&face.buf, upem, font.HintingNone)
	if err != nil {
		return nil, err
	}
	face.Ascent = float64(m.Ascent) / float64(upem)
	face.Descent = float64(m.Descent) / float64(upem)
	s.n++
	face.ID = fmt.Sprintf("f%d", s.n)
	return face, nil
}

// AddFS adds all TrueType fonts in the root of fsys.
func (s *Set) AddFS(fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return fmt.Errorf("fonts: %w", err)
	}
	found := false
	for _, e := range entries {
		ext := strings.ToLower(path.Ext(e.Name()))
		if e.IsDir() || ext != ".ttf" && ext != ".otf" {
			continue
		}
		file := e.Name()
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return fmt.Errorf("fonts: %w", err)
		}
		if len(data) < 4 || string(data[:4]) == "OTTO" {
			return fmt.Errorf("fonts: %s has PostScript outlines, only TrueType outlines are supported", file)
		}
		f, err := sfnt.Parse(data)
		if err != nil {
			return fmt.Errorf("fonts: %s: %w", file, err)
		}
		name := func(ids ...sfnt.NameID) string {
			for _, id := range ids {
				if v, err := f.Name(nil, id); err == nil && v != "" {
					return v
				}
			}
			return ""
		}
		family := name(sfnt.NameIDFamily)
		if family == "" {
			return fmt.Errorf("fonts: %s has no family name", file)
		}
		style := strings.ToLower(name(sfnt.NameIDSubfamily))
		bold := strings.Contains(style, "bold")
		italic := strings.Contains(style, "italic") || strings.Contains(style, "oblique")
		if err := s.add(family, bold, italic, data); err != nil {
			return fmt.Errorf("fonts: %s: %w", file, err)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("fonts: no .ttf files found")
	}
	return nil
}

// Families lists the available family names.
func (s *Set) Families() []string {
	var out []string
	for _, faces := range s.families {
		out = append(out, faces[0].Family)
	}
	sort.Strings(out)
	return out
}

// Find returns the face for the first available family of a CSS font-family
// list. Generic families map to the bundled fonts.
func (s *Set) Find(families []string, bold, italic bool) (*Face, error) {
	for _, name := range families {
		key := strings.ToLower(name)
		switch key {
		case "sans-serif", "system-ui":
			key = strings.ToLower(DefaultFamily)
		case "monospace":
			key = strings.ToLower(MonoFamily)
		}
		faces := s.families[key]
		if len(faces) == 0 {
			continue
		}
		for _, f := range faces {
			if f.Bold == bold && f.Italic == italic {
				return f, nil
			}
		}
		return nil, fmt.Errorf("font %q has no%s%s style", faces[0].Family,
			map[bool]string{true: " bold"}[bold], map[bool]string{true: " italic", false: ""}[italic]+
				map[bool]string{true: " regular"}[!bold && !italic])
	}
	return nil, fmt.Errorf("font %q is not available (have: %s); add the font or end the list with sans-serif",
		strings.Join(families, ", "), strings.Join(s.Families(), ", "))
}

// Width returns the width of text at size 1. It fails for characters that the
// font cannot show.
func (f *Face) Width(text string) (float64, error) {
	var sum float64
	for _, r := range text {
		w, ok := f.advances[r]
		if !ok {
			var err error
			if w, err = f.advance(r); err != nil {
				return 0, err
			}
			f.advances[r] = w
		}
		sum += w
	}
	return sum, nil
}

func (f *Face) advance(r rune) (float64, error) {
	if unicode.In(r, unicode.Arabic, unicode.Hebrew, unicode.Syriac, unicode.Devanagari, unicode.Bengali,
		unicode.Gurmukhi, unicode.Gujarati, unicode.Tamil, unicode.Telugu, unicode.Kannada, unicode.Malayalam,
		unicode.Sinhala, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar, unicode.Tibetan) {
		return 0, fmt.Errorf("the script of character %q (U+%04X) is not supported", r, r)
	}
	if unicode.Is(unicode.Mn, r) {
		return 0, fmt.Errorf("combining character U+%04X is not supported, use precomposed characters", r)
	}
	g, err := f.font.GlyphIndex(&f.buf, r)
	if err != nil {
		return 0, err
	}
	if g == 0 || r > 0xFFFF {
		return 0, fmt.Errorf("font %q has no character %q (U+%04X)", f.Family, r, r)
	}
	upem := fixed.I(int(f.font.UnitsPerEm()))
	a, err := f.font.GlyphAdvance(&f.buf, g, upem, font.HintingNone)
	if err != nil {
		return 0, err
	}
	return float64(a) / float64(upem), nil
}
