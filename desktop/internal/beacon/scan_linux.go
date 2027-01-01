package beacon

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"flitkin/internal/diag"
)

const (
	deviceIface       = "org.bluez.Device1"
	leIface           = "org.bluez.Bearer.LE1"
	bredrIface        = "org.bluez.Bearer.BREDR1"
	pairServicePrefix = "464b5001-"
	pairFieldUUID     = "464b5001-0000-0000-0000-000000000001"
	maxParallelReads  = 4
	maxScanAttempts   = 32
)

var (
	scanRetryInterval     = 4 * time.Second
	scanReadTimeout       = 5 * time.Second
	scanDisconnectTimeout = 4 * time.Second
	scanStopTimeout       = 2 * time.Second
	scanPendingGrace      = 45 * time.Second
	scanSlot              = make(chan struct{}, 1)
	errPendingConnect     = errors.New("BlueZ LE connection pending")
)

type pendingKey struct {
	busAddr string
	owner   string
	dev     dbus.ObjectPath
}

type pendingState struct {
	done chan struct{}
}

type readerState struct {
	count int
	zero  chan struct{}
}

type pendingTracker struct {
	mu      sync.Mutex
	pending map[pendingKey]*pendingState
	readers map[pendingKey]*readerState
}

var pendingOps = &pendingTracker{
	pending: make(map[pendingKey]*pendingState),
	readers: make(map[pendingKey]*readerState),
}

func (t *pendingTracker) pendingDone(key pendingKey) <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if st := t.pending[key]; st != nil {
		return st.done
	}
	return nil
}

func (t *pendingTracker) claimPending(key pendingKey) (*pendingState, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pending[key] != nil {
		return nil, false
	}
	st := &pendingState{done: make(chan struct{})}
	t.pending[key] = st
	return st, true
}

func (t *pendingTracker) releasePending(key pendingKey, st *pendingState) {
	t.mu.Lock()
	if t.pending[key] == st {
		delete(t.pending, key)
		close(st.done)
	}
	t.mu.Unlock()
}

func (t *pendingTracker) beginRead(key pendingKey) {
	t.mu.Lock()
	rs := t.readers[key]
	if rs == nil {
		rs = &readerState{zero: make(chan struct{})}
		t.readers[key] = rs
	}
	rs.count++
	t.mu.Unlock()
}

func (t *pendingTracker) endRead(key pendingKey) {
	t.mu.Lock()
	if rs := t.readers[key]; rs != nil {
		rs.count--
		if rs.count <= 0 {
			delete(t.readers, key)
			close(rs.zero)
		}
	}
	t.mu.Unlock()
}

func (t *pendingTracker) waitNoReaders(key pendingKey, timeout time.Duration) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		t.mu.Lock()
		rs := t.readers[key]
		var wait <-chan struct{}
		if rs != nil {
			wait = rs.zero
		}
		t.mu.Unlock()
		if wait == nil {
			return
		}
		select {
		case <-wait:
		case <-deadline.C:
			return
		}
	}
}

type scanBus struct {
	conn   *dbus.Conn
	cancel context.CancelFunc
	mu     sync.Mutex
	refs   int
}

func newScanBus(conn *dbus.Conn, cancel context.CancelFunc) *scanBus {
	return &scanBus{conn: conn, cancel: cancel, refs: 1}
}

func (b *scanBus) retain() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refs <= 0 {
		return false
	}
	b.refs++
	return true
}

func (b *scanBus) release() {
	b.mu.Lock()
	b.refs--
	last := b.refs == 0
	b.mu.Unlock()
	if last {
		b.cancel()
		b.conn.Close()
	}
}

func parseUUID(raw string) ([16]byte, string, bool) {
	var out [16]byte
	if len(raw) != 36 || raw[8] != '-' || raw[13] != '-' || raw[18] != '-' || raw[23] != '-' {
		return out, "", false
	}
	lower := strings.ToLower(raw)
	compact := lower[:8] + lower[9:13] + lower[14:18] + lower[19:23] + lower[24:]
	if _, err := hex.Decode(out[:], []byte(compact)); err != nil {
		return out, "", false
	}
	return out, lower, true
}

