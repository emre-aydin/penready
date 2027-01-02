package layout

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"math"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/emre-aydin/penready/internal/css"
	"github.com/emre-aydin/penready/internal/fonts"
)

func try(t *testing.T, src string) (*Document, error) {
	t.Helper()
	set, err := fonts.NewSet()
	if err != nil {
		t.Fatal(err)
	}
	root, err := html.Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	return Layout(Source{Root: root}, set)
}

// render uses pages of 200 x 200 points without margins, and lines of 10 points.
func render(t *testing.T, body string) *Document {
	t.Helper()
	doc, err := try(t, `<style>@page { size: 200pt 200pt; margin: 0 } body { font-size: 8pt; line-height: 10pt }
		p { margin: 0 }</style>`+body)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func find(t *testing.T, doc *Document, text string) (page int, op Op) {
	t.Helper()
	for i, ops := range doc.Pages {
		for _, op := range ops {
			if op.Kind == OpText && strings.Contains(op.Text, text) {
				return i, op
			}
		}
	}
	t.Fatalf("text %q not found", text)
	return 0, Op{}
}

func count(doc *Document, page int, match func(Op) bool) int {
	n := 0
	for _, op := range doc.Pages[page] {
		if match(op) {
			n++
		}
	}
	return n
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.05 }

func TestMarginsCollapse(t *testing.T) {
	doc := render(t, `<p style="margin-bottom:20pt">one</p><div><p style="margin-top:30pt">two</p></div><p>three</p>`)
	_, one := find(t, doc, "one")
	_, two := find(t, doc, "two")
	_, three := find(t, doc, "three")
	if !near(two.Y-one.Y, 40) || !near(three.Y-two.Y, 10) {
		t.Errorf("distances %.2f and %.2f, want 40 and 10", two.Y-one.Y, three.Y-two.Y)
	}
}

func TestLinesStayInsideTheBox(t *testing.T) {
	doc := render(t, `<p style="width:80pt">`+strings.Repeat("some words and averyveryveryverylongwordwithoutspaces ", 5)+`</p>`)
	for _, op := range doc.Pages[0] {
		if op.X+op.W > 80.1 {
			t.Errorf("%q ends at %.1f", op.Text, op.X+op.W)
		}
	}
}

func TestWhiteSpace(t *testing.T) {
	doc := render(t, "<p>a <b> b</b>\n c</p><pre>x\n  y</pre>")
	var got []string
	for _, op := range doc.Pages[0] {
		got = append(got, op.Text)
	}
	if s := strings.Join(got, "|"); s != "a |b| c|x|  y" {
		t.Errorf("got %q", s)
	}
}

func TestAlignment(t *testing.T) {
	doc := render(t, `<p style="text-align:right">r</p><p style="text-align:center">c</p>`)
	_, r := find(t, doc, "r")
	_, c := find(t, doc, "c")
	if !near(r.X+r.W, 200) || !near(c.X+c.W/2, 100) {
		t.Errorf("right edge %.2f, centre %.2f", r.X+r.W, c.X+c.W/2)
	}
}

func TestBoxIsSplitAcrossPages(t *testing.T) {
	doc := render(t, `<div style="border:2pt solid red">`+strings.Repeat("<p>x</p>", 45)+`</div>`)
	if len(doc.Pages) != 3 {
		t.Fatalf("got %d pages", len(doc.Pages))
	}
	red := css.Color{R: 255}
	horizontal := func(op Op) bool { return op.Kind == OpRect && op.Color == red && op.W > 100 }
	for page, want := range []int{1, 0, 1} { // top edge, none, bottom edge
		if n := count(doc, page, horizontal); n != want {
			t.Errorf("page %d has %d horizontal borders, want %d", page+1, n, want)
		}
		if n := count(doc, page, func(op Op) bool { return op.Kind == OpRect && op.Color == red && op.W < 3 }); n != 2 {
			t.Errorf("page %d has %d vertical borders", page+1, n)
		}
		for _, op := range doc.Pages[page] {
			if op.Y < -0.05 || op.Y+op.H > 200.05 {
				t.Errorf("page %d: operation outside of the page: %+v", page+1, op)
			}
		}
	}
}

func TestTableRowsAreNotSplitAndHeaderRepeats(t *testing.T) {
	var rows strings.Builder
	for i := range 20 {
		_, _ = fmt.Fprintf(&rows, "<tr><td>row%02da<br>row%02db</td></tr>", i, i)
	}
	doc := render(t, `<table><thead><tr><th>Head</th></tr></thead>`+rows.String()+`</table>`)
	if len(doc.Pages) < 3 {
		t.Fatalf("got %d pages", len(doc.Pages))
	}
	for i := range 20 {
		a, _ := find(t, doc, fmt.Sprintf("row%02da", i))
		b, _ := find(t, doc, fmt.Sprintf("row%02db", i))
		if a != b {
			t.Errorf("row %d is split between pages %d and %d", i, a+1, b+1)
		}
	}
	for page := range doc.Pages {
		if n := count(doc, page, func(op Op) bool { return op.Text == "Head" }); n != 1 {
			t.Errorf("page %d has %d headers", page+1, n)
		}
	}
}

func TestRowHigherThanAPage(t *testing.T) {
	doc := render(t, `<table><tr><td>`+strings.Repeat("a<br>", 50)+`end</td><td>b</td></tr></table>`)
	if page, _ := find(t, doc, "end"); page != 2 {
		t.Errorf("end is on page %d", page+1)
	}
}

func TestPageBreaks(t *testing.T) {
	fill := func(n int) string { return strings.Repeat("<p>x</p>", n) }
	doc := render(t, fill(19)+`<h5 style="margin:0">Title</h5><p>text</p><p>text</p>`)
	if page, _ := find(t, doc, "Title"); page != 1 {
		t.Error("heading is separated from its text")
	}
	doc = render(t, fill(15)+`<div style="break-inside:avoid">`+fill(8)+`last</div>`)
	if n := count(doc, 0, func(op Op) bool { return op.Text == "x" }); n != 15 {
		t.Errorf("break-inside: avoid was ignored, %d lines on page 1", n)
	}
	doc = render(t, `<p>a</p><p style="break-before:page">b</p><p style="page-break-after:always">c</p>`)
	if page, _ := find(t, doc, "c"); page != 1 || len(doc.Pages) != 2 {
		t.Errorf("c on page %d of %d", page+1, len(doc.Pages))
	}
}

// The README describes these rules.
func TestBreakInsideAvoid(t *testing.T) {
	const avoid = "{ break-inside: avoid }"
	table := func(rows int) string {
		return "<table>" + strings.Repeat("<tr><td>row</td></tr>", rows) + "</table>"
	}
	flex := `<div class="flex"><div class="item">` + strings.Repeat("<div>row</div>", 8) + `</div><div class="item">side</div></div>`
	for _, tt := range []struct {
		name, css, body string
		want            []int // rows on each page
	}{
		{"table without the rule", "", table(8), []int{5, 3}},
		{"table", "table " + avoid, table(8), []int{0, 8}},
		{"table higher than a page", "table " + avoid, table(30), []int{5, 20, 5}},
		{"flex row without the rule", "", flex, []int{5, 3}},
		{"flex item", ".item " + avoid, flex, []int{5, 3}},
		{"flex container", ".flex " + avoid, flex, []int{0, 8}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 20 lines fit on a page, and 15 of them are taken.
			doc := render(t, `<style>table { border-collapse: collapse } td { padding: 0 } .flex { display: flex } `+tt.css+`</style>`+
				strings.Repeat("<p>x</p>", 15)+tt.body)
			var got []int
			for page := range doc.Pages {
				got = append(got, count(doc, page, func(op Op) bool { return op.Text == "row" }))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("rows per page: got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPageHeaderAndFooter(t *testing.T) {
	doc := render(t, `<div data-page-header>H</div>`+strings.Repeat("<p>x</p>", 40)+
		`<div data-page-footer>F<span data-page-number></span>of<span data-page-count></span></div>`)
	if len(doc.Pages) != 3 { // 18 lines fit
		t.Fatalf("got %d pages", len(doc.Pages))
	}
	for i := range doc.Pages {
		if n := count(doc, i, func(op Op) bool { return op.Text == fmt.Sprint(i+1) }); n < 1 {
			t.Errorf("page %d has no number", i+1)
		}
		for _, op := range doc.Pages[i] {
			if op.Text == "x" && (op.Y < 10 || op.Y > 190) {
				t.Errorf("text at %.1f overlaps the header or footer", op.Y)
			}
		}
	}
}

func TestFlex(t *testing.T) {
	doc := render(t, `<div style="display:flex;gap:10pt"><div style="flex:1">a</div><div style="flex:0 0 50pt">b</div><div style="flex:1">c</div></div>
		<div style="display:flex;justify-content:space-between"><div>l</div><div>r</div></div>`)
	for text, x := range map[string]float64{"a": 0, "b": 75, "c": 135, "l": 0} {
		if _, op := find(t, doc, text); !near(op.X, x) {
			t.Errorf("%s at %.2f, want %.2f", text, op.X, x)
		}
	}
	if _, r := find(t, doc, "r"); !near(r.X+r.W, 200) {
		t.Errorf("r ends at %.2f", r.X+r.W)
	}
}

func TestTableColumns(t *testing.T) {
	doc := render(t, `<style>table{width:100%;border-collapse:collapse} td{padding:0}</style>
		<table><tr><td style="width:25%">a</td><td>b</td></tr><tr><td colspan="2" style="text-align:right">c</td></tr></table>`)
	_, b := find(t, doc, "b")
	_, c := find(t, doc, "c")
	if !near(b.X, 50) || !near(c.X+c.W, 200) {
		t.Errorf("b at %.2f, c ends at %.2f", b.X, c.X+c.W)
	}
}

func TestRowspan(t *testing.T) {
	const css = `<style>@page { size: 320pt 320pt; margin: 10pt } body { margin: 0; font-size: 10pt; line-height: 10pt }
		table { border-spacing: 2pt } td, th { padding: 0; vertical-align: top }</style>`
	at := func(doc *Document, text string) (x, y float64) {
		t.Helper()
		page, op := find(t, doc, text)
		return op.X, op.Y + 320*float64(page)
	}

	// b is next to a. c is covered by a on the left, and d fits below a.
	doc := render(t, css+`<table><tr><td rowspan="2">a<td>b<tr><td>c<tr><td>d<td>e</table>`)
	ax, ay := at(doc, "a")
	bx, by := at(doc, "b")
	cx, cy := at(doc, "c")
	dx, dy := at(doc, "d")
	if !near(ay, by) || !near(bx, cx) || !near(ax, dx) || !near(cy, by+12) || !near(dy, cy+12) {
		t.Errorf("a %v %v, b %v %v, c %v %v, d %v %v", ax, ay, bx, by, cx, cy, dx, dy)
	}

	// A high cell makes its rows higher, and its content can be in the middle.
	doc = render(t, css+`<table><tr><td rowspan="2" style="height:62pt;vertical-align:middle">a<td>b<tr><td>c<tr><td>d</table>`)
	_, ay = at(doc, "a")
	_, by = at(doc, "b")
	_, cy = at(doc, "c")
	_, dy = at(doc, "d")
	if !near(cy, by+32) || !near(dy, by+64) || !near(ay, by+26) {
		t.Errorf("rows at %v, %v and %v, the cell at %v", by, cy, dy, ay)
	}

	// Joined rows move to the next page together, below the repeated header.
	doc = render(t, css+`<table><thead><tr><th rowspan="2">h<th>i<tr><th>j</thead><tr style="height:200pt"><td>x
		<tr style="height:30pt"><td rowspan="2">a<td>b<tr style="height:60pt"><td>c</table>`)
	if len(doc.Pages) != 2 {
		t.Fatalf("%d pages", len(doc.Pages))
	}
	for _, text := range []string{"h", "i", "j", "a", "b", "c"} {
		if n := count(doc, 1, func(op Op) bool { return op.Text == text }); n != 1 {
			t.Errorf("%q is on the second page %d times", text, n)
		}
	}
	if n := count(doc, 0, func(op Op) bool { return op.Text == "a" || op.Text == "b" }); n != 0 {
		t.Error("the joined rows start on the first page")
	}
}

func TestBreakAfterRow(t *testing.T) {
	pageOf := func(doc *Document, text string) int {
		page, _ := find(t, doc, text)
		return page
	}
	doc := render(t, `<table><thead><tr><th>head</thead><tr style="break-after:page"><td>a<tr><td>b
		<tr style="break-after:page"><td>c</table><p>below</p>`)
	if len(doc.Pages) != 3 || pageOf(doc, "a") != 0 || pageOf(doc, "b") != 1 || pageOf(doc, "c") != 1 || pageOf(doc, "below") != 2 {
		t.Errorf("%d pages", len(doc.Pages))
	}
	for page, want := range []int{1, 1, 0} {
		if n := count(doc, page, func(op Op) bool { return op.Text == "head" }); n != want {
			t.Errorf("page %d has %d headers, want %d", page+1, n, want)
		}
	}
	// No empty page at the end, or if the row ends just where the page does.
	doc = render(t, `<table style="border-spacing:2pt"><tr style="break-after:page"><td>a</table>`)
	if len(doc.Pages) != 1 {
		t.Errorf("%d pages, want 1", len(doc.Pages))
	}
	doc = render(t, `<style>@page { size: 300pt 300pt; margin: 50pt } body { margin: 0 }</style><table style="border-spacing:2pt">
		<tr style="height:198pt;break-after:page"><td>a<tr><td>b</table>`)
	if len(doc.Pages) != 2 {
		t.Errorf("%d pages, want 2", len(doc.Pages))
	}
	doc = render(t, `<table><tr><td rowspan="2">a<td>b<tr style="break-after:page"><td>c<tr><td>d</table>`)
	if len(doc.Pages) != 2 || pageOf(doc, "c") != 0 || pageOf(doc, "d") != 1 {
		t.Errorf("after joined rows: %d pages", len(doc.Pages))
	}
}

func TestBreakAroundRowGroup(t *testing.T) {
	for html, want := range map[string]string{
		`<table><tbody style="break-after:page"><tr><td>a<tr><td>b<tbody><tr><td>c</table>`:                                  "a b|c",
		`<table><tbody><tr><td>a<tbody style="break-before:page"><tr><td>b<tr><td>c</table>`:                                 "a|b c",
		`<table><tbody style="break-after:page"><tr><td>a<tbody style="break-before:page"><tr><td>b</table>`:                 "a|b",
		`<table><tbody style="break-after:page"><tr><td>a</table><p>b</p>`:                                                   "a|b",
		`<table><tbody><tr><td>a<tfoot style="break-before:page"><tr><td>b</table>`:                                          "a|b",
		`<table><tbody style="break-after:page"><tr><td rowspan="2">a<td>b<tr><td>c<tbody><tr><td>d</table>`:                 "a b c|d",
		`<style>tbody { break-before: page }</style><p>x</p><table><thead><tr><th>h<tbody><tr><td>a<tbody><tr><td>b</table>`: "x|h a|h b",
		// No empty page before or after the table.
		`<table style="border-spacing:2pt"><tbody style="break-before:page;break-after:page"><tr><td>a</table>`: "a",
		`<table style="border-spacing:2pt"><tr style="break-before:page"><td>a</table>`:                         "a",
		`<p>x</p><table><thead><tr><th>h<tbody><tr style="break-before:page"><td>a</table>`:                     "x|h a",
	} {
		if got := pageTexts(render(t, html)); got != want {
			t.Errorf("%s: got %q, want %q", html, got, want)
		}
	}
	// Rows of a group with break-after: avoid stay with the next one.
	doc := render(t, `<style>@page { size: 300pt 300pt; margin: 50pt } body { margin: 0 }</style><table>
		<tr style="height:120pt"><td>a<tbody style="break-after:avoid"><tr style="height:40pt"><td>b<tbody><tr style="height:60pt"><td>c</table>`)
	if page, _ := find(t, doc, "b"); len(doc.Pages) != 2 || page != 1 {
		t.Errorf("break-after: avoid: b is on page %d of %d", page+1, len(doc.Pages))
	}
}

func TestKeepRowGroup(t *testing.T) {
	// A page is 200pt high.
	const css = `<style>@page { size: 300pt 300pt; margin: 50pt } body, p, h1 { margin: 0; font-size: 10pt }
		table { border-spacing: 0 } td, th { padding: 0 } .keep { break-inside: avoid } .next { break-after: avoid }
		tr { height: 50pt } .low { height: 20pt }</style>`
	for html, want := range map[string]string{
		`<table><tbody><tr><td>a<tr><td>b<tbody><tr><td>c<tr><td>d<tr><td>e</table>`:              "a b c d|e",
		`<table><tbody><tr><td>a<tr><td>b<tbody class="keep"><tr><td>c<tr><td>d<tr><td>e</table>`: "a b|c d e",
		// With the repeated header, and with the header at the start of the table.
		`<table><thead><tr class="low"><th>h<tbody><tr><td>a<tr><td>b<tbody class="keep"><tr><td>c<tr><td>d</table>`:         "h a b|h c d",
		`<div style="height:100pt">x</div><table><thead><tr class="low"><th>h<tbody class="keep"><tr><td>a<tr><td>b</table>`: "x|h a b",
		// Higher than a page, also only because of the header: split where the page ends.
		`<table><tbody><tr><td>a<tbody class="keep"><tr><td>b<tr><td>c<tr><td>d<tr><td>e<tr><td>f</table>`:                    "a b c d|e f",
		`<table><thead><tr class="low"><th>h<tbody><tr><td>a<tbody class="keep"><tr><td>b<tr><td>c<tr><td>d<tr><td>e</table>`: "h a b c|h d e",
		// No empty page before a group that fits a page only without the spacing.
		`<table style="border-spacing:4pt"><tbody class="keep"><tr><td>a<tr><td>b<tr><td>c<tr style="height:37pt"><td>d</table>`: "a b c|d",
		// Together with joined rows, page breaks and break-after: avoid.
		`<table><tbody><tr><td>a<tr><td>b<tbody class="keep"><tr><td rowspan="2">c<td>d<tr><td>e<tr><td>f<td>g</table>`:                      "a b|c d e f g",
		`<table><tbody><tr><td>a<tr><td>b<tbody class="keep"><tr><td>c<tr style="break-after:page"><td>d<tr><td>e<tr><td>f<tr><td>g</table>`: "a b c d|e f g",
		`<table><tbody><tr><td>a<tr class="next"><td>b<tbody class="keep"><tr><td>c<tr><td>d<tr><td>e</table>`:                               "a|b c d e",
		`<table><tbody><tr><td>a<tr><td>b<tbody class="keep next"><tr><td>c<tr><td>d<tbody><tr><td>e</table>`:                                "a b|c d e",
		// A heading stays with the first group.
		`<div style="height:100pt">x</div><h1>title</h1><table><tbody class="keep"><tr><td>a<tr><td>b</table>`: "x|title a b",
		`<div style="height:100pt">x</div><h1>title</h1><table><tr><td>a<tr><td>b</table>`:                     "x title a|b",
	} {
		if got := pageTexts(render(t, css+html)); got != want {
			t.Errorf("%s: got %q, want %q", html, got, want)
		}
	}
}

// pageTexts returns the texts of a document, with a line between pages.
func pageTexts(doc *Document) string {
	var pages []string
	for _, ops := range doc.Pages {
		var texts []string
		for _, op := range ops {
			if op.Text != "" {
				texts = append(texts, op.Text)
			}
		}
		pages = append(pages, strings.Join(texts, " "))
	}
	return strings.Join(pages, "|")
}

func TestRowspanBackgroundAndBorders(t *testing.T) {
	doc := render(t, `<table style="border-collapse:collapse"><tr style="background:#ff0000"><td rowspan="2" style="border:1pt solid black">a
		<td style="border:1pt solid black">b<tr style="background:#0000ff"><td style="border:1pt solid black">c</table>`)
	_, a := find(t, doc, "a")
	_, c := find(t, doc, "c")
	covers := func(op Op, x, y float64) bool {
		return op.Kind == OpRect && op.X <= x && x <= op.X+op.W && op.Y <= y && y <= op.Y+op.H
	}
	// The cell has the color of its first row, also next to the second one.
	if n := count(doc, 0, func(op Op) bool { return op.Color.B == 255 && covers(op, a.X, c.Y) }); n != 0 {
		t.Error("the second row is drawn over the cell with rowspan")
	}
	if n := count(doc, 0, func(op Op) bool { return op.Color.R == 255 && covers(op, a.X, c.Y) }); n == 0 {
		t.Error("the first row does not reach down to the end of its cell")
	}
	// Left, middle and right, of which the last two are in two parts at most.
	if n := count(doc, 0, func(op Op) bool { return op.Kind == OpRect && near(op.W, 1) && op.H > 5 }); n != 4 {
		t.Errorf("%d vertical lines, want 4", n)
	}
}

func TestCollapsedBordersAreDrawnOnce(t *testing.T) {
	doc := render(t, `<style>table{border-collapse:collapse} td{border:1pt solid black}</style>
		<table><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>`)
	// Per cell right and bottom, plus the left and top edges of the table.
	if n := count(doc, 0, func(op Op) bool { return op.Kind == OpRect }); n != 12 {
		t.Errorf("got %d border lines, want 12", n)
	}
}

func TestLists(t *testing.T) {
	doc := render(t, `<ol start="3"><li>a<ul><li>b</li></ul></li><li>c</li></ol>`)
	find(t, doc, "3.")
	find(t, doc, "4.")
	if n := count(doc, 0, func(op Op) bool { return op.Kind == OpCircle }); n != 1 {
		t.Errorf("got %d bullets, want 1", n)
	}
}

func TestCascade(t *testing.T) {
	doc := render(t, `<style>#x { color: #000001 } p { color: #000002 } .c { color: #000003 !important }</style>
		<p id="x">one</p><p>two</p><p class="c" style="color:#000004">three</p><p style="color:#000005">four</p>`)
	for text, b := range map[string]uint8{"one": 1, "two": 2, "three": 3, "four": 5} {
		if _, op := find(t, doc, text); op.Color.B != b {
			t.Errorf("%s has colour %d, want %d", text, op.Color.B, b)
		}
	}
}

func TestFields(t *testing.T) {
	doc := render(t, `<label for="n">Your name:</label><input id="n" name="name" value="v" maxlength="9" required>
		<label><input type="checkbox" name="ok" checked> Fine</label>
		<select name="s"><option value="1">One<option value="2" selected>Two</select><input type="hidden" name="h">
		<div data-signature="sig" data-anchor="/s/" style="width:100pt;height:30pt"></div>`)
	fields := map[string]Op{}
	for _, op := range doc.Pages[0] {
		if op.Kind == OpField {
			fields[op.Field.Name] = op
		}
	}
	if len(fields) != 4 {
		t.Fatalf("got %d fields", len(fields))
	}
	if f := fields["name"].Field; f.Label != "Your name" || f.Value != "v" || f.MaxLength != 9 || !f.Required {
		t.Errorf("name: %+v", f)
	}
	if f := fields["ok"].Field; f.Label != "Fine" || !f.Checked {
		t.Errorf("ok: %+v", f)
	}
	if f := fields["s"].Field; f.Value != "2" || len(f.Options) != 2 {
		t.Errorf("s: %+v", f)
	}
	if op := fields["sig"]; op.Field.Type != FieldSignature || op.Field.Anchor != "/s/" || !near(op.W, 100) || !near(op.H, 29.25) {
		t.Errorf("sig: %+v", op)
	}
}

func TestOptionsWithoutValue(t *testing.T) {
	const options = `<option value="">Choose</option><option value="1">One</option></select>`
	doc := render(t, `<select name="a">`+options+`<select name="b" required>`+options)
	for _, op := range doc.Pages[0] {
		if op.Kind != OpField {
			continue
		}
		f := op.Field
		if f.Name == "a" && (f.Value != "Choose" || len(f.Options) != 2 || f.Options[0].Value != "Choose") {
			t.Errorf("optional: %+v", f)
		}
		if f.Name == "b" && (f.Value != "" || len(f.Options) != 1) {
			t.Errorf("required: %+v", f)
		}
	}
}

func TestValuesFitTheirFields(t *testing.T) {
	const words = "one two three four five six seven eight nine ten"
	for _, src := range []string{
		`<input name="a" value="Tortoise &amp; Sons">`,
		`<input name="a" style="width:60pt" placeholder="` + words + `">`,
		`<textarea name="a" rows="3">one` + "\ntwo\nthree\n\n" + `</textarea>`,
		`<textarea name="a" rows="1" style="font-size:20pt">one</textarea>`,
		`<select name="a"><option>` + words + `</select>`,
		`<select name="a" style="padding:0;font-family:monospace"><option>MMMMMMMMMMMMMMMMMMMM</select>`,
		`<select name="a" style="padding:0"><option>@@@@@@@@@@@@@@@@@@@@%%%%%%%%%%</select>`,
		`<select name="a" style="width:60pt"><option value="` + words + `">One</select>`,
	} {
		if _, err := try(t, src); err != nil {
			t.Errorf("%s\n  %v", src, err)
		}
	}
	for src, want := range map[string]string{
		`<input name="a" style="width:60pt" value="` + words + `">`:                    "wide, but the field has room for 54.5pt",
		`<input name="a" style="width:60pt;text-align:right" value="` + words + `">`:   `value of field "a" does not fit`,
		`<textarea name="a" rows="2" style="width:80pt">` + words + `</textarea>`:      "than the field has room for (2)",
		`<textarea name="a" rows="2">` + "one\ntwo\nthree" + `</textarea>`:             "more lines (3) than the field has room for (2)",
		`<textarea name="a" style="width:60pt">Donaudampfschifffahrt</textarea>`:       "wide, but the field",
		`<textarea name="a" style="height:8pt">one</textarea>`:                         "more lines (1) than the field has room for (0)",
		`<select name="a" style="width:60pt"><option value="1">` + words + `</select>`: "wide, but the field",
		`<input name="a" value="漢">`:                                                   `field "a": character '漢'`,
	} {
		if _, err := try(t, src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n  got %v, want %q", src, err, want)
		}
	}
	_, err := try(t, `<input name="a" style="width:20pt" value="abcdef"><input name="b" style="width:20pt" value="`+words+`">`)
	var e *Error
	if !errors.As(err, &e) || len(e.Problems) != 2 {
		t.Errorf("want both problems, got %v", err)
	}
}

func TestProblemsAreReported(t *testing.T) {
	for src, want := range map[string]string{
		`<p style="float:left">x`:                                        `property "float" is not supported`,
		`<style>.unused { position: absolute }</style>x`:                 `property "position"`,
		`<p style="display:grid">x`:                                      "display: grid",
		`<script>1</script>x`:                                            "JavaScript",
		`<video></video>`:                                                "<video>",
		`<input>`:                                                        "needs a name",
		`<input name="a"><input name="a">`:                               "more than once",
		`<input name="a.b">`:                                             "dot",
		`<input type="file" name="a">`:                                   `type="file"`,
		`<input type="password" name="a" value="s">`:                     "password",
		`<input type=radio name=a><input type=radio name=a>`:             "more than once",
		`<img src="https://example.com/a.png">`:                          "remote",
		`<img src="missing.png">`:                                        "missing.png",
		`<table><tr><td rowspan="0">x</table>`:                           `rowspan="0" is not valid`,
		`<table><thead><tr><td rowspan="2">x<tbody><tr><td>y</table>`:    "below the last row",
		`<table><tr><td>a<td rowspan="2">b<tr><td colspan="2">c</table>`: "overlaps a cell with rowspan",
		`<table><tr><td rowspan="2">x<td>a<tr style="break-before:page"><td>b</table>`:                 "page break between rows",
		`<table><tr style="break-after:page"><td rowspan="2">x<td>a<tr><td>b</table>`:                  "page break between rows",
		`<table><tr style="height:500pt"><td rowspan="2">x<td>a<tr style="height:500pt"><td>b</table>`: `higher than a page: 2 rows from "x a"`,
		`<table><tr><td rowspan="2">x</table>`:                                                         "rowspan",
		`<span style="padding:1px">x</span>`:                                                           "inline-block",
		`<p style="font-family:Nope">x`:                                                                `font "Nope" is not available`,
		`<p>漢</p>`:                                                                                     "has no character",
		`<p>שלום</p>`:                                                                                  "script",
		`<a href="terms.html">x</a>`:                                                                   "no base address",
		`<a href="">x</a>`:                                                                             "no base address",
		`<a href="//example.com">x</a>`:                                                                "no base address",
		`<a href="https:///x">x</a>`:                                                                   "no host",
		`<a href="https://a b/">x</a>`:                                                                 "invalid character",
		`<a href="javascript:alert(1)">x</a>`:                                                          "javascript: is not supported",
		`<a href="htps://example.com">x</a>`:                                                           "htps: is not supported",
		`<p id="a">x<p id="a">y`:                                                                       `id "a" is used more than once`,
		`<textarea name="a" maxlength="2">abc</textarea>`:                                              "has 3 characters, more than maxlength=2",
		`<select name="a"><option>x<option>漢</select>`:                                                 `field "a": character`,
		`<div data-signature="s" data-anchor=" "></div>`:                                               `data-anchor on <div data-signature="s"> is empty`,
		`<input name="a" data-anchor="漢">`:                                                             `data-anchor on <input name="a">: font`,
		`<input name="a" size="x">`:                                                                    `size="x"`,
		`<textarea name="a" rows="0"></textarea>`:                                                      `rows="0"`,
		`<ol start="x"><li>y</ol>`:                                                                     `start="x"`,
		`<input type=radio name=r value=a checked><input type=radio name=r value=b checked>`:           `"r" has more than one checked button`,
		`<table style="width:100pt"><tr><td><input name="a" style="width:90pt"><td>x</table>`:          `"a" is wider than its table cell`,
		`<table><tr><td style="max-width:50pt"><input name="a" style="width:300pt"><td><input name="b" style="width:300pt"></table>`:      `field "a" overlaps the field "b"`,
		`<div style="display:flex;width:100pt"><div style="width:50pt;flex-shrink:0"><input name="a" style="width:80pt"></div>text</div>`: `field "a" overlaps the text "text"`,
		`<a href="#nope">x</a>`:                                                                 "no target",
		`<span data-page-number></span>`:                                                        "page numbers",
		`<div data-page-footer><input name="a"></div>x`:                                         "repeated",
		`<table bgcolor="red"><tr><td>x</table>`:                                                "use CSS",
		`<style>@page { size: 10px }</style>x`:                                                  "@page size",
		`<div data-signature="s">text</div>`:                                                    "must be empty",
		`<p foo="1">x`:                                                                          `attribute "foo" on <p>`,
		`<p onclick="x()">x`:                                                                    `"onclick"`,
		`<div data-signatur="s"></div>x`:                                                        `did you mean "data-signature"`,
		`<div data-singature="s"></div>x`:                                                       `did you mean "data-signature"`, //nolint:misspell // on purpose
		`<div data-sign="s"></div>x`:                                                            `unknown attribute "data-sign"`,
		`<div data-page-num></div>x`:                                                            `unknown attribute "data-page-num"`,
		`<p data-anchor="/a/">x`:                                                                "data-anchor on <p> has no effect",
		`<input name="a" pattern="x+">`:                                                         `"pattern"`,
		`<select name=s><option disabled>x</select>`:                                            `"disabled" on <option>`,
		`<style media="screen">p{}</style>x`:                                                    "media=",
		`<p dir="rtl">x`:                                                                        `"dir"`,
		`<p style="width:900pt;text-align:right">wide`:                                          `text "wide" runs off the right edge`,
		`<div style="width:900pt;border:1pt solid red">x</div>`:                                 "border or background runs off the right",
		`<div data-signature="s" style="width:900pt"></div>`:                                    `field "s" runs off the right`,
		`<style>p { width: 5 }</style>x`:                                                        "needs a unit",
		`<input type=radio name=r value=a><input type=radio name=r value=b disabled>`:           `radio group "r" has buttons with and without readonly`,
		`<p style="line-height:inf">x</p>`:                                                      "is not supported",
		`<div style="display:flex"><div style="flex:inf">a</div></div>`:                         "is not supported",
		`<div style="display:flex"><div style="flex:nan">a</div></div>`:                         "is not supported",
		`<div style="display:flex"><div style="flex-grow:inf">a</div></div>`:                    "is not supported",
		`<div style="width:1e308in">a</div>`:                                                    "is not supported",
		`<input name="a" value="a&#10;b">`:                                                      "line break is not supported in a single-line field",
		`<input name="a" value="a&#x7f;b">`:                                                     `field "a": character '\x7f'`,
		`<style>@page{margin:0}</style><p style="margin:0;line-height:0.5"><mark>hi</mark></p>`: "runs off the top edge",
		`<style>@page{margin:0}</style><p style="margin:0;line-height:0.5"><a href="https://example.com">hi</a></p>`: "runs off the top edge",
		`<style>@page{margin:0}</style><p style="margin:0;line-height:0.5"><span id="a">hi</span></p>`:               "runs off the top edge",
		`<img width="nan" src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7">`:     `width="nan" on <img> is not valid`,
		`<img height="inf" src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7">`:    `height="inf" on <img> is not valid`,
	} {
		_, err := try(t, src)
		var e *Error
		if !errors.As(err, &e) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n  got %v, want %q", src, err, want)
		}
	}
	_, err := try(t, `<video></video><p style="float:left">x<canvas></canvas><input name="a" value="漢">
		<input name="b" value="abc" maxlength="2"><div data-signature="s" data-anchor="漢"></div>`)
	var e *Error
	if !errors.As(err, &e) || len(e.Problems) != 6 {
		t.Errorf("want all 6 problems, got %v", err)
	}
}

func TestNothingOverlaps(t *testing.T) {
	for _, src := range []string{
		`<p style="line-height:0.8">Name<br><input name="a"><br>below</p>`,
		`<label>x<input type="checkbox" name="a">y</label><input type="radio" name="r" value="1" checked>z<input type="radio" name="r" value="2">`,
		`<table style="border-collapse:collapse;width:200pt"><tr><td><input name="a" style="width:100%"><td><input name="b" style="width:100%"></table>`,
		`<table><tr><td><table><tr><td><input name="a"><td><input name="b"></table><td><select name="c"><option>x</select></table>`,
		`<div style="display:flex"><input name="a" style="flex:1"><input name="b" style="flex:1"><textarea name="c" style="flex:1"></textarea></div>`,
		`<ul><li><input name="a"></ul>`,
	} {
		if _, err := try(t, src); err != nil {
			t.Errorf("%s\n  %v", src, err)
		}
	}
}

func TestHarmlessAttributes(t *testing.T) {
	doc := render(t, `<p class="a" lang="en" aria-hidden="true" data-id="1" data-author="x" data-pages="2" dir="ltr">x</p>
		<p hidden>secret</p><form action="/x" method="post"><input name="a" type="email" placeholder="p" autocomplete="off"></form>`)
	if count(doc, 0, func(op Op) bool { return op.Text == "secret" }) > 0 {
		t.Error("hidden content is shown")
	}
}

func TestRepeatedTableHeader(t *testing.T) {
	rows := strings.Repeat("<tr><td>row<br>row</td></tr>", 20)
	doc := render(t, `<p><a href="#head">to the header</a></p><table><thead><tr id="head"><th>Head</th></tr></thead>`+
		rows+`</table>`)
	targets := 0
	for page := range doc.Pages {
		if n := count(doc, page, func(op Op) bool { return op.Kind == OpTarget && op.Ref == "head" }); n > 0 {
			targets += n
			if page != 0 {
				t.Errorf("the link target is on page %d", page+1)
			}
		}
	}
	if targets != 1 {
		t.Errorf("got %d link targets, want 1", targets)
	}

	_, err := try(t, `<style>@page { size: 200pt 200pt; margin: 0 }</style>
		<table><thead><tr><th><input name="a"></th></tr></thead>`+strings.Repeat("<tr><td>row<br>row</td></tr>", 20)+`</table>`)
	if err == nil || !strings.Contains(err.Error(), `the field "a" is in a table header that is repeated`) {
		t.Errorf("got %v", err)
	}
	// A header that is not repeated may have fields.
	if _, err := try(t, `<table><thead><tr><th><input name="a"></th></tr></thead><tr><td>x</td></tr></table>`); err != nil {
		t.Error(err)
	}
}

func TestHugeImage(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	// Claim 10000 x 10000 pixels in the header, which is all that is read.
	data := buf.Bytes()
	ihdr := data[8+8 : 8+8+13]
	binary.BigEndian.PutUint32(ihdr, 10000)
	binary.BigEndian.PutUint32(ihdr[4:], 10000)
	binary.BigEndian.PutUint32(data[8+8+13:], crc32.ChecksumIEEE(data[8+4:8+8+13]))
	_, err := try(t, `<img src="data:image/png;base64,`+base64.StdEncoding.EncodeToString(data)+`">`)
	if err == nil || !strings.Contains(err.Error(), "10000 x 10000 pixels, more than the limit") {
		t.Errorf("got %v", err)
	}
}

func TestBackgroundOfNestedInlineElements(t *testing.T) {
	doc := render(t, `<p><mark>very <b>important</b></mark> plain</p>`)
	yellow := css.Color{R: 255, G: 255}
	behind := func(text string) bool {
		_, op := find(t, doc, text)
		return count(doc, 0, func(r Op) bool {
			return r.Kind == OpRect && r.Color == yellow && r.X <= op.X+0.05 && r.X+r.W >= op.X+op.W-0.05
		}) > 0
	}
	if !behind("very") || !behind("important") {
		t.Error("the text in <mark> is not all highlighted")
	}
	if behind("plain") {
		t.Error("the text after <mark> is highlighted")
	}
}
