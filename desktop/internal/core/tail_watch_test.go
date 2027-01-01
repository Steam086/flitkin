package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/diag"
)

func TestTailWatchDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	for _, tc := range []struct{ script, reason string }{
		{"", "cli_missing"}, {"missing", "helper_start"},
		{"echo private-name >&2; exit 3", "helper_exit"},
		{"echo '{}'", "missing_status"},
		{"echo invalid", "invalid_status"},
		{`echo '{"ErrMessage":"private-name"}'`, "watch_error"},
		{`echo '{"Suspended":true}'`, "suspended"},
		{"cancel", ""},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "private-name")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tc.script {
			case "":
				path = ""
			case "cancel":
				cancel()
			case "missing":
			default:
				must(t, os.WriteFile(path, []byte("#!/bin/sh\n"+tc.script+"\n"), 0700))
			}
			diag.Run(dir, diag.Service, func() int {
				watchTailCommand(ctx, path, make(chan tailEvent, 1))
				return 0
			})
			data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"))
			must(t, err)
			log := string(data)
			if strings.Contains(log, "private-name") ||
				strings.Contains(log, `"Stage":"ipn_watch"`) != (tc.reason != "") ||
				tc.reason != "" && !strings.Contains(log, `"Reason":"`+tc.reason+`"`) {
				t.Fatal("missing, spurious or unsanitized watch diagnostics")
			}
		})
	}
}

func tailRetryFixture(t *testing.T, mode string) (*Engine, *controller, func() int32) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	p := device{Pin: fingerprint(d.cert.Certificate[0]), Name: "Office", Computer: true, Policy: mode, TailIP: "100.64.0.9"}
	must(t, d.save(p))
	var attempts atomic.Int32
	d.dialTail = func(context.Context, device) (*channel, error) {
		attempts.Add(1)
		return nil, errors.New("offline")
	}
	peer, stop := context.WithCancel(ctx)
	c := &controller{ctx: peer, cancel: stop, phone: p, refreshTail: make(chan struct{}, 1), refreshLAN: make(chan struct{}, 1), lost: time.Now()}
	e := &Engine{ctx: ctx, stop: cancel, d: d, phones: map[string]*controller{p.Pin: c}}
	return e, c, attempts.Load
}

func TestTailReconnectBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, c, attempts := tailRetryFixture(t, "tail")
		defer e.stop()
		go e.watchLink(c.ctx, c, true)
		synctest.Wait()
		for i, seconds := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
			time.Sleep(time.Duration(seconds)*time.Second - time.Millisecond)
			if attempts() != int32(i+1) {
				t.Fatal("early retry")
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			if attempts() != int32(i+2) {
				t.Fatalf("expected retry after %ds, attempts %v", seconds, attempts())
			}
		}
	})
}

func TestTailIdleLANHints(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, c, attempts := tailRetryFixture(t, "auto")
		defer e.stop()
		c.state.TailPeer = c.phone.TailIP
		go e.watchLink(c.ctx, c, false)
		time.Sleep(time.Hour)
		synctest.Wait()
		n := attempts()
		if n != 16 {
			t.Fatalf("got %d extra Tailscale connections in an hour without a LAN", n)
		}
		e.mu.Lock()
		c.tailStatus = tailOffline
		e.recoverLAN(time.Now(), true)
		e.mu.Unlock()
		synctest.Wait()
		if attempts() != n+1 || len(c.refreshTail) != 0 {
			t.Fatal("wake should refresh the LAN hint without replacing standby")
		}
	})
}

