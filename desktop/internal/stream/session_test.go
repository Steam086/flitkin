package stream

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flitkin/internal/api"
)

func bodyAt(off int64, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((off + int64(i)) % 251)
	}
	return b
}

func sendBlocks(t *testing.T, c net.Conn, size int64, before func(int64, int) bool) {
	defer c.Close()
	var header [12]byte
	for {
		if _, err := io.ReadFull(c, header[:]); err != nil {
			return
		}
		off, n := int64(binary.BigEndian.Uint64(header[:])), int(binary.BigEndian.Uint32(header[8:]))
		if off < 0 || n < 1 || n > Block || off > size-int64(n) {
			t.Error("invalid remote range", off, n)
			return
		}
		if before != nil && !before(off, n) {
			return
		}
		if _, err := c.Write(append(header[8:], bodyAt(off, n)...)); err != nil {
			return
		}
	}
}

func startSession(t *testing.T, size int64, open Open) (*Session, api.PlaybackStart, <-chan struct{}) {
	t.Helper()
	s, launch, err := New(t.Context(), "peer", api.FolderItem{ID: "handle", Name: "private movie.MKV", Size: size}, open)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.Run() }()
	t.Cleanup(func() {
		s.Stop()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("session did not shut down")
		}
	})
	return s, launch, done
}

func request(t *testing.T, method, link string, headers ...string) (int, http.Header, []byte) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, link, nil)
	if err != nil {
		t.Fatal("cannot build request")
	}
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			r.Host = headers[i+1]
		} else {
			r.Header.Add(headers[i], headers[i+1])
		}
	}
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal("request failed")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, b
}

