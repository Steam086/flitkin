package core

import (
	"context"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/files"
)

func BenchmarkNetworkMonitor(b *testing.B) {
	for _, peers := range []int{0, 1, 2, 8} {
		b.Run(fmt.Sprintf("peers=%d", peers), func(b *testing.B) {
			b.Run("independent", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					for range peers + 1 {
						networkID(files.Interfaces())
					}
					if peers > 0 {
						localTails()
						localTails()
					}
				}
			})
			b.Run("shared", func(b *testing.B) {
				var m networkMonitor
				b.ReportAllocs()
				for b.Loop() {
					m.poll(peers > 0)
				}
			})
		})
	}
}

func TestNetworkScanOnce(t *testing.T) {
	links := []net.Interface{
		{Name: "lan", Index: 1, Flags: net.FlagUp},
		{Name: "TailScale0", Index: 2, Flags: net.FlagUp},
		{Name: "utun4", Index: 3, Flags: net.FlagUp | net.FlagPointToPoint},
		{Name: "tailscale1", Index: 4},
		{Name: "lo", Index: 5, Flags: net.FlagUp | net.FlagLoopback},
		{Name: "vpn", Index: 6, Flags: net.FlagUp | net.FlagPointToPoint},
	}
	var calls []int
	addrs := func(l *net.Interface) ([]net.Addr, error) {
		calls = append(calls, l.Index)
		var result []net.Addr
		for _, ip := range map[int][]string{1: {"192.168.1.1", "2001:db8::1", "100.64.0.2"}, 2: {"10.0.0.1", "100.64.0.1"}, 3: {"fd7a:115c:a1e0::1", "10.1.0.1"}}[l.Index] {
			result = append(result, &net.IPNet{IP: net.ParseIP(ip)})
		}
		return result, nil
	}
	nets, tails := monitorAddresses(links, addrs, true)
	slices.Sort(calls)
	if !slices.Equal(calls, []int{1, 2, 3}) || !slices.Equal(tails, []string{"100.64.0.1", "fd7a:115c:a1e0::1"}) {
		t.Fatalf("enumerations %v, tails %v", calls, tails)
	}
	if len(nets) != 3 || nets[0].IP.String() != "192.168.1.1" || nets[1].IP.String() != "10.0.0.1" || nets[2].IP.String() != "2001:db8::1" {
		t.Fatalf("LAN order or filtering changed: %v", nets)
	}
	calls = nil
	_, tails = monitorAddresses(links, addrs, false)
	if !slices.Equal(calls, []int{1, 2}) || len(tails) != 0 {
		t.Fatalf("inactive overlay: %v, %v", calls, tails)
	}
}

func TestNetworkMonitorStableAllocations(t *testing.T) {
	var m networkMonitor
	nets := make([]*net.IPNet, 64)
	for i := range nets {
		nets[i] = &net.IPNet{IP: net.IPv4(10, 0, byte(i), 1), Mask: net.CIDRMask(24, 32)}
	}
	m.publish(nets, nil)
	if got := testing.AllocsPerRun(100, func() { m.publish(nets, nil) }); got > 1 {
		t.Fatalf("unchanged poll allocated %.1f objects, want only the next tick channel", got)
	}
}

func TestNetworkMonitorFanout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var m networkMonitor
		var wg sync.WaitGroup
		nets := files.Interfaces()
		m.publish(nets, nil)
		initial := m.snapshot()
		var starts [3]int
		refresh := make(chan struct{}, 1)
		blocked := make(chan struct{})
		for i := range starts {
			var trigger <-chan struct{}
			if i == 1 {
				trigger = refresh
			}
			wg.Go(func() {
				m.watch(ctx, trigger, func([]*net.IPNet) bool {
					if i == 2 {
						<-blocked
					}
					return i == 0
				}, func(worker context.Context) {
					starts[i]++
					<-worker.Done()
				})
			})
		}
		synctest.Wait()
		for range 100 {
			m.publish(nets, nil)
		}
		synctest.Wait()
		if s := m.snapshot(); s.next == initial.next || s.changed != initial.changed || starts != [3]int{1, 1, 1} {
			t.Fatal("idle checks restarted a listener or lost a retry tick")
		}
		refresh <- struct{}{}
		synctest.Wait()
		if starts != [3]int{1, 2, 1} {
			t.Fatalf("manual refresh: %v", starts)
		}
		m.publish(append(slices.Clone(nets), &net.IPNet{IP: net.IPv4(192, 0, 2, 1), Mask: net.CIDRMask(24, 32)}), nil)
		synctest.Wait()
		if starts != [3]int{1, 3, 1} {
			t.Fatalf("slow consumer blocked a sibling or disrupted a valid route: %v", starts)
		}
		close(blocked)
		synctest.Wait()
		if starts != [3]int{1, 3, 2} {
			t.Fatalf("lost change: %v", starts)
		}
		stop()
		wg.Wait()
	})
}

func TestNetworkMonitorBetweenPolls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var m networkMonitor
		// Both polls see the same network, but the newly started worker saw another one.
		nets := append(files.Interfaces(), &net.IPNet{IP: net.IPv4(192, 0, 2, 1), Mask: net.CIDRMask(24, 32)})
		m.publish(nets, nil)
		starts := make(chan struct{}, 2)
		go m.watch(ctx, nil, nil, func(worker context.Context) {
			starts <- struct{}{}
			<-worker.Done()
		})
		<-starts
		m.publish(nets, nil)
		synctest.Wait()
		if len(starts) != 1 {
			t.Fatal("worker missed the return to the previous network")
		}
	})
}

func TestTailMonitorRetriesAndWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		e := &Engine{ctx: ctx}
		ip := "100.64.0.1"
		l := &tailListener{}
		listeners := map[string]*tailListener{ip: l}
		wake := make(chan struct{}, 1)
		done := make(chan struct{}, 1)
		wait := func() {
			next := e.networks.snapshot().next
			go func() {
				e.waitTailCheck(next, wake, listeners, nil)
				done <- struct{}{}
			}()
		}
		wait()
		e.networks.publish(nil, []string{ip})
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("stable listener rechecked")
		}
		l.failed.Store(true)
		e.networks.publish(nil, []string{ip})
		<-done
		l.failed.Store(false)
		wait()
		e.networks.publish(nil, []string{"100.64.0.2"})
		<-done
		wait()
		wake <- struct{}{}
		<-done
		wait()
		stop()
		<-done
	})
}

func TestNetworkMonitorControllerLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var m networkMonitor
		nets := files.Interfaces()
		m.publish(nets, nil)
		watch := func() (context.CancelFunc, <-chan struct{}) {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				m.watch(ctx, nil, func([]*net.IPNet) bool { return true }, func(worker context.Context) { <-worker.Done() })
			}()
			return cancel, done
		}
		stop, live := watch()
		defer stop()
		for range 48 {
			cancel, done := watch()
			synctest.Wait()
			for range 200 {
				time.Sleep(3 * time.Second)
				m.publish(nets, nil)
			}
			cancel()
			<-done
			select {
			case <-live:
				t.Fatal("cancelling one device stopped a sibling")
			default:
			}
		}
		stop()
		<-live
	})
}

func TestNetworkMonitorCadence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		e := &Engine{d: &desktop{}, ctx: ctx, tailPair: newTailPairHub(false)}
		m := &e.networks
		go e.monitorNetworks()
		for range 10 {
			next := m.snapshot().next
			start := time.Now()
			<-next
			if time.Since(start) != 3*time.Second {
				t.Fatal("periodic recovery delayed")
			}
		}
	})
}
