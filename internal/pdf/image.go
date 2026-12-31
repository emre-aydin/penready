package pdf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strconv"

	"github.com/emre-aydin/penready/internal/layout"
)

// addImage adds an image and reports whether it has transparent parts.
func (f *file) addImage(img *layout.Image) (r ref, transparent bool, err error) {
	width, height := img.Width, img.Height
	if img.Orientation >= 5 {
		width, height = height, width
	}
	d := dict{
		"Type": "/XObject", "Subtype": "/Image", "BitsPerComponent": "8",
		"Width": strconv.Itoa(width), "Height": strconv.Itoa(height),
	}
	if img.JPEG != nil {
		d["Filter"] = "/DCTDecode"
		switch img.Colors {
		case color.GrayModel:
			d["ColorSpace"] = "/DeviceGray"
		case color.CMYKModel:
			d["ColorSpace"] = "/DeviceCMYK"
			d["Decode"] = "[1 0 1 0 1 0 1 0]" // such files are inverted
		default:
			d["ColorSpace"] = "/DeviceRGB"
		}
		return f.stream(d, img.JPEG), false, nil
	}

	pixels := img.Pixels
	if !pixels.Opaque() {
		transparent = true
		// PDF files have the transparency in an image of its own.
		alpha := image.NewGray(pixels.Rect)
		opaque := image.NewNRGBA(pixels.Rect)
		draw.Draw(opaque, opaque.Rect, image.Black, image.Point{}, draw.Src)
		for i := range alpha.Pix {
			alpha.Pix[i] = pixels.Pix[4*i+3]
			copy(opaque.Pix[4*i:4*i+3], pixels.Pix[4*i:])
		}
		pixels = opaque
		mask := dict{
			"Type": "/XObject", "Subtype": "/Image", "BitsPerComponent": "8",
			"Width": d["Width"], "Height": d["Height"], "ColorSpace": "/DeviceGray",
		}
		r, err := f.samples(mask, alpha, 1)
		if err != nil {
			return 0, false, err
		}
		d["SMask"] = r.String()
	}
	d["ColorSpace"] = "/DeviceRGB"
	r, err = f.samples(d, pixels, 3)
	return r, transparent, err
}

// orientations has the matrix for each Exif orientation. It maps the unit
// square, which an image fills, to itself.
var orientations = [9][6]float64{
	1: {1, 0, 0, 1, 0, 0},
	2: {-1, 0, 0, 1, 1, 0},
	3: {-1, 0, 0, -1, 1, 1},
	4: {1, 0, 0, -1, 0, 1},
	5: {0, -1, -1, 0, 1, 1},
	6: {0, -1, 1, 0, 0, 1},
	7: {0, 1, 1, 0, 0, 0},
	8: {0, 1, -1, 0, 1, 0},
}

// samples adds an image without transparency. PDF has the compression of PNG,
// so this takes the data out of a PNG file.
func (f *file) samples(d dict, img image.Image, colors int) (ref, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return 0, err
	}
	var data []byte
	for chunks := buf.Bytes()[8:]; len(chunks) >= 12; {
		n := int(binary.BigEndian.Uint32(chunks))
		kind, body := string(chunks[4:8]), chunks[8:8+n]
		chunks = chunks[12+n:]
		switch kind {
		case "IHDR":
			// The color types are 0 for gray and 2 for RGB.
			if depth, typ := body[8], int(body[9]); depth != 8 || typ != colors-1 {
				return 0, errors.New("unexpected format of an encoded image")
			}
		case "IDAT":
			data = append(data, body...)
		}
	}
	d["Filter"] = "/FlateDecode"
	d["DecodeParms"] = dict{
		"Predictor": "15", "Colors": strconv.Itoa(colors), "BitsPerComponent": "8", "Columns": d["Width"],
	}.String()
	return f.stream(d, data), nil
}
