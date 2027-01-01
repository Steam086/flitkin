package core

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

func pacedStreamPort(t *testing.T, target net.Addr) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	_, port, err := net.SplitHostPort(l.Addr().String())
	must(t, err)
	type packet struct {
		due  time.Time
		body []byte
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		client, err := l.Accept()
		if err != nil {
			return
		}
		defer client.Close()
		server, err := net.DialTimeout("tcp4", target.String(), 3*time.Second)
		if err != nil {
			t.Error(err)
			return
		}
		defer server.Close()
		done := make(chan struct{}, 4)
		stop := make(chan struct{})
		forward := func(from, to net.Conn) {
			queue := make(chan packet, 16)
			workers.Go(func() {
				defer func() { done <- struct{}{} }()
				var next time.Time
				for {
					buf := make([]byte, 16<<10)
					n, err := from.Read(buf)
					if n > 0 {
						if now := time.Now(); now.After(next) {
							next = now
						}
						next = next.Add(time.Duration(n) * 800 * time.Nanosecond)
						select {
						case queue <- packet{next.Add(50 * time.Millisecond), buf[:n]}:
						case <-stop:
							return
						}
					}
					if err != nil {
						return
					}
				}
			})
			workers.Go(func() {
				defer func() { done <- struct{}{} }()
				for {
					select {
					case p := <-queue:
						time.Sleep(time.Until(p.due))
						if _, err := to.Write(p.body); err != nil {
							return
						}
					case <-stop:
						return
					}
				}
			})
		}
		forward(client, server)
		forward(server, client)
		select {
		case <-done:
		case <-t.Context().Done():
		}
		close(stop)
	})
	t.Cleanup(func() { l.Close(); workers.Wait() })
	return port
}

func openStream(t *testing.T, d *desktop, p device, id string, tail bool) net.Conn {
	t.Helper()
	server, client := net.Pipe()
	finished := make(chan struct{})
	t.Cleanup(func() { client.Close(); <-finished })
	client.SetDeadline(time.Now().Add(3 * time.Second))
	ctx := t.Context()
	go func() {
		defer close(finished)
		defer server.Close()
		if tail {
			d.browse(ctx, server, p, true)
		} else {
			d.quietOffer(ctx, server, p, "", nil)
		}
	}()
	if !tail {
		_, err := client.Write(standbyBytes(frameOffer, tailBrowse))
		must(t, err)
	}
	if !expectStandby(client, frameAccept, tailBrowse) {
		t.Fatal("no offer")
	}
	_, err := client.Write(binary.BigEndian.AppendUint32(append([]byte{streamFile, byte(len(id))}, id...), 0))
	must(t, err)
	return client
}

func TestStreamPipelinedRangesKeepWireOrder(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "movie")
	must(t, err)
	defer f.Close()
	body := make([]byte, 3*streamBlock+11)
	for i := range body {
		body[i] = byte(i % 251)
	}
	_, err = f.Write(body)
	must(t, err)
	info, err := f.Stat()
	must(t, err)
	requests := [][2]int{{0, 16 << 10}, {streamBlock, streamBlock}, {2 * streamBlock, streamBlock},
		{17, streamBlock}, {len(body) - 7, 7}, {1, 1}, {8, 64 << 10}, {42, 16 << 10}}
	var packet []byte
	for _, r := range requests {
		packet = binary.BigEndian.AppendUint64(packet, uint64(r[0]))
		packet = binary.BigEndian.AppendUint32(packet, uint32(r[1]))
	}
	server, client := net.Pipe()
	defer client.Close()
	must(t, client.SetDeadline(time.Now().Add(3*time.Second)))
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		done <- serveStream(t.Context(), server, f, info, false)
	}()
	readBlock(t, client, 17)
	sent := make(chan error, 1)
	go func() {
		_, err := client.Write(packet)
		sent <- err
	}()
	for _, r := range requests {
		frame := readBlock(t, client, 4+r[1])
		if int(binary.BigEndian.Uint32(frame)) != r[1] || !bytes.Equal(frame[4:], body[r[0]:r[0]+r[1]]) {
			t.Fatalf("wrong frame at %d length %d", r[0], r[1])
		}
	}
	must(t, <-sent)
	_, err = client.Write(packet[:11])
	must(t, err)
	client.Close()
	if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
}

