package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"image"
	"image/png"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	cs "flitkin/internal/clipsync"
)

func TestTailListenerRetiresOnAcceptFailure(t *testing.T) {
	socket, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	l := &tailListener{Listener: socket}
	must(t, l.Close())
	if _, err := l.accept(); err == nil || !l.failed.Load() {
		t.Fatal("a failed listener will still be advertised")
	}
}

func TestTailRanges(t *testing.T) {
	for ip, want := range map[string]bool{"100.64.0.1": true, "100.127.0.2": true, "100.128.0.1": false, "fd7a:115c:a1e0::1": true, "fd7a:115c:a1e1::1": false, "::1": false, "192.168.0.1": false} {
		if tailAddress(net.ParseIP(ip)) != want {
			t.Fatal(ip)
		}
	}
}

func tailFixture(t *testing.T) (*Engine, device, tls.Certificate) {
	t.Helper()
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	cert, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(cert.Certificate[0]), Name: "Test phone", IP: "192.168.1.2", Policy: "tail"}
	must(t, d.save(p))
	ctx, cancel := context.WithCancel(t.Context())
	e := &Engine{ctx: ctx, stop: cancel, d: d, phones: make(map[string]*controller)}
	e.monitor(p)
	e.d.tail(p.Pin).lookup = fixtureLookup
	t.Cleanup(e.Close)
	return e, p, cert
}

func TestTailAuthorization(t *testing.T) {
	e, p, phone := tailFixture(t)
	unknown, _, err := generate()
	must(t, err)
	var wg sync.WaitGroup
	defer func() { e.Close(); wg.Wait() }()
	connect := func(cert tls.Certificate, op byte) *tls.Conn {
		server, client := net.Pipe()
		wg.Go(func() { e.serveTail(server) })
		client.SetDeadline(time.Now().Add(3 * time.Second))
		c := tls.Client(client, &tls.Config{Certificates: []tls.Certificate{cert}, InsecureSkipVerify: true, NextProtos: []string{phoneDataALPN}})
		wg.Go(func() { c.Write(controlFrame{typ: frameOpen, code: op, caps: requiredCaps(op)}.encode()) })
		t.Cleanup(func() { client.Close() })
		return c
	}
	if testReady(connect(unknown, tailProbe)) || testReady(connect(phone, 9)) {
		t.Fatal("accepted unauthorized request")
	}
	if testReady(connect(phone, 0x42)) {
		t.Fatal("retired batch probe was acknowledged")
	}
	if !testReady(connect(phone, tailProbe)) {
		t.Fatal("authorized probe failed")
	}
	standby := connect(phone, tailStandby)
	if !testReady(standby) {
		t.Fatal("standby rejected")
	}
	state, _ := e.Snapshot()
	if !state.States[p.Pin].Online {
		t.Fatal("missing remote status")
	}
	peer := e.d.tail(p.Pin)
	wg.Go(func() {
		if expectStandby(standby, frameOffer, tailBrowse) {
			standby.Write(standbyBytes(frameAccept, tailBrowse))
		}
	})
	first, err := peer.claim(t.Context(), browseOffer)
	must(t, err)
	next := connect(phone, tailStandby)
	ready := make(chan bool, 1)
	wg.Go(func() { ready <- testReady(next) })
	select {
	case <-ready:
		first.Close()
		t.Fatal("premature standby replacement or rejection")
	case <-time.After(50 * time.Millisecond):
	}
	first.Close()
	if !<-ready {
		t.Fatal("standby failed to re-arm after browse")
	}
	wg.Go(func() {
		if expectStandby(next, frameOffer, tailBrowse) {
			next.Write(standbyBytes(frameAccept, tailBrowse))
		}
	})
	second, err := peer.claim(t.Context(), browseOffer)
	must(t, err)
	defer second.Close()
	must(t, e.Forget(p.Pin))
	if accepted(next) || testReady(connect(phone, tailProbe)) || e.d.tail(p.Pin) != nil {
		t.Fatal("revocation failed")
	}
	drained := make(chan struct{})
	go func() { wg.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("revoked standby still waits for its former owner")
	}
}

