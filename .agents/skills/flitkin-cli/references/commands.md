# FlitKin CLI command reference

Substitute the resolved executable and actual quoted arguments for examples. Each line stands alone. Use `--json` (implies `--non-interactive`): one `schema_version: 1` object, including on errors. Exit 0 can mean preview or submission only. Exit 2 means invalid arguments (read `hint`); 1 means operational failure (read `error.code`). For syntax use `flitkin --help`, `flitkin send --help` or `flitkin help pair`. `--lang en` or `--lang zh-CN` changes messages, not field names.

## Local checks and device management

Use these for requested checks, not as send prerequisites:

```sh
flitkin version --json
flitkin status --json
flitkin devices --json --online --type computer --os linux
flitkin alias list --json
```

`version` works without the daemon; a reachable daemon adds `daemon_version`, `ipc_version` and `capabilities`. `status` includes device count, inbox, current `job_id`, clipboard availability and, when supported, `tail_available` (local interface only). On `DAEMON_UNAVAILABLE` or `UNSUPPORTED_CAPABILITY`, report the missing service or capability.

`devices` filters intersect. `--online` includes standby peers; `connection_state: on_demand` is not proof of reachability. `os` is `android`, `macos`, `windows`, `linux` or `unknown`; `device_type` is `mobile`, `computer` or `unknown`. Trust (`trusted` or `temporary`) is not a grant. `expires` is Unix ms, zero for permanent trust. Only `pin` identifies a peer. `target` and `candidates` include the same identity, aliases, platform, trust, online state and policy, not raw addresses.

Only on request, change an alias or local display name. Alias names cannot start with `@`; an unpaired alias stays bound to its original identity. Omitting `--icon` preserves the icon. Check `status` and `pin`.

```sh
flitkin alias set --json -- 'desk' '@macos'
flitkin alias remove --json -- 'desk'
flitkin rename --json --icon server -- 'PIN' 'Office'
```

## Advanced sends and large output

For ordinary files use direct arguments. Preview when needed (`count`, `bytes`, `files`, `skipped`, `approval_required`). Preview reads streams and packs directories locally but does not connect. Named stdin spools up to 64 GiB on disk; avoid secrets.

```sh
flitkin send --json --dry-run -- '@android' './reports'
printf '%s' 'example' | flitkin send --json --timeout 60s --name 'note.txt' -- '@android' -
flitkin send --json --wait-online --timeout 60s -- '@android' './report.pdf'
flitkin send --json --no-wait --detach -- 'desk' './report.pdf'
```

For dynamic lists or large results use Python `subprocess.run` with an argument array, never `shell=True`. Capture locally and print only the fields needed for the decision. Example for an explicitly requested batch preview; substitute the actual executable, selected files and target inside this call:

```python
import json, os, subprocess
cli = 'flitkin'
paths = ['./reports/a (1).pdf', './reports/报价 $.pdf']
data = b''.join(os.fsencode(os.path.abspath(p)) + b'\0' for p in paths)
p = subprocess.run([cli, 'send', '--json', '--dry-run', '--files-from', '-', '--null', '--', '@android'],
                   input=data, capture_output=True)
r = json.loads(p.stdout)
print({k: r[k] for k in ('count', 'bytes', 'approval_required', 'skipped', 'job_id', 'status', 'summary') if k in r},
      r.get('error', {}).get('code'))
```

For an authorized send replace `--dry-run` with `--timeout`, `60s` as two arguments. Keep `target.pin` and `job_id` when needed. Apply the same capture pattern to broad searches and recursive previews; retain `truncated` or `tree_hash` and totals instead of printing entire arrays. No parseable receipt after submission? Check existing jobs; do not retry blindly.

NUL-terminate the list (8 MiB maximum, 10,000 items per batch). Identical absolute paths are deduplicated; directories follow loose files. At 50 loose files, 500 archived files, 512 MiB of archive input or ZIP64, verify the requested batch and target and add `--yes` before `--` to confirm the send. Do not split a batch to evade approval.

## Jobs, recovery and history

```sh
flitkin jobs --json
flitkin job status --json -- 'JOB_ID'
flitkin job wait --json --timeout 60s -- 'JOB_ID'
flitkin job cancel --json -- 'JOB_ID'
flitkin history --json --limit 10 --search 'report' --direction sent --status confirmed -- 'PIN'
```

