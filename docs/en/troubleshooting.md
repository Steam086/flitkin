# Troubleshooting

[简体中文](../zh-CN/troubleshooting.md)

## Reporting a problem

Export diagnostics from settings on each affected device soon after reproducing the problem. Rotation may leave less than seven days of history. The file contains timing, system information, activity and size ranges. Keep it private. In particular, **do not paste terminal output**: `flitkin diagnose` can show addresses and fingerprints, and pairing output can contain a code or QR image.

For a public issue, describe the operation, expected behavior, actual result and app versions. With a source checkout and Python 3.8 or newer, you can produce a short summary locally. Review it before posting. The script groups selected failure codes and does not copy arbitrary text, timestamps or identifiers. An empty table does not rule out a failure.

```sh
python3 scripts/diagnostic-summary.py FlitKin-Diagnostics-example.jsonl
```

For details on individual events, see [Private log fields and analysis](#private-log-fields-and-analysis).

## The command cannot reach the daemon

Run both commands as the same user who opened the desktop app. Keep the output private.

```sh
flitkin version
flitkin status
```

If you see `DAEMON_UNAVAILABLE`, open the app or check the [Linux user service](linux.md). For `UNSUPPORTED_CAPABILITY`, update the CLI and daemon together after transfers finish. On Windows, verify the matching binaries are in the [same directory](windows.md). Never expose the control socket to the network.

## A device is missing or offline

1. Turn on FlitKin on both devices. Unlock the phone. Verify that the Wi-Fi network allows clients to reach each other. Guest networks may block discovery or direct connections. Try a private hotspot.
2. For a new pairing, try the QR code if nearby discovery fails. For a paired computer, keep its background service running and tap **Reconnect** under **Devices** on Android. Wait about 15 seconds. If needed, use `flitkin reconnect phone` on the computer (replace `phone` with the device name). This requests a retry; it does not confirm success. Bluetooth can help find a new address on macOS, [Windows](windows.md#optional-bluetooth-discovery) and [Linux](linux.md#optional-bluetooth-discovery). Transfers still need a network connection.
3. Check the active route in connection diagnostics. Replace `phone` below with a verified device name, alias or fingerprint prefix. Use the last command only for a configured Tailscale route.

```sh
flitkin devices
flitkin ping phone
flitkin diagnose phone
flitkin diagnose phone --tailscale
```

If **Connection** on the computer says the phone responded over Bluetooth but the LAN connection failed, find the computer on the phone and tap **⋮ → Connection help**. The Bluetooth response confirms that the phone received the reconnect request. It doesn’t tell the computer whether the phone has a usable route.

If the connection times out, check whether the computer has IPv6 addresses on several `/64` subnets. One subnet may reach the phone while another cannot. The desktop app tries different eligible subnets before trying more addresses on the same subnet. It prefers the last verified local address for that phone endpoint while the address is still available. You don’t need to pair again.

In Android diagnostics, `udp_pair_select` means Android could not select the Wi-Fi network for a nearby pairing query. FlitKin still tries to bind to the local address. Check for a subsequent `udp_pair_bind`, `udp_pair_send` or `udp_pair_receive` failure. A selection warning alone does not tell you whether the query went out. Bluetooth and mDNS discovery run independently.

If Android shows **VPN may interfere**, find the computer on your phone and tap **⋮ → Connection help**. In the VPN or proxy app, turn on **Allow apps to bypass VPN** or exclude FlitKin from the proxy in its per-app settings. The first option lets other apps choose a network outside the VPN too. Don’t exclude FlitKin from Tailscale if you use it for remote access. FlitKin retries when the network changes. If the LAN works, leave your settings as they are.

If Android shows **No default IPv6 route** under the computer’s name, open **⋮ → Connection help** or check **Settings → Connection → Network information**. The phone still has an IPv6 address, but it may have no way to reach another subnet. FlitKin keeps trying IPv4, local IPv6 and destinations with a specific route. It retries when the route returns. If the problem persists, turn the phone’s Wi-Fi off and back on, or try a private hotspot. You don’t need to pair again.

If this repeats, ask the network administrator to check IPv6 router advertisements and router lifetimes, and whether Wi-Fi clients can reach each other. In Android diagnostics, look for `ipv6_no_default_route` and `ipv6_route_restored`. `Stage` identifies the check that detected the change, not its cause. Compare the times with Wi-Fi and VPN events before attributing the failure to either.

For a sleeping phone, review [background receiving](android.md) and system background restrictions. An offline device cannot be started remotely. If a fingerprint unexpectedly changes, stop and verify the identity directly on both devices.

## Tailscale pairs but cannot transfer

1. Check that both devices are signed in and reachable on Tailscale. A node key expiry is separate from FlitKin trust. If local status reports expiry within seven days, plan to reauthenticate that node, especially on an unattended server.
2. TCP 27485 is for discovery and pairing only. Allow the intended connection over **TCP 27484** in Tailscale policy and the host firewall. Do not open either port to the Internet. Keep the pairing and retry the data check.
3. For trusted computers, choose **Automatic** at both ends and reconnect. A verified LAN route taking priority is normal. If the desktop CLI cannot list nodes, try a Tailscale IP. Stop on an identity mismatch and compare fingerprints directly. Do not replace trust just because a name matches.
4. For an on-demand Android connection, test from the phone. Check that the VPN includes FlitKin and that mobile data is allowed if needed. Remote receiving is only needed for incoming remote connections. On a server that disappears after SSH logout, check [systemd linger](linux.md).

## Two computers cannot see each other in Nearby devices

Start **Nearby devices** on both computers at the same time. Computers use mDNS and IPv4 UDP broadcasts on the LAN, and the macOS, Windows and Linux desktop apps (as well as `flitkin pair join --nearby` on Windows and Linux) also scan for invitations over Bluetooth. The Bluetooth broadcast status describes the local advertisement only. If just one computer finds the other, initiate pairing from the one that found its peer.

On one computer, open **Devices → Add device**. Leave the invitation open or click **Copy pairing details**. Once copied, you can return to **Devices** to see the time remaining. On the other, choose **Add device → Enter pairing code** and enter the LAN address, port and six-digit pairing code shown on the first computer. Only one side needs to enter the code. Accept only if the new verification codes match on both screens. If the direct connection also fails, check the selected network adapter, local network permissions and firewall, or try connecting both computers to the same hotspot that allows devices to reach each other.

## The device certificate is not yet valid during pairing

Check the date, time and time zone on both devices, especially after switching operating systems on a dual-boot computer. Turn on automatic time and sync both clocks. If the clocks are correct, wait until the time shown on the phone, then generate a new invitation on the computer. Switching between IPv4 and IPv6 or refreshing the invitation leaves the certificate start time unchanged.

New desktop certificates become valid 24 hours before creation to allow for clock corrections after first startup. Upgrades keep the existing certificate and pairings. Never delete `identity.pem` or set the clock ahead to bypass the check.

## A transfer stopped or its result is unclear

- Inspect history and the destination first. A missing receipt can follow a completed save. For a detached job, [query the same job ID](cli.md). Retry only unfinished items.
- Check available space, write access and any system prompt to access Downloads. Choose a writable inbox and retry after resolving the problem. Recheck a changed source file before sending.
- If Android cannot read a shared item, download a stable local copy and select it again. If a [file version check](android.md#file-version-checks) stops a batch, check which devices already received it before resending.

## Access to a folder or clipboard was denied

Verify trust on both sides, the grant direction, expiry, network route and the Android foreground policy. Refresh a stale directory listing. Upload-only folders do not support browsing. Clipboard sending, receiving and automatic replacement have separate settings.

When sending from Android to the computer’s clipboard, check the computer’s connection preference for this phone. If it’s **LAN only**, join the same LAN and wait for the devices to connect before sending. Choosing **Auto (prefer LAN)** on the phone does not change the computer’s setting. If the secure Tailscale connection fails, also verify pairing.

In **Auto** mode, if Tailscale fails to connect before the phone submits the write request, the phone waits up to two seconds for a LAN connection to the same computer. Once the phone submits the request, it won’t resend it automatically. If confirmation is missing, check the computer’s clipboard first.

## Installation or upgrade failed

Keep the existing installation and backup. On Android, check the APK signer before attempting an in-place upgrade. On macOS, check the installer rollback message. See [Upgrade instructions](installation.md) before resetting a device.

When reporting a problem, include versions, platform, expected behavior and steps using fictional files. Remove personal paths, addresses, device IDs, pairing data and clipboard contents. Report [security concerns](../../SECURITY.md) privately.

## Private log fields and analysis

For private investigation, check `diagnostics.health` first. `partial` means the file is usable but may have gaps. `CheckpointFailed` means the desktop app could not confirm that the daemon had finished writing. `QueueDropped` and `WriteFailures` count lost records; `RateLimited` counts intentionally suppressed repeats. `CoverageHours` is the age of the oldest exported record, not a guarantee of continuous coverage.

In private desktop exports, `peer.environment` records `PeerOS` (`android`, `macos`, `windows`, `linux` or `unknown`) when the service first uses a peer for a connection, transfer or diagnostic check, then only when the platform becomes known or changes. Match `Role`, `Session` and `PeerRef` to the transfer. This event does not include a name, alias, address or fingerprint. The public summary omits it.

Match `Role`, `Session` and `Task` within one process. Use `Seq` to order events within a session. `PeerRef` is temporary and cannot identify the same device across sessions. `Trace` links supported desktop requests to the daemon, not to other devices. A failed receipt after `Published=true` does not mean the file was lost. Check the destination before retrying.

With a source checkout, run the first command below from the repository root to group repeated events in the last 10 minutes of the export. **Keep this output private.** It includes timestamps and temporary identifiers. The window ends at the latest valid record in the file, before applying filters. Use `--end` with `Z` or a UTC offset to investigate an earlier incident and `--minutes` to change the duration. The start is excluded and the end is included.

```sh
python3 scripts/diagnostic-analyze.py FlitKin-Diagnostics-example.jsonl
python3 scripts/diagnostic-analyze.py FlitKin-Diagnostics-example.jsonl --minutes 5 --end 2026-01-01T20:02:00+08:00 --event stream.session --timeline
python3 scripts/diagnostic-analyze.py FlitKin-Diagnostics-example.jsonl --role android --session 12 --peer-ref 2 --task 5 --timeline
```

Use `--timeline` to see individual records and elapsed times. Combine `--peer-ref` or `--task` with `--role` and `--session` using values from the same export. `Matched` counts records after filtering. `Skipped` counts unreadable, unsupported or oversized records in the whole file.