func selectScanAdapter(tree objects) dbus.ObjectPath {
	var selected dbus.ObjectPath
	for path, ifaces := range tree {
		adapter := ifaces[adapterIface]
		if adapter == nil || adapter["Powered"].Value() != true {
			continue
		}
		roles, _ := adapter["Roles"].Value().([]string)
		if len(roles) > 0 && !slices.Contains(roles, "central") && !slices.Contains(roles, "central-peripheral") {
			continue
		}
		if selected == "" || path < selected {
			selected = path
		}
	}
	return selected
}

func ScanPairs(ctx context.Context, own string, show func([16]byte, []byte)) error {
	var ownLower string
	if own != "" {
		var ok bool
		if _, ownLower, ok = parseUUID(own); !ok {
			err := errors.New("invalid Bluetooth service")
			reportBlueZ("gatt_scan", err)
			return err
		}
	}
	select {
	case scanSlot <- struct{}{}:
		defer func() { <-scanSlot }()
	case <-ctx.Done():
		return nil
	}
	if ctx.Err() != nil {
		return nil
	}
	err := scanPairs(ctx, ownLower, show)
	if err == nil || ctx.Err() != nil {
		return nil
	}
	reportBlueZ("gatt_scan", err)
	return discoveryError(err)
}

type scannedDevice struct {
	gen              uint64
	uuids            []string
	address          string
	addressType      string
	leOnly           bool
	hasLE            bool
	lastSeen         time.Time
	devConnected     bool
	connected        bool
	bredrConnected   bool
	servicesResolved bool
	devPaired        bool
	lePaired         bool
	devBonded        bool
	leBonded         bool
	paired           bool
	bonded           bool
}

type deviceState struct {
	gen           uint64
	seq           uint64
	connected     bool
	seenConnected bool
	resolved      bool
	paired        bool
	bonded        bool
	removed       bool
}

type deviceWatch struct {
	mu    sync.Mutex
	state deviceState
	ping  chan struct{}
}

func newDeviceWatch(initial deviceState) *deviceWatch {
	return &deviceWatch{state: initial, ping: make(chan struct{}, 1)}
}

func (w *deviceWatch) update(fn func(*deviceState)) {
	w.mu.Lock()
	fn(&w.state)
	w.state.seq++
	w.mu.Unlock()
	select {
	case w.ping <- struct{}{}:
	default:
	}
}

func (w *deviceWatch) get() deviceState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state
}

func (w *deviceWatch) clearResolvedIfSeq(seq uint64) {
	w.mu.Lock()
	if w.state.seq == seq {
		w.state.resolved = false
	}
	w.mu.Unlock()
}

type hintKey struct {
	dev dbus.ObjectPath
	id  string
}

type cachedBeacon struct {
	foundID    string
	service    [16]byte
	data       []byte
	readAt     time.Time
	replayedAt time.Time
}

type scanReadResult struct {
	dev       dbus.ObjectPath
	gen       uint64
	reqID     string
	foundID   string
	service   [16]byte
	data      []byte
	startedAt time.Time
	err       error
}

