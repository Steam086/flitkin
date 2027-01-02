package core

import (
	"context"
	"errors"
	"io"
	"math/bits"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

var scanOps = [...]struct {
	op   byte
	name string
}{
	{0, api.ScanBrowse}, {sortedList, api.ScanSorted}, {nameTree, api.ScanNameTree},
	{streamTree, api.ScanStreamTree}, {findChild, api.ScanFindChild}, {providerSearch, api.ScanProviderSearch},
}

type latencyHistogram struct {
	bins              [64]uint64
	total, max, count uint64
}

func (h *latencyHistogram) add(ns uint64) {
	h.bins[bits.Len64(max(1, ns)-1)]++
	h.total += ns
	h.max = max(h.max, ns)
	h.count++
}

func (h *latencyHistogram) stats() api.Latency {
	if h.count == 0 {
		return api.Latency{}
	}
	upper := func(percent uint64) uint64 {
		left := (h.count*percent + 99) / 100
		for i, n := range h.bins {
			if n >= left {
				return min(h.max, uint64(1)<<i)
			}
			left -= n
		}
		return h.max
	}
	return api.Latency{Samples: h.count, TotalNS: h.total, MeanNS: h.total / h.count, MaxNS: h.max, P50NS: upper(50), P95NS: upper(95), P99NS: upper(99)}
}

type scanTotals struct {
	api.OperationStats
	duration, first latencyHistogram
}

type scanMetrics struct {
	mu                        sync.Mutex
	started                   time.Time
	ops                       [len(scanOps)]scanTotals
	index                     api.SnapshotUsage
	media                     api.MediaStats
	mediaFirst, mediaDuration latencyHistogram
}

type scanOutcome byte

const (
	scanPending scanOutcome = iota
	scanSucceeded
	scanFailed
	scanCanceled
	scanDisconnected
	scanTimedOut
	scanRejected
)

type scanRequest struct {
	api.ScanWork
	stream      bool
	hadSlot     bool
	bulk        []byte
	view        *directoryView
	owner       *scanMetrics
	op          int
	start, slot time.Time
	first       time.Duration
	outcome     scanOutcome
	rows        int

	build, query, hit                    bool
	entryLimit, memoryLimit, scanTimeout bool
	sorted, reused                       bool
}

func (m *scanMetrics) begin(op byte) *scanRequest {
	for i, kind := range scanOps {
		if kind.op != op {
			continue
		}
		now := time.Now()
		m.mu.Lock()
		if m.started.IsZero() {
			m.started = now
		}
		a := &m.ops[i]
		a.Requests++
		a.Active++
		a.Peak = max(a.Peak, a.Active)
		m.mu.Unlock()
		return &scanRequest{owner: m, op: i, start: now}
	}
	return nil
}

func (s *scanRequest) finish() {
	elapsed := time.Since(s.start)
	m := s.owner
	m.mu.Lock()
	defer m.mu.Unlock()
	a := &m.ops[s.op]
	a.Active--
	a.duration.add(uint64(elapsed))
	if s.Returned > 0 {
		a.first.add(uint64(s.first))
	}
	switch s.outcome {
	case scanSucceeded:
		a.Succeeded++
	case scanRejected:
		a.Rejected++
	case scanTimedOut:
		a.TimedOut++
	case scanCanceled, scanDisconnected:
		a.Canceled++
		if s.outcome == scanDisconnected {
			a.Disconnected++
		}
	default:
		a.Failed++
	}
	op := scanOps[s.op].op
	if (op == nameTree || op == streamTree) && s.Scans != 0 && s.outcome != scanSucceeded {
		a.Aborted++
	}
	a.CacheLookups += s.CacheLookups
	a.CacheHits += s.CacheHits
	a.CacheBypasses += s.CacheBypasses
	a.CacheFallbacks += s.CacheFallbacks
	a.FullDirs += s.FullDirs
	a.PartialDirs += s.PartialDirs
	a.TargetLstats += s.TargetLstats
	a.StatAt += s.StatAt
	a.VerifiedRows += s.VerifiedRows
	a.BulkCalls += s.BulkCalls
	a.BulkRows += s.BulkRows
	a.BulkReadNS += s.BulkReadNS
	a.BulkCompareNS += s.BulkCompareNS
	a.BulkPeak = max(a.BulkPeak, s.BulkPeak)
	a.Verifications += s.Verifications
	a.Uncertain += s.Uncertain
	a.Scans += s.Scans
	a.Directories += s.Directories
	a.MaxDepth = max(a.MaxDepth, s.MaxDepth)
	a.ReadDirs += s.ReadDirs
	a.Entries += s.Entries
	a.Lstats += s.Lstats
	a.CheckLstats += s.CheckLstats
	a.LstatErrors += s.LstatErrors
	a.Files += s.Files
	a.Subdirs += s.Subdirs
	a.Filtered += s.Filtered
	a.Skipped += s.Skipped
	a.Returned += s.Returned
	a.WalkNS += s.WalkNS
	a.SortNS += s.SortNS
	a.EncodingSamples += s.EncodingSamples
	a.EncodingSampleNS += s.EncodingSampleNS
	a.EncodedRows += s.EncodedRows
	a.WriteNS += s.WriteNS
	a.EncodedBytes += s.EncodedBytes
	a.WrittenBytes += s.WrittenBytes
	a.WriteErrors += s.WriteErrors
	a.Frames += s.Frames
	a.ErrorTerminals += s.ErrorTerminals
	a.SlotNS += s.SlotNS
	a.SlotWaitNS += s.SlotWaitNS
	a.QueueWaitNS += s.QueueWaitNS
	if op != sortedList {
		return
	}
	idx := &m.index
	if s.build {
		idx.Builds++
	}
	if s.query {
		idx.Queries++
		if s.hit {
			idx.Hits++
		} else {
			idx.Invalid++
		}
	}
	if s.entryLimit {
		idx.EntryLimits++
	}
	if s.memoryLimit {
		idx.MemoryLimits++
	}
	if s.scanTimeout {
		idx.Timeouts++
	}
	if s.sorted {
		idx.Sorts++
	}
	if s.reused {
		idx.OrderHits++
	}
}

var errScanDisconnect = errors.New("scan peer disconnected")

func watchScan(c net.Conn, cancel context.CancelCauseFunc) {
	defer diag.Catch()
	var b [1]byte
	_, err := c.Read(b[:])
	if os.IsTimeout(err) {
		cancel(context.DeadlineExceeded)
	} else if err != nil {
		cancel(errScanDisconnect)
	} else {
		cancel(context.Canceled)
	}
}

func (s *scanRequest) fail(ctx context.Context, err error) {
	if s == nil || s.outcome != scanPending {
		return
	}
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		s.outcome = scanTimedOut
	case errors.Is(cause, errScanDisconnect):
		s.outcome = scanDisconnected
	case cause != nil, errors.Is(err, context.Canceled):
		s.outcome = scanCanceled
	case errors.Is(err, io.ErrClosedPipe), errors.Is(err, io.EOF), errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.ECONNRESET):
		s.outcome = scanDisconnected
	default:
		s.outcome = scanFailed
	}
}