func TestPlayerRangeAndPrivacy(t *testing.T) {
	const size = 3*Block + 123
	var opens atomic.Int32
	s, start, done := startSession(t, size, func(ctx context.Context) (net.Conn, string, error) {
		opens.Add(1)
		c, p := net.Pipe()
		go sendBlocks(t, p, size, nil)
		return c, "LAN", nil
	})
	link := start.URL
	u, err := url.Parse(link)
	if err != nil || u.Hostname() != "127.0.0.1" || strings.Contains(link, start.Playback.ID) || !strings.HasSuffix(link, "/video.mkv") || strings.Contains(link, "private") {
		t.Fatal("unsafe player URL")
	}
	token := strings.Split(u.Path, "/")[1]
	snapshot, _ := json.Marshal(s.Status())
	if len(token) < 24 || bytes.Contains(snapshot, []byte(token)) {
		t.Fatal("missing or leaked read capability")
	}
	started := s.last
	req, _ := http.NewRequestWithContext(t.Context(), "GET", link, strings.NewReader("body"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal("request with a body failed")
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatal("unexpected request body was accepted")
	}
	for _, tc := range []struct {
		method, link string
		status       int
		headers      []string
	}{
		{"GET", link + "?q=1", 404, nil}, {"GET", link + "?", 404, nil}, {"GET", link + "/", 404, nil},
		{"GET", strings.Replace(link, token, "wrong", 1), 404, nil},
		{"GET", link, 404, []string{"Host", "example.test"}},
		{"GET", link, 404, []string{"Origin", "https://example.test"}},
		{"GET", link, 404, []string{"Referer", "https://example.test/"}},
		{"GET", link, 404, []string{"Sec-Fetch-Site", "cross-site"}},
		{"POST", link, 405, nil}, {"OPTIONS", link, 405, nil},
		{"GET", link, 400, []string{"Range", "bytes=1-2", "Range", "bytes=4-"}},
	} {
		code, h, b := request(t, tc.method, tc.link, tc.headers...)
		if code != tc.status || len(b) != 0 || h.Get("Access-Control-Allow-Origin") != "" || h.Get("Content-Range") != "" || h.Get("Content-Type") != "" {
			t.Fatal("invalid response to rejected request", tc.method, code, h)
		}
	}
	for _, bad := range []string{"bytes=1-2,4-8", "items=1-4", "bytes=-", "bytes=0-9223372036854775808", "bytes=+1-", "bytes=1--2", "bytes=1-e", "bytes=999999999999999999999-"} {
		if code, _, _ := request(t, "GET", link, "Range", bad); code != 400 {
			t.Fatal(bad, code)
		}
	}
	for _, bad := range []string{"bytes=-0", "bytes=100-99", fmt.Sprintf("bytes=%d-", size)} {
		if code, h, _ := request(t, "GET", link, "Range", bad); code != 416 || h.Get("Content-Range") != fmt.Sprintf("bytes */%d", size) {
			t.Fatal(bad, code, h)
		}
	}
	code, h, b := request(t, "HEAD", link)
	if code != 200 || len(b) != 0 || h.Get("Content-Length") != strconv.Itoa(size) || h.Get("Content-Type") != "video/x-matroska" || h.Get("Accept-Ranges") != "bytes" || h.Get("Cache-Control") != "no-store" {
		t.Fatal("bad HEAD", code, h)
	}
	if opens.Load() != 0 || s.Status().State != api.PlayerWaiting || s.timeout(started.Add(time.Minute)) != "PLAYER_TIMEOUT" {
		t.Fatal("probe opened or extended the stream")
	}
	for _, tc := range []struct {
		r          string
		start, end int
	}{
		{"bytes=-17", size - 17, size}, {"bytes=0-0", 0, 1}, {"bytes=10-50", 10, 51},
		{"bytes=0-9223372036854775807", 0, size}, {"bytes=200000-", 200000, size},
		{"bytes=-999999", 0, size}, {"", 0, size},
	} {
		var headers []string
		status := 200
		wantRange := ""
		if tc.r != "" {
			headers = []string{"Range", tc.r}
			status = 206
			wantRange = fmt.Sprintf("bytes %d-%d/%d", tc.start, tc.end-1, size)
		}
		code, h, b := request(t, "GET", link, headers...)
		if code != status || h.Get("Content-Range") != wantRange || h.Get("Content-Length") != strconv.Itoa(tc.end-tc.start) || !bytes.Equal(b, bodyAt(int64(tc.start), tc.end-tc.start)) {
			t.Fatal(tc.r, code, h, len(b))
		}
	}
	if opens.Load() != 1 || s.Status().State != api.PlayerStreaming || s.Status().Route != "LAN" || s.timeout(time.Now().Add(6*time.Minute)) != "PLAYBACK_IDLE" {
		t.Fatal("lost session")
	}
	s.Stop()
	<-done
	if r, err := http.Get(link); err == nil {
		r.Body.Close()
		t.Fatal("retired ticket still usable")
	}
}

func TestSeeksShareOneStreamAndRespectRequestCancellation(t *testing.T) {
	const size int64 = 7<<30 + 500
	const pos int64 = 5<<30 + 42
	first, release := make(chan struct{}), make(chan struct{})
	var reads, opens atomic.Int32
	var once sync.Once
	_, start, _ := startSession(t, size, func(ctx context.Context) (net.Conn, string, error) {
		c, p := net.Pipe()
		opens.Add(1)
		go sendBlocks(t, p, size, func(off int64, n int) bool {
			if off == pos {
				reads.Add(1)
			}
			once.Do(func() {
				close(first)
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
			return true
		})
		return c, "LAN", nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dropped := make(chan struct{})
	go func() {
		defer close(dropped)
		r, _ := http.NewRequestWithContext(ctx, "GET", start.URL, nil)
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-", pos))
		if resp, err := http.DefaultClient.Do(r); err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-first:
	case <-time.After(3 * time.Second):
		t.Fatal("missing first probe")
	}
	cancel()
	<-dropped
	var wg sync.WaitGroup
	for _, off := range []int64{pos, pos + 21, pos, 13, 1<<32 + 99} {
		wg.Go(func() {
			code, _, got := request(t, "GET", start.URL, "Range", fmt.Sprintf("bytes=%d-%d", off, off+31200))
			if code != 206 || !bytes.Equal(got, bodyAt(off, 31201)) {
				t.Error("corrupt seek", off, code, len(got))
			}
		})
	}
	close(release)
	wg.Wait()
	if reads.Load() != 1 || opens.Load() != 1 {
		t.Fatal("repeated shared probe", reads.Load(), opens.Load())
	}
}

func TestReconnectAndProtocolFailure(t *testing.T) {
	for _, mode := range []string{"retry", "open-retry", "changed", "bad-frame", "exhausted", "denied"} {
		t.Run(mode, func(t *testing.T) {
			var opens atomic.Int32
			s, start, done := startSession(t, 300000, func(ctx context.Context) (net.Conn, string, error) {
				n := opens.Add(1)
				if mode == "open-retry" && n == 1 {
					return nil, "", io.ErrUnexpectedEOF
				}
				if mode == "denied" {
					return nil, "", api.Fail("ACCESS_LOST", "denied")
				}
				if n > 1 && mode == "changed" {
					return nil, "", api.Fail("FILE_CHANGED", "changed")
				}
				c, p := net.Pipe()
				if n > 1 && (mode == "retry" || mode == "open-retry") {
					go sendBlocks(t, p, 300000, nil)
				} else {
					go func() {
						defer p.Close()
						var frame [12]byte
						if _, err := io.ReadFull(p, frame[:]); err != nil {
							return
						}
						if mode == "bad-frame" {
							p.Write([]byte{0xff, 0xff, 0xff, 0xff})
						} else {
							p.Write(append(frame[8:], 1, 2, 3))
						}
					}()
				}
				return c, "LAN", nil
			})
			c := http.Client{Timeout: 5 * time.Second}
			resp, err := c.Get(start.URL)
			if mode == "retry" || mode == "open-retry" {
				if err != nil {
					t.Fatal("did not reconnect")
				}
				defer resp.Body.Close()
				data, err := io.ReadAll(resp.Body)
				if err != nil || opens.Load() != 2 || !bytes.Equal(data, bodyAt(0, 300000)) {
					t.Fatal("incorrect retry", len(data), opens.Load())
				}
				return
			}
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode < 400 {
					t.Fatal("committed success before verifying the first block")
				}
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("failed session stayed live")
			}
			want := map[string]string{"denied": "ACCESS_LOST", "changed": "FILE_CHANGED", "bad-frame": "INVALID_STREAM", "exhausted": "NETWORK_INTERRUPTED"}[mode]
			count := map[string]int32{"denied": 1, "changed": 2, "bad-frame": 1, "exhausted": 3}[mode]
			if s.Status().Problem != want || opens.Load() != count {
				t.Fatal(s.Status().Problem, opens.Load())
			}
		})
	}
}

func TestIdleDisconnectDropsCache(t *testing.T) {
	peer := make(chan net.Conn, 1)
	s, start, done := startSession(t, 500, func(ctx context.Context) (net.Conn, string, error) {
		c, p := net.Pipe()
		peer <- p
		go sendBlocks(t, p, 500, nil)
		return c, "LAN", nil
	})
	if code, _, b := request(t, "GET", start.URL); code != 200 || len(b) != 500 {
		t.Fatal(code, len(b))
	}
	for deadline := time.Now().Add(time.Second); len(s.slots) != 0; {
		if time.Now().After(deadline) {
			t.Fatal("player request did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	(<-peer).Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("idle revoke missed")
	}
	if b := s.read(t.Context(), 10, 20, 0); len(b) != 0 {
		t.Fatal("retired cache read")
	}
}

func TestSessionRejectsGeneralOptions(t *testing.T) {
	s, _, _ := startSession(t, 512, nil)
	r, err := http.NewRequestWithContext(t.Context(), http.MethodOptions, "http://"+s.host, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.URL.Opaque = "*"
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatal("server responded outside the video path", resp.StatusCode)
	}
}

func TestPendingSeekPrecedesReadAhead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s := &Session{ctx: ctx}
	c, peer := net.Pipe()
	defer peer.Close()
	defer cancel()
	p := &pipeline{conn: c, responses: make(chan block, inFlight), order: make(chan block, inFlight), done: make(chan struct{})}
	const target int64 = 5<<30 + 113
	waiting := []demand{
		{ctx: ctx, off: 0, end: 8 << 30, step: 5, result: make(chan []byte, 1)},
		{ctx: ctx, off: target, end: target + 1, result: make(chan []byte, 1)},
	}
	done := make(chan struct{})
	go func() { defer close(done); p.run(s, &waiting) }()
	peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	var h [24]byte
	if _, err := io.ReadFull(peer, h[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pipeline did not stop")
	}
	if binary.BigEndian.Uint64(h[:]) != 0 || binary.BigEndian.Uint64(h[12:]) != uint64(target) {
		t.Fatal("queued seek blocked by speculative reads", binary.BigEndian.Uint64(h[12:]))
	}
}

func TestReconnectCannotCompleteBodyAfterRevocation(t *testing.T) {
	const size = 2 * Block
	var opens atomic.Int32
	s, start, done := startSession(t, size, func(context.Context) (net.Conn, string, error) {
		if opens.Add(1) > 1 {
			return nil, "", api.Fail("ACCESS_LOST", "revoked")
		}
		c, p := net.Pipe()
		go sendBlocks(t, p, size, func(off int64, n int) bool { return off == 0 })
		return c, "LAN", nil
	})
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(start.URL)
	if err != nil {
		t.Fatal("no first block")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err == nil || resp.StatusCode != 200 || resp.ContentLength != size || !bytes.Equal(body, bodyAt(0, 64<<10)) {
		t.Fatal("response must end short after access loss", err, resp.StatusCode, len(body))
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not terminate")
	}
	if s.Status().Problem != "ACCESS_LOST" || opens.Load() != 2 {
		t.Fatal(s.Status().Problem, opens.Load())
	}
}

func TestCacheRolloverAndRepeatedSeeks(t *testing.T) {
	const size int64 = 6<<30 + 9
	const base int64 = 5<<30 + 55
	var opens, readHead atomic.Int32
	_, start, _ := startSession(t, size, func(context.Context) (net.Conn, string, error) {
		opens.Add(1)
		c, p := net.Pipe()
		go sendBlocks(t, p, size, func(off int64, n int) bool {
			if off == base {
				readHead.Add(1)
			}
			return true
		})
		return c, "LAN", nil
	})
	check := func(off int64, n int) {
		t.Helper()
		code, _, body := request(t, http.MethodGet, start.URL, "Range", fmt.Sprintf("bytes=%d-%d", off, off+int64(n)-1))
		if code != 206 || !bytes.Equal(body, bodyAt(off, n)) {
			t.Fatal("corrupt seek", off, n, len(body))
		}
	}
	for i := range cacheSlots + 3 {
		check(base+int64(i)*Block, 811)
	}
	check(base+1, 257)
	check(base, 811)
	check(size-75, 75)
	if opens.Load() != 1 || readHead.Load() != 2 {
		t.Fatal("did not evict and re-fetch only the missing range", opens.Load(), readHead.Load())
	}
}

func TestStopWhilePlayerIsNotReading(t *testing.T) {
	const size int64 = 8 << 30
	s, start, done := startSession(t, size, func(context.Context) (net.Conn, string, error) {
		c, p := net.Pipe()
		go sendBlocks(t, p, size, nil)
		return c, "LAN", nil
	})
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(start.URL)
	if err != nil {
		t.Fatal("could not start large read")
	}
	defer resp.Body.Close()
	if code, _, data := request(t, "GET", start.URL, "Range", "bytes=-129"); code != 206 || !bytes.Equal(data, bodyAt(size-129, 129)) {
		t.Fatal("slow reader blocked a separate seek")
	}
	s.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("player with an open response prevented shutdown")
	}
}
