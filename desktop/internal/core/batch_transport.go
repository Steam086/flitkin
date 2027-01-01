package core

import (
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"

	cs "flitkin/internal/clipsync"
)

const (
	phoneDataALPN    = "flitkin-phone/2"
	linkALPN         = "flitkin-data/2"
	computerTailALPN = "flitkin-tail/2"
)

const (
	tailProbe byte = iota
	tailUpload
	tailStandby
	tailBrowse
	linkAddress
	phoneControl
	computerEnroll
	computerEndpoint
	phoneCallback
	phoneTailHint
)

const (
	capBatch uint64 = 1 << iota
	capTree
	capMedia
	capScreen
	capSearch
	capClip
	capFramedStandby
	capRootAccess
	capTypedOffer
	capMediaCodec
	capClipCodec
)

const (
	frameOpen  byte = 1
	frameReady byte = 2
	frameError byte = 3
)

type controlFrame struct {
	typ, code      byte
	caps, required uint64
	os             byte
	wake           bool
	ipv4           [4]byte
}

func (f controlFrame) encode() []byte {
	b := []byte{f.typ, 0, 0}
	if f.typ != frameReady {
		b = append(b, f.code)
	}
	if f.typ != frameError {
		b = binary.BigEndian.AppendUint64(b, f.caps)
	}
	if f.typ == frameOpen {
		b = binary.BigEndian.AppendUint64(b, f.required)
	}
	if f.os != 0 {
		b = append(b, 0, 1, 0, 1, f.os)
	}
	if f.wake {
		b = append(b, 0x80, 2, 0, 1, 1)
	}
	binary.BigEndian.PutUint16(b[1:], uint16(len(b)-3))
	return b
}

func readFrame(r io.Reader) (controlFrame, error) {
	var h [3]byte
	var f controlFrame
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return f, err
	}
	n := int(binary.BigEndian.Uint16(h[1:]))
	if n > 1024 || h[0] < frameOpen || h[0] > frameError || n < [...]int{0, 17, 8, 1}[h[0]] {
		return f, errUnknown
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return f, err
	}
	f.typ = h[0]
	if f.typ != frameReady {
		f.code, b = b[0], b[1:]
	}
	if f.typ != frameError {
		f.caps, b = binary.BigEndian.Uint64(b), b[8:]
	}
	if f.typ == frameOpen {
		f.required, b = binary.BigEndian.Uint64(b), b[8:]
	}
	return f, f.readTLVs(b)
}

func (f *controlFrame) readTLVs(b []byte) error {
	var last uint16
	for i := 0; len(b) > 0; i++ {
		if i >= 32 || len(b) < 4 {
			return errUnknown
		}
		tag, size := binary.BigEndian.Uint16(b), int(binary.BigEndian.Uint16(b[2:]))
		id := tag & 0x7fff
		b = b[4:]
		if id <= last || size > len(b) {
			return errUnknown
		}
		last = id
		switch id {
		case 1:
			if (f.typ != frameOpen && f.typ != frameReady && f.typ != frameStatus) || size != 1 {
				return errUnknown
			}
			f.os = b[0]
		case 2:
			if tag != 0x8002 || f.typ != frameOpen || f.code != tailStandby || size != 1 || b[0] != 1 {
				return errUnknown
			}
			f.wake = true
		case 3:
			if f.typ != frameStatus || size != 4 {
				return errUnknown
			}
			f.ipv4 = [4]byte(b[:4])
		default:
			if tag&0x8000 != 0 {
				return errUnknown
			}
		}
		b = b[size:]
	}
	return nil
}

func allowedCaps(op byte, phone bool, inbound bool) uint64 {
	switch op {
	case tailUpload:
		return capBatch | capTypedOffer
	case tailStandby, tailBrowse:
		caps := capBatch | capTree | capMedia | capMediaCodec | capRootAccess | capTypedOffer
		if op == tailStandby {
			caps |= capFramedStandby
		}
		if phone {
			// Only the desktop serves ranked searches for Android.
			if op == tailBrowse && inbound || op == tailStandby && !inbound {
				caps |= capSearch
			}
			if op == tailStandby {
				caps |= capScreen
			}
		}
		return caps
	case phoneControl:
		if phone {
			return capScreen | capFramedStandby
		}
	case cs.Channel:
		return capClip | capClipCodec
	}
	return 0
}

