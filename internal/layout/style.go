package layout

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/emre-aydin/penready/internal/css"
)

const (
	top = iota
	right
	bottom
	left
)

var sideNames = [4]string{"top", "right", "bottom", "left"}

// Border is one edge of a box. A zero width means no border.
type Border struct {
	Width float64
	Color css.Color
	color bool // colour was set explicitly
	line  bool // border-style is solid
}

// Style holds the computed style of an element. All sizes are in points.
type Style struct {
	// Inherited properties.
	Families      []string
	FontSize      float64
	Bold, Italic  bool
	Color         css.Color
	LineFactor    float64 // multiple of the font size; 0 if not used
	LineAbsolute  float64 // absolute line height; 0 if not used
	Align         string
	Transform     string
	WhiteSpace    string
	ListType      string
	Collapse      bool
	BorderSpacing float64
	Underline     bool
	Strike        bool

	// Other properties.
	Display     string
	Background  css.Color
	Margin      [4]css.Length
	Padding     [4]float64
	Border      [4]Border
	Width       css.Length
	MinWidth    css.Length
	MaxWidth    css.Length
	Height      css.Length
	MinHeight   css.Length
	BorderBox   bool
	VAlign      string
	Gap         float64
	Grow        float64
	Shrink      float64
	Basis       css.Length
	Justify     string
	AlignItems  string
	BreakBefore bool
	BreakAfter  bool
	KeepNext    bool // break-after: avoid
	KeepInside  bool // break-inside: avoid
}

func rootStyle() *Style {
	s := &Style{
		Families: []string{"sans-serif"}, FontSize: 12, Align: "left", WhiteSpace: "normal",
		ListType: "disc", BorderSpacing: 1.5, Transform: "none",
	}
	s.reset()
	return s
}

func (s *Style) reset() {
	s.Display = "inline"
	s.Background = css.Transparent
	s.Margin = [4]css.Length{}
	s.Padding = [4]float64{}
	s.Border = [4]Border{}
	s.Width, s.Height, s.Basis = css.Auto, css.Auto, css.Auto
	s.MinWidth, s.MaxWidth, s.MinHeight = css.Auto, css.Auto, css.Auto
	s.BorderBox = false
	s.VAlign = "baseline"
	s.Gap, s.Grow, s.Shrink = 0, 0, 1
	s.Justify, s.AlignItems = "flex-start", "stretch"
	s.BreakBefore, s.BreakAfter, s.KeepNext, s.KeepInside = false, false, false, false
}

// inherit returns a style for a child element with inherited values only.
func (s *Style) inherit() *Style {
	c := *s
	c.reset()
	return &c
}

