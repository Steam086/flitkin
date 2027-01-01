package diag

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type Role string

const (
	Desktop Role = "desktop"
	Service Role = "service"
	CLI     Role = "cli"
)

var roles = [...]Role{Desktop, Service, CLI}

type Event string

const (
	Health         Event = "diagnostics.health"
	Snapshot       Event = "environment.snapshot"
	peerEnv        Event = "peer.environment"
	Update         Event = "app.update"
	Helper         Event = "os.helper"
	IPC            Event = "ipc.request"
	Listener       Event = "network.listener"
	ClipChannel    Event = "clipboard.channel"
	Receipt        Event = "transfer.receipt"
	Destination    Event = "config.destination"
	OneShotSend    Event = "oneshot.send"
	OneShotReceive Event = "oneshot.receive"
	Stream         Event = "stream.session"
	StreamRequest  Event = "stream.request"
	Startup        Event = "app.start"
	Command        Event = "cli.command"
	Shutdown       Event = "app.stop"
	FailedStart    Event = "app.failed"
	Crash          Event = "app.crash"
	Legacy         Event = "app.legacy"
	Preferences    Event = "config.preferences"
	Identity       Event = "config.identity"
	Devices        Event = "config.devices"
	Language       Event = "config.language"
	LocalService   Event = "ipc.service"
	BadRequest     Event = "ipc.decode"
	Reply          Event = "ipc.reply"
	Notification   Event = "os.notification"
	FileOpen       Event = "os.open"
	FilePicker     Event = "os.picker"
	Terminal       Event = "os.terminal"
	RouteCheck     Event = "network.check"
	Permission     Event = "auth.permission"
	Pair           Event = "pair.invite"
	Join           Event = "pair.join"
	PairVerify     Event = "pair.verify"
	Revoke         Event = "pair.revoke"
	LAN            Event = "lan.connect"
	LANLost        Event = "lan.disconnect"
	LANRetry       Event = "lan.retry"
	LANProbe       Event = "lan.probe"
	LANNearby      Event = "lan.nearby"
	LANAttempt     Event = "lan.attempt"
	LANListener    Event = "lan.listener"
	LANBluetooth   Event = "lan.bluetooth"
	LANInbox       Event = "lan.inbox"
	LANOffline     Event = "lan.offline"
	LANRefresh     Event = "lan.refresh"
	Tail           Event = "tailnet.connect"
	TailLost       Event = "tailnet.disconnect"
	TailListen     Event = "tailnet.listen"
	Handshake      Event = "tls.handshake"
	Inbox          Event = "transfer.receive"
	Send           Event = "transfer.send"
	Upload         Event = "transfer.upload"
	Download       Event = "transfer.download"
	Submit         Event = "transfer.submit"
	Clipboard      Event = "transfer.clipboard"
	History        Event = "history.store"
	Browse         Event = "folder.browse"
	WebShare       Event = "share.session"
	WebRequest     Event = "share.request"
	ExportLogs     Event = "diagnostics.export"
	Cleanup        Event = "storage.cleanup"
)

var events = [...]Event{Health, Snapshot, peerEnv, Update, Helper, IPC, Listener, ClipChannel, Receipt, Destination, OneShotSend, OneShotReceive, Stream, StreamRequest, Startup, Command, Shutdown, FailedStart, Crash, Legacy, Preferences, Identity, Devices, Language, LocalService, BadRequest, Reply, Notification, FileOpen, FilePicker, Terminal, RouteCheck, Permission, Pair, Join, PairVerify, Revoke, LAN, LANLost, LANRetry, LANProbe, LANNearby, LANAttempt, LANListener, LANBluetooth, LANInbox, LANOffline, LANRefresh, Tail, TailLost, TailListen, Handshake, Inbox, Send, Upload, Download, Submit, Clipboard, History, Browse, WebShare, WebRequest, ExportLogs, Cleanup}

