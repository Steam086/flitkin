package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/skip2/go-qrcode"

	"flitkin/internal/api"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestDesktopCertificateClockSkew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		cert, _, err := generate()
		must(t, err)
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		must(t, err)
		if !leaf.NotBefore.Equal(now.Add(-24*time.Hour)) || !leaf.NotAfter.Equal(now.AddDate(10, 0, 0)) {
			t.Fatalf("unexpected validity at %s: %s to %s", now, leaf.NotBefore, leaf.NotAfter)
		}
	})
}

func TestStoreIdentityPersistence(t *testing.T) {
	root := t.TempDir()
	d, e := loadDesktop(root)
	must(t, e)
	again, e := loadDesktop(root)
	must(t, e)
	if fingerprint(d.cert.Certificate[0]) != fingerprint(again.cert.Certificate[0]) {
		t.Fatal("identity changed")
	}
	must(t, d.save(device{Pin: strings.Repeat("b", 64), Name: "new", IP: "192.168.1.6"}))
	list, e := again.devices()
	must(t, e)
	if len(list) != 1 || list[0].Pin != strings.Repeat("b", 64) {
		t.Fatal("saved device not reloaded")
	}
}

func TestCancelledAndInvalidToken(t *testing.T) {
	d, e := loadDesktop(t.TempDir())
	must(t, e)
	i, e := d.invite(&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)})
	must(t, e)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := d.pair(ctx, i, func(_ context.Context, name, code string) api.PairDecision {
			if name != "Phone" || len(code) != 6 {
				t.Error("invalid request was accepted")
			}
			return api.PairDecision{}
		})
		done <- err
	}()
	phone, _, e := generate()
	must(t, e)
	for _, valid := range []bool{false, true} {
		conn, e := tls.Dial("tcp", i.Addr().String(), &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{phone}})
		must(t, e)
		token := i.token
		name := "Phone"
		if !valid {
			token[0] ^= 1
			name = "wrong"
		}
		_, e = conn.Write(append(append(token[:], byte(len(name))), name...))
		must(t, e)
		buf := make([]byte, 6)
		_, e = io.ReadFull(conn, buf)
		if valid != (e == nil) {
			t.Fatal("incorrect token handling")
		}
		conn.Close()
	}
	if <-done == nil {
		t.Fatal("decline succeeded")
	}
	list, e := d.devices()
	must(t, e)
	if len(list) != 0 {
		t.Fatal("saved rejected device")
	}
	if c, e := net.Dial("tcp", i.Addr().String()); e == nil {
		c.Close()
		t.Fatal("invitation reused")
	}
}

func TestExpiry(t *testing.T) {
	d, e := loadDesktop(t.TempDir())
	must(t, e)
	i, e := d.invite(&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)})
	must(t, e)
	i.until = time.Now().Add(-time.Second)
	if _, err := d.pair(context.Background(), i, nil); err == nil {
		t.Fatal("accepted expired invitation")
	}
}