// apply sets one declaration. parentSize is the font size that relative font
// sizes refer to.
func (s *Style) apply(d css.Declaration, parentSize, rootSize float64) error {
	v := strings.ToLower(d.Value)
	unsupported := func() error { return fmt.Errorf("%s: %s is not supported", d.Property, d.Value) }
	length := func(text string) (css.Length, error) { return css.ParseLength(text, s.FontSize, rootSize) }
	absolute := func(text string) (float64, error) {
		l, err := length(text)
		if err != nil {
			return 0, err
		}
		if l.Auto || l.Percent || l.Value < 0 {
			return 0, unsupported()
		}
		return l.Value, nil
	}
	oneOf := func(dst *string, allowed ...string) error {
		for _, a := range allowed {
			if v == a {
				*dst = v
				return nil
			}
		}
		return unsupported()
	}
	size := func(dst *css.Length, none bool) error {
		if none && v == "none" {
			*dst = css.Auto
			return nil
		}
		l, err := length(v)
		if err != nil {
			return err
		}
		if l.Value < 0 {
			return unsupported()
		}
		*dst = l
		return nil
	}
	// sides expands the 1 to 4 values of margin, padding and border-*.
	sides := func(set func(side int, value string) error) error {
		f := css.Fields(d.Value)
		var idx [4]int
		switch len(f) {
		case 1:
		case 2:
			idx = [4]int{0, 1, 0, 1}
		case 3:
			idx = [4]int{0, 1, 2, 1}
		case 4:
			idx = [4]int{0, 1, 2, 3}
		default:
			return unsupported()
		}
		for side, i := range idx {
			if err := set(side, f[i]); err != nil {
				return err
			}
		}
		return nil
	}
	setMargin := func(side int, value string) error {
		l, err := length(value)
		if err != nil {
			return err
		}
		if l.Percent || l.Value < 0 || l.Auto && (side == top || side == bottom) {
			return unsupported()
		}
		s.Margin[side] = l
		return nil
	}
	setPadding := func(side int, value string) (err error) {
		s.Padding[side], err = absolute(value)
		return err
	}
	setBorderWidth := func(side int, value string) error {
		switch strings.ToLower(value) {
		case "thin":
			value = "1px"
		case "medium":
			value = "3px"
		case "thick":
			value = "5px"
		}
		w, err := absolute(value)
		if err == nil {
			s.Border[side].Width = w
		}
		return err
	}
	setBorderStyle := func(side int, value string) error {
		switch strings.ToLower(value) {
		case "solid":
			s.Border[side].line = true
		case "none", "hidden":
			s.Border[side].line = false
		default:
			return unsupported()
		}
		return nil
	}
	setBorderColor := func(side int, value string) error {
		if strings.EqualFold(value, "currentcolor") {
			s.Border[side].color = false
			return nil
		}
		c, err := css.ParseColor(value)
		s.Border[side].Color, s.Border[side].color = c, true
		return err
	}
	setBorder := func(side int) error {
		s.Border[side] = Border{Width: 3 * 0.75}
		for _, f := range css.Fields(d.Value) {
			if f == "0" {
				s.Border[side].Width = 0
				continue
			}
			if setBorderStyle(side, f) == nil || setBorderWidth(side, f) == nil {
				continue
			}
			if err := setBorderColor(side, f); err != nil {
				return unsupported()
			}
		}
		return nil
	}

	for side, name := range sideNames {
		switch d.Property {
		case "margin-" + name:
			return setMargin(side, d.Value)
		case "padding-" + name:
			return setPadding(side, d.Value)
		case "border-" + name:
			return setBorder(side)
		case "border-" + name + "-width":
			return setBorderWidth(side, d.Value)
		case "border-" + name + "-style":
			return setBorderStyle(side, d.Value)
		case "border-" + name + "-color":
			return setBorderColor(side, d.Value)
		}
	}

	switch d.Property {
	case "margin":
		return sides(func(side int, value string) error {
			if strings.EqualFold(value, "auto") && (side == top || side == bottom) {
				return nil
			}
			return setMargin(side, value)
		})
	case "padding":
		return sides(setPadding)
	case "border":
		for side := range sideNames {
			if err := setBorder(side); err != nil {
				return err
			}
		}
		return nil
	case "border-width":
		return sides(setBorderWidth)
	case "border-style":
		return sides(setBorderStyle)
	case "border-color":
		return sides(setBorderColor)

	case "color":
		c, err := css.ParseColor(v)
		if err == nil && c.Transparent {
			return unsupported()
		}
		s.Color = c
		return err
	case "background", "background-color":
		if v == "none" {
			v = "transparent"
		}
		c, err := css.ParseColor(v)
		s.Background = c
		return err

	case "font-family":
		s.Families = nil
		for _, f := range css.SplitOutside(d.Value, ',') {
			s.Families = append(s.Families, strings.Trim(strings.TrimSpace(f), `"'`))
		}
		return nil
	case "font-size":
		l, err := css.ParseLength(v, parentSize, rootSize)
		if err != nil {
			return err
		}
		if l.Auto || l.Value <= 0 {
			return unsupported()
		}
		s.FontSize = l.Resolve(parentSize, 0)
		return nil
	case "font-weight":
		switch v {
		case "normal":
			s.Bold = false
		case "bold", "bolder":
			s.Bold = true
		default:
			n, err := strconv.Atoi(v)
			if err != nil {
				return unsupported()
			}
			s.Bold = n >= 600
		}
		return nil
	case "font-style":
		if v != "normal" && v != "italic" && v != "oblique" {
			return unsupported()
		}
		s.Italic = v != "normal"
		return nil
	case "line-height":
		if v == "normal" {
			s.LineFactor, s.LineAbsolute = 0, 0
			return nil
		}
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			s.LineFactor, s.LineAbsolute = f, 0
			return nil
		}
		l, err := length(v)
		if err != nil {
			return err
		}
		if l.Auto || l.Value <= 0 {
			return unsupported()
		}
		s.LineFactor, s.LineAbsolute = 0, l.Resolve(s.FontSize, 0)
		return nil
	case "text-align":
		switch v {
		case "start":
			v = "left"
		case "end":
			v = "right"
		}
		return oneOf(&s.Align, "left", "right", "center", "justify")
	case "text-transform":
		return oneOf(&s.Transform, "none", "uppercase", "lowercase")
	case "text-decoration", "text-decoration-line":
		s.Underline, s.Strike = false, false
		for _, f := range strings.Fields(v) {
			switch f {
			case "none":
			case "underline":
				s.Underline = true
			case "line-through":
				s.Strike = true
			default:
				return unsupported()
			}
		}
		return nil
	case "white-space":
		return oneOf(&s.WhiteSpace, "normal", "nowrap", "pre", "pre-line")
	case "list-style", "list-style-type":
		return oneOf(&s.ListType, "none", "disc", "decimal", "lower-alpha")

	case "display":
		return oneOf(&s.Display, "block", "inline", "inline-block", "flex", "none", "list-item",
			"table", "table-row", "table-cell", "table-header-group", "table-row-group", "table-footer-group")
	case "width":
		return size(&s.Width, false)
	case "min-width":
		return size(&s.MinWidth, false)
	case "max-width":
		return size(&s.MaxWidth, true)
	case "height", "min-height":
		dst := &s.Height
		if d.Property == "min-height" {
			dst = &s.MinHeight
		}
		if strings.HasSuffix(v, "%") {
			return unsupported()
		}
		return size(dst, false)
	case "box-sizing":
		if v != "border-box" && v != "content-box" {
			return unsupported()
		}
		s.BorderBox = v == "border-box"
		return nil
	case "vertical-align":
		return oneOf(&s.VAlign, "baseline", "top", "middle", "bottom", "sub", "super")

	case "border-collapse":
		if v != "collapse" && v != "separate" {
			return unsupported()
		}
		s.Collapse = v == "collapse"
		return nil
	case "border-spacing":
		var err error
		s.BorderSpacing, err = absolute(v)
		return err

	case "gap", "column-gap":
		var err error
		s.Gap, err = absolute(v)
		return err
	case "flex":
		return s.applyFlex(v, length, unsupported)
	case "flex-grow", "flex-shrink":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 {
			return unsupported()
		}
		if d.Property == "flex-grow" {
			s.Grow = f
		} else {
			s.Shrink = f
		}
		return nil
	case "flex-basis":
		return size(&s.Basis, false)
	case "flex-direction":
		if v != "row" {
			return unsupported()
		}
		return nil
	case "flex-wrap":
		if v != "nowrap" {
			return unsupported()
		}
		return nil
	case "justify-content":
		switch v {
		case "start", "left", "normal":
			v = "flex-start"
		case "end", "right":
			v = "flex-end"
		}
		return oneOf(&s.Justify, "flex-start", "flex-end", "center", "space-between")
	case "align-items":
		switch v {
		case "start":
			v = "flex-start"
		case "end":
			v = "flex-end"
		case "normal":
			v = "stretch"
		}
		return oneOf(&s.AlignItems, "stretch", "flex-start", "flex-end", "center")

	case "break-before", "page-break-before", "break-after", "page-break-after":
		force := v == "page" || v == "always"
		avoid := v == "avoid" || v == "avoid-page"
		if !force && !avoid && v != "auto" {
			return unsupported()
		}
		if strings.HasSuffix(d.Property, "before") {
			if avoid {
				return unsupported()
			}
			s.BreakBefore = force
		} else {
			s.BreakAfter, s.KeepNext = force, avoid
		}
		return nil
	case "break-inside", "page-break-inside":
		if v != "avoid" && v != "avoid-page" && v != "auto" {
			return unsupported()
		}
		s.KeepInside = v != "auto"
		return nil

	case "cursor", "transition", "outline", "user-select", "appearance", "-webkit-appearance", "resize",
		"print-color-adjust", "-webkit-print-color-adjust", "-webkit-font-smoothing":
		return nil // no meaning on paper
	}
	return fmt.Errorf("property %q is not supported", d.Property)
}

