# Security and privacy

[简体中文](SECURITY.zh-CN.md)

## Report privately

[Report a vulnerability privately on GitHub](https://github.com/Steam086/flitkin/security/advisories/new). If the form is unavailable or you use a fork or mirror without private reporting, ask the maintainer for a private contact without describing the issue publicly. Include the app and OS versions, affected operation, impact and steps to reproduce with disposable data.

Remove diagnostic logs, pairing invitations, QR codes, device addresses, personal paths, clipboard data, keys and signing files from public reports. Review screenshots as well.

## Choose a transfer method

- Compare verification codes on both screens before accepting a pairing. Use temporary pairing for guests. A trusted device can deliver files without approval for each batch.
- Use paired transfers or one-time encrypted transfers for sensitive files. Browser Quick Share uses cleartext HTTP. Observers may see the link, names and contents even when approval is enabled.
- Keep the source unchanged during Android sends. If a [file version check](docs/en/android.md#file-version-checks) fails, remaining transfers stop. Previously received files cannot be recalled. Verify the destination after a missing receipt.

## Limit access

Grant a dedicated subfolder for the shortest useful time. Review overlapping shares, remote access and clipboard directions separately. Revoke grants and remove a lost device on every remaining peer. Revocation cannot erase downloaded files or clipboard manager history.

Only allow the intended peers to reach TCP 27485 (pairing) and 27484 (data) over Tailscale. Do not forward them to the public Internet. Keep terminal QR codes private: they contain an address and a long-lived device fingerprint. A matching node name, a QR code or membership in the same tailnet does not grant trust. Leave background discovery off unless needed.

Keep local configuration, backups and the daemon socket private. Follow the [upgrade instructions](docs/en/installation.md#upgrades) before moving a device identity. Never publish a personal APK or an entire build directory.