func TestInterop(t *testing.T) {
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("set FLITKIN_INTEROP=1 with Android SDK and a private IPv4 address")
	}
	nets := fileops.Interfaces()
	if len(nets) == 0 || nets[0].IP.To4() == nil {
		t.Fatal("need a local private IPv4 address")
	}
	root := t.TempDir()
	env := os.Environ()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	d, e := loadDesktop(filepath.Join(root, "config"))
	must(t, e)
	i, e := d.invite(nets[0])
	must(t, e)
	defer i.Close()
	dual := os.Getenv("FLITKIN_INTEROP_DUAL") == "1"
	if dual {
		i.addIPv6(fileops.PairingIPv6For(nets[0].IP))
		if i.extra == nil {
			t.Fatal("dual interop requires IPv4 and a global IPv6 on the same interface")
		}
	}
	ep, e := pairingEndpoint(i.pairListener)
	must(t, e)
	hint := make([]byte, pairPacket)
	copy(hint[4:20], "interop-nonce-01")
	id := localID(fixtureID[:32], fingerprint(d.cert.Certificate[0]))
	ep.writeReply(hint, id)
	endpoints := []pairEndpoint{ep}
	if i.extra != nil {
		second, err := pairingEndpoint(*i.extra)
		must(t, err)
		endpoints = append(endpoints, second)
	}
	ble := pairBeacon(id, bytes.Repeat([]byte{42}, 16), i.until, endpoints)
	must(t, os.WriteFile(filepath.Join(root, "ble-service"), []byte(ble.Service), 0600))
	must(t, os.WriteFile(filepath.Join(root, "ble-field"), ble.Records[pairField], 0600))
	must(t, os.WriteFile(filepath.Join(root, "pair-hint"), hint, 0600))
	qr, e := qrcode.New(i.text, qrcode.Medium)
	must(t, e)
	img := qr.Image(-8)
	f, e := os.Create(filepath.Join(root, "window.png"))
	must(t, e)
	must(t, png.Encode(f, img))
	must(t, f.Close())
	cert, _, e := generate()
	must(t, e)
	key, e := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	must(t, e)
	must(t, os.WriteFile(filepath.Join(root, "phone.key"), key, 0600))
	must(t, os.WriteFile(filepath.Join(root, "phone.der"), cert.Certificate[0], 0600))
	must(t, os.WriteFile(filepath.Join(root, "desktop.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d.cert.Certificate[0]}), 0600))
	ctx, cancel := context.WithTimeout(context.Background(), 115*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		p, err := d.pair(ctx, i, func(ctx context.Context, name, code string) api.PairDecision {
			return api.PairDecision{Allow: name == "Test phone" && os.WriteFile(filepath.Join(root, "code"), []byte(code), 0600) == nil, Trusted: true}
		})
		if err == nil && dual {
			if !net.ParseIP(p.IP).Equal(i.extra.local.IP) || !validPin(p.Discovery) || !net.ParseIP(p.IPv4).Equal(nets[0].IP) {
				err = errors.New("IPv6 did not win pairing, reverse verification and enrollment")
			}
		} else if err == nil && os.Getenv("FLITKIN_INTEROP_NEARBY") == "1" {
			err = interopNearby(ctx, d, p, root)
		} else if err == nil {
			err = interopTransfer(ctx, d, p, root)
		}
		done <- err
	}()
	cmd := exec.CommandContext(ctx, "./gradlew", "testDebugUnitTest", "--tests", "*PairingTest.interop", "--rerun")
	cmd.Dir = "../../../android"
	cmd.Env = append(env, "FLITKIN_FIXTURE="+root)
	if log, e := cmd.CombinedOutput(); e != nil {
		cancel()
		t.Fatalf("desktop %v, JVM %s %s", <-done, e, log)
	}
	must(t, <-done)
	list, e := d.devices()
	must(t, e)
	if len(list) != 1 || list[0].Pin != fingerprint(cert.Certificate[0]) {
		t.Fatal("wrong peer saved")
	}
}

func TestPairProbeRetry(t *testing.T) {
	timeout := &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}
	ready := &channel{}
	calls := 0
	got, err := pairProbe(t.Context(), func() (*channel, error) {
		calls++
		if calls < 3 {
			return nil, timeout
		}
		return ready, nil
	})
	if err != nil || got != ready || calls != 3 {
		t.Fatalf("failed to recover from dial timeout: %v (%d calls)", err, calls)
	}
	calls = 0
	_, err = pairProbe(t.Context(), func() (*channel, error) {
		calls++
		return nil, timeout
	})
	var failure *pairProbeError
	if calls != 3 || !errors.As(err, &failure) || failure.status != 2 || !errors.Is(err, timeout) ||
		err.Error() != "fk:pair.reverseTimeout" {
		t.Fatalf("unbounded or unclear timeout: %v (%d calls)", err, calls)
	}
	for _, tc := range []struct {
		cause  error
		status byte
	}{
		{errors.New("手机证书不匹配"), 5},
		{&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, 5},
		{&net.OpError{Op: "dial", Err: os.ErrPermission}, 4},
		{&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, 3},
	} {
		calls = 0
		_, err = pairProbe(t.Context(), func() (*channel, error) {
			calls++
			return nil, tc.cause
		})
		if calls != 1 || !errors.Is(err, tc.cause) || !errors.As(err, &failure) ||
			failure.status != tc.status || !strings.Contains(i18n.Display(err.Error()), "27481") || strings.Contains(err.Error(), tc.cause.Error()) {
			t.Fatalf("unexpected probe failure: %v (%d calls)", err, calls)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls = 0
	_, err = pairProbe(ctx, func() (*channel, error) {
		calls++
		cancel()
		return nil, timeout
	})
	if calls != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("retried after cancellation: %v (%d calls)", err, calls)
	}
}

func TestPairReportsFailedReverseVerification(t *testing.T) {
	ip := net.IPv4(127, 0, 0, 1)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
	if err != nil {
		t.Skip(err)
	}
	defer listener.Close()
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	i, err := d.invite(&net.IPNet{IP: ip, Mask: net.CIDRMask(8, 32)})
	must(t, err)
	defer i.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	must(t, listener.SetDeadline(deadline))
	done := make(chan error, 1)
	go func() {
		_, err := d.pair(ctx, i, func(context.Context, string, string) api.PairDecision {
			return api.PairDecision{Allow: true}
		})
		done <- err
	}()
	phone, _, err := generate()
	must(t, err)
	conn, err := tls.Dial("tcp", i.Addr().String(), &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{phone}})
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(deadline))
	_, err = conn.Write(append(i.token[:], 1, 'A'))
	must(t, err)
	var code [6]byte
	_, err = io.ReadFull(conn, code[:])
	must(t, err)
	_, err = conn.Write([]byte{1})
	must(t, err)
	probe, err := listener.Accept()
	must(t, err)
	probe.Close()
	if !replyByte(conn, 5) {
		t.Fatal("expected a negative verification receipt")
	}
	var failure *pairProbeError
	if err := <-done; !errors.As(err, &failure) || failure.status != 5 || d.paired(fingerprint(phone.Certificate[0])) {
		t.Fatal("failed verification was not terminal", err)
	}
}

