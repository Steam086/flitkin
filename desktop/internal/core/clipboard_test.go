package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestClipboardGrant(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetClipboard(p.Pin, true))
	must(t, e.Rename(p.Pin, "我的手机"))
	p.IPv4 = "192.168.1.5"
	must(t, e.d.updateRoute(t.Context(), p))
	state, err := e.Snapshot()
	must(t, err)
	if !state.Devices[0].Clipboard || !e.d.latest(p).Clipboard {
		t.Fatal("lost grant after rename or route change")
	}
	must(t, e.SetClipboard(p.Pin, false))
	p.Clipboard = true
	must(t, e.d.updateRoute(t.Context(), p))
	if e.d.latest(p).Clipboard {
		t.Fatal("stale connection restored grant")
	}
	must(t, e.Forget(p.Pin))
	if e.SetClipboard(p.Pin, true) == nil {
		t.Fatal("granted to forgotten device")
	}
}

func TestClipboardOffer(t *testing.T) {
	for _, mode := range []string{"denied", "oversized", "invalid UTF8", "digest", "revoked", "removed", "failed", "success", "lost receipt"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _ := tailFixture(t)
			dir := filepath.Join(t.TempDir(), "Downloads")
			body := []byte("  中文 🌙\r\n第二行  ")
			var got []byte
			e.d.writeClipboard = func(ctx context.Context, data []byte) error {
				if mode == "failed" {
					return errors.New("no GUI session")
				}
				got = bytes.Clone(data)
				return nil
			}
			if mode != "denied" {
				must(t, e.SetClipboard(p.Pin, true))
			}
			if mode == "invalid UTF8" {
				body = []byte{0xff}
			}
			server, phone := net.Pipe()
			defer phone.Close()
			phone.SetDeadline(time.Now().Add(3 * time.Second))
			done := make(chan error, 1)
			go func() {
				defer server.Close()
				done <- e.d.receive(t.Context(), server, p, dir, func(transfer) { t.Error("unexpected file transfer") })
			}()
			if !expectStandby(phone, frameAccept, tailUpload) {
				t.Fatal("not ready")
			}
			size := len(body)
			if mode == "oversized" {
				size = api.ClipboardLimit + 1
			}
			_, err := phone.Write(binary.BigEndian.AppendUint32([]byte{offerText, 0, 0}, uint32(size)))
			must(t, err)
			var status [1]byte
			_, err = io.ReadFull(phone, status[:])
			switch mode {
			case "denied":
				if err != nil || status[0] != 2 {
					t.Fatal("permission not checked")
				}
			case "oversized":
				if err == nil {
					t.Fatal("oversized offer accepted")
				}
			default:
				if err != nil || status[0] != 1 {
					t.Fatal("not accepted")
				}
				if mode == "revoked" {
					must(t, e.SetClipboard(p.Pin, false))
				}
				if mode == "removed" {
					must(t, e.Forget(p.Pin))
				}
				digest := sha256.Sum256(body)
				if mode == "digest" {
					digest[0]++
				}
				_, err = phone.Write(append(bytes.Clone(body), digest[:]...))
				must(t, err)
				if mode == "lost receipt" {
					phone.Close()
				}
				ack, err := io.ReadAll(phone)
				if mode != "lost receipt" {
					must(t, err)
				}
				var want []byte
				switch mode {
				case "success":
					want = append([]byte{1}, digest[:]...)
				case "failed":
					want = []byte{0}
				case "revoked", "removed":
					want = []byte{2}
				}
				if !bytes.Equal(ack, want) {
					t.Fatalf("bad reply %x", ack)
				}
			}
			err = <-done
			if (err == nil) != (mode == "success") {
				t.Fatal(err)
			}
			if mode == "success" || mode == "lost receipt" {
				if !bytes.Equal(got, body) {
					t.Fatal("changed text")
				}
			} else if got != nil {
				t.Fatal("unexpected write")
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("created downloads")
			}
			rows, err := e.History()
			must(t, err)
			if len(rows) != 0 {
				t.Fatal("created history")
			}
		})
	}
}

func TestClipboardSenderRequiresReceipt(t *testing.T) {
	for _, mode := range []string{"old receiver", "wrong digest", "missing receipt", "write failed", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			sender, peer := net.Pipe()
			defer peer.Close()
			peer.SetDeadline(time.Now().Add(2 * time.Second))
			body := []byte("sample")
			result := make(chan error, 1)
			go func() {
				defer sender.Close()
				result <- uploadClipboard(sender, body)
			}()
			var hdr [7]byte
			_, err := io.ReadFull(peer, hdr[:])
			must(t, err)
			if hdr[0] != offerText || binary.BigEndian.Uint32(hdr[3:]) != uint32(len(body)) {
				t.Fatal("wrong offer")
			}
			if mode != "old receiver" {
				_, err = peer.Write([]byte{1})
				must(t, err)
				_, err = io.CopyN(io.Discard, peer, int64(len(body)+sha256.Size))
				must(t, err)
				switch mode {
				case "wrong digest":
					_, err = peer.Write(append([]byte{1}, make([]byte, sha256.Size)...))
				case "write failed":
					_, err = peer.Write([]byte{0})
				case "revoked":
					_, err = peer.Write([]byte{2})
				}
				must(t, err)
			}
			peer.Close()
			if err := <-result; err == nil {
				t.Fatal("unverified success")
			}
		})
	}
}

