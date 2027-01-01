# GitHub Actions and releases

[简体中文](../zh-CN/releases.md)

## Check a change

[Checks](../../.github/workflows/checks.yml) runs when a pull request is opened, reopened or updated with new commits. Branch pushes, including merges to `main`, do not trigger a separate run. Open a draft PR or run Checks manually to test before review.

New commits cancel unfinished automatic checks on the same PR. Manual runs and reruns continue independently. Release tags run Checks through the release workflow. Other tags trigger Checks directly.

The `documentation` job checks source paths, bilingual guides, packaging and installation on every run. For PRs it compares the entire proposed merge with the target branch. A move counts at both paths.

- Changes limited to Markdown at the repository root or under `docs/` and PNG or JPG files under `docs/assets/` need only the basic checks.
- Changes under `android/` or `desktop/` run that client's checks and the [cross-client tests](development.md#cross-client-tests). Accompanying documentation does not expand the scope.
- Changes to both clients or any other path run all checks. An empty or unavailable diff, a manual run or a tag build also runs all checks.

The `desktop` and `secondary` matrices run Go vet and tests on both architectures of Linux, Windows and macOS. Each runner executes the packaged CLI with a temporary home. Linux also tests headless operation and video covers. macOS tests Apple Silicon and Universal builds, signing, installation and rollback. The `macos-race` and `linux-integration` jobs run alongside packaging. Only `secondary-smoke` waits for the desktop packages.

CI artifacts are retained for seven days, except for `ci-android-mapping-encrypted`, which is retained for 30 days. Checks produces an ad hoc signed Mac app, unsigned Windows executables and an unsigned Android APK. Do not publish these test downloads directly. For Linux, the release workflow uses the tested archives from `ci-linux` in the same run without repackaging them.

To run the packaging tests locally, use Python 3.12 or later from the repository root.

```sh
python3 -B -m unittest discover -s scripts/tests
```

Android runs unsigned APK assembly, disposable signing tests and package verification in `android`, unit tests in `android-tests` and lint in `android-lint`. The `android-interop` job exercises both clients. APK assembly disables the Gradle build cache to keep R8 mappings out of shared task outputs. Signing requires all checks to pass.

In the `main` branch ruleset, require pull requests and block force pushes and deletion. Select `required` as the status check for this workflow. It verifies that every selected job succeeded, including the basic checks. Once it appears on a PR, remove the individual job requirements so omitted matrix jobs cannot block merging. Enable **Require branches to be up to date before merging** so each PR passes checks against the latest `main`.

In a separate tag ruleset, restrict creation, updates and deletion of `desktop-v*` and `android-v*`. Allow only release maintainers to bypass it.

## Configure release environments

Before pushing a release tag, restrict tag creation, updates and deletion to maintainers, protect the default branch and configure [GitHub environments](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments). Allow only the listed tag patterns. Require review where supported. Keep secrets at environment scope. Never store keys in repository files, variables or ordinary CI. Use single-line Base64 for binary secrets.

Set the `SIGNING_MODE` variable separately in `release-macos` and `release-windows`. For free distribution, use `adhoc` on macOS (keep the CI signature without notarization) and `unsigned` on Windows. These modes need no desktop credentials. For Developer ID or Microsoft signing, select `developer-id` or `azure` respectively and supply that platform’s settings below. You can choose the signing mode independently for each platform. Missing or invalid modes and signing failures stop the release without fallback. Check the signing status in the draft.