func TestPairSourceCampusQR(t *testing.T) {
	for _, tc := range []struct {
		local, peer string
		qr, typed   bool
	}{
		{"2001:db8:10:3::1/64", "2001:db8:10:5::2", true, true},
		{"2001:db8:10:3::1/64", "2001:db8:11:5::2", true, false},
		{"2001:db8:11:3::1/64", "2001:db8:10:5::2", true, false},
		{"2001:db8:10:3::1/64", "2001:db8:12:5::2", false, false},
		{"2001:db8:10:3::1/64", "2001:db8:f:5::2", false, false},
		{"192.168.1.2/24", "192.168.2.1", false, false},
		{"192.168.1.2/24", "192.168.1.5", true, true},
	} {
		ip, n, err := net.ParseCIDR(tc.local)
		must(t, err)
		n.IP = ip
		peer := net.ParseIP(tc.peer)
		if pairSource(n, peer, true) != tc.qr || pairSource(n, peer, false) != tc.typed {
			t.Errorf("unexpected pairing scope for %s from %s", tc.local, tc.peer)
		}
	}
}

func TestCampusPrefixes(t *testing.T) {
	for _, tc := range []struct {
		network, peer string
		want          bool
	}{
		{"2001:db8:10:3::/64", "2001:db8:10:5::2", true},
		{"2001:db8:10:3::/64", "2001:db8:11:3::2", false},
		{"192.168.1.0/24", "192.168.2.1", false},
		{"192.168.1.0/24", "192.168.1.5", true},
	} {
		_, n, e := net.ParseCIDR(tc.network)
		must(t, e)
		if sameLAN(n, net.ParseIP(tc.peer)) != tc.want {
			t.Error(tc.peer)
		}
	}
}

