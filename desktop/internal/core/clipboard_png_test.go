package core

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"math/rand/v2"
	"testing"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func TestDesktopClipboardPNG(t *testing.T) {
	var buf bytes.Buffer
	must(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 3, 2))))
	input := buf.Bytes()
	out, err := normalizeClipboardPNG(input, false)
	must(t, err)
	if len(out) != len(input) || &out[0] != &input[0] {
		t.Fatal("re-encoded direct-color PNG")
	}
	chunk := func(kind string, p []byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(len(p)))
		b = append(b, kind...)
		b = append(b, p...)
		return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
	}
	wrap := func(b []byte) []byte { return append(append(bytes.Clone(input[:33]), b...), input[len(input)-12:]...) }
	idat := input[41 : len(input)-16]
	split := wrap(append(chunk("IDAT", idat[:1]), chunk("IDAT", idat[1:])...))
	out, err = normalizeClipboardPNG(split, false)
	must(t, err)
	if !bytes.Equal(out, split) {
		t.Fatal("split stream changed")
	}
	meta := chunk("tEXt", []byte("name\x00private"))
	for _, b := range [][]byte{wrap(append(meta, chunk("IDAT", idat)...)), append(bytes.Clone(input), meta...)} {
		out, err = normalizeClipboardPNG(b, false)
		must(t, err)
		if bytes.Contains(out, []byte("private")) {
			t.Fatal("retained metadata")
		}
	}
	compress := func(raw []byte) []byte {
		var b bytes.Buffer
		w := zlib.NewWriter(&b)
		_, err := w.Write(raw)
		must(t, err)
		must(t, w.Close())
		return b.Bytes()
	}
	bad := bytes.Clone(idat)
	bad[len(bad)-1] ^= 1
	for _, data := range [][]byte{bad, idat[:len(idat)-1], append(bytes.Clone(idat), 0), compress(make([]byte, 25)), compress(make([]byte, 27)), compress(append([]byte{5}, make([]byte, 25)...))} {
		if _, err := normalizeClipboardPNG(wrap(chunk("IDAT", data)), false); err == nil || err.Error() != i18n.Wire("image.read") {
			t.Fatalf("bad stream: %v", err)
		}
	}
}

func TestDesktopClipboardPNGChecks(t *testing.T) {
	var buf bytes.Buffer
	must(t, png.Encode(&buf, image.NewNRGBA64(image.Rect(0, 0, 257, 130))))
	data := buf.Bytes()
	if out, err := reusableClipboardPNG(data, false); out == nil || err != nil {
		t.Fatal("16-bit PNG across inflate blocks", err)
	}
	for _, index := range []int{8, 12, 25, 29, 33, len(data) - 13, len(data) - 1} {
		bad := bytes.Clone(data)
		bad[index] ^= 1
		if _, err := normalizeClipboardPNG(bad, false); err == nil {
			t.Fatalf("CRC at %d", index)
		}
	}
	for _, dims := range [][2]uint32{{16385, 1}, {8000, 5001}} {
		bad := bytes.Clone(data)
		binary.BigEndian.PutUint32(bad[16:], dims[0])
		binary.BigEndian.PutUint32(bad[20:], dims[1])
		binary.BigEndian.PutUint32(bad[29:], crc32.ChecksumIEEE(bad[12:29]))
		if _, err := normalizeClipboardPNG(bad, false); err == nil || err.Error() != i18n.Wire("image.dimensions") {
			t.Fatalf("dimensions: %v", err)
		}
	}
}

func TestClipSyncValidatedPNG(t *testing.T) {
	h, _ := clipFixture(t)
	var buf bytes.Buffer
	must(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 23, 19))))
	slot := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Image|cs.Private, h.now(), buf.Bytes())
	frame := slot.Offer(cs.Data, 1, h.now(), false)
	var writes int
	h.write = func(_ context.Context, kind byte, data []byte, version uint64) error {
		writes++
		if kind != cs.Image || version != 72 || !bytes.Equal(data, buf.Bytes()) {
			t.Fatal("changed PNG or clipboard version")
		}
		return nil
	}
	bad := frame
	bad.Body = bytes.Clone(frame.Body)
	bad.Body[len(bad.Body)-1] ^= 1
	if h.apply(bad, 72, h.now()+3000) == nil || h.apply(frame, 72, h.now()) != errClipExpired || writes != 0 {
		t.Fatal("invalid or expired image reached the clipboard")
	}
	must(t, h.apply(frame, 72, h.now()+3000))
	if writes != 1 || h.applied != frame.Meta {
		t.Fatal("image was not applied exactly once")
	}
}

func BenchmarkDesktopClipboardPNG(b *testing.B) {
	benchmarkClipboardPNG(b, false)
}

func BenchmarkWindowsClipboardPNG(b *testing.B) {
	benchmarkClipboardPNG(b, true)
}

func benchmarkClipboardPNG(b *testing.B, withDIB bool) {
	for _, spec := range []struct {
		name string
		w, h int
	}{
		{"icon", 48, 48}, {"screen", 1920, 1080}, {"4k", 3840, 2160}, {"alpha", 1920, 1080},
	} {
		b.Run(spec.name, func(b *testing.B) {
			img := image.NewNRGBA(image.Rect(0, 0, spec.w, spec.h))
			rng := rand.New(rand.NewPCG(23, 17))
			for i := 0; i < len(img.Pix); i += 4 {
				x, y := i/4%spec.w, i/4/spec.w
				v := uint32(0xeef1fa)
				if x < spec.w/5 || y < 64 {
					v = 0x282b39
				} else if y%32 < 3 && x%340 < 250 {
					v = 0x626278
				}
				img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(v), byte(v>>8), byte(v>>16), 255
				if spec.name == "alpha" {
					img.Pix[i+3] = uint8(rng.Uint32())
				}
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				b.Fatal(err)
			}
			data := buf.Bytes()
			for _, mode := range []string{"convert", "reuse"} {
				b.Run(mode, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						var out []byte
						var err error
						if mode == "convert" {
							out, err = files.ClipboardPNG(data, nil)
						} else {
							out, err = normalizeClipboardPNG(data, false)
						}
						if err != nil || len(out) == 0 {
							b.Fatal(err)
						}
						if withDIB {
							if mode == "convert" {
								out, err = baselineClipboardDIB(out)
							} else {
								out, err = clipboardDIB(out)
							}
							if err != nil {
								b.Fatal(err)
							}
							b.ReportMetric(float64(len(out)), "DIB-B/op")
						} else {
							b.ReportMetric(float64(len(out)), "PNG-B/op")
						}
					}
				})
			}
		})
	}
}
