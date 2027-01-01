# penready

Converts HTML into PDF files that are ready for the pen: form controls become fillable PDF fields, and signature
placeholders become signature fields. Pure Go, no browser needed.

Watch the video below (80 seconds, no sound) to see how it works.

https://github.com/user-attachments/assets/f6faf486-dbbe-43b0-947f-2c9efc59e039

```bash
go get github.com/emre-aydin/penready
```

```go
//go:embed templates
var templates embed.FS

func orderForm(w io.Writer, html io.Reader) error {
	files, err := fs.Sub(templates, "templates")
	if err != nil {
		return err
	}
	return penready.Convert(w, html, penready.Options{Files: files})
}
```

`Files` holds the images and style sheets that the HTML refers to; use `os.DirFS(dir)` for a directory on disk. References
cannot leave it. `Convert` is safe for concurrent use and writes nothing if the HTML has problems. In that case it
returns a `*penready.Error` that lists all of them.

> [!WARNING]
> Do not convert HTML from people you do not trust. penready does not limit the size of the input, the number of pages or
> the time and memory it needs, so a hostile document can overload your application. Only images that have to be decoded
> are limited, to 25 million pixels; JPEG photos are usually copied into the PDF as they are. It can also show any image in
> `Files`. Data that you insert into your own templates must be escaped, for example with `html/template`.

[examples](examples) has a quote and an order form to start from.

## Forms

| HTML | PDF |
|---|---|
| `<input type="text">`, also `email`, `tel`, `url`, `number`, `date`, `password` | text field |
| `<textarea>` | text field with several lines |
| `<input type="checkbox">`, `<input type="radio">` | checkbox, radio buttons |
| `<select>` | drop-down list |
| any element with `data-signature="name"` | empty signature field |

- Every field needs a unique `name`; radio buttons of a group share one. `readonly` and `disabled` must be on all buttons
  of a group or on none, because PDF can only make the whole group read-only.
- `value`, `checked`, `selected`, `required`, `readonly`, `disabled` and `maxlength` work as in HTML. The label of a
  field becomes its tooltip.
- A ticked checkbox has the PDF value `Yes`; its HTML `value` becomes the export value.
- An option with `value=""`, such as "Please choose", gets its label as value. In a `required` drop-down it is left out, so
  that the field starts empty.
- `number`, `date` and `email` fields accept any text, because PDF has no equivalent without JavaScript.
- A `value` that does not fit its field is an error, because its end would not be visible. This also applies to the text of
  a `<textarea>` and to the selected option of a drop-down. What people type into the PDF later is not limited.
- Text in fields is limited to Western European, Turkish, Polish and most Czech letters.

## Signatures

```html
<div data-signature="customer" data-anchor="/sign-customer/"></div>
```

The placeholder must be empty. Set its size with `width` and `height`.

There are two ways for an e-signature platform to find the place to sign:

- **Signature field.** DocuSign converts it to a signing tab if PDF field transformation is turned on
  (`transformPdfFields` in the API).
- **Anchor text.** `data-anchor` adds tiny white text at the lower left of the field. Use a different one for each
  signer and refer to it as the anchor string of a tab. It also works on form controls, for example for the date.

## Supported HTML and CSS

penready is made for templates that you control. It is strict, because a contract with a missing field or a cut-off
sentence is worse than an error. It reports all problems it finds together, among them:

- elements, attributes and CSS it does not support, including misspelled ones such as `data-signatur`
- broken markup that a browser would silently repair: unclosed or wrongly nested tags, unclosed comments, content in the
  wrong part of a table (end tags that HTML allows to leave out, such as `</li>`, are fine)
- content that runs off the edge of the page
- fields and images that overlap something or are wider than their table cell
- field values that are cut off, because the field is too small
- fields without a unique `name`, an `id` that is used twice, and radio groups with more than one checked button
- missing images, links without a target, and characters that the font does not have

Your own `data-*` attributes and those that only matter in a browser, such as `aria-*` or `autocomplete`, are ignored.
Penready does not check whether field values make sense, for example whether the value of an `email` field is an address.

What it supports:

- **HTML:** headings, paragraphs, lists, tables with `colspan` and `rowspan`, images (PNG, JPEG, GIF), links, form
  controls, and the usual inline elements. No scripts.
- **Links:** to an `id` in the document (`#id`), or full addresses with `http`, `https`, `mailto` or `tel`
- **Photos:** JPEG files are turned upright as their Exif data says
- **Text:** `color`, `font-*`, `line-height`, `text-align`, `text-decoration`, `text-transform`, `white-space`,
  `vertical-align`, `list-style-type`
- **Boxes:** `margin`, `padding`, solid `border`, `background-color`, `width`, `height`, their `min-` and `max-width`
  variants, `box-sizing`, `display`
- **Flexbox:** one row, with `gap`, `flex`, `justify-content` and `align-items`
- **Tables:** `border-collapse`, `border-spacing`, repeated `<thead>` (without form fields when it is repeated)
- **Pages:** `@page { size; margin }`, `break-before`, `break-after`, `break-inside`, also on table rows and row groups

Not supported: grid, floats, positioning, wrapping flex rows, rounded corners, `calc()`, variables, SVG, and
scripts that need shaping such as Arabic or Hindi. Images and style sheets must be local files or data URIs; nothing is
loaded from the network.

An element with `data-page-header` or `data-page-footer` is repeated on every page. Inside of it, use
`<span data-page-number></span>` and `<span data-page-count></span>`.

Tables can continue on the next page, but only between rows. Rows that are joined by a cell with `rowspan` stay together;
if they do not fit on one page, that is an error. To keep a table, a row group such as `<tbody>` or
any other block together, use `break-inside`:

```css
table, .keep-together { break-inside: avoid }
```

It then moves to the next page if it does not fit on the current one. A block that is taller than a page is still split,
without an error. In a flex row, set `break-inside` on the container; it has no effect on the items.

## Fonts

The [Go fonts](https://go.dev/blog/go-fonts) are built in as `sans-serif` and `monospace`. Add your own TrueType fonts
with `Options.Fonts` and use them by family name.

The values of form fields are drawn with Liberation Sans, which has the letter widths of Helvetica. A small part of it is
embedded in each PDF with fields, and the whole font is built into programs that use penready.

## Command line

A small command wraps the library, which is handy for trying out templates:

```bash
go run github.com/emre-aydin/penready/cmd/penready@latest agreement.html -o agreement.pdf
```

`--fonts DIR` adds fonts, and `--help` lists all options.

Binaries for Linux, macOS and Windows are on the [releases page](https://github.com/emre-aydin/penready/releases).

## Development

```bash
golangci-lint run ./...
go test ./...
go test -fuzz FuzzConvert -fuzztime 60s .
```

Pushing a version tag such as `v0.1.0` runs the linter and the tests, and publishes a release.

`internal/css` parses style sheets, `internal/layout` turns HTML into positioned drawing operations, and `internal/pdf`
writes them to a PDF file, together with the links and form fields.

## License

[MIT](LICENSE)

The built-in fonts have their own licenses: the Go fonts a [BSD license](https://go.dev/LICENSE), and Liberation Sans
the [SIL Open Font License 1.1](https://github.com/go-fonts/liberation/blob/main/LICENSE-SIL). If you distribute a
program that uses penready, include these licenses with it.
