package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"flitkin/internal/api"
)

func (s scanPeer) stats(t testing.TB) api.ServerStats {
	t.Helper()
	st, err := s.e.Stats()
	scanCheck(t, err)
	for name, a := range st.Operations {
		if a.Requests != a.Active+a.Succeeded+a.Failed+a.Canceled+a.TimedOut+a.Rejected || a.Duration.Samples != a.Requests-a.Active || a.Disconnected > a.Canceled || a.FirstBatch.Samples > a.Duration.Samples || a.WalkNS+a.SlotWaitNS+a.QueueWaitNS+a.SortNS > a.Duration.TotalNS || a.WriteNS > a.Duration.TotalNS || name != "stream_tree" && a.WalkNS+a.SortNS+a.WriteNS > a.Duration.TotalNS {
			t.Fatalf("inconsistent %s: %+v", name, a)
		}
	}
	return st
}

func TestScanMetricsEmptyAndWire(t *testing.T) {
	dir := t.TempDir()
	s := scanServer(t, dir)
	if st := s.stats(t); len(st.Operations) != 6 || st.Snapshots.HitRatio != 0 || !st.MetadataCache || st.DirectoryCache.Budget != directoryBudget || st.StartedAt.IsZero() {
		t.Fatal("bad initial snapshot")
	}
	root := s
	root.id = ""
	root.call(t, root.request(0, 0, "", 0))
	for _, tc := range []struct {
		op   byte
		kind string
		wire []byte
	}{
		{0, "browse", []byte{2, 0, 0}}, {nameTree, "name_tree", []byte{9, 0, 0, 0}}, {streamTree, "stream_tree", []byte{10, 0, 0}},
	} {
		s.e.d.browser.cache.invalidate(func(metadataKey) bool { return true })
		got := s.call(t, s.request(tc.op, 0, "", 0))
		a := s.stats(t).Operations[tc.kind]
		if !bytes.Equal(got, tc.wire) || a.Requests != 1 || a.Succeeded != 1 || a.Scans != 1 || a.Directories != 1 || a.Entries != 0 || a.Lstats != 1 || a.ReadDirs != 1 || a.Returned != 0 || a.FirstBatch.Samples != 0 || a.Frames != 0 || a.WrittenBytes != uint64(len(got)) {
			t.Fatal(tc.kind, a)
		}
	}
	path := filepath.Join(dir, "row")
	scanCheck(t, os.WriteFile(path, nil, 0600))
	info, err := os.Stat(path)
	scanCheck(t, err)
	frame := treePacket(0, "row", 0)
	binary.BigEndian.PutUint64(frame[len(frame)-8:], uint64(info.ModTime().UnixMilli()))
	want := append(append([]byte{streamTree}, frame...), 0, 0)
	for range 2 {
		if got := s.call(t, s.request(streamTree, 0, "", 0)); !bytes.Equal(got, want) {
			t.Fatal("wire changed")
		}
	}
	a := s.stats(t).Operations["stream_tree"]
	if a.Requests != 3 || a.Active != 0 || a.Succeeded != 3 || a.FirstBatch.Samples != 2 || a.Frames != 2 || a.EntriesPerFrame != 1 || a.EncodingSamples != 2 || a.EncodedBytes != a.WrittenBytes || a.WrittenBytes != uint64(3+2*len(want)) || a.SlotNS != a.WalkNS || a.SlotNS+a.WriteNS > a.Duration.TotalNS {
		t.Fatal(a)
	}
}

func TestScanMetricsFiltered(t *testing.T) {
	dir := t.TempDir()
	scanMixed(t, dir)
	s := scanServer(t, dir)
	s.stream(t, 6, 0)
	s.e.d.browser.cache.invalidate(func(metadataKey) bool { return true })
	s.call(t, s.request(nameTree, 0, "", 0))
	s.e.d.browser.cache.invalidate(func(metadataKey) bool { return true })
	s.call(t, s.request(0, 0, "", 0))
	st := s.stats(t)
	for _, kind := range []string{"browse", "stream_tree", "name_tree"} {
		a := st.Operations[kind]
		dirs := uint64(2)
		if kind == "browse" {
			dirs = 1
		}
		if a.Succeeded != 1 || a.Directories != dirs || a.ReadDirs != dirs+1 || a.MaxDepth != dirs-1 || a.CheckLstats != dirs || a.Lstats != dirs+9 || a.LstatErrors != 0 || a.Entries != 9 || a.Filtered != 3 || a.Files != 5 || a.Subdirs != 1 || a.Returned != 6 || a.Frames != 1 {
			t.Fatal(kind, a)
		}
	}
}

