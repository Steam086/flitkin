# Development

[简体中文](../zh-CN/development.md)

Start with the [build prerequisites](installation.md), [architecture](architecture.md) and [protocol](protocol.md). Run commands from the repository root. Keep test identities and temporary files separate from your installed application.

## Local checks

Run the checks for the components you changed. Stage new docs first so the Git path check sees them. The documentation check also assembles the offline Linux guides in a temporary directory.

```sh
python3 scripts/check-source.py
python3 scripts/check-docs.py
python3 -B -m unittest discover -s scripts/tests
(cd desktop && go vet ./... && go test ./...)
(cd android && ./gradlew testDebugUnitTest lintDebug)
./desktop/tests/install-cli.sh
./desktop/tests/linux-install.sh
```

For concurrency changes, run `go test -race ./...` from `desktop/`. For desktop UI changes, follow the [interaction test requirements](../maintainers/ui-guidelines.md). For installer changes, build the macOS app first, then run `python3 scripts/macos/test-install.py` to exercise migration and rollback with a disposable home.

## Icons

- Reuse existing icons. Draw new outlines on a 24 × 24 canvas with round caps and joins. Use 1.75–1.8 units on Android and 1.65 on desktop.
- Use outline icons without backgrounds for lists and secondary actions (`LeadingIcon` on Android). Tint files by type. Place transfer arrows before peer names and retain direction text for large fonts and screen readers.
- Keep soft backgrounds for device avatars and reception status. Use duotone grid placeholders. Brands, playback controls and tiny details can use solid fills.
- Check actual sizes in light and dark themes and with large fonts. Preserve touch targets and text alignment.

## Cross-client tests

Set up JDK 17 and the Android SDK. The first command uses loopback for Android phone discovery, desktop invitations, Tailscale pairing, the reverse data channel, shared folder permissions, photo previews and video seeking. JDK 17 lacks a TLS exporter API, so only the test fixture supplies the session exporter from Go. Test the Android exporter on an actual phone. The second needs a private IPv4 address and exercises pairing and reconnection using temporary identities. Verify that tests actually ran and were not skipped.

```sh
(cd desktop && FLITKIN_INTEROP=1 go test -race -count=1 -timeout=400s -run '^TestInterop(Tail|AndroidTailPair|Playback|PhoneDiscovery|FolderAccess)$' ./internal/core)
(cd desktop && FLITKIN_INTEROP=1 FLITKIN_INTEROP_NEARBY=1 go test -race -count=1 -timeout=130s -run '^TestInterop$' ./internal/core)
```