| Environment | Allowed tags | Secrets | Variables |
| --- | --- | --- | --- |
| `release-macos` | `desktop-v*` | `MAC_P12_BASE64`, `MAC_P12_PASSWORD`, `APPLE_API_KEY_BASE64` | `SIGNING_MODE`<br>Only for `developer-id`<br>`FLITKIN_MAC_SIGN_IDENTITY`, `APPLE_API_KEY_ID`, `APPLE_API_ISSUER` |
| `release-windows` | `desktop-v*` | None | `SIGNING_MODE`<br>Only for `azure`<br>`AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, `AZURE_SUBSCRIPTION_ID`, `SIGNING_ENDPOINT`, `SIGNING_ACCOUNT`, `SIGNING_PROFILE` |
| `release-android` | `android-v*` | `ANDROID_P12_BASE64`, `ANDROID_SIGN_PASSWORD` | `FLITKIN_SIGNER_SHA256` |
| `release` | `desktop-v*`, `android-v*` | None | None |

- macOS needs a Developer ID Application certificate and private key in PKCS#12, its password, the full signing identity and an App Store Connect team API key in P8 format with its key ID and issuer UUID. The job signs nested code with the hardened runtime, applies the Apple Events entitlement to the main app, submits for notarization, staples the ticket and verifies Gatekeeper acceptance.
- Windows uses [Microsoft Artifact Signing with OIDC](https://github.com/Azure/artifact-signing-action/blob/main/docs/OIDC.md). Bind the Azure federated credential to `repo:OWNER/REPO:environment:release-windows` and grant the signing identity the certificate profile signer role on a public trust profile. Supply its regional endpoint, account and profile names. Check all six executables and `desktop/install-cli.ps1` for valid timestamped signatures.
- Before the first public Android release, create a dedicated signing key outside the checkout. Never reuse a personal or development key. Back up `app.p12` and `sign.pass` offline and record the certificate SHA-256 fingerprint as 64 lowercase hex characters. Use the same release key for all public updates. Increase `versionCode` before shipping an update. The workflow checks the application ID, versions and signer. Android tag builds embed the 12-character commit revision.
- Allow the draft job to use `contents: write`. Only the Windows signing job needs `id-token: write`. Signing jobs consume artifacts from the same run after all checks pass. Missing credentials stop the release.

### Keep Android R8 mappings private

Before the first Android release, install [age](https://github.com/FiloSottile/age) on a trusted machine. In a private directory outside the checkout, create a dedicated identity once and back it up offline. Do not reuse the APK signing key.

```sh
umask 077
age-keygen -o r8-identity.key
age-keygen -y r8-identity.key
```

Set the **repository Actions variable** `ANDROID_MAPPING_RECIPIENT` to the single `age1…` public key printed by the last command. Checks runs before `release-android` and cannot use its environment variables. Never upload `r8-identity.key` to GitHub. Keep old identities for older archives.

Only `android-v*` tag builds compress and encrypt `mapping.txt` from the same build as the unsigned APK. A missing or invalid recipient, missing or empty mapping, or encryption failure blocks signing. Only `mapping.txt.gz.age` is uploaded as `ci-android-mapping-encrypted`. In a public repository, others can download the ciphertext for 30 days. Neither file is a release asset.

Before publishing the draft, download and extract that artifact from the exact release run into a new private directory. Decrypt it there with the matching identity:

```sh
umask 077
age -d -i /absolute/path/to/r8-identity.key -o mapping.txt.gz mapping.txt.gz.age &&
  gzip -d mapping.txt.gz && test -s mapping.txt
```

Stop if recovery fails. A valid public key alone does not prove you have the matching private key. Archive the mapping privately with `versionCode`, the full commit SHA and the APK checksum. Do not substitute a rebuild.

## Draft and review

[Release](../../.github/workflows/release.yml) accepts a tag on a commit in the default branch history. Desktop and Android ship independently. Match `desktop-v6.3.0` to the desktop API and both plist versions, or `android-v5.2.0` to the Android version name. Use the actual version for the release. Pushing a matching tag starts the workflow. To run it manually for an existing tag, use an authenticated GitHub CLI in the repository.

```sh
gh workflow run release.yml --ref desktop-v6.3.0
gh workflow run release.yml --ref android-v5.2.0
```

The workflow creates a draft with `SHA256SUMS` and generated notes. Desktop includes a Universal Mac ZIP, two Windows ZIPs and four Linux archives covering desktop and headless on both architectures. Android includes the signed APK and a notices ZIP. An existing release is never overwritten. Inspect any incomplete draft before retrying.

Download all assets to a clean directory and verify them with `sha256sum -c SHA256SUMS` on Linux or `shasum -a 256 -c SHA256SUMS` on macOS. Complete the [release checklist](../maintainers/release.md), test upgrades and rollback, and add the tested versions, platforms and peer capabilities to the draft. Publish manually after review.

Select **Set as the latest release** only for the newest stable desktop release. Drafts and READMEs link to stable desktop releases, stable Android releases and all releases. The first two links filter by tag prefix and exclude drafts and prereleases. Verify Latest and all three download links after publication.
