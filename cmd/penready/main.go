// Command penready converts an HTML file into a fillable and signable PDF.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/emre-aydin/penready"
)

const usage = `Usage: penready [options] input.html

Converts HTML into a PDF. Form controls become fillable fields and elements
with data-signature="name" become signature fields. Use - to read from
standard input.

Options:
  -o, --output FILE   output file (default: input name with .pdf, - for standard output)
      --fonts DIR     directory with additional .ttf fonts, may be repeated
  -h, --help          show this help
`

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "penready:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	var output string
	var fontDirs list
	flags := flag.NewFlagSet("penready", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&output, "o", "", "")
	flags.StringVar(&output, "output", "", "")
	flags.Var(&fontDirs, "fonts", "")

	// Allow options after the input file, too.
	var inputs []string
	for rest := args; ; {
		if err := flags.Parse(rest); errors.Is(err, flag.ErrHelp) {
			_, err := fmt.Fprint(stdout, usage)
			return err
		} else if err != nil {
			return fmt.Errorf("%w\n\n%s", err, usage)
		}
		if flags.NArg() == 0 {
			break
		}
		inputs = append(inputs, flags.Arg(0))
		rest = flags.Args()[1:]
	}
	if len(inputs) != 1 {
		return fmt.Errorf("expected one input file\n\n%s", usage)
	}

	input := inputs[0]
	in, dir := stdin, "."
	if input != "-" {
		f, err := os.Open(input)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }() // only read from
		in, dir = f, filepath.Dir(input)
	}
	if output == "" {
		output = "-"
		if input != "-" {
			output = strings.TrimSuffix(input, filepath.Ext(input)) + ".pdf"
		}
	}

	if output != "-" && filepath.Clean(output) == filepath.Clean(input) {
		return fmt.Errorf("the output file would overwrite the input file %s", input)
	}

	opts := penready.Options{Files: os.DirFS(dir)}
	for _, d := range fontDirs {
		opts.Fonts = append(opts.Fonts, os.DirFS(d))
	}
	var buf bytes.Buffer
	if err := penready.Convert(&buf, in, opts); err != nil {
		return err
	}
	if output == "-" {
		_, err := stdout.Write(buf.Bytes())
		return err
	}
	return os.WriteFile(output, buf.Bytes(), 0o644)
}
