package core

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"flitkin/internal/api"
)

type visibleEntry struct {
	id, name       string
	size, modified int64
	access         byte
}

func readBlock(t *testing.T, c net.Conn, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	_, err := io.ReadFull(c, b)
	must(t, err)
	return b
}

func requestFolder(t *testing.T, d *desktop, p device, mode, id string, get bool, offset uint32) (net.Conn, func()) {
	t.Helper()
	server, client := net.Pipe()
	finished := make(chan struct{})
	closeRequest := func() {
		client.Close()
		<-finished
	}
	t.Cleanup(closeRequest)
	client.SetDeadline(time.Now().Add(4 * time.Second))
	ctx := t.Context()
	go func() {
		defer close(finished)
		defer server.Close()
		switch mode {
		case "quiet":
			d.quietOffer(ctx, server, p, "", nil)
		case "active":
			d.acceptOffer(ctx, server, p, "", nil, nil)
		case "tail":
			d.browse(ctx, server, p, true)
		}
	}()
	if mode != "tail" {
		_, err := client.Write(standbyBytes(frameOffer, tailBrowse))
		must(t, err)
	}
	if !expectStandby(client, frameAccept, tailBrowse) {
		t.Fatal("missing browse acknowledgement")
	}
	h := []byte{0, byte(len(id))}
	if get {
		h[0] = 1
	}
	_, err := client.Write(binary.BigEndian.AppendUint32(append(h, id...), offset))
	must(t, err)
	return client, closeRequest
}

func visible(t *testing.T, d *desktop, p device, mode, id string, offset uint32) ([]visibleEntry, bool) {
	t.Helper()
	c, closeRequest := requestFolder(t, d, p, mode, id, false, offset)
	defer closeRequest()
	h := readBlock(t, c, 3)
	if h[0] != 2 {
		t.Fatal(h)
	}
	list := make([]visibleEntry, h[1])
	for i := range list {
		readText := func() string { return string(readBlock(t, c, int(readBlock(t, c, 1)[0]))) }
		list[i].id, list[i].name = readText(), readText()
		must(t, binary.Read(c, binary.BigEndian, &list[i].size))
		must(t, binary.Read(c, binary.BigEndian, &list[i].modified))
		if id == "" {
			list[i].access = readBlock(t, c, 1)[0]
		}
	}
	return list, h[2] != 0
}

func rejectItem(t *testing.T, d *desktop, p device, mode, id string, get bool) {
	t.Helper()
	c, closeRequest := requestFolder(t, d, p, mode, id, get, 0)
	defer closeRequest()
	if readBlock(t, c, 1)[0] != 0 {
		t.Fatal("unauthorized item", id)
	}
}

func TestFolderBoundaryAndRoutes(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	if e.GrantFolder(p.Pin, api.FolderGrant{Path: e.d.dir, Name: "config"}) == nil {
		t.Fatal("shared desktop identity")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "private-name")
	nested := filepath.Join(dir, "子目录")
	must(t, os.MkdirAll(nested, 0700))
	path := filepath.Join(nested, "结果.txt")
	must(t, os.WriteFile(path, []byte("ok"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, ".secret"), nil, 0600))
	must(t, os.Mkdir(filepath.Join(dir, ".hidden"), 0700))
	must(t, os.Symlink(base, filepath.Join(dir, "escape")))
	if e.GrantFolder(p.Pin, api.FolderGrant{Path: filepath.Join(dir, "escape"), Name: "link"}) == nil ||
		e.GrantFolder(p.Pin, api.FolderGrant{Path: filepath.Join(dir, ".hidden"), Name: "hidden"}) == nil {
		t.Fatal("invalid grant")
	}
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "只读"}))
	must(t, e.d.updateRoute(t.Context(), p))
	roots, _ := visible(t, e.d, p, "quiet", "", 0)
	if len(roots) != 1 || roots[0].name != "只读" || roots[0].size != -1 {
		t.Fatal(roots)
	}
	if list, _ := visible(t, e.d, p, "tail", "", 0); len(list) != 0 {
		t.Fatal("LAN grant leaked", list)
	}
	root := roots[0].id
	rejectItem(t, e.d, p, "tail", root, false)
	dirs, _ := visible(t, e.d, p, "active", root, 0)
	if len(dirs) != 1 || dirs[0].name != "子目录" {
		t.Fatal(dirs)
	}
	files, _ := visible(t, e.d, p, "quiet", dirs[0].id, 0)
	if len(files) != 1 || files[0].name != "结果.txt" || files[0].size != 2 {
		t.Fatal(files)
	}
	other := device{Pin: strings.Repeat("c", 64), Name: "other", IP: p.IP}
	must(t, e.d.save(other))
	if list, _ := visible(t, e.d, other, "quiet", "", 0); len(list) != 0 {
		t.Fatal("wrong phone")
	}
	rejectItem(t, e.d, other, "quiet", files[0].id, true)
	rejectItem(t, e.d, p, "active", "../private-name", false)
	rejectItem(t, e.d, p, "tail", files[0].id, true)
	must(t, os.WriteFile(path, []byte("changed"), 0600))
	rejectItem(t, e.d, p, "quiet", files[0].id, true)
	must(t, os.Rename(nested, nested+"-old"))
	must(t, os.Symlink(nested+"-old", nested))
	rejectItem(t, e.d, p, "quiet", dirs[0].id, false)
	must(t, os.Rename(dir, dir+"-old"))
	must(t, os.Mkdir(dir, 0700))
	rejectItem(t, e.d, p, "quiet", root, false)
	must(t, e.RevokeFolder(p.Pin, root))
	must(t, e.d.updateRoute(t.Context(), p))
	if g, err := e.Folders(p.Pin); err != nil || len(g) != 0 {
		t.Fatal("stale writer restored grant", g, err)
	}
}

