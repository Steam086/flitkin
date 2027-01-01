package beacon

import (
	"context"
	"errors"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"golang.org/x/sys/windows"
)

const (
	gatt        = "Windows.Devices.Bluetooth.GenericAttributeProfile."
	bufferClass = "Windows.Security.Cryptography.CryptographicBuffer"
)

// WinRT slots from the Windows SDK's windows.devices.bluetooth.genericattributeprofile.h.
const (
	createProvider                 = 6
	providerError                  = 6
	resultProvider                 = 7
	providerService                = 6
	advertisementStatus            = 7
	addStatusChanged               = 8
	removeStatusChanged            = 9
	statusError                    = 6
	startAdvertisingWithParameters = 11
	stopAdvertising                = 12
	setConnectable                 = 6
	setDiscoverable                = 8

	createCharacteristic = 7
	characteristicError  = 7
	resultCharacteristic = 6
	setStaticValue       = 6
	setProperties        = 8
	setReadProtection    = 10
	setWriteProtection   = 12
	propertyRead         = 2
	propertyWrite        = 8

	createFromByteArray = 9
)

var (
	iidProvider    = guid("31794063-5256-4054-a4f4-7bbe7755a57e")
	iidParameters  = guid("faf73db4-4cff-44c7-8445-040e6ead0063")
	iidAdvertising = guid("e2ce31ab-6315-4c22-9bd7-781dbc3d8d82")
	iidBuffer      = guid("320b7e22-3cb0-4cdf-8663-1d28910065eb")
	// TypedEventHandler<GattServiceProvider, GattServiceProviderAdvertisementStatusChangedEventArgs>
	statusDelegate = eventDelegate(guid("56ce41b0-2570-50d3-a1b1-7e4167e1fde7"), windows.NewCallback(onStatus))
)

