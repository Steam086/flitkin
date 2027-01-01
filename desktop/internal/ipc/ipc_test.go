package ipc

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/share"
)

type fixture struct {
	api.Service
	canceled      chan struct{}
	stoppedNearby chan struct{}
	nearbyReply   chan []byte
}

func (f fixture) Rediscover(ctx context.Context, pin string, show func(api.Nearby)) (api.Device, error) {
	n := api.Nearby{Until: time.Now().Add(15 * time.Second)}
	if pin != "" {
		n.Code = "FKR1|test"
		show(n)
		return api.Device{Pin: pin}, nil
	}
	n.Service = "beacon"
	if f.nearbyReply != nil {
		n.ReplyID = "reply"
		n.Reply = func(data []byte) { f.nearbyReply <- data }
	}
	n.Records = map[string][]byte{"test": {0, 255}}
	show(n)
	<-ctx.Done()
	close(f.stoppedNearby)
	return api.Device{}, ctx.Err()
}

func (f fixture) Diagnose(ctx context.Context, pin string, tail bool) (api.Diagnostic, error) {
	if pin != "test" || !tail {
		return api.Diagnostic{}, context.Canceled
	}
	return api.Diagnostic{PhoneNode: "android", Micros: 1250}, nil
}

func (f fixture) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{Devices: []api.Device{{Pin: "test", Name: "fixture"}}}, nil
}

var folder = api.FolderGrant{ID: "shared", Name: "测试", Path: "/fixture/资料", Tail: true, Until: 123}

func (f fixture) Folders(pin string) ([]api.FolderGrant, error) {
	if pin != "test" {
		return nil, context.Canceled
	}
	return []api.FolderGrant{folder}, nil
}
func (f fixture) GrantFolder(pin string, g api.FolderGrant) error {
	if pin != "test" || g != folder {
		return context.Canceled
	}
	return nil
}
func (f fixture) UpdateFolder(pin string, before, after api.FolderGrant) error {
	want := folder
	want.Access, want.Frozen, want.Tail = api.DropOnly, true, false
	if pin != "test" || before != folder || after != want {
		return context.Canceled
	}
	return nil
}
func (f fixture) RevokeFolder(pin, id string) error {
	if pin != "test" || id != folder.ID {
		return context.Canceled
	}
	return nil
}
func (f fixture) SetClipboard(pin string, allow bool) error {
	if pin != "test" || !allow {
		return context.Canceled
	}
	return nil
}

func (f fixture) SetImageClipboard(pin string, allow bool) error {
	if pin != "phone" || !allow {
		return context.Canceled
	}
	return nil
}

func (f fixture) SetDeviceDisplay(pin, name string, icon api.DeviceIcon) error {
	if icon != api.IconLinux {
		return context.Canceled
	}
	return f.Rename(pin, name)
}

func (f fixture) Rename(pin, name string) error {
	if pin != "test" || name != "测试手机 📱" {
		return context.Canceled
	}
	return nil
}

func (f fixture) Pair(ctx context.Context, req api.PairRequest, show func(api.Invite), confirm api.ConfirmPair) (api.Device, error) {
	inv := api.Invite{Text: "fixture", Dual: req.Dual, Until: time.Now().Add(2 * time.Second)}
	if req.Bluetooth {
		inv.Beacon = &api.Nearby{Service: "test", Records: map[string][]byte{"field": {1, 2}}}
	}
	show(inv)
	inv.Beacon = nil
	if req.PhoneRequests != nil {
		inv.Candidates = []api.PairCandidate{{ID: "phone-one", Phone: netip.MustParseAddr("192.168.1.6")}}
		show(inv)
		select {
		case id := <-req.PhoneRequests:
			if id != "phone-one" {
				return api.Device{}, context.Canceled
			}
		case <-time.After(time.Second):
			return api.Device{}, context.DeadlineExceeded
		}
		inv.Candidates[0].Requested = true
		show(inv)
	} else if req.Discover {
		inv.Candidates = []api.PairCandidate{{ID: "one", V4: netip.MustParseAddrPort("192.168.1.5:12345")}}
		show(inv)
		inv.Candidates = nil
		show(inv)
	}
	if req.IP == "cancel" {
		<-ctx.Done()
		close(f.canceled)
		return api.Device{}, ctx.Err()
	}
	if !confirm(ctx, "fixture", "371305").Allow {
		return api.Device{}, context.Canceled
	}
	return api.Device{Pin: "test"}, nil
}

