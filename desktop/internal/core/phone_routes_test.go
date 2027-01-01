package core

import (
	"context"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func candidate(ip string, method string) phoneRoute {
	local := "192.168.1.1"
	if net.ParseIP(ip).To4() == nil {
		local = "2001:db8:c::1"
	}
	return phoneRoute{route{net.ParseIP(local), net.ParseIP(ip)}, method}
}

func TestCachedPhoneAvoidsDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := candidate("192.168.1.2", "cache")
		c, err := racePhone(t.Context(), []phoneRoute{h}, func(context.Context, func(phoneRoute)) {
			t.Error("unexpected discovery")
		}, func(ctx context.Context, r route) (*channel, error) {
			return &channel{route: r}, nil
		})
		if err != nil || c.method != "cache" || !c.remote.Equal(h.remote) {
			t.Fatal(c, err)
		}
	})
}

func TestStalePhoneDoesNotDelayIPv6(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stale := candidate("192.168.1.2", "cache")
		good := candidate("2001:db8:f::2", "udp")
		var cancelled atomic.Int32
		start := time.Now()
		c, err := racePhone(t.Context(), []phoneRoute{stale}, func(ctx context.Context, emit func(phoneRoute)) {
			emit(stale)
			emit(good)
			<-ctx.Done()
			cancelled.Add(1)
		}, func(ctx context.Context, r route) (*channel, error) {
			if r.remote.Equal(good.remote) {
				return &channel{route: r}, nil
			}
			<-ctx.Done()
			cancelled.Add(1)
			return nil, ctx.Err()
		})
		if err != nil || c.method != "udp" || !c.remote.Equal(good.remote) || cancelled.Load() != 2 || time.Since(start) != phoneStagger {
			t.Fatal(c, err, cancelled.Load(), time.Since(start))
		}
	})
}

func TestSignedPhoneCanBypassPublicBacklog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		good := candidate("192.168.1.9", "udp")
		var attempts atomic.Int32
		c, err := racePhone(t.Context(), nil, func(ctx context.Context, emit func(phoneRoute)) {
			for i := 2; i <= 20; i++ {
				emit(candidate(net.IPv4(192, 168, 1, byte(i)).String(), "mdns"))
			}
			time.Sleep(2 * phoneStagger)
			emit(good)
			<-ctx.Done()
		}, func(ctx context.Context, r route) (*channel, error) {
			attempts.Add(1)
			if r.remote.Equal(good.remote) {
				return &channel{route: r}, nil
			}
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if err != nil || c.method != "udp" || time.Since(start) != 2*phoneStagger || attempts.Load() != 3 {
			t.Fatal(c, err, time.Since(start), attempts.Load())
		}
	})
}

func TestSignedPhonePreservesSourceOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := candidate("2001:db8:f::2", "udp")
		backup := first
		backup.local = net.ParseIP("2001:db8:c:1::1")
		cached := []phoneRoute{candidate("192.168.1.2", "cache"), candidate("192.168.1.3", "cache")}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		c, err := racePhone(ctx, cached, func(ctx context.Context, emit func(phoneRoute)) {
			emit(first)
			emit(backup)
		}, func(ctx context.Context, r route) (*channel, error) {
			if r.local.Equal(first.local) {
				return &channel{route: r}, nil
			}
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if err != nil || c.method != "udp" {
			t.Fatal("signed fallback displaced preferred source", err)
		}
	})
}

func TestPhoneDialBudgetAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts atomic.Int32
		_, err := racePhone(t.Context(), nil, func(ctx context.Context, emit func(phoneRoute)) {
			for i := 2; i < 40; i++ {
				emit(candidate(net.IPv4(192, 168, 1, byte(i)).String(), "mdns"))
			}
		}, func(ctx context.Context, r route) (*channel, error) {
			attempts.Add(1)
			return nil, errors.New("offline")
		})
		if err == nil || attempts.Load() != 10 {
			t.Fatal(err, attempts.Load())
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		_, err = racePhone(ctx, nil, func(ctx context.Context, emit func(phoneRoute)) {
			emit(candidate("192.168.1.5", "udp"))
			<-ctx.Done()
		}, func(ctx context.Context, r route) (*channel, error) {
			cancel()
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestCachedPhoneIPv6Probe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		nets := []*net.IPNet{
			{IP: net.ParseIP("2001:db8:e:10::1")},
			{IP: net.ParseIP("2001:db8:e:11::1")},
			{IP: net.ParseIP("2001:db8:e:10::2")},
			{IP: net.ParseIP("2001:db8:e:10::3")},
			{IP: net.ParseIP("192.168.1.1"), Mask: net.CIDRMask(24, 32)},
		}
		addresses := []string{"2001:db8:f::9", "192.168.1.2", "2001:db8:10::9"}
		rs := phoneRoutes(nets, addresses, nil, cachedPeer)
		if len(rs) != 5 || !rs[0].local.Equal(nets[0].IP) || rs[1].remote.String() != addresses[1] ||
			!rs[2].local.Equal(nets[1].IP) || !rs[3].local.Equal(nets[2].IP) || !rs[3].remote.Equal(rs[0].remote) {
			t.Fatal(rs)
		}
		var candidates []phoneRoute
		for _, r := range rs {
			candidates = append(candidates, phoneRoute{r, "cache"})
		}
		var canceled atomic.Int32
		c, err := racePhone(t.Context(), candidates, func(context.Context, func(phoneRoute)) {},
			func(ctx context.Context, r route) (*channel, error) {
				if r.local.Equal(nets[1].IP) {
					return nil, os.ErrDeadlineExceeded
				}
				if r.local.Equal(nets[2].IP) {
					return &channel{route: r}, nil
				}
				<-ctx.Done()
				canceled.Add(1)
				return nil, ctx.Err()
			})
		if err != nil || !c.local.Equal(nets[2].IP) || canceled.Load() != 2 {
			t.Fatal(c, err, canceled.Load())
		}
	})
}