func TestTailSettings(t *testing.T) {
	e, p, _ := tailFixture(t)
	if e.SetRoute(p.Pin, "bad") == nil {
		t.Fatal("invalid mode")
	}
	must(t, e.SetRoute(p.Pin, "auto"))
	p.IP = "192.168.1.3"
	must(t, e.d.updateRoute(t.Context(), p))
	if e.d.latest(p).Policy != "auto" {
		t.Fatal("LAN cache clobbered user preference")
	}
	must(t, e.SetRoute(p.Pin, ""))
	if e.d.tail(p.Pin) != nil || e.d.latest(p).Policy != "" {
		t.Fatal("tail still enabled")
	}
}

type stalledUpload struct {
	net.Conn
	remaining int
}

func (c *stalledUpload) Read(b []byte) (int, error) {
	if c.remaining <= 0 {
		time.Sleep(3 * time.Second)
		c.remaining = 1 << 30
	}
	n, err := c.Conn.Read(b)
	c.remaining -= n
	return n, err
}

func tailInteropFixture(t *testing.T) (string, []string, *Engine, device, net.Listener) {
	t.Helper()
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("requires JDK and Android SDK")
	}
	root := t.TempDir()
	env := os.Environ()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	e, p, cert := tailFixture(t)
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	must(t, err)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { l.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	for name, b := range map[string][]byte{"phone.key": key, "phone.der": cert.Certificate[0], "desktop.der": e.d.cert.Certificate[0], "port": []byte(port)} {
		must(t, os.WriteFile(filepath.Join(root, name), b, 0600))
	}
	return root, env, e, p, l
}

