package css

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Color is an RGB color. Alpha is either opaque or fully transparent.
type Color struct {
	R, G, B     uint8
	Transparent bool
}

// Transparent is the fully transparent color.
var Transparent = Color{Transparent: true}

var namedColors = map[string]uint32{
	"black": 0x000000, "white": 0xffffff, "red": 0xff0000, "green": 0x008000, "blue": 0x0000ff,
	"gray": 0x808080, "grey": 0x808080, "silver": 0xc0c0c0, "maroon": 0x800000, "navy": 0x000080,
	"orange": 0xffa500, "purple": 0x800080, "teal": 0x008080, "yellow": 0xffff00, "lightgray": 0xd3d3d3,
	"lightgrey": 0xd3d3d3, "darkgray": 0xa9a9a9, "darkgrey": 0xa9a9a9, "dimgray": 0x696969,
	"dimgrey": 0x696969, "whitesmoke": 0xf5f5f5, "gainsboro": 0xdcdcdc,
}

// ParseColor parses a color value.
func ParseColor(s string) (Color, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "transparent" {
		return Transparent, nil
	}
	if n, ok := namedColors[v]; ok {
		return Color{R: uint8(n >> 16), G: uint8(n >> 8), B: uint8(n)}, nil
	}
	if hex, ok := strings.CutPrefix(v, "#"); ok {
		if len(hex) == 3 {
			hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
		}
		if n, err := strconv.ParseUint(hex, 16, 32); err == nil && len(hex) == 6 {
			return Color{R: uint8(n >> 16), G: uint8(n >> 8), B: uint8(n)}, nil
		}
	}
	if args, ok := strings.CutPrefix(v, "rgb("); ok && strings.HasSuffix(args, ")") {
		parts := strings.FieldsFunc(strings.TrimSuffix(args, ")"), func(r rune) bool { return r == ',' || r == ' ' })
		if len(parts) == 3 {
			var c [3]uint8
			for i, p := range parts {
				n, err := strconv.ParseUint(p, 10, 8)
				if err != nil {
					return Color{}, fmt.Errorf("colour %q is not supported", s)
				}
				c[i] = uint8(n)
			}
			return Color{R: c[0], G: c[1], B: c[2]}, nil
		}
	}
	return Color{}, fmt.Errorf("colour %q is not supported", s)
}

// Length is a length in points, a percentage, or auto.
type Length struct {
	Value   float64
	Percent bool
	Auto    bool
}

// Auto is the value "auto" (or "none" for maximum sizes).
var Auto = Length{Auto: true}

// Pt returns a length in points.
func Pt(v float64) Length { return Length{Value: v} }

// Resolve returns the length in points. Percentages refer to base and auto
// yields fallback.
func (l Length) Resolve(base, fallback float64) float64 {
	switch {
	case l.Auto:
		return fallback
	case l.Percent:
		return base * l.Value / 100
	}
	return l.Value
}

var units = map[string]float64{
	"px": 0.75, "pt": 1, "pc": 12, "in": 72, "cm": 72 / 2.54, "mm": 72 / 25.4,
}

// maxNumber bounds parsed CSS numbers so that arithmetic and pagination cannot
// overflow to infinity or NaN.
const maxNumber = 1e6

// ParseFloat parses a finite CSS number.
func ParseFloat(s string) (float64, error) {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) > maxNumber {
		return 0, fmt.Errorf("number %q is not supported", s)
	}
	return n, nil
}

// ParseLength parses a length. em and rem are the font sizes, in points, that
// relative units refer to.
func ParseLength(s string, em, rem float64) (Length, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "auto" {
		return Auto, nil
	}
	i := len(v)
	for i > 0 && (v[i-1] == '%' || v[i-1] >= 'a' && v[i-1] <= 'z') {
		i--
	}
	n, err := ParseFloat(v[:i])
	if err != nil {
		return Length{}, fmt.Errorf("length %q is not supported", s)
	}
	var out Length
	switch unit := v[i:]; unit {
	case "":
		if n == 0 {
			return Pt(0), nil
		}
		return Length{}, fmt.Errorf("length %q needs a unit", s)
	case "%":
		out = Length{Value: n, Percent: true}
	case "em":
		out = Pt(n * em)
	case "rem":
		out = Pt(n * rem)
	default:
		f, ok := units[unit]
		if !ok {
			return Length{}, fmt.Errorf("length %q is not supported", s)
		}
		out = Pt(n * f)
	}
	if math.IsNaN(out.Value) || math.IsInf(out.Value, 0) || math.Abs(out.Value) > maxNumber {
		return Length{}, fmt.Errorf("length %q is not supported", s)
	}
	return out, nil
}
