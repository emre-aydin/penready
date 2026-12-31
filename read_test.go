package penready

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
)

// This file is a strict PDF reader for tests. Like the renderer, it knows only
// what penready writes, and anything else is an error.

// Objects are nil, float64, string, pdfName, pdfRef, pdfArray, pdfDict or
// *pdfStream. In content streams there are also operators.
type (
	pdfName  string
	pdfRef   int
	pdfArray []any
	pdfDict  map[string]any
	operator string
)

type pdfStream struct {
	pdfDict
	raw []byte
}

type document struct {
	objects []any // the object with the number 1 is the first
	root    pdfDict
	info    pdfDict
	pages   []pdfDict
	refs    []pdfRef // of the pages
}

// lexer splits PDF syntax into float64, pdfName, string and operator. Brackets
// are operators, too.
type lexer struct {
	b []byte
	i int
}

// next returns the next token, or io.EOF.
func (l *lexer) next() (any, error) {
	const space, special = "\x00\t\n\f\r ", "()<>[]{}/%"
	b := l.b
	for l.i < len(b) && strings.IndexByte(space, b[l.i]) >= 0 {
		l.i++
	}
	if l.i >= len(b) {
		return nil, io.EOF
	}
	start := l.i
	l.i++
	switch c := b[start]; c {
	case '(':
		return l.literal()
	case '<', '>':
		if l.i < len(b) && b[l.i] == c {
			l.i++
			return operator(b[start:l.i]), nil
		}
		end := bytes.IndexByte(b[l.i:], '>')
		if c == '>' || end < 0 {
			return nil, errors.New("a string does not end")
		}
		s, err := hex.DecodeString(string(b[l.i : l.i+end]))
		l.i += end + 1
		return string(s), err
	case '[', ']':
		return operator(c), nil
	case ')', '{', '}', '%':
		return nil, fmt.Errorf("unexpected %c", c)
	}
	for l.i < len(b) && strings.IndexByte(space+special, b[l.i]) < 0 {
		l.i++
	}
	word := string(b[start:l.i])
	if name, ok := strings.CutPrefix(word, "/"); ok {
		parts := strings.Split(name, "#")
		for i, part := range parts[1:] {
			c, err := hex.DecodeString(part[:min(len(part), 2)])
			if err != nil || len(c) != 1 {
				return nil, fmt.Errorf("name %q is not valid", word)
			}
			parts[i+1] = string(c) + part[2:]
		}
		return pdfName(strings.Join(parts, "")), nil
	}
	if n, err := strconv.ParseFloat(word, 64); err == nil && strings.Trim(word, "+-.0123456789") == "" {
		return n, nil
	}
	return operator(word), nil
}

