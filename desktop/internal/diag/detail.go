package diag

import (
	"context"
	"math/rand/v2"
	"time"
)

// Detail is limited to codes and counters. Never use user-facing text as a code.
type Detail struct {
	ElapsedMS                                    int64
	Stage, Reason, Route                         string
	HTTPStatus, Completed, TimeoutMS, RetryMS    int
	Published                                    bool
	Retries, Count, Family, ItemIndex, OfferCode int
	PeerRef                                      uint32
}

func validField(s string) bool {
	switch s {
	case "ipn_watch", "cli_missing", "invalid_status", "missing_status", "suspended", "watch_error", "systemd_run", "direct":
		return true
	case "gatt_service", "gatt_characteristic", "gatt_advertise", "gatt_status", "gatt_scan",
		"gatt_le_connect", "gatt_legacy_connect", "gatt_adapter_connect", "gatt_resolve", "gatt_read",
		"radio_unavailable", "resource_in_use", "device_not_connected", "disabled_by_policy", "ble_unsupported",
		"disabled_by_user", "consent_required", "transport_unsupported", "bluetooth_error", "ble_denied",
		"advertising_stopped", "advertising_aborted", "advertising_incomplete", "started_after_abort":
		return true
	case "", "bind", "bind_fallback", "persist_endpoint", "ephemeral", "heartbeat", "read_header", "read_body", "frame_limit", "helper_start", "helper_exit", "beacon", "clipboard", "dial", "handshake", "read", "write", "retry", "recovered", "connected", "startup", "ready", "serve", "startup_failed", "serve_failed", "exec", "inspect", "verify", "update_watch", "logger", "panic", "lock_busy", "cancelled", "user_cancelled", "stopped", "declined", "expired", "approval_timeout", "receiver_busy", "submit", "pair", "join", "share", "oneshot", "probe", "browse", "playback", "request", "channel", "connect", "shutdown", "signal", "process_exit", "network_changed", "invalid_heartbeat", "transport", "helper_pipe", "source_changed":
		return true
	}
	return validMediaField(s) || validTransferField(s)
}

func (v *record) apply(d Detail) {
	if d.ElapsedMS != 0 {
		v.ElapsedMS = d.ElapsedMS
	}
	if d.Stage != "" {
		v.Stage = LANStage(d.Stage)
	}
	if d.Reason != "" {
		v.Reason = d.Reason
	}
	if d.Route != "" {
		v.Route = d.Route
	}
	if d.HTTPStatus != 0 {
		v.HTTPStatus = d.HTTPStatus
	}
	if d.Completed != 0 {
		v.Completed = d.Completed
	}
	if d.TimeoutMS != 0 {
		v.TimeoutMS = d.TimeoutMS
	}
	if d.RetryMS != 0 {
		v.RetryMS = d.RetryMS
	}
	if d.Published {
		v.Published = true
	}
	if d.Retries != 0 {
		v.Retries = d.Retries
	}
	if d.Count != 0 {
		v.Count = d.Count
	}
	if d.Family != 0 {
		v.Family = d.Family
	}
	if d.ItemIndex != 0 {
		v.ItemIndex = d.ItemIndex
	}
	if d.OfferCode != 0 {
		v.OfferCode = d.OfferCode
	}
	if d.PeerRef != 0 {
		v.PeerRef = d.PeerRef
	}
}

type traceKey struct{}
type taskKey struct{}

func WithTrace(ctx context.Context, trace uint64) context.Context {
	if trace == 0 {
		return ctx
	}
	return context.WithValue(ctx, traceKey{}, trace)
}
func WithTask(ctx context.Context, t Task) context.Context {
	if t.id == 0 {
		return ctx
	}
	return context.WithValue(ctx, taskKey{}, t)
}
func FromContext(ctx context.Context) Task {
	if ctx == nil {
		return Task{}
	}
	t, _ := ctx.Value(taskKey{}).(Task)
	if t.trace == 0 {
		t.trace, _ = ctx.Value(traceKey{}).(uint64)
	}
	return t
}

// Peer references are ephemeral and never shared with a peer or persisted as a mapping.
type peerReference struct {
	id uint32
	os string
}

