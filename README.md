<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="desktop/icons/FlitKin-Dark.svg" />
  <img src="desktop/icons/FlitKin.svg" width="112" height="112" alt="FlitKin logo" />
</picture>

# FlitKin · 互联桥

**Files, clipboards, and media — straight between your devices.**

Cross-platform file transfer, clipboard sync, remote folder browsing, and video playback for computers, Android devices, and headless Linux servers. Devices connect directly over your LAN or Tailscale network with mutual TLS 1.3 — no account, no cloud server.

**English** · [简体中文](README.zh-CN.md)

[![Desktop release](https://img.shields.io/github/v/release/Steam086/flitkin?filter=desktop-v%2A&label=desktop&style=flat-square&labelColor=1F2A2E&color=D4F26A)](../../releases?q=tag%3Adesktop-v+prerelease%3Afalse+draft%3Afalse)
[![Android release](https://img.shields.io/github/v/release/Steam086/flitkin?filter=android-v%2A&label=android&style=flat-square&labelColor=1F2A2E&color=D4F26A)](../../releases?q=tag%3Aandroid-v+prerelease%3Afalse+draft%3Afalse)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Windows%20%7C%20Linux%20%7C%20Android-D4F26A?style=flat-square&labelColor=1F2A2E)](#platform-support)
[![License](https://img.shields.io/badge/license-Apache%202.0-D4F26A?style=flat-square&labelColor=1F2A2E)](LICENSE)

**[Download](#downloads)** · **[Features](#why-flitkin)** · **[Screenshots](#screenshots)** · **[Documentation](#documentation)** · **[Contributing](#contributing)**

</div>

<!-- What's New: after the first public release, add up to three dated highlights here (newest first) and link the full changelog. -->

## Downloads

Desktop and Android ship as separate releases. Use the buttons below instead of GitHub's **Latest** release, which tracks the newest stable desktop release only.

<div align="center">

[![Download for desktop](https://img.shields.io/badge/Desktop-macOS%20%C2%B7%20Windows%20%C2%B7%20Linux-D4F26A?style=for-the-badge&labelColor=1F2A2E)](../../releases?q=tag%3Adesktop-v+prerelease%3Afalse+draft%3Afalse)
&nbsp;
[![Download for Android](https://img.shields.io/badge/Android-12%2B%20APK-D4F26A?style=for-the-badge&labelColor=1F2A2E)](../../releases?q=tag%3Aandroid-v+prerelease%3Afalse+draft%3Afalse)

[All releases](../../releases) · [Build from source](docs/en/installation.md) · [Docker](docs/en/docker.md)

</div>

Until the first packages are published, [build from source](docs/en/installation.md). Under **Assets** in a release, pick the file for your device:

| Platform | Release | File to download |
| --- | --- | --- |
| macOS | `desktop-v*` | Universal `.zip` (Apple Silicon and Intel) |
| Windows | `desktop-v*` | `.zip` for `amd64` or `arm64` |
| Linux desktop | `desktop-v*` | `.tar.gz` for `amd64` or `arm64` |
| Headless Linux / Docker | `desktop-v*` | `linux-headless` `.tar.gz` for `amd64` or `arm64` |
| Android | `android-v*` | `FlitKin-<version>-android.apk` (not `android-notices.zip`) |

Verify every download against `SHA256SUMS` from the same release. Installation steps for each platform are in [Quick start](#install).

## Screenshots

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/assets/devices-desktop.png" alt="FlitKin desktop window listing paired devices, with a file staging area and a clipboard bar" /><br />
      <sub>Paired devices, file staging, and the quick clipboard bar</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/assets/remote-folder-grid.png" alt="Remote shared folder shown as a grid of photo and video thumbnails" /><br />
      <sub>Remote shared folders with previews and direct video playback</sub>
    </td>
  </tr>
</table>

<table>
  <tr>
    <td width="33%" align="center">
      <img src="docs/assets/android-devices.jpg" alt="FlitKin on Android showing a Mac on the LAN and an Ubuntu server on Tailscale" /><br />
      <sub>Devices and recent transfers</sub>
    </td>
    <td width="33%" align="center">
      <img src="docs/assets/android-shared-folder.jpg" alt="Photos, videos, and documents in a read-only folder shared by a Mac" /><br />
      <sub>Shared folders and media previews</sub>
    </td>
    <td width="33%" align="center">
      <img src="docs/assets/android-send.jpg" alt="A photo and a ZIP archive ready to send to two computers" /><br />
      <sub>Sending to multiple devices</sub>
    </td>
  </tr>
</table>

<details>
<summary><b>More screenshots</b>: connection routes, folder permissions, transfer progress, and history</summary>
<br />

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/assets/clipboard-sync.png" alt="Device details showing LAN and Tailscale routes, trust level, and clipboard sync switches" /><br />
      <sub>LAN / Tailscale routes, trust level, and clipboard sync</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/assets/folder-permissions.png" alt="Folder sharing dialog with access levels, expiry options, and a Tailscale switch" /><br />
      <sub>Per-folder access levels, expiry timers, and Tailscale access</sub>
    </td>
  </tr>
</table>

<table>
  <tr>
    <td width="33%" align="center">
      <img src="docs/assets/android-transfer-progress.jpg" alt="Transfer progress for the second file on the first of two devices" /><br />
      <sub>Batch transfer progress</sub>
    </td>
    <td width="33%" align="center">
      <img src="docs/assets/android-clipboard-sync.jpg" alt="Separate controls for sharing and receiving clipboard text and images" /><br />
      <sub>Per-device clipboard permissions</sub>
    </td>
    <td width="33%" align="center">
      <img src="docs/assets/android-transfer-history.jpg" alt="Sent files grouped by date with filters for device and transfer direction" /><br />
      <sub>Transfer history and filters</sub>
    </td>
  </tr>
</table>

</details>

## Why FlitKin

- **Lightweight and native.** A ~5 MB Android APK built with Kotlin and Jetpack Compose, and a ~30 MB desktop suite with a pure Go native UI ([Mygo](https://github.com/egoist/mygo)) — no Electron, no embedded WebView. Closing the desktop window exits the GUI process and leaves only the small background daemon (`flitkind`) running.
- **No account, no cloud.** Devices pair directly, confirm a six-digit verification code, and then talk only over pinned mutual TLS 1.3 identities.
- **Files and clipboard, together.** Resumable transfers of up to 64 GiB, folder archiving, and drag-and-drop or Android share sheet sending. Clipboard text and images sync across macOS, Windows, Linux (Wayland), and Android with per-device rules.
- **Remote folders and media.** Share chosen folders per device, then browse, search by name, preview photos, and stream videos on demand without transcoding.
- **Trust on your terms.** **Temporary devices** expire after 24 hours and need approval for each batch. **Trusted devices** can receive automatically, with folder access, clipboard sync, and remote access granted separately and revocable at any time.
- **At home or away.** Discover devices on the LAN or with optional Bluetooth LE, pair by QR or code, and reach them across networks through your existing Tailscale network.
- **Built for servers and automation.** Run headless on Linux or in Docker with zero GUI dependencies, and script everything with the `flitkin` CLI and its structured `--json` output.

<details>
<summary><b>Full feature list</b></summary>
<br />

- **Reliable transfers:** Drag-and-drop or Android system share, clipboard screenshot paste, folder archiving, resumable transfers for eligible files of 8 MiB or more, and per-block file verification on Android.
- **Clipboard sync:** Per-device send and receive controls, shortcut-triggered direct offers (⌘⇧J / Ctrl+Shift+J), manual pull, and optional automatic text copy. Shared items expire automatically and stay out of logs and history. Linux sync requires a Wayland compositor with data control support.
- **Find and forward files:** Search folders you select and transfer history by name. Adding a local folder doesn’t share it. Desktop search includes online trusted devices’ readable shares by default; on Android, choose trusted devices to include their shares. Review files from history before sending them to one or more devices. See the [desktop](docs/en/desktop.md#local-folders-and-search) and [Android](docs/en/android.md#find-files-on-this-device) guides.
- **Shared folders and direct media:** Grant dedicated folders per peer with `read`, `add`, or `drop` access and expiration timers (`10m`, `1h`, `24h`, `forever`). Remote search indexes and media buffers stay strictly bounded.
- **Flexible pairing and discovery:** Find devices via LAN or optional Bluetooth LE **Nearby devices**, QR code, or manual pairing code, with separate **Temporary** and **Trusted** trust levels.
- **Remote access via Tailscale:** Pair two computers or connect Android to a computer without a shared LAN. For an existing trusted pair, enable automatic routing on both sides. Remote receiving and folder access have separate permissions.
- **Unpaired quick share:** Send once via encrypted direct pickup between FlitKin apps, or serve a temporary LAN browser download (cleartext HTTP; non-sensitive files only).
- **CLI and agent automation:** Operate transfers, grants, diagnostics, and remote folders from the `flitkin` CLI, with a [CLI agent skill](.agents/skills/flitkin-cli/SKILL.md) that can load automatically for explicit requests.

</details>

## Platform support

| Platform | Requirements | Clipboard | Media playback | Bluetooth / Tailscale |
| --- | --- | --- | --- | --- |
| **macOS** | macOS 13+ · `arm64`, `amd64` | Two-way sync and manual | In-app (AVFoundation) or external | ✓ / ✓ |
| **Windows** | Windows 10/11 · `amd64`, `arm64` | Two-way sync and manual | In-app (Media Foundation) or external | ✓ (1703+) / ✓ |
| **Linux desktop** | `amd64`, `arm64` | [Two-way sync and manual (Wayland)](docs/en/linux.md#clipboard-sync) | In-app (GStreamer), mpv, or VLC | ✓ (BlueZ) / ✓ |
| **Headless Linux / Docker** | `amd64`, `arm64` | Not supported | Serves media to peers | ✓ (BlueZ / proxy) / ✓ |
| **Android** | Android 12+ (API 31+) | Auto-receive, manual send | Photo preview; built-in or external video player | ✓ / ✓ (to computers) |

Every platform supports file transfer and shared folders, and all of them interoperate over the same mutual TLS 1.3 protocol. Desktop builds bundle the GUI, the `flitkind` daemon, and the CLI: single-architecture suites stay around 30 MB unpacked (the Windows ZIP is ~14 MB). Headless Linux and Docker deployments omit GUI dependencies completely. Android runs its foreground service only while receiving is enabled.

> [!NOTE]
> **Android clipboard sync.** Android privacy rules prevent FlitKin from reading the phone clipboard in the background.
>
> - **Computer → phone:** Shared items arrive automatically, with optional automatic copy for short text.
> - **Phone → computer:** Send explicitly via the **Send clipboard** notification action, the Android share sheet, Home screen shortcuts, or in-app controls (or publish from the quick send preview so a computer can pull it).

## Quick start

### Install

Current versions: desktop **6.3.0** and Android **5.2.0** (retaining pre-release internal numbering). Extract desktop release archives into a new empty directory; run source build commands from the repository root.

| Platform | Guide | Install from release (or build from source) |
| --- | --- | --- |
| macOS | [Desktop](docs/en/desktop.md) | Extract the ZIP into a new empty directory, run `./scripts/macos/install.sh`, then open `~/Applications/FlitKin.app` ([from source](docs/en/installation.md#macos)) |
| Windows | [Portable app and CLI](docs/en/windows.md) | Extract the ZIP into a new empty directory and open `dist/flitkin-windows-<arch>.exe` (source: `./build.sh windows`) |
| Linux | [User installation](docs/en/linux.md) | Extract the `.tar.gz` into a new empty directory and run `./install.sh` (source: `./build.sh linux` or `./build.sh linux-headless`) |
| Docker on Linux | [Headless deployment and optional Bluetooth](docs/en/docker.md) | Clone the repository (for `docker/`), copy the headless archive into `dist/`, and run `docker compose up -d --build` (no prebuilt registry image yet) |
| Android 12+ | [Phone and tablet](docs/en/android.md) | Install the verified release `.apk` (source: `./build.sh android`) |

**Upgrading?** [Preserve your identity and signing key](docs/en/installation.md#upgrades) before replacing anything. A build alone leaves the installed service running.

### First transfer

With both apps installed and on the same Wi-Fi network, try sending a photo:

1. **Pair:** Open **Nearby devices** on both sides, or choose **QR / pairing code** on the computer and tap **More ways to pair → Scan** on Android.
2. **Verify:** Compare the six-digit verification codes on both screens before confirming. Choose **Temporary device** for occasional transfers, or **Trusted device** to allow automatic receiving and optional permissions.
3. **Send:** Share a photo from your Android gallery with FlitKin, pick the computer, and approve the request if prompted. To [send files back from your computer](docs/en/desktop.md), drop them in the file area to review first; dropping regular files on an online device card may **send immediately**.

**Away from home?** On the same Tailscale network, open **Add device → Tailscale** on the computer or run `flitkin pair --tailscale --qr` on a [headless Linux server](docs/en/linux.md). Join from another computer or scan in [FlitKin for Android](docs/en/android.md). Check both codes before granting long-term trust.

### Command line

Manage the background daemon, pair headless machines, send files, or grant temporary folder access from any shell. Linux `install.sh` installs the `flitkin` command automatically; on macOS and Windows, install it from the extracted release archive or source checkout with the platform CLI script:

```sh
flitkin status
flitkin pair --nearby
flitkin send phone ./report.pdf
flitkin folder grant phone ~/results --name Results --access read --ttl 1h
```

See the [CLI reference](docs/en/cli.md) for JSON output, remote folder operations, background jobs, and exit codes.

## Security and privacy

- Always compare the six-digit verification code on both screens before confirming a pairing; use **Temporary device** for guests or occasional transfers.
- Shared folders, clipboard sync, and Tailscale remote access require separate grants and can be paused or revoked at any time.
- Browser Quick Share uses **cleartext HTTP** and exposes links, names, and contents on the network — use it only for non-sensitive files on trusted networks.
- The macOS app uses `com.flitkin.desktop`, its login item uses `com.flitkin.daemon`, and the Android package is `com.flitkin.bridge`.
- Read the [security policy](SECURITY.md) or [report a vulnerability privately](../../security/advisories/new).

## Roadmap

- **Rust-powered performance** — Work is underway to accelerate directory scanning, file search, archive creation, thumbnail generation, and media processing with Rust, particularly for large file collections and resource-constrained servers.

## Documentation

- **Install and use:** [Installation](docs/en/installation.md) · [Desktop](docs/en/desktop.md) · [Windows](docs/en/windows.md) · [Linux](docs/en/linux.md) · [Docker](docs/en/docker.md) · [Android](docs/en/android.md)
- **CLI and support:** [Command line](docs/en/cli.md) · [CLI agent skill](.agents/skills/flitkin-cli/SKILL.md) · [Troubleshooting](docs/en/troubleshooting.md) · [Security and privacy](SECURITY.md)
- **Under the hood:** [Architecture](docs/en/architecture.md) · [Protocol](docs/en/protocol.md) · [Development](docs/en/development.md) · [Releases and CI](docs/en/releases.md) · [Changelog](CHANGELOG.md)

## Contributing

FlitKin started as a tool I built for my own daily cross-device workflow. My devices mostly run macOS, Android, and Fedora Linux, so those platforms get the most hands-on use and testing. CI runs across platforms, but it cannot cover every device and OS — feedback from Windows users, other Linux distributions, and different Android brands is especially welcome.

- **Report a problem or suggest an idea:** [open an issue](../../issues).
- **Send a change:** read the [contributing guide](CONTRIBUTING.md) for build, test, and cross-client requirements.
- **Report a vulnerability:** use [private reporting](../../security/advisories/new) instead of a public issue.

Thank you to everyone helping make FlitKin better!

## License

FlitKin is licensed under the [Apache License, Version 2.0](LICENSE). Third-party components retain their own terms; see [NOTICE](NOTICE).

The Android robot is reproduced or modified from work created and shared by [Google](https://developer.android.com/distribute/marketing-tools/brand-guidelines) and used according to terms described in the [Creative Commons 3.0 Attribution License](https://creativecommons.org/licenses/by/3.0/). The Linux device icon is a redrawing of [Tux](https://www.kernel.org/faq.html), created by Larry Ewing using GIMP.
