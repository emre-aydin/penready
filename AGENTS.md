# AGENTS.md

penready is a Go library that converts HTML into PDF files with fillable form fields and signature fields. Read
[README.md](README.md) for what it supports.

## Commands

Go and golangci-lint are pinned in `mise.toml`. The golangci-lint version is repeated in `.github/workflows/release.yml`.

```bash
golangci-lint run ./...                              # includes go vet; settings in .golangci.yml
go test -race ./...
go test -fuzz FuzzConvert -fuzztime 40s .            # after changes to parsing or layout
go run ./cmd/penready examples/order-form.html       # writes examples/order-form.pdf
```

Tests do not show whether a page looks right. After layout or drawing changes, convert the examples and look at the PDFs.

## Structure

| Path | Purpose |
|---|---|
| `penready.go` | public API: `Convert`, `Options`, `Error` |
| `internal/markup` | reports broken HTML that a parser would silently repair |
| `internal/css` | parses style sheets and values |
| `internal/fonts` | finds fonts and measures text |
| `internal/layout` | HTML and CSS to drawing operations per page; `attrs.go` lists the allowed attributes |
| `internal/pdf` | draws with fpdf, then adds the form fields with pdfcpu |
| `cmd/penready` | thin command line wrapper |

## Rules

- **Library first.** Design for Go callers: `fs.FS` for input files, no global state, safe for concurrent use, no mention
  of command line flags in errors. Logic does not belong in `cmd/penready`.
- **Pure Go.** No browser, no cgo. Ask before adding a dependency.
- **Never render something wrong silently.** Unsupported or invalid input is an error. Report it through `problems`, so
  that the caller sees all of them at once, and write nothing to the output.
- **Never load anything from the network.**
- A new HTML or CSS feature needs a test, an error for the parts that are left out, and an update of the README.

## Pitfalls

- Layout works in points: 1 CSS px is 0.75 pt. The engine uses one endless page, and `paginate` cuts it into pages.
- Create pdfcpu configurations with `model.NewStatelessConfiguration()`. The default one writes to the user's home
  directory, and turning that off changes a global variable.
- The "on" state of check boxes must be named `Yes`. Apple's PDFKit loses the tick otherwise.
- `SigFlags` is left out on purpose, because some tools take it as a sign that the document is already signed.

## Git

- Never commit PDFs.
- Commit or push only when asked. Do not add AI tools as authors or co-authors.