func TestInteropFolderAccess(t *testing.T) {
	ctx, e, p, accept, wait := androidFolderPeer(t, "desktopFolderAccess")
	source := filepath.Join(t.TempDir(), "check.txt")
	must(t, os.WriteFile(source, []byte("uploaded"), 0600))
	request := func(stage string, q api.BrowseRequest, denied bool) api.FolderPage {
		t.Helper()
		accept()
		page, err := e.Browse(ctx, p.Pin, q)
		if denied && api.Code(err) != "ACCESS_LOST" || !denied && err != nil {
			t.Fatalf("%s: %+v: expected refusal=%v, got %v", stage, q, denied, err)
		}
		return page
	}
	roots := request("grant", api.BrowseRequest{}, false)
	if len(roots.Items) != 1 || roots.Items[0].Name != "Projects" {
		t.Fatal("missing folder", roots)
	}
	parent := roots.Items[0].ID
	list := func(stage string, denied bool) api.FolderItem {
		t.Helper()
		page := request(stage, api.BrowseRequest{Parent: parent}, denied)
		if denied {
			return api.FolderItem{}
		}
		if len(page.Items) != 1 || page.Items[0].Name != "资料.pdf" {
			t.Fatal(stage, page)
		}
		return page.Items[0]
	}
	item := list("grant", false)
	for _, stage := range []string{"folder paused", "both paused", "device resumed", "device paused", "both resumed", "revoked"} {
		denied := stage != "both resumed"
		if fresh := list(stage, denied); !denied {
			item = fresh
		}
		get := request(stage, api.BrowseRequest{File: &item}, denied)
		put := request(stage, api.BrowseRequest{Parent: parent, Upload: source}, denied)
		if !denied {
			data, err := os.ReadFile(get.LocalPath)
			must(t, err)
			if string(data) != "%PDF-1.7\nhello" || put.Saved != "check.txt" {
				t.Fatal("transfer after resume", get, put)
			}
		}
	}
	wait()
}

