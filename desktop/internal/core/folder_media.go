package core

import (
	"encoding/binary"
	"io"
)

const mediaBatch byte = 12

type mediaVariant byte

const (
	mediaThumb mediaVariant = iota
	mediaPreview
	mediaDetail
)

type mediaLimit struct{ edge, bytes, count int }

func (v mediaVariant) limit() mediaLimit {
	return [...]mediaLimit{
		{thumbnailEdge, thumbnailBytes, thumbnailCount},
		{1280, 512 << 10, 3},
		{2048, 1536 << 10, 1},
	}[v]
}

const (
	mediaOK byte = iota
	mediaBusy
	mediaUnsupported
	mediaNotLocal
	mediaDecodeFailed
	mediaStale
	mediaTooLarge
)

const (
	mediaJPEG  byte = 1 // 2 and 3 are reserved for WebP and AVIF.
	mediaImage byte = 1
	mediaVideo byte = 2
)

type mediaInfo struct {
	width, height uint16
	duration      uint64
}

type mediaResult struct {
	mediaInfo
	status byte
	w, h   uint16
	jpeg   []byte
}

func (r mediaResult) writeTo(w io.Writer, op, kind byte) error {
	var header [23]byte
	if r.status == mediaOK {
		header[18] = mediaJPEG
	}
	header[0], header[1] = r.status, kind
	binary.BigEndian.PutUint16(header[2:], r.width)
	binary.BigEndian.PutUint16(header[4:], r.height)
	binary.BigEndian.PutUint16(header[6:], r.w)
	binary.BigEndian.PutUint16(header[8:], r.h)
	binary.BigEndian.PutUint64(header[10:], r.duration)
	binary.BigEndian.PutUint32(header[19:], uint32(len(r.jpeg)))
	frame := header[:]
	if op == thumbnailBatch {
		frame = frame[19:]
	}
	if _, err := w.Write(frame); err != nil || len(r.jpeg) == 0 {
		return err
	}
	_, err := w.Write(r.jpeg)
	return err
}
