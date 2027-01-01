package core

import (
	"encoding/binary"
	"io"
)

const (
	framePing byte = 0x10 + iota
	framePong
	frameStatus
	frameOffer
	frameAccept
	frameScreen
	frameScreenAck
)

const (
	stateAsleep    = 1 << 2
	statePassive   = 1 << 4
	stateTailHints = 1 << 5
)

type standbyFrame struct {
	typ, code byte
	state     uint32
	os        byte
	ipv4      [4]byte
}

func (f standbyFrame) encode() []byte {
	b := []byte{f.typ, 0, 0}
	switch f.typ {
	case frameStatus:
		b = binary.BigEndian.AppendUint32(b, f.state)
		if f.os != 0 {
			b = append(b, 0, 1, 0, 1, f.os)
		}
		if f.ipv4 != [4]byte{} {
			b = append(b, 0, 3, 0, 4)
			b = append(b, f.ipv4[:]...)
		}
	case frameOffer, frameAccept, frameScreen, frameScreenAck:
		b = append(b, f.code)
	}
	binary.BigEndian.PutUint16(b[1:], uint16(len(b)-3))
	return b
}

func writeStandby(w io.Writer, typ, code byte) error {
	_, err := w.Write(standbyFrame{typ: typ, code: code}.encode())
	return err
}

func readStandby(r io.Reader) (standbyFrame, error) {
	var f standbyFrame
	var header [3]byte
	if n, err := io.ReadFull(r, header[:]); err != nil {
		// Only a timeout before the first byte can restart a frame.
		if n > 0 {
			return f, errUnknown
		}
		return f, err
	}
	n := int(binary.BigEndian.Uint16(header[1:]))
	if n > 1024 {
		return f, errUnknown
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return f, errUnknown
	}
	f.typ = header[0]
	switch f.typ {
	case framePing, framePong:
		if n != 0 {
			return f, errUnknown
		}
	case frameScreen, frameScreenAck:
		if n != 1 || b[0] > 1 {
			return f, errUnknown
		}
		f.code = b[0]
	case frameOffer, frameAccept, frameStatus:
		if f.typ == frameStatus {
			if n < 4 {
				return f, errUnknown
			}
			f.state, b = binary.BigEndian.Uint32(b), b[4:]
		} else {
			if n < 1 || b[0] != tailUpload && b[0] != tailBrowse {
				return f, errUnknown
			}
			f.code, b = b[0], b[1:]
		}
		ext := controlFrame{typ: f.typ}
		if err := ext.readTLVs(b); err != nil {
			return f, err
		}
		f.os, f.ipv4 = ext.os, ext.ipv4
	default:
		return f, errUnknown
	}
	return f, nil
}