func TestPhoneCanBrowseDuringLANDownload(t *testing.T) {
	ip := net.IPv4(127, 0, 0, 1)
	for _, mode := range []string{"quiet", "quiet-idle", "active", "active-finished"} {
		t.Run(mode, func(t *testing.T) {
			// A canceled standby can still be in the previous listener’s accept queue.
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
			if err != nil {
				t.Skip(err)
			}
			t.Cleanup(func() { listener.Close() })
			e, p, cert := tailFixture(t)
			must(t, e.SetRoute(p.Pin, "auto"))
			dir := t.TempDir()
			must(t, os.WriteFile(filepath.Join(dir, "trip.bin"), []byte("trip"), 0600))
			must(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "Trips", Path: dir}))
			roots, _ := visible(t, e.d, p, "quiet", "", 0)
			items, _ := visible(t, e.d, p, "quiet", roots[0].id, 0)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			r := route{local: ip, remote: ip}
			done := make(chan error, 1)
			t.Cleanup(func() { cancel(); <-done })
			go func() {
				defer close(done)
				if mode == "quiet" || mode == "quiet-idle" {
					done <- e.d.quietInbox(ctx, p, r, tailStandby, nil, &inboxHealth{}, func() {}, nil)
				} else {
					var spare browseStandby
					defer spare.close()
					_, err := e.d.inboxAttempt(ctx, inboxTarget{route: r, idle: ctx}, p, nil, &spare)
					done <- err
				}
			}()
			connect := func(claim bool) *tls.Conn {
				t.Helper()
				must(t, listener.SetDeadline(time.Now().Add(3*time.Second)))
				raw, err := listener.Accept()
				must(t, err)
				t.Cleanup(func() { raw.Close() })
				must(t, raw.SetDeadline(time.Now().Add(5*time.Second)))
				conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert},
					ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
				if !testOpen(conn, tailStandby, testMedia) ||
					fingerprint(conn.ConnectionState().PeerCertificates[0].Raw) != fingerprint(e.d.cert.Certificate[0]) {
					t.Fatal("wrong standby or desktop identity")
				}
				if !claim {
					return conn
				}
				_, err = conn.Write(standbyBytes(frameOffer, tailBrowse))
				must(t, err)
				if !expectStandby(conn, frameAccept, tailBrowse) {
					t.Fatal("folder request declined")
				}
				return conn
			}
			download := connect(true)
			item := items[0]
			header := append([]byte{1, byte(len(item.id))}, item.id...)
			_, err = download.Write(binary.BigEndian.AppendUint32(header, 0))
			must(t, err)
			if !accepted(download) {
				t.Fatal("download denied")
			}
			_, err = download.Write([]byte{1})
			must(t, err)
			readBlock(t, download, 13+len(item.name))
			// Hold the payload until another request has read the shared roots.
			browse := connect(true)
			_, err = browse.Write(make([]byte, 6))
			must(t, err)
			if got := readBlock(t, browse, 3); got[0] != 2 || got[1] != 1 || got[2] != 0 {
				t.Fatal("missing root", got)
			}
			readBlock(t, browse, 2+len(roots[0].id)+len("Trips")+17)
			standby := connect(mode != "quiet-idle")
			if mode == "active-finished" || mode == "quiet-idle" {
				_, err = download.Write([]byte{1})
				must(t, err)
				body := readBlock(t, download, int(item.size)+32)
				if string(body[:item.size]) != "trip" {
					t.Fatal("unexpected download")
				}
				var receipts savedReceipts
				must(t, receipts.confirm(download, p.Pin, nil, [32]byte(body[item.size:]), item.name))
				must(t, download.SetReadDeadline(time.Now().Add(2*time.Second)))
				if _, err = download.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
					t.Fatal("completed socket still waiting for the other request")
				}
			}
			if mode == "quiet-idle" {
				// Do not accept a replacement primary: only video standbys can outlive the transfer.
				must(t, standby.SetReadDeadline(time.Now().Add(2*time.Second)))
				if _, err = standby.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
					t.Fatal("idle download standby still open after transfer")
				}
				return
			}
			must(t, e.RevokeFolder(p.Pin, roots[0].id))
			if _, err = download.Read(make([]byte, 1)); err == nil {
				t.Fatal("revoked download continued")
			}
			_, err = standby.Write(binary.BigEndian.AppendUint32(header, 0))
			must(t, err)
			if !replyByte(standby, 0) {
				t.Fatal("claimed channel did not recheck the grant")
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("standby did not stop")
			}
		})
	}
}

