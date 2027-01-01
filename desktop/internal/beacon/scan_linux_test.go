package beacon

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type fakeBlueZScanner struct {
	*dbus.Conn
	adapter     dbus.ObjectPath
	mu          sync.Mutex
	tree        objects
	events      chan string
	rejectDup   bool
	connectHook func(dbus.ObjectPath) *dbus.Error
	connectLE   func(properties) (dbus.ObjectPath, *dbus.Error)
}

func startFakeBlueZScanner(t *testing.T, adapterProps properties, withManagers bool) *fakeBlueZScanner {
	t.Helper()
	path, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon unavailable")
	}
	cmd := exec.CommandContext(t.Context(), path, "--session", "--nofork", "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() || scanner.Text() == "" {
		t.Fatal("private D-Bus did not start")
	}
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", scanner.Text())
	bus, err := dbus.ConnectSystemBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	reply, err := bus.RequestName(bluez, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal("failed to claim test bus name", err)
	}
	adapterIfaces := map[string]properties{adapterIface: adapterProps}
	if withManagers {
		adapterIfaces[gattManager] = properties{}
		adapterIfaces[adManager] = properties{}
	}
	f := &fakeBlueZScanner{
		Conn:    bus,
		adapter: testAdapter,
		tree: objects{
			"/org/bluez/hci0": {adapterIface: {"Powered": dbus.MakeVariant(false)}},
			testAdapter:       adapterIfaces,
		},
		events: make(chan string, 32),
	}
	getObjects := func() (objects, *dbus.Error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		copied := make(objects, len(f.tree))
		for p, ifaces := range f.tree {
			ic := make(map[string]properties, len(ifaces))
			for name, props := range ifaces {
				pc := make(properties, len(props))
				for k, v := range props {
					pc[k] = v
				}
				ic[name] = pc
			}
			copied[p] = ic
		}
		return copied, nil
	}
	if err := bus.ExportMethodTable(map[string]any{"GetManagedObjects": getObjects}, "/", objectsIface); err != nil {
		t.Fatal(err)
	}
	setFilter := func(filter properties) *dbus.Error {
		if filter["Transport"].Value() != "le" {
			return dbus.NewError("org.bluez.Error.InvalidArguments", nil)
		}
		f.mu.Lock()
		rejectDup := f.rejectDup
		f.mu.Unlock()
		if _, hasDup := filter["DuplicateData"]; hasDup && rejectDup {
			f.events <- "filter-reject-dup"
			return dbus.NewError("org.bluez.Error.InvalidArguments", nil)
		}
		if _, hasDup := filter["DuplicateData"]; hasDup {
			f.events <- "filter-dup"
		} else {
			f.events <- "filter-le"
		}
		return nil
	}
	startDisc := func() *dbus.Error { f.events <- "start"; return nil }
	stopDisc := func() *dbus.Error { f.events <- "stop"; return nil }
	connectDevice := func(opts properties) (dbus.ObjectPath, *dbus.Error) {
		f.events <- "adapter connect"
		f.mu.Lock()
		connect := f.connectLE
		f.mu.Unlock()
		if connect == nil {
			return "/", dbus.NewError(busIface+".Error.UnknownMethod", nil)
		}
		return connect(opts)
	}
	if err := bus.ExportMethodTable(map[string]any{
		"SetDiscoveryFilter": setFilter,
		"StartDiscovery":     startDisc,
		"StopDiscovery":      stopDisc,
		"ConnectDevice":      connectDevice,
	}, testAdapter, adapterIface); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakeBlueZScanner) addPeer(t *testing.T, devPath dbus.ObjectPath, advUUIDs []string, liveSvcUUID string, payload []byte, resolveAsync bool) {
	t.Helper()
	svcPath := devPath + "/service0001"
	charPath := svcPath + "/char0001"
	devProps := properties{
		"AddressType":      dbus.MakeVariant("random"),
		"RSSI":             dbus.MakeVariant(int16(-50)),
		"UUIDs":            dbus.MakeVariant(advUUIDs),
		"Connected":        dbus.MakeVariant(false),
		"ServicesResolved": dbus.MakeVariant(false),
		"Paired":           dbus.MakeVariant(false),
	}
	f.mu.Lock()
	f.tree[devPath] = map[string]properties{deviceIface: devProps}
	if liveSvcUUID != "" {
		f.tree[svcPath] = map[string]properties{service: {
			"Device": dbus.MakeVariant(devPath),
			"UUID":   dbus.MakeVariant(liveSvcUUID),
		}}
		f.tree[charPath] = map[string]properties{field: {
			"Service": dbus.MakeVariant(svcPath),
			"UUID":    dbus.MakeVariant(pairFieldUUID),
		}}
	}
	f.mu.Unlock()

	connect := func() *dbus.Error {
		f.events <- "connect " + string(devPath)
		if f.connectHook != nil {
			if err := f.connectHook(devPath); err != nil {
				return err
			}
		}
		f.mu.Lock()
		f.tree[devPath][deviceIface]["Connected"] = dbus.MakeVariant(true)
		if !resolveAsync {
			f.tree[devPath][deviceIface]["ServicesResolved"] = dbus.MakeVariant(true)
		}
		f.mu.Unlock()
		if resolveAsync {
			go func() {
				time.Sleep(20 * time.Millisecond)
				f.mu.Lock()
				f.tree[devPath][deviceIface]["ServicesResolved"] = dbus.MakeVariant(true)
				f.mu.Unlock()
				f.Emit(devPath, propsIface+".PropertiesChanged", deviceIface, properties{
					"Connected":        dbus.MakeVariant(true),
					"ServicesResolved": dbus.MakeVariant(true),
				}, []string{})
			}()
		}
		return nil
	}
	disconnect := func() *dbus.Error {
		f.mu.Lock()
		if f.tree[devPath] != nil {
			f.tree[devPath][deviceIface]["Connected"] = dbus.MakeVariant(false)
			f.tree[devPath][deviceIface]["ServicesResolved"] = dbus.MakeVariant(false)
		}
		f.mu.Unlock()
		f.events <- "disconnect " + string(devPath)
		return nil
	}
	getProp := func(iface, key string) (dbus.Variant, *dbus.Error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.tree[devPath] == nil || f.tree[devPath][iface] == nil {
			return dbus.Variant{}, dbus.NewError(busIface+".Error.UnknownProperty", nil)
		}
		v, ok := f.tree[devPath][iface][key]
		if !ok {
			return dbus.Variant{}, dbus.NewError(busIface+".Error.UnknownProperty", nil)
		}
		return v, nil
	}
	if err := f.ExportMethodTable(map[string]any{"Connect": connect, "Disconnect": disconnect}, devPath, deviceIface); err != nil {
		t.Fatal(err)
	}
	if err := f.ExportMethodTable(map[string]any{"Get": getProp}, devPath, propsIface); err != nil {
		t.Fatal(err)
	}
	if liveSvcUUID != "" {
		readVal := func(_ properties) ([]byte, *dbus.Error) {
			f.events <- "read " + string(devPath)
			return payload, nil
		}
		if err := f.ExportMethodTable(map[string]any{"ReadValue": readVal}, charPath, field); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBlueZInvitationUsesOnlyLE(t *testing.T) {
	const le = "org.bluez.Bearer.LE1"
	const id = "464b5001-1111-2222-3333-444444444444"
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	for _, tc := range []struct {
		name                              string
		connected, paired, added, classic bool
		cached, legacy                    bool
		failure                           string
	}{
		{name: "dual mode"},
		{name: "appears during scan", added: true},
		{name: "classic link is not LE", classic: true},
		{name: "cached service waits for sighting", cached: true},
		{name: "incoming LE", connected: true},
		{name: "paired LE", paired: true},
		{name: "concurrent connection", failure: "InProgress"},
		{name: "already connected", failure: "AlreadyConnected"},
		{name: "LE failure never tries classic", failure: "Failed"},
		{name: "legacy dual mode", legacy: true},
		{name: "legacy missing explicit LE API", legacy: true, failure: "Failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
			payload := bytes.Repeat([]byte{42}, 63)
			add := func() {
				f.addPeer(t, dev, []string{id}, id, payload, false)
				f.mu.Lock()
				ifaces := f.tree[dev]
				props := ifaces[deviceIface]
				props["Address"] = dbus.MakeVariant("11:22:33:44:55:66")
				props["AddressType"] = dbus.MakeVariant("public")
				props["AdvertisingFlags"] = dbus.MakeVariant([]byte{0x1a})
				props["Connected"] = dbus.MakeVariant(tc.connected || tc.classic)
				props["ServicesResolved"] = dbus.MakeVariant(tc.connected)
				props["Paired"] = dbus.MakeVariant(tc.paired)
				if tc.cached || tc.added {
					delete(props, "RSSI")
				}
				if !tc.legacy {
					ifaces["org.bluez.Bearer.BREDR1"] = properties{"Connected": dbus.MakeVariant(tc.classic)}
					ifaces[le] = properties{"Connected": dbus.MakeVariant(tc.connected), "Paired": dbus.MakeVariant(tc.paired)}
				}
				f.mu.Unlock()
				resolve := func() {
					f.mu.Lock()
					if tc.legacy {
						props["Connected"] = dbus.MakeVariant(true)
					} else if ifaces[le] != nil {
						ifaces[le]["Connected"] = dbus.MakeVariant(true)
					}
					props["ServicesResolved"] = dbus.MakeVariant(true)
					f.mu.Unlock()
				}
				if tc.legacy {
					if tc.failure == "" {
						f.mu.Lock()
						f.connectLE = func(opts properties) (dbus.ObjectPath, *dbus.Error) {
							if opts["Address"].Value() != "11:22:33:44:55:66" || opts["AddressType"].Value() != "public" {
								t.Error("ConnectDevice must select LE explicitly")
							}
							resolve()
							return dev, nil
						}
						f.mu.Unlock()
					}
					return
				}
				connect := func() *dbus.Error {
					f.events <- "LE connect"
					if tc.failure != "" {
						if tc.failure != "Failed" {
							resolve()
						}
						return dbus.NewError("org.bluez.Error."+tc.failure, nil)
					}
					resolve()
					return nil
				}
				disconnect := func() *dbus.Error { f.events <- "LE disconnect"; return nil }
				if err := f.ExportMethodTable(map[string]any{"Connect": connect, "Disconnect": disconnect}, dev, le); err != nil {
					t.Fatal(err)
				}
				if tc.added {
					if err := f.Emit("/", objectsIface+".InterfacesAdded", dev, ifaces); err != nil {
						t.Fatal(err)
					}
				}
			}
			if !tc.added {
				add()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- ScanPairs(ctx, "", func(_ [16]byte, got []byte) {
					if !bytes.Equal(got, payload) {
						t.Error("changed invitation")
					}
					f.events <- "found"
				})
			}()
			expect := func(want string) {
				t.Helper()
				if got := receive(t, f.events); got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
			}
			expect("filter-dup")
			expect("start")
			if tc.added {
				add()
			}
			if tc.cached {
				select {
				case got := <-f.events:
					t.Fatalf("cached UUID alone triggered %q", got)
				case <-time.After(50 * time.Millisecond):
				}
				if err := f.Emit(dev, propsIface+".PropertiesChanged", deviceIface, properties{
					"RSSI": dbus.MakeVariant(int16(-42)),
				}, []string{}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.legacy {
				expect("adapter connect")
			} else if !tc.connected {
				expect("LE connect")
			}
			if tc.failure == "Failed" {
				select {
				case got := <-f.events:
					t.Fatalf("unexpected fallback after LE failure: %q", got)
				case <-time.After(50 * time.Millisecond):
				}
			} else {
				expect("read " + string(dev))
				if tc.legacy {
					expect("disconnect " + string(dev))
				} else if !tc.connected && !tc.paired && tc.failure == "" {
					expect("LE disconnect")
				}
				expect("found")
			}
			cancel()
			if err := receive(t, done); err != nil {
				t.Fatal(err)
			}
			expect("stop")
		})
	}
}

func TestBlueZTimeoutWaitsForFreshSightingOrIncomingLE(t *testing.T) {
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	const id = "464b5001-1111-2222-3333-444444444444"
	oldRetry, oldTimeout := scanRetryInterval, scanReadTimeout
	scanRetryInterval, scanReadTimeout = 10*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { scanRetryInterval, scanReadTimeout = oldRetry, oldTimeout })
	for _, stage := range []string{"gatt_le_connect", "gatt_resolve"} {
		t.Run(stage, func(t *testing.T) {
			f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
			f.addPeer(t, dev, []string{id}, id, bytes.Repeat([]byte{42}, 63), false)
			f.mu.Lock()
			f.tree[dev][leIface] = properties{"Connected": dbus.MakeVariant(false)}
			f.mu.Unlock()
			release := make(chan struct{})
			defer close(release)
			connect := func() *dbus.Error {
				f.events <- "LE connect"
				if stage == "gatt_le_connect" {
					<-release
				}
				return dbus.NewError("org.bluez.Error.InProgress", nil)
			}
			if err := f.ExportMethodTable(map[string]any{"Connect": connect}, dev, leIface); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				diag.Run(dir, diag.Desktop, func() int {
					err = ScanPairs(ctx, "", func([16]byte, []byte) { f.events <- "found" })
					return 0
				})
				done <- err
			}()
			expect := func(want string) {
				t.Helper()
				if got := receive(t, f.events); got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
			}
			expect("filter-dup")
			expect("start")
			expect("LE connect")
			select {
			case got := <-f.events:
				t.Fatalf("timeout retried without new evidence: %q", got)
			case <-time.After(2 * scanReadTimeout):
			}
			changed := func(iface, key string, value any) {
				t.Helper()
				if err := f.Emit(dev, propsIface+".PropertiesChanged", iface, properties{key: dbus.MakeVariant(value)}, []string{}); err != nil {
					t.Fatal(err)
				}
			}
			if stage == "gatt_resolve" {
				changed(deviceIface, "RSSI", int16(-45))
				expect("LE connect")
			}
			changed(leIface, "Connected", true)
			changed(deviceIface, "ServicesResolved", true)
			expect("read " + string(dev))
			expect("found")
			cancel()
			if err := receive(t, done); err != nil {
				t.Fatal(err)
			}
			expect("stop")
			log, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "desktop-0.jsonl"))
			if err != nil || !bytes.Contains(log, []byte(`"Reason":"timeout"`)) ||
				!bytes.Contains(log, []byte(`"Stage":"`+stage+`"`)) || bytes.Contains(log, []byte(dev)) || bytes.Contains(log, []byte(id)) {
				t.Fatal("missing or unsafe timeout diagnostic")
			}
		})
	}
}