type record struct {
	terminal    bool
	Schema      int8
	UTC         time.Time
	Level       string
	Role        Role
	Session     uint32
	Seq         uint64  `json:",omitempty"`
	Trace       uint64  `json:",omitempty"`
	ParentTask  uint32  `json:",omitempty"`
	PeerRef     uint32  `json:",omitempty"`
	PeerOS      string  `json:",omitempty"`
	Reason      string  `json:",omitempty"`
	Route       string  `json:",omitempty"`
	ExitCode    *int    `json:",omitempty"`
	HTTPStatus  int     `json:",omitempty"`
	Completed   int     `json:",omitempty"`
	TimeoutMS   int     `json:",omitempty"`
	RetryMS     int     `json:",omitempty"`
	Published   bool    `json:",omitempty"`
	Retries     int     `json:",omitempty"`
	ItemIndex   int     `json:",omitempty"`
	OfferCode   int     `json:",omitempty"`
	SizeBucket  uint64  `json:",omitempty"`
	Health      *health `json:",omitempty"`
	Task        uint32  `json:",omitempty"`
	Event       Event
	Status      string
	Stage       LANStage     `json:",omitempty"`
	Family      int          `json:",omitempty"`
	Attempt     uint32       `json:",omitempty"`
	Attempts    *uint32      `json:",omitempty"`
	Count       int          `json:",omitempty"`
	Bytes       int64        `json:",omitempty"`
	ElapsedMS   int64        `json:",omitempty"`
	Suppressed  uint64       `json:",omitempty"`
	Cause       []string     `json:",omitempty"`
	Frames      []string     `json:",omitempty"`
	Environment *environment `json:",omitempty"`
}
type environment struct {
	App, OS, Arch  string
	Runtime        string `json:",omitempty"`
	Commit         string `json:",omitempty"`
	Modified       bool   `json:",omitempty"`
	SystemMajor    int
	Language      i18n.Locale
	Protocol      int
	ReducedMotion bool
}

func system(locale i18n.Locale) *environment {
	e := &environment{App: api.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, SystemMajor: systemMajor(), Language: locale, Protocol: 1}
	if v := runtime.Version(); runtimePattern.MatchString(v) {
		e.Runtime = v
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				if len(s.Value) >= 12 && commitPattern.MatchString(s.Value[:12]) {
					e.Commit = s.Value[:12]
				}
			case "vcs.modified":
				e.Modified = s.Value == "true"
			}
		}
	}
	return e
}

func codeOf(e error) string {
	switch e {
	case context.Canceled:
		return "cancelled"
	case context.DeadlineExceeded:
		return "timeout"
	case io.EOF:
		return "eof"
	case io.ErrUnexpectedEOF:
		return "truncated"
	case os.ErrNotExist:
		return "not_found"
	case os.ErrExist:
		return "already_exists"
	case os.ErrInvalid:
		return "invalid"
	case io.ErrShortWrite:
		return "short_write"
	case io.ErrClosedPipe:
		return "closed"
	case os.ErrPermission:
		return "permission"
	case os.ErrDeadlineExceeded:
		return "timeout"
	case net.ErrClosed:
		return "closed"
	}
	switch v := e.(type) {
	case *api.Failure:
		if v != nil && validCode(v.Code) {
			return v.Code
		}
		return "api"
	case syscall.Errno:
		switch v {
		case syscall.EACCES, syscall.EPERM:
			return "permission"
		case syscall.EADDRINUSE:
			return "address_in_use"
		case syscall.ENOSPC:
			return "disk_full"
		case syscall.ENOENT:
			return "not_found"
		case syscall.ECONNREFUSED:
			return "refused"
		case syscall.ECONNRESET:
			return "reset"
		case syscall.ENETUNREACH, syscall.EHOSTUNREACH:
			return "unreachable"
		case syscall.EPIPE:
			return "closed"
		case syscall.EEXIST:
			return "already_exists"
		case syscall.ETIMEDOUT:
			return "timeout"
		}
		return fmt.Sprintf("errno_%d", uint64(v))
	case *os.PathError:
		return "filesystem"
	case *os.SyscallError:
		return "system_call"
	case *os.LinkError:
		return "link"
	case *net.OpError:
		return "network"
	case *net.DNSError:
		return "dns"
	case *json.SyntaxError, *json.UnmarshalTypeError:
		return "invalid_json"
	}
	if timeout, ok := e.(interface{ Timeout() bool }); ok && timeout.Timeout() {
		return "timeout"
	}
	// Error strings and panic values can contain the entire peer request.
	name := fmt.Sprintf("%T", e)
	name = name[strings.LastIndexByte(name, '.')+1:]
	if typePattern.MatchString(name) {
		return "type_" + name
	}
	return "unknown"
}

