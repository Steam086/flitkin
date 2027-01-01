package beacon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"github.com/ebitengine/purego"
)

var beaconLock sync.Mutex
var loadBeacon = sync.OnceValues(func() (uintptr, error) {
	path, err := os.Executable()
	if err != nil {
		return 0, err
	}
	return purego.Dlopen(filepath.Join(filepath.Dir(path), "../Frameworks/FlitKinNearby.dylib"), purego.RTLD_NOW|purego.RTLD_LOCAL)
})

func Advertise(ctx context.Context, n api.Nearby, ready func(), background bool) error {
	beaconLock.Lock()
	defer beaconLock.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	handle, err := loadBeacon()
	if err != nil {
		return i18n.Error("bluetooth.app")
	}
	if background {
		symbol, err := purego.Dlsym(handle, "FlitKinNearbyAuthorized")
		if err != nil {
			return err
		}
		var authorized func() int32
		purego.RegisterFunc(&authorized, symbol)
		if authorized() != 1 {
			return i18n.Error("bluetooth.permission")
		}
	}
	var start func(string) int32
	var status func() int32
	var stop func()
	var pop func(*byte, int32) int32
	if n.Reply != nil {
		if symbol, err := purego.Dlsym(handle, "FlitKinNearbyPop"); err == nil {
			purego.RegisterFunc(&pop, symbol)
		}
	}
	purego.RegisterLibFunc(&start, handle, "FlitKinNearbyStart")
	purego.RegisterLibFunc(&status, handle, "FlitKinNearbyStatus")
	purego.RegisterLibFunc(&stop, handle, "FlitKinNearbyStop")
	packet, err := json.Marshal(n)
	if err != nil {
		return err
	}
	switch start(string(packet)) {
	case 0:
	case -2:
		return i18n.Error("bluetooth.permission")
	default:
		return i18n.Error("bluetooth.discovery")
	}
	defer stop()
	timer := time.NewTicker(100 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			switch status() {
			case 1:
				if ready != nil {
					ready()
					ready = nil
				}
				if pop != nil {
					var packet [api.NearbyReplySize]byte
					if pop(&packet[0], int32(len(packet))) == int32(len(packet)) {
						n.Reply(packet[:])
					}
				}
			case -2:
				return i18n.Error("bluetooth.permission")
			case -1:
				return i18n.Error("bluetooth.unavailable")
			}
		}
	}
}

var scanLock sync.Mutex

func ScanPairs(ctx context.Context, own string, show func([16]byte, []byte)) (err error) {
	defer func() {
		if err != nil && ctx.Err() == nil {
			diag.Note(diag.LANBluetooth, err, diag.Detail{Stage: "gatt_scan"})
		}
	}()
	scanLock.Lock()
	defer scanLock.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	handle, err := loadBeacon()
	if err != nil {
		return err
	}
	var start func(string) int32
	var next func(*byte, int32) int32
	var stop func()
	for name, fn := range map[string]any{"FlitKinScanStart": &start, "FlitKinScanNext": &next, "FlitKinScanStop": &stop} {
		sym, err := purego.Dlsym(handle, name)
		if err != nil {
			return err
		}
		purego.RegisterFunc(fn, sym)
	}
	if start(own) != 0 {
		return errors.New("Bluetooth scan unavailable")
	}
	defer stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			for ctx.Err() == nil {
				var packet [16 + pairBeaconMax]byte
				n := next(&packet[0], int32(len(packet)))
				if n < 0 {
					return errors.New("Bluetooth scan failed")
				}
				if n == 0 {
					break
				}
				if n >= 16+pairBeaconMin && n <= int32(len(packet)) {
					show([16]byte(packet[:16]), packet[16:n])
				}
			}
		}
	}
}

var permissionSlot = make(chan struct{}, 1)

func BluetoothPermission(ctx context.Context, request bool) string {
	select {
	case permissionSlot <- struct{}{}:
		defer func() { <-permissionSlot }()
	case <-ctx.Done():
		return ""
	}
	handle, err := loadBeacon()
	if err != nil {
		return ""
	}
	symbol, err := purego.Dlsym(handle, "FlitKinBluetoothPermission")
	if err != nil {
		return ""
	}
	var probe func(int32) int32
	purego.RegisterFunc(&probe, symbol)
	defer probe(-1)
	var mode int32
	if request {
		mode = 1
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		switch probe(mode) {
		case 0:
		case 1:
			return "pending"
		case 2:
			return "denied"
		case 3:
			return "restricted"
		case 4:
			return "allowed"
		case 5:
			return "off"
		case 6:
			return "unsupported"
		default:
			return ""
		}
		select {
		case <-ctx.Done():
			return ""
		case <-tick.C:
		}
	}
	return ""
}