func TestBlueZScanDiscoveryCacheAndFiltering(t *testing.T) {
	oldRetry := scanRetryInterval
	scanRetryInterval = 40 * time.Millisecond
	t.Cleanup(func() { scanRetryInterval = oldRetry })

	// Central-only adapter without peripheral GATT/advertising managers must still scan.
	f := startFakeBlueZScanner(t, properties{
		"Powered": dbus.MakeVariant(true),
		"Roles":   dbus.MakeVariant([]string{"central"}),
	}, false)

	ownUUID := "464b5001-0000-0000-0000-000000000002"
	staleUUID := "464b5001-1111-1111-1111-111111111111"
	liveUUID := "464b5001-2345-6789-0000-111111111111"
	wantSvc := [16]byte{0x46, 0x4b, 0x50, 1, 0x23, 0x45, 0x67, 0x89, 0, 0, 17, 17, 17, 17, 17, 17}
	payload := bytes.Repeat([]byte{0x5a}, 63)

	devOwn := testAdapter + "/dev_00_00_00_00_00_01"
	devPeer := testAdapter + "/dev_11_22_33_44_55_66"
	f.addPeer(t, devOwn, []string{ownUUID}, ownUUID, payload, false)
	// Simulate BlueZ retaining a stale invitation UUID alongside the fresh live UUID on the same MAC.
	f.addPeer(t, devPeer, []string{testService, staleUUID, liveUUID}, liveUUID, payload, true)

	type sighting struct {
		svc  [16]byte
		data []byte
	}
	found := make(chan sighting, 4)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, ownUUID, func(svc [16]byte, data []byte) {
			found <- sighting{svc, bytes.Clone(data)}
		})
	}()

	if got := receive(t, f.events); got != "filter-dup" {
		t.Fatalf("got %q, want filter-dup", got)
	}
	if got := receive(t, f.events); got != "start" {
		t.Fatalf("got %q, want start", got)
	}
	if got := receive(t, f.events); got != "connect "+string(devPeer) {
		t.Fatalf("got %q, want connect peer", got)
	}
	if got := receive(t, f.events); got != "read "+string(devPeer) {
		t.Fatalf("got %q, want read peer", got)
	}
	if got := receive(t, f.events); got != "disconnect "+string(devPeer) {
		t.Fatalf("got %q, want disconnect peer", got)
	}

	first := receive(t, found)
	if first.svc != wantSvc || !bytes.Equal(first.data, payload) {
		t.Fatalf("unexpected scan result: %x len=%d", first.svc, len(first.data))
	}

	// Spoofed signal from another D-Bus client must be ignored.
	other, err := dbus.ConnectSystemBus()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.Emit(testAdapter+"/dev_99_99_99_99_99_99", propsIface+".PropertiesChanged", deviceIface, properties{
		"UUIDs": dbus.MakeVariant([]string{"464b5001-9999-9999-9999-999999999999"}),
	}, []string{}); err != nil {
		t.Fatal(err)
	}

	// After retry interval, a new advertisement sighting should refresh from cache without reconnecting.
	time.Sleep(50 * time.Millisecond)
	if err := f.Emit(devPeer, propsIface+".PropertiesChanged", deviceIface, properties{
		"RSSI": dbus.MakeVariant(int16(-42)),
	}, []string{}); err != nil {
		t.Fatal(err)
	}
	second := receive(t, found)
	if second.svc != wantSvc || !bytes.Equal(second.data, payload) {
		t.Fatalf("cached refresh mismatch")
	}
	select {
	case ev := <-f.events:
		t.Fatalf("cached refresh reconnected or triggered unexpected D-Bus call: %q", ev)
	case <-time.After(40 * time.Millisecond):
	}

	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, f.events); got != "stop" {
		t.Fatalf("got %q, want stop", got)
	}
}

