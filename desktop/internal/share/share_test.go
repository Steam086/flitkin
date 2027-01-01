package share

import (
	"context"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fileops "flitkin/internal/files"
)

var localTestNet = &net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}

func testShareFiles(t *testing.T, names ...string) []shareFile {
	t.Helper()
	root := t.TempDir()
	paths := []string{}
	for _, name := range names {
		p := filepath.Join(root, name)
		data := "abcdefghij"
		if name == "empty" {
			data = ""
		}
		must(t, os.WriteFile(p, []byte(data), 0600))
		paths = append(paths, p)
	}
	return testSharePaths(t, paths)
}

func testSharePaths(t *testing.T, paths []string) []shareFile {
	t.Helper()
	plan, err := fileops.ScanSelection(t.Context(), paths, true, false, ignoreProgress)
	must(t, err)
	return shareList(plan.Loose)
}

func testShare(t *testing.T, confirm bool, names ...string) *webShare {
	t.Helper()
	s, err := startShare(t.Context(), localTestNet, testShareFiles(t, names...), shareOptions{confirm: confirm})
	must(t, err)
	t.Cleanup(func() { s.stop("test") })
	return s
}

var downloadClient = &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func requestShare(t *testing.T, method, url, interval string, code int) (http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	must(t, err)
	req.Header.Set("Accept-Language", "zh-CN")
	if interval != "" {
		req.Header.Set("Range", "bytes="+interval)
	}
	resp, err := downloadClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	must(t, err)
	if resp.StatusCode != code {
		t.Fatalf("%s: got %d, want %d", method, resp.StatusCode, code)
	}
	return resp.Header, string(data)
}

func waitClosed(t *testing.T, s *webShare) {
	t.Helper()
	select {
	case <-s.closed:
	case <-time.After(2500 * time.Millisecond):
		t.Fatal("listener still open")
	}
	if c, err := net.DialTimeout("tcp", s.host, time.Second); err == nil {
		c.Close()
		t.Fatal("still listening")
	}
}

func TestShareDownload(t *testing.T) {
	s := testShare(t, false, "照片 & 一.jpg")
	requestShare(t, "HEAD", s.link(), "", 200)
	h, body := requestShare(t, "GET", s.link(), "", 200)
	if !strings.Contains(body, "照片 &amp; 一.jpg") || strings.Contains(body, s.session) || strings.Contains(body, s.files[0].path) || !strings.Contains(h.Get("Cache-Control"), "no-store") {
		t.Fatal("unsafe preview")
	}
	requestShare(t, "GET", s.link()+"x", "", 404)
	requestShare(t, "GET", "http://"+s.host+s.session+"0", "", 404)
	h, _ = requestShare(t, "POST", s.link(), "", 303)
	url := "http://" + s.host + h.Get("Location")
	requestShare(t, "POST", s.link(), "", 410)
	requestShare(t, "GET", s.link(), "", 410)
	requestShare(t, "HEAD", url, "", 200)
	requestShare(t, "GET", url, "300-", 416)
	requestShare(t, "GET", url, "1-2,5-6", 416)
	if s.snapshot().sent != 0 {
		t.Fatal("fileops.Metadata/errors counted toward progress")
	}
	h, body = requestShare(t, "GET", url, "0-4", 206)
	kind, args, err := mime.ParseMediaType(h.Get("Content-Disposition"))
	must(t, err)
	if kind != "attachment" || args["filename"] != s.files[0].Name || body != "abcde" || h.Get("Accept-Ranges") != "bytes" {
		t.Fatal(kind, args, body)
	}
	requestShare(t, "GET", url, "3-6", 206)
	requestShare(t, "GET", url, "-2", 206)
	if s.snapshot().sent != 9 {
		t.Fatal("overlapping ranges", s.snapshot())
	}
	_, body = requestShare(t, "GET", url, "7-", 206)
	if body != "hij" {
		t.Fatal(body)
	}
	waitClosed(t, s)
	if st := s.snapshot(); st.sent != 10 || st.complete != 1 || st.traffic != 14 {
		t.Fatal(st)
	}
}