type blockedStream struct {
	net.Conn
	writing chan struct{}
}

func (c blockedStream) Write(p []byte) (int, error) {
	if len(p) > 17 {
		close(c.writing)
	}
	return c.Conn.Write(p)
}

func TestStreamRevokeWhileResponseBlocked(t *testing.T) {
	e, peer, _ := tailFixture(t)
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "movie"), make([]byte, streamBlock), 0600))
	must(t, e.GrantFolder(peer.Pin, api.FolderGrant{Path: dir, Name: "videos", Tail: true}))
	roots, _ := visible(t, e.d, peer, "tail", "", 0)
	list, _ := visible(t, e.d, peer, "tail", roots[0].id, 0)
	id := list[0].id
	server, client := net.Pipe()
	defer client.Close()
	must(t, client.SetDeadline(time.Now().Add(3*time.Second)))
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		defer server.Close()
		done <- e.d.browse(t.Context(), blockedStream{server, started}, peer, true)
	}()
	if !expectStandby(client, frameAccept, tailBrowse) {
		t.Fatal("no offer")
	}
	_, err := client.Write(binary.BigEndian.AppendUint32(append([]byte{streamFile, byte(len(id))}, id...), 0))
	must(t, err)
	readBlock(t, client, 17)
	requestRange(t, client, 0, streamBlock)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no response")
	}
	start := time.Now()
	must(t, e.RevokeFolder(peer.Pin, roots[0].id))
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("unexpected successful write")
		}
		t.Logf("revoke to blocked writer exit: %v", time.Since(start))
	case <-time.After(2 * time.Second):
		t.Fatal("stream still blocked after grant revocation")
	}
	expectClosed(t, client)
}

func requestRange(t *testing.T, c net.Conn, at int64, size int) {
	t.Helper()
	req := binary.BigEndian.AppendUint64(nil, uint64(at))
	_, err := c.Write(binary.BigEndian.AppendUint32(req, uint32(size)))
	must(t, err)
}

func expectClosed(t *testing.T, c net.Conn) {
	t.Helper()
	if n, err := c.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("expected EOF, got %d, %v", n, err)
	}
}

func TestStreamSeekRevokeAndAccess(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	const at = 5<<30 + 3
	f, err := os.Create(filepath.Join(dir, "movie.mkv"))
	must(t, err)
	_, err = f.WriteString("head")
	must(t, err)
	_, err = f.WriteAt([]byte("tail"), at)
	must(t, err)
	must(t, f.Close())
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "电影"}))
	roots, _ := visible(t, e.d, p, "quiet", "", 0)
	list, _ := visible(t, e.d, p, "quiet", roots[0].id, 0)
	id := list[0].id
	if !replyByte(openStream(t, e.d, p, id, true), 0) {
		t.Fatal("LAN-only stream via tail")
	}
	if !replyByte(openStream(t, e.d, p, roots[0].id, false), 0) {
		t.Fatal("streamed directory")
	}
	c := openStream(t, e.d, p, id, false)
	header := readBlock(t, c, 17)
	if header[0] != streamFile || binary.BigEndian.Uint64(header[1:]) != at+4 || int64(binary.BigEndian.Uint64(header[9:])) != list[0].modified {
		t.Fatal(header)
	}
	for _, r := range []struct {
		off  int64
		data string
	}{{at, "tail"}, {0, "head"}, {at + 2, "il"}} {
		requestRange(t, c, r.off, len(r.data))
		b := readBlock(t, c, 4+len(r.data))
		if int(binary.BigEndian.Uint32(b)) != len(r.data) || string(b[4:]) != r.data {
			t.Fatal(b)
		}
	}
	log, err := e.FolderActivity(p.Pin, false)
	must(t, err)
	if len(log) != 2 || log[0].Action != "fk:action.stream" {
		t.Fatal(log)
	}
	must(t, e.RevokeFolder(p.Pin, roots[0].id))
	expectClosed(t, c)
	if !replyByte(openStream(t, e.d, p, id, false), 0) {
		t.Fatal("reused revoked handle")
	}
}

