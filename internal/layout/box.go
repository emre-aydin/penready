package layout

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"  // register the decoder
	_ "image/jpeg" // register the decoder
	_ "image/png"  // register the decoder
	"io/fs"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/idna"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/fonts"
)

type kind int

const (
	kindBlock kind = iota
	kindInline
	kindText
	kindBreak
	kindImage
	kindField
	kindFlex
	kindTable
	kindGroup
	kindRow
	kindCell
)

type box struct {
	kind     kind
	tag      string
	style    *Style
	children []*box

	text    string // kindText
	counter string // "page" or "pages": text is filled in per page
	id      string
	href    string // inherited by the contents of a link
	image   *Image
	field   *Field
	marker  string // list marker; "disc" is drawn as a circle

	// Table cells
	colspan, rowspan int
	col              int // first column
}

func (b *box) inline() bool {
	switch b.kind {
	case kindInline, kindText, kindBreak:
		return true
	case kindImage, kindField:
		return b.style.Display != "block"
	default:
		return b.style.Display == "inline-block"
	}
}

// Image is a picture. It has either the file, for JPEG, or the pixels.
type Image struct {
	JPEG          []byte
	Colors        color.Model // of the JPEG file: gray, YCbCr or CMYK
	Pixels        *image.NRGBA
	Width, Height int // as shown
	// Orientation is the Exif orientation, from 1 (upright) to 8. From 5 on,
	// the file has the width and height swapped.
	Orientation int
}

// FieldType is the type of an interactive form field.
type FieldType int

// The types of form fields.
const (
	FieldText FieldType = iota
	FieldCheckbox
	FieldRadio
	FieldSelect
	FieldSignature
)

// Option is a choice of a FieldSelect.
type Option struct{ Value, Label string }

// Field describes an interactive form field.
type Field struct {
	Type                FieldType
	Name, Value, Label  string
	Options             []Option
	Checked             bool
	Multiline, Password bool
	Required, ReadOnly  bool
	MaxLength           int
	Anchor              string // hidden text for e-signature platforms
	FontSize            float64
	Color               css.Color
	Align               string

	rows, cols int
}

// problems collects everything that is wrong with the input, so that a
// template can be fixed in one go.
type problems struct {
	list []string
	seen map[string]bool
}

func (p *problems) add(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if !p.seen[msg] {
		if p.seen == nil {
			p.seen = map[string]bool{}
		}
		p.seen[msg] = true
		p.list = append(p.list, msg)
	}
}

const userAgentCSS = `
html, body, div, p, section, article, header, footer, main, nav, aside, address, form, fieldset, legend,
blockquote, dl, dt, dd, h1, h2, h3, h4, h5, h6, ul, ol, pre, hr, figure, figcaption { display: block }
head, style, title, meta, link, [hidden] { display: none }
li { display: list-item }
p, blockquote, ul, ol, dl, pre, figure { margin-top: 1em; margin-bottom: 1em }
ul ul, ul ol, ol ul, ol ol { margin-top: 0; margin-bottom: 0 }
blockquote, figure { margin-left: 30pt; margin-right: 30pt }
dd { margin-left: 30pt }
ul, ol { padding-left: 30pt }
ul { list-style-type: disc }
ol { list-style-type: decimal }
h1, h2, h3, h4, h5, h6 { font-weight: bold; break-after: avoid }
h1 { font-size: 2em; margin: 0.67em 0 }
h2 { font-size: 1.5em; margin: 0.83em 0 }
h3 { font-size: 1.17em; margin: 1em 0 }
h4 { margin: 1.33em 0 }
h5 { font-size: 0.83em; margin: 1.67em 0 }
h6 { font-size: 0.67em; margin: 2.33em 0 }
b, strong, th { font-weight: bold }
i, em, cite, address { font-style: italic }
u, ins { text-decoration: underline }
s, del { text-decoration: line-through }
a[href] { color: #0000ee; text-decoration: underline }
mark { background-color: #ffff00 }
small { font-size: 0.83em }
sub { vertical-align: sub; font-size: 0.75em }
sup { vertical-align: super; font-size: 0.75em }
code, pre { font-family: monospace }
pre { white-space: pre }
hr { border-top: 1px solid #808080; margin: 0.5em 0 }
fieldset { border: 1px solid #808080; padding: 6pt 9pt; margin: 0 }
legend { font-weight: bold; margin-bottom: 4pt }
table { display: table; border-spacing: 2px }
thead { display: table-header-group }
tbody { display: table-row-group }
tfoot { display: table-footer-group }
tr { display: table-row }
td, th { display: table-cell; padding: 1px; vertical-align: middle }
th { text-align: center }
input, select, textarea { font-size: 10pt; font-weight: normal; font-style: normal; color: black;
  text-align: left; border: 1px solid #767676; padding: 2pt 3pt; box-sizing: border-box; line-height: normal;
  text-decoration: none; text-transform: none; white-space: normal; vertical-align: baseline }
input[type=checkbox], input[type=radio] { width: 10pt; height: 10pt; padding: 0; margin: 0 2pt;
  vertical-align: middle }
[data-signature] { display: inline-block; width: 200pt; height: 45pt; box-sizing: border-box;
  border-bottom: 1px solid #767676 }
`