func TestShareMultiple(t *testing.T) {
	s := testShare(t, false, "empty", "report.txt")
	h, _ := requestShare(t, "POST", s.link(), "", 303)
	base := "http://" + s.host + h.Get("Location")
	_, body := requestShare(t, "GET", base, "", 200)
	if !strings.Contains(body, `href="./1"`) {
		t.Fatal(body)
	}
	requestShare(t, "GET", base+"../report.txt", "", 404)
	requestShare(t, "GET", base+"2", "", 404)
	requestShare(t, "GET", base+"0", "", 200)
	requestShare(t, "GET", base+"0", "", 409)
	_, body = requestShare(t, "GET", base+"1", "", 200)
	if body != "abcdefghij" {
		t.Fatal(body)
	}
	waitClosed(t, s)
	if s.snapshot().complete != 2 {
		t.Fatal(s.snapshot())
	}
}

func TestConfirmedShareHidesMetadataUntilApproval(t *testing.T) {
	s := testShare(t, true, "private.txt", "second.txt")
	_, preview := requestShare(t, "GET", s.link(), "", 200)
	if strings.Contains(preview, "private.txt") || strings.Contains(preview, "20 B") ||
		strings.Contains(preview, "校园网") || !strings.Contains(preview, "请求下载") {
		t.Fatal("preview revealed unapproved files or wrong network")
	}
	result := make(chan bool, 1)
	go func() { result <- s.claim(t.Context(), "127.0.0.1") }()
	for deadline := time.Now().Add(time.Second); s.snapshot().answer == nil; {
		if time.Now().After(deadline) {
			t.Fatal("confirmation was not requested")
		}
		time.Sleep(time.Millisecond)
	}
	s.approve(s.snapshot(), true)
	if !<-result {
		t.Fatal("approval failed")
	}
	_, page := requestShare(t, "GET", "http://"+s.host+s.session, "", 200)
	if !strings.Contains(page, "private.txt") || !strings.Contains(page, "20 B") {
		t.Fatal("approved recipient cannot see files")
	}
}

func TestShareClaimRace(t *testing.T) {
	s := testShare(t, false, "a.txt")
	results := make(chan int, 12)
	for range cap(results) {
		go func() {
			resp, err := downloadClient.Post(s.link(), "", nil)
			if err != nil {
				results <- 0
				return
			}
			resp.Body.Close()
			results <- resp.StatusCode
		}()
	}
	wins := 0
	for range cap(results) {
		switch <-results {
		case 303:
			wins++
		case 409, 410:
		default:
			t.Fatal("unexpected response")
		}
	}
	if wins != 1 {
		t.Fatal("claims", wins)
	}
	req := httptest.NewRequest("GET", "http://"+s.host+s.session+"0", nil)
	req.RemoteAddr = "127.0.0.2:3456"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 404 {
		t.Fatal("session accepted another peer")
	}
}

func TestShareBoundaries(t *testing.T) {
	for _, tc := range []struct {
		local, remote string
		allowed       bool
	}{
		{"192.168.1.2/24", "192.168.1.5", true}, {"192.168.1.2/24", "192.168.2.3", false},
		{"2001:db8:1:2::3/48", "2001:db8:1:2::5", true}, {"2001:db8:1:2::3/48", "2001:db8:1:3::5", false},
	} {
		ip, n, err := net.ParseCIDR(tc.local)
		must(t, err)
		n.IP = ip
		if sharePeer(n, net.ParseIP(tc.remote)) != tc.allowed {
			t.Fatal(tc)
		}
	}
	if len(testSharePaths(t, []string{t.TempDir()})) != 0 {
		t.Fatal("shared a directory")
	}
	s := testShare(t, false, "report")
	req := httptest.NewRequest("POST", s.link(), nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Origin", "http://example.org")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("accepted cross-origin form")
	}
	h, _ := requestShare(t, "POST", s.link(), "", 303)
	must(t, os.WriteFile(s.files[0].path, []byte("different"), 0600))
	requestShare(t, "GET", "http://"+s.host+h.Get("Location"), "", 410)
	expired := testShare(t, false, "empty")
	for _, sh := range []*webShare{s, expired} {
		sh.mu.Lock()
		sh.status.until = time.Now().Add(-time.Second)
		sh.mu.Unlock()
		if sh.claim(t.Context(), "127.0.0.1") {
			t.Fatal("claimed expired code")
		}
	}
	waitClosed(t, s)
	waitClosed(t, expired)
}