func TestScanMetricsOffsetFindAndPrivacy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private-marker")
	scanCheck(t, os.Mkdir(dir, 0700))
	scanFiles(t, dir, 300)
	s := scanServer(t, dir)
	s.e.d.browser.cache.limit = 1
	for range 2 {
		s.call(t, s.request(0, 128, "", 0))
	}
	a := s.stats(t).Operations["browse"]
	if a.Scans != 2 || a.Skipped != 256 || a.Returned != 256 || a.Files != 514 || a.Entries != 600 || a.ReadDirs != 6 || a.Lstats != 516 || a.SlotNS == 0 {
		t.Fatal(a)
	}
	r := s.call(t, s.request(findChild, 0, "item000001", 0))
	if r[0] != findChild {
		t.Fatal("lookup failed")
	}
	handle := string(r[9 : 9+int(r[8])])
	if r := s.call(t, s.request(findChild, 0, "absent", 0)); !bytes.Equal(r, []byte{0}) {
		t.Fatal("absent accepted")
	}
	token := scanToken(t, s.call(t, s.request(sortedList, 0, "", 0)))
	st := s.stats(t)
	a = st.Operations["find_child"]
	if a.Scans != 2 || a.Succeeded != 1 || a.Failed != 1 || a.Returned != 1 || a.Lstats != 602 || a.ReadDirs != 8 || a.FirstBatch.Samples != 1 {
		t.Fatal(a)
	}
	data, err := json.Marshal(st)
	scanCheck(t, err)
	for _, secret := range []string{dir, filepath.Base(dir), s.id, s.p.Pin, s.p.IP, handle, token, "item000001", "absent", "fixture"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("identity or input leaked in stats")
		}
	}
	if !json.Valid(data) || !bytes.Contains(data, []byte(`"lstat_calls":602`)) {
		t.Fatal("invalid stats JSON")
	}
	st.Operations["browse"] = api.OperationStats{}
	if s.stats(t).Operations["browse"].Requests != 2 {
		t.Fatal("shared mutable snapshot")
	}
}

func TestScanFindNFCConflict(t *testing.T) {
	dir := t.TempDir()
	name := nfcCollision(t, dir)
	s := scanServer(t, dir)
	if s.call(t, s.request(findChild, 0, name, 0))[0] != 0 {
		t.Fatal("ambiguous name accepted")
	}
	a := s.stats(t).Operations["find_child"]
	if a.Failed != 1 || a.Returned != 0 || a.Files < 2 {
		t.Fatal(a)
	}
}

func TestScanSnapshotLifecycle(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 130)
	s := scanServer(t, dir)
	query := func(token string, order byte, offset int) []byte {
		return s.call(t, s.request(sortedList, offset, token, order))
	}
	token := scanToken(t, query("", 0, 0))
	if st := s.stats(t).Snapshots; st.Created != 1 || st.Queries != 0 || st.Active != 1 || st.Bytes <= 0 || st.PeakBytes != st.Bytes {
		t.Fatal(st)
	}
	query(token, 0, 128)
	query(token, 1, 0)
	if !bytes.Equal(query("missing", 0, 0), []byte{8, 1}) {
		t.Fatal("invalid token accepted")
	}
	d := s.e.d
	d.pairs.Lock()
	d.browser.indices[token].last = time.Now().Add(-indexIdle)
	d.browser.expiry.Stop()
	d.pairs.Unlock()
	if !bytes.Equal(query(token, 0, 0), []byte{8, 1}) {
		t.Fatal("expired token accepted")
	}
	d.expireIndices()
	st := s.stats(t)
	a := st.Operations["sorted"]
	idx := st.Snapshots
	if a.Requests != 5 || a.Succeeded != 3 || a.Failed != 2 || a.Scans != 1 || a.Lstats != 135 || a.Returned != 258 || idx.Queries != 4 || idx.Hits != 2 || idx.HitRatio != 0.5 || idx.Invalid != 2 || idx.Sorts != 2 || idx.OrderHits != 1 || idx.Builds != 1 || idx.Expired != 1 || idx.Bytes != 0 || idx.Active != 0 {
		t.Fatal(a, idx)
	}
	for range 33 {
		query("", 0, 0)
	}
	st = s.stats(t)
	if st.Snapshots.Active != 32 || st.Snapshots.Evicted != 1 || st.Handles.Evicted == 0 || st.Handles.Retained > 4096 {
		t.Fatal(st.Snapshots, st.Handles)
	}
	scanCheck(t, s.e.RevokeFolder(s.p.Pin, s.id))
	end := s.stats(t)
	if end.Snapshots.Invalidated != 32 || end.Snapshots.Bytes != 0 || end.Handles.Pruned != uint64(st.Handles.Retained) || end.Handles.Retained != 0 {
		t.Fatal(end.Snapshots, end.Handles)
	}
}

