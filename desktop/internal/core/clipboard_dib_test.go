package core

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"

	"flitkin/internal/i18n"
	"golang.org/x/image/bmp"
)

func TestWindowsClipboardPNG(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 7, 4))
	src.SetNRGBA(3, 1, color.NRGBA{R: 201, G: 12, B: 83, A: 97})
	var buf bytes.Buffer
	must(t, png.Encode(&buf, src))
	input := buf.Bytes()
	for _, padding := range [][]byte{nil, make([]byte, 7), []byte("private")} {
		block := append(bytes.Clone(input), padding...)
		out, err := windowsClipboardImage(block, nil)
		must(t, err)
		if !bytes.Equal(out, input) || &out[0] != &block[0] || cap(out) != len(out) {
			t.Fatal("PNG was re-encoded or exposed allocation padding")
		}
	}
	dib, err := clipboardDIB(input)
	must(t, err)
	var want bytes.Buffer
	must(t, bmp.Encode(&want, src))
	if !bytes.Equal(dib, want.Bytes()[14:]) {
		t.Fatal("changed CF_DIB representation")
	}
	corrupt := bytes.Clone(input)
	corrupt[len(corrupt)-1] ^= 1
	if _, err := windowsClipboardImage(corrupt, dib); err == nil || err.Error() != i18n.Wire("image.read") {
		t.Fatal("retried invalid PNG as DIB", err)
	}
}

func TestWindowsClipboardDIB(t *testing.T) {
	for _, depth := range []uint16{24, 32} {
		dib := make([]byte, 44)
		le := binary.LittleEndian
		le.PutUint32(dib, 40)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], 1)
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], depth)
		copy(dib[40:], []byte{10, 20, 30, 255})
		out, err := windowsClipboardImage(nil, dib)
		must(t, err)
		img, err := png.Decode(bytes.NewReader(out))
		must(t, err)
		if got := color.NRGBAModel.Convert(img.At(0, 0)); got != (color.NRGBA{30, 20, 10, 255}) {
			t.Fatal(got)
		}
		for _, offset := range []int{0, 14, 16, 32} {
			bad := bytes.Clone(dib)
			bad[offset]++
			if _, err := windowsClipboardImage(nil, bad); err == nil {
				t.Fatalf("accepted invalid DIB at %d", offset)
			}
		}
	}
}

// Keep the original buffer growth policy for the Windows receive benchmark.
func baselineClipboardDIB(body []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := bmp.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes()[14:], nil
}

func TestWindowsClipboardDIBCompatibility(t *testing.T) {
	r := image.Rect(0, 0, 9, 5)
	for _, img := range []image.Image{image.NewGray(r), image.NewNRGBA64(r), image.NewRGBA(r), image.NewPaletted(r, color.Palette{color.Black, color.White})} {
		var buf bytes.Buffer
		must(t, png.Encode(&buf, img))
		want, err := baselineClipboardDIB(buf.Bytes())
		must(t, err)
		got, err := clipboardDIB(buf.Bytes())
		must(t, err)
		if !bytes.Equal(got, want) {
			t.Fatalf("changed DIB for %T", img)
		}
	}
}