func interopBatch(ctx context.Context, d *desktop, p device, root, empty string) error {
	data := make([]byte, api.ResumeMin+17)
	for i := range data {
		data[i] = byte(i % 251)
	}
	path := filepath.Join(root, "large.bin")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	b := newOutgoing(2)
	b.headers[0], _ = fileops.Metadata(filepath.Base(empty), 0)
	b.headers[1], _ = fileops.Metadata(filepath.Base(path), int64(len(data)))
	for i, src := range []string{empty, path} {
		b.index = i
		r, err := d.send(ctx, p, src, nil, nil, b)
		if err != nil {
			return err
		}
		if i == 0 && b.stream == nil || i == 1 && (!r.recovered || r.name != "confirmed.bin") {
			return errors.New("batch lease or receipt query failed")
		}
	}
	key := fmt.Sprintf("%s\x00resume.bin\x00%d", root, len(data))
	part, err := d.openPartLimit(p.Pin+"-inbox", key, int64(len(data)), 4)
	if err != nil {
		return err
	}
	_, err = part.Write(data[:checkpoint+777])
	part.Close()
	if err != nil {
		return err
	}
	c, err := d.connect(ctx, p, tailStandby)
	if err != nil {
		return err
	}
	defer c.Close()
	if !batchWire(c) {
		return errManifest
	}
	var saved int
	if err = d.acceptOffer(ctx, c, p, root, func(transfer) { saved++ }, nil); err != nil {
		return err
	}
	got, err := os.ReadFile(filepath.Join(root, "resume.bin"))
	if err != nil || !bytes.Equal(data, got) || saved != 2 {
		return errors.New("wrong reverse batch")
	}
	return nil
}