func TestScanHandleLookups(t *testing.T) {
	dir := t.TempDir()
	scanCheck(t, os.Mkdir(filepath.Join(dir, "child"), 0700))
	s := scanServer(t, dir)
	r := s.call(t, s.request(0, 0, "", 0))
	s.id = string(r[4 : 4+int(r[3])])
	s.call(t, s.request(0, 0, "", 0))
	s.id = "missing"
	s.call(t, s.request(0, 0, "", 0))
	st := s.stats(t)
	if h := st.Handles; h.Created != 1 || h.Retained != 1 || h.Lookups != 2 || h.Hits != 1 || h.Misses != 1 || st.Operations["browse"].Failed != 1 {
		t.Fatal(h)
	}
}

func TestScanEncodedFailure(t *testing.T) {
	dir := t.TempDir()
	scanBranch(t, dir, streamDepth+1)
	s := scanServer(t, dir)
	r := s.call(t, s.request(streamTree, 0, "", 0))
	if !bytes.HasSuffix(r, []byte{255, 255}) {
		t.Fatal("missing abort frame")
	}
	if !bytes.Equal(s.call(t, s.request(nameTree, 0, "", 0)), []byte{9, sortLimit}) {
		t.Fatal("legacy budget error lost")
	}
	st := s.stats(t)
	for _, name := range []string{"stream_tree", "name_tree"} {
		a := st.Operations[name]
		if a.Failed != 1 || a.Aborted != 1 || name == "stream_tree" && a.ErrorTerminals != 1 || a.Succeeded != 0 || a.Active != 0 || a.WriteErrors != 0 {
			t.Fatal(a)
		}
	}
}

func TestScanSlotsAndCancellation(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 256)
	s := scanServer(t, dir)
	base := s.stats(t).Slots
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	one := s.blocked(t, ctx)
	defer one.Close()
	two := s.blocked(t, t.Context())
	defer two.Close()
	if r := s.call(t, s.request(streamTree, 0, "", 0)); !bytes.Equal(r, []byte{10, 255, 255}) {
		t.Fatal("per-peer cap")
	}
	st := s.stats(t)
	if st.Slots.Active != 0 || st.Slots.Sessions != 2 || st.Slots.SessionRejected-base.SessionRejected != 1 || st.Operations["stream_tree"].Rejected != 1 {
		t.Fatal(st.Slots)
	}
	if a := st.Operations["stream_tree"]; a.Active != 2 || a.Peak != 3 {
		t.Fatal(a)
	}
	cancel()
	two.Close()
	for _, c := range []scanPipe{one, two} {
		select {
		case err := <-c.done:
			if err == nil {
				t.Fatal("write not interrupted")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("blocked sender")
		}
	}
	st = s.stats(t)
	a := st.Operations["stream_tree"]
	frames := 2*4 + a.EncodedRows*uint64(18+len("item000000"))
	if a.WriteErrors != 2 || a.EncodedBytes != 5+frames {
		t.Fatal("incorrect attempted write count", a)
	}
	if a.Canceled != 2 || a.Disconnected != 1 || a.ErrorTerminals != 1 || a.Aborted != 2 || a.Active != 0 || a.WrittenBytes != 9 || a.EncodedBytes <= a.WrittenBytes || a.FirstBatch.Samples != 0 || a.Frames != 0 || st.Slots.Active != 0 || st.Slots.Acquired-base.Acquired != 2 || st.Slots.HeldNS-base.HeldNS != a.SlotNS {
		t.Fatal(a, st.Slots)
	}
}