func (f fixture) Share(ctx context.Context, r api.ShareRequest) (api.ShareSession, error) {
	return share.Start(ctx, &net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}, r)
}

type endpointFixture struct {
	api.Service
	started, canceled chan struct{}
}

func (f endpointFixture) SetComputerLAN(ctx context.Context, pin, endpoint string) error {
	close(f.started)
	<-ctx.Done()
	close(f.canceled)
	return ctx.Err()
}

func TestComputerLANRequestSplitNewline(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	f := endpointFixture{started: make(chan struct{}), canceled: make(chan struct{})}
	go new(Listener).serve(t.Context(), server, f)
	client.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := client.Write([]byte(`{"Op":"computer-lan","IP":"192.168.1.7:41001"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	if _, err := client.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.canceled:
		t.Fatal("newline canceled the probe")
	case <-time.After(50 * time.Millisecond):
	}
	client.Close()
	select {
	case <-f.canceled:
	case <-time.After(time.Second):
		t.Fatal("client close did not cancel the probe")
	}
}

func TestListenerFailureCancelsActiveSessions(t *testing.T) {
	dir, err := os.MkdirTemp("", "ll-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	listener, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := endpointFixture{started: make(chan struct{}), canceled: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- listener.Serve(ctx, f) }()
	conn, err := client.open(ctx, request{Op: "computer-lan"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	select {
	case <-f.started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not start")
	}
	if err := listener.UnixListener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || ctx.Err() != nil {
			t.Fatalf("listener failure lost: %v, parent: %v", err, ctx.Err())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve blocked waiting for an active session")
	}
	select {
	case <-f.canceled:
	default:
		t.Fatal("Serve returned without draining its sessions")
	}
}

func TestPrivateSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "ll-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if second, err := Listen(dir); err == nil {
		second.Close()
		t.Fatal("duplicate daemon")
	}
	c, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(c.path); err != nil || st.Mode().Perm() != 0600 {
			t.Fatal("public socket")
		}
	}
	s := fixture{canceled: make(chan struct{}), stoppedNearby: make(chan struct{}), nearbyReply: make(chan []byte, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, s) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if state, err := c.Snapshot(); err != nil || len(state.Devices) != 1 {
		t.Fatal("snapshot", err)
	}
	if list, err := c.Folders("test"); err != nil || len(list) != 1 || list[0] != folder ||
		c.GrantFolder("test", folder) != nil || c.RevokeFolder("test", folder.ID) != nil || c.RevokeFolder("missing", folder.ID) == nil {
		t.Fatal("folder grant, target or error lost", list, err)
	}
	updated := folder
	updated.Access, updated.Frozen, updated.Tail = api.DropOnly, true, false
	if c.UpdateFolder("test", folder, updated) != nil || c.UpdateFolder("missing", folder, updated) == nil {
		t.Fatal("folder update lost its target or settings")
	}
	if c.SetClipSync("test", 3, true) != nil || c.SetClipSync("test", 1, true) == nil || c.ClipAction("test", "pull", "example") != nil || c.ClipAction("test", "push", "example") == nil {
		t.Fatal("clipboard sync IPC lost its arguments")
	}
	if c.SetClipboard("test", true) != nil || c.SetClipboard("test", false) == nil || c.SetClipboard("missing", true) == nil {
		t.Fatal("clipboard lost its target, grant or error")
	}
	if c.SetImageClipboard("phone", true) != nil || c.SetImageClipboard("phone", false) == nil || c.SetImageClipboard("test", true) == nil {
		t.Fatal("image permission did not use a separate operation")
	}
	if c.SetDeviceDisplay("test", "测试手机 📱", api.IconLinux) != nil || c.SetDeviceDisplay("test", "测试手机 📱", api.IconMac) == nil {
		t.Fatal("device display IPC lost the icon")
	}
	if c.Rename("test", "测试手机 📱") != nil || c.Rename("missing", "测试手机 📱") == nil {
		t.Fatal("rename lost its target, name or error")
	}
	if sample, err := c.Diagnose(ctx, "test", true); err != nil || sample.Micros != 1250 || sample.PhoneNode != "android" {
		t.Fatal("diagnostic", err)
	}
	shown := false
	recovered, err := c.Rediscover(ctx, "test", func(n api.Nearby) { shown = n.Code == "FKR1|test" })
	if err != nil || !shown || recovered.Pin != "test" {
		t.Fatal("reconnect QR", err)
	}
	beacon, stop := context.WithCancel(ctx)
	defer stop()
	_, err = c.Rediscover(beacon, "", func(n api.Nearby) {
		if n.Code != "" || n.Service != "beacon" || string(n.Records["test"]) != "\x00\xff" {
			t.Error("invalid beacon response")
		}
		if n.Reply == nil || n.ReplyID != "reply" {
			t.Fatal("missing reverse hint channel")
		}
		n.Reply([]byte("invalid size"))
		n.Reply([]byte(strings.Repeat("a", api.NearbyReplySize)))
		select {
		case got := <-s.nearbyReply:
			if string(got) != strings.Repeat("a", api.NearbyReplySize) {
				t.Fatal("incorrect return packet")
			}
		case <-time.After(time.Second):
			t.Fatal("GATT write was not forwarded")
		}
		stop()
	})
	if err == nil {
		t.Fatal("unexpected beacon result")
	}
	select {
	case <-s.stoppedNearby:
	case <-time.After(time.Second):
		t.Fatal("BLE listener survived GUI")
	}
	shown = false
	p, err := c.Pair(ctx, api.PairRequest{IP: "ok", Dual: true}, func(i api.Invite) { shown = i.Dual && i.Text == "fixture" }, func(_ context.Context, n, code string) api.PairDecision {
		return api.PairDecision{Allow: shown && n == "fixture" && code == "371305", Trusted: true}
	})
	if err != nil || p.Pin != "test" {
		t.Fatal("pair", err)
	}
	var counts []int
	_, err = c.Pair(ctx, api.PairRequest{IP: "ok", Discover: true, Bluetooth: true}, func(i api.Invite) {
		if (i.Beacon != nil) != (len(counts) == 0) {
			t.Fatal("missing or repeated pairing beacon")
		}
		counts = append(counts, len(i.Candidates))
	}, func(_ context.Context, _ string, code string) api.PairDecision {
		return api.PairDecision{Allow: code == "371305"}
	})
	if err != nil || len(counts) != 3 || counts[0] != 0 || counts[1] != 1 || counts[2] != 0 {
		t.Fatal("local discovery snapshots", counts, err)
	}
	requests := make(chan string, 1)
	ack := false
	_, err = c.Pair(ctx, api.PairRequest{IP: "ok", Discover: true, PhoneRequests: requests}, func(i api.Invite) {
		if len(i.Candidates) == 1 && i.Candidates[0].Phone.IsValid() {
			if i.Candidates[0].Requested {
				ack = true
			} else {
				requests <- i.Candidates[0].ID
			}
		}
	}, func(_ context.Context, _ string, code string) api.PairDecision {
		return api.PairDecision{Allow: ack && code == "371305"}
	})
	if err != nil || !ack {
		t.Fatal("phone request interfered with pairing confirmation", err)
	}
	client, drop := context.WithCancel(ctx)
	_, err = c.Pair(client, api.PairRequest{IP: "cancel"}, func(api.Invite) { drop() }, nil)
	if err == nil {
		t.Fatal("unexpected pair")
	}
	select {
	case <-s.canceled:
	case <-time.After(time.Second):
		t.Fatal("listener survived GUI")
	}
	path := filepath.Join(dir, "test")
	if err := os.WriteFile(path, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Run("LateShareApproval", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		sh, err := c.Share(ctx, api.ShareRequest{Paths: []string{path}, Confirm: true})
		if err != nil {
			t.Fatal(err)
		}
		defer sh.Close()
		wait := func(pending bool) api.ShareState {
			t.Helper()
			for {
				st, err := sh.Status()
				if err != nil || st.Result != "" || ctx.Err() != nil {
					t.Fatalf("lost active share: %v %q", err, st.Result)
				}
				if (st.Pending != "") == pending {
					return st
				}
				time.Sleep(time.Millisecond)
			}
		}
		link := wait(false).Link
		post := func(ctx context.Context) <-chan int {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, link, nil)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan int, 1)
			go func() {
				cl := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
				resp, err := cl.Do(req)
				if err != nil {
					done <- 0
					return
				}
				resp.Body.Close()
				done <- resp.StatusCode
			}()
			return done
		}
		first, abort := context.WithCancel(ctx)
		defer abort()
		canceled := post(first)
		old := wait(true).Prompt
		abort()
		<-canceled
		wait(false)
		next := post(ctx)
		current := wait(true).Prompt
		if err := sh.Approve(old, true); api.Code(err) != "SHARE_REQUEST_EXPIRED" || err.Error() != i18n.Wire("share.requestExpired") {
			t.Fatalf("stale decision: %v", err)
		}
		if current == old || wait(true).Prompt != current {
			t.Fatal("lost the replacement request")
		}
		if err := sh.Approve(current, true); err != nil || <-next != http.StatusSeeOther {
			t.Fatal("could not approve current request", err)
		}
	})
	client, drop = context.WithCancel(ctx)
	session, err := c.Share(client, api.ShareRequest{Paths: []string{path}})
	if err != nil {
		t.Fatal(err)
	}
	l.WhileIdle(func() { t.Fatal("update during QR share") })
	st, err := session.Status()
	if err != nil || st.Total != 2 {
		t.Fatal("wrong share", err)
	}
	drop()
	deadline := time.Now().Add(time.Second)
	for {
		host := strings.Split(strings.TrimPrefix(st.Link, "http://"), "/")[0]
		conn, err := net.DialTimeout("tcp", host, time.Second)
		if err != nil {
			break
		}
		conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("download still available after disconnect")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := c.Snapshot(); err != nil {
		t.Fatal("daemon exited with client", err)
	}
}

type legacyBrowse struct {
	api.Service
	started, stopped chan struct{}
}

func (f legacyBrowse) Browse(ctx context.Context, pin string, q api.BrowseRequest) (api.FolderPage, error) {
	close(f.started)
	<-ctx.Done()
	close(f.stopped)
	return api.FolderPage{}, ctx.Err()
}
func TestLegacyBrowseDisconnect(t *testing.T) {
	dir := t.TempDir()
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	f := legacyBrowse{nil, make(chan struct{}), make(chan struct{})}
	go l.Serve(ctx, f)
	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := cl.open(ctx, request{Op: "browse", Browse: &api.BrowseRequest{Upload: "old"}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	c.Close()
	select {
	case <-f.stopped:
	case <-time.After(time.Second):
		t.Fatal("legacy browse detached")
	}
}

type liveFixture struct {
	api.Service
	stopped chan struct{}
}

func (f liveFixture) Search(ctx context.Context, pin string, q api.RemoteRequest, queries <-chan string, emit func(api.SearchUpdate) error) error {
	defer close(f.stopped)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case query := <-queries:
			if err := emit(api.SearchUpdate{Query: query, Total: 512, Scanned: 1024, Done: query == "年报"}); err != nil {
				return err
			}
		}
	}
}

func TestLiveSearchIPC(t *testing.T) {
	dir := t.TempDir()
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	f := liveFixture{stopped: make(chan struct{})}
	go l.Serve(ctx, f)
	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	queries := make(chan string, 1)
	queries <- "年"
	seen := 0
	err = cl.Search(ctx, "pin", api.RemoteRequest{Op: "search", Paths: []string{"/"}}, queries, func(u api.SearchUpdate) error {
		seen++
		if seen == 1 && u.Query == "年" {
			queries <- "年报"
			return nil
		}
		if u.Query != "年报" || !u.Done {
			t.Fatal(u)
		}
		return context.Canceled
	})
	if err != context.Canceled || seen != 2 {
		t.Fatal(seen, err)
	}
	select {
	case <-f.stopped:
	case <-ctx.Done():
		t.Fatal("detached scan")
	}
}

type thumbnailFixture struct {
	fixture
	started, canceled chan struct{}
}

func (f thumbnailFixture) InboxThumbnails(ctx context.Context, id string) ([][]byte, error) {
	if id == "slow" {
		close(f.started)
		<-ctx.Done()
		close(f.canceled)
		return nil, ctx.Err()
	}
	return [][]byte{[]byte(id), nil}, nil
}

func TestInboxThumbnailsUnsupported(t *testing.T) {
	for _, tc := range []struct {
		service  api.Service
		id, code string
	}{{fixture{}, "receipt", "UNSUPPORTED_CAPABILITY"}, {thumbnailFixture{}, "", "INVALID_REQUEST"}} {
		a, b := net.Pipe()
		go new(Listener).serve(t.Context(), a, tc.service)
		if err := json.NewEncoder(b).Encode(request{Op: api.InboxThumbnails, ID: tc.id}); err != nil {
			t.Fatal(err)
		}
		var r response
		err := json.NewDecoder(b).Decode(&r)
		b.Close()
		if err != nil || r.Thumbnails != nil || r.ErrorCode != tc.code {
			t.Fatal("expected an unsupported service or missing receipt", err, r.ErrorCode)
		}
	}
}

func TestInboxThumbnailsIPC(t *testing.T) {
	dir := t.TempDir()
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	f := thumbnailFixture{started: make(chan struct{}), canceled: make(chan struct{})}
	go l.Serve(ctx, f)
	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	images, err := cl.InboxThumbnails(ctx, "mountains")
	if err != nil || len(images) != 2 || string(images[0]) != "mountains" || images[1] != nil {
		t.Fatal(images, err)
	}
	read, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := cl.InboxThumbnails(read, "slow")
		done <- err
	}()
	select {
	case <-f.started:
		cancel()
	case <-ctx.Done():
		t.Fatal("request never started")
	}
	select {
	case <-f.canceled:
		if err := <-done; err == nil {
			t.Fatal("canceled call succeeded")
		}
	case <-ctx.Done():
		t.Fatal("daemon continued decoding after cancellation")
	}
}

type statsFixture struct{ fixture }

func (statsFixture) Stats() (api.ServerStats, error) {
	return api.ServerStats{Operations: map[string]api.OperationStats{"stream_tree": {Requests: 1, Succeeded: 1, ScanWork: api.ScanWork{WrittenBytes: 100}}}}, nil
}

func TestScanStatsIPC(t *testing.T) {
	for _, svc := range []api.Service{fixture{}, statsFixture{}} {
		a, b := net.Pipe()
		go new(Listener).serve(t.Context(), a, svc)
		if err := json.NewEncoder(b).Encode(request{Op: api.ScanStats}); err != nil {
			t.Fatal(err)
		}
		var r response
		err := json.NewDecoder(b).Decode(&r)
		b.Close()
		if err != nil {
			t.Fatal(err)
		}
		if _, supported := svc.(api.StatsService); supported {
			if r.Stats == nil || r.Stats.Operations["stream_tree"].WrittenBytes != 100 || r.State != nil || r.Diagnostic != nil {
				t.Fatal("stats not isolated")
			}
		} else if r.Stats != nil || r.ErrorCode != "UNSUPPORTED_CAPABILITY" {
			t.Fatal("unexpected legacy response")
		}
	}
}

func (f fixture) SetClipSync(pin string, field int, allow bool) error {
	if pin == "test" && field == 3 && allow {
		return nil
	}
	return context.Canceled
}
func (f fixture) ClipAction(pin, action, token string) error {
	if pin == "test" && action == "pull" && token == "example" {
		return nil
	}
	return context.Canceled
}

func TestConfigDir(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(name, home)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(base, "FlitKin")
	got, err := ConfigDir()
	if got != current || err != nil {
		t.Fatalf("config = %q, %v, want %q", got, err, current)
	}
	if err := os.MkdirAll(current, 0700); err != nil {
		t.Fatal(err)
	}
	got, err = ConfigDir()
	if got != current || err != nil {
		t.Fatalf("config = %q, %v, want %q", got, err, current)
	}
	if runtime.GOOS != "windows" {
		if err := os.Remove(current); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), current); err != nil {
			t.Fatal(err)
		}
		if got, err := ConfigDir(); got != "" || err == nil {
			t.Fatalf("symlink config = %q, %v, want error", got, err)
		}
	}
}

func TestRestartDuringPairing(t *testing.T) {
	dir, err := os.MkdirTemp("", "ll-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	l.EnableRestart(func(context.Context) error {
		l.WhileIdle(func() { t.Error("restart interrupted pairing") })
		return api.Fail("BUSY", "busy")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, fixture{}) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	state, err := client.Snapshot()
	if err != nil || state.DaemonInstance == "" {
		t.Fatal("missing instance", err)
	}
	_, err = client.Pair(ctx, api.PairRequest{}, func(api.Invite) {
		if _, err := client.RestartDaemon(ctx, state.DaemonInstance); api.Code(err) != "BUSY" {
			t.Fatal("missing refusal", err)
		}
	}, func(context.Context, string, string) api.PairDecision { return api.PairDecision{Allow: true} })
	if err != nil {
		t.Fatal("pairing did not complete", err)
	}
}

func TestClientErrorsUseReaderLanguage(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.Chinese)
	client := Client{path: filepath.Join(t.TempDir(), "missing.sock")}
	err := client.SendClipboard(t.Context(), "abc", "text")
	i18n.SetLanguage(i18n.English)
	if err == nil || i18n.Display(err.Error()) != i18n.Text("daemon.unreachable") {
		t.Fatalf("client error did not switch to English: %v", err)
	}
}