func TestInteropTail(t *testing.T) {
	root, env, e, p, l := tailInteropFixture(t)
	timeout := 90 * time.Second
	paced := os.Getenv("FLITKIN_SEEK_TLS") == "1"
	if paced {
		timeout = 4 * time.Minute
		port := pacedStreamPort(t, l.Addr())
		must(t, os.WriteFile(filepath.Join(root, "stream-port"), []byte(port), 0600))
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "./gradlew", "testDebugUnitTest", "--tests", "*TailRouteTest.interop", "--rerun")
	cmd.Dir = "../../../android"
	cmd.Env = append(env, "FLITKIN_TAIL_FIXTURE="+root)
	var log bytes.Buffer
	cmd.Stdout = &log
	cmd.Stderr = &log
	must(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); l.Close() }()
	var wg sync.WaitGroup
	defer func() { cancel(); e.Close(); wg.Wait() }()
	var imageClip []byte
	e.d.writeImage = func(_ context.Context, data []byte) error { imageClip = data; return nil }
	must(t, e.SetImageClipboard(p.Pin, true))
	var clipboard string
	e.d.writeClipboard = func(_ context.Context, data []byte) error { clipboard = string(data); return nil }
	must(t, e.SetClipboard(p.Pin, true))
	folder := filepath.Join(root, "published")
	must(t, os.Mkdir(folder, 0700))
	must(t, os.WriteFile(filepath.Join(folder, "资料.pdf"), []byte("共享文件"), 0600))
	must(t, os.WriteFile(filepath.Join(folder, "empty"), nil, 0600))
	photo, err := os.Create(filepath.Join(folder, "相片.png"))
	must(t, err)
	must(t, png.Encode(photo, image.NewRGBA(image.Rect(0, 0, 640, 360))))
	must(t, photo.Close())
	video, err := os.Create(filepath.Join(folder, "seek.mkv"))
	must(t, err)
	_, err = video.WriteString("header")
	must(t, err)
	_, err = video.WriteAt([]byte("index"), 5<<30+11)
	must(t, err)
	if paced {
		for i := 1; i <= 20; i++ {
			_, err = video.WriteAt(bytes.Repeat([]byte{byte(i)}, 32<<10), 3<<30+int64(i)<<26)
			must(t, err)
		}
	}
	must(t, video.Close())
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: folder, Name: "资料", Tail: true, Access: api.AddFiles}))
	var file api.FolderItem
	e.clip = newClipHub(ctx)
	h := e.clip
	h.grants[p.Pin] = cs.ShareText | cs.ReadText | cs.Auto
	h.version = 42
	received := make(chan string, 1)
	h.write = func(_ context.Context, kind byte, body []byte, expected uint64) error {
		if kind != cs.Text || expected != 42 {
			return errClipMissing
		}
		received <- string(body)
		return nil
	}
	h.publish(cs.Text, []byte("人工拉取"), h.now())
	raw, err := l.Accept()
	if err != nil {
		t.Fatalf("clipboard JVM %v: %s", <-done, log.String())
	}
	clipDone := make(chan struct{})
	wg.Go(func() { defer close(clipDone); e.serveTail(raw) })
	select {
	case body := <-received:
		if body != "手机共享" {
			t.Fatal("incorrect clipboard body")
		}
		h.Lock()
		h.publish(cs.Text, []byte("电脑推送"), h.now())
		h.Unlock()
	case <-clipDone:
		t.Fatalf("clipboard interop stopped: %v %s", <-done, log.String())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	const firstStandby = 22
	for i := 0; i < firstStandby+7; i++ {
		raw, err := l.Accept()
		if err != nil {
			t.Fatalf("JVM %v: %s", <-done, log.String())
		}
		if i == 1 {
			must(t, raw.(*net.TCPConn).SetReadBuffer(32<<10))
			e.serveTail(&stalledUpload{raw, 32 << 10})
			files, err := os.ReadDir(filepath.Join(root, "Downloads", "FlitKin"))
			must(t, err)
			if len(files) != 0 {
				t.Fatal("cancelled upload left files behind", files)
			}
			continue
		}
		if i == firstStandby-1 {
			wg.Go(func() { e.serveTail(sampleConn{raw}) })
			count := 0
			_, err := e.browse(ctx, p.Pin, api.BrowseRequest{Parent: "root"}, &browseAttempt{expectedRoute: "Tailscale", stream: func(m api.RemoteMatch) error {
				count++
				if count == 65537 && m.Path != "/资料/年度报告65535.pdf" {
					return errManifest
				}
				return nil
			}})
			must(t, err)
			if count != 65537 {
				t.Fatal(count)
			}
			wg.Wait()
			continue
		}
		if i >= firstStandby {
			wg.Go(func() { e.serveTail(sampleConn{raw}) })
			must(t, interopBrowse(ctx, e, p.Pin, "Tailscale", root, i-firstStandby, &file))
			wg.Wait()
			continue
		}
		if i < 5 || i >= 7 {
			e.serveTail(sampleConn{raw})
			if i == 4 {
				cfg, err := png.DecodeConfig(bytes.NewReader(imageClip))
				must(t, err)
				if cfg.Width != 640 || cfg.Height != 360 {
					t.Fatal("clipboard image changed")
				}
			}
			if i == 3 && clipboard != "  剪贴板 🌙\r\n第二行  " {
				t.Fatal("incorrect Tailscale clipboard delivery")
			}
			if i == 0 {
				state, _ := e.Snapshot()
				sample := state.States[p.Pin].LastTest
				if sample == nil || sample.Origin != "fk:diagnostics.auto" || sample.PhoneNode != "phone-proxy" || sample.Path != "direct" {
					t.Fatal("missing observed endpoint", sample)
				}
			}
			continue
		}
		wg.Go(func() { e.serveTail(sampleConn{raw}) })
		if i == 5 {
			limit := time.Now().Add(3 * time.Second)
			for e.d.tail(p.Pin).ready.Load() == 0 && time.Now().Before(limit) {
				time.Sleep(time.Millisecond)
			}
			sample, err := e.Diagnose(ctx, p.Pin, true)
			must(t, err)
			if sample.Micros < 1 || sample.DesktopNode != "workstation" {
				t.Fatal("standby ping failed", sample)
			}
		}
		path := filepath.Join(root, "来自桌面.bin")
		data, err := os.ReadFile(filepath.Join(root, "Downloads", "FlitKin", "来自手机.bin"))
		must(t, err)
		must(t, os.WriteFile(path, data, 0600))
		if i == 6 {
			wg.Go(func() {
				retry, err := l.Accept()
				if err == nil {
					e.serveTail(sampleConn{retry})
				}
			})
		}
		r, err := e.d.sendRecorded(ctx, p, path, nil, nil)
		if i == 5 {
			must(t, err)
		} else if !errors.Is(err, errReceipt) || r.Status != uncertain {
			t.Fatal("lost receipt", err, r.Status)
		}
		if r.Route != "Tailscale" {
			t.Fatal(r.Route)
		}
		wg.Wait()
	}
	if err := <-done; err != nil {
		t.Fatal(err, log.String())
	}
	rows, err := e.History()
	must(t, err)
	uploaded, err := os.ReadFile(filepath.Join(folder, "from-phone.bin"))
	must(t, err)
	if len(uploaded) != api.ResumeMin {
		t.Fatal("wrong JVM upload size", len(uploaded))
	}
	for i, v := range uploaded {
		if v != byte(i%239) {
			t.Fatal("wrong resumed JVM upload", i)
		}
	}
	if info, err := os.Stat(filepath.Join(folder, "子目录")); err != nil || !info.IsDir() {
		t.Fatal("missing JVM mkdir")
	}
	if len(rows) != 9 || rows[0].Name != "resume-down.bin" || rows[2].Name != "手机共享.pdf" || rows[2].Route != "Tailscale" || rows[0].Status != confirmed || rows[1].Status != confirmed {
		t.Fatal(rows)
	}
}