type scanFault struct {
	net.Conn
	err error
}

func (c scanFault) Write([]byte) (int, error) { return 1, c.err }

func TestScanWriteAndTimeout(t *testing.T) {
	var m scanMetrics
	for _, err := range []error{io.ErrUnexpectedEOF, os.ErrDeadlineExceeded} {
		s := m.begin(0)
		s.rows = 2
		if got := s.complete(t.Context(), scanFault{err: err}, []byte{2, 2, 0}); !errors.Is(got, err) {
			t.Fatal("write return changed")
		}
		s.finish()
	}
	a := m.ops[0]
	if a.TimedOut != 1 || a.Failed != 1 || a.Returned != 0 || a.WriteErrors != 2 || a.WrittenBytes != 2 || a.EncodedBytes != 6 {
		t.Fatal(a.OperationStats)
	}
}

func TestScanConcurrentStats(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 1000)
	s := scanServer(t, dir)
	other := grantScan(t, s.e, dir)
	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 3 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				st, _ := s.e.Stats()
				a := st.Operations["stream_tree"]
				if a.Active+a.Succeeded != a.Requests || a.Returned != 1000*a.Succeeded || st.Slots.Active > 2 {
					t.Error("inconsistent stats")
					return
				}
			}
		})
	}
	defer func() { close(stop); readers.Wait() }()
	concurrentScan(t, []scanPeer{s, other}, "Same")
	a := s.stats(t).Operations["stream_tree"]
	if a.Active != 0 || a.Peak != 2 || a.Scans != 2 || a.Lstats+a.VerifiedRows+a.BulkRows != 2002 || a.WalkNS == 0 || a.Returned != 2000 {
		t.Fatal(a)
	}
}

func TestScanStatsBounded(t *testing.T) {
	var h latencyHistogram
	for i := range 100000 {
		h.add(uint64(i))
	}
	if len(h.bins) != 64 || h.stats().P50NS != 65536 || h.stats().P99NS != 99999 {
		t.Fatal(h.stats())
	}
	fixed := reflect.TypeFor[scanMetrics]().Size()
	local := reflect.TypeFor[scanRequest]().Size()
	t.Logf("per instance %d B + cache counters %d B, per request %d B", fixed, reflect.TypeFor[api.HandleStats]().Size()+reflect.TypeFor[api.SnapshotInventory]().Size(), local)
	if fixed > 16<<10 || local > 512 {
		t.Fatal("unexpected footprint")
	}
	var s scanRequest
	if n := testing.AllocsPerRun(10, func() {
		for range 10000 {
			s.lstat(nil, false)
			s.shareable(false)
			s.endRow(s.startRow())
		}
	}); n != 0 {
		t.Fatal("per-row allocations", n)
	}
}

func TestScanRootLstatFailure(t *testing.T) {
	dir := t.TempDir()
	s := scanServer(t, dir)
	scanCheck(t, os.Remove(dir))
	if r := s.call(t, s.request(0, 0, "", 0)); !bytes.Equal(r, []byte{0}) {
		t.Fatal("missing rejection")
	}
	a := s.stats(t).Operations["browse"]
	if a.Lstats != 1 || a.LstatErrors != 1 || a.Failed != 1 || a.Scans != 0 {
		t.Fatal(a)
	}
}

func TestScanSortedDeadline(t *testing.T) {
	dir := t.TempDir()
	s := scanServer(t, dir)
	root, err := os.OpenRoot(dir)
	scanCheck(t, err)
	defer root.Close()
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	scan := s.e.d.scans.begin(sortedList)
	data, err := s.e.d.sortedPage(ctx, server, root, directoryKey{}, folderEntry{}, sortedQuery{}, 0, scan)
	scan.finish()
	scanCheck(t, err)
	st := s.stats(t)
	if !bytes.Equal(data, []byte{sortedList, sortLimit}) || st.Snapshots.Timeouts != 1 || st.Operations["sorted"].TimedOut != 1 || st.Slots.Active != 0 {
		t.Fatal("deadline mapped to success or leaked slot")
	}
}
