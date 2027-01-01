package diag

import (
	"log"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"flitkin/internal/i18n"
)

type recorder struct {
	dir            string
	role           Role
	session        uint32
	next           atomic.Uint32
	current        atomic.Pointer[environment]
	queue          chan entry
	store          *storage
	seq            atomic.Uint64
	queueDropped   atomic.Uint64
	writeFailures  atomic.Uint64
	lockBusy       atomic.Uint64
	invalidRecords atomic.Uint64
	rateLimited    atomic.Uint64
	writerFailed   atomic.Bool
	peers          map[string]peerReference
	mu             sync.Mutex
	rates          map[rateKey]bucket
	stop           chan struct{}
	done           chan struct{}
}
type entry struct {
	record
	barrier chan struct{}
}
type rateKey struct {
	stage               LANStage
	cause, reason, code string
	family              int
	event               Event
	level               string
	status              string
}
type bucket struct {
	start   time.Time
	count   int
	skipped uint64
}

var active atomic.Pointer[recorder]

func newRecorder(dir string, role Role) *recorder {
	r := &recorder{dir: dir, role: role, session: rand.Uint32(), queue: make(chan entry, 128), rates: make(map[rateKey]bucket), stop: make(chan struct{}), done: make(chan struct{})}
	r.store = &storage{dir: dir, role: role}
	go r.run()
	return r
}

type health struct {
	RateLimited      uint64 `json:",omitempty"`
	QueueDropped     uint64 `json:",omitempty"`
	WriteFailures    uint64 `json:",omitempty"`
	LockBusy         uint64 `json:",omitempty"`
	InvalidRecords   uint64 `json:",omitempty"`
	WriterFailed     bool   `json:",omitempty"`
	CheckpointFailed bool   `json:",omitempty"`
	InvalidLines     int    `json:",omitempty"`
	SkippedFiles     int    `json:",omitempty"`
	Exported         int    `json:",omitempty"`
	CoverageHours    int    `json:",omitempty"`
	Rotated          bool   `json:",omitempty"`
}

func (h health) partial() bool {
	return h.CheckpointFailed || h.WriterFailed || h.QueueDropped != 0 || h.WriteFailures != 0 || h.InvalidRecords != 0 || h.InvalidLines != 0 || h.SkippedFiles != 0
}
func (r *recorder) health() health {
	return health{RateLimited: r.rateLimited.Load(), QueueDropped: r.queueDropped.Load(), WriteFailures: r.writeFailures.Load(), LockBusy: r.lockBusy.Load(), InvalidRecords: r.invalidRecords.Load(), WriterFailed: r.writerFailed.Load()}
}
func (r *recorder) run() {
	defer close(r.done)
	defer func() {
		if recover() != nil {
			r.writerFailed.Store(true)
			r.crashedWriter()
		}
	}()
	var reported health
	var batch []record
	write := func() {
		if len(batch) == 0 {
			return
		}
		current := r.health()
		if current != reported {
			batch[len(batch)-1].Health = &current
		}
		n, err := r.store.appendBatch(batch, r.current.Load())
		if err != nil {
			lost := uint64(len(batch) - n)
			r.writeFailures.Add(lost)
			if lockBusy(err) {
				r.lockBusy.Add(lost)
			}
		} else {
			reported = current
		}
		clear(batch)
		batch = batch[:0]
	}
	stopping := false
	for {
		var item entry
		select {
		case item = <-r.queue:
		default:
			write()
			if stopping {
				return
			}
			select {
			case item = <-r.queue:
			case <-r.stop:
				stopping = true
				continue
			}
		}
		if item.barrier != nil {
			write()
			close(item.barrier)
			continue
		}
		if !item.valid(r.role) {
			r.invalidRecords.Add(1)
			continue
		}
		batch = append(batch, item.record)
		if len(batch) >= 16 {
			write()
		}
	}
}
func (r *recorder) crashedWriter() {
	defer func() { _ = recover() }()
	h := r.health()
	_ = r.store.crash(record{Schema: 1, UTC: time.Now().UTC(), Role: r.role, Session: r.session, Event: Health, Level: "ERROR", Status: "failed", Stage: "logger", Cause: []string{"panic"}, Frames: frames(16), Environment: r.current.Load(), Health: &h})
}

func (r *recorder) flush() bool {
	done := make(chan struct{})
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case r.queue <- entry{barrier: done}:
	case <-r.done:
		return false
	case <-timer.C:
		return false
	}
	select {
	case <-done:
		return true
	case <-r.done:
		return false
	case <-timer.C:
		return false
	}
}

func (r *recorder) close() {
	close(r.stop)
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-r.done:
	case <-timer.C:
	}
}

func Run(dir string, role Role, run func() int) (exit int) {
	r := newRecorder(dir, role)
	active.Store(r)
	prev := log.Writer()
	log.SetOutput(DiscardText{Legacy})
	defer func() {
		v := record{Event: Shutdown, Level: "INFO", Status: "ok", ExitCode: &exit}
		if exit != 0 {
			v.Level, v.Status = "ERROR", "failed"
		}
		r.emit(v, nil)
		r.close()
		log.SetOutput(prev)
		active.Store(nil)
	}()
	defer Catch()
	var locale i18n.Locale
	if role == CLI {
		locale = i18n.Language()
	} else {
		locale = i18n.Load(dir)
	}
	environment := system(locale)
	r.current.Store(environment)
	r.emit(record{Event: Startup, Level: "INFO", Status: "begin", Environment: environment}, nil)
	return run()
}

