package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestOneShotQRFormatAndParse(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	until := now.Add(120 * time.Second)
	var tok [32]byte
	rand.Read(tok[:])
	pin := hex.EncodeToString(bytes.Repeat([]byte{0xab}, 32))

	ep1 := netip.MustParseAddrPort("192.168.1.50:45123")
	ep2 := netip.MustParseAddrPort("[2001:db8::1]:45124")

	single := formatOneShotQR(ep1, nil, pin, tok, until)
	parsed, err := parseOneShotQR(single, now)
	if err != nil {
		t.Fatalf("parse single failed: %v", err)
	}
	if len(parsed.Endpoints) != 1 || parsed.Endpoints[0] != ep1 || parsed.Pin != pin || parsed.Token != tok {
		t.Fatalf("single mismatch: %+v", parsed)
	}

	dual := formatOneShotQR(ep1, &ep2, pin, tok, until)
	parsedDual, err := parseOneShotQR(dual, now)
	if err != nil {
		t.Fatalf("parse dual failed: %v", err)
	}
	if len(parsedDual.Endpoints) != 2 || parsedDual.Endpoints[0] != ep1 || parsedDual.Endpoints[1] != ep2 {
		t.Fatalf("dual mismatch: %+v", parsedDual)
	}

	if _, err := parseOneShotQR(single, until.Add(time.Second)); err == nil {
		t.Fatal("expected expired QR to fail")
	}
	if _, err := parseOneShotQR("FK3|invalid", now); err == nil {
		t.Fatal("expected wrong prefix to fail")
	}
}

func TestOneShotDiscoveryPackets(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	until := now.Add(90 * time.Second)
	shortID := []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}
	shortHex := hex.EncodeToString(shortID)
	nonce := bytes.Repeat([]byte{0x55}, 16)
	ip := net.ParseIP("192.168.10.22").To4()

	var buf [oneShotPacketSize]byte
	copy(buf[4:20], nonce)
	writeOneShotUDPReply(buf[:], shortID, 38123, ip, until)
	if string(buf[:4]) != "FT1!" {
		t.Fatalf("unexpected discovery reply: %q", buf[:4])
	}

	hint, ok := parseOneShotUDPReply(buf[:], nonce, ip, now)
	if !ok {
		t.Fatal("expected valid UDP reply")
	}
	if hint.id != shortHex || hint.addr.Port() != 38123 || hint.addr.Addr().String() != "192.168.10.22" {
		t.Fatalf("unexpected UDP hint: %+v", hint)
	}
	if _, ok := parseOneShotUDPReply(buf[:], nonce, net.ParseIP("192.168.10.99"), now); ok {
		t.Fatal("expected spoofed source IP to be rejected")
	}

	lan := &net.IPNet{IP: net.ParseIP("192.168.10.1").To4(), Mask: net.CIDRMask(24, 32)}
	msg := oneShotMDNSRecord(shortHex, netip.MustParseAddrPort("192.168.10.22:38123"), until, 10)
	mdnsHint, ok := parseOneShotMDNS(lan, msg, ip, now)
	if !ok || mdnsHint.id != shortHex || mdnsHint.addr.Port() != 38123 {
		t.Fatalf("expected valid mDNS hint, got ok=%v hint=%+v", ok, mdnsHint)
	}
}

func newTestDesktop(t *testing.T) *desktop {
	t.Helper()
	dir := t.TempDir()
	d, err := loadDesktop(dir)
	if err != nil {
		t.Fatal(err)
	}
	inbox := filepath.Join(dir, "inbox")
	d.inbox.Store(&inbox)
	return d
}

func loopbackNet() *net.IPNet {
	return &net.IPNet{IP: net.ParseIP("127.0.0.1").To4(), Mask: net.CIDRMask(8, 32)}
}