const maxPeerRefs = 512

func validPeerOS(os string) bool {
	switch os {
	case "android", "macos", "windows", "linux", "unknown":
		return true
	}
	return false
}

func Peer(pin string) uint32 { return peerRef(pin, "", false) }

// A cached device snapshot must not overwrite a newer report from standby.
func PeerWithOS(pin, os string) uint32 { return peerRef(pin, os, false) }
func ReportPeerOS(pin, os string)      { peerRef(pin, os, true) }

func peerRef(pin, os string, reported bool) uint32 {
	r := active.Load()
	if r == nil || pin == "" || len(pin) > 128 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.peers == nil {
		r.peers = make(map[string]peerReference)
	}
	peer := r.peers[pin]
	if peer.id == 0 {
		if len(r.peers) >= maxPeerRefs {
			return 0
		}
		peer.id = uint32(len(r.peers) + 1)
		r.peers[pin] = peer
	}
	if r.role != Service || !validPeerOS(os) || peer.os == os {
		return peer.id
	}
	if peer.os != "" && peer.os != "unknown" && (!reported || os == "unknown") {
		return peer.id
	}
	// Deduplicate per peer, not via the shared event rate limit. Retry after a full queue.
	v := record{Event: peerEnv, PeerRef: peer.id, PeerOS: os, Level: "INFO", Status: "ok"}
	if r.enqueue(v, time.Now(), nil) {
		peer.os = os
		r.peers[pin] = peer
	}
	return peer.id
}

type Task struct {
	event            Event
	id, parent, peer uint32
	trace            uint64
	start            time.Time
}

func (t Task) Trace() uint64 { return t.trace }
func Begin(event Event, count int, size int64) Task {
	return BeginContext(context.Background(), event, count, size)
}
func BeginContext(ctx context.Context, event Event, count int, size int64) Task {
	return BeginPeerContext(ctx, event, count, size, 0)
}
func BeginPeerContext(ctx context.Context, event Event, count int, size int64, peer uint32) Task {
	r := active.Load()
	if r == nil {
		return Task{}
	}
	parent := FromContext(ctx)
	trace := parent.trace
	if trace == 0 {
		trace = rand.Uint64N(1<<53-1) + 1
	}
	t := Task{event: event, id: r.next.Add(1), parent: parent.id, peer: peer, trace: trace, start: time.Now()}
	v := t.row(event)
	v.Status, v.Count, v.Bytes = "begin", count, size
	r.emit(v, nil)
	return t
}
func (t Task) row(event Event) record {
	return record{Event: event, Task: t.id, Trace: t.trace, ParentTask: t.parent, PeerRef: t.peer, Level: "INFO", Status: "ok"}
}
func (t Task) Checkpoint(stage string) {
	if !t.start.IsZero() {
		t.Info(t.event, Detail{Stage: stage, ElapsedMS: time.Since(t.start).Milliseconds()})
	}
}
func (t Task) Warn(event Event, err error, d Detail) {
	v := t.row(event)
	v.Level, v.Status = "WARN", "warning"
	v.apply(d)
	emit(v, err)
}
func (t Task) Info(event Event, d Detail)   { v := t.row(event); v.apply(d); emit(v, nil) }
func Note(event Event, err error, d Detail) { Task{}.Warn(event, err, d) }
func Notice(event Event, d Detail)          { Task{}.Info(event, d) }
func (t Task) End(err error)                { t.Finish(err, "", 0, 0) }
func (t Task) Finish(err error, code string, count int, size int64) {
	t.finish(err, code, Detail{Count: count}, size)
}
func (t Task) FinishDetail(err error, code string, d Detail) { t.finish(err, code, d, 0) }
func (t Task) finish(err error, code string, d Detail, size int64) {
	if t.start.IsZero() {
		return
	}
	v := t.row(t.event)
	v.terminal = true
	v.ElapsedMS = time.Since(t.start).Milliseconds()
	v.Bytes = size
	v.apply(d)
	if err != nil {
		v.Level, v.Status = "ERROR", "failed"
		if validCode(code) {
			v.Cause = []string{code}
		}
	}
	emit(v, err)
}
func (t Task) Complete(result *error) { t.End(*result) }
