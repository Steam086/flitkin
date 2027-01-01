package beacon

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestBlueZHardware(t *testing.T) {
	if os.Getenv("FLITKIN_TEST_BLUEZ") != "1" {
		t.Skip("set FLITKIN_TEST_BLUEZ=1 to briefly advertise a synthetic test UUID")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- advertise(ctx, testBeacon(), func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("BlueZ failed to register both GATT and advertising: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for BlueZ advertising")
	}
	scanCtx, stopScan := context.WithTimeout(ctx, 300*time.Millisecond)
	err := ScanPairs(scanCtx, testService, func([16]byte, []byte) {})
	stopScan()
	cancel()
	if adErr := <-done; adErr != nil {
		t.Fatal("BlueZ advertising failed:", adErr)
	}
	if err != nil {
		t.Fatal("BlueZ concurrent LE scan failed:", err)
	}
}

func TestBlueZCancelStalledAuthentication(t *testing.T) {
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
	go func() { done <- Advertise(ctx, testBeacon(), nil, false) }()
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
		t.Fatal("stalled authentication blocked cancellation")
	}
}

const testAdapter dbus.ObjectPath = "/org/bluez/hci1"

type testBlueZ struct {
	*dbus.Conn
	events chan string
}

func privateBlueZ(t *testing.T, failAdvertisement bool) *testBlueZ {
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
	b := &testBlueZ{bus, make(chan string, 16)}
	getObjects := func() (objects, *dbus.Error) {
		return objects{
			"/org/bluez/hci0": {
				adapterIface: {"Powered": dbus.MakeVariant(false)},
				gattManager:  {}, adManager: {},
			},
			testAdapter: {
				adapterIface: {"Powered": dbus.MakeVariant(true), "Roles": dbus.MakeVariant([]string{"peripheral"})},
				gattManager:  {}, adManager: {},
			},
		}, nil
	}
	if err := bus.ExportMethodTable(map[string]any{"GetManagedObjects": getObjects}, "/", objectsIface); err != nil {
		t.Fatal(err)
	}
	for iface, kind := range map[string]string{adManager: "Advertisement", gattManager: "Application"} {
		register := func(sender dbus.Sender, object dbus.ObjectPath, _ properties) *dbus.Error {
			if kind == "Application" {
				b.events <- string(sender)
			} else if failAdvertisement {
				return dbus.NewError(busIface+".Error.AccessDenied", nil)
			}
			b.events <- "register " + string(object)
			return nil
		}
		unregister := func(object dbus.ObjectPath) *dbus.Error {
			b.events <- "unregister " + string(object)
			return nil
		}
		if err := bus.ExportMethodTable(map[string]any{"Register" + kind: register, "Unregister" + kind: unregister}, testAdapter, iface); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for BlueZ test event")
		var zero T
		return zero
	}
}

func (b *testBlueZ) expect(t *testing.T, events ...string) {
	t.Helper()
	for _, want := range events {
		if got := receive(t, b.events); got != want {
			t.Fatalf("got event %q, want %q", got, want)
		}
	}
}