func Available() bool {
	return (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") && windows.RtlGetVersion().BuildNumber >= 15063
}

func advertise(ctx context.Context, n api.Nearby, ready func()) error {
	if !Available() {
		return errUnavailable
	}
	if n.Code != "" || len(n.Service) != 36 || len(n.Records) == 0 {
		return errors.New("invalid Bluetooth service")
	}
	if (n.ReplyID == "") != (n.Reply == nil) || n.Reply != nil && len(n.ReplyID) != 36 {
		return errors.New("invalid Bluetooth reply characteristic")
	}
	for id, data := range n.Records {
		if len(id) != 36 || len(data) == 0 || len(data) > 512 || id == n.ReplyID {
			return errors.New("invalid Bluetooth field")
		}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := roInitialize.Call(1) // RO_INIT_MULTITHREADED
	if err := hresult(hr); err != nil {
		reportGATT("startup", err)
		return err
	}
	defer roUninitialize.Call()
	return publish(ctx, n, ready)
}

func publish(ctx context.Context, n api.Nearby, ready func()) (err error) {
	stage := "gatt_service"
	defer func() {
		if err != nil && ctx.Err() == nil {
			reportGATT(stage, err)
		}
	}()
	start, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	factory, err := activate(gatt+"GattServiceProvider", &iidProvider, true)
	if err != nil {
		return err
	}
	defer factory.release()
	result, err := factory.create(start, createProvider, n.Service, nil)
	if err != nil {
		return err
	}
	defer result.release()
	if err := bluetoothResult(result, providerError); err != nil {
		return err
	}
	provider, err := result.get(resultProvider)
	if err != nil {
		return err
	}
	defer provider.release()
	service, err := provider.get(providerService)
	if err != nil {
		return err
	}
	defer service.release()
	stage = "gatt_characteristic"
	buffers, err := activate(bufferClass, &iidBuffer, true)
	if err != nil {
		return err
	}
	defer buffers.release()
	for id, data := range n.Records {
		if err := start.Err(); err != nil {
			return err
		}
		field, err := characteristic(start, service, buffers, id, data)
		if err != nil {
			return err
		}
		defer field.release()
	}
	var replies chan []byte
	if n.Reply != nil {
		field, err := characteristic(start, service, buffers, n.ReplyID, nil)
		if err != nil {
			return err
		}
		defer field.release()
		replies = make(chan []byte, 8)
		unsubscribe, err := listenWrites(ctx, field, replies)
		if err != nil {
			return err
		}
		defer unsubscribe()
	}
	stage = "gatt_advertise"
	params, err := activate(gatt+"GattServiceProviderAdvertisingParameters", &iidAdvertising, false)
	if err != nil {
		return err
	}
	defer params.release()
	if err := params.call(setConnectable, 1); err != nil {
		return err
	}
	if err := params.call(setDiscoverable, 1); err != nil {
		return err
	}
	// Only the event reports BluetoothError. Keep polling even if subscription fails.
	var token int64
	if err := provider.call(addStatusChanged, uintptr(unsafe.Pointer(&statusDelegate)), uintptr(unsafe.Pointer(&token))); err == nil {
		defer provider.call(removeStatusChanged, uintptr(token))
	} else {
		reportGATT("gatt_status", err)
	}
	if err := start.Err(); err != nil {
		return err
	}
	if err := provider.call(startAdvertisingWithParameters, uintptr(unsafe.Pointer(params))); err != nil {
		return err
	}
	defer provider.call(stopAdvertising) // StopAdvertising precedes event removal and service release.
	return monitor(ctx, start, provider, n.Reply, replies, ready)
}

type gattError struct{ reason, key string }

func (e gattError) Error() string { return e.reason }
func (e gattError) Unwrap() error {
	switch e.reason {
	case "disabled_by_policy", "disabled_by_user", "consent_required":
		return syscall.Errno(windows.E_ACCESSDENIED)
	}
	return errUnavailable
}

func reportGATT(stage string, err error) {
	detail := diag.Detail{Stage: stage}
	if failure, ok := err.(gattError); ok {
		detail.Reason = failure.reason
	} else if errors.Is(err, context.DeadlineExceeded) {
		detail.Reason = "timeout"
	} else if errors.Is(err, syscall.Errno(windows.E_ACCESSDENIED)) {
		detail.Reason = "ble_denied"
	}
	diag.Note(diag.LANBluetooth, err, detail)
}

func onStatus(_ uintptr, _ *object, args *object) uintptr {
	if err := bluetoothResult(args, statusError); err != nil {
		reportGATT("gatt_status", err)
	}
	return 0
}

func bluetoothResult(result *object, slot int) error {
	code, err := result.value(slot)
	if err != nil {
		return err
	}
	switch code {
	case 0:
		return nil
	case 1:
		return gattError{"radio_unavailable", "bluetooth.radioOff"}
	case 2:
		return gattError{"resource_in_use", "bluetooth.busy"}
	case 3:
		return gattError{"device_not_connected", "bluetooth.discovery"}
	case 5:
		return gattError{"disabled_by_policy", "bluetooth.permission"}
	case 6:
		return gattError{"ble_unsupported", "bluetooth.unsupported"}
	case 7:
		return gattError{"disabled_by_user", "bluetooth.permission"}
	case 8:
		return gattError{"consent_required", "bluetooth.permission"}
	case 9:
		return gattError{"transport_unsupported", "bluetooth.unsupported"}
	default:
		return gattError{"bluetooth_error", "bluetooth.discovery"}
	}
}

func characteristic(ctx context.Context, service, buffers *object, id string, data []byte) (*object, error) {
	params, err := activate(gatt+"GattLocalCharacteristicParameters", &iidParameters, false)
	if err != nil {
		return nil, err
	}
	defer params.release()
	if data == nil {
		if err := params.call(setProperties, propertyWrite); err != nil {
			return nil, err
		}
		if err := params.call(setWriteProtection, 0); err != nil {
			return nil, err
		}
	} else {
		if err := params.call(setProperties, propertyRead); err != nil {
			return nil, err
		}
		if err := params.call(setReadProtection, 0); err != nil {
			return nil, err
		}
		buffer, err := buffers.get(createFromByteArray, uintptr(len(data)), uintptr(unsafe.Pointer(&data[0])))
		if err != nil {
			return nil, err
		}
		defer buffer.release()
		if err := params.call(setStaticValue, uintptr(unsafe.Pointer(buffer))); err != nil {
			return nil, err
		}
	}
	result, err := service.create(ctx, createCharacteristic, id, params)
	if err != nil {
		return nil, err
	}
	defer result.release()
	if err := bluetoothResult(result, characteristicError); err != nil {
		return nil, err
	}
	return result.get(resultCharacteristic)
}

func monitor(ctx, start context.Context, provider *object, reply func([]byte), replies <-chan []byte, ready func()) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	pending := start.Done()
	sawAbort := false
	for {
		status, err := provider.value(advertisementStatus)
		if err != nil {
			return err
		}
		switch status {
		case 0, 1, 3, 4:
			// WinRT can report Aborted before Started. Once live, any loss is terminal.
			if pending == nil {
				return advertisingFailure(status)
			}
			sawAbort = sawAbort || status == 3
		case 2: // Started
			if pending != nil {
				if err := start.Err(); err != nil {
					return err
				}
				pending = nil
				if sawAbort {
					diag.Notice(diag.LANBluetooth, diag.Detail{Stage: "gatt_advertise", Reason: "started_after_abort"})
				}
				if ready != nil {
					ready()
				}
			}
		default:
			return advertisingFailure(status)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-pending:
			if status != 0 && errors.Is(start.Err(), context.DeadlineExceeded) {
				return advertisingFailure(status)
			}
			return start.Err()
		case data := <-replies:
			if pending == nil && ctx.Err() == nil {
				reply(data)
			}
		case <-tick.C:
		}
	}
}

func advertisingFailure(status uint32) error {
	switch status {
	case 0, 1:
		return gattError{"advertising_stopped", "bluetooth.stopped"}
	case 3:
		return gattError{"advertising_aborted", "bluetooth.aborted"}
	case 4:
		return gattError{"advertising_incomplete", "bluetooth.incomplete"}
	default:
		return errUnavailable
	}
}

func discoveryError(err error) error {
	key := "bluetooth.discovery"
	if failure, ok := err.(gattError); ok {
		key = failure.key
	} else if errors.Is(err, context.DeadlineExceeded) {
		key = "bluetooth.timeout"
	} else if errors.Is(err, errUnavailable) || errors.Is(err, syscall.Errno(windows.REGDB_E_CLASSNOTREG)) {
		key = "bluetooth.unavailable"
	} else if errors.Is(err, syscall.Errno(windows.E_ACCESSDENIED)) {
		key = "bluetooth.permission"
	}
	return i18n.Error(key)
}
