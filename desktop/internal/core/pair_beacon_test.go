//go:build linux || windows

package core

import (
	"context"
	"slices"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestNativePairBeaconScope(t *testing.T) {
	ip := manualTestIP(t)
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	for _, tc := range []struct{ available, discover, requested bool }{
		{true, true, true}, {true, false, true}, {true, true, false}, {false, true, true},
	} {
		e := &Engine{d: d}
		if tc.available {
			e.broadcast = func(context.Context, api.Nearby) error {
				t.Error("foreground invitation started background advertising")
				return nil
			}
		}
		s, err := e.Snapshot()
		must(t, err)
		if slices.Contains(s.Capabilities, api.PairBLE) != tc.available {
			t.Fatal("incorrect capability", tc)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		var invite api.Invite
		want := tc.available && tc.discover && tc.requested
		_, err = e.Pair(ctx, api.PairRequest{IP: ip, Discover: tc.discover, Bluetooth: tc.requested},
			func(i api.Invite) {
				invite = i
				if (e.foregroundBLE > 0) != want {
					t.Error("wrong background preemption", tc)
				}
				cancel()
			}, nil)
		cancel()
		if err == nil || invite.Code == "" || (invite.Beacon != nil) != want || e.foregroundBLE != 0 {
			t.Fatal("unexpected invitation or leaked foreground state", tc)
		}
		if want {
			n := invite.Beacon
			if n.Until != invite.Until || len(n.Records[pairField]) != 63 || n.Code != "" || n.ReplyID != "" {
				t.Fatal("invalid single-address BLE record")
			}
		}
	}
}