var allowedTags = map[string]bool{}

func init() {
	for t := range strings.FieldsSeq(`html body div p section article header footer main nav aside address form
		fieldset legend blockquote dl dt dd h1 h2 h3 h4 h5 h6 ul ol li pre hr figure figcaption span label a b strong
		i em cite u ins s del mark small sub sup code abbr time br img table thead tbody tfoot tr td th input select
		textarea head style title meta link`) {
		allowedTags[t] = true
	}
}

type rule struct {
	css.Rule
	origin int
}

// Source is an HTML document to lay out.
type Source struct {
	Root  *html.Node
	Files fs.FS // images and style sheets, may be nil
	// Problems were found before and are reported together with new ones.
	Problems []string
}

type builder struct {
	files    fs.FS
	fonts    *fonts.Set
	rules    []rule
	problems *problems
	labels   map[string]string // text of <label for=...>
	ids      map[string]bool
	names    map[string]FieldType
	radios   map[string]bool // group and value of each button
	checked  map[string]bool // groups with a checked button
	readOnly map[string]bool // whether the buttons of a radio group are read-only
	page     []css.Declaration
	rootSize float64
	header   *box
	footer   *box
	title    string
	lang     string
	images   map[string]*Image
}

func attr(n *html.Node, key string) string {
	v, _ := lookup(n, key)
	return v
}

func lookup(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		if n.Type == html.ElementNode && (n.Data == "select" || n.Data == "textarea") {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c)
	}
	return b.String()
}

func (b *builder) addSheet(src string, origin int) {
	sheet, err := css.Parse(src)
	if err != nil {
		b.problems.add("%v", err)
		return
	}
	for _, r := range sheet.Rules {
		b.rules = append(b.rules, rule{r, origin})
		// Check rules that match nothing, too.
		scratch := rootStyle()
		for _, d := range r.Declarations {
			if err := scratch.apply(d, 12, 12); err != nil {
				b.problems.add("css: %v (in %q)", err, collapse(r.Text))
			}
		}
	}
	b.page = append(b.page, sheet.Page...)
}

