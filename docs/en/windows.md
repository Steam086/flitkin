# Windows installation

[简体中文](../zh-CN/windows.md)

FlitKin runs as a portable desktop app with a per-user daemon. The command line is optional. Use your normal Windows account for all three.

## Build and start

If you downloaded a Windows release ZIP, extract it into a new empty directory and skip the build. Its `dist/` folder already contains the executables for one architecture.

To build from source, install Go 1.27.5 or later and Git Bash. From the repository root in Git Bash run the following command.

```sh
./build.sh windows
```

In `dist` choose `amd64` for x64 or `arm64` for Windows on ARM. Keep these matching files together with their original names. Replace `<arch>` with the selected architecture.

- `flitkin-windows-<arch>.exe` opens the window.
- `flitkind-windows-<arch>.exe` runs in the background. The window starts it when needed.
- `flitkinctl-windows-<arch>.exe` is the command-line client.

The window and taskbar use the icon built into the desktop executable. If a pinned shortcut still shows a generic icon after an upgrade, unpin it, open the new desktop executable and pin the running app again.

Open the window and [pair a device](desktop.md). Closing the window leaves the daemon running. If discovery fails, check that the two devices can reach each other on the private LAN and review the app's firewall permissions.

While the daemon runs, look for FlitKin in the taskbar notification area, including the hidden icons. Click the icon to open FlitKin or bring its window to the front. Right-click to see **FlitKin · Running in the background** and choose **Open FlitKin** or **Inbox folder**. Choose **Quit** and confirm to close the window and stop the service. This interrupts active transfers, pairing and streaming. The tray icon does not require notification permission.

## System notifications

Choose **Allow notifications** after pairing or in **Settings → Incoming files**. Windows does not normally show a second permission prompt. FlitKin registers the notification sender and click action for your account and sends a confirmation if Windows allows it. If notifications are off, check **Settings → System → Notifications** in Windows. An administrator may restrict this setting.

Clicking an alert opens FlitKin without opening a received file or accepting a request. Keep the executables in a trusted location. After moving them, enable notifications again at the new location. Before removing the app, you can remove its two keys under `HKEY_CURRENT_USER\Software\Classes`: `AppUserModelId\FlitKin.Desktop` and `flitkin-notice`. Only remove keys with `FlitKinOwner` set to `FlitKin.Desktop` and a handler pointing to the copy you are removing.

## Optional Bluetooth discovery

Use Windows 10 version 1703 or later with Bluetooth enabled and an adapter and driver that support the Bluetooth LE peripheral role. Allow access to nearby devices on Android. You do not need to pair in Windows Settings.

Open **Nearby devices** or run `flitkin pair --nearby`. Once the broadcast starts, nearby devices can read the temporary ID and LAN address for up to two minutes. The desktop app and `flitkin pair join --nearby` also scan for invitations from other computers over Bluetooth. Compare the verification codes before accepting. Use `flitkin pair --qr` to keep the invitation off Bluetooth.

After an address change, tap **Reconnect** on the phone or run `flitkin reconnect phone` after replacing `phone` with the paired phone’s name. The daemon can automatically advertise a short-lived encrypted reconnect record even with the window closed. Both devices still need a working IP route. If Windows cannot advertise the service, LAN discovery and QR pairing remain available.

In **Device Manager → Bluetooth**, open the adapter’s **Properties → Details**. A value of `True` for **Bluetooth radio supports Low Energy Peripheral Role** means the driver reports support. Windows may still lack resources or omit some advertisement data. Try pausing Bluetooth advertising in other apps and restarting discovery.

If discovery still fails, export [diagnostics](troubleshooting.md) from the computer’s settings. Check `Stage` and `Reason` on `lan.bluetooth` records. The stages cover service registration (`gatt_service`), characteristic creation (`gatt_characteristic`), starting or maintaining advertising (`gatt_advertise`), errors related to Windows advertising status events (`gatt_status`) and scanning for nearby computers (`gatt_scan`). These details are only available on the computer.

`started_after_abort` means Windows briefly reported an abort during startup and then started advertising successfully. No action is needed. `advertising_aborted` means Windows still reported an abort at the startup deadline or aborted an active advertisement.

## File identity and private data

FlitKin checks the volume and file ID when you select a file and again before sending it. If the file was replaced or its identity cannot be verified, select the original file again from a drive that supports file IDs.

New private files, including the device key, pairing records and diagnostic exports, grant access only to your Windows account, Local System and local administrators. If an existing file grants broader access, FlitKin refuses to read it. Check **Properties → Security** for inherited permissions. Keep your original device key and pairing records. FlitKin does not automatically rewrite their permissions.

## Play a shared video

Choose **Play here** in the [media viewer](desktop.md#preview-photos-and-play-videos) to use Windows Media Foundation. Format support depends on the installed codecs. You can also use VLC, PotPlayer or mpv. For a portable player, choose **Browse for an app…** and select its `.exe` file. Keep the window and daemon on the same version.

## Optional command line

Open PowerShell in the extracted release folder (or repository root) and check for a conflicting command first.

```powershell
Get-Command flitkin -ErrorAction SilentlyContinue
```

If the name is free, run the installer. It copies `dist\flitkinctl-windows-<arch>.exe` to `%LOCALAPPDATA%\Programs\FlitKinCLI\flitkin.exe` and updates the user PATH when needed.

```powershell
.\desktop\install-cli.ps1
.\desktop\install-cli.ps1 -Status
```

Check the package source, checksum and signing status in the release notes. Windows releases use either `unsigned` or `azure` signing mode. If policy blocks `desktop/install-cli.ps1`, keep the policy in place and run `dist\flitkinctl-windows-<arch>.exe` directly.

Open a new terminal. Run `flitkin version` and `flitkin status`. If the daemon is unavailable, start the desktop app first. See the [CLI guide](cli.md).

## Update or remove

Finish transfers, quit the app and stop `flitkind`. Update the GUI and daemon together.

If you use the managed CLI, the installer records the absolute path of the source executable.

- **Same path:** Run `.\desktop\install-cli.ps1` from the updated directory. No uninstall is needed.
- **New path:** If the old executable still exists, first run `.\desktop\install-cli.ps1 -Uninstall` from the old directory to avoid the `Another checkout manages this installation.` error. Then run `.\desktop\install-cli.ps1` from the new directory.

To remove the managed CLI, run `.\desktop\install-cli.ps1 -Uninstall` from the extracted release folder (or repository root) before deleting that directory. Remove only the portable binaries you installed. Keep the configuration directory and received files. Revoke grants before retiring a device.
