# Nearby Bluetooth pairing on macOS and Linux

[简体中文](nearby-bluetooth.zh-CN.md)

Tested on 2026-12-28 through 2026-12-30 with macOS 27.3.1 and Fedora 45 running Linux `7.3.8-300.fc45.x86_64` and BlueZ `5.88`, plus an isolated KVM guest running the same Fedora `7.3.8-300.fc45.x86_64` kernel with stock `bluetooth.ko` and `hci_vhci.ko`.

FlitKin uses Bluetooth Low Energy (BLE) to discover an invitation. The desktops then pair over TCP using FlitKin's invitation code and identity checks. Neither computer needs a Bluetooth bond. A successful pairing alone cannot establish which discovery path worked.

## Summary and responsibility boundaries

| Symptom | Root cause | Owner | Status |
| --- | --- | --- | --- |
| Both operating systems display a six-digit Bluetooth confirmation prompt. | A generic BlueZ connection can select Classic Bluetooth on a dual-mode Mac. | FlitKin / BlueZ | Fixed in [`scan_linux.go`](../../desktop/internal/beacon/scan_linux.go) by selecting the explicit LE bearer (`org.bluez.Bearer.LE1`) or reusing an incoming LE link. |
| Linux requests an LE connection, but the controller receives no create command (`BT_OPEN`, unset handle `0xf00`), or a leaked `BT_CONNECT` blocks all subsequent outbound LE connections. | Linux `7.3.8` `hci_abort_conn()` returns early after `hci_cancel_connect_sync()` dequeues a queued create command, leaving `hci_conn` hashed with `abort_reason != 0`. | Linux kernel | Upstream fixed in [`2e9a9a7`](https://github.com/torvalds/linux/commit/2e9a9a7bfe4faa0210d5de8fe8bbfc3334bec64c). Unfixable from userspace once leaked; FlitKin avoids risky mid-connect `Device1.Disconnect`. |
| Closing or timing out Nearby leaves an active outgoing LE link in BlueZ or stalls retries with `org.bluez.Error.InProgress` for ~41 s. | Cancelling a D-Bus call does not cancel BlueZ's pending ATT connect; `Bearer.LE1.Disconnect` returns `NotConnected` while pending, and FlitKin previously abandoned ownership and used a 500 ms disconnect timeout. | FlitKin / BlueZ | FlitKin now tracks late connect completions on a retained bus, revalidates live pairing/bearer state, disconnects owned LE links with a 4 s timeout, and suppresses duplicate pending connects. The ~41 s absent-peer window remains BlueZ/kernel behavior. |
| A returning Mac replays an old invitation, drops a second rotation behind a frozen UUID, or loses mid-attempt sightings on timeout. | FlitKin refreshed cache timestamps on replay, permanently blacklisted `reqID` in `stale`, unconditionally cleared `lastSeen` on `DeadlineExceeded`, and accepted aggregate `ServicesResolved` on `InProgress`. | FlitKin | Fixed in [scan_linux.go](../../desktop/internal/beacon/scan_linux.go) and [Nearby.swift](../../desktop/mac/Nearby.swift) with private D-Bus regression tests. |
| Linux receives advertisements but never tries to connect because no invitation UUID appears in `Device1.UUIDs`. | BlueZ `5.88` `device_add_eir_uuids()` stops ingesting advertised UUIDs once internal `bredr_state.svc_resolved` or `le_state.svc_resolved` is set. | BlueZ | Upstream limitation. One-way discovery remains limited; dual-side initiation and LAN/QR fallback remain supported. |

## The system pairing prompt

The OS displayed a different number from the FlitKin code. Users could complete FlitKin pairing after declining the OS prompt. The original runs allowed LAN discovery.

Mac logs showed incoming Classic service discovery followed by numeric comparison. Fedora logged Hands-Free profile connection errors for the same peer at matching times. This supports Classic profile negotiation as the likely trigger. The logs do not identify which individual call initiated pairing.

An LE discovery filter does not constrain the transport chosen by [BlueZ's generic connection method](https://github.com/bluez/bluez/blob/5.88/src/device.c). The [Linux scanner](../../desktop/internal/beacon/scan_linux.go) reuses an incoming LE link or requests the LE bearer explicitly on dual-mode peers. It avoids a generic connection when the transport is ambiguous. The invitation characteristic remains readable without authentication on [macOS](../../desktop/mac/Nearby.swift) and [Linux](../../desktop/internal/beacon/gatt_linux.go).

## Kernel `BT_OPEN` and `BT_CONNECT` connection leaks

### Observed host failure

In the initial controlled test targeting the Mac directly, the controller received 56 matching advertisements, BlueZ did not reply to `org.bluez.Bearer.LE1.Connect` within 16 seconds, and no LE Create Connection command appeared in the controller trace. Stopping discovery before connecting also produced zero create commands during a 23-second wait.

The stale outgoing `BT_OPEN` entry (`handle=0xf00`) survived a successful incoming LE connection and disconnect. After a one-time authorized adapter power cycle, the entry disappeared, direct LE connection returned in ~0.58 s, and Linux read a 63-byte invitation. FlitKin never resets the adapter.

### Root cause and VM verification

Source inspection of Linux `7.3.8` (`net/bluetooth/hci_conn.c`, `net/bluetooth/hci_sync.c`, `net/bluetooth/hci_event.c`, `net/bluetooth/mgmt.c`) and isolated KVM experiments running Fedora's stock `7.3.8-300.fc45.x86_64` kernel and `bluetooth.ko` established the exact defect:

1. Another synchronous adapter operation (`StartDiscovery`, `StopDiscovery`, or `RemoveAdvertising`) occupies `cmd_sync_work`.
2. A connectable advertising report queues `hci_le_create_conn_sync` behind it.
3. Before the worker executes the queued create, the last reference on `hci_conn` drops and `hci_conn_timeout()` invokes `hci_abort_conn(conn, 19)`.
4. `hci_abort_conn()` sets `conn->abort_reason = 19` and calls `hci_cancel_connect_sync()`, which dequeues the create work, invokes `create_le_conn_complete(-ECANCELED)` (only calling `hci_conn_put()`), and returns `0`.
5. On Linux `7.3.8`, `hci_abort_conn()` returns `0` immediately whenever `hci_cancel_connect_sync()` returns `0`, skipping `abort_conn_sync()` and leaving `hci_conn` hashed with `abort_reason != 0` and an unset handle (`0xf00`). Subsequent ordinary aborts see `abort_reason != 0` and return immediately.

The same bug produces two distinct states depending on how the connection object was created:

- **Outbound `BT_OPEN` (`st=2`, `out=1`, `0xf00`).** Created by kernel auto-connect (`MGMT_OP_ADD_DEVICE` action `0x02` `ALWAYS` → `check_pending_le_conn()` → `hci_connect_le()`) and cancelled via `MGMT_OP_REMOVE_DEVICE` while `hci_le_create_conn_sync` is queued. On subsequent L2CAP retries (`hci_connect_le_scan()`), the kernel reuses the `BT_OPEN` object without starting passive scan or issuing any `LE Create Connection` command (0 create commands). An incoming LE connection creates a separate peripheral object (`role=1`) and cleans up without touching the leaked `BT_OPEN` entry. This matches the recorded host failure.
- **Outbound `BT_CONNECT` (`st=5`, `out=1`, `0xf00`).** Created by an explicit L2CAP socket `connect()` (`hci_connect_le_scan()`) and cancelled by closing the L2CAP socket while `StartDiscovery` or `StopDiscovery` holds `cmd_sync_work`. On retry with a fresh advertisement, the unpatched worker sends `LE Create Connection`; when the peer accepts, `hci_conn_set_handle()` refuses the real handle because `abort_reason != 0`, skips sending `HCI Disconnect`, and leaves a non-scanning `BT_CONNECT` object that blocks outbound LE connections even to unrelated peers.

In the KVM guest running stock Fedora `7.3.8-300.fc45.x86_64`, **none** of `MGMT_OP_DISCONNECT`, `MGMT_OP_UNPAIR_DEVICE`, `MGMT_OP_REMOVE_DEVICE`, `MGMT_OP_STOP_DISCOVERY`, fresh L2CAP connect/close, incoming LE connect/disconnect, or waiting cleared either a leaked `BT_OPEN` or leaked `BT_CONNECT` object. Only `MGMT_OP_SET_POWERED 0` (which calls `hci_disconnect_all_sync()` → `hci_abort_conn_sync()`, bypassing the `hci_abort_conn()` guard) cleared it.

**Scope of FlitKin responsibility and attribution boundary.** Explicit LE calls (`Bearer.LE1.Connect`, `Adapter1.ConnectDevice`) create scanning `BT_CONNECT`, not `BT_OPEN`, directly. However, BlueZ `5.88` can enable kernel LE auto-connect (`MGMT_OP_ADD_DEVICE` `0x02`) indirectly even on an unpaired dual-mode peer via `device_update_last_used()` (when prior bearer history favored Classic) or qualifying profile probing, and later remove it when marking an unpaired peer temporary. Because the original host `BT_OPEN` entry predated monitoring, its original trigger remains unattributed. Upstream Linux commit [`2e9a9a7`](https://github.com/torvalds/linux/commit/2e9a9a7bfe4faa0210d5de8fe8bbfc3334bec64c) removes the early return in `hci_abort_conn()` and rejects create callbacks when `conn->abort_reason` is set; a kernel containing that fix is required to prevent the leak.

## BlueZ cancellation behavior and why FlitKin avoids `Device1.Disconnect`

Hardware controls between macOS and Fedora (`BlueZ 5.88`, `Linux 7.3.8`) established:

- Closing the caller's D-Bus connection or cancelling the Go context does **not** cancel BlueZ's in-flight ATT connection. Before our fix, 5/7 early cancellations in the first cancel series and 3/3 short cancellations (10–200 ms after `BT_CONNECT`) in follow-up controls left valid outgoing `BT_CONNECTED` links after the scanner stopped.
- Calling `org.bluez.Bearer.LE1.Disconnect` while `LE1.Connect` is still pending returns `org.bluez.Error.NotConnected` (3/3 controls) because BlueZ checks `le_state.connected` first. When the peer has stopped advertising, BlueZ returns `org.bluez.Error.InProgress` to retries for ~41 s until the kernel times out and deletes `BT_CONNECT` cleanly.
- Calling generic `org.bluez.Device1.Disconnect` while discovery was already idle cleared pending `BT_CONNECT` in ~19–31 ms (1/1 with advertising off, 3/3 with advertising on) by shutting down `device->att_io` immediately. **However**, FlitKin must **not** use `Device1.Disconnect` for pending connect cancellation:
  1. On unpatched Linux `7.3.8`, closing a pending L2CAP socket while `StopDiscovery` (or advertisement removal) occupies `cmd_sync_work` triggers the `BT_CONNECT` kernel leak verified in the KVM VM.
  2. On dual-mode peers, `Device1.Disconnect` tears down all profiles and schedules disconnection of both Classic and LE bearers, which can drop unrelated audio or HID connections.

## BlueZ `Device1.UUIDs` freeze on rotated invitations

[BlueZ 5.88](https://github.com/bluez/bluez/blob/5.88/src/device.c#L2497-L2510) guards `device_add_eir_uuids()` with `dev->bredr_state.svc_resolved || dev->le_state.svc_resolved`. Those internal flags are distinct from the D-Bus `ServicesResolved` property (which reads `svc_refreshed`), so a disconnected unpaired peer can report `ServicesResolved=false` while still ignoring newly advertised UUIDs.

In a controlled hardware rotation test, after Linux read invitation #1 and disconnected, BlueZ `5.88` retained only invitation #1 in `Device1.UUIDs` across 8 seconds of discovery while macOS advertised invitation #2. Manually calling `Adapter1.RemoveDevice` on that unpaired disconnected object cleared the cache in 9 ms and BlueZ exposed invitation #2 after 169 ms. FlitKin does **not** call `RemoveDevice` automatically because it is a global destructive operation that deletes stored device state, can drop active dual-mode connections, and removes bonds if pairing races with the check.

Discovery uses `ServiceUUIDs`. Apple’s `CBPeripheralManager.startAdvertising` accepts local names and service UUIDs, excluding arbitrary `ServiceData` and `ManufacturerData`. The Fedora adapter did not expose `org.bluez.AdvertisementMonitorManager1`.

- **An old invitation UUID is visible.** FlitKin revalidates GATT after the [10-second lifetime](../../desktop/internal/beacon/pair_beacons.go) expires from the actual read time, and keeps the frozen hint eligible across repeated rotations instead of blacklisting it permanently.
- **No invitation UUID is visible.** FlitKin avoids dialing arbitrary devices based on RSSI alone. Dual-side initiation (allowing macOS or Android to connect to Linux's peripheral GATT service) and LAN/QR discovery remain the supported workarounds.

## Application-layer changes implemented

### Linux (`desktop/internal/beacon/scan_linux.go`, `desktop/internal/beacon/beacon_linux.go`)

- **Async connect ownership and late cleanup.** Outbound `Connect` / `ConnectDevice` calls use asynchronous D-Bus calls (`Go`) on a reference-counted bus (`scanBus`) paired with a package-level pending tracker (`pendingOps`). Cancelling `ScanPairs` or hitting `scanReadTimeout` stops UI publication and calls `StopDiscovery` promptly without calling `Device1.Disconnect`. If the pending BlueZ connect completes late within `scanPendingGrace` (45 s), the retained cleaner waits for any active GATT read on that device to finish, revalidates live state, and disconnects via the owned LE bearer.
- **Live revalidation before disconnect.** Owned disconnects check `Device1.Paired`, `Device1.Bonded`, `Bearer.LE1.Paired`, `Bearer.LE1.Bonded`, device generation, live connection state, and (for generic connections) `Bearer.BREDR1.Connected`, failing closed if state is paired, bonded, removed, or uncertain.
- **Realistic cleanup timeouts and cancellable scan slot.** Raised `disconnectDevice` from 500 ms to 4 s (`scanDisconnectTimeout`, matching measured 1.85–2.69 s BlueZ LE disconnects), raised `stopDiscovery` and `unregister` timeouts to 2 s, and replaced the non-cancellable `scanLock` mutex with a context-aware channel slot (`scanSlot`).
- **Live LE guard for `InProgress`.** `waitServicesResolved()` requires a live LE connection before accepting aggregate `Device1.ServicesResolved` when the scanner did not establish the link itself, preventing Classic service resolution on dual-mode peers from triggering premature GATT reads.
- **Read-age cache expiration, multi-rotation frozen hints, and timeout preservation.** Separated absolute `readAt` from `replayedAt` per `(device, uuid)` hint so steady RSSI updates do not extend cached payloads indefinitely. Replaced permanent `stale[reqID]` blacklisting with expiring hint mappings so multiple rotations behind one frozen UUID continue refreshing. Preserved mid-attempt RSSI sightings on `DeadlineExceeded`, blocked duplicate outbound connects while a prior connect is still pending, and handled `InterfacesRemoved` / property invalidations cleanly.

### macOS (`desktop/mac/Nearby.swift`)

- **Peripheral reset recovery.** Reset `adding` and `status` on `.unknown`/`.resetting`/error states and guarded `didAdd`/`didStartAdvertising` callbacks against stale state.
- **Central read-age cache and cancellation quarantine.** Stored absolute `readAt` timestamps on cached invitation payloads (10 s expiration matching Linux) and quarantined asynchronously canceling peripherals until `didDisconnectPeripheral` / `didFailToConnect` (capped at 2 s) so late disconnect callbacks cannot abort a new attempt.

## Verification

1. **Private D-Bus regression tests (`desktop/internal/beacon/scan_linux_test.go`).** Added six regression tests covering late post-cancel LE connect cleanup, skipping disconnect when a peer pairs mid-read, absolute read-age cache expiry and multi-rotation behind a frozen UUID, preserving mid-attempt RSSI on timeout, requiring live LE connection before resolving on `InProgress`, and blocking duplicate connects while pending. Verified all six failed before the fix and passed 3/3 consecutive runs after the fix, alongside all existing BlueZ tests.
2. **Cross-platform builds and checks.** Verified `swiftc -typecheck` on [Nearby.swift](../../desktop/mac/Nearby.swift), `go vet ./...` across `darwin`, `linux`, and `windows`, `go test -race -count=1 ./internal/beacon`, and full `(cd desktop && go test ./...)`.
3. **Hardware verification (macOS ↔ Fedora 45, temporary identities, unpaired).** With the updated Linux scanner in a staying-alive process (matching the desktop app closing **Nearby devices**), cancelling round 1 at 20 ms into `BT_CONNECT` caused BlueZ to finish the late LE connection ~0.6 s later, and FlitKin's retained cleanup automatically disconnected it and emptied the kernel connection table (`[]`) at ~3.5 s with zero external intervention; round 2 then read a valid 63-byte invitation and cleared cleanly.

Keep raw Bluetooth traces local. Report versions, roles, timings and state transitions without addresses, invitation identifiers, payloads, codes or keys.