func scanPairs(ctx context.Context, own string, show func([16]byte, []byte)) error {
	start, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	lifetime, closeBus := context.WithCancel(context.Background())
	interrupt := context.AfterFunc(start, closeBus)
	bus, err := dbus.ConnectSystemBus(dbus.WithContext(lifetime))
	interrupt()
	if err != nil {
		closeBus()
		return err
	}
	sb := newScanBus(bus, closeBus)
	defer sb.release()

	signals := make(chan *dbus.Signal, 256)
	bus.Signal(signals)
	if err := bus.AddMatchSignalContext(start, dbus.WithMatchSender(busIface), dbus.WithMatchInterface(busIface),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, bluez)); err != nil {
		return err
	}
	var owner string
	if err := bus.BusObject().CallWithContext(start, busIface+".GetNameOwner", 0, bluez).Store(&owner); err != nil {
		return err
	}
	for _, opts := range [][]dbus.MatchOption{
		{dbus.WithMatchSender(owner), dbus.WithMatchInterface(objectsIface), dbus.WithMatchMember("InterfacesAdded")},
		{dbus.WithMatchSender(owner), dbus.WithMatchInterface(objectsIface), dbus.WithMatchMember("InterfacesRemoved")},
		{dbus.WithMatchSender(owner), dbus.WithMatchInterface(propsIface), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, adapterIface)},
		{dbus.WithMatchSender(owner), dbus.WithMatchInterface(propsIface), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, deviceIface)},
		{dbus.WithMatchSender(owner), dbus.WithMatchInterface(propsIface), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, leIface)},
		{dbus.WithMatchSender(owner), dbus.WithMatchInterface(propsIface), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, bredrIface)},
	} {
		if err := bus.AddMatchSignalContext(start, opts...); err != nil {
			return err
		}
	}
	var tree objects
	if err := bus.Object(owner, "/").CallWithContext(start, objectsIface+".GetManagedObjects", 0).Store(&tree); err != nil {
		return err
	}
	adapterPath := selectScanAdapter(tree)
	if adapterPath == "" {
		return errUnavailable
	}
	adapter := bus.Object(owner, adapterPath)
	filter := properties{"Transport": dbus.MakeVariant("le"), "DuplicateData": dbus.MakeVariant(true)}
	if err := adapter.CallWithContext(start, adapterIface+".SetDiscoveryFilter", 0, filter).Err; err != nil {
		var failure dbus.Error
		if !errors.As(err, &failure) || (failure.Name != "org.bluez.Error.InvalidArguments" && failure.Name != "org.bluez.Error.NotSupported") {
			return err
		}
		if err := adapter.CallWithContext(start, adapterIface+".SetDiscoveryFilter", 0, properties{"Transport": dbus.MakeVariant("le")}).Err; err != nil {
			return err
		}
	}
	if err := adapter.CallWithContext(start, adapterIface+".StartDiscovery", 0).Err; err != nil {
		return err
	}
	defer stopDiscovery(adapter)
	stop()

	readCtx, cancelReads := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancelReads()
		wg.Wait()
	}()

	busAddr := os.Getenv("DBUS_SYSTEM_BUS_ADDRESS")
	prefix := string(adapterPath) + "/"
	var nextGen uint64
	devices := make(map[dbus.ObjectPath]*scannedDevice)
	waiters := make(map[dbus.ObjectPath]*deviceWatch)
	lastAttempt := make(map[hintKey]time.Time)
	hints := make(map[hintKey]*cachedBeacon)
	inFlightDev := make(map[dbus.ObjectPath]bool)
	inFlightID := make(map[string]bool)
	watchedPending := make(map[<-chan struct{}]bool)
	results := make(chan scanReadResult, maxParallelReads*2)
	retryWake := make(chan struct{}, 1)
	attempts := 0
	active := 0

	notifyWake := func() {
		select {
		case retryWake <- struct{}{}:
		default:
		}
	}

	scheduleRetryWake := func(delay time.Duration) {
		if delay <= 0 {
			notifyWake()
			return
		}
		time.AfterFunc(delay, func() {
			if readCtx.Err() == nil {
				notifyWake()
			}
		})
	}

	clearDeviceState := func(path dbus.ObjectPath) {
		delete(devices, path)
		for k := range hints {
			if k.dev == path {
				delete(hints, k)
			}
		}
		for k := range lastAttempt {
			if k.dev == path {
				delete(lastAttempt, k)
			}
		}
		if w := waiters[path]; w != nil {
			w.update(func(st *deviceState) { st.removed = true })
		}
	}

	applyProps := func(path dbus.ObjectPath, props, le, bredr properties, invalidated []string, iface string, initial bool) {
		if (props == nil && le == nil && bredr == nil && len(invalidated) == 0) || !strings.HasPrefix(string(path), prefix) {
			return
		}
		d := devices[path]
		if d == nil {
			if props == nil && le == nil {
				return
			}
			nextGen++
			d = &scannedDevice{gen: nextGen}
			devices[path] = d
		}
		uuids, hasUUIDs := props["UUIDs"].Value().([]string)
		if hasUUIDs {
			d.uuids = slices.Clone(uuids)
		}
		if _, rssi := props["RSSI"]; rssi || hasUUIDs && !initial {
			d.lastSeen = time.Now()
		}
		if addr, ok := props["Address"].Value().(string); ok {
			d.address = addr
		}
		if kind, ok := props["AddressType"].Value().(string); ok {
			d.addressType = kind
		}
		if flags, ok := props["AdvertisingFlags"].Value().([]byte); ok {
			d.leOnly = len(flags) > 0 && flags[0]&0x04 != 0 // BR/EDR Not Supported
		}
		if connected, ok := props["Connected"].Value().(bool); ok {
			d.devConnected = connected
		}
		if paired, ok := props["Paired"].Value().(bool); ok {
			d.devPaired = paired
		}
		if bonded, ok := props["Bonded"].Value().(bool); ok {
			d.devBonded = bonded
		}
		if resolved, ok := props["ServicesResolved"].Value().(bool); ok {
			d.servicesResolved = resolved
		}
		// Device1.Connected includes Classic links, which cannot stand in for LE.
		if le != nil {
			d.hasLE = true
			if connected, ok := le["Connected"].Value().(bool); ok {
				d.connected = connected
			}
			if paired, ok := le["Paired"].Value().(bool); ok {
				d.lePaired = paired
			}
			if bonded, ok := le["Bonded"].Value().(bool); ok {
				d.leBonded = bonded
			}
		} else if !d.hasLE {
			d.connected = d.devConnected
		}
		if bredr != nil {
			if connected, ok := bredr["Connected"].Value().(bool); ok {
				d.bredrConnected = connected
			}
		}
		for _, key := range invalidated {
			switch iface {
			case deviceIface:
				switch key {
				case "ServicesResolved":
					d.servicesResolved = false
				case "Connected":
					d.devConnected = false
					if !d.hasLE {
						d.connected = false
					}
				}
			case leIface:
				if key == "Connected" {
					d.connected = false
				}
			case bredrIface:
				if key == "Connected" {
					d.bredrConnected = false
				}
			}
		}
		d.paired = d.devPaired || d.lePaired
		d.bonded = d.devBonded || d.leBonded
		if w := waiters[path]; w != nil {
			conn, resolved, paired, bonded := d.connected, d.servicesResolved, d.paired, d.bonded
			w.update(func(st *deviceState) {
				st.connected = conn
				if conn {
					st.seenConnected = true
				}
				st.resolved = resolved
				st.paired = paired
				st.bonded = bonded
			})
		}
	}

	inspect := func(path dbus.ObjectPath) {
		d := devices[path]
		now := time.Now()
		// BlueZ retains service UUIDs after a peer has left.
		if d == nil || ctx.Err() != nil || !d.connected && now.Sub(d.lastSeen) >= pairSightingLifetime {
			return
		}
		pKey := pendingKey{busAddr: busAddr, owner: owner, dev: path}
		for _, raw := range d.uuids {
			_, id, ok := parseUUID(raw)
			if !ok || !strings.HasPrefix(id, pairServicePrefix) || id == own {
				continue
			}
			hKey := hintKey{dev: path, id: id}
			if rec := hints[hKey]; rec != nil {
				// Expire cached payloads by absolute read age so steady sightings still re-read rotated GATT services.
				if now.Sub(rec.readAt) < pairSightingLifetime {
					if now.Sub(rec.replayedAt) < scanRetryInterval {
						continue
					}
					if !d.connected && !d.lastSeen.After(rec.replayedAt) {
						continue
					}
					rec.replayedAt = now
					show(rec.service, rec.data)
					continue
				}
				delete(hints, hKey)
			}
			if now.Sub(lastAttempt[hKey]) < scanRetryInterval {
				continue
			}
			if !d.connected {
				if doneCh := pendingOps.pendingDone(pKey); doneCh != nil {
					if !watchedPending[doneCh] {
						watchedPending[doneCh] = true
						go func(ch <-chan struct{}) {
							select {
							case <-ch:
								notifyWake()
							case <-readCtx.Done():
							}
						}(doneCh)
					}
					continue
				}
			}
			if inFlightID[id] || inFlightDev[path] || active >= maxParallelReads || attempts >= maxScanAttempts {
				continue
			}
			lastAttempt[hKey] = now
			attempts++
			active++
			inFlightDev[path] = true
			inFlightID[id] = true
			watch := newDeviceWatch(deviceState{
				gen:           d.gen,
				connected:     d.connected,
				seenConnected: d.connected,
				resolved:      d.servicesResolved,
				paired:        d.paired,
				bonded:        d.bonded,
			})
			waiters[path] = watch
			wg.Add(1)
			go func(devPath dbus.ObjectPath, reqID string, peer scannedDevice, w *deviceWatch, started time.Time) {
				defer wg.Done()
				defer diag.Catch()
				foundID, foundBytes, data, readErr := readBlueZPair(readCtx, sb, owner, adapter, devPath, reqID, own, peer, pKey, w, notifyWake)
				res := scanReadResult{
					dev: devPath, gen: peer.gen, reqID: reqID,
					foundID: foundID, service: foundBytes, data: data,
					startedAt: started, err: readErr,
				}
				select {
				case results <- res:
				case <-readCtx.Done():
				}
			}(path, id, *d, watch, now)
		}
	}

	for path, ifaces := range tree {
		if props := ifaces[deviceIface]; props != nil {
			applyProps(path, props, ifaces[leIface], ifaces[bredrIface], nil, "", true)
			inspect(path)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-retryWake:
			for path := range devices {
				inspect(path)
			}
		case res := <-results:
			delete(inFlightDev, res.dev)
			delete(inFlightID, res.reqID)
			delete(waiters, res.dev)
			active--
			now := time.Now()
			hKey := hintKey{dev: res.dev, id: res.reqID}
			if res.err != nil {
				lastAttempt[hKey] = now
			}
			d := devices[res.dev]
			if d != nil && d.gen == res.gen && errors.Is(res.err, context.DeadlineExceeded) {
				// Preserve a sighting that arrived during the timed-out attempt, and schedule a retry after cooldown.
				if !d.lastSeen.After(res.startedAt) {
					d.lastSeen = time.Time{}
				} else {
					scheduleRetryWake(scanRetryInterval)
				}
			}
			if res.err == nil && ctx.Err() == nil && len(res.data) >= pairBeaconMin && len(res.data) <= pairBeaconMax {
				if d != nil && d.gen == res.gen {
					rec := &cachedBeacon{
						foundID:    res.foundID,
						service:    res.service,
						data:       res.data,
						readAt:     now,
						replayedAt: now,
					}
					hints[hKey] = rec
					hints[hintKey{dev: res.dev, id: res.foundID}] = rec
					lastAttempt[hintKey{dev: res.dev, id: res.foundID}] = now
				}
				show(res.service, res.data)
			}
			for path := range devices {
				inspect(path)
			}
		case sig := <-signals:
			if sig == nil || scanAdapterLost(sig, owner, adapterPath) {
				return errUnavailable
			}
			switch sig.Name {
			case objectsIface + ".InterfacesAdded":
				if sig.Sender == owner && len(sig.Body) == 2 {
					if path, ok := sig.Body[0].(dbus.ObjectPath); ok {
						if ifaces, ok := sig.Body[1].(map[string]properties); ok {
							applyProps(path, ifaces[deviceIface], ifaces[leIface], ifaces[bredrIface], nil, "", false)
							inspect(path)
						}
					}
				}
			case objectsIface + ".InterfacesRemoved":
				if sig.Sender == owner && len(sig.Body) == 2 {
					if path, ok := sig.Body[0].(dbus.ObjectPath); ok {
						gone, _ := sig.Body[1].([]string)
						if slices.Contains(gone, deviceIface) {
							clearDeviceState(path)
						} else if d := devices[path]; d != nil {
							if slices.Contains(gone, leIface) {
								d.hasLE = false
								d.lePaired = false
								d.leBonded = false
								d.connected = d.devConnected
								d.paired = d.devPaired
								d.bonded = d.devBonded
								if w := waiters[path]; w != nil {
									conn, paired, bonded := d.connected, d.paired, d.bonded
									w.update(func(st *deviceState) {
										st.connected = conn
										st.paired = paired
										st.bonded = bonded
									})
								}
							}
							if slices.Contains(gone, bredrIface) {
								d.bredrConnected = false
							}
						}
					}
				}
			case propsIface + ".PropertiesChanged":
				if sig.Sender == owner && len(sig.Body) == 3 {
					ifaceName, _ := sig.Body[0].(string)
					changed, _ := sig.Body[1].(properties)
					invalidated, _ := sig.Body[2].([]string)
					switch ifaceName {
					case deviceIface:
						applyProps(sig.Path, changed, nil, nil, invalidated, ifaceName, false)
					case leIface:
						applyProps(sig.Path, nil, changed, nil, invalidated, ifaceName, false)
					case bredrIface:
						applyProps(sig.Path, nil, nil, changed, invalidated, ifaceName, false)
					default:
						continue
					}
					inspect(sig.Path)
				}
			}
		}
	}
}

