// Package css parses the subset of CSS that penready supports. It is
// deliberately strict: whatever it does not understand is an error, because a
// contract that silently looks wrong is worse than one that fails to build.
package css

import (
	"fmt"
	"strings"

	"github.com/andybalholm/cascadia"
)

// Declaration is a single "property: value" pair.
type Declaration struct {
	Property  string
	Value     string
	Important bool
}

// Rule is a style rule with its parsed selectors.
type Rule struct {
	Text         string // selector text, for error messages
	Selectors    cascadia.SelectorGroup
	Declarations []Declaration
}

// Stylesheet is the result of parsing one style sheet.
type Stylesheet struct {
	Rules []Rule
	Page  []Declaration // declarations of @page rules
}

// Parse parses a style sheet.
func Parse(src string) (*Stylesheet, error) {
	src, err := stripComments(src)
	if err != nil {
		return nil, err
	}
	sheet := &Stylesheet{}
	return sheet, parseRules(src, sheet)
}

func parseRules(src string, sheet *Stylesheet) error {
	for {
		src = strings.TrimSpace(src)
		if src == "" {
			return nil
		}
		open := indexOutside(src, "{;")
		if open < 0 {
			return fmt.Errorf("css: expected '{' after %q", abbreviate(src))
		}
		prelude := strings.TrimSpace(src[:open])
		if src[open] == ';' {
			if strings.HasPrefix(strings.ToLower(prelude), "@charset") {
				src = src[open+1:]
				continue
			}
			return fmt.Errorf("css: %q is not supported", abbreviate(prelude))
		}
		length := matchBrace(src[open:])
		if length < 0 {
			return fmt.Errorf("css: missing '}' for %q", abbreviate(prelude))
		}
		body := src[open+1 : open+length]
		src = src[open+length+1:]

		if strings.HasPrefix(prelude, "@") {
			if err := parseAtRule(prelude, body, sheet); err != nil {
				return err
			}
			continue
		}
		selectors, err := cascadia.ParseGroup(prelude)
		if err != nil {
			return fmt.Errorf("css: selector %q is not supported: %v", prelude, err)
		}
		decls, err := ParseDeclarations(body)
		if err != nil {
			return fmt.Errorf("%w (in %q)", err, prelude)
		}
		sheet.Rules = append(sheet.Rules, Rule{Text: prelude, Selectors: selectors, Declarations: decls})
	}
}

func parseAtRule(prelude, body string, sheet *Stylesheet) error {
	fields := strings.Fields(strings.ToLower(prelude))
	switch fields[0] {
	case "@page":
		if len(fields) > 1 {
			return fmt.Errorf("css: %q is not supported, only a plain @page", prelude)
		}
		decls, err := ParseDeclarations(body)
		if err != nil {
			return fmt.Errorf("%w (in @page)", err)
		}
		sheet.Page = append(sheet.Page, decls...)
		return nil
	case "@media":
		switch strings.Join(fields[1:], " ") {
		case "print", "all", "print, screen", "screen, print":
			return parseRules(body, sheet)
		case "screen":
			return nil
		}
	case "@font-face":
		return fmt.Errorf("css: @font-face is not supported, add the font to Options.Fonts instead")
	}
	return fmt.Errorf("css: %q is not supported", prelude)
}

// ParseDeclarations parses the contents of a rule or of a style attribute.
func ParseDeclarations(src string) ([]Declaration, error) {
	src, err := stripComments(src)
	if err != nil {
		return nil, err
	}
	var out []Declaration
	for _, part := range SplitOutside(src, ';') {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, ":")
		if !ok || indexOutside(part, "{}") >= 0 {
			return nil, fmt.Errorf("css: cannot parse declaration %q", abbreviate(part))
		}
		d := Declaration{Property: strings.ToLower(strings.TrimSpace(name)), Value: strings.TrimSpace(value)}
		if i := strings.LastIndex(d.Value, "!"); i >= 0 && strings.EqualFold(strings.TrimSpace(d.Value[i+1:]), "important") {
			d.Important = true
			d.Value = strings.TrimSpace(d.Value[:i])
		}
		if d.Value == "" {
			return nil, fmt.Errorf("css: property %q has no value", d.Property)
		}
		out = append(out, d)
	}
	return out, nil
}

func stripComments(s string) (string, error) {
	var b strings.Builder
	for {
		i := strings.Index(s, "/*")
		if i < 0 {
			b.WriteString(s)
			return b.String(), nil
		}
		b.WriteString(s[:i])
		b.WriteByte(' ')
		j := strings.Index(s[i+2:], "*/")
		if j < 0 {
			return "", fmt.Errorf("css: unterminated comment")
		}
		s = s[i+2+j+2:]
	}
}

// scan calls fn for every byte outside quotes and parentheses until fn
// returns false.
func scan(s string, fn func(i int, c byte) bool) {
	var quote byte
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		case depth == 0:
			if !fn(i, c) {
				return
			}
		}
	}
}

func indexOutside(s, chars string) int {
	found := -1
	scan(s, func(i int, c byte) bool {
		if strings.IndexByte(chars, c) >= 0 {
			found = i
			return false
		}
		return true
	})
	return found
}

func matchBrace(s string) int {
	depth, found := 0, -1
	scan(s, func(i int, c byte) bool {
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				found = i
				return false
			}
		}
		return true
	})
	return found
}

// SplitOutside splits s at sep, ignoring separators in quotes or parentheses.
func SplitOutside(s string, sep byte) []string {
	var out []string
	start := 0
	scan(s, func(i int, c byte) bool {
		if c == sep {
			out = append(out, s[start:i])
			start = i + 1
		}
		return true
	})
	return append(out, s[start:])
}

// Fields splits a value at white space, ignoring spaces in quotes or
// parentheses.
func Fields(s string) []string {
	var out []string
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' || r == '\f' {
			return ' '
		}
		return r
	}, s)
	for _, f := range SplitOutside(s, ' ') {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func abbreviate(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 60 {
		s = s[:57] + "..."
	}
	return s
}