func TestPhoneReconnectAcrossIPv6Prefixes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := device{IP: "2001:db8:f:20::9", IPv4: "192.168.1.9"}
		p.IPv6 = p.IP
		nets := []*net.IPNet{
			{IP: net.ParseIP("192.168.1.1"), Mask: net.CIDRMask(24, 32)},
			{IP: net.ParseIP("2001:db8:e:10::1")},
			{IP: net.ParseIP("2001:db8:e:10::2")},
			{IP: net.ParseIP("2001:db8:10:10::1")},
			{IP: net.ParseIP("2001:db8:e:11::1")},
			{IP: net.ParseIP("2001:db8:e:11::2")},
		}
		candidates := new(desktop).phoneCandidates(nets, p)
		start := time.Now()
		c, err := racePhone(t.Context(), candidates, func(context.Context, func(phoneRoute)) {},
			func(ctx context.Context, r route) (*channel, error) {
				if r.local.Equal(nets[3].IP) {
					t.Error("out-of-scope source")
				}
				if r.local.Equal(nets[4].IP) && r.remote.String() == p.IP {
					return &channel{route: r}, nil
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(3 * time.Second):
					return nil, os.ErrDeadlineExceeded
				}
			})
		if err != nil || !c.local.Equal(nets[4].IP) || time.Since(start) != 2*phoneStagger {
			t.Fatal("second prefix not tried alongside IPv4 and first prefix", err, time.Since(start))
		}
	})
}

func TestPhoneRoutesShareDialBudget(t *testing.T) {
	nets := []*net.IPNet{{IP: net.ParseIP("192.168.1.1"), Mask: net.CIDRMask(24, 32)}}
	for i := range 12 {
		ip := net.ParseIP("2001:db8:c:1::1")
		ip[15] += byte(i)
		nets = append(nets, &net.IPNet{IP: ip}, &net.IPNet{IP: ip})
	}
	other := &net.IPNet{IP: net.ParseIP("2001:db8:d:1::1")}
	nets = append(nets, other)
	addresses := []string{"2001:db8:f::9", "2001:db8:f::8", "192.168.1.9"}
	got := phoneRoutes(nets, addresses, nil, cachedPeer)
	if len(got) != 10 || got[2].remote.String() != addresses[2] {
		t.Fatal("IPv4 displaced or dial limit exceeded", got)
	}
	seen := make(map[string]bool)
	for _, r := range got {
		key := r.local.String() + "/" + r.remote.String()
		if seen[key] {
			t.Fatal("duplicate route consumed a slot", key)
		}
		seen[key] = true
	}
	for i := range 2 {
		if got[i].remote.String() != addresses[i] || !got[i].local.Equal(nets[1].IP) ||
			!got[i+3].remote.Equal(got[i].remote) || !got[i+3].local.Equal(other.IP) {
			t.Fatal("phone listeners did not share source prefixes", got)
		}
	}
}

func TestCachedSecondListenerWithoutDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := device{IP: "2001:db8:c:2::1", IPv6: "2001:db8:c:2::2", IPv4: "192.168.1.9"}
		nets := []*net.IPNet{
			{IP: net.ParseIP("2001:db8:f:1::8")},
			{IP: net.ParseIP("192.168.1.1"), Mask: net.CIDRMask(24, 32)},
		}
		candidates := new(desktop).phoneCandidates(nets, p)
		start := time.Now()
		c, err := racePhone(t.Context(), candidates, func(context.Context, func(phoneRoute)) {},
			func(ctx context.Context, r route) (*channel, error) {
				if r.remote.String() == p.IPv6 {
					return &channel{route: r}, nil
				}
				<-ctx.Done()
				return nil, ctx.Err()
			})
		if err != nil || c.method != "cache" || c.remote.String() != p.IPv6 || time.Since(start) != phoneStagger {
			t.Fatal("alternate phone listener not tried promptly", err, time.Since(start))
		}
	})
}

func TestRecoveryDiagnosisRetainsHandshakeFailure(t *testing.T) {
	for _, tc := range []struct {
		err  error
		hint string
	}{
		{errors.New("remote error: tls: unknown certificate"), "fk:phone.certificate"},
		{os.ErrDeadlineExceeded, "fk:phone.timeout"},
		{errors.New("手机证书不匹配"), "fk:phone.verify"},
	} {
		_, err := racePhone(t.Context(), []phoneRoute{candidate("2001:db8::5", "cache"), candidate("192.168.1.6", "cache")},
			func(context.Context, func(phoneRoute)) {}, func(_ context.Context, r route) (*channel, error) {
				if r.remote.To4() != nil {
					return nil, errors.New("no route to host")
				}
				return nil, &phoneHandshakeError{tc.err}
			})
		if !errors.Is(err, tc.err) || phoneIssue(err) != tc.hint {
			t.Fatal(err, phoneIssue(err))
		}
	}
	if phoneIssue(os.ErrDeadlineExceeded) != "fk:phone.lan" {
		t.Fatal("TCP timeout misreported as TLS")
	}
}
