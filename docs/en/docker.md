# Headless FlitKin in Docker

[简体中文](../zh-CN/docker.md) | English

Use Docker Engine on Linux with BuildKit and Docker Compose, on `amd64` or `arm64`. The container runs the [headless Linux service](linux.md) and its CLI. LAN pairing and transfers work without Tailscale or Bluetooth. The minimal image omits a shell, desktop UI and video thumbnail tools.

## Build and start

The Linux headless `.tar.gz` release archive omits `docker/Dockerfile` and `docker/compose.yaml`. Use a repository checkout or copy the repository’s `docker/` directory. Run the commands as a regular Docker user from the directory containing `docker/`.

If you have a verified [release archive](installation.md), put it in the current directory. Replace `<version>` and `<arch>` with the values from its filename, then copy it under the name the Dockerfile expects.

```sh
mkdir -p dist
cp "FlitKin-<version>-linux-headless-<arch>.tar.gz" "dist/flitkin-headless-linux-<arch>.tar.gz"
```

For a source build, run the following command instead.

```sh
./build.sh linux-headless
```

Once the archive is in place, start the service.

```sh
cd docker
export FLITKIN_UID="$(id -u)" FLITKIN_GID="$(id -g)"
export FLITKIN_HOME="$HOME/.local/share/flitkin-docker"
mkdir -p -m 700 "$FLITKIN_HOME"
docker compose up -d --build
docker compose exec flitkin flitkin status
```

Keep using this directory and these exports in each shell. The container user must own the dedicated data directory. Compose defaults to `1000:1000`. Use a fresh directory, never your home directory or another daemon's configuration. Docker may apply a private SELinux label (`Z`) to the mounted tree.

The daemon runs with a read-only root filesystem and no added privileges. The writable mount at `/home/flitkin` holds `.config/FlitKin` (private keys, grants, pairings and control socket), `.cache` (temporary archives) and `Downloads/FlitKin` (received files). Keep this mount private. Share only dedicated subdirectories and never forward the control socket.

## Pair and transfer

The container shares the [host network](https://docs.docker.com/engine/network/drivers/host/). This gives it access to host network interfaces and local services. Do not publish ports. With bridge networking the QR code may contain an unreachable container address. Pairing uses a temporary TCP port and the desktop verifies the return path to the phone on TCP `27481`.

```sh
docker compose exec flitkin flitkin pair --qr
docker compose exec flitkin flitkin devices
docker compose exec flitkin flitkin jobs
```

Use an interactive terminal. Choose the host Wi-Fi or Ethernet address in the phone's subnet, or add `--ip 192.168.1.10` with your actual LAN address. When looking for addresses on Linux, FlitKin checks common Docker bridges (`docker0` and `br-` followed by 12 hex digits) last. Custom bridge names keep their original priority.

Scan with Android, verify the confirmation code on both devices, then choose `temporary` or `trusted`. Cancel unused invitations with Ctrl+C before disconnecting. Check firewall rules and client isolation if the devices cannot reach each other.

For a trusted device, replace `phone` with the verified device name or fingerprint prefix. Create a dedicated folder, then grant read access for one hour. Paths passed to the [CLI](cli.md) are inside the container.

```sh
mkdir -p "$FLITKIN_HOME/reports"
docker compose exec flitkin flitkin folder grant phone reports --access read --ttl 1h
```

## Optional Bluetooth discovery

The default Compose file exposes no system bus. To enable BLE, use a powered BlueZ adapter that supports the peripheral role for advertising and the central role for scanning and install `xdg-dbus-proxy` on the host. In a separate terminal from the repository root, start the proxy as the same regular user and keep it running.

```sh
./docker/bluez-proxy.sh
```

The proxy allows BlueZ object enumeration, property and GATT reads, registration and removal of GATT applications and advertisements, LE discovery and related signals. The container can connect and disconnect devices and LE bearers. It can also initiate connections through `Adapter1.ConnectDevice`. These permissions expose Bluetooth metadata and allow scanning and advertising. The override mounts only the dedicated `$XDG_RUNTIME_DIR/flitkin-bluez` directory read-only. Both the pairing CLI and the reconnect daemon need the socket. Do not mount the host system bus, run privileged or disable SELinux.

In the original terminal under `docker`, wait for active transfers to finish before recreating the service.

```sh
docker compose -f compose.yaml -f compose.bluetooth.yaml up -d
docker compose exec flitkin flitkin pair --nearby
docker compose exec flitkin flitkin pair join --nearby
docker compose exec flitkin flitkin reconnect phone
```

Enable nearby discovery on Android. The `pair-ble` capability in `flitkin status` means the daemon can attempt Bluetooth discovery. Wait for the CLI to confirm that broadcasting has started. Nearby phones can then read the temporary pairing ID and LAN address while the invitation is open. For paired phones the daemon can advertise encrypted reconnect information during a reconnect attempt. Data still needs an IP route. Confirm reconnection with `flitkin devices` inside the container.

If the proxy stops, LAN discovery and QR pairing remain available. After logout or reboot, start the proxy before starting the Bluetooth deployment so its runtime directory exists. If permissions prevent access, check UID, D-Bus and SELinux policy. To return to LAN only, run `docker compose up -d --force-recreate` with the base file alone, then stop the proxy.

## Upgrade and test

Wait for transfers to finish, run `docker compose down`, and back up the data directory offline. Refresh the archive and repeat the build and start steps with the same data path and Compose files. The bind mount survives container removal. Never start two daemons with the same identity.

From the repository root, run `python3 docker/smoke.py` after building the archive. The test creates temporary identities and a private Docker network for a second client. It checks interactive pairing by code, transfers in both directions, sharing, persistence after recreation and LAN fallback without a working proxy. Real BLE discovery requires a separate Android test.