func TestBlueZScanRechecksReturningPeer(t *testing.T) {
	oldRetry, oldLifetime := scanRetryInterval, pairSightingLifetime
	scanRetryInterval, pairSightingLifetime = 20*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { scanRetryInterval, pairSightingLifetime = oldRetry, oldLifetime })
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	const oldID = "464b5001-1111-2222-3333-444444444444"
	const newID = "464b5001-1111-2222-3333-555555555555"
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
	f.addPeer(t, dev, []string{oldID}, oldID, bytes.Repeat([]byte{1}, 63), false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type sighting struct {
		service [16]byte
		data    []byte
	}
	found := make(chan sighting, 4)
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, "", func(id [16]byte, data []byte) { found <- sighting{id, data} })
	}()
	oldService, _, _ := parseUUID(oldID)
	newService, _, _ := parseUUID(newID)
	if receive(t, found).service != oldService {
		t.Fatal("missing initial invitation")
	}
	// BlueZ still reports the old Device1 UUID, but the GATT service has changed.
	newData := bytes.Repeat([]byte{2}, 63)
	f.addPeer(t, dev, []string{oldID}, newID, newData, false)
	time.Sleep(pairSightingLifetime)
	emit := func(props properties) {
		t.Helper()
		if err := f.Emit(dev, propsIface+".PropertiesChanged", deviceIface, props, []string{}); err != nil {
			t.Fatal(err)
		}
	}
	emit(properties{"ServicesResolved": dbus.MakeVariant(false)})
	select {
	case <-found:
		t.Fatal("unrelated property change revived an expired invitation")
	case <-time.After(50 * time.Millisecond):
	}
	emit(properties{"RSSI": dbus.MakeVariant(int16(-42))})
	if got := receive(t, found); got.service != newService || !bytes.Equal(got.data, newData) {
		t.Fatal("replayed the previous invitation after the peer returned")
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestBlueZScanParallelNonBlocking(t *testing.T) {
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, true)

	slowDev := testAdapter + "/dev_AA_AA_AA_AA_AA_AA"
	fastDev := testAdapter + "/dev_BB_BB_BB_BB_BB_BB"
	slowUUID := "464b5001-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	fastUUID := "464b5001-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	wantFast := [16]byte{0x46, 0x4b, 0x50, 1, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb}
	payload := bytes.Repeat([]byte{0x33}, 82)

	slowRelease := make(chan struct{})
	defer close(slowRelease)
	f.connectHook = func(p dbus.ObjectPath) *dbus.Error {
		if p == slowDev {
			<-slowRelease
			return dbus.NewError("org.bluez.Error.Failed", nil)
		}
		return nil
	}
	f.addPeer(t, slowDev, []string{slowUUID}, slowUUID, payload, false)

	found := make(chan [16]byte, 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, "", func(svc [16]byte, _ []byte) { found <- svc })
	}()
	receive(t, f.events) // filter-dup
	receive(t, f.events) // start
	if got := receive(t, f.events); got != "connect "+string(slowDev) {
		t.Fatalf("expected slow device connect first, got %q", got)
	}

	// While slowDev is blocked inside Connect, fastDev arrives and must complete promptly.
	f.addPeer(t, fastDev, []string{fastUUID}, fastUUID, payload, false)
	if err := f.Emit("/", objectsIface+".InterfacesAdded", fastDev, map[string]properties{
		deviceIface: {
			"AddressType":      dbus.MakeVariant("random"),
			"RSSI":             dbus.MakeVariant(int16(-50)),
			"UUIDs":            dbus.MakeVariant([]string{fastUUID}),
			"Connected":        dbus.MakeVariant(false),
			"ServicesResolved": dbus.MakeVariant(false),
			"Paired":           dbus.MakeVariant(false),
		},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case svc := <-found:
		if svc != wantFast {
			t.Fatalf("unexpected service %x", svc)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled peripheral blocked discovery of second peripheral")
	}

	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestBlueZScanFilterFallbackAndAdapterLoss(t *testing.T) {
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
	f.mu.Lock()
	f.rejectDup = true
	f.mu.Unlock()

	for _, action := range []string{"power", "unplug", "stop"} {
		done := make(chan error, 1)
		go func() { done <- ScanPairs(t.Context(), "", func([16]byte, []byte) {}) }()
		if got := receive(t, f.events); got != "filter-reject-dup" {
			t.Fatalf("%s: got %q", action, got)
		}
		if got := receive(t, f.events); got != "filter-le" {
			t.Fatalf("%s: got %q", action, got)
		}
		if got := receive(t, f.events); got != "start" {
			t.Fatalf("%s: got %q", action, got)
		}
		var err error
		switch action {
		case "power":
			err = f.Emit(testAdapter, propsIface+".PropertiesChanged", adapterIface, properties{"Powered": dbus.MakeVariant(false)}, []string{})
		case "unplug":
			err = f.Emit("/", objectsIface+".InterfacesRemoved", testAdapter, []string{adapterIface})
		case "stop":
			_, err = f.ReleaseName(bluez)
		}
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if err := receive(t, done); err == nil || err.Error() != i18n.Wire("bluetooth.unavailable") {
			t.Fatalf("%s did not report adapter loss: %v", action, err)
		}
		if action != "stop" {
			if got := receive(t, f.events); got != "stop" {
				t.Fatalf("%s: got %q, want stop", action, got)
			}
		}
	}
}

func TestBlueZScanCancelStalledAuth(t *testing.T) {
	path := t.TempDir() + "/bus"
	lis, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()
	lis.SetDeadline(time.Now().Add(3 * time.Second))
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+path)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ScanPairs(ctx, "", func([16]byte, []byte) {}) }()
	conn, err := lis.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled authentication blocked scan cancellation")
	}
}