On Linux, install the [thumbnail tools](linux.md#shared-video-playback-and-thumbnails), including ffprobe and an FFmpeg build with libx264. Exercise file descriptor access, muted stereo video metadata, revocation and cache invalidation with synthetic files.

```sh
(cd desktop && FLITKIN_TEST_LINUX_VIDEO=1 go test -count=1 -v -run '^TestThumbnailLinux' ./internal/core)
```

On test devices, check both transfer directions, cancellation, a lost receipt, a revoked folder and a network change. On Android also switch apps, lock and unlock, and try a multi-recipient send from a stable file. Record versions and the tested upgrade path.

## Reproduce a performance issue

Measure the first video after launching Android separately from later switches. Group `stream.session` diagnostics by `Task`. `ElapsedMS` is cumulative from the play or switch tap, or from confirming a player choice. Use `first_frame` (the decoder reported rendering), not `prepared`, to measure startup. Two paths run in parallel:

- Stream: `channel` (authenticated channel ready), `stream_header` (file version checked), `first_range` (first complete range), `first_read` (first bytes delivered to the player).
- Player: `player_source` (data source set), `prepared` (player prepared), `surface_bound` (first valid surface bound to the prepared player). `prepared` and `first_frame` also include cumulative fetched range `Count` and `SizeBucket` when stream data has been received.

The daemon’s `stream.request` stages `open` and `write` measure time from the file request to opening the file and sending the first range. The two devices use independent clocks and task IDs. Diagnostics are rate-limited; do not count a missing sample as zero.

Use the same hardware, filesystem and fixture for both revisions. Report cold and warm results separately. For large directories record scan waits and cache verification alongside elapsed time. A cache hit can still require disk access.

```sh
(cd desktop && go test ./internal/core -run '^$' -bench '^Benchmark(FileBatch|TreeMemory|Stream)' -benchtime=1x -count=3)
(cd android && FLITKIN_SEEK_BENCH=1 FLITKIN_SEEK_SAMPLES=10 ./gradlew testDebugUnitTest --tests '*StreamSeekBenchmarkTest' --rerun)
```

Keep the same benchmark files on both revisions. On macOS and Linux, the ZIP benchmark needs 256 MiB free in the temporary directory.

```sh
(cd desktop && go test ./internal/files -run '^$' -bench '^BenchmarkArchiveBuild$/^Folders$' -benchmem -benchtime=5x -count=5)
(cd desktop && go test ./internal/core -run '^$' -bench '^BenchmarkFolderSort$/^10000$/^mixed$' -benchmem -benchtime=150ms -count=5)
(cd desktop && go test ./internal/core -run '^$' -bench '^BenchmarkMediaCacheHit$' -benchmem -benchtime=150ms -count=5)
```

- `Folders` packs 100 single-file directories in one task. Compare allocated bytes per task alongside elapsed time. Each task owns its buffer and compressor.
- `BenchmarkFolderSort` compares the original comparator with precomputed keys on the same 10,000 rows in memory. Include `Index` when evaluating the first sort. `Size` and `Time` reuse ascending name order to break ties.
- `BenchmarkMediaCacheHit` repeatedly accesses the least recently used entry in a cache of 12 or 1,024 entries. It times lookup and reordering alone. Serving a thumbnail still requires file and permission checks.

Measure search on the same filesystem and with the same CPU limit. The index benchmark builds 100,000 file entries and 100 directories in memory. `MiB/retained` estimates the live heap after garbage collection. The provider benchmark creates 10,000 and 100,000 temporary files, then times requests over an in-memory connection. `First` clears both application caches before each request. The OS page cache may be warm. `Refresh` rebuilds the search index and can reuse directory snapshots. The remaining queries use the cached index. `MiB/index-est` is the cache budget estimate.

```sh
(cd desktop && go test -race -count=1 -run '^Test(Provider|Search|LiveSearch|Ranking)' ./internal/core)
(cd desktop && GOMAXPROCS=4 go test -run '^$' -bench '^BenchmarkProvider(Index|Search)$' -benchmem -benchtime=5x -count=6 ./internal/core)
```

On Linux, run the directory and cover checks below. To exercise the NTFS3 driver, set `TMPDIR` to a writable directory on an `ntfs3` mount. Check the filesystem type logged by `TestProviderDirectorySnapshot` (`0x7366746e` for NTFS3). A FUSE mount exercises the fallback instead.

```sh
(cd desktop && go test -race -count=1 -v -run '^Test(DirectorySnapshotVersionFence|DirectoryTreeSameBatchChange|DirectoryVerificationScope|DirectoryCoarseClock|ProviderDirectorySnapshot|LinuxCache|ThumbnailLinuxExistingCover)' ./internal/core)
(cd desktop && go test -run '^$' -bench '^BenchmarkScanBaseline$/(BrowseFirst|SortedNew|Stream|FindChild)$' -benchmem -benchtime=1x -count=6 ./internal/core)
(cd desktop && go test -run '^$' -bench '^BenchmarkLinuxCachedCover$' -benchmem -benchtime=300ms -count=6 ./internal/core)
```

Each scan benchmark measures the first request against 10,000 files with a fresh application cache. The OS page cache may be warm. The cover benchmark reads a synthetic 256 × 256 freedesktop PNG and encodes a JPEG. It excludes video probing and frame extraction.

The clipboard benchmarks generate their own images. They compare conversion with validated PNG reuse. The Windows benchmark includes CF_DIB encoding and runs on any desktop platform. Neither benchmark accesses the system clipboard.

```sh
(cd desktop && GOMAXPROCS=4 go test -run '^$' -bench '^Benchmark(Desktop|Windows)ClipboardPNG$' -benchmem -benchtime=2x -count=5 ./internal/core)
(cd android && ./gradlew testDebugUnitTest --tests '*ClipboardPngTest' --tests '*ClipNoticeTest')
```

Measure background interface checks on the same set of interfaces. `BenchmarkNetworkMonitor` compares one shared poll with independent LAN checks per peer and advertiser, plus two Tailscale checks when peers are present. It measures enumeration, not whole-daemon CPU or pairing latency.

```sh
(cd desktop && go test ./internal/core -run '^$' -bench '^BenchmarkNetworkMonitor$' -benchmem -count=5)
```

The daemon checks every three seconds. Only background watchers share the result. Pairing, explicit refreshes, listener binds and route verification still use live addresses. Test an unrelated interface change with a transfer in progress, then remove the active address and verify automatic recovery. For idle measurements, separate the daemon from media subprocesses and compare the same peer states with and without window polling.

On Linux, install `dbus-daemon` for the isolated BlueZ tests. The first command tests GATT reads and writes, LE discovery scanning, cancellation and adapter loss on a private bus. Run the second command only on a test host with a powered BLE adapter. It briefly registers a synthetic service and advertisement with the real BlueZ daemon, runs a short concurrent LE scan, then cleans up.

```sh
(cd desktop && go test -race -count=1 ./internal/beacon)
(cd desktop && FLITKIN_TEST_BLUEZ=1 go test -count=1 -v -run '^TestBlueZHardware$' ./internal/beacon)
```

For a macOS–Linux pairing check, use temporary FlitKin identities on two computers without a Bluetooth bond. Open **Nearby devices** on both. Neither OS should ask for Bluetooth pairing. Enter the FlitKin invitation code, compare the verification codes and confirm on both computers. Check that no system bond was created. See the [Bluetooth investigation](../maintainers/nearby-bluetooth.md) for hardware results and open questions.

Repeat on a test LAN that passes direct TCP traffic but filters discovery broadcasts and mDNS. In the Linux [diagnostics](troubleshooting.md), a `lan.bluetooth` event with `Stage` set to `gatt_read` and `Status` set to `ok` means the scanner read an invitation-sized value. Verify that the peer actually appears and pairing succeeds. For the LAN fallback check, allow broadcasts and mDNS again and repeat with Bluetooth unavailable.

Linux reuses an incoming LE link when possible. For outgoing connections, `gatt_le_connect` marks an LE bearer attempt. If BlueZ lacks that API, FlitKin can use `gatt_legacy_connect` for random addresses or LE-only advertisements, or `gatt_adapter_connect` for an explicit LE connection to a public address. Without either explicit LE API, a dual-mode peer needs an incoming LE link or LAN discovery. A generic connection can start Classic audio profiles and prompt for system pairing.

For a warning with `Reason` set to `timeout`, the stage identifies where the shared five-second deadline expired. A connect stage means BlueZ had not replied, `gatt_resolve` covers waiting for services and locating the characteristic, and `gatt_read` covers reading its value. After a timeout without a newer sighting, the scanner waits for a fresh RSSI or UUID update before redialing a disconnected peer, while preserving mid-attempt sightings and still allowing an incoming LE link. If an outgoing LE connect completes after cancellation or timeout, the scanner tracks it on a retained bus, revalidates live pairing and bearer state, and disconnects owned unpaired LE links without calling `Device1.Disconnect` mid-connect.

To verify the initiator, check the LE connection complete event locally. Linux must have the central role. If no connection starts, compare the advertised invitation UUID with BlueZ's `Device1.UUIDs`. BlueZ 5.88 can return previously resolved services and hide a new invitation. Repeat with both computers scanning so either can initiate. Keep raw Bluetooth traces private.

To test a returning peer, keep Linux scanning, close the Mac invitation for more than 10 seconds and open a new one. If BlueZ still lists the previous invitation UUID, a fresh sighting after the 10-second read age triggers another GATT read and the new invitation should work even across repeated rotations. If BlueZ lists no invitation UUID, Linux waits for an incoming LE connection or LAN discovery.

If BlueZ received a connection request but the controller never received an LE create command (or a retried connection locks out new outbound LE links), check for a persistent `BT_OPEN` or `BT_CONNECT` entry without a valid connection handle. Record the kernel version and whether it includes the [upstream fix for cancelled connection attempts](https://github.com/torvalds/linux/commit/2e9a9a7bfe4faa0210d5de8fe8bbfc3334bec64c). On unpatched kernels, only an adapter power cycle clears an already-leaked entry, and a stale entry alone cannot identify its original trigger.

On a Windows test host with a powered BLE peripheral adapter, run the following command in Git Bash. It briefly advertises synthetic WinRT GATT services for pairing (read only) and reconnection (read and write), then stops advertising. Check the reported stage and reason if either test fails. The regular Windows tests use simulated interfaces.

```sh
(cd desktop && FLITKIN_TEST_WINRT=1 go test -count=1 -v -run '^TestWindowsHardware$' ./internal/beacon)
```

Registration alone cannot verify over-the-air discovery. With a dedicated Android device, check nearby pairing and reconnect after an address change, then repeat with Bluetooth disabled to verify LAN fallback. For [Docker](docker.md), test both Compose configurations.

## Build targets

See [GitHub Actions and releases](releases.md) for native runners, downloadable test packages, signing and release tags.

To build only the Mac app, run `./build.sh darwin` on Apple Silicon. See [macOS](installation.md#macos) for signing options and installation. Run `./build.sh` to list targets. `./build.sh android` runs unit tests and builds a locally signed Android release-variant APK. Public releases use a separate signing key. `./build.sh universal` includes both Mac architectures. `./build.sh all` builds the desktop targets only and omits Linux tarballs. For distribution use the [release checklist](../maintainers/release.md).
