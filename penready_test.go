package penready

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"golang.org/x/image/font/gofont/gosmallcaps"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

func convert(t *testing.T, src string, files fs.FS) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Convert(&buf, strings.NewReader(src), Options{Files: files}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// open parses and validates a PDF.
func open(t *testing.T, data []byte) *model.Context {
	t.Helper()
	c := context.Background()
	conf := model.NewStatelessConfiguration()
	conf.ValidationMode = model.ValidationStrict
	ctx, err := api.ReadContext(c, bytes.NewReader(data), conf)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.ValidateContext(c, ctx); err != nil {
		t.Fatalf("the PDF is not valid: %v", err)
	}
	return ctx
}

func str(t *testing.T, o types.Object) string {
	t.Helper()
	if o == nil {
		return ""
	}
	if n, ok := o.(types.Name); ok {
		return n.Value()
	}
	s, err := types.StringOrHexLiteral(o)
	if err != nil {
		t.Fatal(err)
	}
	return *s
}

func formFields(t *testing.T, ctx *model.Context) map[string]types.Dict {
	t.Helper()
	root, err := ctx.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	form, err := ctx.DereferenceDict(root["AcroForm"])
	if err != nil || form == nil {
		t.Fatalf("no form: %v", err)
	}
	refs, err := ctx.DereferenceArray(form["Fields"])
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]types.Dict{}
	for _, ref := range refs {
		d, err := ctx.DereferenceDict(ref)
		if err != nil {
			t.Fatal(err)
		}
		out[str(t, d["T"])] = d
	}
	return out
}

func TestFormFields(t *testing.T) {
	ctx := open(t, convert(t, `<title>Ödeme</title>
		<input name="city" value="İzmir, Łódź" title="Şehir" maxlength="30" required>
		<textarea name="notes" readonly>one
two</textarea>
		<input type="checkbox" name="yes" value="agreed" checked><input type="checkbox" name="no">
		<input type="radio" name="plan" value="basic"><input type="radio" name="plan" value="pro plan" checked>
		<select name="country"><option value="TR">Türkiye</option><option value="DE">Germany</option></select>
		<div data-signature="customer" data-anchor="/sign/"></div>`, nil))
	f := formFields(t, ctx)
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
	for name, want := range map[string]int{"city": 1 << 1, "notes": 1 | 1<<12, "plan": 1<<14 | 1<<15, "country": 1 << 17} {
		if got := f[name].IntEntry("Ff"); got == nil || *got != want {
			t.Errorf("%s has flags %v, want %d", name, got, want)
		}
	}
	if str(t, f["city"]["TU"]) != "Şehir" || *f["city"].IntEntry("MaxLen") != 30 {
		t.Errorf("city: %v", f["city"])
	}
	if opt, _ := ctx.DereferenceArray(f["yes"]["Opt"]); len(opt) != 1 || str(t, opt[0]) != "agreed" {
		t.Errorf("yes has the export values %v", opt)
	}
	if _, signed := f["customer"]["V"]; signed {
		t.Error("the signature field must be empty")
	}
	kids, _ := ctx.DereferenceArray(f["plan"]["Kids"])
	if len(kids) != 2 {
		t.Errorf("plan has %d buttons", len(kids))
	}
	if ctx.PageCount != 1 {
		t.Errorf("%d pages", ctx.PageCount)
	}
}

func TestFieldsAreOnTheRightPage(t *testing.T) {
	ctx := open(t, convert(t, `<style>@page { size: 300pt 400pt; margin: 20pt }</style><input name="first">
		<div style="break-before:page"><input name="second" style="width:100pt;height:20pt"></div>`, nil))
	page, ref, _, err := ctx.PageDict(context.Background(), 2, false)
	if err != nil {
		t.Fatal(err)
	}
	f := formFields(t, ctx)["second"]
	if p, ok := f["P"].(types.IndirectRef); !ok || p.ObjectNumber != ref.ObjectNumber {
		t.Error("second is not on page 2")
	}
	if a, _ := ctx.DereferenceArray(page["Annots"]); len(a) != 1 {
		t.Errorf("page 2 has %d annotations", len(a))
	}
	r, _ := ctx.DereferenceArray(f["Rect"])
	rect := types.RectForArray(r)
	if rect == nil {
		t.Fatalf("Rect is %v", f["Rect"])
	}
	if rect.LL.X < 20 || rect.UR.Y > 380 || rect.LL.Y < 355 || rect.UR.X > 121 {
		t.Errorf("rectangle %v", rect)
	}
}

func TestDocumentWithoutFields(t *testing.T) {
	ctx := open(t, convert(t, `<p>Hello <a href="https://example.com">link</a></p>`, nil))
	root, _ := ctx.Catalog()
	if _, ok := root["AcroForm"]; ok {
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
		_ = Convert(&buf, strings.NewReader(src), Options{})
	})
}