func TestTailAutoSelection(t *testing.T) {
	for _, mode := range []string{"fast LAN", "failed LAN", "slow LAN"} {
		t.Run(mode, func(t *testing.T) {
			e, p, phone := tailFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			server, client := net.Pipe()
			defer client.Close()
			go e.serveTail(server)
			c := tls.Client(client, &tls.Config{Certificates: []tls.Certificate{phone}, InsecureSkipVerify: true, NextProtos: []string{phoneDataALPN}})
			c.SetDeadline(time.Now().Add(3 * time.Second))
			_, err := c.Write(controlFrame{typ: frameOpen, code: tailStandby, caps: requiredCaps(tailStandby)}.encode())
			must(t, err)
			if !testReady(c) {
				t.Fatal("missing standby")
			}
			peer := e.d.tail(p.Pin)
			finished := make(chan struct{})
			if mode != "fast LAN" {
				go func() {
					defer close(finished)
					if expectStandby(c, frameOffer, tailUpload) {
						c.Write(standbyBytes(frameAccept, tailUpload))
					}
				}()
			}
			lan, other := net.Pipe()
			defer other.Close()
			defer lan.Close()
			selected, err := peer.autoChannel(ctx, func(attempt context.Context) (*channel, error) {
				switch mode {
				case "fast LAN":
					return &channel{Conn: tls.Client(lan, &tls.Config{}), stop: func() bool { return true }}, nil
				case "slow LAN":
					<-attempt.Done()
				}
				return nil, errors.New("unavailable")
			})
			must(t, err)
			defer selected.Close()
			if selected.overlay != (mode != "fast LAN") {
				t.Fatal("wrong route")
			}
			if selected.overlay {
				<-finished
			}
		})
	}
}

