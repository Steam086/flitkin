package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/ipc"
)

func readVideo(t *testing.T, link string, off int64, n int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", link, nil)
	must(t, err)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+int64(n)-1))
	client := http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal("player could not read video")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	must(t, err)
	if resp.StatusCode != 206 || len(b) != n {
		t.Fatal("unexpected video response", resp.StatusCode, len(b))
	}
	return b
}

func androidFolderPeer(t *testing.T, method string) (context.Context, *Engine, device, func(), func()) {
	t.Helper()
	root, env, e, p, l := tailInteropFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 95*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "./gradlew", "testDebugUnitTest", "--tests", "*FolderServerTest."+method, "--rerun")
	cmd.Dir = "../../../android"
	cmd.Env = append(env, "FLITKIN_PLAYBACK_FIXTURE="+root)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	must(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); l.Close() }()
	var wg sync.WaitGroup
	t.Cleanup(func() { e.Close(); wg.Wait() })
	accept := func() {
		t.Helper()
		raw, err := l.Accept()
		if err != nil {
			t.Fatalf("Android fixture: %v %s", <-done, log.String())
		}
		wg.Go(func() { e.serveTail(sampleConn{raw}) })
	}
	wait := func() {
		t.Helper()
		if err := <-done; err != nil {
			t.Fatal(err, log.String())
		}
	}
	return ctx, e, p, accept, wait
}

func TestInteropPlayback(t *testing.T) {
	ctx, e, p, accept, wait := androidFolderPeer(t, "desktopPlayback")
	accept()
	roots, err := e.Browse(ctx, p.Pin, api.BrowseRequest{})
	must(t, err)
	if len(roots.Items) != 1 || !roots.Media {
		t.Fatal("missing media grant", roots)
	}
	parent := roots.Items[0].ID
	list := func(name string) api.FolderItem {
		t.Helper()
		accept()
		page, err := e.Browse(ctx, p.Pin, api.BrowseRequest{Parent: parent})
		must(t, err)
		if len(page.Items) != 1 || page.Items[0].Name != name || !page.Media {
			t.Fatal("unexpected folder", page)
		}
		return page.Items[0]
	}
	photo := list("sample.png")
	accept()
	art, err := e.Artwork(ctx, p.Pin, api.ArtworkRequest{Parent: parent, Tail: true, Size: api.Preview, Items: []api.FolderItem{photo}})
	must(t, err)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(art[0].JPEG))
	must(t, err)
	if cfg.Width != 640 || cfg.Height != 480 {
		t.Fatal("wrong Android preview size", cfg)
	}
	video := list("sample.mkv")
	accept()
	start, err := e.StartPlayback(p.Pin, video)
	must(t, err)
	for _, r := range []struct {
		off int64
		n   int
	}{{0, 79}, {video.Size - 313, 313}, {33, 2*streamBlock + 23}, {17, 4096}} {
		b := readVideo(t, start.URL, r.off, r.n)
		for i, v := range b {
			if v != byte((r.off+int64(i))%251) {
				t.Fatal("wrong Android byte", r.off, i)
			}
		}
	}
	must(t, e.StopPlayback(start.Playback.ID))
	wait()
}