func (s *Style) applyFlex(v string, length func(string) (css.Length, error), unsupported func() error) error {
	switch v {
	case "none":
		s.Grow, s.Shrink, s.Basis = 0, 0, css.Auto
		return nil
	case "auto":
		s.Grow, s.Shrink, s.Basis = 1, 1, css.Auto
		return nil
	}
	grow, shrink, basis, numbers := 1.0, 1.0, css.Pt(0), 0
	for _, f := range strings.Fields(v) {
		if n, err := strconv.ParseFloat(f, 64); err == nil && numbers < 2 {
			if n < 0 {
				return unsupported()
			}
			if numbers == 0 {
				grow = n
			} else {
				shrink = n
			}
			numbers++
			continue
		}
		l, err := length(f)
		if err != nil {
			return unsupported()
		}
		basis = l
	}
	s.Grow, s.Shrink, s.Basis = grow, shrink, basis
	return nil
}

// finish resolves values that depend on other properties.
func (s *Style) finish() {
	for i := range s.Border {
		b := &s.Border[i]
		if !b.line {
			b.Width = 0
		}
		if !b.color {
			b.Color = s.Color
		}
	}
}

// edge returns the space taken by padding and border on one side.
func (s *Style) edge(side int) float64 { return s.Padding[side] + s.Border[side].Width }

func (s *Style) edgesX() float64 { return s.edge(left) + s.edge(right) }
func (s *Style) edgesY() float64 { return s.edge(top) + s.edge(bottom) }
