package core

import (
	"context"
	"crypto/tls"
	"net"
	"strings"
	"testing"
	"time"
)

func TestPinnedControl(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	phone, _, err := generate()
	must(t, err)
	for _, scenario := range []string{"pin", "address", "heartbeat", "standby", "future", "asleep", "boost", "changed", "cancel", "disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			listener, e := net.Listen("tcp4", "127.0.0.1:0")
			must(t, e)
			defer listener.Close()
			raw, e := net.Dial("tcp4", listener.Addr().String())
			must(t, e)
			defer raw.Close()
			peer, e := listener.Accept()
			must(t, e)
			done := make(chan struct{})
			flags := map[string]uint32{"standby": statePassive, "future": 1<<31 | statePassive, "asleep": statePassive | stateAsleep, "boost": 5}[scenario]
			go func() {
				defer close(done)
				defer peer.Close()
				server := tls.Server(peer, &tls.Config{Certificates: []tls.Certificate{phone}, ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true, NextProtos: []string{phoneDataALPN}})
				ok := testOpen(server, phoneControl, 0)
				if scenario == "pin" {
					if ok {
						t.Error("sent OPEN to the wrong phone")
					}
					return
				}
				if !ok || fingerprint(server.ConnectionState().PeerCertificates[0].Raw) != fingerprint(d.cert.Certificate[0]) {
					t.Error("missing desktop authentication")
					return
				}
				response := statusBytes(net.IPv4(192, 168, 1, 8), flags)
				if _, err := server.Write(response); err != nil {
					t.Error(err)
					return
				}
				if scenario == "address" || scenario == "disconnect" || flags != 0 {
					return
				}
				if scenario == "cancel" {
					<-ctx.Done()
					return
				}
				if !expectStandby(server, framePing, 0) {
					t.Error("no heartbeat")
					return
				}
				if scenario == "changed" {
					response[len(response)-1]++
				}
				server.Write(response)
			}()
			pin := fingerprint(phone.Certificate[0])
			r := route{net.ParseIP("2001:db8:1:2::3"), net.ParseIP("2001:db8:1:4::5")}
			if scenario == "pin" {
				pin = strings.Repeat("a", 64)
			}
			if scenario == "address" {
				r.remote = net.ParseIP("192.168.1.9")
			}
			c, err := d.authenticatePhone(ctx, raw, pin, r)
			if err == nil {
				c, err = c.beginPhone(ctx, phoneControl)
			}
			if scenario == "pin" || scenario == "address" {
				if err == nil {
					c.Close()
					t.Fatal("accepted wrong identity or address")
				}
			} else {
				must(t, err)
				if c.passive != (flags&statePassive != 0) || c.asleep != (scenario == "asleep") {
					t.Fatal("incorrect idle policy")
				}
				if scenario == "cancel" {
					cancel()
				}
				beats := 0
				err = c.keep(ctx, 10*time.Millisecond, func() bool { beats++; return false })
				c.Close()
				if scenario == "heartbeat" {
					if err != nil || beats != 1 {
						t.Fatal("failed heartbeat", err)
					}
				} else if err == nil || beats != 0 {
					t.Fatal("stale link renewed")
				}
			}
			<-done
		})
	}
}

func TestPhoneTLSVersion(t *testing.T) {
	e, p, cert := tailFixture(t)
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		a, b := net.Pipe()
		done := make(chan error, 1)
		go func() {
			defer b.Close()
			done <- tls.Server(b, &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert, MaxVersion: version, SessionTicketsDisabled: true, NextProtos: []string{phoneDataALPN}}).Handshake()
		}()
		c, err := e.d.authenticatePhone(t.Context(), a, p.Pin, route{})
		if c != nil {
			c.Close()
		}
		serverErr := <-done
		if (err == nil) != (version == tls.VersionTLS13) || (serverErr == nil) != (err == nil) {
			t.Errorf("%x: client %v, server %v", version, err, serverErr)
		}
	}
}