func TestPlaybackHeaderAndManifest(t *testing.T) {
	item := api.FolderItem{ID: "ab", Name: "video.mp4", Size: 5<<30 + 11, Modified: 4455}
	valid := binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64([]byte{streamFile}, uint64(item.Size)), uint64(item.Modified))
	for _, tc := range []struct {
		body []byte
		code string
	}{
		{valid, ""}, {valid[:3], "REQUEST_FAILED"}, {[]byte{0}, "ACCESS_LOST"}, {[]byte{1}, "INVALID_STREAM"},
		{append(bytes.Clone(valid[:16]), 0), "FILE_CHANGED"}, {append([]byte{streamFile, 1}, valid[2:]...), "FILE_CHANGED"},
	} {
		c, p := net.Pipe()
		must(t, p.SetDeadline(time.Now().Add(time.Second)))
		sent := make(chan []byte, 1)
		go func() {
			defer p.Close()
			msg := make([]byte, 8)
			io.ReadFull(p, msg)
			sent <- msg
			p.Write(tc.body)
		}()
		err := beginPlayback(t.Context(), c, item)
		c.Close()
		if (err == nil) != (tc.code == "") || err != nil && api.Code(err) != tc.code {
			t.Fatal(err, tc.code)
		}
		if !bytes.Equal(<-sent, []byte{6, 2, 'a', 'b', 0, 0, 0, 0}) {
			t.Fatal("wrong operation or offset")
		}
	}
	e, p, _ := tailFixture(t)
	for _, item := range []api.FolderItem{
		{ID: "a", Name: "dir.mp4", Size: -1}, {ID: "a", Name: "empty.mov", Size: 0}, {ID: "a", Name: "large.avi", Size: 64<<30 + 1},
		{ID: "a", Name: "image.png", Size: 1}, {ID: "a", Name: "../bad.ts", Size: 1}, {ID: "../id", Name: "test.mp4", Size: 100},
		{ID: "a", Name: "test.mp4", Size: 100, Modified: -3},
	} {
		if _, err := e.StartPlayback(p.Pin, item); err == nil {
			t.Fatal("invalid playback accepted", item)
		}
	}
}

func TestPlaybackIPC(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	l, err := ipc.Listen(dir)
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() { l.Serve(ctx, e) })
	defer func() { cancel(); l.Close(); workers.Wait() }()
	window, err := ipc.New(dir)
	must(t, err)
	video := api.FolderItem{ID: "Movie", Name: "test.mkv", Size: 700}
	first, err := window.StartPlayback(p.Pin, video)
	must(t, err)
	checkUpdateIdle(t, e, false)
	reopened, err := ipc.New(dir)
	must(t, err)
	state, err := reopened.Snapshot()
	must(t, err)
	b, err := json.Marshal(state)
	must(t, err)
	if state.Playback == nil || *state.Playback != first.Playback || bytes.Contains(b, []byte(strings.Split(first.URL, "/")[3])) {
		t.Fatal("lost stream or leaked read URL")
	}
	if _, err := reopened.StartPlayback(p.Pin, video); api.Code(err) != "BUSY" {
		t.Fatal("overwrote active stream", err)
	}
	must(t, reopened.StopPlayback(first.Playback.ID))
	checkUpdateIdle(t, e, true)
	second, err := reopened.StartPlayback(p.Pin, video)
	must(t, err)
	must(t, window.StopPlayback(first.Playback.ID))
	state, err = window.Snapshot()
	must(t, err)
	if state.Playback == nil || state.Playback.ID != second.Playback.ID || first.URL == second.URL {
		t.Fatal("late stop killed new session")
	}
	e.mu.Lock()
	stopped := e.playback.done
	e.mu.Unlock()
	must(t, e.Forget(p.Pin))
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("forget left stream running")
	}
	checkUpdateIdle(t, e, true)
	if _, err := window.StartPlayback(p.Pin, video); err == nil {
		t.Fatal("unpaired peer accepted")
	}
}

