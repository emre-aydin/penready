package penready

import (
	"bytes"
	"errors"
	"html"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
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
	if a, _ := doc.dict(link["A"]); str(t, a["URI"]) != "https://example.com/"+special {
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
	for _, src := range []string{"<video></video>", "\xff\xfe", `<input name="a" value="漢">`, `<input name="a" value="abc" maxlength="2">`} {
		var buf bytes.Buffer
		if err := Convert(&buf, strings.NewReader(src), Options{}); err == nil || buf.Len() > 0 {
			t.Errorf("%q: error %v, %d bytes", src, err, buf.Len())
		}
	}
}

func FuzzConvert(f *testing.F) {
	f.Add(`<table><tr><td colspan=2>a<td>b<tr><td><input name=a></table><ul><li>x</ul>`)
	f.Add(`<style>p{margin:1em auto;width:50%}</style><p>a<br><b>b</b></p><div style="display:flex">x<p>y</div>`)
	f.Add(`<div style="display:inline-block;max-width:0">long words</div><select name=s><option>1</select><pre>a	b</pre>`)
	f.Add(`<table style="border-collapse:collapse"><thead><tr><th>h</thead><tr style="height:900pt"><td>x</table>`)
	f.Add("<A\x00>")
	f.Fuzz(func(t *testing.T, src string) {
		if strings.Contains(src, "src") || strings.Contains(src, "link") {
			return // no file access
		}
		var buf bytes.Buffer
		if Convert(&buf, strings.NewReader(src), Options{}) == nil {
			if _, err := readPDF(buf.Bytes()); err != nil {
				t.Fatalf("the PDF is not valid: %v", err)
			}
		}
	})
}
