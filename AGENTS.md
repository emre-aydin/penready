# AGENTS.md

penready is a Go library that converts HTML into PDF files with fillable form fields and signature fields. Read
[README.md](README.md) for what it supports.

## Commands

Go and golangci-lint are pinned in `mise.toml`. The golangci-lint version is repeated in `.github/workflows/release.yml`.

```bash
golangci-lint run ./...                              # includes go vet; settings in .golangci.yml
go test -race ./...
go test -run TestPages -artifacts .                  # keeps images of pages that look different
go test -run TestPages -update .                     # new reference images, after intended changes
go test -fuzz FuzzConvert -fuzztime 40s .            # after changes to parsing or layout
go run ./cmd/penready examples/order-form.html       # writes examples/order-form.pdf
```

`TestPages` compares the examples and `testdata/pages/*.html` with reference images. It only knows that a page has
changed, not that it is right: look at every new reference image before you keep it. The images come from a small PDF
renderer in `render_test.go`. After larger drawing changes, also look at the PDFs in a real viewer.

## Structure

| Path | Purpose |
|---|---|
| `penready.go` | public API: `Convert`, `Options`, `Error` |
| `internal/markup` | reports broken HTML that a parser would silently repair |
| `internal/css` | parses style sheets and values |
| `internal/fonts` | finds fonts and measures text; `subset.go` reduces a font to the characters in use |
| `internal/layout` | HTML and CSS to drawing operations per page; `attrs.go` lists the allowed attributes |
| `internal/pdf` | draws pages, links, form fields, fonts and images; `file.go` has the PDF syntax and writes the file |
| `cmd/penready` | thin command line wrapper |
| `testdata/pages` | test pages and reference images for `TestPages` |

## Rules

- **Library first.** Design for Go callers: `fs.FS` for input files, no global state, safe for concurrent use, no mention
  of command line flags in errors. Logic does not belong in `cmd/penready`.
- **Pure Go.** No browser, no cgo. Ask before adding a dependency.
- **Never render something wrong silently.** Unsupported or invalid input is an error. Report it through `problems`, so
  that the caller sees all of them at once, and write nothing to the output.
- **Never load anything from the network.**
- A new HTML or CSS feature needs a test, an error for the parts that are left out, and an update of the README. If it
  changes how a page looks, add it to a page in `testdata/pages`.

## Pitfalls

- Layout works in points: 1 CSS px is 0.75 pt. The engine uses one endless page, and `paginate` cuts it into pages.
- Text on the page is stored as glyph numbers of the font subset, not as characters. Only `ToUnicode` makes it possible to
  search it, and e-signature platforms need that to find `data-anchor`.
- `read_test.go` is a strict PDF reader for the tests. It knows only what penready writes, so a new kind of object may
  need an addition there.
- The "on" state of check boxes must be named `Yes`. Apple's PDFKit loses the tick otherwise.
- Acrobat needs `Widths` for the Helvetica of the form fields, or the extra letters overlap. It also knows `İ` only as
  `Idot`. PDFKit hides both mistakes.
- The values in the file are drawn with an embedded subset of Liberation Sans, which has the widths of Helvetica. With the
  Helvetica of the viewer, DocuSign and Poppler leave out `İ`, because their replacement fonts do not know `Idot`. Text
  that people type still uses Helvetica, so fields stay limited to the characters of `EncodeHelvetica`, and the fit checks
  measure with Helvetica's widths. Do not build `İ` from `I` and a dot: Firefox reads the value of a field from the
  drawn text.
- `SigFlags` is left out on purpose, because some tools take it as a sign that the document is already signed.

## Git

- Always work on `main`. Do not create branches or pull requests; commit and push directly to `main`.
- Never commit PDFs.
- Commit or push only when asked. Do not add AI tools as authors or co-authors.

## Releases

- Release only when asked. Tag the pushed commit on `main` with the next version (lightweight tag, such as `v0.2.2`:
  patch for fixes, minor for new features) and push the tag. `.github/workflows/release.yml` then runs the linter and
  the tests, builds the binaries and publishes the release with notes that GitHub generates.
- Those notes are only a link to the changes. After the workflow has finished, always replace them with notes for users
  (`gh release edit vX.Y.Z --notes-file FILE`), without being asked: what is fixed or new and what it means for callers,
  under headings such as "Fixed", "Added" and "Good to know" (changed output, new dependencies, licenses). Keep the
  "Full Changelog" link at the end.
