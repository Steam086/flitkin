package beacon

import (
	"context"
	"encoding/binary"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"flitkin/internal/diag"
	"golang.org/x/sys/windows"
)

const (
	watcherStatus         = 10
	watcherSetScanMode    = 12
	watcherStart          = 17
	watcherStop           = 18
	watcherAddReceived    = 19
	watcherRemoveReceived = 20
	watcherAddStopped     = 21
	watcherRemoveStopped  = 22
	watcherStopped        = 3
	watcherAborted        = 4

	maxParallelReads = 4
	maxScanAttempts  = 32
)

var (
	iidWatcher         = guid("a6ac336f-f3d3-4297-8d6c-c81ea6623f40")
	iidReceived2       = guid("12d9c87b-0399-5f0e-a348-53b02b6b162e")
	iidDeviceStatics2  = guid("5f12c06b-3bac-43e8-ad16-563271bd41c2")
	iidDevice3         = guid("aee9e493-44ac-40dc-af33-b2c13c01ca46")
	iidService3        = guid("b293a950-0c53-437c-a9b3-5c3210c6e569")
	iidClosable        = guid("30d5a829-7fa4-4026-83bb-d75bae4ea99e")
	pairCharacteristic = guid("464b5001-0000-0000-0000-000000000001")
	scanHandlers       sync.Map
	scanLock           sync.Mutex
	scanRetryInterval  = 4 * time.Second
	scanReadTimeout    = 5 * time.Second
	readPairTarget     = readWinRTPair
	// TypedEventHandler<BluetoothLEAdvertisementWatcher, BluetoothLEAdvertisementReceivedEventArgs>
	scanDelegate = eventDelegate(guid("bc943712-833c-5160-89f1-6c6337ae449d"), windows.NewCallback(onAdvertisement))
	// TypedEventHandler<BluetoothLEAdvertisementWatcher, BluetoothLEAdvertisementWatcherStoppedEventArgs>
	scanStopDelegate = eventDelegate(guid("9936a4db-dc99-55c3-9e9b-bf4854bd9eab"), windows.NewCallback(onScanStopped))
)

type scanTarget struct {
	id      windows.GUID
	address uint64
	kind    uint32
}

type scanSink struct {
	own     windows.GUID
	found   chan<- scanTarget
	stopped chan<- error
}

type scanReadResult struct {
	target scanTarget
	data   []byte
	err    error
}

func (t scanTarget) service() (id [16]byte) {
	binary.BigEndian.PutUint32(id[:], t.id.Data1)
	binary.BigEndian.PutUint16(id[4:], t.id.Data2)
	binary.BigEndian.PutUint16(id[6:], t.id.Data3)
	copy(id[8:], t.id.Data4[:])
	return
}

func onAdvertisement(_ uintptr, sender, args *object) uintptr {
	identity, err := sender.query(&iidUnknown)
	if err != nil {
		return 0
	}
	defer identity.release()
	v, ok := scanHandlers.Load(identity)
	if !ok {
		return 0
	}
	sink := v.(scanSink)
	ad, err := args.get(10) // Advertisement
	if err != nil {
		return 0
	}
	defer ad.release()
	ids, err := ad.get(10) // ServiceUuids
	if err != nil {
		return 0
	}
	defer ids.release()
	n, err := ids.value(7)
	if err != nil {
		return 0
	}
	for i := uint32(0); i < min(n, 16); i++ {
		target := scanTarget{kind: 2}
		if ids.call(6, uintptr(i), uintptr(unsafe.Pointer(&target.id))) != nil || target.id.Data1 != 0x464b5001 || target.id == sink.own {
			continue
		}
		if args.call(7, uintptr(unsafe.Pointer(&target.address))) != nil || target.address == 0 {
			return 0
		}
		if extra, err := args.query(&iidReceived2); err == nil {
			if kind, err := extra.value(6); err == nil {
				target.kind = kind
			}
			extra.release()
		}
		select {
		case sink.found <- target:
		default:
		}
	}
	return 0
}

