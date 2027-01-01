package core

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestComputerCacheOwnsWinningSocket(t *testing.T) {
	for _, delay := range []time.Duration{0, computerCacheHeadStart + computerStagger} {
		t.Run(delay.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var dial context.Context
				var searches int
				raw, remote := net.Pipe()
				defer remote.Close()
				c, h, err := raceComputerLAN(t.Context(), nil, func(ctx context.Context) (*channel, error) {
					dial = ctx
					time.Sleep(delay)
					return &channel{Conn: tls.Client(raw, &tls.Config{}), stop: context.AfterFunc(ctx, func() { raw.Close() })}, nil
				}, func(ctx context.Context) computerCandidate {
					searches++
					return computerCandidate{}
				})
				must(t, err)
				if c == nil || h.addr.IsValid() || dial.Err() != nil || time.Since(start) != delay || (searches != 0) != (delay > 0) {
					t.Fatal("cache delayed, canceled or needlessly rediscovered", delay, searches)
				}
				c.Close()
				if dial.Err() == nil {
					t.Fatal("winning dial outlived its socket")
				}
			})
		})
	}
}

func TestComputerStalledCacheAndProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		old := netip.MustParseAddrPort("192.168.1.2:31001")
		good := netip.MustParseAddrPort("[2001:db8:a::2]:31002")
		var stopped atomic.Int32
		block := func(ctx context.Context) {
			<-ctx.Done()
			stopped.Add(1)
		}
		c, h, err := raceComputerLAN(t.Context(), nil, func(ctx context.Context) (*channel, error) {
			block(ctx)
			return nil, ctx.Err()
		}, func(ctx context.Context) computerCandidate {
			return findComputerLAN(ctx, device{}, []computerLookup{
				{"udp", func(context.Context) netip.AddrPort { return old }},
				{"mdns", func(context.Context) netip.AddrPort { time.Sleep(time.Millisecond); return good }},
				{"tailscale", func(ctx context.Context) netip.AddrPort { block(ctx); return good }},
			}, func(ctx context.Context, addr netip.AddrPort) error {
				if addr == old {
					block(ctx)
				}
				return nil
			})
		})
		must(t, err)
		if c != nil || h.addr != good || h.method != "mdns" || time.Since(start) != computerCacheHeadStart+computerStagger || stopped.Load() != 3 {
			t.Fatal("did not bypass and drain stale paths", h, time.Since(start), stopped.Load())
		}
	})
}

func TestComputerHardFailureAndDiscoveryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		p := device{IP: "192.168.1.2", Port: 31001}
		other := netip.MustParseAddrPort("192.168.1.2:31002")
		var attempts atomic.Int32
		c, h, err := raceComputerLAN(t.Context(), nil, func(context.Context) (*channel, error) {
			return nil, io.EOF
		}, func(ctx context.Context) computerCandidate {
			return findComputerLAN(ctx, p, []computerLookup{
				{"udp", func(context.Context) netip.AddrPort { return other }},
				{"mdns", func(context.Context) netip.AddrPort { return netip.MustParseAddrPort("192.168.1.2:31001") }},
				{"tailscale", func(context.Context) netip.AddrPort { return other }},
			}, func(ctx context.Context, addr netip.AddrPort) error {
				attempts.Add(1)
				if addr != other || !time.Now().Equal(start) {
					t.Error("retried the cache or delayed a hard failure", addr)
				}
				<-ctx.Done()
				return nil
			})
		})
		if c != nil || h.addr.IsValid() || !errors.Is(err, io.EOF) || attempts.Load() != 1 || time.Since(start) != 3*time.Second {
			t.Fatal("duplicate probe, unbounded discovery or late winner", h, err, attempts.Load())
		}
	})
}

func TestComputerRefreshClosesLosingSocket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		refresh := make(chan struct{}, 1)
		raw, remote := net.Pipe()
		defer remote.Close()
		c, h, err := raceComputerLAN(t.Context(), refresh, func(ctx context.Context) (*channel, error) {
			<-ctx.Done()
			return &channel{Conn: tls.Client(raw, &tls.Config{})}, nil
		}, func(ctx context.Context) computerCandidate {
			refresh <- struct{}{}
			<-ctx.Done()
			return computerCandidate{netip.MustParseAddrPort("192.168.1.2:31001"), "udp"}
		})
		if c != nil || h.addr.IsValid() || err != errComputerRefresh {
			t.Fatal("accepted a late result after refresh", h, err)
		}
		if _, err := remote.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatal("losing socket leaked", err)
		}
	})
}

func TestComputerCanceledDialCannotWin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		raw, remote := net.Pipe()
		defer remote.Close()
		c, h, err := raceComputerLAN(ctx, nil, func(context.Context) (*channel, error) {
			cancel()
			return &channel{Conn: tls.Client(raw, &tls.Config{})}, nil
		}, func(context.Context) computerCandidate {
			t.Error("searched after cancellation")
			return computerCandidate{}
		})
		if c != nil || h.addr.IsValid() || !errors.Is(err, context.Canceled) {
			t.Fatal("canceled cache hit won", h, err)
		}
		if _, err := remote.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatal("canceled dial leaked", err)
		}
	})
}

func TestComputerDiscoveryPolicy(t *testing.T) {
	d := &desktop{}
	p := device{IP: "192.168.1.2", Port: 31001, TailIP: "100.64.0.2", Discovery: strings.Repeat("ab", 32)}
	if got := d.computerLookups(p); len(got) != 2 || got[0].method != "udp" || got[1].method != "mdns" {
		t.Fatal("LAN-only lookup used the tailnet")
	}
	p.Policy = "tail"
	if len(d.computerLookups(p)) != 0 {
		t.Fatal("tail-only device attempted discovery")
	}
	p.Policy = "auto"
	if len(d.computerLookups(p)) != 3 {
		t.Fatal("missing discovery source")
	}
	p.Discovery = ""
	if got := d.computerLookups(p); len(got) != 1 || got[0].method != "tailscale" {
		t.Fatal("unexpected discovery without an FK5 key")
	}
	p.Expires = time.Now().Add(time.Hour).UnixMilli()
	if len(d.computerLookups(p)) != 0 {
		t.Fatal("temporary device queried the tailnet")
	}
}
