package pdf

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// This file adds objects to a PDF file from fpdf. It relies on how fpdf writes
// files, and reports an error if something is not as expected.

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

// numbers returns an array of numbers.
func numbers(values ...float64) string {
	items := make([]string, len(values))
	for i, v := range values {
		items[i] = strconv.FormatFloat(math.Round(v*1e4)/1e4, 'f', -1, 64)
	}
	return array(items...)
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

// parse splits a file from fpdf into its objects.
func parse(data []byte) (*file, error) {
	bad := errors.New("unexpected output of fpdf")
	at := bytes.LastIndex(data, []byte("\nxref\n")) + 1
	if at == 0 {
		return nil, bad
	}
	var count, size int
	table := data[at:]
	if _, err := fmt.Sscanf(string(table[:min(len(table), 40)]), "xref\n0 %d\n", &count); err != nil {
		return nil, bad
	}
	lines := bytes.Split(table, []byte("\n"))
	if count < 1 || len(lines) < count+2 {
		return nil, bad
	}
	offsets := make([]int, count) // that of object 0 is not used
	for i := 1; i < count; i++ {
		if _, err := fmt.Sscanf(string(lines[i+2]), "%d 00000 n", &offsets[i]); err != nil {
			return nil, bad
		}
	}
	f := &file{objects: make([][]byte, count-1)}
	trailer := string(bytes.Join(lines[count+2:], []byte("\n")))
	if _, err := fmt.Sscanf(trailer, "trailer\n<<\n/Size %d\n/Root %d 0 R\n/Info %d 0 R\n>>", &size, &f.root, &f.info); err != nil ||
		size != count {
		return nil, bad
	}

	// The objects are not in the order of their numbers.
	ends := append(slices.Sorted(slices.Values(offsets[1:])), at)
	for i := 1; i < count; i++ {
		next, _ := slices.BinarySearch(ends, offsets[i]+1)
		if next == len(ends) {
			return nil, bad
		}
		body, ok := bytes.CutPrefix(data[offsets[i]:ends[next]], fmt.Appendf(nil, "%d 0 obj\n", i))
		if !ok {
			return nil, bad
		}
		if body, ok = bytes.CutSuffix(body, []byte("\nendobj\n")); !ok {
			return nil, bad
		}
		f.objects[i-1] = body
	}
	return f, nil
}

// add adds an object and returns its reference.
func (f *file) add(body string) ref {
	f.objects = append(f.objects, []byte(body))
	return ref(len(f.objects))
}

// page returns the reference of a page, counted from 1. In files from fpdf,
// the objects 1 and 2 are followed by a page and its content, the next page
// and its content, and so on.
func page(n int) ref { return ref(1 + 2*n) }

// extend adds entries to a dictionary from fpdf, which must not have them yet.
func (f *file) extend(r ref, typ string, entries dict) error {
	if r < 1 || int(r) > len(f.objects) {
		return fmt.Errorf("no object %d for %s", r, typ)
	}
	old := f.objects[r-1]
	head := []byte("/Type " + name(typ) + "\n")
	at := bytes.Index(old, head)
	if at < 0 || string(bytes.TrimSpace(old[:at])) != "<<" {
		return fmt.Errorf("object %d is not a %s", r, typ)
	}
	at += len(head)
	added := strings.TrimSuffix(strings.TrimPrefix(entries.String(), "<<"), ">>") + "\n"
	f.objects[r-1] = slices.Concat(old[:at], []byte(added), old[at:])
	return nil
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
