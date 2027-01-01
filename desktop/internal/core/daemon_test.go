package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/ipc"
)

func TestInteropDaemon(t *testing.T) {
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("requires a LAN IPv4 and port 27481")
	}
	t.Run("wake", func(t *testing.T) { interopDaemon(t, false) })
	t.Run("focus", func(t *testing.T) { interopDaemon(t, true) })
}

func interopDaemon(t *testing.T, focus bool) {
	nets := files.Interfaces()
	if len(nets) == 0 || nets[0].IP.To4() == nil {
		t.Skip("no local IPv4")
	}
	ip := nets[0].IP.To4()
	root, err := os.MkdirTemp("", "ll-")
	must(t, err)
	defer os.RemoveAll(root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	config := filepath.Join(root, "config")
	d, err := loadDesktop(config)
	must(t, err)
	phone, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(phone.Certificate[0]), Name: "Test phone", IP: ip.String(), Discovery: strings.Repeat("ab", 32)}
	must(t, d.save(p))
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
	must(t, err)
	defer listener.Close()
	accept := func(kind byte) net.Conn {
		t.Helper()
		listener.SetDeadline(time.Now().Add(10 * time.Second))
		conn, err := listener.AcceptTCP()
		must(t, err)
		t.Cleanup(func() { conn.Close() })
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		c := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{phone}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
		if !testOpen(c, kind, 0) || fingerprint(c.ConnectionState().PeerCertificates[0].Raw) != fingerprint(d.cert.Certificate[0]) {
			t.Fatal("wrong client or kind", kind)
		}
		return c
	}
	write := func(c net.Conn, data []byte) { t.Helper(); _, err := c.Write(data); must(t, err) }
	ctx, stop := context.WithCancel(t.Context())
	l, err := ipc.Listen(config)
	must(t, err)
	defer l.Close()
	engine, err := Start(ctx, config, root)
	must(t, err)
	defer engine.Close()
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, engine) }()
	defer func() { stop(); must(t, <-done) }()
	control := accept(phoneControl)
	write(control, statusBytes(ip, statePassive))
	enroll := accept(computerEnroll)
	write(enroll, append(bytes.Repeat([]byte{0xab}, 32), make([]byte, 16)...))
	inbox := accept(wakeInbox)
	write(inbox, standbyBytes(framePing, 0))
	if !expectStandby(inbox, framePong, 0) {
		t.Fatal("missing wake reply")
	}
	data := []byte("sent before GUI")
	sum := sha256.Sum256(data)
	upload := func(c net.Conn, name string) {
		t.Helper()
		write(c, standbyBytes(frameOffer, tailUpload))
		if !expectStandby(c, frameAccept, tailUpload) {
			t.Fatal("background receiver missing")
		}
		header, err := files.Metadata(name, int64(len(data)))
		must(t, err)
		write(c, fileOffer(header))
		if !accepted(c) {
			t.Fatal("offer rejected")
		}
		write(c, append(data, sum[:]...))
		if !accepted(c) {
			t.Fatal("receipt missing")
		}
	}
	upload(inbox, "received.txt")
	ready := accept(wakeInbox)
	first, err := ipc.New(config)
	must(t, err)
	state, err := first.Snapshot()
	must(t, err)
	raw, _ := json.Marshal(state)
	if bytes.Contains(raw, []byte(p.Discovery)) || len(state.Devices) != 1 || !state.States[p.Pin].Standby || state.Received == nil {
		t.Fatal("unsafe or incomplete snapshot")
	}
	b, err := os.ReadFile(filepath.Join(root, "Downloads", "FlitKin", "received.txt"))
	must(t, err)
	if !bytes.Equal(b, data) {
		t.Fatal("wrong download")
	}
	if focus {
		engine.mu.Lock()
		engine.phones[p.Pin].focus <- struct{}{}
		engine.mu.Unlock()
		if !expectStandby(ready, framePing, 0) {
			t.Fatal("focus did not reach the existing authenticated inbox")
		}
		control = accept(phoneControl)
		state, err = first.Snapshot()
		must(t, err)
		if got := state.States[p.Pin]; got.Online || !got.Offline || got.Standby {
			t.Fatal("dead standby did not go offline before the automatic redial")
		}
		write(control, statusBytes(ip, statePassive))
		write(accept(computerEnroll), append(bytes.Repeat([]byte{0xab}, 32), make([]byte, 16)...))
		ready = accept(wakeInbox)
		write(ready, standbyBytes(framePing, 0))
		if !expectStandby(ready, framePong, 0) {
			t.Fatal("automatic cache reconnect did not establish a new inbox")
		}
		state, err = first.Snapshot()
		must(t, err)
		if got := state.States[p.Pin]; !got.Online || !got.Standby || got.LANPeer != p.IP {
			t.Fatal("verified standby missing after reconnect")
		}
		blocked, release := make(chan struct{}), make(chan struct{})
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}()
		engine.d.preparation.mu.Lock()
		engine.d.preparation.openRoot = func(path string) (*os.Root, error) {
			select {
			case <-release:
			default:
				close(blocked)
				<-release
			}
			return os.OpenRoot(path)
		}
		engine.d.preparation.mu.Unlock()
		write(ready, standbyBytes(frameOffer, tailUpload))
		if !expectStandby(ready, frameAccept, tailUpload) {
			t.Fatal("standby did not accept the offer")
		}
		header, err := files.Metadata("blocked.txt", 1)
		must(t, err)
		write(ready, fileOffer(header))
		select {
		case <-blocked:
		case <-time.After(2 * time.Second):
			t.Fatal("missing directory access")
		}
		engine.mu.Lock()
		ctrl := engine.phones[p.Pin]
		engine.mu.Unlock()
		ctrl.refreshLAN <- struct{}{}
		control = accept(phoneControl)
		state, err = first.Snapshot()
		must(t, err)
		if state.States[p.Pin].Online || state.Receiving != nil {
			t.Fatal("stale online or receiving state survived refresh")
		}
		write(control, statusBytes(ip, statePassive))
		write(accept(computerEnroll), append(bytes.Repeat([]byte{0xab}, 32), make([]byte, 16)...))
		ready = accept(wakeInbox)
		write(ready, standbyBytes(framePing, 0))
		if !expectStandby(ready, framePong, 0) {
			t.Fatal("new standby not usable with permission still pending")
		}
		must(t, first.Reconnect(p.Pin))
		if !expectStandby(ready, framePing, 0) {
			t.Fatal("manual retry did not check the standby")
		}
		write(ready, standbyBytes(framePong, 0))
		close(release)
	}
	const renamed = "工作手机"
	must(t, first.Rename(p.Pin, renamed))
	upload(ready, "second.txt")
	ready = accept(wakeInbox)
	state, err = first.Snapshot()
	must(t, err)
	if state.Devices[0].Name != renamed || state.Received.Peer != renamed {
		t.Fatal("rename missing from the device list or established inbox")
	}
	checked := make(chan error, 1)
	go func() { checked <- first.Probe(ctx, p.Pin) }()
	write(accept(0), ip)
	write(accept(computerEnroll), append(bytes.Repeat([]byte{0xab}, 32), make([]byte, 16)...))
	must(t, <-checked)
	probing, drop := context.WithCancel(ctx)
	go func() { checked <- first.Probe(probing, p.Pin) }()
	pending := accept(0)
	drop()
	if <-checked == nil {
		t.Fatal("canceled probe succeeded")
	}
	if _, err := pending.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Fatal("abandoned probe still connected")
	}
	var inputs []api.File
	for _, name := range []string{"first.zip", "second.zip"} {
		path := filepath.Join(root, name)
		must(t, os.WriteFile(path, data, 0600))
		inputs = append(inputs, api.File{Path: path, Temporary: true})
	}
	id, err := first.Submit(p.Pin, inputs, false)
	must(t, err)
	first = nil
	for _, f := range inputs {
		must(t, os.Remove(f.Path))
	}
	var approvals requests
	for index, f := range inputs {
		c := accept(tailUpload)
		hdr, err := readOfferKind(c)
		must(t, err)
		m, err := readManifest(c, hdr)
		must(t, err)
		if m.index != index || m.count != 2 || approvals.authorize(ctx, p, m) != 1 || m.items[index].Name != filepath.Base(f.Path) || m.items[index].Size != int64(len(data)) {
			t.Fatal("changed metadata")
		}
		approvals.advance(ctx, p, m)
		write(c, []byte{1})
		input := make([]byte, len(data)+32)
		_, err = io.ReadFull(c, input)
		must(t, err)
		if !bytes.Equal(input, append(data, sum[:]...)) {
			t.Fatal("changed upload")
		}
		name := filepath.Base(f.Path)
		ack := binary.BigEndian.AppendUint16(append([]byte{1}, sum[:]...), uint16(len(name)))
		write(c, append(ack, name...))
	}
	next, err := ipc.New(config)
	must(t, err)
	deadline := time.Now().Add(3 * time.Second)
	for {
		j, err := next.Job(id, 0)
		must(t, err)
		if j.Done {
			if j.Error != "" || len(j.Results) != 2 || j.Results[1].Status != api.Confirmed {
				t.Fatal("incorrect batch result", j.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job never finished")
		}
		time.Sleep(time.Millisecond)
	}
	rows, err := next.History()
	must(t, err)
	if len(rows) != 4 || rows[3].Peer != p.Name {
		t.Fatal("missing or rewritten history")
	}
	for _, row := range rows[:3] {
		if row.Peer != renamed || row.Pin != p.Pin {
			t.Fatal("transfer used the wrong device name or identity")
		}
	}
	removed, err := next.Delete([]string{rows[0].ID, "../" + p.Pin + ".json"})
	must(t, err)
	if len(removed) != 1 || !d.paired(p.Pin) {
		t.Fatal("unsafe deletion")
	}
	path := filepath.Join(root, "cancel.txt")
	must(t, os.WriteFile(path, data, 0600))
	id, err = next.SubmitBatch(p.Pin, api.Batch{Kind: api.Send, Files: []api.File{{Path: path}, {Path: path}, {Path: path}}})
	must(t, err)
	deadline = time.Now().Add(5 * time.Second)
	for i := range 2 {
		c := accept(tailUpload)
		h, err := readOfferKind(c)
		must(t, err)
		m, err := readManifest(c, h)
		must(t, err)
		if m.index != i {
			t.Fatal(m.index)
		}
		write(c, []byte{1})
		_, err = io.CopyN(io.Discard, c, int64(len(data)+32))
		must(t, err)
		if i == 0 {
			name := "重名 (1).txt"
			write(c, append(binary.BigEndian.AppendUint16(append([]byte{1}, sum[:]...), uint16(len(name))), name...))
		}
		c.Close()
	}
	for {
		j, err := next.Job(id, 0)
		must(t, err)
		if j.Done {
			if j.ErrorCode != "RECEIPT_UNCERTAIN" || len(j.Results) != 2 || j.Results[0].Name != "重名 (1).txt" || j.Results[1].Status != api.Uncertain || j.Count != 3 {
				t.Fatal(j)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("receipt timeout")
		}
		time.Sleep(time.Millisecond)
	}
	id, err = next.Submit(p.Pin, []api.File{{Path: path}}, true)
	must(t, err)
	probe := accept(tailUpload)
	offer, err := readOfferKind(probe)
	must(t, err)
	_, err = readManifest(probe, offer)
	must(t, err)
	if err := next.Cancel("wrong"); err == nil {
		t.Fatal("wrong ID stopped batch")
	}
	must(t, next.Cancel(id))
	if _, err := probe.Read(make([]byte, 1)); err == nil {
		t.Fatal("canceled probe did not stop")
	}
	must(t, next.Forget(p.Pin))
	if err := next.Probe(ctx, p.Pin); err == nil {
		t.Fatal("probed a revoked phone")
	}
	if _, err = next.Submit(p.Pin, []api.File{{Path: path}}, false); err == nil {
		t.Fatal("sent to revoked phone")
	}
	// A queued send can leave a health check in flight before revocation.
	f, err := readStandby(ready)
	if err == nil && f.typ == framePing {
		_, err = readStandby(ready)
	}
	if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
		t.Fatal("revoked inbox still active", err)
	}
}

func TestInteropCLIPhoneReturn(t *testing.T) {
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("requires a LAN IPv4 and port 27481")
	}
	nets := files.Interfaces()
	if len(nets) == 0 || nets[0].IP.To4() == nil {
		t.Skip("no LAN IPv4")
	}
	ip := nets[0].IP.To4()
	// The macOS temp directory plus the config path can exceed sun_path.
	parent := ""
	if runtime.GOOS == "darwin" {
		parent = "/tmp"
	}
	root, err := os.MkdirTemp(parent, "ll-")
	must(t, err)
	defer os.RemoveAll(root)
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "AppData"} {
		t.Setenv(key, root)
	}
	config, err := ipc.ConfigDir()
	must(t, err)
	if !strings.HasPrefix(config, root+string(filepath.Separator)) {
		t.Fatal("non-isolated config path")
	}
	d, err := loadDesktop(config)
	must(t, err)
	phone, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(phone.Certificate[0]), Name: "phone", IP: ip.String(), Discovery: strings.Repeat("ab", 32)}
	must(t, d.save(p))
	ctx, stop := context.WithTimeout(t.Context(), 18*time.Second)
	defer stop()
	e, c := nearbyFixture(ctx, d, p)
	defer e.Close()
	l, err := ipc.Listen(config)
	must(t, err)
	defer l.Close()
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, e) }()
	defer func() { stop(); must(t, <-done) }()

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
	must(t, err)
	defer listener.Close()
	accept := func() net.Conn {
		t.Helper()
		must(t, listener.SetDeadline(time.Now().Add(2*time.Second)))
		conn, err := listener.AcceptTCP()
		must(t, err)
		t.Cleanup(func() { conn.Close() })
		must(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
		return conn
	}
	kind := func(want byte) *tls.Conn {
		t.Helper()
		conn := tls.Server(accept(), &tls.Config{Certificates: []tls.Certificate{phone}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
		f, err := readFrame(conn)
		must(t, err)
		if f.typ != frameOpen || f.wake != (want == wakeInbox) || (!f.wake && f.code != want) || fingerprint(conn.ConnectionState().PeerCertificates[0].Raw) != fingerprint(d.cert.Certificate[0]) {
			t.Fatal("wrong client or kind", f)
		}
		if f.code != tailUpload {
			_, err = conn.Write(controlFrame{typ: frameReady, caps: requiredCaps(f.code)}.encode())
			must(t, err)
		}
		return conn
	}

	payload := []byte("only once")
	sum := sha256.Sum256(payload)
	const name = "test.apk"
	path := filepath.Join(root, name)
	must(t, os.WriteFile(path, payload, 0600))
	out := cliResult(t, ctx, "WAIT_TIMEOUT", "send", "phone", path, "--wait-online", "--timeout", "100ms")
	id := out["job_id"].(string)
	if out["status"] != "waiting" || out["remaining_seconds"].(float64) < 110 {
		t.Fatal("lost wait state")
	}
	stale := accept()
	defer stale.Close()
	verified := make(chan bool, 1)
	go func() {
		ok, _ := e.verifyMobileNotice(ctx, lanPeer{ctrl: c, p: p}, route{ip, ip}, time.Now(), false)
		verified <- ok
	}()
	reply := kind(phoneCallback)
	_, err = reply.Write(ip)
	must(t, err)
	if !<-verified {
		t.Fatal("callback not verified")
	}
	since := time.Now()
	conn := kind(tailUpload)
	if time.Since(since) > time.Second {
		t.Fatal("job waited on stale dial or timer")
	}
	_, err = conn.Write(controlFrame{typ: frameReady, caps: capTypedOffer}.encode())
	must(t, err)
	hdr, err := readOfferKind(conn)
	must(t, err)
	m, err := readManifest(conn, hdr)
	must(t, err)
	if m.count != 1 || m.items[0].Name != name {
		t.Fatal("unexpected offer")
	}
	_, err = conn.Write([]byte{1})
	must(t, err)
	data := make([]byte, len(payload)+len(sum))
	_, err = io.ReadFull(conn, data)
	must(t, err)
	if !bytes.Equal(data, append(payload, sum[:]...)) {
		t.Fatal("changed payload")
	}
	_, err = conn.Write(append(binary.BigEndian.AppendUint16(append([]byte{1}, sum[:]...), uint16(len(name))), name...))
	must(t, err)
	out = cliResult(t, ctx, "", "job", "wait", id)
	if out["status"] != "confirmed" || out["connect_attempts"] != float64(2) || out["remaining_seconds"] != nil || out["connect_issue"] != nil {
		t.Fatal("missing receipt or stale recovery state", out["status"], out["connect_attempts"])
	}
	out = cliResult(t, ctx, "", "send", "phone", path, "--detach")
	id = out["job_id"].(string)
	refused := kind(tailUpload)
	_, err = refused.Write(controlFrame{typ: frameError, code: 1}.encode())
	must(t, err)
	out = cliResult(t, ctx, "TRANSFER_FAILED", "job", "wait", id)
	if out["status"] != "failed" || out["connect_attempts"] != float64(1) {
		t.Fatal("retried after a refusal")
	}

	start := time.Now()
	out = cliResult(t, ctx, "", "send", "phone", path, "--detach")
	id = out["job_id"].(string)
	silent := accept()
	defer silent.Close()
	out = cliResult(t, ctx, "", "job", "status", id)
	if out["status"] != "waiting" || out["remaining_seconds"].(float64) > quickConnectWindow.Seconds() {
		t.Fatal("ordinary send entered a long queue")
	}
	out = cliResult(t, ctx, "OFFLINE_TIMEOUT", "job", "wait", id)
	elapsed := time.Since(start)
	if elapsed < quickConnectWindow || elapsed > quickConnectWindow+time.Second ||
		out["connect_issue"] != "timeout" || out["remaining_seconds"] != nil ||
		out["files"].([]any)[0].(map[string]any)["status"] != "not_started" {
		t.Fatal("incorrect terminal status", elapsed, out["status"], out["connect_issue"])
	}
}

func TestInteropSleepingStandbyMonitorRecovery(t *testing.T) {
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("requires a LAN IPv4 and port 27481")
	}
	ip := net.ParseIP(manualTestIP(t)).To4()
	if !ip.IsPrivate() {
		t.Skip("requires private IPv4")
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
	must(t, err)
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	cert, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(cert.Certificate[0]), IP: ip.String(), Discovery: strings.Repeat("ab", 32)}
	must(t, d.save(p))
	e, _ := nearbyFixture(ctx, d, p)
	defer e.Close()
	beacon := make(chan context.Context, 1)
	e.broadcast = func(ctx context.Context, _ api.Nearby) error {
		beacon <- ctx
		<-ctx.Done()
		return ctx.Err()
	}
	e.mu.Lock()
	e.monitor(p)
	ctrl := e.phones[p.Pin]
	e.mu.Unlock()
	deadline, _ := ctx.Deadline()
	must(t, listener.SetDeadline(deadline))
	accept := func(kind byte) *tls.Conn {
		t.Helper()
		raw, err := listener.AcceptTCP()
		must(t, err)
		t.Cleanup(func() { raw.Close() })
		must(t, raw.SetDeadline(deadline))
		conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
		f, err := readFrame(conn)
		must(t, err)
		if f.typ != frameOpen || f.wake != (kind == wakeInbox) || (!f.wake && f.code != kind) || fingerprint(conn.ConnectionState().PeerCertificates[0].Raw) != fingerprint(d.cert.Certificate[0]) {
			t.Fatal("wrong client or kind", f)
		}
		if f.code != tailUpload {
			_, err = conn.Write(controlFrame{typ: frameReady, caps: f.caps&capScreen | requiredCaps(f.code)}.encode())
			must(t, err)
		}
		return conn
	}
	write := func(c net.Conn, data []byte) { t.Helper(); _, err := c.Write(data); must(t, err) }
	open := func(screen byte) net.Conn {
		t.Helper()
		write(accept(phoneControl), statusBytes(ip, statePassive))
		write(accept(computerEnroll), append(bytes.Repeat([]byte{0xab}, 32), make([]byte, 16)...))
		inbox := accept(wakeInbox)
		write(inbox, standbyBytes(frameScreen, screen))
		return inbox
	}
	state := func() api.Presence {
		s, err := e.Snapshot()
		must(t, err)
		return s.States[p.Pin]
	}
	inbox := open(screenSleep)
	waitComputer(t, ctx, func() bool { return state().Sleeping })
	last := state().At
	path := filepath.Join(t.TempDir(), "test.txt")
	must(t, os.WriteFile(path, []byte("only once"), 0600))
	files := []api.File{{Path: path}}
	id, err := e.Submit(p.Pin, files, true)
	must(t, err)
	if !expectStandby(inbox, framePing, 0) {
		t.Fatal("send skipped the standby")
	}
	waitComputer(t, ctx, func() bool {
		j, err := e.Job(id, 0)
		must(t, err)
		return j.ConnectAttempts != 0
	})
	write(inbox, pollResponse(true))
	waitComputer(t, ctx, func() bool { return state().At.After(last) })
	write(accept(tailUpload), controlFrame{typ: frameError, code: 1}.encode())
	waitComputer(t, ctx, func() bool {
		j, err := e.Job(id, 0)
		must(t, err)
		if j.Done && (j.ConnectAttempts != 1 || j.Error == "" || j.Started) {
			t.Fatal("standby pong interrupted a healthy dial or retried a refused offer")
		}
		return j.Done
	})
	if !state().Sleeping || !ctrl.lease.paused() || len(beacon) != 0 {
		t.Fatal("verified sleeping phone did not return to quiet standby")
	}

	id, err = e.Submit(p.Pin, files, true)
	must(t, err)
	if !expectStandby(inbox, framePing, 0) {
		t.Fatal("send trusted the previous sleep report")
	}
	// Leave standby half-open and fail the first data dial before TLS.
	first, err := listener.AcceptTCP()
	must(t, err)
	first.Close()
	select {
	case ticket := <-beacon:
		if st := state(); st.Online || st.Parked || !st.Offline || st.Sleeping {
			t.Fatal("dead standby still reported as available or parked")
		}
		j, err := e.Job(id, 0)
		must(t, err)
		if !j.Waiting || j.Started || len(j.Results) != 0 {
			t.Fatal("sent before a file connection was verified")
		}
		dir := t.TempDir()
		must(t, d.receive(ctx, &channel{Conn: accept(tailUpload), op: tailUpload, selected: capTypedOffer}, p, dir, nil))
		select {
		case <-ticket.Done():
		case <-ctx.Done():
			t.Fatal("send did not stop its beacon")
		}
		waitComputer(t, ctx, func() bool {
			j, err = e.Job(id, 0)
			must(t, err)
			return j.Done
		})
		if j.Error != "" || j.ConnectAttempts < 2 || len(j.Results) != 1 || j.Results[0].Status != confirmed || j.Waiting {
			t.Fatal("the original job did not finish with one receipt", j.ErrorCode)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("lost sleeping connection did not trigger recovery")
	}
	open(screenActive)
	waitComputer(t, ctx, func() bool { return state().Online })
	if st := state(); st.Sleeping || st.Parked || !st.Standby || st.Offline {
		t.Fatal("new standby did not replace stale status")
	}
}
