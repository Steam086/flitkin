# Release checklist

Desktop and Android use independent versions. Record the tested platform, architecture, versions and supported peer capabilities in the release notes. Keep signing material outside the checkout and unavailable to pull requests.

Follow [GitHub Actions and releases](../en/releases.md) ([简体中文](../zh-CN/releases.md)) to configure signing environments, check version tags and prepare release drafts.

## Before opening the repository

- [ ] In the checkout intended for publication, review `git log --all --format=fuller`, branches and tags. Confirm that both author and committer use names and email addresses intended for publication. For a single-commit launch, check `git rev-list --count HEAD` returns `1`. Push only reviewed refs, not a mirror.
- [ ] Run both [repository checks](../en/development.md#local-checks), `gitleaks git --redact --log-opts="--all" .` and `gitleaks dir --redact .` locally. Review personal paths, emails, addresses, hostnames, screenshots, logs and artifacts separately. Keep findings private. Revoke exposed credentials before publishing.
- [ ] Confirm the public copyright holder and year in [NOTICE](../../NOTICE). Verify icon, drawable, SVG and build tool provenance. Compare `go list -m all` in `desktop/` and `./gradlew dependencies --configuration releaseRuntimeClasspath` in `android/` with the shipped notices. Refresh [Go licenses](../../third_party/go-licenses.txt) and [Android runtime notices](../../third_party/android-runtime.txt) if needed. Include [Apache-2.0](../../LICENSE) and NOTICE in distributions.
- [ ] Run hosted CI on a private staging repository. Verify that documentation-only and single-client PRs run the expected jobs and that a failed test fails `required`. In **Settings → Rules → Rulesets**, protect `main` by requiring pull requests and the [`required` check](../en/releases.md#check-a-change). Enable **Require branches to be up to date before merging** and block force pushes and deletion.
- [ ] Activate a tag ruleset for `desktop-v*` and `android-v*`. Restrict creation, updates and deletion. Limit bypass to release maintainers. Check release environment tag filters and approvals separately.
- [ ] Once public, enable private vulnerability reporting. Follow the security policy link on GitHub’s **New issue** page. Confirm that both [English](../../SECURITY.md) and [Chinese](../../SECURITY.zh-CN.md) policies lead to the repository’s private reporting form. Test without submitting a report.
- [ ] Open a draft PR from the public default branch’s template. Click the local checks, contribution and security links in the rendered description. Confirm required checks run before accepting contributions.

## Before shipping binaries

- Verify [Android file version checks](../en/android.md#file-version-checks) with real document providers. Test same-size edits between recipients and during reads, one-shot transfers, retries and tray cleanup. Only the original bytes may be confirmed. Keep earlier receipts and stop the remaining sends if verification fails.
- Review lint and run [both cross-client tests](../en/development.md#cross-client-tests). On real devices test upgrades, fingerprints, grants, bidirectional transfers, missed receipts, temporary file cleanup, notifications and wake recovery.
- Use the [upgrade instructions](../en/installation.md#upgrades) on test installations. Test rollback before retiring a previous installation.
- Verify the packaged installation guide and CLI links offline, then launch and test each advertised target. Include checksums for the individual reviewed files. Never upload a whole build directory.

## Publish and verify downloads

- Check both READMEs against the actual tags and asset names. For each first release, copy the matching bilingual section from [CHANGELOG.md](../../CHANGELOG.md) into the draft. Keep the download links and internal numbering explanation. Reconcile the signing text with the actual packages: macOS `adhoc` and Windows `unsigned` are planned for Desktop 6.3.0. For Android, include the verified APK signer’s SHA-256 fingerprint separately from the file checksum.
- Record the tested desktop and Android versions in the notes. Check that the desktop and Android links in both READMEs and the draft return only published stable releases with the corresponding tag prefix. Verify the all-releases link as well.
- Select **Set as the latest release** only for the newest stable desktop version. After publishing, verify `/releases/latest` and all three download links while signed out.

## Identity stability

- Keep `com.flitkin.bridge`, the [persisted Android components](../../android/src/main/kotlin/com/flitkin/bridge/Components.kt), the Android Keystore alias (`FlitKinPhoneTLS`) and macOS bundle and signing identifiers (`com.flitkin.desktop`, `com.flitkin.daemon`) stable across releases.
- Check both clients against the [protocol guide](../en/protocol.md) with temporary identities.
- After `./gradlew assembleRelease` in `android/`, run `./android/tests/local-signing.sh` at the repository root with the JDK and SDK configured. It tests signer reuse and refusal paths in a temporary home.

## Signing

**Desktop.** Check both `SIGNING_MODE` values against the draft. Download the ZIPs on clean machines and test installation and first launch with Gatekeeper and SmartScreen enabled. Record any prompts. For `adhoc`, verify the Mac app’s ad hoc signature; for `developer-id`, verify Developer ID, notarization and stapling. For `unsigned`, confirm all six Windows executables and `install-cli.ps1` are unsigned; for `azure`, verify their timestamped signatures and the OIDC binding to the current repository.

**Android.** Verify that the public release signer is distinct from personal and development signers. Confirm the offline backup before the first release and reuse the same release key for updates. Increase the version code. Use `FLITKIN_ANDROID_MODE=release` and an absolute `FLITKIN_ANDROID_SIGNING_DIR` outside the checkout holding the provisioned `app.p12` and `sign.pass`. Set `FLITKIN_SIGNER_SHA256` to the expected signer fingerprint in 64 lowercase hexadecimal characters from the trusted signing record.

Before tagging, verify the repository variable `ANDROID_MAPPING_RECIPIENT` against the offline age identity. Before publishing, [recover the R8 mapping](../en/releases.md#keep-android-r8-mappings-private) from `ci-android-mapping-encrypted` in the same run that produced the APK. Stop if recovery fails. Archive `mapping.txt` privately with the version code, full source revision and APK checksum. Do not include mappings in APKs, release assets or diagnostic exports.

Run `./build.sh android` in a trusted environment. Verify `dist/release/FlitKin.apk` using `apksigner verify --print-certs`. Keep local development keys, personal upgrades and unsigned CI artifacts out of releases.
