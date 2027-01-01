package beacon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"golang.org/x/sys/windows"
)

func TestWindowsHardware(t *testing.T) {
	if os.Getenv("FLITKIN_TEST_WINRT") != "1" {
		t.Skip("requires a dedicated Windows BLE peripheral")
	}
	for _, mode := range []string{"pair", "reconnect"} {
		t.Run(mode, func(t *testing.T) {
			n := testBeacon()
			if mode == "pair" {
				n.ReplyID, n.Reply = "", nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			dir := t.TempDir()
			ready := false
			var err error
			diag.Run(dir, diag.Desktop, func() int {
				err = Advertise(ctx, n, func() {
					ready = true
					time.AfterFunc(time.Second, cancel)
				}, false)
				return 0
			})
			data, readErr := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "desktop-0.jsonl"))
			if readErr != nil {
				t.Error("could not read test diagnostics")
			}
			dec := json.NewDecoder(bytes.NewReader(data))
			for dec.More() {
				var row struct {
					Event         diag.Event
					Stage, Reason string
					Cause         []string
				}
				if dec.Decode(&row) != nil {
					t.Fatal("invalid test diagnostics")
				}
				if row.Event == diag.LANBluetooth {
					t.Log(row.Stage, row.Reason, row.Cause)
				}
			}
			if err != nil || !ready {
				t.Fatal("GATT registration and advertising failed", err)
			}
		})
	}
}

// Exercise the Windows ABI without registering anything with a real adapter.
func fakeObject(slots map[int]any) *object {
	o := &object{new([23]uintptr)}
	o.vtable[2] = windows.NewCallback(func(uintptr) uintptr { return 1 })
	for slot, fn := range slots {
		o.vtable[slot] = windows.NewCallback(fn)
	}
	return o
}

func returns(o *object) func(*object, **object) uintptr {
	return func(_ *object, out **object) uintptr { *out = o; return 0 }
}
func number(n uint32) func(*object, *uint32) uintptr {
	return func(_ *object, out *uint32) uintptr { *out = n; return 0 }
}
func queryAs(id windows.GUID, o *object) func(*object, *windows.GUID, **object) uintptr {
	return func(_ *object, in *windows.GUID, out **object) uintptr {
		if *in != id {
			return uintptr(windows.E_NOINTERFACE)
		}
		*out = o
		return 0
	}
}
func completed(result *object) *object {
	info := fakeObject(map[int]any{7: number(1), 10: func(uintptr) uintptr { return 0 }})
	return fakeObject(map[int]any{0: queryAs(iidAsyncInfo, info), 8: returns(result)})
}

