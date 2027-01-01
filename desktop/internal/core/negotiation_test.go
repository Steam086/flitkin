package core

import (
	"bytes"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestNegotiationVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/negotiation.txt")
	must(t, err)
	for line := range strings.Lines(string(data)) {
		kind, raw, _ := strings.Cut(strings.TrimSpace(line), " ")
		b, err := hex.DecodeString(raw)
		must(t, err)
		f, err := readFrame(bytes.NewReader(b))
		if kind == "reject" {
			if err == nil {
				t.Error(line)
			}
			continue
		}
		must(t, err)
		if kind == "skip" {
			if f != (controlFrame{typ: frameError, code: 1}) {
				t.Error(line)
			}
			continue
		}
		want := map[string]controlFrame{
			"open":  {typ: frameOpen, code: 2, caps: 31, required: 1, os: 2},
			"wake":  {typ: frameOpen, code: 2, caps: 31, required: 1, wake: true},
			"ready": {typ: frameReady, caps: 7, os: 3},
			"error": {typ: frameError, code: 1},
		}[kind]
		if f != want || !bytes.Equal(want.encode(), b) {
			t.Error(line, f)
		}
	}
	for _, n := range []int{32, 33} {
		b := []byte{3, 0, byte(1 + 4*n), 1}
		for i := range n {
			b = append(b, 0, byte(4+i), 0, 0)
		}
		if _, err := readFrame(bytes.NewReader(b)); (err == nil) != (n == 32) {
			t.Error(n, err)
		}
	}
}

func TestNegotiationIntersection(t *testing.T) {
	f := controlFrame{typ: frameOpen, code: tailProbe, caps: 1<<63 | 31, required: 1}
	if got, ok := f.selectCaps(7); !ok || got != 7 {
		t.Fatal(got, ok)
	}
	for _, r := range []uint64{8, 1 << 63, 32} {
		f.required = r
		if _, ok := f.selectCaps(7); ok {
			t.Error("accepted requirement", r)
		}
	}
	f.required = 1
	for _, selected := range []uint64{0, 5, 17, 33, 1<<63 | 1} {
		if f.validSelection(selected, 31) {
			t.Error(selected)
		}
	}
}

const (
	testTree   = capBatch | capTree
	testMedia  = testTree | capMedia | capMediaCodec
	testScreen = testMedia | capScreen
	testSearch = testMedia | capSearch
)

type negotiatedConn struct {
	net.Conn
	selected uint64
}

func (c negotiatedConn) capabilities() uint64 { return c.selected }

func testReady(r io.Reader) bool { f, err := readFrame(r); return err == nil && f.typ == frameReady }
func testOpen(c net.Conn, op byte, caps uint64) bool {
	f, err := readFrame(c)
	if err != nil || f.typ != frameOpen || f.wake != (op == wakeInbox) {
		return false
	}
	if op == wakeInbox {
		op = tailStandby
	}
	caps |= requiredCaps(op)
	if f.code != op || !f.validSelection(caps, allowedCaps(op, true, false)) {
		return false
	}
	_, err = c.Write(controlFrame{typ: frameReady, caps: caps}.encode())
	return err == nil
}

func TestTailRejectsWrongRoleAndUnsupportedOpen(t *testing.T) {
	e, p, cert := tailFixture(t)
	for _, tc := range []struct {
		proto          string
		op             byte
		caps, required uint64
	}{
		{"", tailProbe, 0, 0}, {computerTailALPN, tailProbe, 0, 0},
		{phoneDataALPN, computerEndpoint, 0, 0}, {phoneDataALPN, phoneControl, 0, 0},
		{phoneDataALPN, tailStandby, 1 << 63, 1 << 63}, {phoneDataALPN, tailStandby, capMedia, 0},
		{phoneDataALPN, 0x43, 0, 0},
	} {
		server, client := net.Pipe()
		go e.serveTail(server)
		must(t, client.SetDeadline(time.Now().Add(2*time.Second)))
		cfg := &tls.Config{Certificates: []tls.Certificate{cert}, InsecureSkipVerify: true}
		if tc.proto != "" {
			cfg.NextProtos = []string{tc.proto}
		}
		c := tls.Client(client, cfg)
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.Write(controlFrame{typ: frameOpen, code: tc.op, caps: tc.caps, required: tc.required}.encode())
		}()
		f, err := readFrame(c)
		client.Close()
		<-done
		if tc.proto == phoneDataALPN {
			if err != nil || f.typ != frameError || f.code != 1 {
				t.Fatal(tc, f, err)
			}
		} else if err == nil {
			t.Fatal("accepted wrong ALPN", tc)
		}
		if e.d.tail(p.Pin).ready.Load() != 0 {
			t.Fatal("published a rejected standby")
		}
	}
}

