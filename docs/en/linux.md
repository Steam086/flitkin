# Linux User Installation

[简体中文](../zh-CN/linux.md) | English

For a source build, run `./build.sh linux` or `./build.sh linux-headless` at the repository root. Select the archive for your machine from `dist/`.

Release downloads use `FlitKin-<version>-linux-<arch>.tar.gz` for desktop and `FlitKin-<version>-linux-headless-<arch>.tar.gz` for headless. Check the file against `SHA256SUMS`, then follow the same extraction and installation steps below.

The archive includes `INSTALL.md` and `CLI.md` in English, and `INSTALL.zh-CN.md` and `CLI.zh-CN.md` in Simplified Chinese.

The bundled `flitkin` binary is a standalone CLI. It does not depend on macOS `.app` bundles and does not need `install-cli.sh` from a source checkout. If you previously linked the CLI from a source checkout, run `./desktop/install-cli.sh --uninstall` there first before switching to a release package.

Run everything as a regular user. Do not start the background service with `sudo`. Use `amd64` for `x86_64` and `arm64` for `aarch64`. Extract the verified release archive into a new empty directory. For a local build, extract `flitkin-headless-linux-<arch>.tar.gz` (headless) or `flitkin-linux-<arch>.tar.gz` (desktop) instead. Run the commands below in the extracted directory. Check `type -a flitkin` first and back up any existing file. Do not overwrite another program's command.

```sh
./install.sh
export PATH="$HOME/.local/bin:$PATH"
flitkin status
```

`install.sh` installs `flitkin` and `flitkind` into `~/.local/bin/`, `flitkind.service` into `${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/`, and a reusable copy of `uninstall.sh` into `${XDG_DATA_HOME:-$HOME/.local/share}/flitkin/uninstall.sh`. For the desktop archive, it also installs `flitkin-desktop`, `flitkin-desktop.png` under `${XDG_DATA_HOME:-$HOME/.local/share}/icons/hicolor/256x256/apps/`, and `flitkin-desktop.desktop` under `${XDG_DATA_HOME:-$HOME/.local/share}/applications/`. When a user systemd session is active, it reloads and enables `flitkind` automatically and rolls back on failure. Without user systemd, it installs the files and lets you start `~/.local/bin/flitkind` manually.

If you prefer installing the files manually without running `install.sh`, copy the same files into those directories and run `systemctl --user daemon-reload && systemctl --user enable --now flitkind`. Manual installation creates no `install.env` manifest, so you must also upgrade and uninstall manually.

For the desktop UI, keep the name `flitkin-desktop` and launch **FlitKin** from the applications menu. Wayland desktops use the matching `.desktop` entry to find the taskbar icon. If the launcher cannot find the program, make sure the desktop session includes `~/.local/bin` in its `PATH` and sign out and back in.

