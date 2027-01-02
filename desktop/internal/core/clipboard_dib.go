package core

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"

	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"golang.org/x/image/bmp"
)

// CF_DIB omits the 14-byte BMP file header.
func windowsClipboardImage(data, dib []byte) ([]byte, error) {
	if data != nil {
		return normalizeClipboardPNG(data, true)
	}
	u := binary.LittleEndian
	if len(dib) < 40 || len(dib) > files.MaxClipboardImageSize-14 || u.Uint32(dib) != 40 || u.Uint32(dib[16:]) != 0 || u.Uint32(dib[32:]) != 0 {
		return nil, i18n.Error("image.read")
	}
	if depth := u.Uint16(dib[14:]); depth != 24 && depth != 32 {
		return nil, i18n.Error("image.read")
	}
	b := append(make([]byte, 14), dib...)
	copy(b, "BM")
	u.PutUint32(b[2:], uint32(len(b)))
	u.PutUint32(b[10:], 54)
	return files.ClipboardPNG(b, nil)
}

func clipboardDIB(body []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	// Reserve the BMP header and aligned rows before writing a full-size bitmap.
	size := img.Bounds().Size()
	switch img.(type) {
	case *image.Gray, *image.Paletted:
		buf.Grow(54 + 1024 + ((size.X+3)&^3)*size.Y)
	case *image.NRGBA:
		buf.Grow(54 + 4*size.X*size.Y)
	default:
		buf.Grow(54 + ((3*size.X+3)&^3)*size.Y)
	}
	if err = bmp.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes()[14:], nil
}