func (s *scanRequest) write(ctx context.Context, c net.Conn, p []byte, rows int) error {
	if s == nil {
		_, err := c.Write(p)
		return err
	}
	if s.stream {
		if err := ctx.Err(); err != nil {
			s.fail(ctx, err)
			return err
		}
		trackWriter(1)
		defer trackWriter(-1)
	}
	s.EncodedBytes += uint64(len(p))
	start := time.Now()
	n, err := c.Write(p)
	end := time.Now()
	s.WriteNS += uint64(end.Sub(start))
	s.WrittenBytes += uint64(n)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		s.WriteErrors++
		s.fail(ctx, err)
	} else if rows > 0 {
		if s.Returned == 0 {
			s.first = end.Sub(s.start)
		}
		s.Returned += uint64(rows)
		s.Frames++
	}
	return err
}

func (s *scanRequest) errorTerminal(ctx context.Context, c net.Conn, p []byte) error {
	before := s.WrittenBytes
	err := s.write(ctx, c, p, 0)
	if err == nil && s.WrittenBytes-before == uint64(len(p)) {
		s.ErrorTerminals++
	}
	return err
}

func (s *scanRequest) complete(ctx context.Context, c net.Conn, p []byte) error {
	err := s.write(ctx, c, p, s.rows)
	if s.outcome == scanPending {
		s.outcome = scanSucceeded
	}
	return err
}