func TestFolderPagingAndRevocation(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	for i := 0; i < pageSize+1; i++ {
		must(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d", i)), []byte("data"), 0600))
	}
	grant := api.FolderGrant{Name: "目录", Path: dir, Tail: true}
	must(t, e.GrantFolder(p.Pin, grant))
	list, err := e.Folders(p.Pin)
	must(t, err)
	id := list[0].ID
	page, more := visible(t, e.d, p, "tail", id, 0)
	if len(page) != pageSize || !more {
		t.Fatal("first page")
	}
	last, more := visible(t, e.d, p, "tail", id, pageSize)
	if len(last) != 1 || more {
		t.Fatal("last page")
	}
	item := last[0]
	c, closeRequest := requestFolder(t, e.d, p, "tail", item.id, true, 0)
	defer closeRequest()
	if !accepted(c) {
		t.Fatal("request declined")
	}
	_, err = c.Write([]byte{1})
	must(t, err)
	readBlock(t, c, 13+len(item.name))
	must(t, e.RevokeFolder(p.Pin, id))
	if _, err = c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal("socket not revoked", err)
	}
	must(t, e.GrantFolder(p.Pin, grant))
	rejectItem(t, e.d, p, "tail", id, false)
	rejectItem(t, e.d, p, "tail", item.id, true)
	must(t, e.SetTrusted(p.Pin, false))
	if e.GrantFolder(p.Pin, grant) == nil || e.d.latest(p).Folders != nil {
		t.Fatal("temporary peer kept access")
	}
	must(t, e.SetTrusted(p.Pin, true))
	if list, err = e.Folders(p.Pin); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestExpiredFolder(t *testing.T) {
	p := device{Folders: &folderGrants{{FolderGrant: api.FolderGrant{Until: time.Now().Add(-time.Second).UnixMilli()}}}}
	if len(p.shared()) != 0 {
		t.Fatal("expired grant visible")
	}
}

func TestFolderEditAndFreeze(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "item"), []byte("hello"), 0600))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "资料", Path: dir, Tail: true, Until: time.Now().Add(time.Hour).UnixMilli()}))
	current := func() api.FolderGrant {
		t.Helper()
		list, err := e.Folders(p.Pin)
		must(t, err)
		if len(list) != 1 {
			t.Fatal(list)
		}
		return list[0]
	}
	before := current()
	page, _ := visible(t, e.d, p, "tail", before.ID, 0)
	item := page[0]
	c, closeRequest := requestFolder(t, e.d, p, "tail", item.id, true, 0)
	defer closeRequest()
	if !accepted(c) {
		t.Fatal("download denied")
	}
	frozen := before
	frozen.Frozen = true
	must(t, e.UpdateFolder(p.Pin, before, frozen))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal("freeze did not close active socket", err)
	}
	must(t, e.d.updateRoute(t.Context(), p))
	if current() != frozen || e.d.latest(p).Folders != nil || e.GrantFolder(p.Pin, before) == nil {
		t.Fatal("frozen grant lost or duplicated")
	}
	for _, mode := range []string{"quiet", "tail"} {
		if roots, _ := visible(t, e.d, p, mode, "", 0); len(roots) != 0 {
			t.Fatal("frozen grant visible")
		}
		rejectItem(t, e.d, p, mode, before.ID, false)
	}
	drop := frozen
	drop.Access, drop.Tail = api.DropOnly, false
	must(t, e.UpdateFolder(p.Pin, frozen, drop))
	if current() != drop || e.UpdateFolder(p.Pin, frozen, before) == nil {
		t.Fatal("stale editor restored access")
	}
	active := drop
	active.Frozen = false
	must(t, e.UpdateFolder(p.Pin, drop, active))
	rejectItem(t, e.d, p, "quiet", active.ID, false)
	if roots, _ := visible(t, e.d, p, "quiet", "", 0); len(roots) != 1 || roots[0].access != 3 {
		t.Fatal(roots)
	}
	must(t, e.UpdateFolder(p.Pin, active, before))
	rejectItem(t, e.d, p, "tail", item.id, true)
	page, _ = visible(t, e.d, p, "tail", before.ID, 0)
	lan := before
	lan.Tail, lan.Access = false, api.AddFiles
	must(t, e.UpdateFolder(p.Pin, before, lan))
	rejectItem(t, e.d, p, "tail", lan.ID, false)
	rejectItem(t, e.d, p, "quiet", page[0].id, true)
	must(t, e.UpdateFolder(p.Pin, lan, frozen))
	must(t, e.RevokeFolder(p.Pin, frozen.ID))
	if e.UpdateFolder(p.Pin, frozen, before) == nil {
		t.Fatal("revoked grant restored")
	}
}

