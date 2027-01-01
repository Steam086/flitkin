package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/files"
)

func TestComputerSessionsSurviveListenerRebind(t *testing.T) {
	ip := manualTestIP(t)
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	host, err := loadDesktop(t.TempDir())
	must(t, err)
	guest, err := loadDesktop(t.TempDir())
	must(t, err)
	h, g := &Engine{d: host}, &Engine{d: guest}
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP(ip)})
	must(t, err)
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	a := device{Pin: fingerprint(guest.cert.Certificate[0]), Name: "guest", IP: ip, Port: port, Bind: ip}
	b := device{Pin: fingerprint(host.cert.Certificate[0]), Name: "host", IP: ip, Port: port}
	must(t, host.save(a))
	must(t, guest.save(b))
	peer := newReversePeer(ctx, a)
	peer.overlay = false
	var sessions computerSessions
	listening, rebind := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		h.acceptLinks(listening, l, peer, nil, &sessions)
	}()
	defer func() { rebind(); cancel(); <-stopped; sessions.workers.Wait() }()

	file, err := guest.openLink(ctx, b, tailUpload, false)
	must(t, err)
	defer file.Close()
	data := []byte("survives switching listeners")
	header, err := files.Metadata("rebind.txt", int64(len(data)))
	must(t, err)
	if batchWire(file) {
		header = append(header, make([]byte, 16)...)
	}
	_, err = file.Write(fileOffer(header))
	must(t, err)
	if !accepted(file) {
		t.Fatal("upload rejected")
	}
	_, err = file.Write(data[:5])
	must(t, err)

	standby, err := guest.openLink(ctx, b, tailStandby, false)
	must(t, err)
	defer standby.Close()
	refresh := make(chan struct{}, 1)
	served := make(chan error, 1)
	go func() { served <- g.awaitLink(ctx, standby, b, refresh) }()
	browse, err := peer.claim(ctx, browseOffer)
	must(t, err)
	defer browse.Close()
	pending, err := guest.openLink(ctx, b, tailBrowse, false)
	must(t, err)
	defer pending.Close()

	preferred := &net.IPNet{IP: net.ParseIP("2001:db8:1234::1"), Mask: net.CIDRMask(64, 128)}
	sessions.prune(append(files.Interfaces(), preferred))
	rebind()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("old listener waited for active sessions")
	}
	refresh <- struct{}{}
	digest := sha256.Sum256(data)
	_, err = file.Write(append(bytes.Clone(data[5:]), digest[:]...))
	must(t, err)
	if !accepted(file) {
		t.Fatal("upload lost its receipt on listener change")
	}
	got, err := os.ReadFile(filepath.Join(host.inboxDir(), "rebind.txt"))
	must(t, err)
	if !bytes.Equal(got, data) {
		t.Fatal("incomplete upload")
	}
	_, err = browse.Write(make([]byte, 6))
	must(t, err)
	var page [3]byte
	_, err = io.ReadFull(browse, page[:])
	must(t, err)
	must(t, <-served)
	if page != [3]byte{2, 0, 0} || len(refresh) != 1 {
		t.Fatal("refresh interrupted a claimed standby")
	}
	browse.Close()

	sessions.prune([]*net.IPNet{preferred})
	must(t, pending.SetReadDeadline(time.Now().Add(2*time.Second)))
	if _, err := pending.Read(page[:]); err == nil || os.IsTimeout(err) {
		t.Fatal("retired listener leaked a session after source loss", err)
	}
}

func TestComputerRetiredListenerRevocation(t *testing.T) {
	ip := manualTestIP(t)
	host, err := loadDesktop(t.TempDir())
	must(t, err)
	guest, err := loadDesktop(t.TempDir())
	must(t, err)
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP(ip)})
	must(t, err)
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	a := device{Pin: fingerprint(guest.cert.Certificate[0]), Name: "guest", IP: ip, Port: port, Bind: ip}
	b := device{Pin: fingerprint(host.cert.Certificate[0]), Name: "host", IP: ip, Port: port}
	must(t, host.save(a))
	must(t, guest.save(b))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	peer := newReversePeer(ctx, a)
	peer.overlay = false
	h := &Engine{d: host, phones: map[string]*controller{a.Pin: {ctx: ctx, cancel: cancel, phone: a}}}
	host.links.Store(a.Pin, peer)
	var sessions computerSessions
	stopped := make(chan struct{})
	go func() { defer close(stopped); h.acceptLinks(ctx, l, peer, nil, &sessions) }()
	defer func() { cancel(); <-stopped; sessions.workers.Wait() }()
	idle, err := guest.openLink(t.Context(), b, tailStandby, false)
	must(t, err)
	defer idle.Close()
	refresh := make(chan struct{}, 1)
	refresh <- struct{}{}
	if err := (&Engine{d: guest}).awaitLink(ctx, idle, b, refresh); err != errComputerRefresh {
		t.Fatal("idle standby ignored a verified refresh", err)
	}
	c, err := guest.openLink(t.Context(), b, tailStandby, false)
	must(t, err)
	defer c.Close()
	l.Close()
	<-stopped
	must(t, h.Forget(a.Pin))
	must(t, c.SetReadDeadline(time.Now().Add(2*time.Second)))
	if _, err := c.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Fatal("revoked standby not closed", err)
	}
}
