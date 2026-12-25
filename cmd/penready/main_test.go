package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "a.html")
	if err := os.WriteFile(in, []byte("<p>Hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	isPDF := func(b []byte) bool { return bytes.HasPrefix(b, []byte("%PDF-")) }

	if err := run([]string{in}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.pdf")); !isPDF(b) {
		t.Error("no default output")
	}
	out := filepath.Join(dir, "b.pdf")
	if err := run([]string{in, "-o", out}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); !isPDF(b) {
		t.Error("no output for -o")
	}
	var buf bytes.Buffer
	if err := run([]string{"-"}, strings.NewReader("<p>Hi"), &buf); err != nil || !isPDF(buf.Bytes()) {
		t.Errorf("standard input: %v", err)
	}

	for _, args := range [][]string{{}, {in, in}, {"--nope", in}, {in, "-o", in}, {filepath.Join(dir, "missing.html")}} {
		if err := run(args, nil, &buf); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	bad := filepath.Join(dir, "bad.html")
	if err := os.WriteFile(bad, []byte("<video></video>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{bad}, nil, nil); err == nil {
		t.Error("no error for bad input")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.pdf")); err == nil {
		t.Error("output was written for bad input")
	}
}
