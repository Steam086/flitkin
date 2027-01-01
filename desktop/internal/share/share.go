package share

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/netutil"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

const (
	claimLifetime = 2 * time.Minute
	resumeTimeout = 5 * time.Minute

	maxFileFragments  = 1024
	maxShareFragments = 4096
)

type shareFile struct {
	path       string
	info       os.FileInfo
	Name, Size string
}

func shareList(files []fileops.PendingFile) []shareFile {
	list := make([]shareFile, 0, len(files))
	for _, f := range files {
		list = append(list, shareFile{f.Path, f.Info, filepath.Base(f.Path), fileops.FileSize(f.Info.Size())})
	}
	return list
}

// Campus shares require approval before revealing even filenames.
type shareOptions struct {
	confirm, campus bool
}

func (o shareOptions) allows(local *net.IPNet, peer net.IP) bool {
	if o.campus {
		return fileops.CampusIPv6(local, peer)
	}
	return sharePeer(local, peer)
}

func sharePeer(local *net.IPNet, peer net.IP) bool {
	if !local.Contains(peer) {
		return false
	}
	if local.IP.To4() != nil {
		return peer.IsPrivate() || local.IP.IsLoopback() && peer.IsLoopback()
	}
	return peer.To4() == nil && peer.Mask(net.CIDRMask(64, 128)).Equal(local.IP.Mask(net.CIDRMask(64, 128)))
}

func shareToken() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

type shareStatus struct {
	prompt                uint64
	until                 time.Time
	pending, peer, result string
	contact               string
	answer                chan bool
	total, sent, traffic  int64
	complete              int
}

type webShare struct {
	local                 *net.IPNet
	host, invite, session string
	files                 []shareFile
	shareOptions
	task   diag.Task
	server *http.Server
	closed chan struct{}

	mu        sync.Mutex
	status    shareStatus
	downloads []download
	fragments int
}

func startShare(ctx context.Context, local *net.IPNet, files []shareFile, options shareOptions) (*webShare, error) {
	var total int64
	for _, f := range files {
		total += f.info.Size()
	}
	task := diag.BeginContext(ctx, diag.WebShare, len(files), total)
	if options.campus {
		if !options.allows(local, local.IP) {
			err := errors.New(i18n.Wire("share.ipv6"))
			task.FinishDetail(err, "", diag.Detail{Stage: "listen", Reason: "invalid_network"})
			return nil, err
		}
		options.confirm = true
	}
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: local.IP})
	if err != nil {
		task.FinishDetail(err, "", diag.Detail{Stage: "listen", Reason: "listen_failed"})
		return nil, err
	}
	s := &webShare{
		local: local, host: listener.Addr().String(),
		invite: "/s/" + shareToken(), session: "/d/" + shareToken() + "/",
		files: files, shareOptions: options, closed: make(chan struct{}),
		downloads: make([]download, len(files)),
	}
	s.status.until = time.Now().Add(claimLifetime)
	s.status.total = total
	s.task = task
	s.server = &http.Server{
		Handler: s, ConnState: s.observeConnection, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second,
		MaxHeaderBytes: 8192, ErrorLog: log.New(serverLog{s}, "", 0),
	}
	go func() {
		defer diag.Catch()
		err := s.server.Serve(netutil.LimitListener(listener, 32))
		s.mu.Lock()
		if err == http.ErrServerClosed {
			s.finishLocked(i18n.Wire("share.stopped"), "serve", "cancelled", nil)
		} else {
			s.finishLocked(i18n.Wire("share.serviceLost"), "serve", "serve_failed", err)
		}
		s.mu.Unlock()
		if err != http.ErrServerClosed {
			s.server.Close()
		}
		close(s.closed)
	}()
	go s.watch(ctx)
	return s, nil
}

type serverLog struct{ s *webShare }

func (l serverLog) Write(p []byte) (int, error) {
	reason := "server_error"
	if bytes.HasPrefix(p, []byte("http: panic serving ")) {
		reason = "handler_panic"
	}
	l.s.request(0, reason, nil)
	return len(p), nil
}

