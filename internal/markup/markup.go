// Package markup finds HTML that a parser can only read by repairing it.
package markup

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

func set(names string) map[string]bool {
	m := map[string]bool{}
	for n := range strings.FieldsSeq(names) {
		m[n] = true
	}
	return m
}

var (
	void = set("area base br col embed hr img input link meta param source track wbr")
	// The end tags of these elements may be left out.
	optional = set("html head body p li dt dd option optgroup thead tbody tfoot tr td th caption colgroup rt rp")
	// The parser adds these elements where they are missing.
	implied = set("html head body tbody colgroup")

	closesP = set(`address article aside blockquote center details dialog dir div dl fieldset figcaption figure footer
		form h1 h2 h3 h4 h5 h6 header hgroup hr main menu nav ol p pre search section summary ul`)
	// Start tags that end the elements before them.
	closes = map[string]map[string]bool{
		"li": set("p li"), "dt": set("p dt dd"), "dd": set("p dt dd"),
		"option": set("option"), "optgroup": set("option optgroup"),
		"td": set("p td th"), "th": set("p td th"), "tr": set("p td th tr caption colgroup"),
		"thead": set("p td th tr thead tbody tfoot caption colgroup"),
		"tbody": set("p td th tr thead tbody tfoot caption colgroup"),
		"tfoot": set("p td th tr thead tbody tfoot caption colgroup"),
		"body":  set("head"),
	}
)

// attribute matches an attribute in a start tag, name first.
var attribute = regexp.MustCompile(`([^\s/>=]+)(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>"'][^\s>]*))?`)

// event is a start tag, or text if the tag is empty.
type event struct {
	tag    string
	parent int // index of the parent's event, -1 at the top
	line   int
}

type element struct {
	tag   string
	line  int
	event int
}

type checker struct {
	problems []string
	stack    []element
	events   []event
	doctype  bool
	foreign  bool // has SVG or MathML, which follow other rules
}

// Check returns a message for every place in src that is not well-formed.
// Root is the parsed src. End tags that HTML allows to leave out are fine.
func Check(src []byte, root *html.Node) []string {
	c := &checker{}
	z := html.NewTokenizer(bytes.NewReader(src))
	offset, line := 0, 1
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		raw := z.Raw()
		offset += len(raw)
		next := line + bytes.Count(raw, []byte("\n"))
		c.token(kind, string(raw), z, line)
		line = next
	}
	if offset < len(src) {
		c.add(line, "the tag at the end of the document is not finished")
	}
	c.closeAll()
	if len(c.problems) == 0 && !c.foreign {
		c.compare(root)
	}
	return c.problems
}

func (c *checker) add(line int, format string, args ...any) {
	c.problems = append(c.problems, fmt.Sprintf("html: line %d: ", line)+fmt.Sprintf(format, args...))
}

func (c *checker) parent() int {
	for _, v := range slices.Backward(c.stack) {
		if e := v.event; e >= 0 {
			return e
		}
	}
	return -1
}

func (c *checker) token(kind html.TokenType, raw string, z *html.Tokenizer, line int) {
	switch kind {
	case html.DoctypeToken:
		c.doctype = true
	case html.CommentToken:
		if !strings.HasPrefix(raw, "<!--") {
			c.add(line, "%q is not valid HTML", shorten(raw))
		} else if !strings.HasSuffix(raw, "-->") {
			c.add(line, "the comment is not closed")
		}
	case html.TextToken:
		if !blank(string(z.Text())) {
			c.events = addText(c.events, c.parent(), line)
		}
	case html.StartTagToken, html.SelfClosingTagToken:
		c.start(z.Token(), raw, kind == html.SelfClosingTagToken, line)
	case html.EndTagToken:
		c.end(z.Token().Data, line)
	default: // Check stops at an ErrorToken
	}
}

func shorten(s string) string {
	if r := []rune(s); len(r) > 30 {
		return string(r[:30]) + "..."
	}
	return s
}

func blank(s string) bool { return strings.Trim(s, " \t\r\n\f\x00") == "" }

func addText(events []event, parent, line int) []event {
	if n := len(events); n > 0 && events[n-1].tag == "" && events[n-1].parent == parent {
		return events
	}
	return append(events, event{"", parent, line})
}

func (c *checker) start(t html.Token, raw string, selfClosing bool, line int) {
	// The tokenizer drops repeated attributes, so look at the source.
	seen := map[string]bool{}
	attrs := raw[max(0, strings.IndexAny(raw, " \t\r\n\f/>")):]
	for _, m := range attribute.FindAllStringSubmatch(attrs, -1) {
		key := strings.ToLower(m[1])
		if seen[key] {
			c.add(line, "<%s> has the attribute %q more than once", t.Data, key)
		}
		seen[key] = true
	}
	if t.Data == "svg" || t.Data == "math" {
		c.foreign = true
	}
	for len(c.stack) > 0 {
		top := c.stack[len(c.stack)-1].tag
		// Without a doctype, a table may be inside a paragraph.
		if !closes[t.Data][top] && !(top == "p" && (closesP[t.Data] || t.Data == "table" && c.doctype)) {
			break
		}
		c.stack = c.stack[:len(c.stack)-1]
	}
	id := -1
	if !implied[t.Data] {
		id = len(c.events)
		c.events = append(c.events, event{t.Data, c.parent(), line})
	}
	if void[t.Data] || selfClosing && c.foreign {
		return
	}
	if selfClosing {
		c.add(line, "<%s/> does not close the element, write <%s></%s>", t.Data, t.Data, t.Data)
		return
	}
	c.stack = append(c.stack, element{t.Data, line, id})
}

func (c *checker) end(tag string, line int) {
	at := len(c.stack) - 1
	for at >= 0 && c.stack[at].tag != tag {
		at--
	}
	if at < 0 {
		// The start tags of html, head and body may be left out, too.
		if tag != "html" && tag != "head" && tag != "body" {
			c.add(line, "</%s> has no matching start tag", tag)
		}
		return
	}
	for _, e := range c.stack[at+1:] {
		if !optional[e.tag] {
			c.add(e.line, "<%s> is not closed before </%s> in line %d", e.tag, tag, line)
		}
	}
	c.stack = c.stack[:at]
}

func (c *checker) closeAll() {
	for _, e := range c.stack {
		if !optional[e.tag] {
			c.add(e.line, "<%s> is not closed", e.tag)
		}
	}
}

// compare reports the first element that the parser has put somewhere else
// than where it was written, for example a <div> directly inside a <table>.
func (c *checker) compare(root *html.Node) {
	var got []event
	var walk func(n *html.Node, parent int)
	walk = func(n *html.Node, parent int) {
		switch {
		case n.Type == html.TextNode && !blank(n.Data):
			got = addText(got, parent, 0)
		case n.Type == html.ElementNode && !implied[n.Data]:
			got = append(got, event{n.Data, parent, 0})
			parent = len(got) - 1
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child, parent)
		}
	}
	walk(root, -1)
	for i, want := range c.events {
		if i < len(got) && got[i].tag == want.tag && got[i].parent == want.parent {
			continue
		}
		if want.tag == "table" {
			// Misplaced content is moved in front of the table.
			c.add(want.line, "the <table> has content that is not in a table cell")
			return
		}
		what, where := "text", "here"
		if want.tag != "" {
			what = "<" + want.tag + ">"
		}
		if want.parent >= 0 {
			where = "inside <" + c.events[want.parent].tag + ">"
		}
		c.add(want.line, "%s is not allowed %s", what, where)
		return
	}
}