func requiredCaps(op byte) uint64 {
	switch op {
	case tailUpload:
		return capTypedOffer
	case tailBrowse:
		return capRootAccess | capTypedOffer
	case tailStandby:
		return capFramedStandby | capRootAccess | capTypedOffer
	case phoneControl:
		return capFramedStandby
	case cs.Channel:
		return capClip | capClipCodec
	}
	return 0
}

func validCaps(c uint64) bool {
	return (c&capTree == 0 || c&capBatch != 0) &&
		(c&capMedia == 0 || c&capTree != 0) &&
		(c&capSearch == 0 || c&capMedia != 0) &&
		(c&capMediaCodec == 0 || c&capMedia != 0)
}

func (f controlFrame) validSelection(selected, allowed uint64) bool {
	return (f.required|requiredCaps(f.code))&^selected == 0 && selected&^(f.caps&allowed) == 0 && validCaps(selected)
}

func (f controlFrame) selectCaps(allowed uint64) (uint64, bool) {
	selected := f.caps & allowed
	return selected, f.validSelection(selected, allowed)
}

func (c *channel) negotiate(op byte, proto string, wake bool, body []byte) error {
	if c.ConnectionState().NegotiatedProtocol != proto {
		return errUnknown
	}
	offer := controlFrame{typ: frameOpen, code: op, caps: allowedCaps(op, proto == phoneDataALPN, false), wake: wake}
	offer.required = requiredCaps(op)
	if op == tailStandby && proto != phoneDataALPN {
		offer.os = localOSCode()
	}
	if _, err := c.Write(append(offer.encode(), body...)); err != nil {
		return err
	}
	return c.readReady(c, offer, proto)
}

func (c *channel) readReady(r io.Reader, offer controlFrame, proto string) error {
	reply, err := readFrame(r)
	if err != nil {
		return err
	}
	if reply.typ != frameReady || !offer.validSelection(reply.caps, offer.caps) {
		return errUnknown
	}
	c.op, c.selected = offer.code, reply.caps
	if proto != phoneDataALPN {
		c.peerOS = computerOS(reply.os)
	}
	return nil
}

func acceptOpen(conn *tls.Conn, ops ...byte) *channel {
	f, err := readFrame(conn)
	phone := conn.ConnectionState().NegotiatedProtocol == phoneDataALPN
	caps, ok := f.selectCaps(allowedCaps(f.code, phone, true))
	if err == nil && f.typ == frameOpen && ok && !f.wake {
		for _, op := range ops {
			if op == f.code {
				c := &channel{Conn: conn, op: op, selected: caps}
				if !phone {
					c.peerOS = computerOS(f.os)
				}
				return c
			}
		}
	}
	conn.Write(controlFrame{typ: frameError, code: 1}.encode())
	return nil
}

func (c *channel) ready(body ...byte) error {
	f := controlFrame{typ: frameReady, caps: c.selected}
	if c.op == tailStandby && c.ConnectionState().NegotiatedProtocol != phoneDataALPN {
		f.os = localOSCode()
	}
	_, err := c.Write(append(f.encode(), body...))
	return err
}

// Only direct requests replace the first offer acknowledgement with READY.
func offerReply(c net.Conn, op byte) error {
	if ch, ok := c.(*channel); ok && ch.op == op {
		return ch.ready()
	}
	return writeStandby(c, frameAccept, op)
}

func (c *channel) capabilities() uint64 { return c.selected }
func hasCap(c net.Conn, bit uint64) bool {
	v, ok := c.(interface{ capabilities() uint64 })
	return ok && v.capabilities()&bit == bit
}
func batchWire(c net.Conn) bool      { return hasCap(c, capBatch) }
func streamTreeWire(c net.Conn) bool { return hasCap(c, capTree) }
func treeWire(c net.Conn) bool       { return streamTreeWire(c) }
func mediaWire(c net.Conn) bool      { return hasCap(c, capMedia|capMediaCodec) }
func screenWire(c net.Conn) bool     { return hasCap(c, capScreen) }
func searchWire(c net.Conn) bool     { return hasCap(c, capSearch) }
