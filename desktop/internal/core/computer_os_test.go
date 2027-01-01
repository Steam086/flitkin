package core

import (
	"context"
	"crypto/tls"
	"net"
	"runtime"
	"testing"
	"time"
)

func testDesktopOS() string {
	return map[string]string{"darwin": "macos", "windows": "windows", "linux": "linux"}[runtime.GOOS]
}

func TestComputerOSWire(t *testing.T) {
	for code, want := range map[byte]string{0: "", 1: "macos", 2: "windows", 3: "linux", 255: ""} {
		if got := computerOS(code); got != want {
			t.Fatal(code, got)
		}
	}
}

func TestComputerOSStandbyTLV(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	e := startTestTailEngine(t, ctx)
	cert, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(cert.Certificate[0]), Computer: true, Inviter: true, Policy: "tail", Name: "Work"}
	must(t, e.d.save(p))
	e.mu.Lock()
	e.monitor(p)
	e.mu.Unlock()
	for _, tc := range []struct {
		code byte
		want string
	}{{0, ""}, {2, "windows"}, {255, "windows"}, {0, "windows"}, {1, "macos"}} {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() { defer close(done); e.serveTail(server) }()
		must(t, client.SetDeadline(time.Now().Add(2*time.Second)))
		c := tls.Client(client, &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{computerTailALPN}, InsecureSkipVerify: true})
		_, err := c.Write(controlFrame{typ: frameOpen, code: tailStandby, caps: requiredCaps(tailStandby), os: tc.code}.encode())
		must(t, err)
		reply, err := readFrame(c)
		if err != nil || reply.typ != frameReady || reply.os != localOSCode() {
			t.Fatal(reply, err)
		}
		go func() {
			if expectStandby(c, frameOffer, tailBrowse) {
				c.Write(standbyBytes(frameAccept, tailBrowse))
			}
			client.Close()
		}()
		conn, err := e.d.tail(p.Pin).claim(ctx, browseOffer)
		must(t, err)
		conn.Close()
		<-done
		stored, err := e.d.readPair(p.Pin)
		must(t, err)
		s, err := e.Snapshot()
		must(t, err)
		if stored.OS != tc.want || s.Devices[0].OS != tc.want || stored.Name != p.Name {
			t.Fatal(tc, stored.OS, s.Devices[0].OS)
		}
	}
}

func TestComputerOSCacheLifetime(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	p := device{Pin: fingerprint([]byte("guest")), Computer: true, Name: "Guest"}
	p.setTrust(false)
	must(t, d.save(p))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctrl := &controller{ctx: ctx, phone: p}
	e := &Engine{d: d, phones: map[string]*controller{p.Pin: ctrl}}
	d.receipts.rows = map[string][]savedReceipt{p.Pin: {{until: time.Now().Add(time.Minute)}}}
	e.rememberComputerOS(ctx, p.Pin, "linux")
	if len(d.receipts.rows[p.Pin]) != 1 || d.latest(p).OS != "linux" || ctrl.phone.OS != "linux" {
		t.Fatal("metadata update lost receipt or OS")
	}
	cancel()
	e.rememberComputerOS(ctx, p.Pin, "macos")
	if d.latest(p).OS != "linux" {
		t.Fatal("stale session replaced cached OS")
	}
	must(t, d.forget(p.Pin))
	ctrl.ctx = t.Context()
	e.rememberComputerOS(ctrl.ctx, p.Pin, "windows")
	if d.paired(p.Pin) {
		t.Fatal("OS update restored a removed pairing")
	}
}

func TestComputerOSLegacyServer(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	cert, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(cert.Certificate[0]), Computer: true, Policy: "tail", TailIP: "100.64.0.3"}
	must(t, d.save(p))
	server, client := net.Pipe()
	defer client.Close()
	deadline := time.Now().Add(3 * time.Second)
	must(t, client.SetDeadline(deadline))
	must(t, server.SetDeadline(deadline))
	d.dialTail = func(ctx context.Context, _ device) (*channel, error) {
		c := tls.Client(client, &tls.Config{Certificates: []tls.Certificate{d.cert}, NextProtos: []string{computerTailALPN}, InsecureSkipVerify: true})
		return &channel{Conn: c}, c.HandshakeContext(ctx)
	}
	done := make(chan bool, 1)
	go func() {
		defer server.Close()
		c := tls.Server(server, &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{"flitkin-tail/1+batch+tree2+media1"}})
		done <- c.Handshake() != nil
	}()
	if c, err := d.openLink(t.Context(), p, tailStandby, true); err == nil || !<-done {
		t.Fatal("accepted old data ALPN", c)
	}
}
