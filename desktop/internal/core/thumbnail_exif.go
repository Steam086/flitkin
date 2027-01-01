package core

import (
	"encoding/binary"
	"image"
)

func jpegOrientation(data []byte) int {
	if len(data) < 2 || string(data[:2]) != "\xff\xd8" {
		return 1
	}
	data = data[2:]
	for len(data) >= 4 && data[0] == 0xff {
		marker := data[1]
		if marker == 0xff {
			data = data[1:]
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			break
		}
		n := int(binary.BigEndian.Uint16(data[2:]))
		if n < 2 || n > len(data)-2 {
			break
		}
		payload := data[4 : 2+n]
		if marker == 0xe1 && len(payload) >= 6 && string(payload[:6]) == "Exif\x00\x00" {
			return exifOrientation(payload[6:])
		}
		data = data[2+n:]
	}
	return 1
}

// Only IFD0 describes the main image. Never follow offsets to embedded thumbnails.
func exifOrientation(tiff []byte) int {
	if len(tiff) < 10 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:4]) {
	case "II\x2a\x00":
		order = binary.LittleEndian
	case "MM\x00\x2a":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := order.Uint32(tiff[4:])
	if offset < 8 || offset > uint32(len(tiff)-2) {
		return 1
	}
	ifd := tiff[offset:]
	count := int(order.Uint16(ifd))
	if count > (len(ifd)-2)/12 {
		return 1
	}
	for i := range count {
		entry := ifd[2+12*i:]
		if order.Uint16(entry) == 0x0112 && order.Uint16(entry[2:]) == 3 && order.Uint32(entry[4:]) == 1 {
			if v := order.Uint16(entry[8:]); v >= 1 && v <= 8 {
				return int(v)
			}
		}
	}
	return 1
}

func orientThumbnail(src *image.RGBA, orientation int) *image.RGBA {
	if orientation == 1 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	bounds := src.Rect
	if orientation >= 5 {
		bounds = image.Rect(0, 0, h, w)
	}
	dst := image.NewRGBA(bounds)
	for y := range h {
		for x := range w {
			u, v := x, y
			switch orientation {
			case 2:
				u = w - 1 - x
			case 3:
				u, v = w-1-x, h-1-y
			case 4:
				v = h - 1 - y
			case 5:
				u, v = y, x
			case 6:
				u, v = h-1-y, x
			case 7:
				u, v = h-1-y, w-1-x
			case 8:
				u, v = y, w-1-x
			}
			dst.SetRGBA(u, v, src.RGBAAt(x, y))
		}
	}
	return dst
}