func TestAdvertisedAddress(t *testing.T) {
	for _, tc := range []struct {
		ips  []string
		want string
	}{
		{nil, ""}, {[]string{"192.168.1.2", "::1", "bad"}, ""},
		{[]string{"fd7a:115c:a1e0::1"}, "fd7a:115c:a1e0::1"},
		{[]string{"fd7a:115c:a1e0::1", "100.64.0.1"}, "100.64.0.1"},
	} {
		if got := advertisedAddress(tc.ips); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
}

func dialTailStandby(t *testing.T, e *Engine, phone tls.Certificate, caps uint64) (*tls.Conn, chan struct{}) {
	t.Helper()
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.serveTail(server)
	}()
	c := tls.Client(client, &tls.Config{
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{phoneDataALPN},
		Certificates:       []tls.Certificate{phone},
		InsecureSkipVerify: true,
	})
	t.Cleanup(func() { c.Close() })
	must(t, c.Handshake())
	_, err := c.Write(controlFrame{typ: frameOpen, code: tailStandby, caps: caps | requiredCaps(tailStandby)}.encode())
	must(t, err)
	if f, err := readFrame(c); err != nil || f.typ != frameReady || f.caps != caps|requiredCaps(tailStandby) {
		t.Fatal("standby not accepted")
	}
	return c, done
}

func TestTailStandbyScreenSleepQuietAndImmediateOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, p, phone := tailFixture(t)
		e.clip = newClipHub(e.ctx)
		e.clip.now = func() int64 { return 100 }
		clipConn, clipPeer := net.Pipe()
		defer clipConn.Close()
		defer clipPeer.Close()
		link := &clipLink{pin: p.Pin, conn: clipConn, tail: true, activeUntil: 5000, remote: cs.ReadText, out: make(chan cs.Frame, 4)}
		e.clip.grants[p.Pin] = cs.ShareText
		e.clip.links[p.Pin] = link

		c, done := dialTailStandby(t, e, phone, testScreen)
		if got := c.ConnectionState().NegotiatedProtocol; got != phoneDataALPN {
			t.Fatalf("negotiated %q, want %q", got, phoneDataALPN)
		}
		_, err := c.Write(standbyBytes(frameScreen, screenSleep))
		must(t, err)
		synctest.Wait()

		snap, err := e.Snapshot()
		must(t, err)
		if st := snap.States[p.Pin]; !st.Online || !st.Sleeping {
			t.Fatalf("expected sleeping online tail state, got %+v", st)
		}
		e.clip.publish(cs.Text, []byte("while sleeping"), 100)
		if len(link.out) != 0 || link.activeUntil != 0 {
			t.Fatal("sleep did not suppress Tailscale clipboard link")
		}

		// Eight hours of sleep must emit zero periodic heartbeats.
		must(t, c.SetReadDeadline(time.Now().Add(8*time.Hour)))
		var timeout net.Error
		if _, err := c.Read(make([]byte, 1)); !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatalf("unexpected sleep traffic: %v", err)
		}
		must(t, c.SetReadDeadline(time.Time{}))

		// Explicit diagnostic ping works while sleeping without waking the standby ticker.
		peer := e.d.tail(p.Pin)
		pingRes := make(chan error, 1)
		go func() {
			_, err := peer.ping(t.Context())
			pingRes <- err
		}()
		if !expectStandby(c, framePing, 0) {
			t.Fatal("missing diagnostic ping while sleeping")
		}
		_, err = c.Write(standbyBytes(framePong, 0))
		must(t, err)
		must(t, <-pingRes)
		if !peer.asleep.Load() {
			t.Fatal("diagnostic ping cleared sleep state")
		}

		// Wake resumes 30s keepalive without granting clipboard unlock lease.
		_, err = c.Write(standbyBytes(frameScreen, screenActive))
		must(t, err)
		if !expectStandby(c, frameScreenAck, screenActive) {
			t.Fatal("missing screen active echo")
		}
		synctest.Wait()
		if peer.asleep.Load() {
			t.Fatal("wake did not clear sleep state")
		}
		e.clip.publish(cs.Text, []byte("still locked"), 100)
		if len(link.out) != 0 || link.activeUntil != 0 {
			t.Fatal("screen wake bypassed clipboard unlock")
		}
		start := time.Now()
		must(t, c.SetReadDeadline(start.Add(31*time.Second)))
		if !expectStandby(c, framePing, 0) || time.Since(start) != 30*time.Second {
			t.Fatalf("keepalive did not resume at 30s: %v", time.Since(start))
		}
		must(t, c.SetReadDeadline(time.Time{}))
		_, err = c.Write(standbyBytes(framePong, 0))
		must(t, err)

		// Return to sleep and verify immediate zero-delay file offer delivery.
		_, err = c.Write(standbyBytes(frameScreen, screenSleep))
		must(t, err)
		synctest.Wait()
		acquired := make(chan *channel, 1)
		go func() {
			ch, err := peer.acquire(t.Context())
			must(t, err)
			acquired <- ch
		}()
		if !expectStandby(c, frameOffer, tailUpload) {
			t.Fatal("sleeping standby did not receive immediate offer")
		}
		_, err = c.Write(standbyBytes(frameAccept, tailUpload))
		must(t, err)
		ch := <-acquired
		ch.Close()
		c.Close()
		<-done
	})
}

