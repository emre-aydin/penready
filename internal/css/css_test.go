package css

import (
	"math"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	sheet, err := Parse(`/* c { } */ @page { size: A4 }
		p, .a > b { color: red; background: url("a;b}c") !important; }
		@media print { i { margin: 0 } } @media screen { i { margin: 1px } }`)
	if err != nil {
		t.Fatal(err)
	}
	if len(sheet.Rules) != 2 || len(sheet.Page) != 1 {
		t.Fatalf("got %d rules, %d page declarations", len(sheet.Rules), len(sheet.Page))
	}
	d := sheet.Rules[0].Declarations
	if len(d) != 2 || !d[1].Important || d[1].Value != `url("a;b}c")` || d[0].Important {
		t.Errorf("declarations: %+v", d)
	}
}

func TestParseErrors(t *testing.T) {
	for src, want := range map[string]string{
		"p { color: red":          "missing '}'",
		"p { color }":             "cannot parse",
		"p { color: }":            "no value",
		"/* p":                    "unterminated",
		"@import url(x.css);":     "not supported",
		"@font-face { src: x }":   "Options.Fonts",
		"p::before { content: x}": "selector",
		"p":                       "expected '{'",
	} {
		if _, err := Parse(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", src, err, want)
		}
	}
}

func TestValues(t *testing.T) {
	for in, want := range map[string]float64{"16px": 12, "1in": 72, "25.4mm": 72, "2em": 20, "2rem": 24, "0": 0, ".5pt": 0.5} {
		if l, err := ParseLength(in, 10, 12); err != nil || math.Abs(l.Value-want) > 1e-9 {
			t.Errorf("%s: got %v, %v", in, l, err)
		}
	}
	for _, in := range []string{"5", "1vw", "calc(1px + 2px)", "", "px", "inf", "nan", "1e308in", "1e6in"} {
		if _, err := ParseLength(in, 10, 12); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
	for _, in := range []string{"inf", "+inf", "-inf", "nan", "1e308", "1e7", ""} {
		if _, err := ParseFloat(in); err == nil {
			t.Errorf("ParseFloat(%q): no error", in)
		}
	}
	for _, in := range []string{"#fff", "#FFFFFF", "white", "rgb(255, 255, 255)"} {
		if c, err := ParseColor(in); err != nil || c != (Color{R: 255, G: 255, B: 255}) {
			t.Errorf("%s: got %v, %v", in, c, err)
		}
	}
	for _, in := range []string{"#ffff", "rgba(0,0,0,.5)", "var(--x)", "rgb(300,0,0)"} {
		if _, err := ParseColor(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}