func TestWinRTService(t *testing.T) {
	n := testBeacon()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var events []string
	var data []byte
	var props uint32
	var connectable, discoverable bool
	identity := fakeObject(nil)
	field := fakeObject(map[int]any{
		0: queryAs(iidUnknown, identity),
		20: func(_ *object, delegate unsafe.Pointer, token *int64) uintptr {
			if delegate != unsafe.Pointer(&writeDelegate) {
				t.Error("wrong delegate")
			}
			*token = 0x112233445566
			events = append(events, "subscribe")
			return 0
		},
		21: func(_ *object, token uintptr) uintptr {
			if uint64(token) != 0x112233445566 {
				t.Error("wrong event token")
			}
			events = append(events, "unsubscribe")
			return 0
		},
	})
	buffer := fakeObject(nil)
	buffers := fakeObject(map[int]any{9: func(_ *object, size uint32, p *byte, out **object) uintptr {
		data = bytes.Clone(unsafe.Slice(p, size))
		*out = buffer
		return 0
	}})
	params := fakeObject(map[int]any{
		6: func(_, value *object) uintptr {
			if value != buffer || !bytes.Equal(data, n.Records[testField]) {
				t.Error("bad static value")
			}
			events = append(events, "read")
			return 0
		},
		8: func(_ *object, v uint32) uintptr { props = v; return 0 },
		10: func(_ *object, v uint32) uintptr {
			if v != 0 || props != 2 {
				t.Error("read properties")
			}
			return 0
		},
		12: func(_ *object, v uint32) uintptr {
			if v != 0 || props != 8 {
				t.Error("write properties")
			}
			return 0
		},
	})
	ad := fakeObject(map[int]any{
		6: func(_ *object, v uint32) uintptr { connectable = v == 1; return 0 },
		8: func(_ *object, v uint32) uintptr { discoverable = v == 1; return 0 },
	})
	charResult := completed(fakeObject(map[int]any{6: returns(field), 7: number(0)}))
	createField := func(id windows.GUID, p *object, out **object) uintptr {
		if p != params || (props == 2 && id != guid(testField)) || (props == 8 && id != guid(testReply)) {
			t.Error("wrong characteristic")
		}
		*out = charResult
		return 0
	}
	service := fakeObject(nil)
	provider := fakeObject(map[int]any{
		6: returns(service), 7: number(2),
		8: func(_ *object, listener unsafe.Pointer, token *int64) uintptr {
			if listener != unsafe.Pointer(&statusDelegate) {
				t.Error("wrong status delegate")
			}
			*token = 0x778899001122
			events = append(events, "watch")
			return 0
		},
		9: func(_ *object, token uintptr) uintptr {
			if uint64(token) != 0x778899001122 {
				t.Error("wrong status event token")
			}
			events = append(events, "unwatch")
			return 0
		},
		11: func(_, p *object) uintptr {
			if p != ad || !connectable || !discoverable {
				t.Error("incomplete advertising parameters")
			}
			events = append(events, "start")
			return 0
		},
		12: func(uintptr) uintptr { events = append(events, "stop"); return 0 },
	})
	serviceResult := completed(fakeObject(map[int]any{6: number(0), 7: returns(provider)}))
	create := func(id windows.GUID, out **object) uintptr {
		if id != guid(testService) {
			t.Error("wrong advertised UUID")
		}
		*out = serviceResult
		return 0
	}
	factory := fakeObject(nil)
	if runtime.GOARCH == "arm64" {
		factory.vtable[6] = windows.NewCallback(func(_ uintptr, a, b uintptr, out **object) uintptr {
			return create(*(*windows.GUID)(unsafe.Pointer(&[2]uintptr{a, b})), out)
		})
		service.vtable[7] = windows.NewCallback(func(_ uintptr, a, b uintptr, p *object, out **object) uintptr {
			return createField(*(*windows.GUID)(unsafe.Pointer(&[2]uintptr{a, b})), p, out)
		})
	} else {
		factory.vtable[6] = windows.NewCallback(func(_ uintptr, id *windows.GUID, out **object) uintptr { return create(*id, out) })
		service.vtable[7] = windows.NewCallback(func(_ uintptr, id *windows.GUID, p *object, out **object) uintptr { return createField(*id, p, out) })
	}
	old := activate
	defer func() { activate = old }()
	activate = func(name string, iid *windows.GUID, static bool) (*object, error) {
		switch {
		case name == gatt+"GattServiceProvider" && static && *iid == iidProvider:
			return factory, nil
		case name == gatt+"GattLocalCharacteristicParameters" && !static && *iid == iidParameters:
			return params, nil
		case name == gatt+"GattServiceProviderAdvertisingParameters" && !static && *iid == iidAdvertising:
			return ad, nil
		case name == bufferClass && static && *iid == iidBuffer:
			return buffers, nil
		}
		return nil, errUnavailable
	}
	want := bytes.Repeat([]byte{44}, api.NearbyReplySize)
	n.Reply = func(b []byte) {
		if !bytes.Equal(b, want) {
			t.Error("wrong reply")
		}
		events = append(events, "reply")
		cancel()
	}
	err := publish(ctx, n, func() {
		events = append(events, "ready")
		testWrites(t, field, want)
	})
	if err != nil || !slices.Equal(events, []string{"read", "subscribe", "watch", "start", "ready", "reply", "stop", "unwatch", "unsubscribe"}) {
		t.Fatal(events, err)
	}
	if _, ok := writeHandlers.Load(identity); ok {
		t.Fatal("leaked write handler")
	}

	events = nil
	n.Reply, n.ReplyID = nil, ""
	pair, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	err = publish(pair, n, func() {
		events = append(events, "ready")
		stop()
	})
	if err != nil || !slices.Equal(events, []string{"read", "watch", "start", "ready", "stop", "unwatch"}) {
		t.Fatal("pairing must expose only a read characteristic", events, err)
	}

	events = nil
	provider.vtable[8] = windows.NewCallback(func(_ *object, _ unsafe.Pointer, _ *int64) uintptr {
		return uintptr(windows.E_NOINTERFACE)
	})
	poll, end := context.WithTimeout(t.Context(), 2*time.Second)
	defer end()
	err = publish(poll, n, func() {
		events = append(events, "ready")
		end()
	})
	if err != nil || !slices.Equal(events, []string{"read", "start", "ready", "stop"}) {
		t.Fatal("status subscription failure prevented polling", events, err)
	}
}

func testWrites(t *testing.T, field *object, packet []byte) {
	t.Helper()
	for _, tc := range []struct{ offset, size, code uint32 }{{1, 80, 7}, {0, 79, 13}, {0, 80, 0}} {
		got := uint32(255)
		done := false
		access := fakeObject(map[int]any{3: func(_ *object, p **byte) uintptr { *p = &packet[0]; return 0 }})
		value := fakeObject(map[int]any{0: queryAs(iidBufferAccess, access), 7: number(tc.size)})
		req := fakeObject(map[int]any{6: returns(value), 7: number(tc.offset), 8: number(0),
			12: func(uintptr) uintptr { got = 0; return 0 },
			13: func(_ uintptr, v uint32) uintptr { got = v; return 0 },
		})
		deferral := fakeObject(map[int]any{6: func(uintptr) uintptr { done = true; return 0 }})
		args := fakeObject(map[int]any{7: returns(deferral), 8: returns(completed(req))})
		syscall.SyscallN(writeDelegate.table[3], uintptr(unsafe.Pointer(&writeDelegate)), uintptr(unsafe.Pointer(field)), uintptr(unsafe.Pointer(args)))
		if got != tc.code || !done {
			t.Errorf("write %+v: got %d, completed=%v", tc, got, done)
		}
	}
}