func TestBlueZCancelCleansUpLateLEConnect(t *testing.T) {
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	const id = "464b5001-1111-2222-3333-444444444444"
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
	f.addPeer(t, dev, []string{id}, id, bytes.Repeat([]byte{42}, 63), false)
	f.mu.Lock()
	f.tree[dev][leIface] = properties{
		"Connected": dbus.MakeVariant(false),
		"Paired":    dbus.MakeVariant(false),
	}
	f.mu.Unlock()
	release := make(chan struct{})
	connect := func() *dbus.Error {
		f.events <- "LE connect"
		<-release
		f.mu.Lock()
		f.tree[dev][leIface]["Connected"] = dbus.MakeVariant(true)
		f.tree[dev][deviceIface]["Connected"] = dbus.MakeVariant(true)
		f.tree[dev][deviceIface]["ServicesResolved"] = dbus.MakeVariant(true)
		f.mu.Unlock()
		return nil
	}
	disconnect := func() *dbus.Error {
		f.mu.Lock()
		f.tree[dev][leIface]["Connected"] = dbus.MakeVariant(false)
		f.tree[dev][deviceIface]["Connected"] = dbus.MakeVariant(false)
		f.mu.Unlock()
		f.events <- "LE disconnect"
		return nil
	}
	if err := f.ExportMethodTable(map[string]any{"Connect": connect, "Disconnect": disconnect}, dev, leIface); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, "", func([16]byte, []byte) { f.events <- "found" })
	}()
	if got := receive(t, f.events); got != "filter-dup" {
		t.Fatalf("got %q, want filter-dup", got)
	}
	if got := receive(t, f.events); got != "start" {
		t.Fatalf("got %q, want start", got)
	}
	if got := receive(t, f.events); got != "LE connect" {
		t.Fatalf("got %q, want LE connect", got)
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, f.events); got != "stop" {
		t.Fatalf("got %q, want stop", got)
	}
	// While Connect is still pending, ScanPairs must not issue a generic or premature disconnect.
	select {
	case ev := <-f.events:
		t.Fatalf("unexpected disconnect while connect still pending: %q", ev)
	case <-time.After(40 * time.Millisecond):
	}
	close(release)
	if got := receive(t, f.events); got != "LE disconnect" {
		t.Fatalf("late connect was not cleaned up via LE disconnect: got %q", got)
	}
}

