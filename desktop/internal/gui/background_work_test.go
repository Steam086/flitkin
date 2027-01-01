package gui

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestHistoryResultsSingleBatch(t *testing.T) {
	var s panel
	s.rows = []transfer{{ID: "older"}, {ID: "duplicate"}}
	records := make([]transfer, 10_000)
	for i := range records {
		records[i].ID = strconv.Itoa(i)
	}
	records = append(records, transfer{ID: "duplicate"}, transfer{ID: "1"}, transfer{Unsaved: true}, transfer{Unsaved: true})
	s.addRecords(records)
	if len(s.rows) != 10004 || s.rows[0].ID != "temporary-10004" || s.rows[1].ID != "temporary-10003" || !s.writeWarning {
		t.Fatal("duplicate history or lost unsaved record")
	}
	for i := 0; i < 10000; i++ {
		if s.rows[i+2].ID != strconv.Itoa(9999-i) {
			t.Fatalf("record %d out of order", i)
		}
	}
	if s.rows[10002].ID != "older" || s.rows[10003].ID != "duplicate" {
		t.Fatal("existing rows reordered")
	}
}

func BenchmarkHistoryResultsBatch(b *testing.B) {
	records := make([]transfer, 512)
	for i := range records {
		records[i].ID = strconv.Itoa(i)
	}
	b.ReportAllocs()
	for b.Loop() {
		var s panel
		s.addRecords(records)
	}
}

type streamedHistory struct {
	api.Service
	rows []api.Transfer
}

func (d streamedHistory) WalkHistory(ctx context.Context, visit func(api.Transfer) error) error {
	for _, row := range d.rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := visit(row); err != nil {
			return err
		}
	}
	return nil
}

func TestStreamedHistoryGrowthAndShrink(t *testing.T) {
	d := streamedHistory{rows: make([]api.Transfer, 4097)}
	for i := range d.rows {
		d.rows[i].ID = strconv.Itoa(20_000 - i)
	}
	h := historyPanel{limit: pageSize, writeWarning: true, rows: []transfer{{ID: "unsaved", Unsaved: true}}}
	h.refresh(t.Context(), d)
	if len(h.rows) != len(d.rows)+1 || !h.rows[len(d.rows)].Unsaved {
		t.Fatal("lost saved or unsaved history across blocks")
	}
	for i := range d.rows {
		if h.rows[i].ID != d.rows[len(d.rows)-1-i].ID {
			t.Fatalf("lost or unsorted history at %d", i)
		}
	}
	d.rows = d.rows[:1]
	h.refresh(t.Context(), d)
	if len(h.rows) != 2 || h.rows[0].ID != d.rows[0].ID || !h.rows[0].Missing || !h.rows[1].Unsaved {
		t.Fatal("shrinking history lost the file check or the unsaved record")
	}
	if cap(h.rows) > pageSize {
		t.Fatalf("two rows retained storage for %d records", cap(h.rows))
	}
}

func BenchmarkStreamedHistoryRefresh(b *testing.B) {
	d := streamedHistory{rows: make([]api.Transfer, 50_000)}
	for i := range d.rows {
		d.rows[i].ID = strconv.Itoa(200_000 - i)
	}
	for _, tc := range []struct {
		name     string
		previous int
	}{{"Cold", 0}, {"Unchanged", len(d.rows)}, {"OneMore", len(d.rows) - 1}} {
		b.Run(tc.name, func(b *testing.B) {
			previous := make([]transfer, tc.previous)
			b.ReportAllocs()
			for b.Loop() {
				h := historyPanel{rows: previous, limit: pageSize}
				h.refresh(b.Context(), d)
				if len(h.rows) != len(d.rows) {
					b.Fatal("missing rows")
				}
			}
		})
	}
}

func TestCommandSuppressesDuplicateUntilCallback(t *testing.T) {
	var s panel
	key := commandKey{"device", "one"}
	failure := errors.New("offline")
	called := 0
	s.command(key, func() error {
		s.command(key, func() error { t.Fatal("duplicate command"); return nil }, nil)
		return failure
	}, func(err error) {
		if err != failure || s.deviceBusy(key.id) {
			t.Fatal("command completion")
		}
		called++
	})
	if called != 1 {
		t.Fatal("missing or repeated completion")
	}
}

type sequentialShare struct {
	n           int
	closed      bool
	answerError error
}

func (d *sequentialShare) touch() {
	if d.closed {
		panic("use after close")
	}
	d.n++
}
func (d *sequentialShare) Status() (api.ShareState, error) {
	d.touch()
	return api.ShareState{Prompt: uint64(d.n)}, nil
}
func (d *sequentialShare) Approve(uint64, bool) error { d.touch(); return d.answerError }
func (d *sequentialShare) Close() error               { d.touch(); d.closed = true; return nil }

func TestShareSessionSerializesPollDecisionAndClose(t *testing.T) {
	d := &sequentialShare{answerError: errors.New(i18n.Wire("share.requestExpired"))}
	sh := &webShare{session: d}
	sh.approve(api.ShareState{Prompt: 1}, true)
	if sh.snapshot().Result != "" {
		t.Fatal("stale decision interrupted live share")
	}
	var g sync.WaitGroup
	for range 100 {
		g.Go(func() { sh.approve(sh.snapshot(), false) })
	}
	g.Go(sh.stop)
	g.Wait()
	sh.stop()
	if !d.closed || sh.snapshot().Result == "" {
		t.Fatal("missing final state")
	}
}

func TestHistoryViewsInvalidateOnFilterRefreshAndRename(t *testing.T) {
	var s panel
	s.limit = 1
	s.rows = []transfer{{Pin: "a", ID: "1", Direction: sent}, {Pin: "a", ID: "2", Direction: received}}
	s.list = []device{{Pin: "a", Name: "before"}}
	rows, count := s.visibleRows()
	if len(rows) != 1 || rows[0].ID != "1" || count != 2 || s.views.counts != [3]int{2, 1, 1} || s.deviceOptions()[1].label != "before" {
		t.Fatal("initial history")
	}
	if allocs := testing.AllocsPerRun(100, func() { s.visibleRows(); s.deviceOptions() }); allocs != 0 {
		t.Fatalf("unchanged frame allocated %v", allocs)
	}
	s.filter = 2
	s.list[0].Name = "after"
	rows, count = s.visibleRows()
	if count != 1 || rows[0].ID != "2" || s.views.counts != [3]int{2, 1, 1} || s.deviceOptions()[1].label != "after" {
		t.Fatal("filter or rename not reflected")
	}
	s.rows = []transfer{{Pin: "b", ID: "3", Direction: sent}, {Pin: "a", ID: "4", Direction: sent}}
	rows, count = s.visibleRows()
	if count != 0 || len(rows) != 0 || len(s.deviceOptions()) != 3 {
		t.Fatal("stale refresh")
	}
	s.addRecord(transfer{Pin: "a", ID: "5", Direction: received})
	rows, count = s.visibleRows()
	if count != 1 || rows[0].ID != "5" || s.views.counts != [3]int{3, 2, 1} {
		t.Fatal("arrival not reflected")
	}
	s.deviceFilter.key = "a"
	s.visibleRows()
	if s.views.counts != [3]int{2, 1, 1} {
		t.Fatal("direction totals include another device")
	}
}