func onScanStopped(_ uintptr, sender, args *object) uintptr {
	identity, err := sender.query(&iidUnknown)
	if err != nil {
		return 0
	}
	defer identity.release()
	v, ok := scanHandlers.Load(identity)
	if !ok {
		return 0
	}
	sink := v.(scanSink)
	if sink.stopped == nil {
		return 0
	}
	reason := bluetoothResult(args, 6)
	if reason == nil {
		reason = errUnavailable
	}
	select {
	case sink.stopped <- reason:
	default:
	}
	return 0
}

func ScanPairs(ctx context.Context, own string, show func([16]byte, []byte)) error {
	if ctx.Err() != nil {
		return nil
	}
	if !Available() {
		reportGATT("gatt_scan", errUnavailable)
		return discoveryError(errUnavailable)
	}
	var local windows.GUID
	if own != "" {
		var err error
		local, err = windows.GUIDFromString("{" + own + "}")
		if err != nil {
			reportGATT("gatt_scan", err)
			return err
		}
	}
	scanLock.Lock()
	defer scanLock.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	err := scanPairsWinRT(ctx, local, show)
	if err == nil || ctx.Err() != nil {
		return nil
	}
	reportGATT("gatt_scan", err)
	return discoveryError(err)
}

func scanPairsWinRT(ctx context.Context, local windows.GUID, show func([16]byte, []byte)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := roInitialize.Call(1)
	if err := hresult(hr); err != nil {
		return err
	}
	defer roUninitialize.Call()
	watcher, err := activate("Windows.Devices.Bluetooth.Advertisement.BluetoothLEAdvertisementWatcher", &iidWatcher, false)
	if err != nil {
		return err
	}
	defer watcher.release()
	factory, err := activate("Windows.Devices.Bluetooth.BluetoothLEDevice", &iidDeviceStatics2, true)
	if err != nil {
		return err
	}
	defer factory.release()
	if err := watcher.call(watcherSetScanMode, 1); err != nil {
		return err
	} // Active scanning includes scan responses.
	identity, err := watcher.query(&iidUnknown)
	if err != nil {
		return err
	}
	defer identity.release()
	found := make(chan scanTarget, 16)
	stopped := make(chan error, 1)
	scanHandlers.Store(identity, scanSink{local, found, stopped})
	defer scanHandlers.Delete(identity)
	var token int64
	if err := watcher.call(watcherAddReceived, uintptr(unsafe.Pointer(&scanDelegate)), uintptr(unsafe.Pointer(&token))); err != nil {
		return err
	}
	defer watcher.call(watcherRemoveReceived, uintptr(token))
	var stopToken int64
	if err := watcher.call(watcherAddStopped, uintptr(unsafe.Pointer(&scanStopDelegate)), uintptr(unsafe.Pointer(&stopToken))); err == nil {
		defer watcher.call(watcherRemoveStopped, uintptr(stopToken))
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := watcher.call(watcherStart); err != nil {
		return err
	}
	defer watcher.call(watcherStop)
	return runScanLoop(ctx, watcher, factory, found, stopped, show)
}

func runScanLoop(ctx context.Context, watcher, factory *object, found <-chan scanTarget, stopped <-chan error, show func([16]byte, []byte)) error {
	readCtx, cancelReads := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancelReads()
		wg.Wait()
	}()
	type reading struct {
		data               []byte
		readAt, replayedAt time.Time
	}
	lastAttempt := make(map[windows.GUID]time.Time)
	records := make(map[windows.GUID]*reading)
	inFlightID := make(map[windows.GUID]bool)
	inFlightAddr := make(map[uint64]bool)
	results := make(chan scanReadResult, maxParallelReads*2)
	statusTick := time.NewTicker(250 * time.Millisecond)
	defer statusTick.Stop()
	for attempts, active := 0, 0; ctx.Err() == nil; {
		select {
		case <-ctx.Done():
			return nil
		case err := <-stopped:
			if ctx.Err() != nil {
				return nil
			}
			return err
		case <-statusTick.C:
			if watcher == nil {
				continue
			}
			if st, err := watcher.value(watcherStatus); err == nil && (st == watcherStopped || st == watcherAborted) {
				if ctx.Err() != nil {
					return nil
				}
				select {
				case stopErr := <-stopped:
					return stopErr
				case <-time.After(50 * time.Millisecond):
					return errUnavailable
				case <-ctx.Done():
					return nil
				}
			}
		case res := <-results:
			delete(inFlightID, res.target.id)
			delete(inFlightAddr, res.target.address)
			active--
			if res.err == nil && ctx.Err() == nil {
				now := time.Now()
				records[res.target.id] = &reading{data: res.data, readAt: now, replayedAt: now}
				show(res.target.service(), res.data)
			}
		case target := <-found:
			if ctx.Err() != nil {
				continue
			}
			now := time.Now()
			if rec := records[target.id]; rec != nil {
				if now.Sub(rec.readAt) < pairSightingLifetime {
					if now.Sub(rec.replayedAt) >= scanRetryInterval {
						rec.replayedAt = now
						show(target.service(), rec.data)
					}
					continue
				}
				delete(records, target.id)
			}
			if now.Sub(lastAttempt[target.id]) < scanRetryInterval {
				continue
			}
			if inFlightID[target.id] || inFlightAddr[target.address] || active >= maxParallelReads || attempts >= maxScanAttempts {
				continue
			}
			lastAttempt[target.id] = now
			attempts++
			active++
			inFlightID[target.id] = true
			inFlightAddr[target.address] = true
			wg.Add(1)
			go func(t scanTarget) {
				defer wg.Done()
				defer diag.Catch()
				data, err := readPairTarget(readCtx, t, factory)
				select {
				case results <- scanReadResult{target: t, data: data, err: err}:
				case <-readCtx.Done():
				}
			}(target)
		}
	}
	return nil
}