func TestTierTwoChannels(t *testing.T) {
	for _, op := range []byte{tailUpload, tailStandby, tailBrowse, phoneControl, 0x43} {
		allowed := allowedCaps(op, true, true)
		f := controlFrame{typ: frameOpen, code: op, caps: allowed}
		if _, ok := f.selectCaps(allowed); !ok {
			t.Fatal(op)
		}
		if _, ok := f.selectCaps(allowed & 63); ok {
			t.Fatal("accepted unframed payload", op)
		}
	}
}

func TestStandbyFrames(t *testing.T) {
	status := []byte{0x12, 0, 17, 0x80, 0, 0, 16, 0, 1, 0, 1, 99, 0, 3, 0, 4, 192, 168, 1, 2}
	f, err := readStandby(bytes.NewReader(status))
	must(t, err)
	if f.state != 1<<31|statePassive || f.ipv4 != [4]byte{192, 168, 1, 2} || computerOS(f.os) != "" || !bytes.Equal(f.encode(), status) {
		t.Fatal("invalid status", f)
	}
	for _, raw := range [][]byte{{16, 0, 1, 0}, {18, 0, 3, 0, 0, 0}, {19, 0, 1, 9}, {20, 0, 5, 1, 128, 4, 0, 0}, {21, 0, 1, 9}, {22, 4, 1}} {
		if _, err := readStandby(bytes.NewReader(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	for _, raw := range [][]byte{{16, 0, 0}, {17, 0, 0}, {19, 0, 1, 3}, {20, 0, 1, 1}, {21, 0, 1, 1}, {22, 0, 1, 0}} {
		f, err := readStandby(bytes.NewReader(raw))
		must(t, err)
		if !bytes.Equal(raw, f.encode()) {
			t.Fatal(raw)
		}
	}
}

func TestTypedOfferBounds(t *testing.T) {
	for _, raw := range [][]byte{{0, 0, 0}, {6, 0, 0}, {1, 4, 1}, {2, 0, 4, 128, 1, 0, 0}, {1, 0, 5, 0, 1, 0, 2, 0}} {
		if _, err := readOfferKind(bytes.NewReader(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	if kind, err := readOfferKind(bytes.NewReader([]byte{1, 0, 4, 0, 9, 0, 0})); err != nil || kind != 1 {
		t.Fatal(kind, err)
	}
}

func TestReceiptNameLimit(t *testing.T) {
	for _, n := range []int{255, 256} {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			b.Write(append(append(append([]byte{1}, make([]byte, 32)...), byte(n>>8), byte(n)), bytes.Repeat([]byte("a"), n)...))
		}()
		_, err := readReceipt(a, make([]byte, 32), receipt{}, time.Now())
		a.Close()
		if (err == nil) != (n == 255) {
			t.Error(n, err)
		}
	}
}

func expectStandby(c net.Conn, typ, code byte) bool {
	f, err := readStandby(c)
	return err == nil && f.typ == typ && f.code == code
}
func standbyBytes(typ, code byte) []byte { return standbyFrame{typ: typ, code: code}.encode() }
func pollResponse(asleep bool) []byte {
	var state uint32
	if asleep {
		state = stateAsleep
	}
	return append(standbyFrame{typ: frameStatus, state: state}.encode(), standbyBytes(framePong, 0)...)
}
func statusBytes(ip net.IP, state uint32) []byte {
	return standbyFrame{typ: frameStatus, state: state, ipv4: [4]byte(ip.To4())}.encode()
}
