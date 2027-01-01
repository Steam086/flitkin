# Build and install

[简体中文](../zh-CN/installation.md)

Run commands from the repository root. Build only the target you need. Building and installing are separate steps.

For a release package, verify its SHA-256 against `SHA256SUMS` and skip the build. Extract your desktop package (macOS or Windows ZIP, Linux `.tar.gz`) into a **new empty directory**. From that directory, run `./scripts/macos/install.sh` on macOS, open the desktop executable in `dist` on Windows, or follow the [Linux installation steps](linux.md). On Android, install the verified release APK directly.

## Requirements

- Desktop builds use Bash and Go 1.27.5 or later. Make sure `go` is on your `PATH`. Building a macOS app also requires Xcode command-line tools, `swiftc` and `codesign` on a Mac.
- Android builds use JDK 17, Android SDK Platform 37 (`platforms;android-37.0`), Build Tools 37.0.0, OpenSSL and unzip. Set `JAVA_HOME` to the JDK and `ANDROID_HOME` to the SDK. The project includes the Gradle wrapper.
- The first build downloads dependencies. Run `./build.sh` without arguments to list the available targets.

## macOS

Local builds use ad hoc signing by default. macOS may then ask for permissions again after each upgrade. To reuse a signing identity, run `security find-identity -v -p codesigning` and set `FLITKIN_MAC_SIGN_IDENTITY` to the name or hash of a valid identity before building. If the selected identity is unavailable, signing fails.

Run the following commands from the repository root on Apple Silicon. `./build.sh darwin` always builds for `arm64`, even on Intel Macs. On Intel, use `./build.sh universal` for the build step.

```sh
./build.sh darwin &&
  codesign --verify --deep --strict dist/FlitKin.app
```

After verification, complete the [upgrade checks](#existing-mac-service) if you already have a managed service. Then install and open the app.

```sh
./scripts/macos/install.sh &&
  open "$HOME/Applications/FlitKin.app"
```

Run only the installed `~/Applications/FlitKin.app`, not `dist/FlitKin.app`. The installer registers a user login service. For the optional terminal command, run `./desktop/install-cli.sh` and put `~/.local/bin` on your PATH. Check with `./desktop/install-cli.sh --status`. Use `--uninstall` to remove the managed CLI link.

Check the signing status in the release notes. If Gatekeeper blocks the app only because it is not notarized, verify the source and checksum, then choose System Settings → Privacy & Security → Open Anyway within an hour of the launch attempt. Stop if macOS reports malware or damage.

## Windows and Linux

Unsigned releases may trigger SmartScreen. Only after verifying the source and checksum, choose More info → Run anyway if available. If policy blocks `install-cli.ps1`, use the portable executable in `dist` instead of disabling protection.

- [Windows](windows.md) covers portable executables and the PowerShell CLI installer.
- [Linux](linux.md) covers desktop and headless archives, user services, upgrades and removal.
- [Docker on Linux](docker.md) uses the headless archive and host networking. Bluetooth is optional.

## Android

Run `./build.sh android`. For a fresh install on Android 12 or later, copy `dist/FlitKin.apk` to your phone and open it with the system installer. Only approve installation from a source you trust. See the [Android guide](android.md).

New `local` builds store the development signer outside the checkout at `$XDG_CONFIG_HOME/flitkin-build/android-local` (default `~/.config/flitkin-build/android-local`). Back up `app.p12` and `sign.pass` together before moving or rebuilding.

If you already use a personal signing key, follow [Existing Android app](#existing-android-app) to build with that key. Use personal keys only with trusted source code. Never use a release key for local builds.

## Upgrades

Finish transfers, resolve pending offers, end pairing and playback, then close the window. On macOS, check the [running service](#existing-mac-service) first. Back up the [configuration directory](architecture.md) and signing material offline. After installation, check fingerprints, grants, transfers in both directions and reconnection after login.

The macOS and Linux installers verify the service PID, identity and idle state before stopping a managed service. If verification fails, the service keeps running. Check the installation and finish any pending activity before retrying.

### Existing Mac service

Before closing the GUI, run `~/Applications/FlitKin.app/Contents/MacOS/flitkinctl version`. If the running service does not list `prepare-update`, stop the upgrade. The installer needs the daemon to confirm it is idle and block new work until shutdown. Do not force it to quit.

Quit the GUI, leave the daemon running and follow the [macOS installation steps](#macos) to replace the whole app and restart the managed service. Do not replace individual executables or recreate the CLI link. The installer verifies the service path, the signatures of `com.flitkin.daemon` and `com.flitkin.desktop`, and the device fingerprint when the service is running. macOS may ask for permissions again.

If installation fails, check the rollback result and keep the private backup under `~/Library/Application Support/FlitKin Backups/`. Stop the service before manual recovery and preserve changes made since the backup.

### Existing Android app

To update `com.flitkin.bridge`, install over the existing app with the same signer. **Uninstalling or clearing data can lose pairings.** For a personal build, replace `/absolute/path/to/external-keys` with the directory outside the checkout containing the original `app.p12` and `sign.pass`.

```sh
FLITKIN_ANDROID_MODE=personal \
  FLITKIN_ANDROID_SIGNING_DIR="/absolute/path/to/external-keys" \
  ./build.sh android
```

Use `dist/personal/FlitKin.apk`. The APK signing key and device certificate have separate roles.
