package penready

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const references = "testdata/pages"

var update = flag.Bool("update", false, "write new reference images to "+references+"; look at them before you commit them")

// TestPages compares how the pages of testdata/pages/*.html and of the examples
// look with reference images. AGENTS.md describes how to work with them.
func TestPages(t *testing.T) {
	for _, dir := range []string{references, "examples"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.html"))
		if len(files) == 0 {
			t.Fatalf("no HTML files in %s", dir)
		}
		for _, file := range files {
			name := strings.TrimSuffix(filepath.Base(file), ".html")
			t.Run(name, func(t *testing.T) {
				src, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				pages, err := renderPages(open(t, convert(t, string(src), os.DirFS(dir))), 1.5)
				if err != nil {
					t.Fatal(err)
				}
				comparePages(t, name, pages)
			})
		}
	}
}

func comparePages(t *testing.T, name string, pages []*image.RGBA) {
	t.Helper()
	old, _ := filepath.Glob(filepath.Join(references, name+".page*.png"))
	if *update {
		for _, ref := range old {
			if err := os.Remove(ref); err != nil {
				t.Fatal(err)
			}
		}
	} else if len(old) != len(pages) {
		t.Errorf("got %d pages, but there are %d reference images", len(pages), len(old))
	}
	for i, got := range pages {
		file := fmt.Sprintf("%s.page%d.png", name, i+1)
		ref := filepath.Join(references, file)
		if *update {
			writePNG(t, ref, got)
			continue
		}
		want, err := readPNG(ref)
		if err != nil {
			t.Error(err)
		} else if want.Rect != got.Rect {
			t.Errorf("page %d has %v pixels, want %v", i+1, got.Rect.Max, want.Rect.Max)
		} else if n, area, diff := compareImages(want, got); n > 0 {
			t.Errorf("page %d looks different: %d pixels in %v", i+1, n, area)
			writePNG(t, filepath.Join(t.ArtifactDir(), "diff-"+file), diff)
		} else {
			continue
		}
		writePNG(t, filepath.Join(t.ArtifactDir(), file), got)
	}
	if t.Failed() {
		t.Log("run the test with -artifacts to keep images of the result, with differences in red")
	}
}

// compareImages counts the pixels that differ and marks them in red.
func compareImages(want, got *image.RGBA) (n int, area image.Rectangle, diff *image.RGBA) {
	// Rounding differs a little between processors.
	const tolerance = 8
	diff = image.NewRGBA(want.Rect)
	for y := range want.Rect.Dy() {
		for x := range want.Rect.Dx() {
			a, b := want.RGBAAt(x, y), got.RGBAAt(x, y)
			d := max(distance(a.R, b.R), distance(a.G, b.G), distance(a.B, b.B))
			if d <= tolerance {
				// Pale, so that the differences stand out.
				gray := 192 + color.GrayModel.Convert(b).(color.Gray).Y/4
				diff.SetRGBA(x, y, color.RGBA{gray, gray, gray, 255})
				continue
			}
			n++
			area = area.Union(image.Rect(x, y, x+1, y+1))
			diff.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	return n, area, diff
}

func distance(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }

func readPNG(name string) (*image.RGBA, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	out := image.NewRGBA(img.Bounds())
	draw.Draw(out, out.Rect, img, img.Bounds().Min, draw.Src)
	return out, nil
}

func writePNG(t *testing.T, name string, img image.Image) {
	t.Helper()
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Error(err)
	}
	if err := f.Close(); err != nil {
		t.Error(err)
	}
}