func readBlueZPair(parent context.Context, sb *scanBus, owner string, adapter dbus.BusObject, devPath dbus.ObjectPath, reqID, own string, peer scannedDevice, pKey pendingKey, watch *deviceWatch, wake func()) (id string, serviceID [16]byte, data []byte, err error) {
	ctx, cancel := context.WithTimeout(parent, scanReadTimeout)
	defer cancel()
	var stage string
	defer func() {
		if parent.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			reportBlueZ(stage, err)
		}
	}()
	var zero [16]byte
	state := watch.get()
	if state.removed {
		return "", zero, nil, errUnavailable
	}
	bus := sb.conn
	dev := bus.Object(owner, devPath)
	weConnected := false
	preConnectSeq := state.seq
	initiatedConnect := !state.connected
	iface := deviceIface
	if initiatedConnect {
		pEntry, claimed := pendingOps.claimPending(pKey)
		if !claimed {
			return "", zero, nil, errPendingConnect
		}
		// The LE scan filter doesn't constrain Device1.Connect on dual-mode peers.
		var call *dbus.Call
		isAdapterConnect := false
		switch {
		case peer.hasLE:
			iface = leIface
			stage = "gatt_le_connect"
			diag.Notice(diag.LANBluetooth, diag.Detail{Stage: stage})
			call = dev.Go(iface+".Connect", 0, make(chan *dbus.Call, 1))
		case peer.addressType == "random" || peer.leOnly:
			stage = "gatt_legacy_connect"
			diag.Notice(diag.LANBluetooth, diag.Detail{Stage: stage})
			call = dev.Go(iface+".Connect", 0, make(chan *dbus.Call, 1))
		case peer.addressType == "public" && peer.address != "":
			// Older BlueZ may expose the explicit LE transport only via ConnectDevice.
			stage = "gatt_adapter_connect"
			isAdapterConnect = true
			diag.Notice(diag.LANBluetooth, diag.Detail{Stage: stage})
			call = adapter.Go(adapterIface+".ConnectDevice", 0, make(chan *dbus.Call, 1), properties{
				"Address": dbus.MakeVariant(peer.address), "AddressType": dbus.MakeVariant("public"),
			})
		default:
			pendingOps.releasePending(pKey, pEntry)
			return "", zero, nil, errUnavailable
		}
		select {
		case <-call.Done:
			pendingOps.releasePending(pKey, pEntry)
			err = call.Err
			if err == nil && isAdapterConnect {
				var connected dbus.ObjectPath
				if storeErr := call.Store(&connected); storeErr != nil {
					err = storeErr
				} else if connected != "" && connected != devPath {
					disconnectOwned(bus, owner, connected, deviceIface, nil, 0)
					return "", zero, nil, errUnavailable
				}
			}
		case <-ctx.Done():
			// Keep the pending call alive on the bus rather than issuing Device1.Disconnect,
			// which can close pending ATT sockets during StopDiscovery and trigger kernel leaks.
			handoffPendingConnect(sb, owner, devPath, iface, isAdapterConnect, call, pKey, pEntry, watch, peer.gen, wake)
			return "", zero, nil, ctx.Err()
		}
		if err != nil {
			var failure dbus.Error
			if !errors.As(err, &failure) || (failure.Name != "org.bluez.Error.AlreadyConnected" && failure.Name != "org.bluez.Error.InProgress") {
				return "", zero, nil, err
			}
		} else {
			weConnected = true
			defer func() {
				if parent.Err() != nil {
					handoffOwnedDisconnect(sb, owner, devPath, iface, pKey, watch, peer.gen, wake)
					return
				}
				disconnectOwned(bus, owner, devPath, iface, watch, peer.gen)
			}()
		}
	}
	pendingOps.beginRead(pKey)
	defer pendingOps.endRead(pKey)
	stage = "gatt_resolve"
	if err := waitServicesResolved(ctx, dev, watch, peer.hasLE, weConnected, initiatedConnect, preConnectSeq); err != nil {
		return "", zero, nil, err
	}
	var tree objects
	if err := bus.Object(owner, "/").CallWithContext(ctx, objectsIface+".GetManagedObjects", 0).Store(&tree); err != nil {
		return "", zero, nil, err
	}
	foundID, foundBytes, charPath, ok := findPairCharacteristic(tree, devPath, reqID, own)
	if !ok {
		return "", zero, nil, errUnavailable
	}
	stage = "gatt_read"
	var value []byte
	if err := bus.Object(owner, charPath).CallWithContext(ctx, field+".ReadValue", 0, properties{}).Store(&value); err != nil {
		return "", zero, nil, err
	}
	if len(value) < pairBeaconMin || len(value) > pairBeaconMax {
		return "", zero, nil, errUnavailable
	}
	diag.Notice(diag.LANBluetooth, diag.Detail{Stage: stage})
	return foundID, foundBytes, value, nil
}

