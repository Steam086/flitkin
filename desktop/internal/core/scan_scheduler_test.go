package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func waitSlotState(t *testing.T, ready func(api.SlotStats) bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		processSlots.Lock()
		st := processSlots.stats
		processSlots.Unlock()
		if ready(st) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("slot state: %+v", st)
		}
		runtime.Gosched()
	}
}

func assertScanIdle(t *testing.T, s scanPeer) {
	t.Helper()
	st := s.stats(t)
	p, c := st.Slots, st.DirectoryCache
	if p.Active+p.Waiting+p.Writers+p.Sessions+p.BufferBytes+c.ReaderBytes+c.BuildingBytes+c.Active != 0 || p.Peak > 2 || p.PeakSessions > maxStreams || p.PeakWaiting > maxStreams+interactiveWaiters || p.PeakBufferBytes > maxStreams*(treeQueueDepth+1)*(treeFrame+2) {
		t.Fatal("scan resources", p, c)
	}
}

func TestBackpressureInteractive(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 384)
	s := scanServer(t, dir)
	quick := grantScan(t, s.e, dir)
	a := s.blocked(t, t.Context())
	defer a.Close()
	b := s.blocked(t, t.Context())
	defer b.Close()
	if st := s.stats(t).Slots; st.Active != 0 || st.Writers != 2 || st.Sessions != 2 {
		t.Fatal(st)
	}
	names, _ := quick.pageNames(t, 0)
	if h, _ := quick.exact(t, names[0]); h == "" {
		t.Fatal("lookup")
	}
	scanToken(t, quick.call(t, quick.request(sortedList, 0, "", 0)))
	quick.stream(t, 384, 0)
	if r := quick.call(t, quick.request(nameTree, 0, "", 0)); len(r) < 4 || binary.BigEndian.Uint16(r[2:]) != 384 {
		t.Fatal("legacy")
	}
	a.Close()
	b.Close()
	<-a.done
	<-b.done
	assertScanIdle(t, s)
}

func holdScanSlot(t *testing.T) *scanRequest {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var r scanRequest
	if !r.acquire(ctx) {
		t.Fatal("could not reserve a scan slot", ctx.Err())
	}
	t.Cleanup(func() {
		if !r.slot.IsZero() {
			r.release()
		}
	})
	return &r
}

func TestSchedulerOrderAndSaturation(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 8)
	s := scanServer(t, dir)
	a := holdScanSlot(t)
	holdScanSlot(t)
	order := make(chan int, interactiveWaiters)
	for i := range interactiveWaiters {
		go func() {
			var work scanRequest
			if !work.acquire(t.Context()) {
				order <- -1
				return
			}
			order <- i
			work.release()
		}()
		waitSlotState(t, func(st api.SlotStats) bool { return st.Waiting == i+1 })
	}
	base := s.stats(t).Slots
	for _, op := range []byte{sortedList, nameTree, findChild, 0} {
		arg := ""
		if op == findChild {
			arg = "item000000"
		}
		if got := s.call(t, s.request(op, 0, arg, 0)); !bytes.Equal(got, []byte{0}) {
			t.Fatal("missing refusal", op)
		}
	}
	if p := s.stats(t).Slots; p.Active != 2 || p.Peak != 2 || p.Rejected-base.Rejected != 4 {
		t.Fatal(p)
	}
	c := s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
	defer c.Close()
	if !replyByte(c, streamTree) {
		t.Fatal("ACK")
	}
	waitSlotState(t, func(st api.SlotStats) bool { return st.Waiting == interactiveWaiters+1 })
	a.release()
	for i := range interactiveWaiters {
		if got := <-order; got != i {
			t.Fatalf("waiter %d overtook %d", got, i)
		}
	}
	if n, err := c.frames(0); n != 8 || err != nil {
		t.Fatal(n, err)
	}
	if p := s.stats(t).Slots; p.Active != 1 || p.Waiting != 0 || p.Acquired < base.Acquired+interactiveWaiters+1 {
		t.Fatal(p)
	}
}

func TestScanLeaseAccounting(t *testing.T) {
	s := scanServer(t, t.TempDir())
	base := s.stats(t).Slots
	synctest.Test(t, func(t *testing.T) {
		scan, other := holdScanSlot(t), holdScanSlot(t)
		// Yield within the same clock tick, then wait for a slot.
		scan.yieldSlot()
		blocker := holdScanSlot(t)
		time.AfterFunc(time.Millisecond, blocker.release)
		if !scan.acquire(t.Context()) {
			t.Fatal("resume")
		}
		time.Sleep(2 * time.Millisecond)
		scan.release()
		other.release()
		if scan.SlotWaitNS != uint64(time.Millisecond) || scan.SlotNS != uint64(2*time.Millisecond) {
			t.Fatal("incorrect wait or hold duration", scan.SlotWaitNS, scan.SlotNS)
		}
	})
	if st := s.stats(t).Slots; st.Resumed != base.Resumed+1 || st.WaitNS != base.WaitNS+uint64(time.Millisecond) {
		t.Fatal("missed same-tick resume or wait", st)
	}
	assertScanIdle(t, s)
}

