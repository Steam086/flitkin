package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"github.com/skip2/go-qrcode"
)

func TestDialDiagnosticBoundary(t *testing.T) {
	for _, tc := range []struct {
		err              error
		normal, callback diag.LANStage
	}{
		{context.DeadlineExceeded, "tcp", "callback_tcp"},
		{&phoneHandshakeError{context.DeadlineExceeded}, "tls", "callback_tls"},
		{nil, "tls", "callback_tls"},
	} {
		if dialStage(tc.err, false) != tc.normal || dialStage(tc.err, true) != tc.callback {
			t.Fatal("TCP and TLS must remain distinguishable even on identical timeouts")
		}
	}
}

func nearbyFixture(parent context.Context, d *desktop, p device) (*Engine, *controller) {
	ctx, cancel := context.WithCancel(parent)
	phoneCtx, stop := context.WithCancel(ctx)
	ctrl := &controller{ctx: phoneCtx, cancel: stop, phone: p, refreshLAN: make(chan struct{}, 1)}
	return &Engine{ctx: ctx, stop: cancel, d: d, phones: map[string]*controller{p.Pin: ctrl}}, ctrl
}

func TestNearbyForegroundWindow(t *testing.T) {
	if len(files.Interfaces()) == 0 {
		t.Skip("no LAN interface")
	}
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	p := device{Pin: strings.Repeat("ab", 32), Discovery: strings.Repeat("cd", 32), Policy: "auto", IP: "192.168.1.2"}
	must(t, d.save(p))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	e, ctrl := nearbyFixture(ctx, d, p)
	defer e.Close()
	start := time.Now()
	var info api.Nearby
	_, err = e.Rediscover(ctx, "", func(n api.Nearby) {
		info = n
		for range 2 {
			must(t, e.Reconnect(p.Pin))
		}
		if ctrl.ctx.Err() != nil || e.phones[p.Pin] != ctrl || len(ctrl.refreshLAN) != 1 {
			t.Fatal("manual retry invalidated the broadcast or failed to request a LAN retry")
		}
		<-ctrl.refreshLAN
		must(t, e.Reconnect(p.Pin))
		if len(ctrl.refreshLAN) != 0 {
			t.Fatal("a double click restarted an active dial")
		}
		ctrl.state.Online, ctrl.state.Standby = true, true
		ctrl.lastRetry = time.Time{}
		must(t, e.Reconnect(p.Pin))
		if len(ctrl.refreshLAN) != 0 {
			t.Fatal("reconnect tore down a healthy inbox")
		}
		cancel()
	})
	if err == nil || ctx.Err() != context.Canceled || info.Service == "" || info.Reply == nil || info.ReplyID != "464b4202"+info.Service[8:] || len(info.Records) != 1 || info.Code != "" {
		t.Fatal("expected a cancellable BLE session for one phone", err)
	}
	if info.Until.Before(start.Add(2*time.Minute)) || info.Until.After(time.Now().Add(2*time.Minute)) {
		t.Fatal("unexpected broadcast deadline", info.Until.Sub(start))
	}
}

func TestNearbyRejectsWrongIdentityAndToken(t *testing.T) {
	e, p, phone := tailFixture(t)
	unknown, _, err := generate()
	must(t, err)
	s := nearbySession{e: e, peers: e.phones}
	for _, cert := range []tls.Certificate{unknown, phone} {
		server, client := net.Pipe()
		client.SetDeadline(time.Now().Add(2 * time.Second))
		go func() {
			defer client.Close()
			conn := tls.Client(client, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{phoneDataALPN}, Certificates: []tls.Certificate{cert}})
			hello := append([]byte(reconnectMagic), s.token[:]...)
			if fingerprint(cert.Certificate[0]) == p.Pin {
				hello[4]++
			}
			conn.Write(append(controlFrame{typ: frameOpen, code: phoneCallback}.encode(), hello...))
		}()
		_, ok := s.accept(t.Context(), server, diag.Attempt{})
		server.Close()
		if ok || s.committed || e.d.latest(p).IP != p.IP {
			t.Fatal("unauthorized reconnect changed saved route")
		}
	}
}

func TestNearbyTailOnly(t *testing.T) {
	e, p, _ := tailFixture(t)
	for _, pin := range []string{"", p.Pin} {
		_, err := e.Rediscover(t.Context(), pin, func(api.Nearby) { t.Fatal("published a LAN invitation for a tail-only phone") })
		if err == nil {
			t.Fatal("accepted tail-only phone")
		}
	}
}

