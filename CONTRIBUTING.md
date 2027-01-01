# Contributing to FlitKin

[简体中文](CONTRIBUTING.zh-CN.md)

## Before changing code

Read the [development guide](docs/en/development.md) for setup and checks. Review [architecture](docs/en/architecture.md) for ownership and [the protocol](docs/en/protocol.md) before changing a connection or message. For desktop UI changes, follow the [interaction test requirements](docs/maintainers/ui-guidelines.md).

## Prepare a change

- Keep changes focused and include a regression test. Use temporary directories and fictional peers. Exercise both clients for protocol changes.
- Reserve code comments for constraints the code cannot express. Keep them brief and in English. Preserve tool directives and attributions.
- Update English and Simplified Chinese together. Give paired guides the same filename, heading structure and runnable examples. Keep language links reciprocal. Check both versions for meaning as well as structure.
- Run `python3 scripts/check-source.py` and `python3 scripts/check-docs.py`, then the relevant [local checks](docs/en/development.md#local-checks). Keep credentials, real identities, logs and build artifacts out of commits.

## Submit

Explain the user-visible change and how to reproduce it. List tested platforms, commands and any gaps. For discovery, power or installation changes, include real-device results and upgrade paths when available. Report [security issues](SECURITY.md) privately.
