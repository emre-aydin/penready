package layout

import (
	"bytes"
	"encoding/binary"
)

// orientation returns how a JPEG file has to be turned or mirrored to be shown
// upright, as a number from 1 (not at all) to 8. Cameras store it in the Exif
// data. As in browsers, data that makes no sense is ignored.
func orientation(jpeg []byte) int {
	const start, scan, app1 = 0xD8, 0xDA, 0xE1
	if len(jpeg) < 2 || jpeg[0] != 0xFF || jpeg[1] != start {
		return 1
	}
	for rest := jpeg[2:]; len(rest) >= 4 && rest[0] == 0xFF; {
		marker := rest[1]
		if marker == 0xFF { // padding
			rest = rest[1:]
			continue
		}
		size := int(binary.BigEndian.Uint16(rest[2:]))
		if marker == scan || size < 2 || len(rest) < 2+size {
			return 1
		}
		if exif, ok := bytes.CutPrefix(rest[4:2+size], []byte("Exif\x00\x00")); ok && marker == app1 {
			return exifOrientation(exif)
		}
		rest = rest[2+size:]
	}
	return 1
}

// exifOrientation reads the orientation from Exif data, which has the format
// of a TIFF file.
func exifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return 1
	}
	at := uint64(order.Uint32(tiff[4:]))
	if at+2 > uint64(len(tiff)) {
		return 1
	}
	entries := tiff[at+2:]
	const entrySize, tag, short = 12, 0x0112, 3
	for range order.Uint16(tiff[at:]) {
		if len(entries) < entrySize {
			break
		}
		if order.Uint16(entries) == tag && order.Uint16(entries[2:]) == short {
			if v := order.Uint16(entries[8:]); v >= 1 && v <= 8 {
				return int(v)
			}
			break
		}
		entries = entries[entrySize:]
	}
	return 1
}