func waitSendDone(t *testing.T, s api.OneShotSendSession) api.OneShotSendState {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st, err := s.Status()
		if err != nil {
			t.Fatal(err)
		}
		if st.Result != "" {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, _ := s.Status()
	t.Fatalf("sender did not finish: %+v", st)
	return st
}

func waitRecvStage(t *testing.T, r api.OneShotReceiveSession, target string) api.OneShotReceiveState {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st, err := r.Status()
		if err != nil {
			t.Fatal(err)
		}
		if st.Stage == target || st.Stage == "error" || st.Stage == "done" {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, _ := r.Status()
	t.Fatalf("receiver did not reach %s: %+v", target, st)
	return st
}

func TestOneShotEndToEndQR(t *testing.T) {
	senderDesktop := newTestDesktop(t)
	recvDesktop := newTestDesktop(t)

	srcDir := t.TempDir()
	f1 := filepath.Join(srcDir, "secret.txt")
	f2 := filepath.Join(srcDir, "photo.bin")
	data1 := []byte("hello one-shot encrypted world!")
	data2 := bytes.Repeat([]byte{0x7f, 0x13, 0x99}, 50000)
	if err := os.WriteFile(f1, data1, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, data2, 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sender, err := startOneShotSend(ctx, senderDesktop, loopbackNet(), nil, api.OneShotSendRequest{
		Paths: []string{f1, f2},
	})
	if err != nil {
		t.Fatalf("startOneShotSend: %v", err)
	}
	defer sender.Close()

	st, _ := sender.Status()
	recv, err := startOneShotReceive(ctx, recvDesktop, api.OneShotReceiveRequest{QR: st.QR})
	if err != nil {
		t.Fatalf("startOneShotReceive: %v", err)
	}
	defer recv.Close()

	offer := waitRecvStage(t, recv, "offer")
	if offer.Stage != "offer" || len(offer.Files) != 2 {
		t.Fatalf("unexpected offer: %+v", offer)
	}
	if err := recv.Approve(offer.Prompt, true); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	done := waitRecvStage(t, recv, "done")
	if done.Stage != "done" || done.Complete != 2 {
		t.Fatalf("unexpected recv done: %+v", done)
	}
	sendDone := waitSendDone(t, sender)
	if sendDone.Complete != 2 {
		t.Fatalf("unexpected send done: %+v", sendDone)
	}

	got1, err := os.ReadFile(filepath.Join(recvDesktop.inboxDir(), "secret.txt"))
	if err != nil || !bytes.Equal(got1, data1) {
		t.Fatalf("file 1 mismatch: err=%v", err)
	}
	got2, err := os.ReadFile(filepath.Join(recvDesktop.inboxDir(), "photo.bin"))
	if err != nil || !bytes.Equal(got2, data2) {
		t.Fatalf("file 2 mismatch: err=%v", err)
	}

	var sendRows, recvRows []transfer
	if err := senderDesktop.walkHistory(ctx, func(r transfer) error { sendRows = append(sendRows, r); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := recvDesktop.walkHistory(ctx, func(r transfer) error { recvRows = append(recvRows, r); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(sendRows) != 2 || !sendRows[0].OneShot || sendRows[0].Pin != "" || sendRows[0].Peer != "" || sendRows[0].Route != "fk:route.lan" {
		t.Fatalf("unexpected sender history: %+v", sendRows)
	}
	if len(recvRows) != 2 || !recvRows[0].OneShot || recvRows[0].Pin != "" || recvRows[0].Peer != offer.Peer {
		t.Fatalf("unexpected receiver history: %+v", recvRows)
	}

	if devs, _ := senderDesktop.devices(); len(devs) != 0 {
		t.Fatalf("expected 0 paired devices on sender, got %d", len(devs))
	}
	if devs, _ := recvDesktop.devices(); len(devs) != 0 {
		t.Fatalf("expected 0 paired devices on receiver, got %d", len(devs))
	}
}

func TestOneShotEndToEndCodeWithConfirm(t *testing.T) {
	senderDesktop := newTestDesktop(t)
	recvDesktop := newTestDesktop(t)

	srcDir := t.TempDir()
	f1 := filepath.Join(srcDir, "report.pdf")
	data1 := []byte("%PDF-1.7 one-shot spake2 payload")
	if err := os.WriteFile(f1, data1, 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sender, err := startOneShotSend(ctx, senderDesktop, loopbackNet(), nil, api.OneShotSendRequest{
		Paths:   []string{f1},
		Confirm: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	st, _ := sender.Status()
	qr, err := parseOneShotQR(st.QR, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ep := qr.Endpoints[0]

	wrongCode := "000000"
	if st.Code == wrongCode {
		wrongCode = "999999"
	}
	badRecv, err := startOneShotReceive(ctx, recvDesktop, api.OneShotReceiveRequest{
		IP: ep.Addr().String(), Port: int(ep.Port()), Code: wrongCode,
	})
	if err != nil {
		t.Fatal(err)
	}
	badDone := waitRecvStage(t, badRecv, "error")
	if badDone.Stage != "error" {
		t.Fatalf("expected wrong code to fail, got %+v", badDone)
	}
	badRecv.Close()

	recv, err := startOneShotReceive(ctx, recvDesktop, api.OneShotReceiveRequest{
		IP: ep.Addr().String(), Port: int(ep.Port()), Code: st.Code,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer recv.Close()

	offer := waitRecvStage(t, recv, "offer")
	if offer.Stage != "offer" || len(offer.Files) != 1 {
		t.Fatalf("expected offer, got %+v", offer)
	}
	if err := recv.Approve(offer.Prompt, true); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sst, _ := sender.Status()
		if sst.Pending != "" {
			if err := sender.Approve(sst.Prompt, true); err != nil {
				t.Fatal(err)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	done := waitRecvStage(t, recv, "done")
	if done.Stage != "done" || done.Complete != 1 {
		t.Fatalf("expected recv done, got %+v", done)
	}
	sendDone := waitSendDone(t, sender)
	if sendDone.Complete != 1 {
		t.Fatalf("expected send done, got %+v", sendDone)
	}

	got, err := os.ReadFile(filepath.Join(recvDesktop.inboxDir(), "report.pdf"))
	if err != nil || !bytes.Equal(got, data1) {
		t.Fatalf("received file mismatch: err=%v", err)
	}
}

func overwriteInPlace(t *testing.T, path string, data []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(data, 0); err != nil {
		t.Fatal(err)
	}
}

func assertInboxEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected empty inbox, found %v", names)
	}
}

func TestOneShotRejectsEqualLengthInPlaceRewriteBeforeApproval(t *testing.T) {
	senderDesktop := newTestDesktop(t)
	recvDesktop := newTestDesktop(t)

	srcDir := t.TempDir()
	path := filepath.Join(srcDir, "payload.txt")
	orig := []byte("original-version-bytes-1234567890")
	mutated := []byte("MODIFIED-version-bytes-1234567890")
	if len(orig) != len(mutated) {
		t.Fatal("test payloads must have equal length")
	}
	if err := os.WriteFile(path, orig, 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sender, err := startOneShotSend(ctx, senderDesktop, loopbackNet(), nil, api.OneShotSendRequest{
		Paths: []string{path},
	})
	if err != nil {
		t.Fatalf("startOneShotSend: %v", err)
	}
	defer sender.Close()

	st, _ := sender.Status()
	recv, err := startOneShotReceive(ctx, recvDesktop, api.OneShotReceiveRequest{QR: st.QR})
	if err != nil {
		t.Fatalf("startOneShotReceive: %v", err)
	}
	defer recv.Close()

	offer := waitRecvStage(t, recv, "offer")
	if offer.Stage != "offer" {
		t.Fatalf("expected offer stage, got %+v", offer)
	}

	overwriteInPlace(t, path, mutated)

	if err := recv.Approve(offer.Prompt, true); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	sendDone := waitSendDone(t, sender)
	recvDone := waitRecvStage(t, recv, "error")
	if sendDone.Result != i18n.Wire("file.changed") || sendDone.Complete != 0 {
		t.Fatalf("expected file.changed with complete=0, got %+v", sendDone)
	}
	if recvDone.Stage != "error" || recvDone.Complete != 0 {
		t.Fatalf("expected receiver error with complete=0, got %+v", recvDone)
	}
	assertInboxEmpty(t, recvDesktop.inboxDir())
}

func TestOneShotRejectsInFlightEqualLengthRewrite(t *testing.T) {
	senderDesktop := newTestDesktop(t)
	recvDesktop := newTestDesktop(t)

	srcDir := t.TempDir()
	path := filepath.Join(srcDir, "stream.bin")
	orig := bytes.Repeat([]byte{'A'}, oneShotStreamBuffer+65536)
	mutated := bytes.Repeat([]byte{'B'}, len(orig))
	if err := os.WriteFile(path, orig, 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sender, err := startOneShotSend(ctx, senderDesktop, loopbackNet(), nil, api.OneShotSendRequest{
		Paths: []string{path},
	})
	if err != nil {
		t.Fatalf("startOneShotSend: %v", err)
	}
	defer sender.Close()

	rewrote := false
	sender.mu.Lock()
	sender.afterRead = func(idx int, written int64) {
		if idx == 0 && !rewrote && written < int64(len(orig)) {
			rewrote = true
			overwriteInPlace(t, path, mutated)
		}
	}
	sender.mu.Unlock()

	st, _ := sender.Status()
	recv, err := startOneShotReceive(ctx, recvDesktop, api.OneShotReceiveRequest{QR: st.QR})
	if err != nil {
		t.Fatalf("startOneShotReceive: %v", err)
	}
	defer recv.Close()

	offer := waitRecvStage(t, recv, "offer")
	if offer.Stage != "offer" {
		t.Fatalf("expected offer stage, got %+v", offer)
	}
	if err := recv.Approve(offer.Prompt, true); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	sendDone := waitSendDone(t, sender)
	recvDone := waitRecvStage(t, recv, "error")
	if !rewrote {
		t.Fatal("expected mid-stream rewrite hook to fire")
	}
	if sendDone.Result != i18n.Wire("file.changed") || sendDone.Complete != 0 {
		t.Fatalf("expected file.changed with complete=0, got %+v", sendDone)
	}
	if recvDone.Stage != "error" || recvDone.Complete != 0 {
		t.Fatalf("expected receiver error with complete=0, got %+v", recvDone)
	}
	assertInboxEmpty(t, recvDesktop.inboxDir())
}

func TestOneShotRejectsReplacedSourceFile(t *testing.T) {
	senderDesktop := newTestDesktop(t)
	recvDesktop := newTestDesktop(t)

	srcDir := t.TempDir()
	path := filepath.Join(srcDir, "replace.txt")
	orig := []byte("original-file-content-v1")
	replacement := []byte("replaced-file-content-v2")
	if err := os.WriteFile(path, orig, 0600); err != nil {
		t.Fatal(err)
	}
	fixedTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(path, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sender, err := startOneShotSend(ctx, senderDesktop, loopbackNet(), nil, api.OneShotSendRequest{
		Paths: []string{path},
	})
	if err != nil {
		t.Fatalf("startOneShotSend: %v", err)
	}
	defer sender.Close()

	st, _ := sender.Status()
	recv, err := startOneShotReceive(ctx, recvDesktop, api.OneShotReceiveRequest{QR: st.QR})
	if err != nil {
		t.Fatalf("startOneShotReceive: %v", err)
	}
	defer recv.Close()

	offer := waitRecvStage(t, recv, "offer")
	if offer.Stage != "offer" {
		t.Fatalf("expected offer stage, got %+v", offer)
	}

	tmp := filepath.Join(srcDir, "replace.new")
	if err := os.WriteFile(tmp, replacement, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}

	if err := recv.Approve(offer.Prompt, true); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	sendDone := waitSendDone(t, sender)
	recvDone := waitRecvStage(t, recv, "error")
	if sendDone.Result != i18n.Wire("file.changed") || sendDone.Complete != 0 {
		t.Fatalf("expected file.changed with complete=0, got %+v", sendDone)
	}
	if recvDone.Stage != "error" || recvDone.Complete != 0 {
		t.Fatalf("expected receiver error with complete=0, got %+v", recvDone)
	}
	assertInboxEmpty(t, recvDesktop.inboxDir())
}

func TestOneShotRejectsSecondFileReplacedDuringBatch(t *testing.T) {
	senderDesktop := newTestDesktop(t)
	recvDesktop := newTestDesktop(t)

	srcDir := t.TempDir()
	f1 := filepath.Join(srcDir, "first.txt")
	f2 := filepath.Join(srcDir, "second.txt")
	data1 := []byte("first-file-ok")
	data2 := []byte("second-file-original")
	replaced2 := []byte("second-file-REPLACED")
	if err := os.WriteFile(f1, data1, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, data2, 0600); err != nil {
		t.Fatal(err)
	}
	fixedTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(f2, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sender, err := startOneShotSend(ctx, senderDesktop, loopbackNet(), nil, api.OneShotSendRequest{
		Paths: []string{f1, f2},
	})
	if err != nil {
		t.Fatalf("startOneShotSend: %v", err)
	}
	defer sender.Close()

	replaced := false
	sender.mu.Lock()
	sender.afterRead = func(idx int, _ int64) {
		if idx == 0 && !replaced {
			replaced = true
			tmp := filepath.Join(srcDir, "second.new")
			if err := os.WriteFile(tmp, replaced2, 0600); err != nil {
				t.Error(err)
				return
			}
			_ = os.Chtimes(tmp, fixedTime, fixedTime)
			if err := os.Rename(tmp, f2); err != nil {
				t.Error(err)
			}
		}
	}
	sender.mu.Unlock()

	st, _ := sender.Status()
	recv, err := startOneShotReceive(ctx, recvDesktop, api.OneShotReceiveRequest{QR: st.QR})
	if err != nil {
		t.Fatalf("startOneShotReceive: %v", err)
	}
	defer recv.Close()

	offer := waitRecvStage(t, recv, "offer")
	if err := recv.Approve(offer.Prompt, true); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	sendDone := waitSendDone(t, sender)
	recvDone := waitRecvStage(t, recv, "error")
	if !replaced {
		t.Fatal("expected replacement hook to fire during first file")
	}
	if sendDone.Result != i18n.Wire("file.changed") || sendDone.Complete != 1 {
		t.Fatalf("expected file.changed after first file, got %+v", sendDone)
	}
	if recvDone.Stage != "error" || recvDone.Complete != 1 {
		t.Fatalf("expected receiver error after first file, got %+v", recvDone)
	}
	if _, err := os.Stat(filepath.Join(recvDesktop.inboxDir(), "second.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected replaced second file not to be saved, err=%v", err)
	}
}