func (s *webShare) request(status int, reason string, err error) {
	s.task.Warn(diag.WebRequest, err, diag.Detail{Stage: "http", HTTPStatus: status, Reason: reason})
}

func (s *webShare) link() string { return "http://" + s.host + s.invite }

func (s *webShare) observeConnection(_ net.Conn, state http.ConnState) {
	if state != http.StateNew {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.contact == "" {
		s.status.contact = i18n.Wire("share.tcp")
	}
}

func (s *webShare) noteContact(message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.peer == "" && s.status.result == "" {
		s.status.contact = message
	}
}

func (s *webShare) snapshot() shareStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *webShare) watch(ctx context.Context) {
	defer diag.Catch()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.stop(i18n.Wire("share.stopped"))
			return
		case <-s.closed:
			return
		case now := <-ticker.C:
			s.mu.Lock()
			expired := s.expireLocked(now)
			s.mu.Unlock()
			if expired {
				s.server.Close()
				return
			}
		}
	}
}

func (s *webShare) expireLocked(now time.Time) bool {
	if s.status.result != "" || now.Before(s.status.until) {
		return false
	}
	if s.status.peer != "" {
		s.finishLocked(i18n.Wire("share.noProgress"), "download", "no_progress", context.DeadlineExceeded)
	} else {
		s.finishLocked(i18n.Wire("share.expired"), "claim", "expired", nil)
	}
	return true
}

func (s *webShare) finishLocked(result, stage, reason string, err error) {
	if s.status.result != "" {
		return
	}
	s.status.result = result
	s.task.FinishDetail(err, "", diag.Detail{Stage: stage, Reason: reason, Completed: s.status.complete})
}

func (s *webShare) stop(reason string) {
	s.mu.Lock()
	s.finishLocked(reason, "serve", "stopped", nil)
	s.mu.Unlock()
	s.server.Close()
}

func (s *webShare) approve(prompt shareStatus, allow bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prompt.answer != nil && s.status.answer == prompt.answer {
		s.status.answer <- allow
		s.status.answer = nil
		return true
	}
	return false
}

