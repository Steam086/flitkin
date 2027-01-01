package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/ipc"
)

func TestManualEndpoint(t *testing.T) {
	for _, ip := range []string{"192.168.1.10", "2001:db8::2"} {
		addr, err := (api.JoinRequest{IP: ip, Port: "40620", Code: "012345"}).Endpoint()
		must(t, err)
		if addr.Port() != 40620 || addr.Addr().String() != ip {
			t.Fatal("wrong address")
		}
	}
	for _, ip := range []string{"", "example.com", "127.0.0.1", "::1", "100.64.1.1", "fd7a:115c:a1e0::1", "203.0.113.8", "::ffff:192.168.1.1", "2001:db8::2%en0"} {
		if _, err := (api.JoinRequest{IP: ip, Port: "40620", Code: "012345"}).Endpoint(); err == nil {
			t.Errorf("accepted %q", ip)
		}
	}
	for _, in := range [][2]string{{"0", "123456"}, {"65536", "123456"}, {"53", "12345"}, {"53", "-12345"}, {"53", "1234567"}} {
		if _, err := (api.JoinRequest{IP: "192.168.1.1", Port: in[0], Code: in[1]}).Endpoint(); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}

func manualTestIP(t *testing.T) string {
	t.Helper()
	nets := files.Interfaces()
	if len(nets) == 0 {
		t.Skip("requires a local LAN address")
	}
	return nets[0].IP.String()
}

func testPeer(t *testing.T, dir string) (*ipc.Client, func()) {
	return testPeerWithClipboard(t, dir, nil)
}

func testPeerWithClipboard(t *testing.T, dir string, writes chan<- string) (*ipc.Client, func()) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	l, err := ipc.Listen(dir)
	must(t, err)
	e, err := Start(ctx, dir, dir)
	must(t, err)
	if writes != nil {
		e.d.writeClipboard = func(_ context.Context, body []byte) error {
			writes <- string(body)
			return nil
		}
	}
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, e) }()
	closePeer := sync.OnceFunc(func() {
		stop()
		must(t, <-done)
		l.Close()
		e.Close()
	})
	t.Cleanup(closePeer)
	client, err := ipc.New(dir)
	must(t, err)
	return client, closePeer
}