- Verify `status` and `summary.all_confirmed` together. `summary` counts `total`, `confirmed`, `failed`, `uncertain`, `stopped`, `running` and `not_started`. `files[].history_saved: false` warns about the local record, not a missing receipt. `--detach` returns `count` and `job_id`; `--timeout` is incompatible with `--detach` and `--dry-run`.
- `TRANSFER_BUSY`: inspect jobs without cancelling. Cancel only on explicit request, then verify status. `OFFLINE_TIMEOUT` ends the connection attempt; check partial results before saying nothing was sent. Retry only specifically approved undelivered items.
- Only the last eight jobs survive in memory until daemon restart. For `SUBMISSION_UNKNOWN`, `JOB_NOT_FOUND` or `RECEIPT_UNCERTAIN`, check jobs, history and destination. A history record doesn't prove the file still exists. `ACCESS_REVOKED`, `ACCESS_DENIED`, `TRUST_REQUIRED`: stop. For `APPROVAL_REQUIRED`, use `--yes` only for a supported command within the user’s request and only before submission. For `FILE_CHANGED` or `ACCESS_LOST`, recheck source or permissions before a user-approved retry.
- History filters are optional. Directions: `sent|received`; statuses: `confirmed|failed|uncertain|stopped`. Default: 50 newest matches. Check `total` and `truncated`; use `--all` only for requested local aggregation. Inspect `history[].id`, `batch_id`, `direction`, `status`, `name`, `pin`, `bytes`, `one_shot` and `elapsed_ms`.

## Inbox, pairing requests and local grants

```sh
flitkin inbox dir --json
flitkin inbox pending --json
flitkin inbox progress --json
flitkin pair discoverable --json
flitkin pair pending --json
flitkin clipboard status --json -- 'PIN'
flitkin folder list --json -- 'PIN'
flitkin folder activity --json -- 'PIN'
```

`offer` may be null. Inspect `offer.id`, `offer.files[].name`, `bytes` and `remaining_seconds` (60-second window). Progress covers the oldest active incoming batch; `active: false` is not proof of receipt. `clipboard status` reports permissions, not contents. Inspect `folders[].id`, `access`, `paused`, `tail`, `until` (Unix ms; zero = forever) and `activity[].action`.

`pair pending --json` omits verification codes. Keep network identities private. Never infer consent from a name, account or pending request. Only reject or revoke the exact ID explicitly chosen by the user. On `OFFER_EXPIRED`, refresh rather than substituting another ID.

```sh
flitkin inbox reject --json -- 'OFFER_ID'
flitkin pair reject --json -- 'REQUEST_ID'
flitkin folder revoke --json -- 'PIN' 'GRANT_ID'
```

## Remote files

`folder` manages local grants. Use `remote` only for requested access to a trusted peer's shared location. Do not enumerate shares for ordinary sends or bypass a denial. Use `device:/share/path` (including `@macos:/Docs`) or `@favoriteID[/subpath]` for one remote path. Quote each path.

```sh
flitkin remote ls --json -- '@macos:/'
flitkin remote search --json -- '@macos:/Docs' 'report'
flitkin remote upload --json --timeout 60s -- './report.pdf' '@macos:/Docs'
flitkin remote download --json --no-wait --timeout 60s -- '@macos:/Docs/report.pdf'
```

- `items[].access` at the root indicates `read`, `add` or `drop`. Search matches names; prefix the query with `?` for fuzzy matching. Narrow the query if `truncated`. For broad results aggregate `matches` locally.
- Upload regular files to one destination directory (last argument); existing files are preserved. Drop-only accepts files at the root without browsing. Downloads use explicit paths on one peer or a single favorite. Check `destination` and `files[].path` in the local inbox. Apply the same waiting flags and confirmation checks as send. Remote previews require a live connection.
- For a whole directory, preview first and review `count`, `bytes` and `directories`. Use the same verified peer and the returned 64-character `tree_hash`. If changed, preview again.

```sh
flitkin remote download --json --recursive --dry-run -- 'PIN:/Docs'
flitkin remote download --json --recursive --tree-hash 'HASH' --timeout 60s -- 'PIN:/Docs'
```

Only create directories (`add` grant) or modify favorites on request. Adding requires an explicit device path, not a favorite or device root. On `WRONG_TYPE` check the path type; on `FAVORITE_NOT_FOUND` refresh the list.