func TestBlueZPairedDuringReadSkipsDisconnect(t *testing.T) {
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	const id = "464b5001-1111-2222-3333-444444444444"
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
	payload := bytes.Repeat([]byte{42}, 63)
	f.addPeer(t, dev, []string{id}, id, payload, false)
	f.mu.Lock()
	f.tree[dev][leIface] = properties{
		"Connected": dbus.MakeVariant(false),
		"Paired":    dbus.MakeVariant(false),
	}
	f.mu.Unlock()
	connect := func() *dbus.Error {
		f.events <- "LE connect"
		f.mu.Lock()
		f.tree[dev][leIface]["Connected"] = dbus.MakeVariant(true)
		f.tree[dev][deviceIface]["Connected"] = dbus.MakeVariant(true)
		f.tree[dev][deviceIface]["ServicesResolved"] = dbus.MakeVariant(true)
		f.mu.Unlock()
		return nil
	}
	disconnect := func() *dbus.Error {
		f.events <- "LE disconnect"
		return nil
	}
	if err := f.ExportMethodTable(map[string]any{"Connect": connect, "Disconnect": disconnect}, dev, leIface); err != nil {
		t.Fatal(err)
	}
	// Pair the peer while ReadValue is in flight.
	readVal := func(_ properties) ([]byte, *dbus.Error) {
		f.mu.Lock()
		f.tree[dev][deviceIface]["Paired"] = dbus.MakeVariant(true)
		f.tree[dev][leIface]["Paired"] = dbus.MakeVariant(true)
		f.mu.Unlock()
		_ = f.Emit(dev, propsIface+".PropertiesChanged", leIface, properties{"Paired": dbus.MakeVariant(true)}, []string{})
		_ = f.Emit(dev, propsIface+".PropertiesChanged", deviceIface, properties{"Paired": dbus.MakeVariant(true)}, []string{})
		time.Sleep(20 * time.Millisecond)
		f.events <- "read " + string(dev)
		return payload, nil
	}
	if err := f.ExportMethodTable(map[string]any{"ReadValue": readVal}, dev+"/service0001/char0001", field); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, "", func([16]byte, []byte) { f.events <- "found" })
	}()
	if got := receive(t, f.events); got != "filter-dup" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "start" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "LE connect" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "read "+string(dev) {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "found" {
		t.Fatalf("got %q, want found without disconnecting newly paired peer", got)
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, f.events); got != "stop" {
		t.Fatalf("got %q, want stop", got)
	}
}