func interopTransfer(ctx context.Context, d *desktop, p device, root string) error {
	if !validPin(p.Discovery) || p.IPv6 != "2001:db8:1::2" {
		return errors.New("missing enrollment")
	}
	original := p.IP
	p.IP, p.IPv4, p.IPv6 = "192.0.2.1", "", ""
	if err := d.save(p); err != nil {
		return err
	}
	c, err := d.connect(ctx, p, phoneControl)
	if err != nil {
		return err
	}
	auto := p
	auto.Policy = "auto"
	ctrl := &controller{phone: auto, ctx: ctx, hintTarget: &c.route}
	engine := &Engine{ctx: ctx, d: d, tailIPs: []string{"100.64.0.9"}, phones: map[string]*controller{p.Pin: ctrl}}
	engine.shareAddress(ctrl)
	engine.wg.Wait()
	engine.shareAddress(ctrl)
	engine.wg.Wait()
	state, _ := engine.Snapshot()
	if !c.tailHints || !state.States[p.Pin].HintSent {
		c.Close()
		return errors.New("failed to share pinned Tailscale address")
	}
	beats := 0
	err = c.keep(ctx, 50*time.Millisecond, func() bool { beats++; return beats < 2 })
	c.Close()
	if err != nil {
		return err
	}
	if beats != 2 || d.latest(p).IP != original {
		return errors.New("rediscovery or heartbeats failed")
	}
	path := filepath.Join(root, "测试照片.bin")
	empty := filepath.Join(root, "empty", filepath.Base(path))
	if err := os.Mkdir(filepath.Dir(empty), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		return err
	}
	payload := make([]byte, 700001)
	for j := range payload {
		payload[j] = byte(j % 251)
	}
	if err := os.WriteFile(path, payload, 0600); err != nil {
		return err
	}
	if err := d.probe(ctx, p); err != nil {
		return err
	}
	batch := newOutgoing(2)
	batch.headers[0], _ = fileops.Metadata(filepath.Base(empty), 0)
	batch.headers[1], _ = fileops.Metadata(filepath.Base(path), int64(len(payload)))
	for i, data := range [][]byte{nil, payload} {
		batch.index = i
		r, err := d.recordSend(ctx, p, []string{empty, path}[i], false, nil, nil, batch)
		if err != nil {
			return err
		}
		name := []string{"测试照片.bin", "测试照片 (1).bin"}[i]
		if r.saveErr != nil || r.Status != confirmed || r.Name != name || r.Size != int64(len(data)) || r.digest != fingerprint(data) {
			return errors.New("incorrect receipt")
		}
	}
	lost, err := d.sendRecorded(ctx, p, empty, nil, nil)
	if !errors.Is(err, errReceipt) || lost.Status != uncertain || lost.saveErr != nil {
		return errors.New("lost receipt")
	}
	rows, err := d.history()
	if err != nil || len(rows) != 3 || rows[0].Status != uncertain ||
		rows[1].Status != confirmed || rows[1].Name != "测试照片 (1).bin" || rows[1].Path != path ||
		rows[2].Status != confirmed || rows[2].Size != 0 {
		return errors.New("invalid transfer history after publication or lost receipt")
	}
	if err := interopBatch(ctx, d, p, root, empty); err != nil {
		return err
	}
	var clipboard string
	d.writeClipboard = func(_ context.Context, data []byte) error { clipboard = string(data); return nil }
	p = d.latest(p)
	p.setTrust(false)
	if err := d.save(p); err != nil {
		return err
	}
	pin := p.Pin
	engine.OnOffer(func(context.Context) {
		req := d.requests.snapshot()
		if req == nil {
			return
		}
		valid := req.Pin == pin && len(req.Files) == 2 && req.Files[0].Size == 0 && req.Files[1].Size == 360000
		engine.Decide(req.ID, valid)
	})
	for i := range 3 {
		if i == 2 {
			p.setTrust(true)
			if err := d.save(p); err != nil {
				return err
			}
			if err := engine.SetClipboard(p.Pin, true); err != nil {
				return err
			}
		}
		kind := byte(tailStandby)
		if i == 1 {
			control, err := d.connect(ctx, p, phoneControl)
			if err != nil {
				return err
			}
			control.Close()
			if !control.passive || control.asleep {
				return errors.New("phone did not negotiate an awake adaptive inbox")
			}
			kind = wakeInbox
			idle, err := d.connect(ctx, p, kind)
			if err != nil {
				return err
			}
			h := &inboxHealth{adaptive: true}
			if !h.accept(idle) || !h.screen || !h.asleep {
				idle.Close()
				return errors.New("missing initial sleep state")
			}
			transitions := 0
			err = d.readOffer(ctx, idle, p, root, nil, make(chan struct{}), func() {
				if h.asleep == (transitions == 1) {
					transitions++
				}
			}, h)
			idle.Close()
			if err == nil || transitions != 2 || !h.asleep {
				return errors.New("screen transitions failed")
			}
		}
		c, err := d.connect(ctx, p, kind)
		if err != nil {
			return err
		}
		var result transfer
		if i == 0 {
			err = d.acceptOffer(ctx, c, p, root, func(r transfer) { result = r }, nil)
		} else if i == 1 {
			focus := make(chan struct{}, 1)
			focus <- struct{}{}
			verified := false
			err = d.readOffer(ctx, c, p, root, func(r transfer) { result = r }, focus, func() { verified = true }, &inboxHealth{adaptive: true})
			if err == nil && !verified {
				err = errors.New("focus check did not complete before reverse transfer")
			}
		} else {
			err = d.quietOffer(ctx, c, p, root, func(r transfer) { result = r })
		}
		c.Close()
		if err != nil {
			return err
		}
		if i == 2 {
			if clipboard != "  剪贴板 🌙\r\n第二行  " || result.Path != "" {
				return errors.New("incorrect LAN clipboard delivery")
			}
			continue
		}
		data, e := os.ReadFile(result.Path)
		if e != nil || result.saveErr != nil || result.Direction != received || result.Pin != p.Pin || result.Name != []string{"来自手机.txt", "来自手机 (1).txt"}[i] || string(data) != strings.Repeat("手机", i*60000) {
			return errors.New("incorrect reverse file or history")
		}
	}
	if err := engine.GrantFolder(pin, api.FolderGrant{Path: filepath.Dir(empty), Name: "手机共享"}); err != nil {
		return err
	}
	for range 3 {
		c, err := d.connect(ctx, p, tailStandby)
		if err != nil {
			return err
		}
		err = d.quietOffer(ctx, c, p, root, nil)
		c.Close()
		if err != nil {
			return err
		}
	}
	ctrl.phone = d.latest(p)
	var file api.FolderItem
	for step := range 7 {
		if err := interopBrowse(ctx, engine, p.Pin, "fk:route.lan", root, step, &file); err != nil {
			return err
		}
	}
	matches, err := engine.Remote(ctx, p.Pin, api.RemoteRequest{Op: "search", Query: ".PDF", Paths: []string{"/"}})
	if err != nil {
		return err
	}
	if len(matches.Matches) != 1 || matches.Matches[0].Path != "/文档/资料/手机共享.pdf" {
		return errors.New("unexpected Android search result")
	}
	id, err := engine.SubmitBatch(p.Pin, api.Batch{Kind: api.Download, Recursive: true, GrantID: matches.Matches[0].GrantID, Remote: []string{"/文档"}})
	if err != nil {
		return err
	}
	engine.wg.Wait()
	job, err := engine.Job(id, 0)
	if err != nil {
		return err
	}
	if !job.Done || job.Error != "" || len(job.Results) != 1 || job.Results[0].Status != confirmed {
		return fmt.Errorf("Android tree download: %+v", job)
	}
	saved, err := os.ReadFile(filepath.Join(root, "Downloads", "FlitKin", "文档", "资料", "手机共享.pdf"))
	if err != nil || string(saved) != "%PDF-1.7\nphone" {
		return errors.New("wrong Android tree contents")
	}
	return interopNearby(ctx, d, p, root)
}