Closing the desktop window leaves the daemon running. KDE Plasma supports the StatusNotifierItem tray protocol used by FlitKin. GNOME usually needs the [AppIndicator extension](https://extensions.gnome.org/extension/615/appindicator-support/) enabled. Click the icon to open FlitKin or return to its window. Some desktops show the menu first. Right-click for the background service status, **Open FlitKin** and **Inbox folder**. Choose **Quit** and confirm to close the window and stop the service. This interrupts active transfers, pairing and streaming. Without a tray or on a headless installation, the service still works. Check it with `flitkin status`. After a confirmed quit, reopening the installed desktop starts `flitkind` through the matching user service when systemd is available. If the manager rejects the start, check `systemctl --user status flitkind` before trying again.

Add the `PATH` export to your shell profile. Over SSH, use a session with user-level systemd. Inspect service logs with `journalctl --user -u flitkind`. To keep the service running after logging out of all sessions, you may run `loginctl enable-linger "$USER"`. This affects all services for that user. Revert with `loginctl disable-linger "$USER"` if enabled only for FlitKin. Without user systemd, run `~/.local/bin/flitkind` in the foreground in a separate session (exiting stops active jobs).

## Desktop notifications

Open **Settings → Incoming files** and choose **Allow notifications** to enable alerts for this user. FlitKin needs a running desktop notification service on the session D-Bus. Choose **Send test** to check delivery. You can mute arrivals and requests separately or choose **Turn off alerts**.

If your desktop supports notification actions, clicking an alert opens FlitKin. Review transfer and pairing requests in the window. Alerts omit filenames and pairing codes. When the notification service is unavailable, in-window cards and transfers still work. The headless package does not send desktop alerts.

## Pair a headless server

**Over Tailscale:** Connect both devices to the same tailnet. In a private SSH terminal on the server, run:

```sh
flitkin pair --tailscale --qr
```

On another computer, open **Add device → Tailscale** or run `flitkin pair join --tailscale ubuntu-server` replacing `ubuntu-server` with the server’s node name or IP. On Android, choose **More ways to pair → Pair over Tailscale** and scan the terminal QR code or enter the IP. No shared LAN is required. Keep the terminal open, compare both six-digit codes and re-enter the code when prompted. Discovery lasts five minutes; a request gets a separate two minutes for confirmation.

**Already paired?** Skip pairing. Run `flitkin devices` and `flitkin route DEVICE auto` on the server. Replace `DEVICE` with the verified peer’s name, alias or fingerprint prefix. Choose **Automatic** on the other computer or add Tailscale on the phone. Test with `flitkin diagnose DEVICE --tailscale` for computers, or from the phone for on-demand connections. If pairing works but data doesn’t, check TCP 27484 separately from TCP 27485. The headless installer reports systemd linger when available but never changes it. Check service availability again after your last SSH logout.

To share an existing, dedicated folder, run `flitkin folder grant DEVICE ~/results --access read --tailscale --ttl 1h`. Use `--ttl forever` only if you intend to leave it available until revoked.

**On a LAN:** Run `flitkin pair --qr` or `flitkin pair --nearby` and follow the [CLI reference](cli.md). For occasional transfers, choose `temporary`. Neither method requires a graphical desktop. Keep the daemon’s local control socket private.

## Clipboard sync

Run `flitkind` in your Wayland session. Open **Connection → Clipboard sync** for a trusted device and choose which text and images to share or receive. Only new copies are shared. To send just the current item, enable direct sending alone and press Ctrl+Shift+J in the device view. FlitKin skips file lists and items marked sensitive by the source app.

If the controls are missing, run `wayland-info | grep data_control_manager` in a desktop terminal. Sync requires `ext_data_control_manager_v1` or `zwlr_data_control_manager_v1`. The daemon checks at startup. If it started before login, wait for transfers to finish, then run `systemctl --user restart flitkind` from your Wayland session. Without either protocol, `wl-copy` from `wl-clipboard` still supports separately authorized manual writes. X11 and headless sessions do not support sync.

## Optional Bluetooth discovery

**Nearby devices** and `flitkin pair --nearby` can advertise a temporary ID and LAN address over Bluetooth for up to two minutes. Android phones and nearby computers running macOS, Windows or Linux can read them. The desktop app and `flitkin pair join --nearby` also scan for invitations from other computers over Bluetooth. Compare the verification codes before accepting. Use `flitkin pair --qr` for a private invitation without a discovery broadcast.

Advertising needs a powered Bluetooth Low Energy adapter with peripheral support and permission to register advertisements and GATT services through BlueZ on the system D-Bus. Scanning requires a powered central-capable adapter and BlueZ discovery permission. Allow nearby device access on Android. No desktop session or Bluetooth pairing in system settings is required. If Bluetooth is off or unavailable, LAN discovery and QR codes still work.

After a network change, tap **Reconnect** on the phone or run `flitkin reconnect phone` with your device name in place of `phone`. With or without a window, the service can automatically advertise a short-lived encrypted reconnect record for an offline phone. Both devices still need a working network path. If you restart BlueZ or reconnect the adapter, start a new search or retry the connection.

## Shared video playback and thumbnails

To watch videos in the desktop window, use GStreamer 1.x with its base plugins, an HTTP source and the codecs for your files. You can also choose mpv or VLC, including their Flatpak versions. The player needs access to the local loopback address. The headless daemon can share videos without a player or a graphical session.

When you share videos, Android and desktop clients can request thumbnails without downloading the whole video. The daemon tries embedded artwork and existing freedesktop thumbnails before extracting a video frame. Decoding embedded artwork or a video frame requires `/usr/bin/ffmpeg` with file descriptor input, `/usr/bin/bwrap`, `/usr/bin/prlimit`, `/usr/bin/nice` and user namespaces. `/usr/bin/ffprobe` is optional for frame extraction but required to identify embedded artwork and read dimensions and duration. If isolation is unavailable and no suitable cached thumbnail exists, clients show a video icon. Playback remains available. Keep system security restrictions in place.

## Updating, Switching, and Uninstalling

- Check `flitkin jobs`, finish transfers, offers, pairing and playback, then close the desktop window. Back up the configuration offline. If you started `flitkind` manually, stop it before updating or uninstalling. Keep only one daemon per configuration.
- To update or change variants, extract the target archive into a new directory and run `./install.sh`. It uses `sha256sum` or `shasum` to check each installed file against `${XDG_DATA_HOME:-$HOME/.local/share}/flitkin/install.env`. If the manifest is missing or incomplete, the script refuses to replace existing files. It also stops if a file has changed. Back up your changes before restoring the installed copy. Switching to headless removes only the recorded desktop files.
- With user systemd, the installer checks the restarted service and compares fingerprints when it could read the previous running service. If the service was stopped before the update or you start it manually, compare the fingerprint yourself before transferring files. If rollback is incomplete, keep the printed private backup directory and review the failed steps. Preserve the current identity and any changes since the backup.
- Uninstall with `./uninstall.sh` from the archive or `${XDG_DATA_HOME:-$HOME/.local/share}/flitkin/uninstall.sh`. With systemd, the script checks the PID, stops and disables the service, verifies socket removal and runs `systemctl --user daemon-reload` after taking `${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/flitkind.service` out of service. Resolve any reported error before retrying. Uninstall preserves `${XDG_CONFIG_HOME:-$HOME/.config}/FlitKin` and received files. Keep the private keys safe and revoke unwanted grants before reinstalling.