type walkStart struct {
	at   time.Time
	wait uint64
}

func (s *scanRequest) startWalk() walkStart {
	s.Scans++
	return walkStart{time.Now(), s.SlotWaitNS}
}
func (s *scanRequest) endWalk(start walkStart) {
	s.WalkNS += uint64(max(0, time.Since(start.at)-time.Duration(s.SlotWaitNS-start.wait)))
}
func (s *scanRequest) startRow() time.Time {
	s.EncodedRows++
	if s.EncodedRows%128 == 1 {
		return time.Now()
	}
	return time.Time{}
}
func (s *scanRequest) endRow(start time.Time) {
	if !start.IsZero() {
		s.EncodingSamples++
		s.EncodingSampleNS += uint64(time.Since(start))
	}
}
func (s *scanRequest) directory(depth int) {
	s.Directories++
	s.MaxDepth = max(s.MaxDepth, uint64(depth))
}
func (s *scanRequest) readNames(dir *os.File) ([]string, error) {
	items, err := dir.Readdirnames(pageSize)
	s.ReadDirs++
	s.Entries += uint64(len(items))
	return items, err
}
func (s *scanRequest) lstat(err error, check bool) {
	if s == nil {
		return
	}
	s.Lstats++
	if check {
		s.CheckLstats++
	}
	if err != nil {
		s.LstatErrors++
	}
}
func (s *scanRequest) shareable(dir bool) {
	if dir {
		s.Subdirs++
	} else {
		s.Files++
	}
}

// Never acquire pairs under a metrics lock.
func (e *Engine) Stats() (api.ServerStats, error) {
	m := &e.d.scans
	out := api.ServerStats{Operations: make(map[string]api.OperationStats, len(scanOps))}
	m.mu.Lock()
	if m.started.IsZero() {
		m.started = time.Now()
	}
	out.StartedAt = m.started.UTC()
	out.UptimeMS = time.Since(m.started).Milliseconds()
	out.Snapshots.SnapshotUsage = m.index
	out.Media = m.media
	out.Media.FirstFrame = m.mediaFirst.stats()
	out.Media.Duration = m.mediaDuration.stats()
	for i, kind := range scanOps {
		a := &m.ops[i]
		op := a.OperationStats
		op.Duration = a.duration.stats()
		op.FirstBatch = a.first.stats()
		if op.Frames != 0 {
			op.EntriesPerFrame = float64(op.Returned) / float64(op.Frames)
		}
		out.Operations[kind.name] = op
	}
	m.mu.Unlock()
	e.d.pairs.Lock()
	b := &e.d.browser
	out.MetadataCache = true
	out.DirectoryCache = b.cache.stats()
	out.Handles = b.handles
	out.Media.CacheBytes = b.media.size
	idx := &out.Snapshots
	idx.SnapshotInventory = b.snapshots
	idx.Active = len(b.indices)
	e.d.pairs.Unlock()
	if idx.Queries > 0 {
		idx.HitRatio = float64(idx.Hits) / float64(idx.Queries)
	}
	processSlots.Lock()
	out.Slots = processSlots.stats
	processSlots.Unlock()
	return out, nil
}