func waitServicesResolved(ctx context.Context, dev dbus.BusObject, watch *deviceWatch, requireLE, weConnected, initiatedConnect bool, preConnectSeq uint64) error {
	linkIface := deviceIface
	if requireLE {
		linkIface = leIface
	}
	liveConnected, knownConnected, _ := getOptionalBoolProp(ctx, dev, linkIface, "Connected")
	if liveConnected {
		watch.update(func(st *deviceState) {
			st.connected = true
			st.seenConnected = true
		})
	}
	resolved, knownResolved, err := getOptionalBoolProp(ctx, dev, deviceIface, "ServicesResolved")
	if err == nil && knownResolved {
		if resolved && (liveConnected || (weConnected && !knownConnected)) {
			return nil
		}
		if !resolved && initiatedConnect {
			watch.clearResolvedIfSeq(preConnectSeq)
		}
	}
	for {
		st := watch.get()
		if st.removed {
			return errUnavailable
		}
		if weConnected && st.seenConnected && !st.connected {
			return errUnavailable
		}
		connected := st.connected || (weConnected && !st.seenConnected)
		if st.resolved && connected {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-watch.ping:
		}
	}
}

func getOptionalBoolProp(ctx context.Context, dev dbus.BusObject, iface, key string) (val bool, known bool, err error) {
	var v dbus.Variant
	if err := dev.CallWithContext(ctx, propsIface+".Get", 0, iface, key).Store(&v); err != nil {
		var failure dbus.Error
		if errors.As(err, &failure) && (failure.Name == busIface+".Error.UnknownProperty" ||
			failure.Name == busIface+".Error.InvalidArgs" ||
			failure.Name == busIface+".Error.UnknownInterface") {
			return false, false, nil
		}
		return false, false, err
	}
	b, ok := v.Value().(bool)
	return b, ok, nil
}