func TestDesktopMediaLAN(t *testing.T) {
	ip := manualTestIP(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host, err := loadDesktop(t.TempDir())
	must(t, err)
	client, err := loadDesktop(t.TempDir())
	must(t, err)
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP(ip)})
	must(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	a := device{Pin: fingerprint(client.cert.Certificate[0]), Name: "Viewer", IP: ip, Port: port, Bind: ip}
	b := device{Pin: fingerprint(host.cert.Certificate[0]), Name: "Source", IP: ip, Port: port}
	must(t, host.save(a))
	must(t, client.save(b))
	h := &Engine{d: host, ctx: ctx, phones: map[string]*controller{a.Pin: {ctx: ctx, phone: a}}}
	g := &Engine{d: client, ctx: ctx, phones: map[string]*controller{b.Pin: {ctx: ctx, phone: b}}}
	dir := t.TempDir()
	makeThumbnailImage(t, filepath.Join(dir, "Photo.jpg"), 640, 480)
	body := bytes.Repeat([]byte("0123456789abcdef"), streamBlock)
	must(t, os.WriteFile(filepath.Join(dir, "Movie.mp4"), body, 0600))
	must(t, h.GrantFolder(a.Pin, api.FolderGrant{Path: dir, Name: "Media"}))
	peer := newReversePeer(ctx, a)
	peer.overlay = false
	var sessions computerSessions
	stopped := make(chan struct{})
	go func() { defer close(stopped); h.acceptLinks(ctx, l, peer, nil, &sessions) }()
	defer func() { cancel(); l.Close(); <-stopped; sessions.workers.Wait(); g.wg.Wait() }()
	roots, err := g.Browse(ctx, b.Pin, api.BrowseRequest{})
	must(t, err)
	if !roots.Media || len(roots.Items) != 1 {
		t.Fatal("missing grant or negotiation", roots)
	}
	parent := roots.Items[0].ID
	page, err := g.Browse(ctx, b.Pin, api.BrowseRequest{Parent: parent})
	must(t, err)
	if !page.Media || len(page.Items) != 2 {
		t.Fatal(page)
	}
	art, err := g.Artwork(ctx, b.Pin, api.ArtworkRequest{Parent: parent, Items: page.Items[1:], Size: api.Detail})
	must(t, err)
	if len(art) != 1 || len(art[0].JPEG) == 0 || art[0].Width != 640 {
		t.Fatal("no media detail")
	}
	item := page.Items[0]
	start, err := g.StartPlayback(b.Pin, item)
	must(t, err)
	for _, off := range []int64{17, 2800011, 77777, 1448899} {
		got := readVideo(t, start.URL, off, streamBlock+11)
		if !bytes.Equal(got, body[off:off+int64(len(got))]) {
			t.Fatal("wrong content", off)
		}
	}
	g.mu.Lock()
	done := g.playback.done
	g.mu.Unlock()
	must(t, h.RevokeFolder(a.Pin, parent))
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stream survived revocation")
	}
	if resp, err := http.Get(start.URL); err == nil {
		resp.Body.Close()
		t.Fatal("cached range still readable")
	}
	checkUpdateIdle(t, g, true)
	for _, e := range []*Engine{h, g} {
		rows, err := e.History()
		must(t, err)
		if len(rows) != 0 {
			t.Fatal("playback recorded a download")
		}
	}
}

func TestPlaybackTrace(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	l, err := ipc.Listen(dir)
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() { l.Serve(ctx, e) })
	defer func() { cancel(); l.Close(); workers.Wait() }()
	window, err := ipc.New(dir)
	must(t, err)
	diag.Run(dir, diag.Desktop, func() int {
		launch, err := window.StartPlayback(p.Pin, api.FolderItem{ID: "Movie", Name: "private-video.mkv", Size: 700})
		must(t, err)
		must(t, window.StopPlayback(launch.Playback.ID))
		return 0
	})
	raw, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "desktop-0.jsonl"))
	must(t, err)
	var request, session uint64
	dec := json.NewDecoder(bytes.NewReader(raw))
	for dec.More() {
		var row struct {
			Event, Stage, Status string
			Trace                uint64
		}
		must(t, dec.Decode(&row))
		if row.Event == "ipc.request" && row.Stage == "playback" {
			request = row.Trace
		}
		if row.Event == "stream.session" && row.Status != "begin" {
			session = row.Trace
		}
	}
	if request == 0 || request != session || bytes.Contains(raw, []byte("private-video")) {
		t.Fatalf("playback trace mismatch %d %d", request, session)
	}
}