func TestFolderEditRejectsOverlapAndScopeChanges(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, ""))
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	must(t, os.Mkdir(child, 0700))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "parent", Path: dir}))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "child", Path: child}))
	list, err := e.Folders(p.Pin)
	must(t, err)
	before := list[0]
	for _, edit := range []func(*api.FolderGrant){
		func(g *api.FolderGrant) { g.Access = api.DropOnly },
		func(g *api.FolderGrant) { g.Access = "invalid" },
		func(g *api.FolderGrant) { g.Tail = true },
		func(g *api.FolderGrant) { g.Path = child },
		func(g *api.FolderGrant) { g.Until = 1 },
	} {
		next := before
		edit(&next)
		if e.UpdateFolder(p.Pin, before, next) == nil {
			t.Fatal("invalid edit accepted", next)
		}
	}
	frozen := before
	frozen.Frozen = true
	must(t, e.UpdateFolder(p.Pin, before, frozen))
	if roots, _ := visible(t, e.d, p, "quiet", "", 0); len(roots) != 1 || roots[0].name != "child" {
		t.Fatal("unrelated grant affected", roots)
	}
	must(t, e.SetTrusted(p.Pin, false))
	must(t, e.SetTrusted(p.Pin, true))
	if got, err := e.Folders(p.Pin); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func acceptLANStandby(t *testing.T, listener *net.TCPListener, d *desktop, cert tls.Certificate) *tls.Conn {
	t.Helper()
	must(t, listener.SetDeadline(time.Now().Add(3*time.Second)))
	raw, err := listener.AcceptTCP()
	must(t, err)
	t.Cleanup(func() { raw.Close() })
	must(t, raw.SetDeadline(time.Now().Add(5*time.Second)))
	c := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
	if !testOpen(c, tailStandby, testMedia) || fingerprint(c.ConnectionState().PeerCertificates[0].Raw) != fingerprint(d.cert.Certificate[0]) {
		t.Fatal("unexpected connection")
	}
	return c
}

func expectNoStandby(t *testing.T, listener *net.TCPListener, wait time.Duration) {
	t.Helper()
	must(t, listener.SetDeadline(time.Now().Add(wait)))
	if extra, err := listener.AcceptTCP(); err == nil {
		extra.Close()
		t.Fatal("unexpected extra standby")
	} else if !os.IsTimeout(err) {
		t.Fatal(err)
	}
}

func TestLANMediaStandbyLifetime(t *testing.T) {
	ip := net.IPv4(127, 0, 0, 1)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
	if err != nil {
		t.Skip(err)
	}
	defer listener.Close()
	e, p, cert := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	makeThumbnailImage(t, filepath.Join(dir, "still.jpg"), 64, 32)
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "Photos", Path: dir}))
	roots, _ := visible(t, e.d, p, "quiet", "", 0)
	root := roots[0].id
	items, _ := visible(t, e.d, p, "quiet", root, 0)
	id := items[0].id

	// An unbuffered primary lets us hold a reply open without relying on decoder speed.
	request := func(op byte, variant mediaVariant) (*tls.Conn, <-chan struct{}) {
		t.Helper()
		a, b := net.Pipe()
		var spare browseStandby
		done := make(chan struct{})
		t.Cleanup(func() { b.Close(); <-done; spare.close() })
		go func() {
			defer close(done)
			defer a.Close()
			ctx := t.Context()
			phone, err := e.d.authenticatePhone(ctx, a, p.Pin, route{local: ip, remote: ip})
			if err != nil {
				t.Error(err)
				return
			}
			phone.selected = testMedia
			e.d.allowConcurrentBrowsing(ctx, ctx, phone, p, nil, &spare)
			e.d.browse(ctx, phone, p, false)
		}()
		must(t, b.SetDeadline(time.Now().Add(5*time.Second)))
		c := tls.Server(b, &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
		if !expectStandby(c, frameAccept, tailBrowse) {
			t.Fatal("missing browse offer")
		}
		wire := binary.BigEndian.AppendUint32(append([]byte{op, byte(len(root))}, root...), 0)
		if op == mediaBatch {
			wire = append(wire, byte(variant))
		}
		_, err := c.Write(append(append(wire, 1, byte(len(id))), id...))
		must(t, err)
		if !replyByte(c, op) || !replyByte(c, 1) {
			t.Fatal("media request denied")
		}
		return c, done
	}
	finish := func(c *tls.Conn, variant mediaVariant) {
		t.Helper()
		art, err := readArtwork(c, mediaBatch, variant, false)
		must(t, err)
		checkPhoto(t, art.JPEG, 64, 32)
		expectClosed(t, c)
	}
	claim := func() *tls.Conn {
		t.Helper()
		c := acceptLANStandby(t, listener, e.d, cert)
		_, err := c.Write(standbyBytes(frameOffer, tailBrowse))
		must(t, err)
		if !expectStandby(c, frameAccept, tailBrowse) {
			t.Fatal("standby rejected browse")
		}
		return c
	}

	preview, _ := request(mediaBatch, mediaPreview)
	browse := claim()
	expectNoStandby(t, listener, 50*time.Millisecond)
	_, err = browse.Write(make([]byte, 6))
	must(t, err)
	if h := readBlock(t, browse, 3); h[0] != 2 || h[1] != 1 || h[2] != 0 {
		t.Fatal("missing shared root", h)
	}
	readBlock(t, browse, 2+len(root)+len("Photos")+17)
	idle := acceptLANStandby(t, listener, e.d, cert)
	finish(preview, mediaPreview)
	// Cancellation can close an idle socket before its acceptance byte is read.
	if n, err := idle.Read(make([]byte, 1)); n != 0 || err != io.EOF && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("idle standby not retired: read %d bytes, %v", n, err)
	}

	fast, _ := request(mediaBatch, mediaDetail)
	finish(fast, mediaDetail)
	expectNoStandby(t, listener, 2*downloadStandbyDelay)
	if runtime.GOOS == "darwin" {
		cached, _ := request(mediaBatch, mediaPreview)
		expectNoStandby(t, listener, 2*downloadStandbyDelay)
		finish(cached, mediaPreview)
	}

	thumb, done := request(thumbnailBatch, mediaThumb)
	claimed := claim()
	must(t, e.RevokeFolder(p.Pin, root))
	select {
	case <-done:
		expectClosed(t, thumb)
	case <-time.After(2 * time.Second):
		t.Fatal("revoked thumbnail request still active")
	}
	_, err = claimed.Write(binary.BigEndian.AppendUint32(append([]byte{0, byte(len(root))}, root...), 0))
	must(t, err)
	if !replyByte(claimed, 0) {
		t.Fatal("media standby bypassed revocation")
	}
}

