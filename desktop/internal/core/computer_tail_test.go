package core

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestComputerRoutes(t *testing.T) {
	ip := manualTestIP(t)
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	makeEngine := func() *Engine {
		d, err := loadDesktop(t.TempDir())
		must(t, err)
		lifetime, stop := context.WithCancel(ctx)
		return &Engine{ctx: lifetime, stop: stop, d: d, phones: map[string]*controller{}}
	}
	host, guest := makeEngine(), makeEngine()
	l, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	must(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	vpn, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	var wg sync.WaitGroup
	defer func() { vpn.Close(); cancel(); guest.Close(); host.Close(); wg.Wait() }()
	wg.Go(func() {
		for {
			raw, err := vpn.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { host.serveTail(sampleConn{raw}) })
		}
	})
	const addr = "100.64.0.9"
	host.tailIPs = []string{addr}
	guest.d.dialTail = func(ctx context.Context, p device) (*channel, error) {
		if p.TailIP != addr {
			t.Errorf("invalid cached address %q", p.TailIP)
		}
		loop := net.ParseIP("127.0.0.1")
		c, err := guest.d.dialPinned(ctx, route{loop, loop}, vpn.Addr().(*net.TCPAddr).Port, computerTailALPN, p.Pin)
		if err == nil {
			c.remote = net.ParseIP(addr)
		}
		return c, err
	}
	a := device{Pin: fingerprint(guest.d.cert.Certificate[0]), Name: "guest", IP: ip, Port: port, Bind: ip}
	b := device{Pin: fingerprint(host.d.cert.Certificate[0]), Name: "host", IP: ip, Port: port}
	for e, p := range map[*Engine]device{host: a, guest: b} {
		must(t, e.d.save(p))
		e.mu.Lock()
		e.monitor(p)
		e.mu.Unlock()
	}
	wait := func(lan, tail bool) {
		t.Helper()
		for ctx.Err() == nil {
			ok := true
			for e, p := range map[*Engine]device{host: a, guest: b} {
				state, err := e.Snapshot()
				must(t, err)
				s := state.States[p.Pin]
				if (s.LANPeer != "") != lan || (s.TailPeer != "") != tail || s.Online != (lan || tail) {
					ok = false
				}
			}
			if ok {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("did not reach LAN=%t tail=%t", lan, tail)
	}
	wait(true, false)
	if guest.SetRoute(b.Pin, "tail") == nil {
		t.Fatal("allowed tail without sync")
	}
	must(t, host.SetRoute(a.Pin, "auto"))
	must(t, guest.SetRoute(b.Pin, "auto"))
	wait(true, true)
	cached, err := guest.d.readPair(b.Pin)
	must(t, err)
	hostCache, err := host.d.readPair(a.Pin)
	must(t, err)
	if !validPin(cached.Discovery) || cached.Discovery != hostCache.Discovery {
		t.Fatal("legacy pair failed to enroll over pinned LAN")
	}
	if cached.TailIP != addr || cached.Policy != "auto" {
		t.Fatal("address not persisted")
	}
	send := func(from, to *Engine, peer device, name, via string) {
		t.Helper()
		path := filepath.Join(root, name)
		must(t, os.WriteFile(path, []byte(name), 0600))
		r, err := from.d.sendRecorded(ctx, from.d.latest(peer), path, nil, nil)
		must(t, err)
		if r.Route != via || r.Status != confirmed {
			t.Fatalf("wrong receipt %s %s", r.Route, r.Status)
		}
		data, err := os.ReadFile(filepath.Join(root, "Downloads", "FlitKin", name))
		must(t, err)
		if string(data) != name {
			t.Fatal("wrong data")
		}
		for ctx.Err() == nil {
			state, _ := to.Snapshot()
			if state.Received != nil && state.Received.Name == name && state.Received.Route == via && !to.d.receivingFrom(state.Received.Pin, "") {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("wrong receive route")
	}
	browse := func(from, to *Engine, out, in device, via string) {
		t.Helper()
		dir := t.TempDir()
		name := out.Name + i18n.Display(via) + ".pdf"
		data := "%PDF-1.7\n" + name
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0600))
		must(t, to.GrantFolder(in.Pin, api.FolderGrant{Path: dir, Name: "资料", Tail: true, Access: api.AddFiles}))
		roots, err := from.Browse(ctx, out.Pin, api.BrowseRequest{})
		must(t, err)
		if len(roots.Items) != 1 || roots.Route != via || roots.Items[0].Name != "资料" {
			t.Fatal(roots)
		}
		page, err := from.Browse(ctx, out.Pin, api.BrowseRequest{Parent: roots.Items[0].ID})
		must(t, err)
		if len(page.Items) != 1 || page.Items[0].Name != name {
			t.Fatal(page)
		}
		file := page.Items[0]
		preview, err := from.Browse(ctx, out.Pin, api.BrowseRequest{File: &file, Preview: true})
		must(t, err)
		if string(preview.Preview) != data || preview.Route != via {
			t.Fatal("wrong preview")
		}
		dest := filepath.Join(root, "Downloads", "FlitKin", name)
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatal("preview published a download")
		}
		_, err = from.Browse(ctx, out.Pin, api.BrowseRequest{File: &file})
		must(t, err)
		got, err := os.ReadFile(dest)
		must(t, err)
		if string(got) != data {
			t.Fatal("download mismatch")
		}
		rows, err := to.FolderActivity(in.Pin, false)
		must(t, err)
		if len(rows) != 3 || rows[0].Action != "fk:action.download" || rows[1].Action != "fk:action.preview" || rows[2].Action != "fk:action.browse" || rows[0].Route != via {
			t.Fatal(rows)
		}
		rootID := roots.Items[0].ID
		if roots.Items[0].Access() != api.AddFiles {
			t.Fatal(roots)
		}
		_, err = from.Browse(ctx, out.Pin, api.BrowseRequest{Parent: rootID, Mkdir: "新目录"})
		must(t, err)
		sub, err := from.Browse(ctx, out.Pin, api.BrowseRequest{Parent: rootID})
		must(t, err)
		if len(sub.Items) != 2 || sub.Items[0].Name != "新目录" {
			t.Fatal(sub)
		}
		for _, want := range []string{name, out.Name + i18n.Display(via) + " (1).pdf"} {
			receipt, err := from.Browse(ctx, out.Pin, api.BrowseRequest{Parent: sub.Items[0].ID, Upload: dest})
			must(t, err)
			if receipt.Saved != want || receipt.Route != via {
				t.Fatal(receipt)
			}
			copy, err := os.ReadFile(filepath.Join(dir, "新目录", want))
			must(t, err)
			if string(copy) != data {
				t.Fatal("upload mismatch")
			}
		}
		rows, err = to.FolderActivity(in.Pin, false)
		must(t, err)
		if len(rows) != 7 || rows[0].Action != "fk:action.upload" || rows[3].Action != "fk:action.newFolder" {
			t.Fatal(rows)
		}
		query := api.RemoteRequest{Op: "search", Paths: []string{"/资料"}, GrantID: rootID, Query: ".PDF"}
		start := time.Now()
		matches, err := from.Remote(ctx, out.Pin, query)
		must(t, err)
		if len(matches.Matches) != 3 || matches.Route != via {
			t.Fatal(matches)
		}
		cold := time.Since(start)
		query.Query = "?新录"
		start = time.Now()
		matches, err = from.Remote(ctx, out.Pin, query)
		must(t, err)
		t.Logf("%s to %s: cold search %v, warm search %v", via, out.Name, cold, time.Since(start))
		if len(matches.Matches) != 1 || matches.Matches[0].Path != "/资料/新目录" {
			t.Fatal(matches)
		}
		rows, err = to.FolderActivity(in.Pin, false)
		must(t, err)
		if len(rows) != 8 || rows[0].Action != "fk:action.browse" {
			t.Fatal("expected one bulk scan and no repeat scan", rows)
		}
		edits := make(chan string, 1)
		edits <- "新录"
		liveCtx, stop := context.WithTimeout(ctx, 4*time.Second)
		confirmed := 0
		err = from.Search(liveCtx, out.Pin, api.RemoteRequest{Op: "refresh-search", Paths: []string{"/资料"}, GrantID: rootID}, edits, func(u api.SearchUpdate) error {
			if !u.Done || u.Query == "" {
				return nil
			}
			wantScanned := 4
			if confirmed == 2 {
				wantScanned++
			}
			if u.Page.Route != via || u.Scanned != wantScanned || u.Partial != "" || len(u.Spans) != len(u.Page.Matches) {
				t.Fatal(u)
			}
			confirmed++
			if confirmed == 1 && u.Total == 1 {
				edits <- "pdf"
			} else if confirmed == 2 && u.Total == 3 {
				_, err := from.Browse(liveCtx, out.Pin, api.BrowseRequest{Parent: rootID, Mkdir: "new-pdf"})
				must(t, err)
			} else if confirmed == 3 && u.Query == "pdf" && u.Total == 4 {
				stop()
			} else {
				t.Fatal(u)
			}
			return nil
		})
		stop()
		if err != context.Canceled || confirmed != 3 {
			t.Fatal("live search", err, confirmed)
		}
		located, err := from.Remote(ctx, out.Pin, api.RemoteRequest{Op: "locate", Paths: []string{"/资料/新目录/" + name}, GrantID: rootID})
		must(t, err)
		if len(located.Trail) != 3 || located.Trail[2].Name != name {
			t.Fatal("fresh resolution", located)
		}
		tree, err := from.Remote(ctx, out.Pin, api.RemoteRequest{Op: api.Download, Paths: []string{"/资料"}, GrantID: rootID, Recursive: true})
		must(t, err)
		if len(tree.Items) != 3 || tree.Route != via || len(tree.Tree.Directories) != 3 {
			t.Fatal(tree)
		}
		_, err = to.FolderActivity(in.Pin, true)
		must(t, err)
		must(t, to.RevokeFolder(in.Pin, roots.Items[0].ID))
		if _, err := from.Remote(ctx, out.Pin, query); api.Code(err) != "ACCESS_LOST" {
			t.Fatal("cached result after revoke", err)
		}
		if _, err = from.Browse(ctx, out.Pin, api.BrowseRequest{File: &file}); err == nil {
			t.Fatal("revoked item downloaded")
		}
	}
	browse(host, guest, a, b, "fk:route.lan")
	browse(guest, host, b, a, "fk:route.lan")
	send(host, guest, a, "lan.txt", "fk:route.lan")
	send(guest, host, b, "lan2.txt", "fk:route.lan")
	must(t, host.SetRoute(a.Pin, "tail"))
	wait(false, true)
	if guest.d.computerHint(ctx, cached).IsValid() {
		t.Fatal("tail-only inviter disclosed LAN endpoint")
	}
	browse(guest, host, b, a, "Tailscale")
	browse(host, guest, a, b, "Tailscale")
	send(guest, host, b, "vpn.txt", "Tailscale")
	send(host, guest, a, "reverse.txt", "Tailscale")
	must(t, guest.SetRoute(b.Pin, ""))
	wait(false, false)
	if guest.SetComputerTailIP(ctx, b.Pin, addr) == nil {
		t.Fatal("LAN-only device accepted remote address")
	}
	must(t, guest.SetRoute(b.Pin, "auto"))
	if guest.SetComputerTailIP(ctx, b.Pin, ip) == nil || host.SetComputerTailIP(ctx, a.Pin, addr) == nil {
		t.Fatal("wrong endpoint or role")
	}
	must(t, guest.SetComputerTailIP(ctx, b.Pin, addr))
	wait(false, true)
	must(t, guest.SetRoute(b.Pin, "tail"))
	wait(false, true)
	if _, err := guest.Diagnose(ctx, b.Pin, false); err == nil {
		t.Fatal("LAN probe in tail-only mode")
	}
	if _, err := guest.d.testLink(ctx, guest.d.latest(b), true); err != nil {
		t.Fatal(err)
	}
	must(t, host.SetRoute(a.Pin, "auto"))
	wait(false, true)
	send(host, guest, a, "fallback.txt", "Tailscale")
	stale, err := guest.d.readPair(b.Pin)
	must(t, err)
	stale.IP, stale.Port, stale.Discovery = "192.0.2.1", 1, ""
	must(t, guest.d.save(stale))
	if guest.SetComputerLAN(ctx, b.Pin, l.Addr().String()) == nil {
		t.Fatal("manual update in tail-only mode")
	}
	must(t, guest.SetRoute(b.Pin, "auto"))
	wait(true, true)
	snap, err := guest.Snapshot()
	must(t, err)
	if ev := snap.States[b.Pin].LANEvent; ev == nil || ev.Method != "tailscale" || ev.Previous != computerAddress(stale.IP, stale.Port) {
		t.Fatal(ev)
	}
	restored, err := guest.d.readPair(b.Pin)
	must(t, err)
	if restored.IP != ip || restored.Port != port || restored.TailIP != addr || restored.Discovery != cached.Discovery {
		t.Fatal("tailnet did not restore the verified LAN endpoint")
	}
	send(host, guest, a, "back.txt", "fk:route.lan")
	must(t, guest.SetTrusted(b.Pin, false))
	wait(true, false)
	cached, err = guest.d.readPair(b.Pin)
	must(t, err)
	if cached.TailIP != "" || cached.Policy != "" || guest.SetRoute(b.Pin, "auto") == nil {
		t.Fatal("temporary device retained VPN access")
	}
	must(t, host.SetRoute(a.Pin, ""))
	if host.d.tail(a.Pin) != nil {
		t.Fatal("LAN-only inviter retained VPN listener")
	}
}
