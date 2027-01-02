package core

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image/png"
	"io"

	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func normalizeClipboardPNG(data []byte, padded bool) ([]byte, error) {
	out, err := reusableClipboardPNG(data, padded)
	if err != nil || out != nil {
		return out, err
	}
	return files.ClipboardPNG(data, nil)
}

// Only direct-color images without ancillary chunks can bypass normalization.
func reusableClipboardPNG(data []byte, padded bool) ([]byte, error) {
	if len(data) < 33 || len(data) > files.MaxClipboardImageSize || string(data[:8]) != "\x89PNG\r\n\x1a\n" ||
		data[28] != 0 || data[25] == 3 || data[24] < 8 {
		return nil, nil
	}
	be := binary.BigEndian
	invalid := i18n.Error("image.read")
	if be.Uint32(data[8:]) != 13 || string(data[12:16]) != "IHDR" {
		return nil, invalid
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, invalid
	}
	w, h := cfg.Width, cfg.Height
	if w > 16384 || h > 16384 || w*h > 40_000_000 {
		return nil, i18n.Error("image.dimensions")
	}
	pos := 33
	for pos+12 <= len(data) && string(data[pos+4:pos+8]) == "IDAT" {
		n := be.Uint32(data[pos:])
		if n > uint32(len(data)-pos-12) {
			return nil, invalid
		}
		end := pos + 8 + int(n)
		if crc32.ChecksumIEEE(data[pos+4:end]) != be.Uint32(data[end:]) {
			return nil, invalid
		}
		pos = end + 4
	}
	if pos+12 > len(data) {
		return nil, invalid
	}
	if string(data[pos+4:pos+8]) != "IEND" || (!padded && pos+12 != len(data)) {
		return nil, nil
	}
	if be.Uint32(data[pos:]) != 0 || crc32.ChecksumIEEE(data[pos+4:pos+8]) != be.Uint32(data[pos+8:]) {
		return nil, invalid
	}
	// GlobalSize can include allocation slack. Never publish it, even via append.
	data = data[: pos+12 : pos+12]
	// DecodeConfig validated the color type and bit depth in IHDR.
	channels := [...]int{1, 0, 3, 0, 2, 0, 4}
	stride := 1 + w*channels[data[25]]*(int(data[24])/8)
	src := &pngDataReader{chunks: data[33:pos]}
	r, err := zlib.NewReader(src)
	if err != nil {
		return nil, invalid
	}
	defer r.Close()
	buf := make([]byte, min(64<<10, stride*h))
	for offset := 0; offset < stride*h; {
		block := buf[:min(len(buf), stride*h-offset)]
		if _, err := io.ReadFull(r, block); err != nil {
			return nil, invalid
		}
		for i := (stride - offset%stride) % stride; i < len(block); i += stride {
			if block[i] > 4 {
				return nil, invalid
			}
		}
		offset += len(block)
	}
	if n, err := r.Read(buf[:1]); n != 0 || err != io.EOF || src.more() {
		return nil, invalid
	}
	return data, nil
}

// Implement io.ByteReader so zlib cannot read past its checksum into trailing data.
type pngDataReader struct{ chunks, part []byte }

func (r *pngDataReader) more() bool {
	for len(r.part) == 0 && len(r.chunks) > 0 {
		n := int(binary.BigEndian.Uint32(r.chunks))
		r.part, r.chunks = r.chunks[8:8+n], r.chunks[12+n:]
	}
	return len(r.part) > 0
}

func (r *pngDataReader) Read(p []byte) (int, error) {
	if !r.more() {
		return 0, io.EOF
	}
	n := copy(p, r.part)
	r.part = r.part[n:]
	return n, nil
}

func (r *pngDataReader) ReadByte() (byte, error) {
	if !r.more() {
		return 0, io.EOF
	}
	b := r.part[0]
	r.part = r.part[1:]
	return b, nil
}
