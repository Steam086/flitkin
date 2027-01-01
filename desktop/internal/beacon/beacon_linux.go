package beacon

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

const (
	bluez        = "org.bluez"
	adapterIface = "org.bluez.Adapter1"
	gattManager  = "org.bluez.GattManager1"
	adManager    = "org.bluez.LEAdvertisingManager1"
	objectsIface = "org.freedesktop.DBus.ObjectManager"
	propsIface   = "org.freedesktop.DBus.Properties"
	busIface     = "org.freedesktop.DBus"
)

func Available() bool {
	if os.Getenv("DBUS_SYSTEM_BUS_ADDRESS") != "" {
		return true
	}
	for _, path := range []string{"/run/dbus/system_bus_socket", "/var/run/dbus/system_bus_socket"} {
		if st, err := os.Stat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
			return true
		}
	}
	return false
}

func discoveryError(err error) error {
	key := "bluetooth.discovery"
	var failure dbus.Error
	if errors.Is(err, os.ErrPermission) {
		key = "bluetooth.bluezPermission"
	} else if errors.Is(err, errUnavailable) {
		key = "bluetooth.unavailable"
	} else if errors.As(err, &failure) {
		switch failure.Name {
		case busIface + ".Error.AccessDenied", "org.bluez.Error.NotAuthorized":
			key = "bluetooth.bluezPermission"
		case busIface + ".Error.NameHasNoOwner", busIface + ".Error.ServiceUnknown", "org.bluez.Error.NotReady":
			key = "bluetooth.unavailable"
		}
	}
	return i18n.Error(key)
}

var errUnavailable = errors.New("BlueZ unavailable")

func reportBlueZ(stage string, err error) {
	detail := diag.Detail{Stage: stage}
	var failure dbus.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		detail.Reason = "timeout"
	case errors.Is(err, os.ErrPermission):
		detail.Reason = "ble_denied"
	case errors.Is(err, errUnavailable):
		detail.Reason = "radio_unavailable"
	case errors.As(err, &failure):
		switch failure.Name {
		case busIface + ".Error.AccessDenied", "org.bluez.Error.NotAuthorized":
			detail.Reason = "ble_denied"
		case busIface + ".Error.NameHasNoOwner", busIface + ".Error.ServiceUnknown", "org.bluez.Error.NotReady":
			detail.Reason = "radio_unavailable"
		default:
			detail.Reason = "bluetooth_error"
		}
	}
	diag.Note(diag.LANBluetooth, err, detail)
}

func selectAdapter(tree objects) dbus.ObjectPath {
	var selected dbus.ObjectPath
	for path, ifaces := range tree {
		if ifaces[adapterIface]["Powered"].Value() != true || ifaces[gattManager] == nil || ifaces[adManager] == nil {
			continue
		}
		roles, _ := ifaces[adapterIface]["Roles"].Value().([]string)
		if len(roles) > 0 && !slices.Contains(roles, "peripheral") && !slices.Contains(roles, "central-peripheral") {
			continue
		}
		if slots, ok := ifaces[adManager]["SupportedInstances"].Value().(byte); ok && slots == 0 {
			continue
		}
		if selected == "" || path < selected {
			selected = path
		}
	}
	return selected
}

func advertise(ctx context.Context, n api.Nearby, ready func()) (err error) {
	stage := "startup"
	defer func() {
		if err != nil && ctx.Err() == nil {
			reportBlueZ(stage, err)
		}
	}()
	start, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	// Give authentication a deadline without closing the bus before unregistration.
	lifetime, closeBus := context.WithCancel(context.Background())
	defer closeBus()
	interrupt := context.AfterFunc(start, closeBus)
	bus, err := dbus.ConnectSystemBus(dbus.WithContext(lifetime))
	interrupt()
	if err != nil {
		return err
	}
	defer bus.Close()

	signals := make(chan *dbus.Signal, 8)
	bus.Signal(signals)
	if err := bus.AddMatchSignalContext(start, dbus.WithMatchSender(busIface), dbus.WithMatchInterface(busIface),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, bluez)); err != nil {
		return err
	}
	var owner string
	if err := bus.BusObject().CallWithContext(start, busIface+".GetNameOwner", 0, bluez).Store(&owner); err != nil {
		return err
	}
	if err := bus.AddMatchSignalContext(start, dbus.WithMatchSender(owner), dbus.WithMatchInterface(objectsIface),
		dbus.WithMatchMember("InterfacesRemoved")); err != nil {
		return err
	}
	if err := bus.AddMatchSignalContext(start, dbus.WithMatchSender(owner), dbus.WithMatchInterface(propsIface),
		dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, adapterIface)); err != nil {
		return err
	}
	var tree objects
	if err := bus.Object(owner, "/").CallWithContext(start, objectsIface+".GetManagedObjects", 0).Store(&tree); err != nil {
		return err
	}
	path := selectAdapter(tree)
	if path == "" {
		return errUnavailable
	}
	stage = "gatt_service"
	app := application{ctx: ctx, owner: dbus.Sender(owner), released: make(chan struct{}, 1)}
	if err := app.export(bus, n); err != nil {
		return err
	}
	adapter := bus.Object(owner, path)
	if err := adapter.CallWithContext(start, gattManager+".RegisterApplication", 0, appPath, properties{}).Err; err != nil {
		return err
	}
	defer unregister(adapter, gattManager+".UnregisterApplication", appPath)
	stage = "gatt_advertise"
	if err := adapter.CallWithContext(start, adManager+".RegisterAdvertisement", 0, adPath, properties{}).Err; err != nil {
		return err
	}
	defer unregister(adapter, adManager+".UnregisterAdvertisement", adPath)
	stop()
	if ready != nil && ctx.Err() == nil {
		ready()
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case data := <-app.replies:
			if ctx.Err() == nil {
				n.Reply(data)
			}
		case <-app.released:
			return errUnavailable
		case sig := <-signals:
			if sig == nil || adapterLost(sig, owner, path) {
				return errUnavailable
			}
		}
	}
}

var unregisterTimeout = 2 * time.Second

func unregister(adapter dbus.BusObject, method string, path dbus.ObjectPath) {
	ctx, cancel := context.WithTimeout(context.Background(), unregisterTimeout)
	defer cancel()
	adapter.CallWithContext(ctx, method, 0, path)
}

func adapterLost(sig *dbus.Signal, owner string, path dbus.ObjectPath) bool {
	switch sig.Name {
	case busIface + ".NameOwnerChanged":
		return sig.Sender == busIface && len(sig.Body) == 3 && sig.Body[0] == bluez && sig.Body[1] == owner
	case objectsIface + ".InterfacesRemoved":
		if sig.Sender == owner && len(sig.Body) == 2 && sig.Body[0] == path {
			gone, _ := sig.Body[1].([]string)
			return slices.Contains(gone, adapterIface) || slices.Contains(gone, gattManager) || slices.Contains(gone, adManager)
		}
	case propsIface + ".PropertiesChanged":
		if sig.Sender == owner && sig.Path == path && len(sig.Body) == 3 && sig.Body[0] == adapterIface {
			changed, _ := sig.Body[1].(properties)
			return changed["Powered"].Value() == false
		}
	}
	return false
}