func canDisconnectOwned(conn *dbus.Conn, owner string, devPath dbus.ObjectPath, iface string, watch *deviceWatch, devGen uint64) bool {
	if watch != nil {
		st := watch.get()
		if st.removed || st.gen != devGen || st.paired || st.bonded {
			return false
		}
	}
	timeout := min(scanDisconnectTimeout, 2*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	dev := conn.Object(owner, devPath)
	for _, check := range []struct{ iface, key string }{
		{deviceIface, "Paired"},
		{deviceIface, "Bonded"},
		{leIface, "Paired"},
		{leIface, "Bonded"},
	} {
		val, _, err := getOptionalBoolProp(ctx, dev, check.iface, check.key)
		if err != nil || val {
			return false
		}
	}
	if iface == deviceIface {
		bredr, _, err := getOptionalBoolProp(ctx, dev, bredrIface, "Connected")
		if err != nil || bredr {
			return false
		}
	}
	connected, known, err := getOptionalBoolProp(ctx, dev, iface, "Connected")
	return err == nil && known && connected
}

func disconnectOwned(conn *dbus.Conn, owner string, devPath dbus.ObjectPath, iface string, watch *deviceWatch, devGen uint64) {
	if !canDisconnectOwned(conn, owner, devPath, iface, watch, devGen) {
		return
	}
	disconnectDevice(conn.Object(owner, devPath), iface)
}

func handoffPendingConnect(sb *scanBus, owner string, devPath dbus.ObjectPath, iface string, isAdapterConnect bool, call *dbus.Call, pKey pendingKey, pEntry *pendingState, watch *deviceWatch, devGen uint64, wake func()) {
	if !sb.retain() {
		pendingOps.releasePending(pKey, pEntry)
		return
	}
	go func() {
		defer diag.Catch()
		defer sb.release()
		defer func() {
			pendingOps.releasePending(pKey, pEntry)
			if wake != nil {
				wake()
			}
		}()
		timer := time.NewTimer(scanPendingGrace)
		defer timer.Stop()
		select {
		case <-call.Done:
		case <-timer.C:
			return
		}
		if call.Err != nil {
			return
		}
		targetPath := devPath
		targetWatch := watch
		targetGen := devGen
		if isAdapterConnect {
			var connected dbus.ObjectPath
			if err := call.Store(&connected); err != nil {
				return
			}
			if connected != "" && connected != devPath {
				targetPath = connected
				targetWatch = nil
				targetGen = 0
			}
		}
		pendingOps.waitNoReaders(pKey, scanReadTimeout)
		disconnectOwned(sb.conn, owner, targetPath, iface, targetWatch, targetGen)
	}()
}

func handoffOwnedDisconnect(sb *scanBus, owner string, devPath dbus.ObjectPath, iface string, pKey pendingKey, watch *deviceWatch, devGen uint64, wake func()) {
	if !sb.retain() {
		return
	}
	pEntry, claimed := pendingOps.claimPending(pKey)
	go func() {
		defer diag.Catch()
		defer sb.release()
		if claimed {
			defer func() {
				pendingOps.releasePending(pKey, pEntry)
				if wake != nil {
					wake()
				}
			}()
		}
		disconnectOwned(sb.conn, owner, devPath, iface, watch, devGen)
	}()
}

func findPairCharacteristic(tree objects, devPath dbus.ObjectPath, reqID, own string) (string, [16]byte, dbus.ObjectPath, bool) {
	devPrefix := string(devPath) + "/"
	type match struct {
		id    string
		bytes [16]byte
		path  dbus.ObjectPath
	}
	var fallback *match
	for svcPath, ifaces := range tree {
		props := ifaces[service]
		if props == nil {
			continue
		}
		if dev, ok := props["Device"].Value().(dbus.ObjectPath); ok {
			if dev != devPath {
				continue
			}
		} else if !strings.HasPrefix(string(svcPath), devPrefix) {
			continue
		}
		raw, _ := props["UUID"].Value().(string)
		svcBytes, id, ok := parseUUID(raw)
		if !ok || !strings.HasPrefix(id, pairServicePrefix) || id == own {
			continue
		}
		charPath := findCharacteristicInService(tree, svcPath)
		if charPath == "" {
			continue
		}
		if id == reqID {
			return id, svcBytes, charPath, true
		}
		if fallback == nil || id < fallback.id {
			fallback = &match{id: id, bytes: svcBytes, path: charPath}
		}
	}
	if fallback != nil {
		return fallback.id, fallback.bytes, fallback.path, true
	}
	return "", [16]byte{}, "", false
}

func findCharacteristicInService(tree objects, svcPath dbus.ObjectPath) dbus.ObjectPath {
	svcPrefix := string(svcPath) + "/"
	for charPath, ifaces := range tree {
		props := ifaces[field]
		if props == nil {
			continue
		}
		if svc, ok := props["Service"].Value().(dbus.ObjectPath); ok {
			if svc != svcPath {
				continue
			}
		} else if !strings.HasPrefix(string(charPath), svcPrefix) {
			continue
		}
		raw, _ := props["UUID"].Value().(string)
		if strings.EqualFold(raw, pairFieldUUID) {
			return charPath
		}
	}
	return ""
}

func stopDiscovery(adapter dbus.BusObject) {
	ctx, cancel := context.WithTimeout(context.Background(), scanStopTimeout)
	defer cancel()
	adapter.CallWithContext(ctx, adapterIface+".StopDiscovery", 0)
}

func disconnectDevice(dev dbus.BusObject, iface string) {
	ctx, cancel := context.WithTimeout(context.Background(), scanDisconnectTimeout)
	defer cancel()
	dev.CallWithContext(ctx, iface+".Disconnect", 0)
}

func scanAdapterLost(sig *dbus.Signal, owner string, path dbus.ObjectPath) bool {
	switch sig.Name {
	case busIface + ".NameOwnerChanged":
		return sig.Sender == busIface && len(sig.Body) == 3 && sig.Body[0] == bluez && sig.Body[1] == owner
	case objectsIface + ".InterfacesRemoved":
		if sig.Sender == owner && len(sig.Body) == 2 && sig.Body[0] == path {
			gone, _ := sig.Body[1].([]string)
			return slices.Contains(gone, adapterIface)
		}
	case propsIface + ".PropertiesChanged":
		if sig.Sender == owner && sig.Path == path && len(sig.Body) == 3 && sig.Body[0] == adapterIface {
			changed, _ := sig.Body[1].(properties)
			return changed["Powered"].Value() == false
		}
	}
	return false
}