func TestManualPairAndTransfers(t *testing.T) {
	ip := manualTestIP(t)
	if runtime.GOOS == "darwin" {
		t.Setenv("TMPDIR", "/private/tmp")
	}
	root, err := os.MkdirTemp("", "ll-")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("AppData", root)
	bDir, err := ipc.ConfigDir()
	must(t, err)
	if !strings.HasPrefix(bDir, root+string(filepath.Separator)) {
		t.Fatal("non-isolated config path")
	}
	aDir := filepath.Join(root, "a")
	clipA, clipB := make(chan string, 4), make(chan string, 4)
	a, stopA := testPeerWithClipboard(t, aDir, clipA)
	b, stopB := testPeerWithClipboard(t, bDir, clipB)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	shown := make(chan api.Invite, 1)
	check := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		_, err := a.Pair(ctx, api.PairRequest{IP: ip}, func(i api.Invite) { shown <- i }, func(_ context.Context, _ string, code string) api.PairDecision {
			check <- code
			return api.PairDecision{Allow: true}
		})
		done <- err
	}()
	var inv api.Invite
	select {
	case inv = <-shown:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	q := api.JoinRequest{IP: ip, Port: strconv.Itoa(inv.Port), Code: inv.Code}
	fields := strings.Split(inv.Text, "|")
	if len(fields) != 7 || fields[0] != "FK3" || fields[2] != ip || fields[3] != q.Port || len(fields[5]) != 64 || len(q.Code) != 6 {
		t.Fatal("manual invitation did not share the QR endpoint")
	}
	wrong := q
	wrong.Code = strconv.Itoa((int(q.Code[0]-'0')+1)%10) + q.Code[1:]
	unexpected := func(context.Context, string, string) api.PairDecision {
		t.Error("unexpected prompt")
		return api.PairDecision{}
	}
	if _, err := b.Join(ctx, wrong, unexpected); err == nil {
		t.Fatal("accepted wrong code")
	}
	host, err := b.Join(ctx, q, func(wait context.Context, name, code string) api.PairDecision {
		select {
		case other := <-check:
			return api.PairDecision{Allow: name != "" && len(code) == 6 && code == other, Trusted: true}
		case <-wait.Done():
			return api.PairDecision{}
		}
	})
	must(t, err)
	must(t, <-done)
	if !host.Manual || host.Pin != fields[4] {
		t.Fatal("wrong identity")
	}
	online := func(c *ipc.Client) string {
		t.Helper()
		for ctx.Err() == nil {
			s, err := c.Snapshot()
			must(t, err)
			if !validPin(s.LocalPin) || c == a && s.LocalPin != host.Pin {
				t.Fatal("incorrect local fingerprint")
			}
			if len(s.Devices) != 1 || !s.Devices[0].Manual || len(s.TailIPs) != 0 {
				t.Fatal("unexpected paired devices or route")
			}
			pin := s.Devices[0].Pin
			if s.States[pin].Online && s.States[pin].LANPeer == ip {
				if s.Devices[0].OS != testDesktopOS() {
					t.Fatalf("wrong peer OS over LAN and IPC: %q", s.Devices[0].OS)
				}
				return pin
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("did not connect")
		return ""
	}
	guest := online(a)
	if online(b) != host.Pin || guest == host.Pin {
		t.Fatal("incorrect pins")
	}
	unknown, err := loadDesktop(t.TempDir())
	must(t, err)
	other, err := unknown.dialLAN(ctx, ip, inv.Port, linkALPN, host.Pin)
	if err == nil {
		defer other.Close()
		if _, err := other.Write([]byte{tailProbe}); err == nil && accepted(other) {
			t.Fatal("data port accepted an unpaired client")
		}
	}
	if _, err := b.Join(ctx, q, unexpected); err == nil {
		t.Fatal("reused invitation")
	}
	if a.SetRoute(guest, "auto") == nil || b.SetRoute(host.Pin, "tail") == nil {
		t.Fatal("temporary inviter or unsynced joiner authorized a Tailscale connection")
	}
	for _, c := range []*ipc.Client{a, b} {
		sample, err := c.Diagnose(ctx, online(c), false)
		must(t, err)
		if sample.Origin != "fk:route.lan" || sample.Micros < 1 {
			t.Fatal("wrong diagnostic")
		}
	}
	initial, err := a.Snapshot()
	must(t, err)
	if initial.Devices[0].Expires == 0 || host.Expires != 0 {
		t.Fatal("trust choices crossed devices")
	}
	if a.SetClipboard(guest, true) == nil {
		t.Fatal("temporary computer granted clipboard access")
	}
	var batch []api.File
	for _, name := range []string{"one.txt", "二.txt"} {
		path := filepath.Join(root, name)
		must(t, os.WriteFile(path, []byte(name), 0600))
		batch = append(batch, api.File{Path: path})
	}
	for _, allow := range []bool{false, true} {
		id, err := b.Submit(host.Pin, batch, false)
		must(t, err)
		prompted := false
		for {
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			state, err := a.Snapshot()
			must(t, err)
			if request := state.Offer; request != nil {
				if prompted || request.Pin != guest || len(request.Files) != 2 || request.Files[1].Name != "二.txt" || request.Files[0].Size != 7 {
					t.Fatal("incorrect preview", request)
				}
				if entries, _ := os.ReadDir(filepath.Join(root, "Downloads", "FlitKin")); len(entries) != 0 {
					t.Fatal("file before consent")
				}
				if a.Decide("stale", true) == nil {
					t.Fatal("stale approval")
				}
				second, err := ipc.New(aDir)
				must(t, err)
				decisions := make(chan error, 2)
				for _, client := range []*ipc.Client{a, second} {
					go func() { decisions <- client.Decide(request.ID, allow) }()
				}
				if (<-decisions == nil) == (<-decisions == nil) {
					t.Fatal("approval must succeed exactly once")
				}
				if a.Decide(request.ID, true) == nil {
					t.Fatal("duplicate decision")
				}
				prompted = true
			}
			j, err := b.Job(id, 0)
			must(t, err)
			if j.Done {
				if !prompted || allow && (j.Error != "" || len(j.Results) != 2) || !allow && (j.Error != "fk:transfer.declined" || len(j.Results) != 1) {
					t.Fatal("unexpected outcome", j)
				}
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if a.GrantFolder(guest, api.FolderGrant{Path: t.TempDir(), Name: "临时设备"}) == nil {
		t.Fatal("temporary peer granted folders")
	}
	must(t, a.SetTrusted(guest, true))
	online(a)
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "测试.png"), []byte("preview"), 0600))
	must(t, a.GrantFolder(guest, api.FolderGrant{Path: dir, Name: "测试"}))
	roots, err := b.Browse(ctx, host.Pin, api.BrowseRequest{})
	must(t, err)
	if len(roots.Items) != 1 {
		t.Fatal(roots)
	}
	page, err := b.Browse(ctx, host.Pin, api.BrowseRequest{Parent: roots.Items[0].ID})
	must(t, err)
	if len(page.Items) != 1 {
		t.Fatal(page)
	}
	preview, err := b.Browse(ctx, host.Pin, api.BrowseRequest{File: &page.Items[0], Preview: true})
	must(t, err)
	if string(preview.Preview) != "preview" {
		t.Fatal("bad IPC preview")
	}
	visits, err := a.FolderActivity(guest, false)
	must(t, err)
	if len(visits) != 2 {
		t.Fatal(visits)
	}
	takeOver := func(req api.Batch) api.Job {
		t.Helper()
		submitter, err := ipc.New(bDir)
		must(t, err)
		id, err := submitter.SubmitBatch(host.Pin, req)
		must(t, err)
		submitter = nil
		observer, err := ipc.New(bDir)
		must(t, err)
		list, err := observer.Jobs()
		must(t, err)
		if list[0].ID != id {
			t.Fatal(list)
		}
		for ctx.Err() == nil {
			j, err := observer.Job(id, 0)
			must(t, err)
			if j.Done {
				if j.Error != "" || len(j.Results) != j.Count {
					t.Fatal(j)
				}
				for _, r := range j.Results {
					if r.Status != confirmed || r.Route != "fk:route.lan" {
						t.Fatal(r)
					}
				}
				return j
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal(ctx.Err())
		return api.Job{}
	}
	// Exercise a path spelling that changes when the inbox is resolved.
	selected := t.TempDir() + string(filepath.Separator) + "."
	if b.SetInbox(filepath.Join(selected, "missing")) == nil {
		t.Fatal("missing inbox accepted")
	}
	inbox, err := filepath.EvalSymlinks(selected)
	must(t, err)
	must(t, b.SetInbox(selected))
	down := takeOver(api.Batch{Kind: api.Download, Items: []api.FolderItem{page.Items[0], page.Items[0]}})
	if len(down.Results) != 2 {
		t.Fatal("missing download receipts")
	}
	for i, name := range []string{"测试.png", "测试 (1).png"} {
		r := down.Results[i]
		if r.Name != name || r.Path != filepath.Join(inbox, name) || !filesAreEqual(r.Path, filepath.Join(selected, name)) {
			t.Fatalf("download %d does not match the selected inbox or filename", i)
		}
		data, err := os.ReadFile(r.Path)
		must(t, err)
		if string(data) != "preview" || r.Size != int64(len(data)) {
			t.Fatalf("download %d has incorrect contents or size", i)
		}
	}
	if filesAreEqual(down.Results[0].Path, down.Results[1].Path) {
		t.Fatal("downloads refer to the same file")
	}
	if _, err = b.Browse(ctx, host.Pin, api.BrowseRequest{Parent: roots.Items[0].ID, Upload: batch[0].Path}); err == nil {
		t.Fatal("read-only upload")
	}
	must(t, a.RevokeFolder(guest, roots.Items[0].ID))
	must(t, a.GrantFolder(guest, api.FolderGrant{Path: dir, Name: "投递", Access: api.DropOnly}))
	roots, err = b.Browse(ctx, host.Pin, api.BrowseRequest{})
	must(t, err)
	if len(roots.Items) != 1 || roots.Items[0].Access() != api.DropOnly {
		t.Fatal(roots)
	}
	drop := roots.Items[0].ID
	if _, err = b.Browse(ctx, host.Pin, api.BrowseRequest{Parent: drop}); err == nil {
		t.Fatal("listed dropbox")
	}
	if _, err = b.Browse(ctx, host.Pin, api.BrowseRequest{Parent: drop, Mkdir: "new"}); err == nil {
		t.Fatal("created dropbox directory")
	}
	receivedFile, err := b.Browse(ctx, host.Pin, api.BrowseRequest{Parent: drop, Upload: batch[0].Path})
	must(t, err)
	if receivedFile.Saved == filepath.Base(batch[0].Path) {
		t.Fatal("drop receipt exposes name availability")
	}
	savedData, err := os.ReadFile(filepath.Join(dir, receivedFile.Saved))
	must(t, err)
	if string(savedData) != "one.txt" {
		t.Fatal("bad IPC folder upload")
	}
	up := takeOver(api.Batch{Kind: api.Upload, Parent: drop, Files: batch})
	if up.Results[0].Name == "one.txt" {
		t.Fatal("unrandomized receipt")
	}
	takeOver(api.Batch{Kind: api.Upload, Remote: []string{"/投递"}, Files: batch})
	if _, err = b.Remote(ctx, host.Pin, api.RemoteRequest{Op: "ls", Paths: []string{"/投递"}}); api.Code(err) != "ACCESS_DENIED" {
		t.Fatal(err)
	}
	must(t, a.RevokeFolder(guest, drop))
	nested := t.TempDir()
	must(t, a.GrantFolder(guest, api.FolderGrant{Path: nested, Name: "共享", Access: api.AddFiles}))
	remote := func(op, path string) api.FolderPage {
		t.Helper()
		page, err := b.Remote(ctx, host.Pin, api.RemoteRequest{Op: op, Paths: []string{path}})
		must(t, err)
		return page
	}
	dest := "/共享/子 目录"
	remote("mkdir", dest)
	takeOver(api.Batch{Kind: api.Upload, Remote: []string{dest}, Files: batch, Wait: true})
	if len(remote("ls", dest).Items) != 2 {
		t.Fatal("missing remote files")
	}
	takeOver(api.Batch{Kind: api.Download, Remote: []string{dest + "/one.txt", dest + "/二.txt"}})
	favorite := exerciseTree(t, ctx, b, host.Pin, nested, inbox)
	must(t, a.RevokeFolder(guest, remote("ls", "/").Items[0].ID))
	must(t, a.GrantFolder(guest, api.FolderGrant{Name: "共享", Path: nested}))
	cliResult(t, ctx, "ACCESS_LOST", "remote", "ls", "@"+favorite)
	must(t, a.RevokeFolder(guest, remote("ls", "/").Items[0].ID))
	online(a)
	for _, tc := range []struct {
		sender, receiver *ipc.Client
		writes           <-chan string
	}{{b, a, clipA}, {a, b, clipB}} {
		before, err := tc.receiver.History()
		must(t, err)
		out, in := online(tc.sender), online(tc.receiver)
		text := "  中文🌉\n第二行  "
		if err := tc.sender.SendClipboard(ctx, out, text); err == nil || err.Error() != "fk:clipboard.allow" {
			t.Fatal("unexpected permission reply", err)
		}
		for range 10 {
			for client, pin := range map[*ipc.Client]string{tc.sender: out, tc.receiver: in} {
				s, err := client.Snapshot()
				must(t, err)
				if state := s.States[pin]; !state.Online || state.Offline || state.LANPeer != ip {
					t.Fatalf("clipboard denial changed presence (sender=%t): %+v", client == tc.sender, state)
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		must(t, tc.receiver.SetClipboard(in, true))
		must(t, tc.sender.SendClipboard(ctx, online(tc.sender), text))
		select {
		case got := <-tc.writes:
			if got != text {
				t.Fatal("clipboard text changed")
			}
		default:
			t.Fatal("no clipboard write")
		}
		must(t, tc.receiver.SetClipboard(in, false))
		if err := tc.sender.SendClipboard(ctx, online(tc.sender), text); err == nil || err.Error() != "fk:clipboard.allow" {
			t.Fatal("revocation failed", err)
		}
		after, err := tc.receiver.History()
		must(t, err)
		if len(before) != len(after) || len(tc.writes) != 0 {
			t.Fatal("unexpected clipboard history or write")
		}
	}
	send := func(c *ipc.Client, name string) {
		t.Helper()
		path := filepath.Join(root, name)
		payload := strings.Repeat(name, 20000)
		must(t, os.WriteFile(path, []byte(payload), 0600))
		id, err := c.Submit(online(c), []api.File{{Path: path}}, false)
		must(t, err)
		for ctx.Err() == nil {
			j, err := c.Job(id, 0)
			must(t, err)
			if j.Done {
				if j.Error != "" || len(j.Results) != 1 || j.Results[0].Status != confirmed || j.Results[0].Route != "fk:route.lan" || j.Results[0].Digest != fingerprint([]byte(payload)) {
					t.Fatal("wrong receipt", j.Error)
				}
				dir := filepath.Join(root, "Downloads", "FlitKin")
				if c == a {
					dir = inbox
				}
				data, err := os.ReadFile(filepath.Join(dir, name))
				must(t, err)
				if string(data) != payload {
					t.Fatal("wrong contents")
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(ctx.Err())
	}
	must(t, b.SetAlias("host", host.Pin))
	send(b, "主动发送.txt")
	send(a, "反向发送.txt")
	send(a, "再次发送.txt")
	stopB()
	stopA()
	a, _ = testPeer(t, aDir)
	b, _ = testPeer(t, bDir)
	if online(a) != guest || online(b) != host.Pin {
		t.Fatal("lost pairing after restart")
	}
	snapshot, err := b.Snapshot()
	must(t, err)
	if snapshot.Inbox != inbox || snapshot.Aliases["host"] != host.Pin {
		t.Fatal("settings lost")
	}
	list, err := b.Favorites(ctx, api.FavoriteRequest{Op: "list", Pin: host.Pin})
	must(t, err)
	if len(list) != 1 || list[0].ID != favorite || list[0].Path != "/共享/子 目录" {
		t.Fatal("lost favorite", list)
	}
	cliResult(t, ctx, "", "remote", "favorite", "remove", favorite)
	cliResult(t, ctx, "FAVORITE_NOT_FOUND", "remote", "ls", "@"+favorite)
	must(t, a.Rename(guest, "另一台设备"))
	send(b, "重启后发送.txt")
	state, err := a.Snapshot()
	must(t, err)
	if state.Received == nil || state.Received.Peer != "另一台设备" {
		t.Fatal("rename lost")
	}
	must(t, a.Forget(guest))
	if b.Probe(ctx, host.Pin) == nil || a.Probe(ctx, guest) == nil {
		t.Fatal("revoked pair still usable")
	}
	for _, kind := range []string{api.Send, api.Upload, "tree", api.Download} {
		req := api.Batch{Kind: kind, Wait: true, Files: batch}
		if kind == api.Upload {
			req.Remote = []string{"/共享"}
		}
		if kind == api.Download {
			req.Files = nil
			req.Remote = []string{"/共享/一.txt"}
		}
		if kind == "tree" {
			req = api.Batch{Kind: api.Download, Wait: true, Recursive: true, Remote: []string{"/共享"}}
		}
		id, err := b.SubmitBatch(host.Pin, req)
		must(t, err)
		other, err := ipc.New(bDir)
		must(t, err)
		state, err := other.Snapshot()
		must(t, err)
		if state.Running != id {
			t.Fatal(state.Running)
		}
		if _, err = other.Submit(host.Pin, batch, false); api.Code(err) != "TRANSFER_BUSY" {
			t.Fatal(err)
		}
		want := "CANCELLED"
		if kind == api.Download {
			want = "ACCESS_REVOKED"
			must(t, other.SetTrusted(host.Pin, false))
		} else {
			must(t, other.Cancel(id))
		}
		for {
			j, err := other.Job(id, 0)
			must(t, err)
			if j.Done {
				if j.ErrorCode != want || len(j.Results) > 0 {
					t.Fatal(j)
				}
				break
			}
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestManualCancelDismissesOtherScreen(t *testing.T) {
	ip := manualTestIP(t)
	root, err := os.MkdirTemp("", "ll-")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	a, _ := testPeer(t, filepath.Join(root, "a"))
	b, _ := testPeer(t, filepath.Join(root, "b"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	guest, closeWindow := context.WithCancel(ctx)
	defer closeWindow()
	shown := make(chan api.Invite, 1)
	prompt := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := a.Pair(ctx, api.PairRequest{IP: ip}, func(i api.Invite) { shown <- i }, func(wait context.Context, _, _ string) api.PairDecision {
			close(prompt)
			<-wait.Done()
			return api.PairDecision{}
		})
		done <- err
	}()
	select {
	case inv := <-shown:
		q := api.JoinRequest{IP: ip, Port: strconv.Itoa(inv.Port), Code: inv.Code}
		_, err = b.Join(guest, q, func(wait context.Context, _, _ string) api.PairDecision {
			select {
			case <-prompt:
				closeWindow()
			case <-wait.Done():
			}
			return api.PairDecision{}
		})
		if err == nil || guest.Err() == nil {
			t.Fatal("guest did not cancel")
		}
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; err == nil || ctx.Err() != nil {
		t.Fatal("other confirmation did not close immediately", err)
	}
	for _, c := range []*ipc.Client{a, b} {
		st, err := c.Snapshot()
		must(t, err)
		if len(st.Devices) != 0 {
			t.Fatal("saved canceled pairing")
		}
	}
}

func TestManualRejection(t *testing.T) {
	ip := manualTestIP(t)
	n, err := localNet(ip)
	must(t, err)
	a, err := loadDesktop(t.TempDir())
	must(t, err)
	b, err := loadDesktop(t.TempDir())
	must(t, err)
	for _, mode := range []string{"host declines", "guest declines", "too many attempts"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			i, err := a.invite(n)
			must(t, err)
			defer i.Close()
			done := make(chan error, 1)
			go func() {
				_, err := a.pair(ctx, i, func(context.Context, string, string) api.PairDecision {
					return api.PairDecision{Allow: mode != "host declines", Trusted: true}
				})
				done <- err
			}()
			q := api.JoinRequest{IP: ip, Port: strings.Split(i.text, "|")[3], Code: i.code}
			tries := 1
			if mode == "too many attempts" {
				tries = 5
				q.Code = strconv.Itoa((int(q.Code[0]-'0')+1)%10) + q.Code[1:]
			}
			for range tries {
				if _, err := b.join(ctx, q, func(context.Context, string, string) api.PairDecision {
					return api.PairDecision{Allow: mode != "guest declines", Trusted: true}
				}); err == nil {
					t.Fatal("unexpected join")
				}
			}
			err = <-done
			if err == nil || ctx.Err() != nil || (tries == 1 && !errors.Is(err, errPairCanceled)) {
				t.Fatal("unexpected accept result", err)
			}
			for _, d := range []*desktop{a, b} {
				pairs, err := d.devices()
				must(t, err)
				if len(pairs) != 0 {
					t.Fatal("saved unapproved pair")
				}
			}
		})
	}
}

func TestManualPhone(t *testing.T) {
	t.Run("typed", func(t *testing.T) { manualPhone(t, false) })
	t.Run("bluetooth", func(t *testing.T) { manualPhone(t, true) })
}

func manualPhone(t *testing.T, bluetooth bool) {
	nets := files.Interfaces()
	if len(nets) == 0 || nets[0].IP.To4() == nil {
		t.Skip("requires a private IPv4 address")
	}
	n := nets[0]
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: n.IP, Port: phonePort})
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	must(t, l.SetDeadline(deadline))
	host, err := loadDesktop(t.TempDir())
	must(t, err)
	phone, err := loadDesktop(t.TempDir())
	must(t, err)
	inv, err := host.invite(n)
	must(t, err)
	defer inv.Close()
	inv.code = "012345"
	proto := phoneALPN
	stopped := false
	if bluetooth {
		proto = blePhoneALPN
		inv.bleChallenge = bytes.Repeat([]byte{42}, 16)
		inv.stopDiscovery = func() { stopped = true }
	}
	shown := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		_, err := host.pair(ctx, inv, func(_ context.Context, name, check string) api.PairDecision {
			shown <- check
			return api.PairDecision{Allow: name == "Android" && (!bluetooth || stopped), Trusted: true}
		})
		done <- err
	}()
	invalid := 0
	if bluetooth {
		invalid = 5
	}
	for index := range invalid + 2 {
		code := inv.code
		if index == invalid {
			code = "012346"
		}
		c, err := tls.Dial("tcp", inv.Addr().String(), &tls.Config{Certificates: []tls.Certificate{phone.cert}, InsecureSkipVerify: true, NextProtos: []string{proto}})
		must(t, err)
		defer c.Close()
		must(t, c.SetDeadline(deadline))
		keys, err := phone.manualKeys(c, code, false)
		must(t, err)
		hello := append(keys.join, []byte("\x07Android")...)
		if bluetooth {
			cs := c.ConnectionState()
			challenge := bytes.Clone(inv.bleChallenge)
			if index < invalid {
				challenge[0]++
			}
			proof, err := cs.ExportKeyingMaterial(bleExporter, challenge, 32)
			must(t, err)
			hello = append(proof, hello...)
		}
		_, err = c.Write(hello)
		must(t, err)
		var header [33]byte
		_, err = io.ReadFull(c, header[:])
		if index < invalid || code != inv.code {
			if err == nil || len(shown) != 0 {
				t.Fatal("accepted wrong challenge or code")
			}
			continue
		}
		must(t, err)
		if !bytes.Equal(header[:32], keys.invite) {
			t.Fatal("wrong invitation proof")
		}
		name := make([]byte, header[32])
		_, err = io.ReadFull(c, name)
		must(t, err)
		var until int64
		must(t, binary.Read(c, binary.BigEndian, &until))
		if string(name) != localName() || until != inv.until.Unix() || !accepted(c) || <-shown != keys.check {
			t.Fatal("confirmation mismatch")
		}
		_, err = c.Write([]byte{1})
		must(t, err)
		raw, err := l.Accept()
		must(t, err)
		l.Close()
		probe := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{phone.cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
		defer probe.Close()
		must(t, probe.SetDeadline(deadline))
		if !testOpen(probe, tailProbe, 0) || !bytes.Equal(probe.ConnectionState().PeerCertificates[0].Raw, host.cert.Certificate[0]) {
			t.Fatal("wrong probe")
		}
		_, err = probe.Write(n.IP.To4())
		must(t, err)
		if !accepted(c) {
			t.Fatal("no probe receipt")
		}
		_, err = c.Write([]byte{1})
		must(t, err)
		if !accepted(c) {
			t.Fatal("no commit receipt")
		}
	}
	must(t, <-done)
	saved, err := host.readPair(fingerprint(phone.cert.Certificate[0]))
	must(t, err)
	if saved.Port != 0 || saved.IPv4 != n.IP.String() || saved.Expires != 0 {
		t.Fatal("not a trusted phone")
	}
}