func (s *webShare) claim(ctx context.Context, peer string) (ok bool) {
	reason := "claim_busy"
	defer func() {
		if !ok {
			s.request(http.StatusConflict, reason, nil)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.peer != "" || s.status.pending != "" || s.status.result != "" || !time.Now().Before(s.status.until) {
		return false
	}
	if s.confirm {
		ch := make(chan bool, 1)
		s.status.prompt++
		s.status.pending, s.status.answer = peer, ch
		s.mu.Unlock()
		allowed := false
		select {
		case allowed = <-ch:
			if !allowed {
				reason = "declined"
			}
		case <-ctx.Done():
			reason = "cancelled"
		case <-time.After(45 * time.Second):
			reason = "approval_timeout"
		}
		s.mu.Lock()
		s.status.pending, s.status.answer = "", nil
		if !allowed || ctx.Err() != nil || s.status.result != "" || !time.Now().Before(s.status.until) {
			return false
		}
	}
	s.status.peer = peer
	s.status.until = time.Now().Add(resumeTimeout)
	return true
}

func (s *webShare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	locale := i18n.ForBrowser(r.Header.Get("Accept-Language"))
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || r.Host != s.host || r.URL.RawQuery != "" {
		if r.URL.Path == s.invite {
			s.noteContact(i18n.Wire("share.originalLink"))
		}
		s.request(404, "invalid_request", nil)
		http.NotFound(w, r)
		return
	}
	if !s.allows(s.local, net.ParseIP(peer)) {
		if r.URL.Path == s.invite {
			s.noteContact(i18n.Wire("share.source"))
		}
		if r.URL.Path == s.invite && !s.campus && (shareOptions{campus: true}).allows(s.local, net.ParseIP(peer)) {
			s.request(403, "subnet", nil)
			http.Error(w, locale.Text("web.subnet"), 403)
			return
		}
		s.request(404, "source_denied", nil)
		http.NotFound(w, r)
		return
	}
	st := s.snapshot()
	if st.result != "" || !time.Now().Before(st.until) {
		s.request(410, "ended", nil)
		http.Error(w, locale.Text("web.ended"), 410)
		return
	}
	read := r.Method == "GET" || r.Method == "HEAD"
	if r.URL.Path == s.invite {
		if st.peer != "" {
			s.request(410, "claimed", nil)
			http.Error(w, locale.Text("web.claimed"), 410)
			return
		}
		if read {
			s.noteContact(i18n.Wire("share.preview"))
			s.page(w, locale, false, peer)
			return
		}
		if r.Method != "POST" || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+s.host) {
			s.noteContact(i18n.Wire("share.mismatch"))
			s.request(403, "origin", nil)
			http.Error(w, locale.Text("web.open"), 403)
			return
		}
		if !s.claim(r.Context(), peer) {
			http.Error(w, locale.Text("web.retry"), 409)
			return
		}
		next := s.session
		if len(s.files) == 1 {
			next += "0"
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	if !read || peer != st.peer || !strings.HasPrefix(r.URL.Path, s.session) {
		s.request(404, "invalid_session", nil)
		http.NotFound(w, r)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, s.session)
	if id == "" {
		s.page(w, locale, true, peer)
		return
	}
	i, err := strconv.Atoi(id)
	if err != nil || i < 0 || i >= len(s.files) || strconv.Itoa(i) != id {
		s.request(404, "invalid_file", nil)
		http.NotFound(w, r)
		return
	}
	s.file(w, r, i, locale)
}

type span struct{ start, end int64 }
type download struct {
	busy, done bool
	spans      []span
}

func (d *download) fragments() int {
	if len(d.spans) > 0 && d.spans[0].start == 0 {
		return len(d.spans) - 1
	}
	return len(d.spans)
}

// Repeated ranges must not count twice toward completion.
func (d *download) record(start, end int64) int64 {
	added := end - start
	i := sort.Search(len(d.spans), func(i int) bool { return d.spans[i].end >= start })
	j := i
	for j < len(d.spans) && d.spans[j].start <= end {
		old := d.spans[j]
		added -= min(end, old.end) - max(start, old.start)
		start, end = min(start, old.start), max(end, old.end)
		j++
	}
	d.spans = slices.Replace(d.spans, i, j, span{start, end})
	if cap(d.spans) > 64 && 4*len(d.spans) < cap(d.spans) {
		d.spans = slices.Clone(d.spans)
	}
	return added
}

type shareWriter struct {
	http.ResponseWriter
	share    *webShare
	download *download
	offset   int64
	success  bool
}

func (w *shareWriter) WriteHeader(code int) {
	w.success = code == 200 || code == 206
	if code == 206 {
		_, err := fmt.Sscanf(w.Header().Get("Content-Range"), "bytes %d-", &w.offset)
		w.success = err == nil
	}
	if !w.success {
		w.Header().Del("Content-Disposition")
	}
	if code == http.StatusRequestedRangeNotSatisfiable {
		w.share.request(code, "invalid_range", nil)
	} else if code >= 400 {
		w.share.request(code, "content_failed", nil)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *shareWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if w.success && (err != nil || n != len(p)) {
		w.share.request(0, "write_failed", err)
	}
	if w.success && n > 0 {
		s := w.share
		s.mu.Lock()
		s.status.traffic += int64(n)
		added := w.download.record(w.offset, w.offset+int64(n))
		s.status.sent += added
		if added > 0 && s.status.result == "" {
			s.status.until = time.Now().Add(resumeTimeout)
		}
		s.mu.Unlock()
		w.offset += int64(n)
	}
	return n, err
}

func (s *webShare) file(w http.ResponseWriter, r *http.Request, i int, locale i18n.Locale) {
	if strings.Contains(r.Header.Get("Range"), ",") {
		s.request(416, "invalid_range", nil)
		http.Error(w, locale.Text("web.range"), 416)
		return
	}
	d := &s.downloads[i]
	s.mu.Lock()
	if d.busy || d.done || s.status.result != "" || !time.Now().Before(s.status.until) {
		reason := "ended"
		if d.done {
			reason = "already_sent"
		} else if d.busy {
			reason = "busy"
		}
		s.mu.Unlock()
		s.request(409, reason, nil)
		http.Error(w, locale.Text("web.sent"), 409)
		return
	}
	reserved := d.fragments()
	if r.Header.Get("Range") != "" {
		if reserved >= maxFileFragments || s.fragments >= maxShareFragments {
			s.mu.Unlock()
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", s.files[i].info.Size()))
			s.request(416, "range_limit", nil)
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		reserved++
		s.fragments++
	}
	d.busy = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.fragments += d.fragments() - reserved
		d.busy = false
		s.mu.Unlock()
	}()

	f := s.files[i]
	current, err := fileops.Snapshot(f.path)
	if err != nil || !fileops.SameSource(f.info, current) {
		s.request(410, "source_changed", err)
		http.Error(w, locale.Text("web.changed"), 410)
		return
	}
	file, err := os.Open(f.path)
	if err != nil {
		s.request(410, "open_failed", err)
		http.Error(w, locale.Text("web.cannotOpen"), 410)
		return
	}
	defer file.Close()
	info, err := fileops.SourceInfo(file)
	if err != nil || !fileops.SameSource(f.info, info) {
		s.request(410, "source_changed", err)
		http.Error(w, locale.Text("web.changed"), 410)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", fmt.Sprintf(`"%x-%x-%d"`, info.ModTime().UnixNano(), info.Size(), i))
	out := &shareWriter{ResponseWriter: w, share: s, download: d}
	http.ServeContent(out, r, f.Name, info.ModTime(), io.NewSectionReader(file, 0, info.Size()))
	if r.Method != "GET" || !out.success {
		return
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		s.request(0, "flush_failed", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.result != "" || info.Size() > 0 && (len(d.spans) != 1 || d.spans[0] != (span{0, info.Size()})) {
		return
	}
	s.fragments -= reserved
	reserved = 0
	d.spans = nil
	d.done = true
	s.status.complete++
	if s.status.complete == len(s.files) {
		s.finishLocked(i18n.Wire("share.done"), "download", "completed", nil)
		go func() {
			defer diag.Catch()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if s.server.Shutdown(ctx) != nil {
				s.server.Close()
			}
		}()
	}
}

func Start(ctx context.Context, n *net.IPNet, req api.ShareRequest) (api.ShareSession, error) {
	if len(req.Paths) == 0 {
		return nil, errors.New(i18n.Wire("share.empty"))
	}
	var selected []fileops.PendingFile
	for _, path := range req.Paths {
		info, err := fileops.Snapshot(path)
		if err != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() {
			return nil, errors.New(i18n.Wire("folder.regularFile"))
		}
		selected = append(selected, fileops.PendingFile{Path: path, Info: info})
	}
	return startShare(ctx, n, shareList(selected), shareOptions{req.Confirm, req.Campus})
}

func (s *webShare) Status() (api.ShareState, error) {
	st := s.snapshot()
	return api.ShareState{Link: s.link(), Until: st.until, Pending: st.pending, Peer: st.peer, Result: st.result, Contact: st.contact, Prompt: st.prompt, Total: st.total, Sent: st.sent, Traffic: st.traffic, Complete: st.complete}, nil
}

func (s *webShare) Approve(prompt uint64, allow bool) error {
	st := s.snapshot()
	if st.prompt != prompt || !s.approve(st, allow) {
		return api.Fail(api.ShareRequestExpired, i18n.Wire("share.requestExpired"))
	}
	return nil
}

func (s *webShare) Close() error { s.stop(i18n.Wire("share.stopped")); return nil }
