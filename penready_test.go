package penready

import (
	"bytes"
	"errors"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"golang.org/x/image/font/gofont/gosmallcaps"
)

func convert(t *testing.T, src string, files fs.FS) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Convert(&buf, strings.NewReader(src), Options{Files: files}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func formFields(t *testing.T, doc *document) map[string]pdfDict {
	t.Helper()
	form, err := doc.dict(doc.root["AcroForm"])
	if err != nil || form == nil {
		t.Fatalf("no form: %v", err)
	}
	refs, err := doc.array(form["Fields"])
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]pdfDict{}
	for _, ref := range refs {
		d, err := doc.dict(ref)
		if err != nil {
			t.Fatal(err)
		}
		out[str(t, d["T"])] = d
	}
	return out
}

func TestFormFields(t *testing.T) {
	doc := open(t, convert(t, `<title>Ödeme</title>
		<input name="city" value="İzmir, Łódź" title="Şehir" maxlength="30" required>
		<textarea name="notes" readonly>one
two</textarea>
		<input type="checkbox" name="yes" value="agreed" checked><input type="checkbox" name="no">
		<input type="radio" name="plan" value="basic"><input type="radio" name="plan" value="pro plan" checked>
		<select name="country"><option value="TR">Türkiye</option><option value="DE">Germany</option></select>
		<div data-signature="customer" data-anchor="/sign/"></div>`, nil))
	f := formFields(t, doc)
	if len(f) != 7 {
		t.Fatalf("got %d fields", len(f))
	}
	for name, want := range map[string]string{
		"city": "Tx", "notes": "Tx", "yes": "Btn", "no": "Btn", "plan": "Btn", "country": "Ch", "customer": "Sig",
	} {
		if got := str(t, f[name]["FT"]); got != want {
			t.Errorf("%s has type %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{
		"city": "İzmir, Łódź", "notes": "one\ntwo", "yes": "Yes", "no": "Off", "plan": "pro plan", "country": "TR",
	} {
		if got := str(t, f[name]["V"]); got != want {
			t.Errorf("%s has value %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]float64{"city": 1 << 1, "notes": 1 | 1<<12, "plan": 1<<14 | 1<<15, "country": 1 << 17} {
		if got := f[name]["Ff"]; got != want {
			t.Errorf("%s has flags %v, want %v", name, got, want)
		}
	}
	if str(t, f["city"]["TU"]) != "Şehir" || f["city"]["MaxLen"] != 30.0 {
		t.Errorf("city: %v", f["city"])
	}
	if opt, _ := doc.array(f["yes"]["Opt"]); len(opt) != 1 || str(t, opt[0]) != "agreed" {
		t.Errorf("yes has the export values %v", opt)
	}
	if _, signed := f["customer"]["V"]; signed {
		t.Error("the signature field must be empty")
	}
	kids, _ := doc.array(f["plan"]["Kids"])
	if len(kids) != 2 {
		t.Errorf("plan has %d buttons", len(kids))
	}
	if len(doc.pages) != 1 {
		t.Errorf("%d pages", len(doc.pages))
	}
}

func TestFieldsAreOnTheRightPage(t *testing.T) {
	doc := open(t, convert(t, `<style>@page { size: 300pt 400pt; margin: 20pt }</style><input name="first">
		<div style="break-before:page"><input name="second" style="width:100pt;height:20pt"></div>`, nil))
	if len(doc.pages) != 2 {
		t.Fatalf("%d pages", len(doc.pages))
	}
	f := formFields(t, doc)["second"]
	if f["P"] != doc.refs[1] {
		t.Error("second is not on page 2")
	}
	if a, _ := doc.array(doc.pages[1]["Annots"]); len(a) != 1 {
		t.Errorf("page 2 has %d annotations", len(a))
	}
	r, err := doc.numbers(f["Rect"])
	if err != nil {
		t.Fatal(err)
	}
	if r[0] < 20 || r[3] > 380 || r[1] < 355 || r[2] > 121 {
		t.Errorf("rectangle %v", r)
	}
}

func TestSpecialCharacters(t *testing.T) {
	const special = `a (b) \ <</c>> #20 [é]`
	esc := html.EscapeString(special)
	doc := open(t, convert(t, `<html lang="x)`+"\n"+`\"><title>`+esc+`</title><a href="https://example.com/`+esc+`">link</a>
		<input name="`+esc+`" value="`+esc+`" title="`+esc+`"><input type="radio" name="r" value="`+esc+`" checked>
		<input type="checkbox" name="c" value="`+esc+`">`, nil))
	f := formFields(t, doc)
	field := f[special]
	if field == nil || str(t, field["V"]) != special || str(t, field["TU"]) != special {
		t.Errorf("text field: %v", field)
	}
	if opt, _ := doc.array(f["c"]["Opt"]); len(opt) != 1 || str(t, opt[0]) != special {
		t.Errorf("checkbox: %v", f["c"])
	}
	kids, _ := doc.array(f["r"]["Kids"])
	button, _ := doc.dict(kids[0])
	ap, _ := doc.dict(button["AP"])
	states, _ := doc.dict(ap["N"])
	if f["r"]["V"] != pdfName(special) || button["AS"] != pdfName(special) || states[special] == nil || states["Off"] == nil {
		t.Errorf("radio button: %v in %v", button, f["r"])
	}
	if got := str(t, doc.info["Title"]); got != special {
		t.Errorf("title %q", got)
	}
	if got := str(t, doc.root["Lang"]); got != "x)\n\\" {
		t.Errorf("language %q", got)
	}
	annots, _ := doc.array(doc.pages[0]["Annots"])
	link, _ := doc.dict(annots[0])
	if a, _ := doc.dict(link["A"]); str(t, a["URI"]) != `https://example.com/a%20(b)%20\%20<</c>>%20#20%20[%C3%A9]` {
		t.Errorf("link: %v", link)
	}
}

func TestLinksInTheDocument(t *testing.T) {
	doc := open(t, convert(t, `<style>@page { size: 300pt 400pt; margin: 20pt }</style><a href="#there">go</a>
		<p id="there" style="break-before:page;margin:0">here</p>`, nil))
	annots, _ := doc.array(doc.pages[0]["Annots"])
	if len(annots) != 1 {
		t.Fatalf("%d links", len(annots))
	}
	link, _ := doc.dict(annots[0])
	dest, _ := doc.array(link["Dest"])
	if want := (pdfArray{doc.refs[1], pdfName("XYZ"), 0.0, 380.0, nil}); !reflect.DeepEqual(dest, want) {
		t.Errorf("the link leads to %v, want %v", dest, want)
	}
}

// pageText returns the text of a page as a viewer finds it when searching.
func pageText(t *testing.T, doc *document, page pdfDict) string {
	t.Helper()
	r := &renderer{doc: doc}
	tokens := func(o any) []any {
		content, err := r.stream(o)
		if err != nil {
			t.Fatal(err)
		}
		out, err := scan(content)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	resources, _ := doc.dict(page["Resources"])
	fonts, _ := doc.dict(resources["Font"])
	var out strings.Builder
	var chars map[string]string
	var last [2]any
	for _, tok := range tokens(page["Contents"]) {
		switch tok {
		case operator("Tf"):
			font, _ := doc.dict(fonts[string(last[0].(pdfName))])
			chars = map[string]string{}
			list := false
			code := ""
			for _, tok := range tokens(font["ToUnicode"]) {
				switch tok := tok.(type) {
				case operator:
					if tok == "beginbfchar" || tok == "endbfchar" {
						list = tok == "beginbfchar"
					}
				case string:
					if list && code == "" {
						code = tok
					} else if list {
						chars[code] = str(t, "\xFE\xFF"+tok)
						code = ""
					}
				}
			}
		case operator("Tj"):
			text := last[1].(string)
			for i := 0; i+1 < len(text); i += 2 {
				c, ok := chars[text[i:i+2]]
				if !ok {
					t.Fatalf("code %x is not in the list", text[i:i+2])
				}
				out.WriteString(c)
			}
			out.WriteString("\n")
		}
		last[0], last[1] = last[1], tok
	}
	return out.String()
}

func TestTextCanBeFound(t *testing.T) {
	var many strings.Builder // more than fit into one block of the list
	for r := 'А'; r <= 'я'; r++ {
		many.WriteRune(r)
	}
	for r := '!'; r <= '~'; r++ {
		many.WriteRune(r)
	}
	src := `<p>İstanbul</p><p><b>Łódź</b></p><p style="font-size:4pt">` + html.EscapeString(many.String()) + `</p>
		<div data-signature="customer" data-anchor="/sign-customer/"></div>`
	doc := open(t, convert(t, src, nil))
	got := pageText(t, doc, doc.pages[0])
	for _, want := range []string{"İstanbul", "Łódź", many.String(), "/sign-customer/"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in the text %q", want, got)
		}
	}
}

func TestImageFormats(t *testing.T) {
	pic := image.NewRGBA(image.Rect(0, 0, 16, 16))
	draw.Draw(pic, pic.Rect, image.NewUniform(color.RGBA{200, 100, 50, 255}), image.Point{}, draw.Src)
	gray := image.NewGray(pic.Rect)
	draw.Draw(gray, gray.Rect, image.NewUniform(color.Gray{90}), image.Point{}, draw.Src)
	encode := func(img image.Image) []byte {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	// The same numbers, but the names of the channels say that they are RGB.
	rgb := encode(pic)
	frame := bytes.Index(rgb, []byte{0xFF, 0xC0})
	scan := bytes.Index(rgb, []byte{0xFF, 0xDA})
	for i, c := range []byte("RGB") {
		rgb[frame+10+3*i] = c
		rgb[scan+5+2*i] = c
	}
	files := fstest.MapFS{"ycc.jpg": {Data: encode(pic)}, "gray.jpg": {Data: encode(gray)}, "rgb.jpg": {Data: rgb}}
	y, cb, cr := color.RGBToYCbCr(200, 100, 50)
	for name, want := range map[string]struct {
		filter, space pdfName
		color         color.RGBA
	}{
		"ycc.jpg":  {"DCTDecode", "DeviceRGB", color.RGBA{200, 100, 50, 255}},
		"gray.jpg": {"DCTDecode", "DeviceGray", color.RGBA{90, 90, 90, 255}},
		"rgb.jpg":  {"FlateDecode", "DeviceRGB", color.RGBA{y, cb, cr, 255}},
	} {
		doc := open(t, convert(t, `<style>@page { size: 100pt 100pt; margin: 0 }</style>
			<img src="`+name+`" style="display:block;width:100pt">`, files))
		resources, _ := doc.dict(doc.pages[0]["Resources"])
		images, _ := doc.dict(resources["XObject"])
		for _, o := range images {
			if s, _ := doc.stream(o); s.pdfDict["Filter"] != want.filter || s.pdfDict["ColorSpace"] != want.space {
				t.Errorf("%s: %v", name, s.pdfDict)
			}
		}
		pages, err := renderPages(doc, 1)
		if err != nil {
			t.Fatal(err)
		}
		if c := pages[0].RGBAAt(50, 50); len(images) != 1 ||
			max(distance(c.R, want.color.R), distance(c.G, want.color.G), distance(c.B, want.color.B)) > 3 {
			t.Errorf("%s: %d images with the color %v, want %v", name, len(images), c, want.color)
		}
	}
}

func TestImageOrientation(t *testing.T) {
	// The upright picture has a different color in each corner.
	corners := [2][2]color.RGBA{{{200, 0, 0, 255}, {0, 160, 0, 255}}, {{0, 0, 200, 255}, {200, 200, 0, 255}}}
	const w, h = 64, 32
	for o := 1; o <= 8; o++ {
		// Store it in the way that the orientation reverts.
		size := image.Rect(0, 0, w, h)
		if o >= 5 {
			size = image.Rect(0, 0, h, w)
		}
		pic := image.NewRGBA(size)
		for y := range h {
			for x := range w {
				right, down := w-1-x, h-1-y
				at := [9]image.Point{1: {x, y}, 2: {right, y}, 3: {right, down}, 4: {x, down},
					5: {y, x}, 6: {y, right}, 7: {down, right}, 8: {down, x}}[o]
				pic.SetRGBA(at.X, at.Y, corners[y/(h/2)][x/(w/2)])
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, pic, &jpeg.Options{Quality: 100}); err != nil {
			t.Fatal(err)
		}
		for _, exif := range []string{
			"MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00" + string(rune(o)) + "\x00\x00\x00\x00\x00\x00",
			"II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00" + string(rune(o)) + "\x00\x00\x00\x00\x00\x00\x00",
		} {
			segment := "Exif\x00\x00" + exif
			file := slices.Concat(buf.Bytes()[:2], []byte{0xFF, 0xE1, 0, byte(len(segment) + 2)}, []byte(segment), buf.Bytes()[2:])
			doc := open(t, convert(t, `<style>@page { size: 100pt 100pt; margin: 0 }</style>
				<img src="a.jpg" style="display:block;width:100pt">`, fstest.MapFS{"a.jpg": {Data: file}}))
			pages, err := renderPages(doc, 1)
			if err != nil {
				t.Fatal(err)
			}
			for row := range 2 {
				for col := range 2 {
					want, c := corners[row][col], pages[0].RGBAAt(25+50*col, 12+25*row)
					if max(distance(c.R, want.R), distance(c.G, want.G), distance(c.B, want.B)) > 8 {
						t.Errorf("orientation %d: row %d, column %d is %v, want %v", o, row, col, c, want)
					}
				}
			}
			if c := pages[0].RGBAAt(50, 60); c != (color.RGBA{255, 255, 255, 255}) {
				t.Errorf("orientation %d: the image is too high", o)
			}
		}
	}
}

func TestLinkAddresses(t *testing.T) {
	for href, want := range map[string]string{
		" https://example.com/ü?a=1&amp;b=%20#c ": "https://example.com/%C3%BC?a=1&b=%20#c",
		"https://bücher.example:8080/":            "https://xn--bcher-kva.example:8080/",
		"mailto:a@example.com?subject=Hello you":  "mailto:a@example.com?subject=Hello%20you",
		"tel:+90 212 000":                         "tel:+90%20212%20000",
	} {
		doc := open(t, convert(t, `<a href="`+href+`">x</a>`, nil))
		annots, _ := doc.array(doc.pages[0]["Annots"])
		link, _ := doc.dict(annots[0])
		if a, _ := doc.dict(link["A"]); str(t, a["URI"]) != want {
			t.Errorf("%q leads to %v, want %q", href, a["URI"], want)
		}
	}
}

func TestDocumentWithoutFields(t *testing.T) {
	doc := open(t, convert(t, `<p>Hello <a href="https://example.com">link</a></p>`, nil))
	if _, ok := doc.root["AcroForm"]; ok {
		t.Error("unexpected form")
	}
}

func TestExamples(t *testing.T) {
	files, _ := filepath.Glob("examples/*.html")
	if len(files) == 0 {
		t.Fatal("no examples")
	}
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		open(t, convert(t, string(src), os.DirFS("examples")))
	}
}

func TestFileSystems(t *testing.T) {
	const src = `<link rel="stylesheet" href="css/a.css"><p>Hi`
	files := fstest.MapFS{"css/a.css": {Data: []byte(`p { font-family: "Go Smallcaps" }`)}}
	fonts := []fs.FS{fstest.MapFS{"a.ttf": {Data: gosmallcaps.TTF}}}
	var buf bytes.Buffer
	if err := Convert(&buf, strings.NewReader(src), Options{Files: files, Fonts: fonts}); err != nil {
		t.Fatal(err)
	}
	open(t, buf.Bytes())
	for ref, want := range map[string]string{"../a.css": "outside", "/etc/a.css": "outside", "none.css": "not exist"} {
		err := Convert(&buf, strings.NewReader(`<link rel="stylesheet" href="`+ref+`">x`), Options{Files: files})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", ref, err, want)
		}
	}
	if err := Convert(&buf, strings.NewReader(src), Options{}); err == nil || !strings.Contains(err.Error(), "Options.Files") {
		t.Errorf("without files: %v", err)
	}
}

func TestAllProblemsAreReported(t *testing.T) {
	err := Convert(io.Discard, strings.NewReader("<p foo=1>y</p><b>x\n<video></video>"), Options{})
	var e *Error
	if !errors.As(err, &e) || len(e.Problems) != 3 || !strings.HasPrefix(e.Problems[0], "html: line 1") {
		t.Errorf("got %v", err)
	}
}

func TestConcurrentUse(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 5 {
				if err := Convert(io.Discard, strings.NewReader(`<input name="a"><div data-signature="s"></div>`), Options{}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}

func TestNothingIsWrittenOnError(t *testing.T) {
	for _, src := range []string{"<video></video>", "\xff\xfe", `<input name="a" value="漢">`, `<input name="a" value="abc" maxlength="2">`,
		`<input name="a" value="a&#10;b">`, `<input name="a" value="a&#x7f;b">`, `<p style="line-height:inf">a</p>`,
		`<div style="display:flex"><div style="flex:inf">a</div><div style="flex:1">b</div></div>`,
		`<input name="a" data-anchor="漢">`, strings.Repeat("<div>", 5000) + strings.Repeat("</div>", 5000)} {
		var buf bytes.Buffer
		err := Convert(&buf, strings.NewReader(src), Options{})
		var e *Error
		if !errors.As(err, &e) || buf.Len() > 0 {
			t.Errorf("%.40q: error %v, %d bytes", src, err, buf.Len())
		}
	}
}

func FuzzConvert(f *testing.F) {
	f.Add(`<table><tr><td colspan=2>a<td>b<tr><td><input name=a></table><ul><li>x</ul>`)
	f.Add(`<style>p{margin:1em auto;width:50%}</style><p>a<br><b>b</b></p><div style="display:flex">x<p>y</div>`)
	f.Add(`<div style="display:inline-block;max-width:0">long words</div><select name=s><option>1</select><pre>a	b</pre>`)
	f.Add(`<table style="border-collapse:collapse"><thead><tr><th>h</thead><tr style="height:900pt"><td>x</table>`)
	f.Add("<A\x00>")
	f.Add(`<table><thead><tr><th rowspan=2>a<th colspan=2>b<tr><th>c<th>d<tbody><tr><td>e<td rowspan=2 colspan=2>f<tr><td>g</table>`)
	f.Add(`<table style="border-collapse:collapse"><tr style="height:400pt"><td rowspan=2>a<td>b<tr style="height:300pt"><td>c</table>`)
	f.Add(`<input name=a value=abc maxlength=2 data-anchor=/a/><div data-signature=s data-anchor=/s/></div>`)
	f.Add(`<p style="margin:0;line-height:0.5"><mark>hi</mark><a href="https://example.com">x</a><span id="a">y</span></p>`)
	f.Add(`<p style="line-height:inf">a</p><div style="display:flex"><div style="flex:inf">a</div><div style="flex:nan">b</div></div>`)
	f.Add(`<input name="a" value="a&#10;b"><input name="b" value="a&#x7f;b">`)
	f.Fuzz(func(t *testing.T, src string) {
		if strings.Contains(src, "src") || strings.Contains(src, "link") {
			return // no file access
		}
		var buf bytes.Buffer
		if err := Convert(&buf, strings.NewReader(src), Options{}); err != nil {
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("not reported as a problem: %v", err)
			}
			return
		}
		if _, err := readPDF(buf.Bytes()); err != nil {
			t.Fatalf("the PDF is not valid: %v", err)
		}
	})
}
