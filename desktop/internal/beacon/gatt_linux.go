package beacon

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/godbus/dbus/v5"

	"flitkin/internal/api"
)

const (
	appPath     dbus.ObjectPath = "/com/flitkin/gatt"
	servicePath                 = appPath + "/service"
	adPath      dbus.ObjectPath = "/com/flitkin/advertisement"
	service                     = "org.bluez.GattService1"
	field                       = "org.bluez.GattCharacteristic1"
	adIface                     = "org.bluez.LEAdvertisement1"
)

type properties = map[string]dbus.Variant
type objects = map[dbus.ObjectPath]map[string]properties

type application struct {
	ctx      context.Context
	owner    dbus.Sender
	released chan struct{}
	replies  chan []byte
}

// The sender must be the same unique BlueZ owner used for both registrations.
func (a *application) check(sender dbus.Sender) *dbus.Error {
	if sender != a.owner || a.ctx.Err() != nil {
		return dbus.NewError("org.bluez.Error.NotPermitted", nil)
	}
	return nil
}

func (a *application) export(bus *dbus.Conn, n api.Nearby) error {
	if n.Code != "" || len(n.Service) != 36 || len(n.Records) == 0 || (n.ReplyID == "") != (n.Reply == nil) {
		return errors.New("invalid Bluetooth service")
	}
	tree := objects{servicePath: {service: {
		"UUID":    dbus.MakeVariant(n.Service),
		"Primary": dbus.MakeVariant(true),
	}}}
	characteristic := func(path dbus.ObjectPath, id, flag string, methods map[string]any) error {
		tree[path] = map[string]properties{field: {
			"Service": dbus.MakeVariant(servicePath),
			"UUID":    dbus.MakeVariant(id),
			"Flags":   dbus.MakeVariant([]string{flag}),
		}}
		return bus.ExportMethodTable(methods, path, field)
	}
	for i, id := range slices.Sorted(maps.Keys(n.Records)) {
		data := n.Records[id]
		if len(id) != 36 || len(data) == 0 || len(data) > 512 {
			return errors.New("invalid Bluetooth record")
		}
		path := servicePath + dbus.ObjectPath("/record"+strconv.Itoa(i))
		read := func(sender dbus.Sender, opts properties) ([]byte, *dbus.Error) {
			if err := a.check(sender); err != nil {
				return nil, err
			}
			offset, _ := opts["offset"].Value().(uint16)
			if int(offset) > len(data) {
				return nil, dbus.NewError("org.bluez.Error.InvalidOffset", nil)
			}
			return data[offset:], nil
		}
		if err := characteristic(path, id, "read", map[string]any{"ReadValue": read}); err != nil {
			return err
		}
	}
	if n.Reply != nil {
		a.replies = make(chan []byte, 8)
		if err := characteristic(servicePath+"/reply", n.ReplyID, "write", map[string]any{"WriteValue": a.write}); err != nil {
			return err
		}
	}
	getObjects := func(sender dbus.Sender) (objects, *dbus.Error) {
		return tree, a.check(sender)
	}
	if err := bus.ExportMethodTable(map[string]any{"GetManagedObjects": getObjects}, appPath, objectsIface); err != nil {
		return err
	}
	for path, ifaces := range tree {
		for name, props := range ifaces {
			if err := a.exportProperties(bus, path, name, props); err != nil {
				return err
			}
		}
	}
	if err := a.exportProperties(bus, adPath, adIface, properties{
		"Type":         dbus.MakeVariant("peripheral"),
		"Discoverable": dbus.MakeVariant(true),
		"ServiceUUIDs": dbus.MakeVariant([]string{n.Service}),
		"Timeout":      dbus.MakeVariant(uint16(max(1, time.Until(n.Until)/time.Second+1))),
	}); err != nil {
		return err
	}
	return bus.ExportMethodTable(map[string]any{"Release": a.release}, adPath, adIface)
}

func (a *application) exportProperties(bus *dbus.Conn, path dbus.ObjectPath, name string, props properties) error {
	getAll := func(sender dbus.Sender, iface string) (properties, *dbus.Error) {
		if iface != name {
			return nil, &dbus.ErrMsgUnknownInterface
		}
		return props, a.check(sender)
	}
	get := func(sender dbus.Sender, iface, key string) (dbus.Variant, *dbus.Error) {
		all, err := getAll(sender, iface)
		if err != nil {
			return dbus.Variant{}, err
		}
		v, ok := all[key]
		if !ok {
			return dbus.Variant{}, dbus.NewError(busIface+".Error.UnknownProperty", nil)
		}
		return v, nil
	}
	return bus.ExportMethodTable(map[string]any{"GetAll": getAll, "Get": get}, path, propsIface)
}

func (a *application) write(sender dbus.Sender, value []byte, opts properties) *dbus.Error {
	if err := a.check(sender); err != nil {
		return err
	}
	if offset, _ := opts["offset"].Value().(uint16); offset != 0 {
		return dbus.NewError("org.bluez.Error.InvalidOffset", nil)
	}
	if len(value) != api.NearbyReplySize {
		return dbus.NewError("org.bluez.Error.InvalidValueLength", nil)
	}
	if opts["prepare-authorize"].Value() == true {
		return dbus.NewError("org.bluez.Error.NotSupported", nil)
	}
	select {
	case a.replies <- value:
		return nil
	default:
		return dbus.NewError("org.bluez.Error.InProgress", nil)
	}
}

func (a *application) release(sender dbus.Sender) *dbus.Error {
	if err := a.check(sender); err != nil {
		return err
	}
	select {
	case a.released <- struct{}{}:
	default:
	}
	return nil
}