func TestScanLeaseResume(t *testing.T) {
	for _, mode := range []string{"fair", "revoke", "shutdown", "disconnect", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			scanFiles(t, dir, 300)
			s := scanServer(t, dir)
			base := s.stats(t).Slots
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			c := s.blocked(t, ctx)
			defer c.Close()
			a, b := holdScanSlot(t), holdScanSlot(t)
			var head [2]byte
			_, err := io.ReadFull(c, head[:])
			scanCheck(t, err)
			n := int(binary.BigEndian.Uint16(head[:]))
			_, err = io.CopyN(io.Discard, c, int64(n*28))
			scanCheck(t, err)
			waitSlotState(t, func(st api.SlotStats) bool { return st.Waiting == 1 })
			switch mode {
			case "fair":
				next := make(chan bool, 1)
				go func() {
					var visitor scanRequest
					ok := visitor.acquire(t.Context())
					if ok {
						visitor.release()
					}
					next <- ok
				}()
				waitSlotState(t, func(st api.SlotStats) bool { return st.Waiting == 2 })
				a.release()
				if m, err := c.frames(0); err != nil || m+n != 300 || !<-next {
					t.Fatal("failed resume", m, err)
				}
				st := s.stats(t)
				yields := st.Slots.Yields - base.Yields
				if st.Operations["stream_tree"].Succeeded != 1 || yields == 0 || st.Slots.Resumed-base.Resumed != yields {
					t.Fatal("incomplete scan resume", st.Slots, st.Operations["stream_tree"])
				}
				b.release()
				assertScanIdle(t, s)
				return
			case "revoke":
				scanCheck(t, s.e.RevokeFolder(s.p.Pin, s.id))
			case "shutdown":
				s.e.ctx, s.e.stop = context.WithCancel(t.Context())
				s.e.Close()
			case "disconnect":
				c.Close()
			case "deadline":
				cancel(context.DeadlineExceeded)
			}
			select {
			case <-c.done:
			case <-time.After(3 * time.Second):
				t.Fatal("stuck waiter")
			}
			a.release()
			b.release()
			assertScanIdle(t, s)
			if s.stats(t).Operations["stream_tree"].Succeeded != 0 {
				t.Fatal("false success")
			}
		})
	}
}

func TestBackpressureFullQueue(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 1600)
	for _, mode := range []string{"disconnect", "revoke", "drain"} {
		t.Run(mode, func(t *testing.T) {
			s := scanServer(t, dir)
			base := s.stats(t).Slots
			c := s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
			defer c.Close()
			if !replyByte(c, streamTree) {
				t.Fatal("ACK")
			}
			n := firstFrame(t, c)
			waitSlotState(t, func(p api.SlotStats) bool { return p.QueueFull > base.QueueFull && p.Active == 0 && p.Writers == 1 })
			switch mode {
			case "drain":
				more, err := c.frames(0)
				if err != nil || more+n != 1600 {
					t.Fatal(more, err)
				}
			default:
				if mode == "revoke" {
					scanCheck(t, s.e.RevokeFolder(s.p.Pin, s.id))
				} else {
					c.Close()
				}
				if <-c.done == nil {
					t.Fatal("missed interruption")
				}
				if st := s.stats(t).Operations["stream_tree"]; st.Frames != 1 || st.Returned != uint64(n) || st.Succeeded != 0 {
					t.Fatal(st)
				}
			}
			assertScanIdle(t, s)
		})
	}
}

func TestBackpressureSessionLimit(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 256)
	s := scanServer(t, dir)
	var held []scanPipe
	for range maxStreams / streamsPerPeer {
		peer := grantScan(t, s.e, dir)
		for range streamsPerPeer {
			c := peer.blocked(t, t.Context())
			defer c.Close()
			held = append(held, c)
		}
	}
	if got := s.call(t, s.request(streamTree, 0, "", 0)); !bytes.Equal(got, []byte{10, 255, 255}) {
		t.Fatal("session limit")
	}
	if h, _ := s.exact(t, "item000000"); h == "" {
		t.Fatal("interactive admission")
	}
	for _, c := range held {
		c.Close()
		<-c.done
	}
	assertScanIdle(t, s)
}