var (
	commitPattern  = regexp.MustCompile(`^[0-9a-f]{12}$`)
	runtimePattern = regexp.MustCompile(`^go[0-9]{1,2}\.[0-9]{1,3}(?:\.[0-9]{1,3}|(?:rc|beta)[0-9]{1,3})?$`)
	typePattern    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,49}$`)
	framePattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,59}\.go:[0-9]{1,7}:[A-Za-z][A-Za-z0-9_]{0,59}$`)
	errPattern     = regexp.MustCompile(`^errno_[0-9]{1,10}$`)
)

func validCode(code string) bool {
	switch code {
	case "INVALID_STREAM", "CHECKSUM_MISMATCH", "ACCESS_DENIED", "ACCESS_LOST", "APPROVAL_REQUIRED", "BUSY", "DAEMON_UNAVAILABLE", "DEVICE_AMBIGUOUS", "DEVICE_NOT_FOUND", "FAVORITE_LIMIT", "FAVORITE_NOT_FOUND", "FILE_CHANGED", "INBOX_UNWRITABLE", "INSUFFICIENT_SPACE", "INVALID_ARGUMENT", "INVALID_DIRECTORY", "INVALID_REMOTE_PATH", "JOB_NOT_FOUND", "LIST_LIMIT", "NETWORK_INTERRUPTED", "NO_LAN", "OFFER_EXPIRED", "OFFLINE_TIMEOUT", "PATH_AMBIGUOUS", "REMOTE_NOT_FOUND", "ROUTE_CHANGED", "SCAN_FAILED", "SCAN_TIMEOUT", "STALE_ENTRY", "SUBMISSION_UNKNOWN", "TRANSFER_BUSY", "TRUST_REQUIRED", "UNAVAILABLE", "UNSUPPORTED_CAPABILITY", "WAIT_INTERRUPTED", "WAIT_TIMEOUT", "WRONG_TYPE", "TRANSFER_FAILED", "RECEIPT_UNCERTAIN", "ACCESS_REVOKED", "CANCELLED", "REQUEST_FAILED":
		return true
	}
	return false
}
func validCause(code string) bool {
	switch code {
	case "address_in_use", "already_exists", "invalid", "short_write", "reset", "unreachable", "cancelled", "timeout", "eof", "truncated", "not_found", "permission", "closed", "api", "disk_full", "refused", "filesystem", "system_call", "link", "network", "dns", "invalid_json", "unknown", "panic":
		return true
	}
	t, ok := strings.CutPrefix(code, "type_")
	return ok && typePattern.MatchString(t) || errPattern.MatchString(code) || validCode(code)
}

func causes(err error) []string { return inspect(err, nil) }
func inspect(err error, v *record) (out []string) {
	defer func() {
		if recover() != nil {
			out = []string{"unknown"}
		}
	}()
	var visit func(error)
	visit = func(e error) {
		if e == nil || len(out) >= 8 {
			return
		}
		if exit, ok := e.(*exec.ExitError); ok && v != nil {
			code := exit.ExitCode()
			v.ExitCode = &code
		}
		if d, ok := e.(interface{ DiagnosticDetail() Detail }); ok && v != nil {
			v.apply(d.DiagnosticDetail())
		}
		out = append(out, codeOf(e))
		switch v := e.(type) {
		case interface{ Unwrap() error }:
			visit(v.Unwrap())
		case interface{ Unwrap() []error }:
			for _, next := range v.Unwrap() {
				if len(out) >= 8 {
					break
				}
				visit(next)
			}
		}
	}
	visit(err)
	return
}

func frames(limit int) []string {
	var pcs [40]uintptr
	trace := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs[:])])
	var out []string
	for {
		f, more := trace.Next()
		if (strings.HasPrefix(f.Function, "flitkin/") || strings.HasPrefix(f.Function, "main.")) && !strings.HasPrefix(f.Function, "flitkin/internal/diag.") {
			method := "closure"
			parts := strings.Split(f.Function, ".")
			for i := len(parts) - 1; i > 0; i-- {
				if typePattern.MatchString(parts[i]) && !strings.HasPrefix(parts[i], "func") {
					method = parts[i]
					break
				}
			}
			frame := fmt.Sprintf("%s:%d:%s", filepath.Base(f.File), f.Line, method)
			if framePattern.MatchString(frame) {
				out = append(out, frame)
			}
		}
		if !more || len(out) >= limit {
			break
		}
	}
	return out
}