func interopBrowse(ctx context.Context, e *Engine, pin, via, root string, step int, file *api.FolderItem) error {
	var q api.BrowseRequest
	if step == 1 {
		q.Parent = "root"
	} else if step == 4 {
		q.Parent, q.Mkdir = "root", "新目录"
	} else if step == 5 {
		q.Parent, q.Upload = "root", filepath.Join(root, "resume-up.bin")
		if err := os.WriteFile(q.Upload, bytes.Repeat([]byte{17}, api.ResumeMin), 0600); err != nil {
			return err
		}
	} else if step == 6 {
		q.File = &api.FolderItem{ID: "large", Name: "resume-down.bin", Size: api.ResumeMin, Modified: 12}
		q.Resume = true
		key := fmt.Sprintf("12\x00%s\x00%d", q.File.Name, q.File.Size)
		part, err := e.d.openPart(pin+"-get", key, q.File.Size)
		if err != nil {
			return err
		}
		_, err = part.Write(bytes.Repeat([]byte{33}, 765432))
		part.Close()
		if err != nil {
			return err
		}
	} else if step >= 2 {
		q.File = file
		q.Preview = step == 2
	}
	page, err := e.Browse(ctx, pin, q)
	if err != nil {
		return err
	}
	if page.Route != via {
		return errors.New("incorrect folder route")
	}
	switch step {
	case 0:
		if len(page.Items) != 1 || page.Items[0].Name != "文档" || page.Items[0].Size != -1 {
			return errors.New("incorrect phone root")
		}
	case 1:
		if len(page.Items) != 1 || page.Items[0].Name != "手机共享.pdf" {
			return errors.New("incorrect phone file")
		}
		*file = page.Items[0]
	case 2:
		if string(page.Preview) != "%PDF-1.7\nphone" {
			return errors.New("incorrect phone preview")
		}
	case 3:
		b, err := os.ReadFile(filepath.Join(root, "Downloads", "FlitKin", file.Name))
		if err != nil || string(b) != "%PDF-1.7\nphone" {
			return errors.New("incorrect phone download")
		}
	case 4, 5:
		if page.Saved == "" {
			return errors.New("missing write receipt")
		}
	case 6:
		contents, err := os.ReadFile(page.LocalPath)
		if err != nil || !bytes.Equal(contents, bytes.Repeat([]byte{33}, api.ResumeMin)) {
			return errors.New("bad resumed download")
		}
	}
	return nil
}

