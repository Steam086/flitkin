package core

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

type sampleConn struct{ net.Conn }

func (sampleConn) LocalAddr() net.Addr  { return &net.TCPAddr{IP: net.ParseIP("100.64.0.9")} }
func (sampleConn) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.ParseIP("100.64.0.17")} }

const fakeNodes = `{"Self":{"DNSName":"workstation.example.ts.net.","TailscaleIPs":["100.64.0.9"]},
"Peer":{"a":{"DNSName":"phone-native.example.ts.net.","TailscaleIPs":["100.64.0.12"],"Active":true,"CurAddr":"elsewhere"},
"b":{"DNSName":"phone-proxy.example.ts.net.","TailscaleIPs":["100.64.0.17"],"Active":true,"CurAddr":"endpoint","Relay":"hkg"}}}`

func fixtureLookup(_ context.Context, s *api.Diagnostic) { matchStatus([]byte(fakeNodes), s) }

func TestDiagnosticNodeMatching(t *testing.T) {
	for _, tc := range []struct{ name, fields, path string }{
		{"direct", `"Active":true,"CurAddr":"endpoint","Relay":"hkg"`, "direct"},
		{"idle", `"Active":false,"Relay":"hkg"`, ""},
		{"peer", `"Active":true,"PeerRelay":"some-peer","Relay":"hkg"`, "peer"},
		{"derp", `"Active":true,"Relay":"hkg"`, "derp"},
		{"unknown", `"Active":true`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := api.Diagnostic{PhoneIP: "100.64.0.17", DesktopIP: "100.64.0.9", Micros: 123}
			data := strings.Replace(fakeNodes, `"Active":true,"CurAddr":"endpoint","Relay":"hkg"`, tc.fields, 1)
			matchStatus([]byte(data), &s)
			if s.Path != tc.path || s.PhoneNode != "phone-proxy" || s.DesktopNode != "workstation" {
				t.Fatal(s)
			}
			wire := string(encodeSample(s))
			for _, private := range []string{"phone-native", "ts.net", "endpoint", "hkg", "some-peer"} {
				if strings.Contains(wire, private) {
					t.Fatal("unrelated metadata returned")
				}
			}
		})
	}
	s := api.Diagnostic{PhoneIP: "100.64.0.17", DesktopIP: "100.64.0.8"}
	fixtureLookup(t.Context(), &s)
	if s.PhoneNode != "" || s.DesktopNode != "" || s.Path != "" {
		t.Fatal("different local node", s)
	}
	s.DesktopIP = "192.168.1.1"
	if encodeSample(s) != nil {
		t.Fatal("non-tailnet endpoint exposed")
	}
	if (statusNode{DNSName: "bad\nlabel.invalid"}).label() != "" {
		t.Fatal("control character accepted")
	}
}

func TestDiagnosticsUnavailable(t *testing.T) {
	e, p, _ := tailFixture(t)
	for _, tail := range []bool{true, false} {
		if _, err := e.Diagnose(t.Context(), p.Pin, tail); err == nil {
			t.Fatal("no live socket")
		}
	}
	if _, err := e.Diagnose(t.Context(), "unknown", true); err != errUnknown {
		t.Fatal("unknown peer")
	}
}

func TestDiagnosticEndpointDirection(t *testing.T) {
	s := endpoints(sampleConn{}, time.Now())
	if s.DesktopIP != "100.64.0.9" || s.PhoneIP != "100.64.0.17" {
		t.Fatal("diagnosis reversed local and remote addresses", s)
	}
}

func TestPhoneLANDiagnosticEndpoints(t *testing.T) {
	ip := net.ParseIP(manualTestIP(t)).To4()
	if !ip.IsPrivate() {
		t.Skip("requires a private IPv4 address")
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
	if err != nil {
		t.Skip("phone port occupied")
	}
	defer l.Close()
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	cert, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(cert.Certificate[0])}
	e, ctrl := nearbyFixture(t.Context(), d, p)
	defer e.Close()
	// Windows cannot reliably dial a LAN address from a loopback source.
	ctrl.lan = route{local: ip, remote: ip}
	ctrl.lease.report(true, true)
	ctrl.state.Offline, ctrl.state.Parked = true, true
	done := make(chan error, 1)
	go func() {
		raw, err := l.AcceptTCP()
		if err != nil {
			done <- err
			return
		}
		defer raw.Close()
		raw.SetDeadline(time.Now().Add(3 * time.Second))
		c := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
		if !testOpen(c, tailProbe, 0) || fingerprint(c.ConnectionState().PeerCertificates[0].Raw) != fingerprint(d.cert.Certificate[0]) {
			done <- errors.New("unexpected diagnostic request or desktop identity")
			return
		}
		_, err = c.Write(ip)
		done <- err
	}()
	s, err := e.Diagnose(t.Context(), p.Pin, false)
	must(t, err)
	must(t, <-done)
	if s.PhoneIP != ip.String() || s.DesktopIP != ip.String() {
		t.Fatal("unexpected LAN endpoints", s)
	}
	if ctrl.lease.paused() || len(ctrl.refreshLAN) != 1 {
		t.Fatal("successful LAN diagnosis did not wake parked monitor")
	}
}

func TestLocalTailscaleStatus(t *testing.T) {
	if os.Getenv("FLITKIN_LOCAL_STATUS") != "1" {
		t.Skip("requires local Tailscale CLI")
	}
	address := advertisedAddress(localTails())
	if address == "" {
		t.Fatal("missing Tailscale interface")
	}
	s := api.Diagnostic{DesktopIP: address}
	enrich(t.Context(), &s)
	if s.DesktopNode == "" || s.PhoneNode != "" || s.Path != "" {
		t.Fatal("local identity lookup failed")
	}
}