func readWinRTPair(parent context.Context, target scanTarget, factory *object) ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := roInitialize.Call(1)
	if err := hresult(hr); err != nil {
		return nil, err
	}
	defer roUninitialize.Call()
	ctx, cancel := context.WithTimeout(parent, scanReadTimeout)
	defer cancel()
	return target.read(ctx, factory)
}

func (o *object) closeGatt() {
	if closer, err := o.query(&iidClosable); err == nil {
		closer.call(6)
		closer.release()
	}
	o.release()
}

func (t scanTarget) read(ctx context.Context, factory *object) ([]byte, error) {
	op, err := factory.get(12, uintptr(t.address), uintptr(t.kind)) // FromBluetoothAddressWithBluetoothAddressTypeAsync
	if err != nil {
		return nil, err
	}
	defer op.release()
	device, err := op.await(ctx)
	if err != nil {
		return nil, err
	}
	defer device.closeGatt()
	service, err := device.gattItem(ctx, &iidDevice3, 11, t.id)
	if err != nil {
		return nil, err
	}
	defer service.closeGatt()
	field, err := service.gattItem(ctx, &iidService3, 14, pairCharacteristic)
	if err != nil {
		return nil, err
	}
	defer field.release()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	read, err := field.get(15, 1) // ReadValueWithCacheModeAsync(Uncached)
	if err != nil {
		return nil, err
	}
	defer read.release()
	result, err := read.await(ctx)
	if err != nil {
		return nil, err
	}
	defer result.release()
	if status, err := result.value(6); err != nil || status != 0 {
		return nil, errUnavailable
	}
	value, err := result.get(7)
	if err != nil {
		return nil, err
	}
	defer value.release()
	return bufferBytes(value, pairBeaconMin, pairBeaconMax)
}

// Both filtered GATT queries return a status and a vector of matching objects.
func (o *object) gattItem(ctx context.Context, iid *windows.GUID, slot int, id windows.GUID) (*object, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	view, err := o.query(iid)
	if err != nil {
		return nil, err
	}
	defer view.release()
	result, err := view.withUUID(ctx, slot, id, 1) // Uncached
	if err != nil {
		return nil, err
	}
	defer result.release()
	if status, err := result.value(6); err != nil || status != 0 {
		return nil, errUnavailable
	}
	items, err := result.get(8)
	if err != nil {
		return nil, err
	}
	defer items.release()
	if count, err := items.value(7); err != nil || count != 1 {
		return nil, errUnavailable
	}
	return items.get(6, 0)
}
