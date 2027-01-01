package core

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func TestTransferNoticeBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var times []time.Duration
		var wide []bool
		transferNotices(t.Context(), func(b bool) {
			times = append(times, time.Since(start))
			wide = append(wide, b)
		})
		if !slices.Equal(times, []time.Duration{500 * time.Millisecond, 3500 * time.Millisecond, 8500 * time.Millisecond, 20 * time.Second, 45 * time.Second, 90 * time.Second}) ||
			!slices.Equal(wide, []bool{false, true, false, true, false, true}) {
			t.Fatalf("unexpected schedule %v %v", times, wide)
		}
	})
	for _, tc := range []struct {
		stop  time.Duration
		count int
	}{
		{100 * time.Millisecond, 0}, {time.Second, 1}, {quickConnectWindow, 2},
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), tc.stop)
			defer cancel()
			n := 0
			transferNotices(ctx, func(bool) { n++ })
			if n != tc.count {
				t.Fatalf("got %d notices within %v", n, tc.stop)
			}
		})
	}
}

func TestTransferNoticeScope(t *testing.T) {
	lan := &net.IPNet{IP: net.IPv4(192, 168, 7, 2), Mask: net.CIDRMask(24, 32)}
	p := device{IP: "2001:db8::1", IPv4: "192.168.7.3"}
	if !transferTarget(lan, p, false).Equal(net.ParseIP(p.IPv4)) ||
		!transferTarget(lan, p, true).Equal(net.ParseIP("192.168.7.255")) {
		t.Fatal("missing targeted hint or broadcast fallback")
	}
	for _, addr := range []string{"", "192.168.7.2", "192.168.8.3", "203.0.113.4"} {
		if !transferTarget(lan, device{IP: addr}, false).Equal(net.ParseIP("192.168.7.255")) {
			t.Fatal("unsafe target", addr)
		}
	}
	for _, cidr := range []string{"192.168.1.2/31", "203.0.113.4/24", "2001:db8::1/64"} {
		ip, n, err := net.ParseCIDR(cidr)
		must(t, err)
		n.IP = ip
		if transferTarget(n, p, true) != nil {
			t.Fatal("unsafe broadcast", cidr)
		}
	}
}

func TestBatchWaitBackoffAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), quickConnectWindow)
		defer cancel()
		start := time.Now()
		var times []time.Duration
		err := waitForPhone(ctx, nil, func(context.Context) error {
			times = append(times, time.Since(start))
			return io.EOF
		})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != quickConnectWindow ||
			!slices.Equal(times, []time.Duration{0, 250 * time.Millisecond, time.Second, 3 * time.Second, 5 * time.Second, 7 * time.Second}) {
			t.Fatal(err, times)
		}
	})
}

func TestWakeOnlyWaitingGeneration(t *testing.T) {
	c := &controller{phone: device{Pin: "phone"}}
	b := &batch{pin: c.phone.Pin, ready: make(chan struct{}, 1), Job: api.Job{Waiting: true}}
	e := &Engine{phones: map[string]*controller{b.pin: c}, jobs: []*batch{b}}
	e.wakeBatch(&controller{phone: c.phone})
	e.wakeBatch(&controller{phone: device{Pin: "other"}})
	if len(b.ready) != 0 {
		t.Fatal("unrelated or replaced controller woke the job")
	}
	e.wakeBatch(c)
	e.wakeBatch(c)
	if len(b.ready) != 1 {
		t.Fatal("address changes did not coalesce")
	}
	<-b.ready
	b.Waiting = false
	e.wakeBatch(c)
	if len(b.ready) != 0 {
		t.Fatal("interrupted a started transfer")
	}
}

func TestDirectPhoneSendScope(t *testing.T) {
	if !directPhoneSend(api.Batch{Kind: api.Send}, device{}) {
		t.Fatal("missing direct send")
	}
	for _, p := range []device{{Policy: "auto"}, {Policy: "tail"}, {Port: 1234}, {Expires: 1}} {
		if directPhoneSend(api.Batch{Kind: api.Send}, p) {
			t.Fatal("bypassed route or temporary grant")
		}
	}
	for _, kind := range []string{api.Upload, api.Download} {
		if directPhoneSend(api.Batch{Kind: kind}, device{}) {
			t.Fatal("bypassed folder authorization")
		}
	}
}

func TestConnectionIssueCategories(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errNoPhoneLAN, "no_lan"},
		{errPhoneNotFound, "not_found"},
		{&phoneHandshakeError{context.DeadlineExceeded}, "timeout"},
		{&phoneHandshakeError{io.EOF}, "handshake"},
		{errors.New("private-address-or-system-error"), "unreachable"},
	} {
		if got := connectionIssue(tc.err); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
