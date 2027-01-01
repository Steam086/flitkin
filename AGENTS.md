# FlitKin maintainer guide

Before starting work, read `AGENTS.local.md` in the repository’s `.flitkin` directory if present. Keep host names, toolchain paths and machine-specific instructions in that Git-ignored file, not in this shared guide. Never put credentials in either file.

## Change guidelines

- When a task has unclear cross-client protocol or compatibility impact, permission boundaries, upgrade migration behavior, or desktop-vs-Android scope, state assumptions and tradeoffs before editing. Follow constraints already documented in [Architecture](docs/en/architecture.md) and [Protocol](docs/en/protocol.md) directly instead of guessing silently.
- Before writing any new code to support older versions, discuss the benefits and drawbacks with the user and obtain their explicit approval.
- Keep changes surgical: do not refactor, reformat, or rewrite unrelated adjacent code or comments, and clean up only orphans introduced by your own change. Report seemingly unused protocol constants, configuration directories, or compatibility paths instead of deleting or altering them unasked.
- Avoid unrequested features, configuration switches, or single-use abstractions (especially in desktop GUI/CLI and Android Compose screens), but never simplify away permission rechecks, Android SAF/mutable-document defenses, peer compatibility fallbacks, or desktop UI anti-flicker guarantees.
- For bug fixes, add a regression test that reproduces the failure before fixing it, then verify the relevant platform checks pass. Keep edits scoped to the request plus any required paired resources, regression tests, and bilingual documentation.
- Follow the [icon guidelines](docs/en/development.md#icons) when adding or using Android or desktop icons.

## Build and verification

- Run builds from the repository root. `./build.sh` lists targets. Use `./build.sh darwin` for macOS ARM64 or `./build.sh android` for Android. Build Linux, Windows, Intel Mac, or universal targets only when explicitly requested.
- Keep building, installing, and releasing separate. Do not replace an installed app, login service, CLI, device identity, or release key during testing. Use temporary identities for cross-client tests.
- Replace an installation only on explicit request and only on the specified devices. Use only this build’s `dist/` artifacts, restart affected running components and verify each runs the new build. Preserve unrelated components, configuration, device identity, keys and service ownership.
- Run `(cd desktop && go vet ./... && go test ./...)` for desktop checks, and add `go test -race` on affected packages for concurrency changes. Run `(cd android && ./gradlew testDebugUnitTest lintDebug)` for Android checks. For protocol changes, verify both clients as described in the [contributing guide](CONTRIBUTING.md).
- Before releasing, review [Upgrades](docs/en/installation.md#upgrades), the [release checklist](docs/maintainers/release.md), and the [security policy](SECURITY.md). Never commit build artifacts, diagnostic logs, real device identifiers, keys, or certificates. Use fictional data in tests.
- Keep English and Simplified Chinese guides and examples in sync, and run `python3 scripts/check-source.py` and `python3 scripts/check-docs.py` before committing.
- Keep source comments brief, in English, and limited to invariants the code cannot express. Avoid mixed-language prose or comments that restate implementation; preserve tool directives and third-party attributions.

## Android builds and upgrades

- Follow [Build and install](docs/en/installation.md#android) for local builds and the [release checklist](docs/maintainers/release.md) for public releases. Keep signing keys and passwords outside the checkout. Never use a release key for a local build.
- When building an [Android upgrade](docs/en/installation.md#existing-android-app), verify that the new APK has the same signer as the installed app. Stop if the original key is unavailable or verification fails. Do not generate a replacement key or suggest uninstalling the app.

## Android LAN troubleshooting

If Bluetooth discovery succeeds but LAN reconnection fails, or Android reports a missing IPv6 default route, follow [A device is missing or offline](docs/en/troubleshooting.md#a-device-is-missing-or-offline). Check Wi-Fi routes and IPv4 reachability before re-pairing or changing retries.

## Android test strings

- When interaction or layout tests locate controls by text, load actual resources such as `tr(R.string.access_history)` or `qty(R.plurals.folder_count, 2)`. Choose the resource matching the control's state rather than substituting another string that happens to match in one locale, and re-read resources after switching locales.
- When a test does not depend on text, locate controls by existing semantics, role, or state first, and add a `testTag` only if ambiguity remains. Do not use `testTag` in place of assertions on visible text or content descriptions.
- When verifying translations, formatting, locale fallbacks, or fixed copy, keep independent expected values instead of generating expectations with the code under test. Keep fictional device names, filenames, user inputs, and protocol fixtures inline in tests rather than in production resources.
- Multi-locale layout regression tests must specify locale, window width, and relevant font scale, use real UI copy, and assert wrapping, truncation, relative positioning, or action reachability rather than node existence alone.

## Desktop UI anti-flicker

Read [Desktop interaction and flicker tests](docs/maintainers/ui-guidelines.md) before changing, designing, or refactoring `desktop/internal/gui/`.

- Guard short IPC re-entry with `.Disabled(busy).DimDisabled(false)` to keep appearance unchanged; show a visible disabled state only for persistent business conditions. Avoid automatic dimming, gray-background flashes, coarse device-wide locks, and transient lock messages.
- Use optimistic updates, per-field serialized coalescing, and failure rollback for configuration toggles and radio selections. Guard against stale `poll()` snapshots reverting UI state with write generations and pending overrides. Preserve previous content and fixed geometry slots during background refreshes and switches.
- For asynchronous writes, state transitions, or background refreshes, add cross-frame flicker tests with a controllably delayed `taskRunner`. Verify state ordering across in-flight frames, stale snapshots, and rollbacks, and compare unrelated sibling regions with `bytes.Equal`. Running `ui.NewTester` with the default synchronous `fileTask` alone is insufficient for asynchronous interactions.