func interopNearby(ctx context.Context, d *desktop, p device, root string) error {
	p = d.latest(p)
	original := p.IP
	p.Policy = "auto"
	p.IP, p.IPv4, p.IPv6 = "192.0.2.123", "", ""
	for i, pin := range []string{p.Pin, ""} {
		if err := d.save(p); err != nil {
			return err
		}
		testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		e, ctrl := nearbyFixture(testCtx, d, p)
		var writeErr error
		_, err := e.Rediscover(testCtx, pin, func(n api.Nearby) {
			if writeErr = e.Reconnect(p.Pin); writeErr != nil {
				cancel()
				return
			}
			select {
			case <-ctrl.refreshLAN:
			default:
				writeErr = errors.New("manual retry did not refresh the LAN monitor")
				cancel()
				return
			}
			var data []byte
			if pin != "" {
				data, writeErr = qrcode.Encode(n.Code, qrcode.Medium, -8)
			} else {
				for id, record := range n.Records {
					data = []byte(n.Service + "\n" + id + "\n" + base64.StdEncoding.EncodeToString(record))
				}
			}
			path := filepath.Join(root, fmt.Sprintf("nearby%d", i))
			if writeErr == nil {
				writeErr = os.WriteFile(path+".tmp", data, 0600)
			}
			if writeErr == nil {
				writeErr = os.Rename(path+".tmp", path)
			}
			if writeErr != nil {
				cancel()
			}
		})
		cancel()
		e.Close()
		if writeErr != nil || err != nil {
			return errors.Join(writeErr, err)
		}
		got := d.latest(p)
		if got.IP != original || got.Policy != p.Policy || got.Discovery != p.Discovery || got.Name != p.Name || len(ctrl.refreshLAN) != 1 {
			return errors.New("recovery failed to refresh only the LAN route")
		}
	}
	return interopNearbyReturn(ctx, d, p, root, net.ParseIP(original))
}

func interopNearbyReturn(ctx context.Context, d *desktop, p device, root string, ip net.IP) error {
	if err := d.save(p); err != nil {
		return err
	}
	e, ctrl := nearbyFixture(ctx, d, p)
	defer e.Close()
	s := nearbySession{e: e, peers: e.phones}
	rand.Read(s.token[:])
	service := make([]byte, 16)
	copy(service, "FKB\x01")
	rand.Read(service[4:])
	key, _ := hex.DecodeString(p.Discovery)
	pin, _ := hex.DecodeString(fingerprint(d.cert.Certificate[0]))
	packet := binary.BigEndian.AppendUint64(append([]byte(reconnectMagic), pin...), uint64(time.Now().Unix()+120))
	packet = append(packet, s.token[:]...)
	packet = append(append(packet, 4), ip.To4()...)
	packet = binary.BigEndian.AppendUint16(packet, phonePort)
	id, record := nearbyRecord(key, service, packet)
	data := []byte(uuidText(service) + "\n" + id + "\n" + base64.StdEncoding.EncodeToString(record))
	path := filepath.Join(root, "nearby2")
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	timeout := time.After(5 * time.Second)
	for {
		select {
		case <-timeout:
			return errors.New("missing Android BLE return")
		case <-time.After(10 * time.Millisecond):
			reply, err := os.ReadFile(filepath.Join(root, "reply"))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || len(reply) != api.NearbyReplySize || uuidText(reply[:16]) != id {
				return errors.New("invalid Android return envelope")
			}
			v := &nearbyReturn{pin: p.Pin, key: key}
			want := append(append(bytes.Clone(ip.To4()), net.ParseIP("2001:db8:c::5")...), net.ParseIP("2001:db8:c::6")...)
			if !bytes.Equal(v.open(service, s.token[:], reply), want) || v.open(service, s.token[:], reply) != nil {
				return errors.New("wrong Android return addresses or accepted replay")
			}
			if _, err := s.recoverReturn(ctx, v, []phoneRoute{{route{ip, ip}, "nearby"}}); err != nil {
				return err
			}
			if got := d.latest(p); got.IP != ip.String() || got.Discovery != p.Discovery || len(ctrl.refreshLAN) != 1 {
				return errors.New("BLE-only return did not recover the pinned phone")
			}
			return nil
		}
	}
}
