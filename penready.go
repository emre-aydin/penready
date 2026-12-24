// Package penready converts HTML into PDF files that are ready to be filled in
// and signed. Form controls become interactive PDF fields, and signature
// placeholders become signature fields.
//
// It supports a documented subset of HTML and CSS and never guesses: anything
// outside of that subset is reported as an error.
package penready

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/emre-aydin/penready/internal/fonts"
	"github.com/emre-aydin/penready/internal/layout"
	"github.com/emre-aydin/penready/internal/markup"
	"github.com/emre-aydin/penready/internal/pdf"
)

// Options configures Convert. The zero value is ready to use.
type Options struct {
	// Files holds the images and style sheets that the HTML refers to, for
	// example an embed.FS or os.DirFS("templates"). If it is nil, only data
	// URIs can be used.
	Files fs.FS
	// Fonts are file systems with additional TrueType fonts (.ttf) in their
	// root directory. The fonts are used by family name.
	Fonts []fs.FS
}

// Error is returned by Convert if the HTML has unsupported or invalid content.
// It lists all problems that were found.
type Error struct {
	Problems []string
}

func (e *Error) Error() string { return (&layout.Error{Problems: e.Problems}).Error() }

// Convert reads HTML from r and writes a PDF to w. Nothing is written if the
// HTML cannot be converted. It is safe for concurrent use.
func Convert(w io.Writer, r io.Reader, opts Options) error {
	set, err := fonts.NewSet()
	if err != nil {
		return fmt.Errorf("fonts: %w", err)
	}
	for _, fsys := range opts.Fonts {
		if err := set.AddFS(fsys); err != nil {
			return err
		}
	}
	src, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if !utf8.Valid(src) {
		return fmt.Errorf("html: the input is not valid UTF-8")
	}
	root, err := html.Parse(bytes.NewReader(src))
	if err != nil {
		return fmt.Errorf("html: %w", err)
	}
	doc, err := layout.Layout(layout.Source{
		Root: root, Files: opts.Files, Problems: markup.Check(src, root),
	}, set)
	var problems *layout.Error
	if errors.As(err, &problems) {
		return &Error{Problems: problems.Problems}
	}
	if err != nil {
		return err
	}
	return pdf.Write(w, doc, set)
}
