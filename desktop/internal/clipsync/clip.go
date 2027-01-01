package clipsync

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"unicode/utf8"
)

const (
	Channel         = 0x43
	Inline          = 64 << 10
	Limit           = 5 << 20
	Automatic       = 120_000
	Retention       = 600_000
	DirectRetention = 300_000
	Lease           = 75_000
)
const (
	State byte = iota + 1
	Probe
	Manual
	Notify
	Reply
	Selected
	Direct
	Fetch
	Data
	Ack
	Miss
)
const (
	Text    byte = 1
	Image   byte = 2
	Private byte = 4
	Active  byte = 32
)

const (
	encodingUTF8 byte = 1
	encodingPNG  byte = 2 // 3 and 4 are reserved for WebP and AVIF.
)

func encoding(format byte) byte {
	switch format &^ Private {
	case Text:
		return encodingUTF8
	case Image:
		return encodingPNG
	}
	return 0
}

type Grant uint8

const (
	ShareText Grant = 1 << iota
	ShareImage
	ReadText
	ReadImage
	Auto
	DirectSend
)

func (g Grant) Shares(format byte) bool { return byte(g)&format&3 != 0 }
func (g Grant) Reads(format byte) bool  { return byte(g>>2)&format&3 != 0 }
func (g Grant) Enabled() bool           { return g&(15|DirectSend) != 0 }
func (g Grant) Advertised() byte        { return byte(g) & 31 }
func (g Grant) Capture() bool           { return g&3 != 0 }

type Key struct {
	Epoch, Seq uint64
}
type Meta struct {
	Key
	Format, Encoding byte
	Size             uint32
	Hash             [32]byte
}
type Frame struct {
	Meta
	Op   byte
	ID   uint64
	Age  int64
	Body []byte
}

func (m Meta) Lifetime() int64 {
	if m.Format&Private != 0 {
		return DirectRetention
	}
	return Retention
}
func Content(format byte, body []byte) bool {
	if len(body) == 0 || len(body) > Limit {
		return false
	}
	switch format &^ Private {
	case Text:
		return utf8.Valid(body) && !bytes.Contains(body, []byte{0}) && len(bytes.TrimSpace(body)) != 0
	case Image:
		return bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n"))
	}
	return false
}

var ErrFrame = errors.New("invalid clipboard frame")

func (f Frame) valid(n uint32) bool {
	if f.Op < State || f.Op > Miss {
		return false
	}
	if f.Op <= Manual || f.Op >= Ack {
		return n == 0 && f.Encoding == 0
	}
	if f.Epoch == 0 || f.Seq == 0 || f.Size == 0 || f.Size > Limit || f.Age < 0 || f.Age >= f.Lifetime() {
		return false
	}
	if f.Encoding == 0 || f.Encoding != encoding(f.Format) {
		return false
	}
	if f.Op <= Direct && (f.Op == Direct) != (f.Format&Private != 0) {
		return false
	}
	if f.Op == Data {
		return n == f.Size
	}
	return n == 0 || (f.Op == Notify || f.Op == Reply) && f.Format == Text && n == f.Size && n < Inline
}
func (f Frame) Write(w io.Writer) error {
	if !f.valid(uint32(len(f.Body))) {
		return ErrFrame
	}
	b := make([]byte, 0, 75)
	b = append(b, f.Op, f.Format, f.Encoding)
	for _, v := range []uint64{f.ID, f.Epoch, f.Seq, uint64(f.Age)} {
		b = binary.BigEndian.AppendUint64(b, v)
	}
	b = binary.BigEndian.AppendUint32(b, f.Size)
	b = append(b, f.Hash[:]...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(f.Body)))
	if _, err := w.Write(b); err != nil {
		return err
	}
	if len(f.Body) > 0 {
		_, err := w.Write(f.Body)
		return err
	}
	return nil
}
func Read(r io.Reader) (f Frame, err error) {
	var b [75]byte
	if _, err = io.ReadFull(r, b[:]); err != nil {
		return
	}
	u := binary.BigEndian
	f.Op, f.Format, f.Encoding = b[0], b[1], b[2]
	f.ID = u.Uint64(b[3:])
	f.Key = Key{u.Uint64(b[11:]), u.Uint64(b[19:])}
	f.Age = int64(u.Uint64(b[27:]))
	f.Size = u.Uint32(b[35:])
	copy(f.Hash[:], b[39:71])
	n := u.Uint32(b[71:])
	if !f.valid(n) {
		return f, ErrFrame
	}
	if n != 0 {
		f.Body = make([]byte, n)
		if _, err = io.ReadFull(r, f.Body); err == nil && (!Content(f.Format, f.Body) || sha256.Sum256(f.Body) != f.Hash) {
			err = ErrFrame
		}
	}
	return
}

type Slot struct {
	Meta
	Born int64
	Body []byte
}

func NewSlot(key Key, kind byte, now int64, body []byte) Slot {
	return Slot{Meta{key, kind, encoding(kind), uint32(len(body)), sha256.Sum256(body)}, now, body}
}
func (s Slot) Alive(now int64) bool { return s.Seq != 0 && now >= s.Born && now-s.Born < s.Lifetime() }
func (s Slot) Offer(op byte, id uint64, now int64, inline bool) Frame {
	f := Frame{Meta: s.Meta, Op: op, ID: id, Age: now - s.Born}
	if op == Data || inline && s.Format == Text && s.Size < Inline {
		f.Body = s.Body
	}
	return f
}

type Candidate struct {
	Pin string
	Frame
	Born int64
}
type Ledger struct {
	Seen      map[string]Key
	Latest    int64
	HasLatest bool
}

func (l *Ledger) Choose(items []Candidate, now int64, manual bool) (Candidate, bool) {
	if l.Seen == nil {
		l.Seen = make(map[string]Key)
	}
	valid := make([]Candidate, 0, len(items))
	var newest int64
	for _, c := range items {
		k := l.Seen[c.Pin]
		age := now - c.Born
		if c.Seq == 0 || age < 0 || age >= c.Lifetime() || !manual && (age >= Automatic || k.Epoch == c.Epoch && k.Seq >= c.Seq) {
			continue
		}
		if len(valid) == 0 || c.Born > newest {
			newest = c.Born
		}
		valid = append(valid, c)
	}
	var best Candidate
	for _, c := range valid {
		k := l.Seen[c.Pin]
		if k.Epoch != c.Epoch || k.Seq < c.Seq {
			l.Seen[c.Pin] = c.Key
		}
		if !manual && l.HasLatest && c.Born <= l.Latest {
			continue
		}
		if newest-c.Born < 100 && (best.Pin == "" || c.Pin < best.Pin || c.Pin == best.Pin && c.Seq > best.Seq) {
			best = c
		}
	}
	if best.Pin == "" {
		return Candidate{}, false
	}
	l.Observe(newest)
	return best, true
}
func (l *Ledger) Observe(at int64) {
	if !l.HasLatest || at > l.Latest {
		l.Latest = at
		l.HasLatest = true
	}
}