// scan collects style sheets, labels and document properties.
func (b *builder) scan(n *html.Node) {
	if n.Type == html.ElementNode {
		b.checkAttrs(n)
		if id := attr(n, "id"); id != "" {
			if b.ids[id] {
				b.problems.add("id %q is used more than once", id)
			}
			b.ids[id] = true
		}
		switch n.Data {
		case "html":
			b.lang = attr(n, "lang")
		case "title":
			b.title = collapse(textOf(n))
		case "style":
			b.addSheet(textOf(n), 1)
		case "link":
			if strings.EqualFold(attr(n, "rel"), "stylesheet") {
				data, err := b.load(attr(n, "href"))
				if err != nil {
					b.problems.add("style sheet: %v", err)
				} else {
					b.addSheet(string(data), 1)
				}
			}
		case "label":
			if id := attr(n, "for"); id != "" {
				b.labels[id] = strings.TrimRight(collapse(textOf(n)), " :*")
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.scan(c)
	}
}

// load reads a local file or a data URI. Nothing is ever fetched from the
// network.
func (b *builder) load(ref string) ([]byte, error) {
	if ref == "" {
		return nil, fmt.Errorf("the reference is empty")
	}
	if rest, ok := strings.CutPrefix(ref, "data:"); ok {
		meta, data, ok := strings.Cut(rest, ",")
		if !ok {
			return nil, fmt.Errorf("broken data URI")
		}
		if strings.HasSuffix(meta, ";base64") {
			return base64.StdEncoding.DecodeString(collapseAll(data))
		}
		s, err := url.PathUnescape(data)
		return []byte(s), err
	}
	u, err := url.Parse(ref)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "" && u.Scheme != "file" || u.Host != "" {
		return nil, fmt.Errorf("%q is remote, only local files and data URIs are supported", ref)
	}
	if b.files == nil {
		return nil, fmt.Errorf("cannot read %q because Options.Files is not set", ref)
	}
	name := path.Clean(u.Path)
	if !fs.ValidPath(name) {
		return nil, fmt.Errorf("%q is outside of the base directory", ref)
	}
	return fs.ReadFile(b.files, name)
}

func collapseAll(s string) string { return strings.Join(strings.Fields(s), "") }

func (b *builder) styleFor(n *html.Node, parent *Style) *Style {
	type match struct {
		d     css.Declaration
		rank  [5]int
		order int
	}
	var matches []match
	add := func(decls []css.Declaration, origin int, spec [3]int) {
		for _, d := range decls {
			imp := 0
			if d.Important {
				imp = 1
			}
			matches = append(matches, match{d, [5]int{imp, origin, spec[0], spec[1], spec[2]}, len(matches)})
		}
	}
	for _, r := range b.rules {
		best, ok := [3]int{}, false
		for _, sel := range r.Selectors {
			if sel.Match(n) {
				sp := [3]int(sel.Specificity())
				if !ok || less3(best, sp) {
					best, ok = sp, true
				}
			}
		}
		if ok {
			add(r.Declarations, r.origin, best)
		}
	}
	if inline, ok := lookup(n, "style"); ok {
		decls, err := css.ParseDeclarations(inline)
		if err != nil {
			b.problems.add("%v (in the style attribute of <%s>)", err, n.Data)
		}
		add(decls, 2, [3]int{})
	}
	sort.SliceStable(matches, func(i, j int) bool {
		x, y := matches[i].rank, matches[j].rank
		for k := range x {
			if x[k] != y[k] {
				return x[k] < y[k]
			}
		}
		return matches[i].order < matches[j].order
	})

	s := parent.inherit()
	parentSize := parent.FontSize
	// Font size first, because em units in other properties refer to it.
	for pass := range 2 {
		for _, m := range matches {
			if (m.d.Property == "font-size") != (pass == 0) {
				continue
			}
			// Style sheets were already checked when they were read.
			if err := s.apply(m.d, parentSize, b.rootSize); err != nil && m.rank[1] == 2 {
				b.problems.add("css: %v (on <%s>)", err, n.Data)
			}
		}
		if pass == 0 && n.Data == "html" {
			b.rootSize = s.FontSize
		}
	}
	s.finish()
	return s
}

func less3(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func describe(n *html.Node) string {
	s := n.Data
	if id := attr(n, "id"); id != "" {
		s += " id=" + strconv.Quote(id)
	} else if name := attr(n, "name"); name != "" {
		s += " name=" + strconv.Quote(name)
	} else if name := attr(n, "data-signature"); name != "" {
		s += " data-signature=" + strconv.Quote(name)
	}
	return "<" + s + ">"
}

// build converts an element. It returns nil if the element is not shown.
func (b *builder) build(n *html.Node, parent *Style, href string) *box {
	if n.Type == html.TextNode {
		return &box{kind: kindText, text: n.Data, style: parent, href: href}
	}
	if n.Type != html.ElementNode {
		return nil
	}
	if n.Data == "script" || n.Data == "noscript" {
		b.problems.add("<%s> is not supported: penready does not run JavaScript", n.Data)
		return nil
	}
	if !allowedTags[n.Data] {
		b.problems.add("element <%s> is not supported", n.Data)
		return nil
	}
	style := b.styleFor(n, parent)
	if style.Display == "none" {
		return nil
	}
	bx := &box{tag: n.Data, style: style, id: attr(n, "id"), href: href, colspan: 1, rowspan: 1}

	if anchor, ok := lookup(n, "data-signature"); ok {
		b.signature(n, bx, anchor)
		return bx
	}
	if _, ok := lookup(n, "data-page-number"); ok {
		bx.kind = kindInline
		bx.children = []*box{{kind: kindText, style: style, counter: "page"}}
		return bx
	}
	if _, ok := lookup(n, "data-page-count"); ok {
		bx.kind = kindInline
		bx.children = []*box{{kind: kindText, style: style, counter: "pages"}}
		return bx
	}

	switch n.Data {
	case "br":
		bx.kind = kindBreak
		return bx
	case "img":
		b.img(n, bx)
		return bx
	case "input", "select", "textarea":
		if !b.control(n, bx) {
			return nil
		}
		return bx
	case "a":
		if v, ok := lookup(n, "href"); ok {
			var err error
			if bx.href, err = linkTarget(v); err != nil {
				b.problems.add("link to %q: %v", v, err)
			}
		}
	case "td", "th":
		if v := attr(n, "rowspan"); v != "" {
			r, err := strconv.Atoi(v)
			if err != nil || r < 1 {
				b.problems.add("rowspan=%q is not valid", v)
			} else {
				bx.rowspan = r
			}
		}
		if v := attr(n, "colspan"); v != "" {
			c, err := strconv.Atoi(v)
			if err != nil || c < 1 || c > 100 {
				b.problems.add("colspan=%q is not valid", v)
			} else {
				bx.colspan = c
			}
		}
	}

	switch style.Display {
	case "inline":
		bx.kind = kindInline
		for side := range sideNames {
			if style.edge(side) > 0 || style.Margin[side].Auto || style.Margin[side].Value > 0 {
				b.problems.add("margin, padding and border on the inline element %s are not supported, "+
					"use display: inline-block", describe(n))
				break
			}
		}
		if !style.Width.Auto || !style.Height.Auto {
			b.problems.add("width and height on the inline element %s are not supported, use display: inline-block", describe(n))
		}
	case "flex":
		bx.kind = kindFlex
	case "table":
		bx.kind = kindTable
	case "table-header-group", "table-row-group", "table-footer-group":
		bx.kind = kindGroup
	case "table-row":
		bx.kind = kindRow
	case "table-cell":
		bx.kind = kindCell
	default:
		bx.kind = kindBlock
	}

	number := 1
	if v := attr(n, "start"); v != "" && n.Data == "ol" {
		i, err := strconv.Atoi(v)
		if err != nil {
			b.problems.add("start=%q on <ol> is not valid", v)
		}
		number = i
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			_, isHeader := lookup(c, "data-page-header")
			_, isFooter := lookup(c, "data-page-footer")
			if isHeader || isFooter {
				b.repeated(c, style, isHeader)
				continue
			}
		}
		child := b.build(c, style, bx.href)
		if child == nil {
			continue
		}
		if child.style.Display == "list-item" && child.kind == kindBlock {
			switch child.style.ListType {
			case "disc":
				child.marker = "disc"
			case "decimal":
				child.marker = strconv.Itoa(number) + "."
			case "lower-alpha":
				child.marker = alpha(number) + "."
			}
			number++
		}
		bx.children = append(bx.children, child)
	}
	b.checkStructure(bx)
	return bx
}

// linkTarget checks the address of a link. It returns it in the form that PDF
// needs, which allows only ASCII characters.
func linkTarget(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "#") {
		return ref, nil
	}
	u, err := url.Parse(ref)
	if err != nil {
		return "", errors.Unwrap(err)
	}
	switch u.Scheme {
	case "":
		return "", errors.New("a PDF has no base address, use a full one such as https://example.com/page")
	case "http", "https":
		if u.Hostname() == "" {
			return "", errors.New("the address has no host")
		}
		if host := u.Hostname(); strings.IndexFunc(host, func(r rune) bool { return r > '~' }) >= 0 {
			ascii, err := idna.Lookup.ToASCII(host)
			if err != nil {
				return "", err
			}
			ref = strings.Replace(ref, host, ascii, 1)
		}
	case "mailto", "tel":
	default:
		return "", fmt.Errorf("%s: is not supported, only http, https, mailto, tel and #id", u.Scheme)
	}
	var b strings.Builder
	for i := range len(ref) {
		if c := ref[i]; c <= ' ' || c > '~' {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

func alpha(n int) string {
	var s string
	for n > 0 {
		n--
		s = string(rune('a'+n%26)) + s
		n /= 26
	}
	return s
}

func (b *builder) repeated(n *html.Node, parent *Style, header bool) {
	names := len(b.names)
	bx := b.build(n, parent, "")
	if bx == nil {
		return
	}
	if len(b.names) != names {
		b.problems.add("form fields in a repeated page header or footer are not supported")
	}
	switch {
	case header && b.header == nil:
		b.header = bx
	case !header && b.footer == nil:
		b.footer = bx
	default:
		b.problems.add("there can be only one data-page-header and one data-page-footer")
	}
}

func blank(b *box) bool {
	return b.kind == kindText && b.counter == "" && strings.Trim(b.text, " \t\r\n\f") == ""
}

// checkStructure removes white space between table parts and flex items and
// reports content in places where it cannot be laid out.
func (b *builder) checkStructure(bx *box) {
	var want func(*box) bool
	switch bx.kind {
	case kindInline:
		for _, c := range bx.children {
			if !c.inline() {
				b.problems.add("block element <%s> inside the inline element <%s> is not supported", c.tag, bx.tag)
			}
		}
		return
	case kindTable:
		want = func(c *box) bool { return c.kind == kindGroup || c.kind == kindRow }
	case kindGroup:
		want = func(c *box) bool { return c.kind == kindRow }
	case kindRow:
		want = func(c *box) bool { return c.kind == kindCell }
	case kindFlex:
		var out []*box
		for _, c := range bx.children {
			if blank(c) {
				continue
			}
			if c.inline() {
				if c.kind != kindImage && c.kind != kindField {
					wrapper := *c.style.inherit()
					wrapper.Display = "block"
					c = &box{kind: kindBlock, tag: c.tag, style: &wrapper, children: []*box{c}, colspan: 1}
				}
			}
			out = append(out, c)
		}
		bx.children = out
		return
	default:
		for _, c := range bx.children {
			if c.kind == kindGroup || c.kind == kindRow || c.kind == kindCell {
				b.problems.add("<%s> must be inside a table", c.tag)
			}
		}
		return
	}
	out := bx.children[:0]
	for _, c := range bx.children {
		switch {
		case want(c):
			out = append(out, c)
		case !blank(c):
			b.problems.add("content directly inside <%s> must be in a table cell", bx.tag)
		}
	}
	bx.children = out
	if bx.kind != kindRow {
		b.placeCells(bx.children)
	}
}

// placeCells finds the columns of the cells in a part of a table. A cell takes
// the first column that is not covered by a cell of a row above.
func (b *builder) placeCells(rows []*box) {
	var covered []int // for each column, the number of rows from here on
	for r, row := range rows {
		if row.kind != kindRow {
			covered = nil // a group, which was already looked at
			continue
		}
		left := 1 // rows in this part of the table, from this one on
		for r+left < len(rows) && rows[r+left].kind == kindRow {
			left++
		}
		col := 0
		for _, c := range row.children {
			for col < len(covered) && covered[col] > 0 {
				col++
			}
			c.col = col
			if c.rowspan > left {
				b.problems.add("rowspan=\"%d\" on <%s> reaches below the last row of its part of the table", c.rowspan, c.tag)
				c.rowspan = left
			}
			for range c.colspan {
				if col == len(covered) {
					covered = append(covered, 0)
				}
				if covered[col] > 0 {
					b.problems.add("a <%s> with colspan=\"%d\" overlaps a cell with rowspan from a row above", c.tag, c.colspan)
				}
				covered[col] = max(covered[col], c.rowspan)
				col++
			}
		}
		for i := range covered {
			covered[i] = max(0, covered[i]-1)
		}
	}
}

func (b *builder) img(n *html.Node, bx *box) {
	bx.kind = kindImage
	src := attr(n, "src")
	bx.image = b.images[src]
	if bx.image == nil {
		img, err := b.decode(src)
		if err != nil {
			if len(src) > 40 {
				src = src[:37] + "..."
			}
			b.problems.add("image %q: %v", src, err)
			img = &Image{Width: 1, Height: 1}
		}
		b.images[attr(n, "src")] = img
		bx.image = img
	}
	for _, dim := range []struct {
		name string
		dst  *css.Length
	}{{"width", &bx.style.Width}, {"height", &bx.style.Height}} {
		if v := attr(n, dim.name); v != "" && dim.dst.Auto {
			px, err := css.ParseFloat(v)
			if err != nil || px <= 0 {
				b.problems.add("%s=%q on <img> is not valid", dim.name, v)
				continue
			}
			*dim.dst = css.Pt(px * 0.75)
		}
	}
}

// maxPixels is the largest image that is decoded. JPEG files that are copied
// into the PDF as they are have no limit.
const maxPixels = 25_000_000

func (b *builder) decode(src string) (*Image, error) {
	data, err := b.load(src)
	if err != nil {
		return nil, err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("only PNG, JPEG and GIF images are supported (%w)", err)
	}
	if cfg.Width < 1 || cfg.Height < 1 {
		return nil, errors.New("the image is empty")
	}
	img := &Image{Width: cfg.Width, Height: cfg.Height, Orientation: 1}
	if format == "jpeg" {
		img.Orientation = orientation(data)
	}
	if img.Orientation >= 5 {
		img.Width, img.Height = cfg.Height, cfg.Width
	}
	// PDF viewers can show JPEG files, but not all of them know those with RGB.
	if format == "jpeg" && cfg.ColorModel != color.RGBAModel {
		img.JPEG, img.Colors = data, cfg.ColorModel
	} else {
		// A small file can describe a huge image, which would need all memory.
		if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
			return nil, fmt.Errorf("the image has %d x %d pixels, more than the limit of %d million; make it smaller",
				cfg.Width, cfg.Height, maxPixels/1_000_000)
		}
		pic, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		rgba := image.NewNRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
		for y := 0; y < cfg.Height; y++ {
			for x := 0; x < cfg.Width; x++ {
				rgba.Set(x, y, pic.At(pic.Bounds().Min.X+x, pic.Bounds().Min.Y+y))
			}
		}
		img.Pixels = rgba
	}
	return img, nil
}

// fieldName registers the name of a form field and checks it.
func (b *builder) fieldName(n *html.Node, name string, t FieldType) {
	if name == "" {
		b.problems.add("%s needs a name", describe(n))
		return
	}
	if strings.Contains(name, ".") {
		b.problems.add("field name %q must not contain a dot, PDF uses it to separate levels", name)
	}
	if old, ok := b.names[name]; ok && (old != FieldRadio || t != FieldRadio) {
		b.problems.add("field name %q is used more than once", name)
	}
	b.names[name] = t
}

func (b *builder) signature(n *html.Node, bx *box, name string) {
	b.fieldName(n, name, FieldSignature)
	bx.kind = kindField
	bx.field = &Field{
		Type: FieldSignature, Name: name, Label: b.label(n), Anchor: b.anchor(n),
		Color: bx.style.Color, FontSize: bx.style.FontSize,
	}
	if n.FirstChild != nil && strings.TrimSpace(textOf(n)) != "" {
		b.problems.add("the signature placeholder %q must be empty", name)
	}
}

// anchor returns the hidden text for e-signature platforms. It is written in
// the default font.
func (b *builder) anchor(n *html.Node) string {
	v, ok := lookup(n, "data-anchor")
	if !ok {
		return ""
	}
	if strings.TrimSpace(v) == "" {
		b.problems.add("data-anchor on %s is empty", describe(n))
		return ""
	}
	face, err := b.fonts.Find([]string{fonts.DefaultFamily}, false, false)
	if err == nil {
		_, err = face.Width(v)
	}
	if err != nil {
		b.problems.add("data-anchor on %s: %v", describe(n), err)
	}
	return v
}

func (b *builder) label(n *html.Node) string {
	for _, a := range []string{"title", "aria-label"} {
		if v := collapse(attr(n, a)); v != "" {
			return v
		}
	}
	if v := b.labels[attr(n, "id")]; v != "" && attr(n, "id") != "" {
		return v
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == "label" {
			if v := strings.TrimRight(collapse(textOf(p)), " :*"); v != "" {
				return v
			}
		}
	}
	return collapse(attr(n, "placeholder"))
}

func has(n *html.Node, key string) bool {
	_, ok := lookup(n, key)
	return ok
}

// control converts a form control. It reports whether it is visible.
func (b *builder) control(n *html.Node, bx *box) bool {
	s := bx.style
	f := &Field{
		Name: attr(n, "name"), Value: attr(n, "value"), Label: b.label(n),
		Required: has(n, "required"), ReadOnly: has(n, "readonly") || has(n, "disabled"),
		Anchor: b.anchor(n), FontSize: s.FontSize, Color: s.Color, Align: s.Align,
	}
	if f.Name == "" {
		f.Name = attr(n, "id")
	}
	bx.kind, bx.field = kindField, f
	if v := attr(n, "maxlength"); v != "" {
		m, err := strconv.Atoi(v)
		if err != nil || m < 1 {
			b.problems.add("maxlength=%q on %s is not valid", v, describe(n))
		}
		f.MaxLength = m
	}
	size := func(key string, fallback int) int {
		s := attr(n, key)
		if s == "" {
			return fallback
		}
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			b.problems.add("%s=%q on %s is not valid", key, s, describe(n))
			return fallback
		}
		return v
	}

	switch n.Data {
	case "textarea":
		f.Multiline = true
		f.Value = strings.TrimPrefix(strings.ReplaceAll(textOf(n), "\r\n", "\n"), "\n")
		f.rows, f.cols = size("rows", 2), size("cols", 20)
	case "select":
		f.Type = FieldSelect
		if has(n, "multiple") {
			b.problems.add("<select multiple> is not supported")
		}
		b.options(n, f)
		if len(f.Options) == 0 {
			b.problems.add("%s has no options", describe(n))
		}
	default:
		switch t := strings.ToLower(attr(n, "type")); t {
		case "", "text", "email", "tel", "url", "number", "date", "password":
			f.Password = t == "password"
			f.cols = size("size", 20)
		case "checkbox", "radio":
			f.Type = FieldCheckbox
			if t == "radio" {
				f.Type = FieldRadio
			}
			f.Checked = has(n, "checked")
			if f.Value == "" {
				f.Value = "on"
			}
		case "hidden":
			return false
		default:
			b.problems.add("<input type=%q> is not supported", t)
			return false
		}
	}
	if f.Type == FieldText || f.Type == FieldSelect {
		shown := []string{f.Value}
		if f.Type == FieldSelect {
			shown = nil
			for _, o := range f.Options {
				shown = append(shown, o.Label)
			}
		}
		for _, s := range shown {
			if !f.Multiline && strings.ContainsRune(s, '\n') {
				b.problems.add("field %q: a line break is not supported in a single-line field", f.Name)
			}
			if _, err := fonts.EncodeHelvetica(s); err != nil {
				b.problems.add("field %q: %v", f.Name, err)
			}
		}
	}
	if n := len([]rune(f.Value)); f.MaxLength > 0 && n > f.MaxLength {
		b.problems.add("the value of field %q has %d characters, more than maxlength=%d", f.Name, n, f.MaxLength)
	}
	if f.Password && f.Value != "" {
		b.problems.add("password field %q must not have a value, it would be readable in the PDF", f.Name)
	}
	if f.Type == FieldRadio {
		key := f.Name + "\x00" + f.Value
		if b.radios[key] {
			b.problems.add("radio group %q has the value %q more than once", f.Name, f.Value)
		}
		b.radios[key] = true
		if f.Checked {
			if b.checked[f.Name] {
				b.problems.add("radio group %q has more than one checked button", f.Name)
			}
			b.checked[f.Name] = true
		}
		// PDF can only make the whole group read-only.
		if old, ok := b.readOnly[f.Name]; ok && old != f.ReadOnly {
			b.problems.add("radio group %q has buttons with and without readonly or disabled, "+
				"PDF can only make the whole group read-only", f.Name)
		}
		b.readOnly[f.Name] = f.ReadOnly
	}
	if (f.Type == FieldRadio || f.Type == FieldCheckbox) && f.Value == "Off" {
		b.problems.add("the value \"Off\" of field %q is reserved in PDF", f.Name)
	}
	b.fieldName(n, f.Name, f.Type)
	return true
}

func (b *builder) options(n *html.Node, f *Field) {
	selected := -1
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if c.Data != "option" {
				walk(c)
				continue
			}
			label := collapse(textOf(c))
			value, ok := lookup(c, "value")
			if !ok {
				value = label
			}
			if has(c, "selected") {
				selected = len(f.Options)
			}
			f.Options = append(f.Options, Option{Value: value, Label: label})
		}
	}
	walk(n)
	if selected < 0 {
		selected = 0
	}
	if len(f.Options) == 0 {
		return
	}
	// An option without a value stands for "nothing selected". DocuSign prints
	// such an option onto the page, below the field, so none may be left.
	var kept []Option
	for i, o := range f.Options {
		if o.Value == "" {
			if f.Required {
				continue // not a valid choice
			}
			o.Value = o.Label
		}
		if i == selected {
			f.Value = o.Value
		}
		kept = append(kept, o)
	}
	f.Options = kept
}