func TestPhoneImageClipboard(t *testing.T) {
	for _, mode := range []string{"text-only", "revoked", "too-large", "invalid", "success", "png"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _ := tailFixture(t)
			var data bytes.Buffer
			img := image.NewRGBA(image.Rect(0, 0, 11, 7))
			if mode == "png" {
				must(t, png.Encode(&data, img))
			} else {
				must(t, jpeg.Encode(&data, img, nil))
			}
			if mode == "invalid" {
				data.Reset()
				data.WriteString("not an image")
			}
			var copied []byte
			e.d.writeImage = func(_ context.Context, b []byte) error { copied = b; return nil }
			if mode == "text-only" {
				must(t, e.SetClipboard(p.Pin, true))
			} else {
				must(t, e.SetImageClipboard(p.Pin, true))
			}
			server, phone := net.Pipe()
			defer phone.Close()
			phone.SetDeadline(time.Now().Add(3 * time.Second))
			done := make(chan error, 1)
			go func() {
				defer server.Close()
				done <- e.d.receive(t.Context(), server, p, t.TempDir(), func(transfer) { t.Error("created a file") })
			}()
			if !expectStandby(phone, frameAccept, tailUpload) {
				t.Fatal("not ready")
			}
			size := -int64(data.Len())
			if mode == "too-large" {
				size = -(32 << 20) - 1
			}
			_, err := phone.Write(binary.BigEndian.AppendUint32([]byte{offerPNG, 0, 0}, uint32(-size)))
			must(t, err)
			if mode == "too-large" {
				if accepted(phone) || <-done == nil {
					t.Fatal("accepted oversized image")
				}
				return
			}
			if mode == "text-only" {
				if !replyByte(phone, 2) || <-done == nil {
					t.Fatal("text permission leaked to image")
				}
				return
			}
			if !accepted(phone) {
				t.Fatal("image not accepted")
			}
			if mode == "revoked" {
				must(t, e.SetImageClipboard(p.Pin, false))
			}
			digest := sha256.Sum256(data.Bytes())
			_, err = phone.Write(append(data.Bytes(), digest[:]...))
			must(t, err)
			ack, err := io.ReadAll(phone)
			must(t, err)
			err = <-done
			if mode == "success" || mode == "png" {
				must(t, err)
				if mode == "png" && !bytes.Equal(copied, data.Bytes()) {
					t.Fatal("image delivery changed a validated PNG")
				}
				cfg, err := png.DecodeConfig(bytes.NewReader(copied))
				must(t, err)
				if cfg.Width != 11 || cfg.Height != 7 || !bytes.Equal(ack, append([]byte{1}, digest[:]...)) {
					t.Fatal("invalid PNG or receipt")
				}
			} else if err == nil || copied != nil || len(ack) != 1 || ack[0] != map[string]byte{"invalid": 3, "revoked": 2}[mode] {
				t.Fatalf("unexpected image write or status: %v %x", err, ack)
			}
			rows, err := e.History()
			must(t, err)
			if len(rows) != 0 {
				t.Fatal("clipboard entered history")
			}
		})
	}
}

func TestClipboardDenialStandbyGap(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	peer := newReversePeer(ctx, device{Port: 1234})
	offline := api.Presence{Offline: true}
	peer.deniedAt.Store(time.Now().Add(-time.Second).UnixNano())
	if state := tailPresence(peer, offline); !state.Online || state.Offline || peer.ready.Load() != 0 {
		t.Fatalf("expected online display without a ready socket: %+v", state)
	}
	peer.deniedAt.Store(time.Now().Add(-3 * time.Second).UnixNano())
	if tailPresence(peer, offline).Online {
		t.Fatal("expired refusal masked a disconnect")
	}
	peer.deniedAt.Store(time.Now().UnixNano())
	cancel()
	if tailPresence(peer, offline).Online {
		t.Fatal("retired peer still online")
	}
}

func TestTailComputerWithoutLANPort(t *testing.T) {
	e, p := tailLookupFixture(t, "tail", lookupServer)
	p.ImageClipboard = true
	must(t, e.d.save(p))
	e.mu.Lock()
	e.monitor(p)
	e.mu.Unlock()
	if e.SetImageClipboard(p.Pin, true) == nil || e.d.clipboardAllowed(t.Context(), p.Pin, true) {
		t.Error("computer accepted a phone image grant")
	}
	if err := e.SendClipboard(t.Context(), p.Pin, "sample"); !errors.Is(err, errClipboardNotGranted) {
		t.Errorf("expected refusal by remote computer, got %v", err)
	}
	lan := p
	lan.Policy = ""
	if directPhoneSend(api.Batch{Kind: api.Send}, lan) {
		t.Error("computer selected for direct phone send")
	}
	path := filepath.Join(t.TempDir(), "sample")
	must(t, os.WriteFile(path, []byte("sample"), 0600))
	_, err := e.Submit(p.Pin, []api.File{{Path: path}}, true)
	must(t, err)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.jobs[0].ready != nil {
		t.Error("waiting job started phone recovery")
	}
}