type DiscardText struct{ Event Event }

func (w DiscardText) Write(data []byte) (int, error) { Warn(w.Event, nil); return len(data), nil }

func Catch()                   { catch(recover(), "") }
func CatchWorker(stage string) { catch(recover(), stage) }
func catch(value any, stage string) {
	if value == nil {
		return
	}
	r := active.Load()
	if r == nil {
		panic(value)
	}
	r.crashed(value, stage)
	os.Exit(2)
}
func (r *recorder) crashed(value any, stage string) {
	defer func() { _ = recover() }()
	v := record{Schema: 1, UTC: time.Now().UTC(), Level: "ERROR", Event: Crash, Stage: LANStage(stage), Status: "failed", Role: r.role, Session: r.session,
		Cause: []string{"panic"}, Frames: frames(16), Environment: r.current.Load()}
	if err, ok := value.(error); ok {
		v.Cause = append(v.Cause, causes(err)...)
	}
	_ = r.store.crash(v)
}

func (v record) lanTrace() bool {
	return v.Event == LANAttempt || v.Event == LANProbe || v.Event == LANNearby
}

func (r *recorder) emit(v record, err error) {
	if !slices.Contains(events[:], v.Event) {
		return
	}
	now := time.Now()
	if err != nil {
		v.Cause = append(v.Cause, inspect(err, &v)...)
	}
	switch {
	case slices.Contains(v.Cause, "cancelled") || slices.Contains(v.Cause, "CANCELLED") || v.Reason == "user_cancelled" || v.Reason == "stopped" || v.Reason == "cancelled":
		v.Level, v.Status = "INFO", "cancelled"
	case v.Reason == "declined":
		v.Level, v.Status = "INFO", "denied"
	case v.Reason == "expired":
		v.Level, v.Status = "INFO", "expired"
	case v.Reason == "approval_timeout" || v.Reason == "receiver_busy":
		v.Level, v.Status = "WARN", "denied"
	case v.Reason == "retry" || v.Event == LANRetry && v.Level == "WARN":
		v.Status = "retry"
	}
	if !v.lanTrace() && v.Event != Startup && v.Event != Shutdown && !v.terminal && v.Status != "begin" {
		key := rateKey{family: v.Family, event: v.Event, level: v.Level, status: v.Status, stage: v.Stage, reason: v.Reason}
		if n := len(v.Cause); n > 0 {
			key.code = v.Cause[0]
			key.cause = v.Cause[n-1]
		}
		r.mu.Lock()
		b := r.rates[key]
		if now.Sub(b.start) >= 15*time.Second || now.Before(b.start) {
			v.Suppressed = b.skipped
			b = bucket{start: now}
			if len(r.rates) >= 512 {
				for old := range r.rates {
					delete(r.rates, old)
					break
				}
			}
		}
		if b.count >= 3 {
			b.skipped++
			r.rates[key] = b
			r.rateLimited.Add(1)
			r.mu.Unlock()
			return
		}
		b.count++
		r.rates[key] = b
		r.mu.Unlock()
	}
	r.enqueue(v, now, err)
}

func (r *recorder) enqueue(v record, now time.Time, err error) bool {
	if !v.terminal && v.Event != Shutdown && (len(r.queue) >= 96 && (v.lanTrace() || v.Level == "INFO") || len(r.queue) >= 112 && v.Level == "WARN") {
		r.queueDropped.Add(1)
		return false
	}
	v.Schema, v.UTC, v.Role, v.Session, v.Seq = 1, now.UTC(), r.role, r.session, r.seq.Add(1)
	if err != nil && v.Status != "cancelled" {
		v.Frames = frames(3)
	}
	if v.Event == Clipboard {
		v.Bytes = 0
	}
	select {
	case r.queue <- entry{record: v}:
		return true
	default:
		r.queueDropped.Add(1)
		return false
	}
}

func emit(v record, err error) {
	if r := active.Load(); r != nil {
		r.emit(v, err)
	}
}
func Info(e Event)             { emit(record{Event: e, Level: "INFO", Status: "ok"}, nil) }
func Warn(e Event, err error)  { emit(record{Event: e, Level: "WARN", Status: "warning"}, err) }
func Error(e Event, err error) { Failure(e, err, Detail{}) }
func Failure(e Event, err error, d Detail) {
	v := record{Event: e, Level: "ERROR", Status: "failed"}
	v.apply(d)
	emit(v, err)
}
func Configuration(locale i18n.Locale, reduced bool) {
	r := active.Load()
	if r == nil {
		return
	}
	env := system(locale)
	env.ReducedMotion = reduced
	r.current.Store(env)
	r.emit(record{Event: Snapshot, Level: "INFO", Status: "ok", Environment: env}, nil)
}

func Invoke[T any](callback func(T), value T) {
	defer Catch()
	callback(value)
}