func TestBlueZScanCacheExpiresByReadAgeAndRevalidatesFrozenHint(t *testing.T) {
	oldRetry, oldLifetime := scanRetryInterval, pairSightingLifetime
	scanRetryInterval, pairSightingLifetime = 25*time.Millisecond, 90*time.Millisecond
	t.Cleanup(func() { scanRetryInterval, pairSightingLifetime = oldRetry, oldLifetime })
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	const frozenID = "464b5001-1111-2222-3333-444444444444"
	const rotated1 = "464b5001-1111-2222-3333-555555555555"
	const rotated2 = "464b5001-1111-2222-3333-666666666666"
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
	f.addPeer(t, dev, []string{frozenID}, frozenID, bytes.Repeat([]byte{1}, 63), false)
	type sighting struct {
		service [16]byte
		data    []byte
	}
	found := make(chan sighting, 16)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, "", func(id [16]byte, data []byte) { found <- sighting{id, bytes.Clone(data)} })
	}()
	svc0, _, _ := parseUUID(frozenID)
	svc1, _, _ := parseUUID(rotated1)
	svc2, _, _ := parseUUID(rotated2)
	if receive(t, found).service != svc0 {
		t.Fatal("missing initial invitation")
	}
	emitRSSI := func(rssi int16) {
		t.Helper()
		if err := f.Emit(dev, propsIface+".PropertiesChanged", deviceIface, properties{"RSSI": dbus.MakeVariant(rssi)}, []string{}); err != nil {
			t.Fatal(err)
		}
	}
	// Rotate GATT service while BlueZ keeps advertising only the frozen initial UUID.
	// Frequent RSSI updates below pairSightingLifetime must not postpone GATT re-read forever.
	f.addPeer(t, dev, []string{frozenID}, rotated1, bytes.Repeat([]byte{2}, 63), false)
	deadline := time.Now().Add(600 * time.Millisecond)
	got1 := false
	for !got1 && time.Now().Before(deadline) {
		time.Sleep(35 * time.Millisecond)
		emitRSSI(-44)
		for draining := true; draining; {
			select {
			case s := <-found:
				if s.service == svc1 {
					got1 = true
				}
			default:
				draining = false
			}
		}
	}
	if !got1 {
		t.Fatal("cached replays postponed GATT refresh past pairSightingLifetime")
	}
	// Rotate a second time behind the same frozen UUID; the hint must not be permanently blacklisted.
	f.addPeer(t, dev, []string{frozenID}, rotated2, bytes.Repeat([]byte{3}, 63), false)
	deadline = time.Now().Add(600 * time.Millisecond)
	got2 := false
	for !got2 && time.Now().Before(deadline) {
		time.Sleep(35 * time.Millisecond)
		emitRSSI(-43)
		for draining := true; draining; {
			select {
			case s := <-found:
				if s.service == svc2 {
					got2 = true
				}
			default:
				draining = false
			}
		}
	}
	if !got2 {
		t.Fatal("frozen hint was permanently blacklisted after the first rotation")
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestBlueZTimeoutPreservesMidAttemptSighting(t *testing.T) {
	oldRetry, oldTimeout := scanRetryInterval, scanReadTimeout
	scanRetryInterval, scanReadTimeout = 20*time.Millisecond, 80*time.Millisecond
	t.Cleanup(func() { scanRetryInterval, scanReadTimeout = oldRetry, oldTimeout })
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	const id = "464b5001-1111-2222-3333-444444444444"
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
	f.addPeer(t, dev, []string{id}, id, bytes.Repeat([]byte{42}, 63), false)
	f.mu.Lock()
	f.tree[dev][leIface] = properties{"Connected": dbus.MakeVariant(false)}
	f.mu.Unlock()
	var calls int
	connect := func() *dbus.Error {
		calls++
		f.events <- "LE connect"
		if calls == 1 {
			return dbus.NewError("org.bluez.Error.InProgress", nil)
		}
		f.mu.Lock()
		f.tree[dev][leIface]["Connected"] = dbus.MakeVariant(true)
		f.tree[dev][deviceIface]["Connected"] = dbus.MakeVariant(true)
		f.tree[dev][deviceIface]["ServicesResolved"] = dbus.MakeVariant(true)
		f.mu.Unlock()
		return nil
	}
	disconnect := func() *dbus.Error {
		f.events <- "LE disconnect"
		return nil
	}
	if err := f.ExportMethodTable(map[string]any{"Connect": connect, "Disconnect": disconnect}, dev, leIface); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, "", func([16]byte, []byte) { f.events <- "found" })
	}()
	if got := receive(t, f.events); got != "filter-dup" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "start" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "LE connect" {
		t.Fatalf("got %q", got)
	}
	// Emit a fresh RSSI mid-attempt before the first attempt times out.
	time.Sleep(35 * time.Millisecond)
	if err := f.Emit(dev, propsIface+".PropertiesChanged", deviceIface, properties{"RSSI": dbus.MakeVariant(int16(-41))}, []string{}); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, f.events); got != "LE connect" {
		t.Fatalf("mid-attempt sighting was erased by timeout: got %q", got)
	}
	if got := receive(t, f.events); got != "read "+string(dev) {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "LE disconnect" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "found" {
		t.Fatalf("got %q", got)
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestBlueZInProgressRequiresLiveLEConnectionBeforeResolve(t *testing.T) {
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	const id = "464b5001-1111-2222-3333-444444444444"
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
	f.addPeer(t, dev, []string{id}, id, bytes.Repeat([]byte{42}, 63), false)
	f.mu.Lock()
	f.tree[dev][deviceIface]["Connected"] = dbus.MakeVariant(true)
	f.tree[dev][deviceIface]["ServicesResolved"] = dbus.MakeVariant(true)
	f.tree[dev]["org.bluez.Bearer.BREDR1"] = properties{"Connected": dbus.MakeVariant(true)}
	f.tree[dev][leIface] = properties{"Connected": dbus.MakeVariant(false), "Paired": dbus.MakeVariant(false)}
	f.mu.Unlock()
	connect := func() *dbus.Error {
		f.events <- "LE connect"
		return dbus.NewError("org.bluez.Error.InProgress", nil)
	}
	if err := f.ExportMethodTable(map[string]any{"Connect": connect}, dev, leIface); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, "", func([16]byte, []byte) { f.events <- "found" })
	}()
	if got := receive(t, f.events); got != "filter-dup" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "start" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "LE connect" {
		t.Fatalf("got %q", got)
	}
	select {
	case ev := <-f.events:
		t.Fatalf("read proceeded using Classic ServicesResolved before LE connected: %q", ev)
	case <-time.After(60 * time.Millisecond):
	}
	f.mu.Lock()
	f.tree[dev][leIface]["Connected"] = dbus.MakeVariant(true)
	f.mu.Unlock()
	if err := f.Emit(dev, propsIface+".PropertiesChanged", leIface, properties{"Connected": dbus.MakeVariant(true)}, []string{}); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, f.events); got != "read "+string(dev) {
		t.Fatalf("got %q, want read after LE connected", got)
	}
	if got := receive(t, f.events); got != "found" {
		t.Fatalf("got %q, want found", got)
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, f.events); got != "stop" {
		t.Fatalf("got %q, want stop", got)
	}
}