func TestLANStreamKeepsOneStandbyAcrossSwitches(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		t.Run(fmt.Sprintf("quiet=%v", quiet), func(t *testing.T) {
			ip := net.IPv4(127, 0, 0, 1)
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
			if err != nil {
				t.Skip(err)
			}
			defer listener.Close()
			e, p, cert := tailFixture(t)
			must(t, e.SetRoute(p.Pin, "auto"))
			dir := t.TempDir()
			for _, name := range []string{"first.mp4", "second.mp4"} {
				must(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0600))
			}
			must(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "Movies", Path: dir}))
			roots, _ := visible(t, e.d, p, "quiet", "", 0)
			items, _ := visible(t, e.d, p, "quiet", roots[0].id, 0)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			defer func() { cancel(); <-done }()
			r := route{local: ip, remote: ip}
			go func() {
				defer close(done)
				if quiet {
					e.d.quietInbox(ctx, p, r, tailStandby, nil, &inboxHealth{}, func() {}, nil)
				} else {
					e.d.serveInboxTarget(ctx, inboxTarget{route: r, idle: ctx}, p, nil)
				}
			}()
			open := func(c *tls.Conn, item visibleEntry) {
				t.Helper()
				_, err := c.Write(standbyBytes(frameOffer, tailBrowse))
				must(t, err)
				if !expectStandby(c, frameAccept, tailBrowse) {
					t.Fatal("no reply")
				}
				_, err = c.Write(binary.BigEndian.AppendUint32(append([]byte{streamFile, byte(len(item.id))}, item.id...), 0))
				must(t, err)
			}
			playing := acceptLANStandby(t, listener, e.d, cert)
			for i := range 4 {
				item := items[i%len(items)]
				open(playing, item)
				if readBlock(t, playing, 17)[0] != streamFile {
					t.Fatal("stream denied")
				}
				spare := acceptLANStandby(t, listener, e.d, cert)
				requestRange(t, playing, 0, int(item.size))
				if string(readBlock(t, playing, 4+int(item.size))[4:]) != item.name {
					t.Fatal("wrong file")
				}
				expectNoStandby(t, listener, 50*time.Millisecond)
				playing.Close()
				playing = spare
			}
			must(t, e.RevokeFolder(p.Pin, roots[0].id))
			open(playing, items[0])
			if !replyByte(playing, 0) {
				t.Fatal("standby bypassed revocation")
			}
			playing.Close()
		})
	}
}

func TestFolderDurationPreservesScopeAndRejectsStaleUpdates(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, ""))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "Design", Path: t.TempDir()}))
	list, err := e.Folders(p.Pin)
	must(t, err)
	original := list[0]
	before := original
	for _, duration := range []time.Duration{time.Hour, 10 * time.Minute, 24 * time.Hour, 0} {
		after := original
		if duration != 0 {
			after.Until = time.Now().Add(duration).UnixMilli()
		}
		must(t, e.UpdateFolder(p.Pin, before, after))
		if e.UpdateFolder(p.Pin, before, original) == nil {
			t.Fatal("stale update accepted")
		}
		got, err := e.Folders(p.Pin)
		must(t, err)
		if len(got) != 1 || got[0] != after {
			t.Fatal(got)
		}
		before = after
	}
}