```sh
flitkin remote mkdir --json -- 'PIN:/Docs/New'
flitkin remote favorite list --json -- 'PIN'
flitkin remote favorite add --json -- 'PIN:/Docs'
flitkin remote favorite remove --json -- 'FAVORITE_ID'
```

## Requested connectivity diagnostics

```sh
flitkin ping --json -- '@android'
flitkin diagnose --json -- 'PIN'
flitkin diagnose --json --tailscale -- 'PIN'
flitkin reconnect --json -- 'PIN'
flitkin stats --json
```

`reconnect_requested` is not a connection or delivery receipt. `sample.micros` is probe latency; `sample.path` may be `direct`, `derp` or `peer`. Check `lan_event.method`, policy and route only as needed. `stats` reports local counters on a sharing host. `no_lan` indicates no usable local network; for `not_found` check Wi-Fi, LAN permissions and the phone service. For `timeout` or `unreachable` check the selected route; for `handshake` check identity and authorization. Bluetooth discovery does not establish LAN reachability. Check IPv4, Wi-Fi and VPN routes before re-pairing; a missing Android IPv6 default route doesn't rule out IPv4 or on-link IPv6.

For trusted computers prefer automatic routing on both ends. For manual recovery, query the inviter targeting the joiner. Only on explicit request, write the verified endpoint on the joiner targeting the inviter. LAN updates need an offline peer with LAN enabled. Tailscale updates need a trusted peer with Tailscale enabled but disconnected. Never guess an address.

```sh
flitkin lan-address --json -- 'JOINER'
flitkin tail-address --json -- 'JOINER'
flitkin lan-address --json -- 'INVITER' 'IP:PORT'
flitkin tail-address --json -- 'INVITER' 'TAIL_IP_OR_MAGICDNS'
```

## Confirm a requested operation

Use `--yes --json` before `--` to confirm the requested change without a terminal, for example `flitkin route --yes --json -- 'PIN' auto`. Verify the target, scope and any request or grant ID. A transfer request alone does not authorize changing permissions.

- Discovery: `flitkin pair discoverable on|off`.
- Device and history: `flitkin trust PIN trusted|temporary`, `flitkin route PIN lan|auto|tail`, `flitkin forget PIN`, `flitkin history delete ID` (record only).
- Inbox: `flitkin inbox accept OFFER_ID`, `flitkin inbox dir PATH`.
- Grants: `flitkin folder grant PIN DIR [--name NAME] [--access read|add|drop] [--ttl 10m|1h|24h|forever] [--tailscale]` defaults to read, LAN, one hour. `flitkin folder update PIN ID [--access read|add|drop] [--ttl 10m|1h|24h|forever] [--lan-only | --tailscale]` needs a change. New durations start at confirmation. `flitkin folder pause PIN ID` and `flitkin folder resume PIN ID` preserve expiry. Allowing reads can expose past uploads.
- Clipboard: `flitkin clipboard push PIN`, `flitkin clipboard pull PIN` (overwrites local clipboard), `flitkin clipboard allow PIN FIELD on|off`. Fields: `share-text`, `share-image`, `receive-text`, `receive-image`, `auto-copy`, `direct`, `write-text`, `write-image`. Sharing may expose future copies.

## Interactive only: explain, do not execute

The user must run these privately with all three streams connected to a terminal. Never supply approvals or codes.

- LAN: `flitkin pair [--ip ADDRESS]`, `flitkin pair --qr`, `flitkin pair --nearby`, `flitkin pair join`, `flitkin pair join --nearby [--ip ADDRESS]`. Nearby can advertise over Bluetooth. Stop invitations with Ctrl+C before leaving SSH. `flitkin rediscover PIN` displays a private recovery QR for a paired Android peer.
- Tailscale: `flitkin pair --tailscale [--qr]`, `flitkin pair join --tailscale [NODE_OR_IP]`, `flitkin pair accept REQUEST_ID`. Compare both screens. Discovery (TCP 27485) and data (TCP 27484) are separate.
- Temporary transfers: `flitkin share send --ip ADDRESS FILE...`, `flitkin share receive` (private `FKT1` prompt), `flitkin share web --ip ADDRESS FILE...` (**unencrypted HTTP**, non-sensitive files on trusted LAN only). Regular files only. Keep the terminal open and approve manually. Never substitute web sharing for a failed encrypted transfer.
