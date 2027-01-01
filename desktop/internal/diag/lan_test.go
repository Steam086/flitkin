package diag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"testing"
	"time"
)

func TestLANTraceExport(t *testing.T) {
	dir := t.TempDir()
	Run(dir, Service, func() int {
		nearby := StartLAN(LANNearby, "ble")
		nearby.Listener(6, "listen", nil)
		nearby.End("wait", 0, context.Canceled)
		probe := StartLAN(LANProbe, "search")
		for range 5 {
			probe.Start(4).End("tcp", &net.OpError{Op: privateSample, Err: os.ErrDeadlineExceeded})
		}
		probe.Start(6).End("tls", io.EOF)
		probe.Start(6).End("tcp", &net.OpError{Err: context.Canceled})
		probe.End("search", 0, io.EOF)
		busy := StartLAN(LANNearby, "qr")
		for range 1000 {
			busy.Start(6).End("callback_protocol", errors.New(privateSample))
		}
		busy.End("wait", 0, context.DeadlineExceeded)
		back := StartLAN(LANProbe, "ble_return")
		back.Start(6).End("callback_tls", nil)
		back.End("committed", 0, nil)
		return 0
	})
	var data bytes.Buffer
	if err := exportTo(dir, &data, time.Now()); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data.Bytes(), []byte(privateSample)) {
		t.Fatal("private text exported")
	}
	var tasks = map[uint32][]record{}
	dec := json.NewDecoder(&data)
	for dec.More() {
		var v record
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		if v.Task != 0 {
			tasks[v.Task] = append(tasks[v.Task], v)
		}
	}
	if back := tasks[4]; len(back) != 3 || back[0].Stage != "ble_return" || back[1].Stage != "callback_tls" || back[2].Status != "ok" {
		t.Fatalf("lost BLE return probe: %+v", back)
	}
	n, p, b := tasks[1], tasks[2], tasks[3]
	if len(n) != 3 || n[1].Event != LANListener || n[1].Family != 6 || n[2].Status != "cancelled" || n[2].Attempts == nil || *n[2].Attempts != 0 {
		t.Fatalf("no accepted sockets: %+v", n)
	}
	if len(p) != 9 || p[5].Attempt != 5 || p[5].Stage != "tcp" || !slices.Contains(p[5].Cause, "timeout") ||
		p[6].Family != 6 || p[6].Stage != "tls" || !slices.Contains(p[6].Cause, "eof") || p[7].Status != "cancelled" ||
		p[8].Stage != "race" || p[8].Status != "failed" || len(p[8].Cause) != 0 || *p[8].Attempts != 7 {
		t.Fatalf("lost or misclassified path: %+v", p)
	}
	if len(b) != maxAttempts+2 || b[len(b)-1].Suppressed != 1000-maxAttempts || *b[len(b)-1].Attempts != 1000 {
		t.Fatalf("unbounded or silent loss: %+v", b)
	}
}

func TestLANFieldsClosed(t *testing.T) {
	v := recordAt(time.Now())
	v.Event, v.Task, v.Attempt, v.Family, v.Stage = LANAttempt, 1, 1, 4, "tcp"
	if !v.valid(Service) {
		t.Fatal("valid candidate rejected")
	}
	for _, edit := range []func(*record){
		func(v *record) { v.Stage = privateSample },
		func(v *record) { v.Family = 5 },
		func(v *record) { v.Event = LAN },
		func(v *record) { v.Task = 0 },
		func(v *record) { v.Attempt = 0 },
	} {
		bad := v
		edit(&bad)
		if bad.valid(Service) {
			t.Error("unsafe fields accepted")
		}
	}
}