func TestShareCancelStreaming(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.dat")
	f, err := os.Create(path)
	must(t, err)
	must(t, f.Truncate(64<<20))
	must(t, f.Close())
	files := testSharePaths(t, []string{path})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := startShare(ctx, localTestNet, files, shareOptions{})
	must(t, err)
	h, _ := requestShare(t, "POST", s.link(), "", 303)
	resp, err := downloadClient.Get("http://" + s.host + h.Get("Location"))
	must(t, err)
	defer resp.Body.Close()
	_, err = io.ReadFull(resp.Body, make([]byte, 1024))
	must(t, err)
	cancel()
	waitClosed(t, s)
	if _, err := io.Copy(io.Discard, resp.Body); err == nil || s.snapshot().complete != 0 {
		t.Fatal("cancelled download reported success")
	}
}

func TestShareApprovalHTTP(t *testing.T) {
	s := testShare(t, true, "file.txt")
	result := make(chan int, 1)
	go func() {
		res, err := downloadClient.Post(s.link(), "application/x-www-form-urlencoded", nil)
		if err != nil {
			result <- 0
			return
		}
		res.Body.Close()
		result <- res.StatusCode
	}()
	until := time.Now().Add(time.Second)
	for s.snapshot().pending == "" && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	pending := s.snapshot()
	if pending.pending == "" {
		t.Fatal("no approval prompt")
	}
	requestShare(t, "POST", s.link(), "", 409)
	s.approve(pending, true)
	if <-result != 303 {
		t.Fatal("approved request failed")
	}
}

func TestCampusShare(t *testing.T) {
	local := &net.IPNet{IP: net.ParseIP("2001:db8:d:1234::1"), Mask: net.CIDRMask(64, 128)}
	opts := shareOptions{campus: true}
	if sh, err := startShare(t.Context(), localTestNet, nil, opts); err == nil {
		sh.stop("test")
		t.Fatal("fell back to IPv4")
	}
	sh := &webShare{
		local: local, host: "[2001:db8:d:1234::1]:1234", invite: "/s/example",
		files: testShareFiles(t, "private.txt"), downloads: make([]download, 1),
		status: shareStatus{until: time.Now().Add(time.Minute)},
	}
	req := httptest.NewRequest("GET", sh.link(), nil)
	req.Header.Set("Accept-Language", "zh-CN")
	peer := "2001:db8:c:5678::2"
	req.RemoteAddr = net.JoinHostPort(peer, "1234")
	w := httptest.NewRecorder()
	sh.ServeHTTP(w, req)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "校园网 IPv6") {
		t.Fatal("missing subnet guidance")
	}
	sh.shareOptions = shareOptions{campus: true, confirm: true}
	w = httptest.NewRecorder()
	sh.ServeHTTP(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private.txt") || !strings.Contains(w.Body.String(), peer) || !strings.Contains(w.Body.String(), "请求下载") {
		t.Fatal("incorrect campus preview")
	}
	for _, ip := range []string{"2001:db8:e::1", "2001:db8:b::1", "192.168.1.1", "::1", "fe80::1"} {
		if opts.allows(local, net.ParseIP(ip)) {
			t.Fatalf("accepted outside address %s", ip)
		}
	}
}

func TestShareContactStatus(t *testing.T) {
	s := testShare(t, false, "demo.txt")
	if s.snapshot().contact != "" {
		t.Fatal("unexpected connection")
	}
	c, err := net.DialTimeout("tcp", s.host, time.Second)
	must(t, err)
	defer c.Close()
	until := time.Now().Add(time.Second)
	for s.snapshot().contact == "" && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if s.snapshot().contact != "fk:share.tcp" {
		t.Fatal(s.snapshot().contact)
	}
	req := httptest.NewRequest("GET", s.link(), nil)
	req.RemoteAddr = "192.0.2.9:7000"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 404 || s.snapshot().contact != "fk:share.source" {
		t.Fatal(w.Code, s.snapshot().contact)
	}
	requestShare(t, "GET", s.link(), "", 200)
	if s.snapshot().contact != "fk:share.preview" || s.snapshot().peer != "" {
		t.Fatal(s.snapshot().contact)
	}
	s.observeConnection(nil, http.StateNew)
	if s.snapshot().contact != "fk:share.preview" {
		t.Fatal("late connection replaced valid preview status")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ignoreProgress(fileops.PackProgress) {}
