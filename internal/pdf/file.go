package pdf

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// dict is a PDF dictionary. The keys are plain names without the slash; the
// values are in PDF syntax, as returned by name, text, array and so on.
type dict map[string]string

func (d dict) String() string {
	var b strings.Builder
	b.WriteString("<<")
	for i, key := range slices.Sorted(maps.Keys(d)) {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(name(key) + " " + d[key])
	}
	b.WriteString(">>")
	return b.String()
}

func array(items ...string) string { return "[" + strings.Join(items, " ") + "]" }

// numbers returns numbers with spaces in between.
func numbers(values ...float64) string {
	items := make([]string, len(values))
	for i, v := range values {
		items[i] = strconv.FormatFloat(math.Round(v*1e4)/1e4, 'f', -1, 64)
	}
	return strings.Join(items, " ")
}

// name returns a PDF name. Special characters are written as #xx.
func name(s string) string {
	var b strings.Builder
	b.WriteByte('/')
	for i := range len(s) {
		if c := s[i]; c <= ' ' || c > '~' || strings.IndexByte("()<>[]{}/%#", c) >= 0 {
			fmt.Fprintf(&b, "#%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

var escaper = strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`, "\n", `\n`, "\r", `\r`)

// literal returns a PDF string with the bytes of s.
func literal(s string) string { return "(" + escaper.Replace(s) + ")" }

// text returns a PDF text string, which can have any characters.
func text(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return r < 32 || r > 126 }) < 0 {
		return literal(s)
	}
	var b strings.Builder
	b.WriteString("<FEFF")
	for _, u := range utf16.Encode([]rune(s)) {
		fmt.Fprintf(&b, "%04X", u)
	}
	b.WriteString(">")
	return b.String()
}

// ref is the number of an object.
type ref int

func (r ref) String() string { return strconv.Itoa(int(r)) + " 0 R" }

// file is a PDF file as a list of objects.
type file struct {
	objects    [][]byte // the object with the number 1 is the first
	root, info ref
}

// add adds an object and returns its reference.
func (f *file) add(body string) ref {
	f.objects = append(f.objects, []byte(body))
	return ref(len(f.objects))
}

// reserve returns the reference of an object that is set later.
func (f *file) reserve() ref { return f.add("null") }

func (f *file) set(r ref, body string) { f.objects[r-1] = []byte(body) }

// stream adds a stream. It sets the length in d.
func (f *file) stream(d dict, data []byte) ref {
	d["Length"] = strconv.Itoa(len(data))
	return f.add(d.String() + "\nstream\n" + string(data) + "\nendstream")
}

// compressed adds a stream and compresses it.
func (f *file) compressed(d dict, data []byte) ref {
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	_, _ = z.Write(data) // a bytes.Buffer never fails
	_ = z.Close()
	d["Filter"] = "/FlateDecode"
	return f.stream(d, b.Bytes())
}

func (f *file) writeTo(w io.Writer) error {
	var b bytes.Buffer
	// The comment tells other programs that this is not a text file.
	b.WriteString("%PDF-1.7\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(f.objects))
	for i, body := range f.objects {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	hash := sha256.Sum256(b.Bytes())
	id := fmt.Sprintf("<%X>", hash[:16])
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(f.objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	trailer := dict{
		"Size": strconv.Itoa(len(f.objects) + 1), "Root": f.root.String(), "Info": f.info.String(), "ID": array(id, id),
	}
	fmt.Fprintf(&b, "trailer\n%s\nstartxref\n%d\n%%%%EOF\n", trailer, start)
	_, err := w.Write(b.Bytes())
	return err
}