func TestPairApprovalRecheckedAtCommit(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	p := device{Pin: strings.Repeat("a", 64), Name: "phone", IP: "10.0.0.1"}
	saved := p
	saved.Policy, saved.Clipboard, saved.Name = "tail", true, "local"
	must(t, d.save(saved))
	updated, err := d.saveConfirmed(t.Context(), p, true)
	must(t, err)
	if updated != saved {
		t.Fatal("QR refresh changed local preferences")
	}
	manual := p
	manual.Port = 23456
	if _, err := d.saveConfirmed(t.Context(), manual, true); err == nil {
		t.Fatal("allowed a different pairing type")
	}
	must(t, d.forget(p.Pin))
	if _, err := d.saveConfirmed(t.Context(), p, true); err == nil || d.paired(p.Pin) {
		t.Fatal("stale approval restored a revoked pairing")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.saveConfirmed(ctx, p, false); err == nil || d.paired(p.Pin) {
		t.Fatal("saved canceled pairing")
	}
	if _, err := d.saveConfirmed(t.Context(), p, false); err != nil || d.latest(p) != p {
		t.Fatal("fresh approval did not start with ordinary access")
	}
}

func TestPairSkipsIncompleteHello(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	i, err := d.invite(&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)})
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	peer, _, err := generate()
	must(t, err)
	waiting, err := net.Dial("tcp", i.Addr().String())
	must(t, err)
	defer waiting.Close()
	done := make(chan error, 1)
	prompts := 0
	go func() {
		_, err := d.pair(ctx, i, func(context.Context, string, string) api.PairDecision {
			prompts++
			return api.PairDecision{}
		})
		done <- err
	}()
	c, err := tls.Dial("tcp", i.Addr().String(), &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{peer}})
	must(t, err)
	defer c.Close()
	_, err = c.Write(append(i.token[:], 1, 'A'))
	must(t, err)
	if err := <-done; err == nil || ctx.Err() != nil || prompts != 1 {
		t.Fatal("stalled socket blocked or duplicated confirmation", err)
	}
}

func TestDualInvitationHasOneClaimAndTwoListeners(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	i, err := d.invite(&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)})
	must(t, err)
	defer i.Close()
	single := i.text
	i.addIPv6(nil)
	if i.text != single || i.extra != nil {
		t.Fatal("no IPv6 should leave an FK3 invitation")
	}
	i.addIPv6(&net.IPNet{IP: net.IPv6loopback, Mask: net.CIDRMask(128, 128)})
	if i.extra == nil {
		t.Skip("IPv6 loopback unavailable")
	}
	want := fmt.Sprintf("FK4|%s|::1|%d", strings.TrimPrefix(single, "FK3|"), i.extra.Addr().(*net.TCPAddr).Port)
	if i.text != want {
		t.Fatal("dual invitation did not preserve shared identity, token and deadline")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	done := make(chan error, 1)
	prompts := 0
	go func() {
		_, err := d.pair(ctx, i, func(_ context.Context, name, code string) api.PairDecision {
			prompts++
			if name != "B" || len(code) != 6 {
				t.Error("unexpected claimant")
			}
			return api.PairDecision{}
		})
		done <- err
	}()
	phone, _, err := generate()
	must(t, err)
	dial := func(addr net.Addr, protocols ...string) *tls.Conn {
		c, err := tls.DialWithDialer(&net.Dialer{Deadline: deadline}, "tcp", addr.String(), &tls.Config{
			InsecureSkipVerify: true, Certificates: []tls.Certificate{phone}, NextProtos: protocols,
		})
		must(t, err)
		must(t, c.SetDeadline(deadline))
		return c
	}
	for range 5 {
		c := dial(i.extra.Addr(), phoneALPN)
		_, err := c.Write(append(i.token[:], 1, 'X'))
		must(t, err)
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("manual join accepted on QR-only endpoint")
		}
		c.Close()
	}
	stalled := dial(i.Addr())
	defer stalled.Close()
	v6 := dial(i.extra.Addr())
	defer v6.Close()
	_, err = v6.Write(append(i.token[:], 1, 'B'))
	must(t, err)
	var code [6]byte
	_, err = io.ReadFull(v6, code[:])
	must(t, err)
	if err := <-done; !errors.Is(err, errPairCanceled) || ctx.Err() != nil || prompts != 1 {
		t.Fatal("stalled primary blocked or duplicated approval", err, prompts)
	}
	if _, err := stalled.Read(code[:]); err == nil {
		t.Fatal("losing socket retained")
	}
	for _, addr := range []net.Addr{i.Addr(), i.extra.Addr()} {
		if c, err := net.DialTimeout("tcp", addr.String(), time.Second); err == nil {
			c.Close()
			t.Fatal("listener remained open after claim")
		}
	}
}