func TestBlueZTimeoutBlocksDuplicateConnectAndCleansLateCompletion(t *testing.T) {
	oldRetry, oldTimeout := scanRetryInterval, scanReadTimeout
	scanRetryInterval, scanReadTimeout = 15*time.Millisecond, 70*time.Millisecond
	t.Cleanup(func() { scanRetryInterval, scanReadTimeout = oldRetry, oldTimeout })
	const dev = testAdapter + "/dev_11_22_33_44_55_66"
	const id = "464b5001-1111-2222-3333-444444444444"
	f := startFakeBlueZScanner(t, properties{"Powered": dbus.MakeVariant(true)}, false)
	f.addPeer(t, dev, []string{id}, id, bytes.Repeat([]byte{42}, 63), false)
	f.mu.Lock()
	f.tree[dev][leIface] = properties{"Connected": dbus.MakeVariant(false), "Paired": dbus.MakeVariant(false)}
	f.mu.Unlock()
	release := make(chan struct{})
	connect := func() *dbus.Error {
		f.events <- "LE connect"
		<-release
		f.mu.Lock()
		f.tree[dev][leIface]["Connected"] = dbus.MakeVariant(true)
		f.tree[dev][deviceIface]["Connected"] = dbus.MakeVariant(true)
		f.mu.Unlock()
		return nil
	}
	disconnect := func() *dbus.Error {
		f.mu.Lock()
		f.tree[dev][leIface]["Connected"] = dbus.MakeVariant(false)
		f.tree[dev][deviceIface]["Connected"] = dbus.MakeVariant(false)
		f.mu.Unlock()
		f.events <- "LE disconnect"
		return nil
	}
	if err := f.ExportMethodTable(map[string]any{"Connect": connect, "Disconnect": disconnect}, dev, leIface); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ScanPairs(ctx, "", func([16]byte, []byte) { f.events <- "found" })
	}()
	if got := receive(t, f.events); got != "filter-dup" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "start" {
		t.Fatalf("got %q", got)
	}
	if got := receive(t, f.events); got != "LE connect" {
		t.Fatalf("got %q", got)
	}
	// Let the first read time out while Connect is still pending in BlueZ.
	time.Sleep(100 * time.Millisecond)
	if err := f.Emit(dev, propsIface+".PropertiesChanged", deviceIface, properties{"RSSI": dbus.MakeVariant(int16(-40))}, []string{}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-f.events:
		t.Fatalf("duplicate connect started while first LE connect was still pending: %q", ev)
	case <-time.After(60 * time.Millisecond):
	}
	close(release)
	if got := receive(t, f.events); got != "LE disconnect" {
		t.Fatalf("timed-out connect that succeeded late was not cleaned up: got %q", got)
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, f.events); got != "stop" {
		t.Fatalf("got %q, want stop", got)
	}
}