func TestTailSyncAfterLANRecovery(t *testing.T) {
	manualTestIP(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	host, guest := startTestTailEngine(t, ctx), startTestTailEngine(t, ctx)
	const oldIP, newIP = "100.64.0.9", "100.64.0.10"
	host.tailIPs = []string{newIP}
	a := device{Pin: fingerprint(guest.d.cert.Certificate[0]), Computer: true, Inviter: true, Policy: "auto"}
	must(t, host.d.save(a))
	host.mu.Lock()
	host.monitor(a)
	host.mu.Unlock()
	b := device{Pin: fingerprint(host.d.cert.Certificate[0]), Computer: true, Policy: "auto", TailIP: oldIP}
	for b.Port == 0 {
		host.mu.Lock()
		p := host.phones[a.Pin].phone
		host.mu.Unlock()
		b.IP, b.Port = p.Bind, p.Port
		if ctx.Err() != nil {
			t.Fatal("LAN listener did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	attempt := make(chan string, 1)
	guest.d.dialTail = func(ctx context.Context, p device) (*channel, error) {
		select {
		case attempt <- p.TailIP:
		case <-ctx.Done():
		}
		return nil, errors.New("test dial")
	}
	must(t, guest.d.save(b))
	guest.mu.Lock()
	guest.monitor(b)
	guest.phones[b.Pin].tailStatus = tailOffline
	guest.mu.Unlock()
	select {
	case addr := <-attempt:
		saved, err := guest.d.readPair(b.Pin)
		must(t, err)
		if addr != newIP || saved.TailIP != newIP {
			t.Fatalf("dialed %q, saved %q after LAN recovery", addr, saved.TailIP)
		}
	case <-ctx.Done():
		t.Fatal("an offline hint for the old IP blocked address sync over LAN")
	}
}

func TestTailQueuedOnlineThenOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, c, attempts := tailRetryFixture(t, "tail")
		defer e.stop()
		var peers tailPeerIndex
		for _, data := range []string{initialTailPeers,
			`{"PeerChangedPatch":[{"NodeID":10,"Online":true}]}`,
			`{"PeerChangedPatch":[{"NodeID":10,"Online":false}]}`} {
			var event tailEvent
			must(t, json.Unmarshal([]byte(data), &event))
			peers.apply(event)
			e.updateTailPeers(peers, false)
		}
		go e.watchLink(c.ctx, c, true)
		time.Sleep(5*time.Minute - time.Millisecond)
		if attempts() != 0 {
			t.Fatal("queued online notification bypassed a newer offline status")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if attempts() != 1 {
			t.Fatal("discarding a stale notification suppressed the fallback")
		}
	})
}

func TestTailManualRetryPreservesLAN(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, c, attempts := tailRetryFixture(t, "auto")
		defer e.stop()
		c.state.Online = true
		c.tailStatus = tailOffline
		go e.watchLink(c.ctx, c, true)
		synctest.Wait()
		must(t, e.Reconnect(c.phone.Pin))
		synctest.Wait()
		if attempts() != 1 || c.ctx.Err() != nil || !c.state.Online {
			t.Fatal("manual reconnect should retry only the missing Tailscale connection")
		}
	})
}

func TestTailWatchUnavailable(t *testing.T) {
	for _, slow := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			e, c, attempts := tailRetryFixture(t, "tail")
			defer e.stop()
			e.tailWatchChanged = make(chan struct{}, 1)
			c.tailStatus = tailAwaitingStatus
			go e.watchTailPeers(func(ctx context.Context, out chan<- tailEvent) {
				if slow {
					<-ctx.Done()
				}
			})
			e.signalTailWatch()
			go e.watchLink(c.ctx, c, true)
			synctest.Wait()
			if slow {
				time.Sleep(499 * time.Millisecond)
				if attempts() != 0 {
					t.Fatal("did not wait for initial status")
				}
				time.Sleep(time.Millisecond)
				synctest.Wait()
			}
			if attempts() != 1 {
				t.Fatalf("unavailable watch blocked the first dial (slow=%v)", slow)
			}
			time.Sleep(time.Second)
			synctest.Wait()
			if attempts() != 2 {
				t.Fatal("missing ordinary retry without a watch")
			}
		})
	}
}

const initialTailPeers = `{
  "InitialStatus": {"Peer": {
    "peer-a": {"NodeID": 10, "TailscaleIPs": ["100.64.0.9", "fd7a:115c:a1e0::9"], "Online": false},
    "peer-b": {"NodeID": 20, "TailscaleIPs": ["100.64.0.10"], "Online": true}
  }}
}`

func TestTailWatchStream(t *testing.T) {
	input := strings.Join([]string{
		initialTailPeers,
		`{"PeerChangedPatch":[{"NodeID":10,"LastSeen":"2025-01-01T00:00:00Z"}]}`,
		`{"PeerChangedPatch":[{"NodeID":10,"Online":true}]}`,
		`{"PeersChanged":[{"ID":10,"Addresses":["100.64.0.11/32","100.64.0.9/24"],"Online":false}]}`,
		`{"PeersChanged":[{"ID":30,"Addresses":["100.64.0.11/32"],"Online":true}]}`,
		`{"PeerChangedPatch":[{"NodeID":10,"Online":false}]}`,
		`{"PeersRemoved":[10]}`,
		`{"PeersRemoved":[30]}`,
		`{"Suspended":true}`,
		initialTailPeers,
	}, "\n")
	var index tailPeerIndex
	var states [][4]tailAvailability
	readTailEvents(t.Context(), strings.NewReader(input), func(event tailEvent) {
		index.apply(event)
		var row [4]tailAvailability
		for i, ip := range []string{"100.64.0.9", "fd7a:115c:a1e0::9", "100.64.0.10", "100.64.0.11"} {
			row[i] = index.status[netip.MustParseAddr(ip)].availability
		}
		states = append(states, row)
	})
	want := [][4]tailAvailability{
		{tailOffline, tailOffline, tailOnline, tailUnknown},
		{tailOffline, tailOffline, tailOnline, tailUnknown},
		{tailOnline, tailOnline, tailOnline, tailUnknown},
		{tailUnknown, tailUnknown, tailOnline, tailOffline},
		{tailUnknown, tailUnknown, tailOnline, tailOnline},
		{tailUnknown, tailUnknown, tailOnline, tailOnline},
		{tailUnknown, tailUnknown, tailOnline, tailOnline},
		{tailUnknown, tailUnknown, tailOnline, tailUnknown},
	}
	if !slices.Equal(states, want) {
		t.Fatalf("unexpected peer changes %v", states)
	}
	for _, bad := range []string{`{}`, `{"InitialStatus":`, `{"ErrMessage":"denied"}`, strings.Repeat(" ", maxStatusOutput) + initialTailPeers} {
		readTailEvents(t.Context(), strings.NewReader(bad), func(tailEvent) { t.Fatal("accepted invalid stream") })
	}
}

func TestTailWatchReconnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, c, attempts := tailRetryFixture(t, "auto")
		defer e.stop()
		e.tailWatchChanged = make(chan struct{}, 1)
		c.tailStatus = tailAwaitingStatus
		input := make(chan string)
		var starts, stops atomic.Int32
		go e.watchTailPeers(func(ctx context.Context, out chan<- tailEvent) {
			starts.Add(1)
			defer stops.Add(1)
			for {
				select {
				case <-ctx.Done():
					return
				case data := <-input:
					if data == "" {
						return
					}
					var event tailEvent
					if err := json.Unmarshal([]byte(data), &event); err != nil {
						t.Error(err)
						return
					}
					out <- event
				}
			}
		})
		publish := func(data string) { input <- data; synctest.Wait() }
		e.signalTailWatch()
		go e.watchLink(c.ctx, c, true)
		go e.watchLink(c.ctx, c, false)
		publish(initialTailPeers)
		other := &controller{ctx: e.ctx, phone: device{TailIP: "100.64.0.10"}, refreshTail: make(chan struct{}, 1)}
		other.state.TailPeer = other.phone.TailIP
		e.mu.Lock()
		e.phones["other"] = other
		e.mu.Unlock()
		e.signalTailWatch()
		synctest.Wait()
		if starts.Load() != 1 || other.tailStatus != tailOnline {
			t.Fatal("new peer did not share the current subscription")
		}
		time.Sleep(5*time.Minute - time.Millisecond)
		if attempts() != 0 {
			t.Fatalf("offline peer was dialed via standby or LAN recovery: %v", attempts())
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if attempts() != 1 {
			t.Fatalf("missing fallback %v", attempts())
		}
		publish(`{"PeerChangedPatch":[{"NodeID":20,"Online":false},{"NodeID":10,"Online":false}]}`)
		if attempts() != 1 {
			t.Fatal("another node or duplicate status woke standby")
		}
		if other.tailStatus != tailOffline || other.state.TailPeer != other.phone.TailIP || len(other.refreshTail) != 0 {
			t.Fatal("an offline hint disturbed a healthy standby")
		}
		e.mu.Lock()
		delete(e.phones, "other")
		e.mu.Unlock()
		e.signalTailWatch()
		publish(`{"PeerChangedPatch":[{"NodeID":10,"Online":true}]}`)
		if attempts() != 2 || c.state.TailPeer != "" || c.state.Online {
			t.Fatalf("online did not schedule an immediate authenticated attempt %v", attempts())
		}
		publish(`{"PeerChangedPatch":[{"NodeID":10,"Online":true}]}`)
		time.Sleep(time.Second)
		synctest.Wait()
		if attempts() != 3 {
			t.Fatal("duplicate event changed the retry schedule")
		}
		publish(`{"PeerChangedPatch":[{"NodeID":10,"Online":false}]}`)
		time.Sleep(time.Minute)
		if attempts() != 3 {
			t.Fatal("offline event failed to extend pending retry")
		}
		_, _ = e.d.testLink(c.ctx, c.phone, true)
		if attempts() != 4 {
			t.Fatal("manual test was suppressed")
		}
		publish("")
		if c.tailStatus != tailUnknown || attempts() != 5 || starts.Load() != 1 || stops.Load() != 1 {
			t.Fatal("broken subscription retained offline state")
		}
		time.Sleep(5 * time.Second)
		publish(initialTailPeers)
		if c.tailStatus != tailOffline || starts.Load() != 2 {
			t.Fatal("subscription did not recover")
		}
		before := attempts()
		must(t, e.Reconnect(c.phone.Pin))
		synctest.Wait()
		count := attempts()
		if count != before+1 || starts.Load() != 2 {
			t.Fatal("manual reconnect was delayed or restarted the shared watch")
		}
		must(t, e.Forget(c.phone.Pin))
		synctest.Wait()
		if stops.Load() != 2 {
			t.Fatal("last unpair left a running watch")
		}
	})
}
