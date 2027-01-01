package diag

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

type LANStage string

func (v record) validLAN() bool {
	switch v.Event {
	case LANListener:
		return v.Task != 0 && (v.Family == 4 || v.Family == 6) && (v.Stage == "listen" || v.Stage == "accept") && v.Attempt == 0 && v.Attempts == nil
	case LANAttempt:
		if v.Task == 0 || v.Attempt == 0 || v.Attempt > maxAttempts || v.Attempts != nil || (v.Family != 4 && v.Family != 6) {
			return false
		}
		switch v.Stage {
		case "tcp", "tls", "scope", "capacity", "hello", "ticket", "controller", "callback_tcp", "callback_tls", "callback_protocol", "commit", "ack":
			return true
		}
	case LANProbe, LANNearby:
		if v.Task == 0 || v.Attempt != 0 || (v.Status == "begin") != (v.Attempts == nil) {
			return false
		}
		if v.Family != 0 && v.Family != 4 && v.Family != 6 {
			return false
		}
		switch v.Stage {
		case "search", "race", "policy", "protocol", "ble", "ble_return", "qr", "listen", "eligible", "wait", "committed":
			return true
		}
	default:
		return validField(string(v.Stage)) && (v.Family == 0 || v.Family == 4 || v.Family == 6) && v.Attempt == 0 && v.Attempts == nil
	}
	return false
}

const maxAttempts = 16

type LANTrace struct {
	task  Task
	count atomic.Uint32
}

func StartLAN(event Event, stage LANStage) *LANTrace {
	return StartLANContext(context.Background(), event, stage)
}
func StartLANContext(ctx context.Context, event Event, stage LANStage) *LANTrace {
	r := active.Load()
	if r == nil {
		return nil
	}
	parent := FromContext(ctx)
	t := Task{event: event, id: r.next.Add(1), start: time.Now(), trace: parent.trace, parent: parent.id}
	r.emit(record{Event: event, Task: t.id, Trace: t.trace, ParentTask: t.parent, Stage: stage, Level: "INFO", Status: "begin"}, nil)
	return &LANTrace{task: t}
}

type Attempt struct {
	task, number uint32
	trace        uint64
	family       int
	start        time.Time
}

func (l *LANTrace) Listener(family int, stage LANStage, err error) {
	if l == nil {
		return
	}
	outcome(record{Event: LANListener, Task: l.task.id, Trace: l.task.trace, ParentTask: l.task.parent, Family: family, Stage: stage}, err)
}

func (l *LANTrace) Start(family int) Attempt {
	if l == nil {
		return Attempt{}
	}
	n := l.count.Add(1)
	if n > maxAttempts {
		return Attempt{}
	}
	return Attempt{l.task.id, n, l.task.trace, family, time.Now()}
}

func outcome(v record, err error) {
	v.Level, v.Status = "INFO", "ok"
	if errors.Is(err, context.Canceled) {
		v.Status = "cancelled"
	} else if err != nil {
		v.Level, v.Status = "WARN", "failed"
		if v.Stage == "race" && err != context.DeadlineExceeded {
			err = nil
		}
	}
	emit(v, err)
}

func (a Attempt) End(stage LANStage, err error) {
	if a.task == 0 {
		return
	}
	outcome(record{Event: LANAttempt, Task: a.task, Trace: a.trace, Attempt: a.number, Family: a.family, Stage: stage, ElapsedMS: time.Since(a.start).Milliseconds()}, err)
}

func (l *LANTrace) End(stage LANStage, family int, err error) {
	if l == nil {
		return
	}
	n := l.count.Load()
	if stage == "search" && n > 0 {
		stage = "race"
	}
	outcome(record{Event: l.task.event, Task: l.task.id, Trace: l.task.trace, ParentTask: l.task.parent, Stage: stage, Family: family, Attempts: &n,
		Suppressed: uint64(max(0, int(n)-maxAttempts)), ElapsedMS: time.Since(l.task.start).Milliseconds()}, err)
}