func TestTailStandbyScreenCrossedWithPingAndOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, p, phone := tailFixture(t)
		peer := e.d.tail(p.Pin)

		// Case 1: screenSleep crosses with desktop heartbeat ping 0.
		c, done := dialTailStandby(t, e, phone, testScreen)
		time.Sleep(30 * time.Second)
		synctest.Wait()
		_, err := c.Write(standbyBytes(frameScreen, screenSleep))
		must(t, err)
		if !expectStandby(c, framePing, 0) {
			t.Fatal("missing crossed ping")
		}
		_, err = c.Write(standbyBytes(framePong, 0))
		must(t, err)
		synctest.Wait()
		if !peer.asleep.Load() {
			t.Fatal("crossed sleep notice lost during ping")
		}

		// Case 2: screenActive crosses with diagnostic ping 0.
		pingDone := make(chan error, 1)
		go func() {
			_, err := peer.ping(t.Context())
			pingDone <- err
		}()
		synctest.Wait()
		_, err = c.Write(standbyBytes(frameScreen, screenActive))
		must(t, err)
		if !expectStandby(c, framePing, 0) {
			t.Fatal("missing diagnostic ping")
		}
		_, err = c.Write(standbyBytes(framePong, 0))
		must(t, err)
		if !expectStandby(c, frameScreenAck, screenActive) {
			t.Fatal("missing echoed screenActive after crossed ping")
		}
		must(t, <-pingDone)
		if peer.asleep.Load() {
			t.Fatal("crossed wake notice lost during ping")
		}

		// Case 3: screenSleep + screenActive cross with desktop file offer 1.
		claimed := make(chan *channel, 1)
		go func() {
			ch, err := peer.claim(t.Context(), 1)
			must(t, err)
			claimed <- ch
		}()
		synctest.Wait()
		_, err = c.Write(append(standbyBytes(frameScreen, screenSleep), standbyBytes(frameScreen, screenActive)...))
		must(t, err)
		if !expectStandby(c, frameOffer, tailUpload) {
			t.Fatal("missing file offer")
		}
		_, err = c.Write(standbyBytes(frameAccept, tailUpload))
		must(t, err)
		ch := <-claimed
		ch.Close()
		c.Close()
		<-done
	})
}

func TestTailStandbyLegacyWithoutScreenProtocol(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, _, phone := tailFixture(t)
		c, done := dialTailStandby(t, e, phone, testMedia)
		if got := c.ConnectionState().NegotiatedProtocol; got != phoneDataALPN {
			t.Fatalf("negotiated %q, want %q", got, phoneDataALPN)
		}
		start := time.Now()
		must(t, c.SetReadDeadline(start.Add(31*time.Second)))
		if !expectStandby(c, framePing, 0) || time.Since(start) != 30*time.Second {
			t.Fatalf("legacy standby missing 30s ping: %v", time.Since(start))
		}
		_, err := c.Write(standbyBytes(framePong, 0))
		must(t, err)
		// Unexpected screen opcode on a legacy channel closes cleanly.
		_, err = c.Write(standbyBytes(frameScreen, screenSleep))
		must(t, err)
		<-done
	})
}