func TestWinRTAdvertisingStartup(t *testing.T) {
	for _, initial := range []uint32{1, 3, 4} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		reads, ready := 0, 0
		provider := fakeObject(map[int]any{7: func(_ *object, out *uint32) uintptr {
			reads++
			if reads == 1 {
				*out = initial
			} else {
				*out = 2
			}
			return 0
		}})
		dir := t.TempDir()
		diag.Run(dir, diag.Desktop, func() int {
			err := monitor(ctx, ctx, provider, nil, nil, func() {
				ready++
				if reads < 2 {
					t.Error("reported ready before full advertising")
				}
				cancel()
			})
			if err != nil || ready != 1 {
				t.Errorf("startup status %d, ready %d: %v", initial, ready, err)
			}
			return 0
		})
		cancel()
		data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "desktop-0.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(`"Reason":"started_after_abort"`)) != (initial == 3) {
			t.Errorf("incorrect recovery diagnostic for initial status %d", initial)
		}
	}
}

func TestWinRTAbortDuringStartupIsCancellable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	provider := fakeObject(map[int]any{7: func(_ *object, out *uint32) uintptr {
		*out = 3
		cancel()
		return 0
	}})
	err := monitor(ctx, start, provider, nil, nil, func() { t.Error("aborted service reported ready") })
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation reported as advertising failure", err)
	}
}

func TestWinRTFailureReasons(t *testing.T) {
	for _, tc := range []struct {
		code uint32
		key  string
	}{{1, "bluetooth.radioOff"}, {2, "bluetooth.busy"}, {6, "bluetooth.unsupported"}, {9, "bluetooth.unsupported"}} {
		err := bluetoothResult(fakeObject(map[int]any{6: number(tc.code)}), 6)
		if err == nil || discoveryError(err).Error() != i18n.Wire(tc.key) {
			t.Errorf("BluetoothError %d: %v", tc.code, err)
		}
	}
}

func TestWinRTStatusDiagnostics(t *testing.T) {
	dir := t.TempDir()
	diag.Run(dir, diag.Desktop, func() int {
		for _, code := range []uint32{0, 2} {
			args := fakeObject(map[int]any{6: number(code)})
			syscall.SyscallN(statusDelegate.table[3], uintptr(unsafe.Pointer(&statusDelegate)), 0, uintptr(unsafe.Pointer(args)))
		}
		reportGATT("gatt_service", syscall.Errno(0x8007013c))
		return 0
	})
	data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "desktop-0.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte(`"Event":"lan.bluetooth"`)) != 2 ||
		!bytes.Contains(data, []byte(`"Stage":"gatt_status"`)) ||
		!bytes.Contains(data, []byte(`"Reason":"resource_in_use"`)) ||
		!bytes.Contains(data, []byte(`"Stage":"gatt_service"`)) ||
		!bytes.Contains(data, []byte("errno_2147942716")) {
		t.Error("missing or spurious GATT diagnostics")
	}
}

func TestWinRTFallback(t *testing.T) {
	for status, key := range map[uint32]string{
		0: "bluetooth.timeout", 1: "bluetooth.stopped", 3: "bluetooth.aborted", 4: "bluetooth.incomplete",
	} {
		start, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		err := monitor(t.Context(), start, fakeObject(map[int]any{7: number(status)}), nil, nil, func() { t.Error("false positive") })
		cancel()
		if err == nil {
			t.Fatal("accepted advertisement status", status)
		}
		if discoveryError(err).Error() != i18n.Wire(key) {
			t.Fatal("wrong fallback", status, err)
		}
	}
	status := uint32(2)
	provider := fakeObject(map[int]any{7: func(_ *object, out *uint32) uintptr { *out = status; return 0 }})
	start, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	err := monitor(start, start, provider, nil, nil, func() { status = 3 })
	if status != 3 || !errors.Is(err, errUnavailable) {
		t.Fatal("lost advertisement was not reported", err)
	}
	for _, code := range []uint32{5, 7, 8} {
		err := bluetoothResult(fakeObject(map[int]any{6: number(code)}), 6)
		if !errors.Is(err, syscall.Errno(windows.E_ACCESSDENIED)) || discoveryError(err).Error() != i18n.Wire("bluetooth.permission") {
			t.Fatal(code, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cancelled := false
	info := fakeObject(map[int]any{7: number(0), 9: func(uintptr) uintptr { cancelled = true; return 0 }})
	op := fakeObject(map[int]any{0: queryAs(iidAsyncInfo, info)})
	if _, err := op.await(ctx); !errors.Is(err, context.Canceled) || !cancelled {
		t.Fatal("stalled operation did not cancel", err)
	}
}