type faultFrameConn struct {
	net.Conn
	at, writes int
	err        error
}

func (c *faultFrameConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writes == c.at {
		return len(p) - 1, c.err
	}
	return c.Conn.Write(p)
}

func TestBackpressureWireFailure(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 384)
	for _, at := range []int{2, 3, 4, 6} {
		for _, err := range []error{nil, os.ErrDeadlineExceeded} {
			t.Run(fmt.Sprint(at, err), func(t *testing.T) {
				s := scanServer(t, dir)
				a, b := net.Pipe()
				defer b.Close()
				c := &faultFrameConn{Conn: a, at: at, err: err}
				done := make(chan error, 1)
				go func() { done <- s.e.d.browse(t.Context(), negotiatedConn{c, testTree}, s.p, false); a.Close() }()
				if !expectStandby(b, frameAccept, tailBrowse) {
					t.Fatal("offer")
				}
				_, e := b.Write(s.request(streamTree, 0, "", 0))
				scanCheck(t, e)
				_, e = io.Copy(io.Discard, b)
				scanCheck(t, e)
				if <-done == nil || c.writes != at {
					t.Fatal("retried failed frame", c.writes)
				}
				st := s.stats(t).Operations["stream_tree"]
				if st.Succeeded != 0 || st.WriteErrors != 1 || st.ErrorTerminals != 0 || err != nil && st.TimedOut != 1 {
					t.Fatal(st)
				}
				assertScanIdle(t, s)
			})
		}
	}
}

func TestBackpressureBlockedControl(t *testing.T) {
	for _, mode := range []string{"ack", "end", "error"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if mode == "error" {
				d := dir
				for range streamDepth + 1 {
					d = filepath.Join(d, "d")
					scanCheck(t, os.Mkdir(d, 0700))
				}
			}
			s := scanServer(t, dir)
			c := s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
			defer c.Close()
			if mode != "ack" {
				if !replyByte(c, streamTree) {
					t.Fatal("ack")
				}
				for {
					var h [1]byte
					_, err := io.ReadFull(c, h[:])
					scanCheck(t, err)
					if mode == "end" || h[0] == 255 {
						break
					}
					var lo [1]byte
					_, err = io.ReadFull(c, lo[:])
					scanCheck(t, err)
					_, err = io.CopyN(io.Discard, c, int64(h[0])*256+int64(lo[0]))
					scanCheck(t, err)
				}
			}
			waitSlotState(t, func(p api.SlotStats) bool { return p.Writers == 1 && p.Active == 0 })
			c.Close()
			<-c.done
			if st := s.stats(t).Operations["stream_tree"]; st.Succeeded != 0 || st.WriteErrors != 1 {
				t.Fatal(st)
			}
			assertScanIdle(t, s)
		})
	}
}

func TestBackpressureStall(t *testing.T) {
	if os.Getenv("FLITKIN_SCAN_STALL") != "1" {
		t.Skip("opt-in real network deadlines")
	}
	d := t.TempDir()
	scanFiles(t, d, 1600)
	s := scanServer(t, d)
	other := grantScan(t, s.e, d)
	start := time.Now()
	a := s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
	defer a.Close()
	b := s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
	defer b.Close()
	if !replyByte(b, streamTree) {
		t.Fatal("ack")
	}
	firstFrame(t, b)
	waitSlotState(t, func(p api.SlotStats) bool { return p.Writers == 2 && p.Active == 0 && p.BufferBytes > 2*(treeFrame+2) })
	other.stream(t, 1600, 0)
	for _, c := range []scanPipe{a, b} {
		if err := <-c.done; err == nil {
			t.Fatal("stall succeeded")
		}
		t.Log("stalled connection ended after", time.Since(start))
	}
	if a := s.stats(t).Operations["stream_tree"]; a.TimedOut != 2 || a.Succeeded != 1 {
		t.Fatal(a)
	}
	assertScanIdle(t, s)
}

func TestScanLeaseEvictedReader(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, false)
	scanFiles(t, dir, 300)
	s := scanServer(t, dir)
	s.stream(t, 300, 0)
	c := s.blocked(t, t.Context())
	defer c.Close()
	cache := &s.e.d.browser.cache
	cache.invalidate(func(metadataKey) bool { return true })
	st := cache.stats()
	if st.Bytes != 0 || st.ReaderBytes == 0 || st.ReaderBytes > directoryBudget {
		t.Fatal(st)
	}
	c.Close()
	<-c.done
	assertScanIdle(t, s)
}