func TestStreamRejectInvalidRangesAndChangedFile(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "video.mp4")
	must(t, os.WriteFile(path, make([]byte, streamBlock+1), 0600))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "videos", Tail: true}))
	roots, _ := visible(t, e.d, p, "tail", "", 0)
	list, _ := visible(t, e.d, p, "tail", roots[0].id, 0)
	for _, r := range []struct {
		off int64
		n   int
	}{{-1, 1}, {1<<63 - 1, 2}, {0, 0}, {0, streamBlock + 1}, {streamBlock, 2}, {0, 1}} {
		c := openStream(t, e.d, p, list[0].id, true)
		readBlock(t, c, 17)
		if r.off == 0 && r.n == 1 {
			must(t, os.Truncate(path, 2))
		}
		requestRange(t, c, r.off, r.n)
		expectClosed(t, c)
	}
}

func TestStreamRejectSameSizeChangeBetweenRanges(t *testing.T) {
	e, peer, _ := tailFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "movie")
	must(t, os.WriteFile(path, []byte("original"), 0600))
	must(t, e.GrantFolder(peer.Pin, api.FolderGrant{Path: dir, Name: "videos", Tail: true}))
	roots, _ := visible(t, e.d, peer, "tail", "", 0)
	list, _ := visible(t, e.d, peer, "tail", roots[0].id, 0)
	c := openStream(t, e.d, peer, list[0].id, true)
	readBlock(t, c, 17)
	requestRange(t, c, 0, 4)
	if got := readBlock(t, c, 8); string(got[4:]) != "orig" {
		t.Fatal(got)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	must(t, err)
	_, err = f.WriteAt([]byte("edit"), 4)
	must(t, err)
	must(t, f.Close())
	modified := time.UnixMilli(list[0].modified).Add(-time.Minute)
	must(t, os.Chtimes(path, modified, modified))
	requestRange(t, c, 4, 4)
	expectClosed(t, c)
}

type interruptedRange struct {
	net.Conn
	failure error
}

func (c interruptedRange) Write(p []byte) (int, error) {
	if len(p) > 17 {
		return 0, c.failure
	}
	return c.Conn.Write(p)
}

func TestStreamInterruptedWriteRearmsOnlyAfterAnAuthorizedRange(t *testing.T) {
	f, info := streamFixture(t)
	for _, tc := range []struct {
		failure         error
		lanVideo, rearm bool
	}{
		{syscall.EPIPE, true, true}, {syscall.ECONNRESET, true, true}, {syscall.EPIPE, false, false},
		{os.ErrDeadlineExceeded, true, false}, {io.ErrShortWrite, true, false},
	} {
		a, b := net.Pipe()
		must(t, b.SetDeadline(time.Now().Add(3*time.Second)))
		done := make(chan error, 1)
		go func() {
			defer a.Close()
			done <- serveStream(t.Context(), interruptedRange{a, tc.failure}, f, info, tc.lanVideo)
		}()
		readBlock(t, b, 17)
		requestRange(t, b, 0, streamBlock)
		err := <-done
		b.Close()
		if (err == nil) != tc.rearm {
			t.Errorf("write failure %v: got %v", tc.failure, err)
		}
	}
}

func TestStreamStartupCheckpointsShareOneTaskAndExcludeTheFileName(t *testing.T) {
	e, peer, _ := tailFixture(t)
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "privateMarker.mp4"), []byte("video"), 0600))
	must(t, e.GrantFolder(peer.Pin, api.FolderGrant{Path: dir, Name: "Movies", Tail: true}))
	roots, _ := visible(t, e.d, peer, "tail", "", 0)
	items, _ := visible(t, e.d, peer, "tail", roots[0].id, 0)
	logs := transferLogs(t, func() {
		t.Run("two ranges", func(t *testing.T) {
			c := openStream(t, e.d, peer, items[0].id, true)
			readBlock(t, c, 17)
			for offset := range 2 {
				requestRange(t, c, int64(offset), 1)
				readBlock(t, c, 5)
			}
		})
	})
	var stages []string
	var task uint32
	for _, row := range logs {
		if row.Event != diag.StreamRequest || row.Stage == "" {
			continue
		}
		if row.Task == 0 || task != 0 && row.Task != task {
			t.Fatal("missing or mismatched stream task")
		}
		task = row.Task
		stages = append(stages, row.Stage)
	}
	if !slices.Equal(stages, []string{"open", "write"}) {
		t.Fatalf("unexpected stream stages: %v", stages)
	}
}