func TestBlueZGATT(t *testing.T) {
	b := privateBlueZ(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ticket := testBeacon()
	replies := make(chan []byte, 2)
	ticket.Reply = func(packet []byte) { replies <- packet }
	done := make(chan error, 1)
	go func() { done <- Advertise(ctx, ticket, func() { b.events <- "ready" }, false) }()
	sender := receive(t, b.events)
	b.expect(t, "register "+string(appPath), "register "+string(adPath), "ready")
	var tree objects
	if err := b.Object(sender, appPath).Call(objectsIface+".GetManagedObjects", 0).Store(&tree); err != nil {
		t.Fatal(err)
	}
	record := servicePath + "/record0"
	writePath := servicePath + "/reply"
	if len(tree) != 3 || tree[servicePath][service]["UUID"].Value() != testService ||
		tree[record][field]["UUID"].Value() != testField || tree[writePath][field]["UUID"].Value() != testReply {
		t.Fatalf("bad GATT declarations: %v", tree)
	}
	var ad properties
	if err := b.Object(sender, adPath).Call(propsIface+".GetAll", 0, adIface).Store(&ad); err != nil {
		t.Fatal(err)
	}
	ids, _ := ad["ServiceUUIDs"].Value().([]string)
	if len(ids) != 1 || ids[0] != testService || ad["Type"].Value() != "peripheral" || ad["Discoverable"].Value() != true {
		t.Fatalf("bad advertisement: %v", ad)
	}
	read := b.Object(sender, record)
	for _, offset := range []uint16{0, 22, 124, 151} {
		var got []byte
		opts := properties{"offset": dbus.MakeVariant(offset)}
		if err := read.Call(field+".ReadValue", 0, opts).Store(&got); err != nil || !bytes.Equal(got, ticket.Records[testField][offset:]) {
			t.Fatalf("bad long read at %d: %v", offset, err)
		}
	}
	if read.Call(field+".ReadValue", 0, properties{"offset": dbus.MakeVariant(uint16(152))}).Err == nil {
		t.Fatal("read beyond end accepted")
	}
	reply := bytes.Repeat([]byte{4}, api.NearbyReplySize)
	write := b.Object(sender, writePath)
	if write.Call(field+".WriteValue", 0, reply[:5], properties{}).Err == nil ||
		write.Call(field+".WriteValue", 0, reply, properties{"offset": dbus.MakeVariant(uint16(4))}).Err == nil ||
		write.Call(field+".WriteValue", 0, reply, properties{"prepare-authorize": dbus.MakeVariant(true)}).Err == nil {
		t.Fatal("accepted invalid reply")
	}
	other, err := dbus.ConnectSystemBus()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if other.Object(sender, appPath).Call(objectsIface+".GetManagedObjects", 0).Err == nil ||
		other.Object(sender, record).Call(field+".ReadValue", 0, properties{}).Err == nil ||
		other.Object(sender, writePath).Call(field+".WriteValue", 0, reply, properties{}).Err == nil ||
		other.Object(sender, adPath).Call(adIface+".Release", 0).Err == nil {
		t.Fatal("accepted call from a different D-Bus owner")
	}
	if err := write.Call(field+".WriteValue", 0, reply, properties{}).Err; err != nil {
		t.Fatal(err)
	}
	if got := receive(t, replies); !bytes.Equal(got, reply) {
		t.Fatal("missing or altered reply")
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	b.expect(t, "unregister "+string(adPath), "unregister "+string(appPath))
}

func TestBlueZRegistrationDenied(t *testing.T) {
	b := privateBlueZ(t, true)
	err := Advertise(t.Context(), testBeacon(), func() { t.Error("reported ready after failure") }, false)
	if err == nil || err.Error() != i18n.Wire("bluetooth.bluezPermission") {
		t.Fatalf("missing permission error: %v", err)
	}
	receive(t, b.events)
	b.expect(t, "register "+string(appPath), "unregister "+string(appPath))
}

func TestBlueZQueuedPairExpires(t *testing.T) {
	b := privateBlueZ(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Background()(ctx, testBeacon()) }()
	receive(t, b.events)
	b.expect(t, "register "+string(appPath), "register "+string(adPath))
	n := testBeacon()
	n.ReplyID, n.Reply = "", nil
	n.Until = time.Now().Add(25 * time.Millisecond)
	waiting := make(chan error, 1)
	go func() { waiting <- Advertise(ctx, n, func() { t.Error("queued beacon took over the radio") }, false) }()
	if err := receive(t, waiting); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	b.expect(t, "unregister "+string(adPath), "unregister "+string(appPath))
}

func TestBlueZLossAndRecovery(t *testing.T) {
	b := privateBlueZ(t, false)
	for _, action := range []string{"release", "power", "unplug", "stop"} {
		done := make(chan error, 1)
		n := testBeacon()
		n.ReplyID, n.Reply = "", nil
		go func() { done <- Advertise(t.Context(), n, nil, false) }()
		sender := receive(t, b.events)
		b.expect(t, "register "+string(appPath), "register "+string(adPath))
		var err error
		switch action {
		case "release":
			err = b.Object(sender, adPath).Call(adIface+".Release", 0).Err
		case "power":
			err = b.Emit(testAdapter, propsIface+".PropertiesChanged", adapterIface, properties{"Powered": dbus.MakeVariant(false)}, []string{})
		case "unplug":
			err = b.Emit("/", objectsIface+".InterfacesRemoved", testAdapter, []string{gattManager})
		case "stop":
			_, err = b.ReleaseName(bluez)
		}
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if err := receive(t, done); err == nil || err.Error() != i18n.Wire("bluetooth.unavailable") {
			t.Fatalf("%s did not report loss: %v", action, err)
		}
		b.expect(t, "unregister "+string(adPath), "unregister "+string(appPath))
	}
}