// literal reads the rest of a string in parentheses.
func (l *lexer) literal() (string, error) {
	var s []byte
	depth := 1
	for ; l.i < len(l.b); l.i++ {
		c := l.b[l.i]
		switch c {
		case '\\':
			l.i++
			if l.i >= len(l.b) {
				return "", errors.New("a string does not end")
			}
			e, ok := map[byte]byte{'n': '\n', 'r': '\r', 't': '\t', 'b': '\b', 'f': '\f', '(': '(', ')': ')', '\\': '\\'}[l.b[l.i]]
			if !ok {
				return "", fmt.Errorf("escape sequence \\%c is not supported", l.b[l.i])
			}
			s = append(s, e)
			continue
		case '\r':
			// The PDF standard reads unescaped line ends as \n.
			c = '\n'
			if l.i+1 < len(l.b) && l.b[l.i+1] == '\n' {
				l.i++
			}
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 {
			l.i++
			return string(s), nil
		}
		s = append(s, c)
	}
	return "", errors.New("a string does not end")
}

// object reads an object, or returns the operator that is there instead.
func (l *lexer) object() (any, error) {
	tok, err := l.next()
	if err != nil {
		return nil, err
	}
	if n, ok := tok.(float64); ok {
		// This may be a reference such as "12 0 R".
		after := l.i
		generation, _ := l.next()
		if r, _ := l.next(); r == operator("R") && generation == 0.0 {
			return pdfRef(n), nil
		}
		l.i = after
		return n, nil
	}
	switch tok {
	case operator("null"):
		return nil, nil
	case operator("["):
		out := pdfArray{}
		for {
			o, err := l.object()
			if err != nil {
				return nil, err
			}
			if o == any(operator("]")) {
				return out, nil
			}
			if op, ok := o.(operator); ok {
				return nil, fmt.Errorf("unexpected %s in an array", op)
			}
			out = append(out, o)
		}
	case operator("<<"):
		out := pdfDict{}
		for {
			tok, err := l.next()
			if err != nil {
				return nil, err
			}
			if tok == operator(">>") {
				return out, nil
			}
			key, ok := tok.(pdfName)
			if !ok {
				return nil, fmt.Errorf("unexpected %v in a dictionary", tok)
			}
			if _, twice := out[string(key)]; twice {
				return nil, fmt.Errorf("a dictionary has %s twice", key)
			}
			o, err := l.object()
			if err != nil {
				return nil, err
			}
			if op, ok := o.(operator); ok {
				return nil, fmt.Errorf("unexpected %s in a dictionary", op)
			}
			out[string(key)] = o
		}
	}
	return tok, nil
}

// skip reads a string that must come next.
func (l *lexer) skip(s string) error {
	if !bytes.HasPrefix(l.b[l.i:], []byte(s)) {
		return fmt.Errorf("%q is missing at %d", s, l.i)
	}
	l.i += len(s)
	return nil
}

// open reads a PDF and checks its structure.
func open(t *testing.T, data []byte) *document {
	t.Helper()
	doc, err := readPDF(data)
	if err != nil {
		t.Fatalf("the PDF is not valid: %v", err)
	}
	return doc
}

func readPDF(data []byte) (*document, error) {
	doc := &document{}
	trailer, err := doc.readObjects(data)
	if err != nil {
		return nil, err
	}
	if trailer["Size"] != float64(len(doc.objects)+1) {
		return nil, fmt.Errorf("the size is %v, but there are %d objects", trailer["Size"], len(doc.objects))
	}
	if id, _ := trailer["ID"].(pdfArray); len(id) != 2 {
		return nil, errors.New("the file has no ID")
	}
	if doc.root, err = doc.typed(trailer["Root"], "Catalog"); err != nil {
		return nil, err
	}
	if doc.info, err = doc.dict(trailer["Info"]); err != nil {
		return nil, err
	}
	if err := doc.checkRefs(trailer); err != nil {
		return nil, err
	}
	if err := doc.readPages(); err != nil {
		return nil, err
	}
	return doc, doc.checkForm()
}

// readObjects reads all objects and returns the trailer. The objects must
// follow each other without anything in between.
func (doc *document) readObjects(data []byte) (pdfDict, error) {
	l := &lexer{b: data}
	if err := l.skip("%PDF-1.7\n%\xE2\xE3\xCF\xD3\n"); err != nil {
		return nil, err
	}
	var offsets []int
	for !bytes.HasPrefix(data[l.i:], []byte("xref\n")) {
		n := len(offsets) + 1
		offsets = append(offsets, l.i)
		if err := l.skip(fmt.Sprintf("%d 0 obj\n", n)); err != nil {
			return nil, err
		}
		o, err := l.object()
		if err != nil {
			return nil, fmt.Errorf("object %d: %w", n, err)
		}
		if _, ok := o.(operator); ok {
			return nil, fmt.Errorf("object %d is %v", n, o)
		}
		if d, ok := o.(pdfDict); ok && bytes.HasPrefix(data[l.i:], []byte("\nstream\n")) {
			l.i += len("\nstream\n")
			length, ok := d["Length"].(float64)
			if !ok || length < 0 || l.i+int(length) > len(data) {
				return nil, fmt.Errorf("object %d has the length %v", n, d["Length"])
			}
			o = &pdfStream{d, data[l.i : l.i+int(length)]}
			l.i += int(length)
			if err := l.skip("\nendstream"); err != nil {
				return nil, fmt.Errorf("object %d: %w", n, err)
			}
		}
		if err := l.skip("\nendobj\n"); err != nil {
			return nil, fmt.Errorf("object %d: %w", n, err)
		}
		doc.objects = append(doc.objects, o)
	}
	start := l.i
	table := fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, offset := range offsets {
		table += fmt.Sprintf("%010d 00000 n \n", offset)
	}
	if err := l.skip(table + "trailer\n"); err != nil {
		return nil, errors.New("the cross-reference table is wrong")
	}
	o, err := l.object()
	if err != nil {
		return nil, err
	}
	if err := l.skip(fmt.Sprintf("\nstartxref\n%d\n%%%%EOF\n", start)); err != nil {
		return nil, err
	}
	trailer, ok := o.(pdfDict)
	if !ok || l.i != len(data) {
		return nil, errors.New("the trailer is not valid")
	}
	return trailer, nil
}

// checkRefs checks that all references lead to an object, and that all objects
// are used.
func (doc *document) checkRefs(trailer pdfDict) error {
	used := make([]bool, len(doc.objects))
	var visit func(o any) error
	visit = func(o any) error {
		switch o := o.(type) {
		case pdfRef:
			if o < 1 || int(o) > len(doc.objects) {
				return fmt.Errorf("object %d does not exist", o)
			}
			if !used[o-1] {
				used[o-1] = true
				return visit(doc.objects[o-1])
			}
		case pdfArray:
			for _, v := range o {
				if err := visit(v); err != nil {
					return err
				}
			}
		case pdfDict:
			for _, v := range o {
				if err := visit(v); err != nil {
					return err
				}
			}
		case *pdfStream:
			return visit(o.pdfDict)
		}
		return nil
	}
	if err := visit(trailer); err != nil {
		return err
	}
	if i := slices.Index(used, false); i >= 0 {
		return fmt.Errorf("object %d is not used: %v", i+1, doc.objects[i])
	}
	return nil
}

// readPages collects the pages, with the entries that they inherit.
func (doc *document) readPages() error {
	tree, err := doc.typed(doc.root["Pages"], "Pages")
	if err != nil {
		return err
	}
	kids, err := doc.array(tree["Kids"])
	if err != nil {
		return err
	}
	if tree["Count"] != float64(len(kids)) || len(kids) == 0 {
		return fmt.Errorf("there are %d pages, but the count is %v", len(kids), tree["Count"])
	}
	for _, kid := range kids {
		page, err := doc.typed(kid, "Page")
		if err != nil {
			return err
		}
		if page["Parent"] != doc.root["Pages"] {
			return errors.New("a page has the wrong parent")
		}
		for _, key := range []string{"MediaBox", "Resources"} {
			if page[key] == nil {
				page[key] = tree[key]
			}
		}
		doc.pages = append(doc.pages, page)
		doc.refs = append(doc.refs, kid.(pdfRef))
	}
	return nil
}

// checkForm checks that fields and annotations belong together.
func (doc *document) checkForm() error {
	widgets := map[pdfRef]bool{} // whether the field was found
	for i, page := range doc.pages {
		annots, err := doc.array(page["Annots"])
		if err != nil {
			return err
		}
		for _, o := range annots {
			ref, ok := o.(pdfRef)
			if !ok {
				return errors.New("an annotation is not an object of its own")
			}
			d, err := doc.typed(ref, "Annot")
			if err != nil {
				return err
			}
			if r, err := doc.numbers(d["Rect"]); err != nil || len(r) != 4 || r[0] > r[2] || r[1] > r[3] {
				return fmt.Errorf("an annotation has the rectangle %v", d["Rect"])
			}
			if d["Subtype"] != pdfName("Widget") {
				continue
			}
			if _, twice := widgets[ref]; twice || d["P"] != doc.refs[i] {
				return fmt.Errorf("the field %v is on the wrong page", d["T"])
			}
			widgets[ref] = false
		}
	}
	form, err := doc.dict(doc.root["AcroForm"])
	if err != nil {
		return err
	}
	fields, err := doc.array(form["Fields"])
	if err != nil {
		return err
	}
	for _, o := range fields {
		field, err := doc.dict(o)
		if err != nil {
			return err
		}
		if field["T"] == nil || field["FT"] == nil {
			return fmt.Errorf("a field has no name or type: %v", field)
		}
		kids := pdfArray{o}
		if field["Kids"] != nil {
			if kids, err = doc.array(field["Kids"]); err != nil {
				return err
			}
		}
		for _, kid := range kids {
			ref, _ := kid.(pdfRef)
			if found, ok := widgets[ref]; !ok || found {
				return fmt.Errorf("the field %v is not on a page, or there twice", field["T"])
			}
			widgets[ref] = true
			if d, err := doc.dict(kid); err != nil || kid != o && d["Parent"] != o {
				return fmt.Errorf("a button of the field %v has the wrong parent", field["T"])
			}
		}
	}
	for ref, found := range widgets {
		if !found {
			return fmt.Errorf("object %d is not in the form", ref)
		}
	}
	return nil
}

// get follows a reference.
func (doc *document) get(o any) any {
	if r, ok := o.(pdfRef); ok {
		return doc.objects[r-1] // checkRefs has checked the number
	}
	return o
}

// lookup follows a reference to an object of type T. A missing object is not an error.
func lookup[T any](doc *document, o any) (T, error) {
	o = doc.get(o)
	v, ok := o.(T)
	if !ok && o != nil {
		return v, fmt.Errorf("%v is not a %T", o, v)
	}
	return v, nil
}

func (doc *document) dict(o any) (pdfDict, error)      { return lookup[pdfDict](doc, o) }
func (doc *document) array(o any) (pdfArray, error)    { return lookup[pdfArray](doc, o) }
func (doc *document) stream(o any) (*pdfStream, error) { return lookup[*pdfStream](doc, o) }

// typed returns a dictionary of its own that must have the given type.
func (doc *document) typed(o any, typ pdfName) (pdfDict, error) {
	if r, ok := o.(pdfRef); !ok || r < 1 || int(r) > len(doc.objects) {
		return nil, fmt.Errorf("%v is not a reference to a %s", o, typ)
	}
	d, err := doc.dict(o)
	if err == nil && d["Type"] != typ {
		err = fmt.Errorf("%v is not a %s", d, typ)
	}
	return d, err
}

func (doc *document) numbers(o any) ([]float64, error) {
	a, err := doc.array(o)
	if err != nil {
		return nil, err
	}
	var out []float64
	for _, v := range a {
		n, ok := doc.get(v).(float64)
		if !ok {
			return nil, fmt.Errorf("%v is not a number", v)
		}
		out = append(out, n)
	}
	return out, nil
}

// content returns the decoded content of a stream.
func (s *pdfStream) content() ([]byte, error) {
	switch s.pdfDict["Filter"] {
	case nil:
		return s.raw, nil
	case pdfName("FlateDecode"):
	default:
		return nil, fmt.Errorf("filter %v is not supported", s.pdfDict["Filter"])
	}
	z, err := zlib.NewReader(bytes.NewReader(s.raw))
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(z)
	if err != nil {
		return nil, err
	}
	params, ok := s.pdfDict["DecodeParms"].(pdfDict)
	if !ok {
		return data, nil
	}
	colors, _ := params["Colors"].(float64)
	columns, _ := params["Columns"].(float64)
	if params["Predictor"] != 15.0 || params["BitsPerComponent"] != 8.0 || colors < 1 || columns < 1 {
		return nil, fmt.Errorf("parameters %v are not supported", params)
	}
	return unfilter(data, int(colors), int(colors*columns))
}

// unfilter reverses the filters of PNG images. Each row starts with the number
// of its filter; size is the number of bytes per pixel.
func unfilter(data []byte, size, width int) ([]byte, error) {
	if len(data)%(width+1) != 0 {
		return nil, fmt.Errorf("%d bytes in rows of %d", len(data), width+1)
	}
	var out []byte
	above := make([]byte, width)
	for len(data) > 0 {
		filter, row := data[0], bytes.Clone(data[1:width+1])
		data = data[width+1:]
		for i := range row {
			var a, b, c int // left, above, above left
			b = int(above[i])
			if i >= size {
				a, c = int(row[i-size]), int(above[i-size])
			}
			add := 0
			switch filter {
			case 0:
			case 1:
				add = a
			case 2:
				add = b
			case 3:
				add = (a + b) / 2
			case 4:
				abs := func(n int) int { return max(n, -n) }
				pa, pb, pc := abs(b-c), abs(a-c), abs(a+b-2*c)
				switch {
				case pa <= pb && pa <= pc:
					add = a
				case pb <= pc:
					add = b
				default:
					add = c
				}
			default:
				return nil, fmt.Errorf("unknown PNG filter %d", filter)
			}
			row[i] += byte(add)
		}
		out = append(out, row...)
		above = row
	}
	return out, nil
}

// str returns the text of a string or name.
func str(t *testing.T, o any) string {
	t.Helper()
	switch o := o.(type) {
	case nil:
		return ""
	case pdfName:
		return string(o)
	case string:
		rest, ok := strings.CutPrefix(o, "\xFE\xFF")
		if !ok {
			return o
		}
		var units []uint16
		for i := 0; i+1 < len(rest); i += 2 {
			units = append(units, uint16(rest[i])<<8|uint16(rest[i+1]))
		}
		return string(utf16.Decode(units))
	}
	t.Fatalf("%v is not text", o)
	return ""
}
