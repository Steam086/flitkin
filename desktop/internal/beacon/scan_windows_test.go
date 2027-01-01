package beacon

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"flitkin/internal/i18n"
	"golang.org/x/sys/windows"
)

func TestWinRTScanAdvertisement(t *testing.T) {
	own := guid("464b5001-0000-0000-0000-000000000002")
	remote := guid("464b5001-2345-6789-0000-111111111111")
	ids := []windows.GUID{guid(testService), own, remote}
	services := fakeObject(map[int]any{7: number(3), 6: func(_ *object, i uint32, out *windows.GUID) uintptr { *out = ids[i]; return 0 }})
	ad := fakeObject(map[int]any{10: returns(services)})
	extra := fakeObject(map[int]any{6: number(1)})
	args := fakeObject(map[int]any{0: queryAs(iidReceived2, extra), 7: func(_ *object, p *uint64) uintptr { *p = 0x123456789abc; return 0 }, 10: returns(ad)})
	identity := fakeObject(nil)
	watcher := fakeObject(map[int]any{0: queryAs(iidUnknown, identity)})
	ch := make(chan scanTarget, 3)
	scanHandlers.Store(identity, scanSink{own, ch, nil})
	defer scanHandlers.Delete(identity)
	onAdvertisement(0, watcher, args)
	scanHandlers.Delete(identity)
	onAdvertisement(0, watcher, args)
	if len(ch) != 1 {
		t.Fatal("did not filter unrelated, local or stale advertisements", len(ch))
	}
	got := <-ch
	if got.address != 0x123456789abc || got.kind != 1 || got.id != remote || got.service() != [16]byte{0x46, 0x4b, 0x50, 1, 0x23, 0x45, 0x67, 0x89, 0, 0, 17, 17, 17, 17, 17, 17} {
		t.Fatal("lost service or device address")
	}
}

func TestWinRTScanRead(t *testing.T) {
	target := scanTarget{id: guid("464b5001-2345-6789-0000-111111111111"), address: 0x123456789abc, kind: 1}
	packet := bytes.Repeat([]byte{0x12}, 82)
	access := fakeObject(map[int]any{3: func(_ *object, p **byte) uintptr { *p = &packet[0]; return 0 }})
	value := fakeObject(map[int]any{0: queryAs(iidBufferAccess, access), 7: number(82)})
	read := completed(fakeObject(map[int]any{6: number(0), 7: returns(value)}))
	field := fakeObject(map[int]any{15: func(_ *object, mode uint32, out **object) uintptr {
		if mode != 1 {
			t.Error("stale read")
		}
		*out = read
		return 0
	}})
	closed := 0
	closer := fakeObject(map[int]any{6: func(uintptr) uintptr { closed++; return 0 }})
	discovery := func(iid windows.GUID, slot int, want windows.GUID, child *object) *object {
		vec := fakeObject(map[int]any{7: number(1), 6: func(_ *object, i uint32, out **object) uintptr { *out = child; return 0 }})
		result := completed(fakeObject(map[int]any{6: number(0), 8: returns(vec)}))
		get := func(g windows.GUID, mode uint32, out **object) uintptr {
			if g != want || mode != 1 {
				t.Error("wrong GATT query")
			}
			*out = result
			return 0
		}
		var query any = func(_ *object, id *windows.GUID, mode uint32, out **object) uintptr { return get(*id, mode, out) }
		if runtime.GOARCH == "arm64" {
			query = func(_ *object, a, b uintptr, mode uint32, out **object) uintptr {
				id := [2]uintptr{a, b}
				return get(*(*windows.GUID)(unsafe.Pointer(&id)), mode, out)
			}
		}
		view := fakeObject(map[int]any{slot: query})
		return fakeObject(map[int]any{0: func(_ *object, id *windows.GUID, out **object) uintptr {
			switch *id {
			case iid:
				*out = view
			case iidClosable:
				*out = closer
			default:
				return uintptr(windows.E_NOINTERFACE)
			}
			return 0
		}})
	}
	service := discovery(iidService3, 14, guid("464b5001-0000-0000-0000-000000000001"), field)
	device := completed(discovery(iidDevice3, 11, target.id, service))
	factory := fakeObject(map[int]any{12: func(_ *object, addr uint64, kind uint32, out **object) uintptr {
		if addr != target.address || kind != target.kind {
			t.Error("wrong device")
		}
		*out = device
		return 0
	}})
	data, err := target.read(context.Background(), factory)
	if err != nil || !bytes.Equal(data, packet) || closed != 2 {
		t.Fatal("read or cleanup failed", err, closed)
	}
}

func TestWinRTScanRotatedRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		oldRead := readPairTarget
		defer func() { readPairTarget = oldRead }()
		target := scanTarget{id: guid("464b5001-aaaa-aaaa-aaaa-aaaaaaaaaaaa"), address: 1}
		reads := byte(0)
		readPairTarget = func(context.Context, scanTarget, *object) ([]byte, error) {
			reads++
			return []byte{reads}, nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		found := make(chan scanTarget)
		shown := make(chan byte, 1)
		done := make(chan error, 1)
		go func() {
			done <- runScanLoop(ctx, nil, nil, found, nil, func(_ [16]byte, data []byte) { shown <- data[0] })
		}()
		for _, step := range []struct {
			delay time.Duration
			want  byte
		}{{0, 1}, {4 * time.Second, 1}, {4 * time.Second, 1}, {2 * time.Second, 2}} {
			time.Sleep(step.delay)
			found <- target
			select {
			case got := <-shown:
				if got != step.want {
					t.Fatalf("read generation %d, want %d", got, step.want)
				}
			case <-time.After(time.Second):
				t.Fatalf("no sighting for read generation %d", step.want)
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestWinRTScanParallelAndStopped(t *testing.T) {
	oldRead := readPairTarget
	t.Cleanup(func() { readPairTarget = oldRead })

	slow := scanTarget{id: guid("464b5001-aaaa-aaaa-aaaa-aaaaaaaaaaaa"), address: 0x111111111111, kind: 1}
	fast := scanTarget{id: guid("464b5001-bbbb-bbbb-bbbb-bbbbbbbbbbbb"), address: 0x222222222222, kind: 1}
	packet := bytes.Repeat([]byte{0x42}, 63)
	slowStarted := make(chan struct{})
	readPairTarget = func(ctx context.Context, target scanTarget, _ *object) ([]byte, error) {
		if target.id == slow.id {
			close(slowStarted)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return packet, nil
	}

	found := make(chan scanTarget, 4)
	stopped := make(chan error, 1)
	got := make(chan [16]byte, 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runScanLoop(ctx, nil, nil, found, stopped, func(svc [16]byte, data []byte) {
			if bytes.Equal(data, packet) {
				got <- svc
			}
		})
	}()

	found <- slow
	select {
	case <-slowStarted:
	case <-time.After(time.Second):
		t.Fatal("slow read never started")
	}
	found <- fast
	select {
	case svc := <-got:
		if svc != fast.service() {
			t.Fatalf("unexpected service %x", svc)
		}
	case <-time.After(time.Second):
		t.Fatal("slow peripheral blocked fast peripheral on Windows")
	}

	identity := fakeObject(nil)
	watcher := fakeObject(map[int]any{0: queryAs(iidUnknown, identity)})
	scanHandlers.Store(identity, scanSink{stopped: stopped})
	defer scanHandlers.Delete(identity)
	onScanStopped(0, watcher, fakeObject(map[int]any{6: number(1)})) // RadioNotAvailable

	select {
	case err := <-done:
		if err == nil || discoveryError(err).Error() != i18n.Wire("bluetooth.radioOff") {
			t.Fatalf("missing watcher stop error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("watcher stop event did not terminate scan loop")
	}

	// Verify status polling fallback when Stopped event is unavailable.
	abortedWatcher := fakeObject(map[int]any{watcherStatus: number(watcherAborted)})
	err := runScanLoop(t.Context(), abortedWatcher, nil, make(chan scanTarget), make(chan error), func([16]byte, []byte) {})
	if !errors.Is(err, errUnavailable) {
		t.Fatalf("aborted watcher status did not fail scan loop: %v", err)
	}
}
