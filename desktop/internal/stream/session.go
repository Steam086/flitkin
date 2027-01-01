// Package stream serves one authorized remote file to a local media player.
package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"golang.org/x/net/netutil"
)

type Open func(context.Context) (net.Conn, string, error)

type Session struct {
	ctx              context.Context
	cancel           context.CancelFunc
	listener         net.Listener
	host, path, mime string
	size             int64
	open             Open
	requests         chan demand
	slots            chan struct{}
	handlers         sync.WaitGroup
	task             diag.Task
	failure          error
	outcome          diag.Detail

	mu           sync.Mutex
	status       api.Playback
	last, sample time.Time
	sampled      int64
}

func New(parent context.Context, pin string, item api.FolderItem, open Open) (*Session, api.PlaybackStart, error) {
	task := diag.BeginContext(parent, diag.Stream, 1, item.Size)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		task.FinishDetail(err, "", diag.Detail{Stage: "listen", Reason: "listen_failed"})
		return nil, api.PlaybackStart{}, err
	}
	ctx, cancel := context.WithCancel(diag.WithTask(parent, task))
	now := time.Now()
	s := &Session{
		ctx: ctx, cancel: cancel, listener: netutil.LimitListener(ln, 16), host: ln.Addr().String(),
		path: "/" + rand.Text() + "/video" + strings.ToLower(filepath.Ext(item.Name)),
		mime: api.VideoType(item.Name), size: item.Size, open: open,
		requests: make(chan demand), slots: make(chan struct{}, 6),
		last: now, sample: now, task: task,
		outcome: diag.Detail{Stage: "serve", Reason: "stopped"},
		status:  api.Playback{ID: rand.Text(), Pin: pin, Name: item.Name, State: api.PlayerWaiting},
	}
	return s, api.PlaybackStart{Playback: s.status, URL: "http://" + s.host + s.path}, nil
}

func (s *Session) Status() api.Playback {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.status
	if state.State == api.PlayerStreaming && time.Since(s.last) > 3*time.Second {
		state.State, state.BytesPerSecond = api.PlayerIdle, 0
	}
	return state
}

func (s *Session) Stop() { s.cancel() }

func (s *Session) fail(code, stage, reason string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() == nil {
		s.status.Problem = code
		s.failure = err
		s.outcome.Stage, s.outcome.Reason = stage, reason
		s.cancel()
	}
}

func (s *Session) timeout(now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Delivered == 0 {
		if now.Sub(s.last) >= time.Minute {
			return "PLAYER_TIMEOUT"
		}
	} else if now.Sub(s.last) >= 5*time.Minute {
		return "PLAYBACK_IDLE"
	}
	return ""
}

type serverLog struct{ s *Session }

func (l serverLog) Write(p []byte) (int, error) {
	reason := "server_error"
	if bytes.HasPrefix(p, []byte("http: panic serving ")) {
		reason = "handler_panic"
	}
	l.s.request(0, reason, nil)
	return len(p), nil
}

func (s *Session) request(status int, reason string, err error) {
	s.task.Warn(diag.StreamRequest, err, diag.Detail{Stage: "http", HTTPStatus: status, Reason: reason})
}

func (s *Session) Run() {
	server := &http.Server{
		DisableGeneralOptionsHandler: true,
		Handler:                      s, BaseContext: func(net.Listener) context.Context { return s.ctx },
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10,
		ErrorLog: log.New(serverLog{s}, "", 0),
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		defer diag.Catch()
		if err := server.Serve(s.listener); err != nil && err != http.ErrServerClosed {
			s.fail("NETWORK_INTERRUPTED", "serve", "serve_failed", err)
		}
	})
	workers.Go(func() { defer diag.Catch(); s.provide() })
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			server.Close()
			workers.Wait()
			// Serialize the final Add with Wait even if a handler was just dispatched.
			s.mu.Lock()
			s.mu.Unlock()
			s.handlers.Wait()
			s.task.FinishDetail(s.failure, s.status.Problem, s.outcome)
			return
		case now := <-tick.C:
			switch code := s.timeout(now); code {
			case "PLAYER_TIMEOUT":
				s.fail(code, "serve", "player_timeout", context.DeadlineExceeded)
			case "PLAYBACK_IDLE":
				s.fail(code, "serve", "playback_idle", context.DeadlineExceeded)
			}
		}
	}
}

func (s *Session) delivered(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.status.Delivered += int64(n)
	s.status.State = api.PlayerStreaming
	s.last = now
	if elapsed := now.Sub(s.sample); elapsed >= time.Second {
		s.status.BytesPerSecond = int64(float64(s.status.Delivered-s.sampled) / elapsed.Seconds())
		s.sample, s.sampled = now, s.status.Delivered
	}
}

func (s *Session) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.handlers.Add(1)
	s.mu.Unlock()
	defer s.handlers.Done()
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() || r.Host != s.host || r.RequestURI != s.path ||
		r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		s.request(http.StatusNotFound, "invalid_request", nil)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		s.request(http.StatusMethodNotAllowed, "method", nil)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.ContentLength != 0 {
		w.Header().Set("Connection", "close")
		s.request(http.StatusBadRequest, "unexpected_body", nil)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Accept-Ranges", "bytes")
	if r.Method == http.MethodHead {
		h.Set("Content-Type", s.mime)
		h.Set("Content-Length", strconv.FormatInt(s.size, 10))
		w.WriteHeader(http.StatusOK)
		return
	}
	from, end, status := byteRange(r.Header.Values("Range"), s.size)
	if status >= 400 {
		reason := "malformed_range"
		if status == http.StatusRequestedRangeNotSatisfiable {
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", s.size))
			reason = "invalid_range"
		}
		s.request(status, reason, nil)
		w.WriteHeader(status)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		s.request(http.StatusServiceUnavailable, "busy", nil)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	ctl := http.NewResponseController(w)
	for step := 0; from < end; step++ {
		body := s.read(r.Context(), from, end, step)
		if len(body) == 0 || s.ctx.Err() != nil || r.Context().Err() != nil {
			if step == 0 {
				if s.Status().Problem != "" || s.ctx.Err() == nil && r.Context().Err() == nil {
					s.request(http.StatusBadGateway, "upstream_failed", nil)
				}
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			panic(http.ErrAbortHandler)
		}
		ctl.SetWriteDeadline(time.Now().Add(25 * time.Second))
		if step == 0 {
			h.Set("Content-Type", s.mime)
			h.Set("Content-Length", strconv.FormatInt(end-from, 10))
			if status == http.StatusPartialContent {
				h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, end-1, s.size))
			}
			w.WriteHeader(status)
		}
		n, err := w.Write(body)
		if err == nil && n != len(body) {
			err = io.ErrShortWrite
		}
		if err != nil {
			if r.Context().Err() == nil && s.ctx.Err() == nil {
				s.request(status, "write_failed", err)
			}
			return
		}
		if err := ctl.Flush(); err != nil {
			if r.Context().Err() == nil && s.ctx.Err() == nil {
				s.request(status, "flush_failed", err)
			}
			return
		}
		s.delivered(n)
		from += int64(n)
	}
}
