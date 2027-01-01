#!/bin/sh
set -eu
umask 077
dir=${XDG_RUNTIME_DIR:?Set XDG_RUNTIME_DIR}/flitkin-bluez
mkdir -p "$dir"
exec xdg-dbus-proxy unix:path=/run/dbus/system_bus_socket "$dir/bus" \
  --filter --see=org.bluez \
  --call=org.bluez=org.freedesktop.DBus.ObjectManager.GetManagedObjects@/ \
  --call=org.bluez=org.freedesktop.DBus.Properties.Get \
  --call=org.bluez=org.bluez.Adapter1.SetDiscoveryFilter \
  --call=org.bluez=org.bluez.Adapter1.StartDiscovery \
  --call=org.bluez=org.bluez.Adapter1.StopDiscovery \
  --call=org.bluez=org.bluez.Adapter1.ConnectDevice \
  --call=org.bluez=org.bluez.Bearer.LE1.Connect \
  --call=org.bluez=org.bluez.Bearer.LE1.Disconnect \
  --call=org.bluez=org.bluez.Device1.Connect \
  --call=org.bluez=org.bluez.Device1.Disconnect \
  --call=org.bluez=org.bluez.GattCharacteristic1.ReadValue \
  --call=org.bluez=org.bluez.GattManager1.RegisterApplication \
  --call=org.bluez=org.bluez.GattManager1.UnregisterApplication \
  --call=org.bluez=org.bluez.LEAdvertisingManager1.RegisterAdvertisement \
  --call=org.bluez=org.bluez.LEAdvertisingManager1.UnregisterAdvertisement \
  --broadcast=org.bluez=org.freedesktop.DBus.ObjectManager.InterfacesAdded \
  --broadcast=org.bluez=org.freedesktop.DBus.ObjectManager.InterfacesRemoved \
  --broadcast=org.bluez=org.freedesktop.DBus.Properties.PropertiesChanged
