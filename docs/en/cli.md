# FlitKin CLI

[简体中文](../zh-CN/cli.md)

Run `flitkin` as the user running `flitkind`. For SSH, run it inside the remote shell. Keep the control socket private. Use `flitkin --help` or append `--help` to a command for all options.

## Install and check

The examples use the installed command `flitkin`. [Linux archives](linux.md) ship it under that name. The macOS app bundles `flitkinctl` and the Windows ZIP ships `flitkinctl-windows-<arch>.exe`. The CLI installers make it available as `flitkin`.

The macOS and Windows release ZIPs include `desktop/install-cli.sh` and `desktop/install-cli.ps1` respectively. Run the commands from the extracted folder without building. If using a source checkout, build for your host first.

- **macOS** — Run `./scripts/macos/install.sh` **before** `./desktop/install-cli.sh` so a new CLI link points into `~/Applications/FlitKin.app`. Otherwise it may point into the extracted archive’s `dist/` and break when you delete the folder.
- **Linux** — Install the archive’s standalone CLI directly. To link a local source build instead, run `./desktop/install-cli.sh` and keep the linked executable in place.
- **Windows** — In PowerShell, run `.\desktop\install-cli.ps1`. Use `-Status` or `-Uninstall` to inspect or remove the managed copy.

On macOS and Linux, add `~/.local/bin` to PATH. If you used the CLI link installer, run it with `--status` to check the link or `--uninstall` to remove it.

```sh
flitkin version --json
flitkin status
flitkin devices
flitkin --lang en --help
```

Both terminal output and `--json` use the system locale by default. If no locale is set, the CLI uses the app’s language preference. Set `FLITKIN_LANG` to override it, or pass `--lang en` or `--lang zh-CN` for a single command. Scripts should check fields such as `devices[].online` and `error.code` rather than matching translated messages.

## Pair and identify

Run `flitkin pair --nearby` in an interactive terminal, or `flitkin pair --qr` if discovery is blocked. On another computer use `flitkin pair join --nearby` to discover nearby computers or `flitkin pair join` to enter details manually. The interactive prompts accept six digits together or in two groups of three separated by a space. Compare the new verification code on both screens. Invitations expire in two minutes. Cancel with Ctrl+C before disconnecting. Keep codes out of logs and shell history.

On Windows and [Linux](linux.md), nearby discovery also tries Bluetooth when available to advertise invitations (`flitkin pair --nearby`) or scan for nearby computers (`flitkin pair join --nearby`). The terminal tells you when nearby devices can read the temporary ID and LAN address over Bluetooth. QR pairing keeps the invitation off Bluetooth. With multiple interfaces, select the LAN address reachable by the phone or specify it with `--ip`.

For Tailscale, run `flitkin pair --tailscale` on the receiving computer, for example over SSH on a [headless Linux server](linux.md). Add `--qr` for a private Android QR code. The terminal shows bound addresses as soon as the listener is ready. On the other computer run `flitkin pair join --tailscale` to discover peers, or specify a node name, MagicDNS name or IP (`flitkin pair join --tailscale ubuntu-server`). Discovery on TCP 27485 lasts five minutes. A request starts a separate two-minute confirmation window. Compare and re-enter the six digits to establish long-term trust and automatic routing. The subsequent data check uses TCP 27484; a failed check does not undo a saved pairing.

For persistent discovery, use `flitkin pair discoverable on`, inspect requests with `flitkin pair pending --json`, then use `flitkin pair accept REQUEST_ID` or `flitkin pair reject REQUEST_ID`. Accepting approves the request; the other side must still confirm and save.

Use a device name, alias or unique fingerprint prefix. Names and aliases match exactly first, then without regard to case. Replace `01234567` with a verified prefix. An alias stays bound to the original identity after unpairing. New aliases cannot start with `@`.

Anywhere a device is accepted, use `@android`, `@macos`, `@windows`, `@linux`, `@mobile` or `@computer` to select one paired device by platform or type. `@mobile` includes phones and tablets. Selectors never use names, icons or online status. Multiple matches return `DEVICE_AMBIGUOUS`. With no match, `DEVICE_PLATFORM_UNKNOWN` identifies possible peers whose platform is unknown; otherwise expect `DEVICE_NOT_FOUND`. Review `candidates` and specify the verified fingerprint instead of guessing.

```sh
flitkin alias set phone 01234567
flitkin alias list
flitkin ping phone
flitkin reconnect phone
flitkin diagnose phone
flitkin history phone
```

`reconnect` requests a new attempt. Check the result separately. Use `flitkin diagnose phone --tailscale` to check that route. On the sharing computer `flitkin stats --json` reports local scan, cache and queue counters. Compare samples from the same daemon instance.

For slow previews, compare `stats.media.first_frame` and `stats.media.duration` (nanoseconds) with `cache_hits` and `cache_lookups` on the sharing computer. The first frame measures the time through the first item’s reply; duration covers the whole batch. Android diagnostics sample `folder.preview` events. `preview_hit` and `thumbnail_hit` mean an image was available on selection. `preview_pending` means a request was in flight without a visible image; `preview_miss` means neither was ready. Batch `ElapsedMS` includes connection wait, transfer and decoding. These samples are rate-limited, not complete request counts.

When `flitkin version --json` lists `tail-auto` among the daemon’s capabilities, `flitkin status --json` includes `tail_available`. It reports the local interface, not peer connectivity. For an on-demand phone, test from Android instead of enabling remote receiving just to run a desktop probe.

Check persistent discovery with `flitkin pair discoverable --json`. To disable it without a prompt, run `flitkin pair discoverable off --yes --json`. `flitkin pair pending` shows verification codes only in an interactive terminal. JSON, `--non-interactive` and redirected output omit codes but still include network identities. Keep them private.

`flitkin devices --online` includes standby peers. Use `flitkin rename phone "Work phone" --icon android` for the local display name and icon. Omit `--icon` to keep it. Options: `default`, `laptop`, `workstation`, `linux`, `mac`, `android`, `windows`, `server`, `mini-pc`. `flitkin alias remove phone` only removes an alias; `flitkin forget phone` unpairs the device after confirmation.

For trusted computers, first run `flitkin route DEVICE auto` on **both** sides, replacing `DEVICE` with the other computer’s name or verified fingerprint. No new pairing invitation is needed. FlitKin tries to match the address against the original identity. Run `flitkin reconnect DEVICE` to retry. Switching to `flitkin route DEVICE lan` disables remote connections; a saved address can be rechecked after you opt in again.

If automatic matching fails, query the address on the inviter, then run the matching update on the joining computer. Replace the sample names and addresses. Use a Tailscale IP or, with an updated daemon, a MagicDNS name such as `flitkin tail-address inviter files.example.ts.net`. The daemon verifies the inviter before saving.

```sh
flitkin lan-address joiner --json
flitkin tail-address joiner --json
```

```sh
flitkin lan-address inviter 192.168.1.10:40123
flitkin tail-address inviter 100.64.0.10
```

LAN updates require an offline computer with LAN enabled. Tailscale updates require a trusted computer with Tailscale enabled but not connected. If necessary, enable `flitkin route inviter auto` first. These address writes do not ask for confirmation. For a paired Android phone, `flitkin rediscover phone` displays a private recovery QR code in the terminal.

Check `lan_event.method`, `lan_listener`, `sample.micros`, `sample.peer_ip` and `sample.peer_node` in diagnostics. If Bluetooth works but LAN fails, check Wi-Fi, IPv4 and VPN routes first. A missing Android IPv6 default route does not preclude IPv4 or on-link IPv6. Try reconnecting Wi-Fi or using a shared hotspot before considering re-pairing.

## Send and track

Send to a unique Android device in one command: `flitkin send --json --timeout 60s -- '@android' './report.pdf'`. Put multiple paths in the same batch. To preview first and then submit in the background, use the following instead. Replace `JOB_ID` with the returned `job_id`.

```sh
flitkin send phone ./report.pdf --dry-run --json
flitkin send phone ./report.pdf --wait-online --detach --json
flitkin jobs
flitkin job status JOB_ID
flitkin job wait JOB_ID --timeout 30s --json
```

- `--dry-run` previews a send without connecting. Direct sends to a permanently paired LAN-only Android device allow up to eight seconds for reconnection. `--wait-online` allows up to two minutes to connect. `--no-wait` makes one attempt and still waits for the save receipt. Pick one of the two waiting modes.
- `--detach` returns `job_id` and `count` after submission, not a receipt. A recursive download starts with count zero until the tree is known. `--timeout` limits only the CLI wait. Check individual file results on failure. Ctrl+C, a wait timeout and closing SSH leave submitted jobs running. Use `flitkin job cancel JOB_ID` to request a stop, then verify the result.
- The daemon keeps the last eight jobs in memory. Restarting discards them. Check history and the destination before resubmitting.

For a completed send, `job status` or `job wait`, require both `status: confirmed` and `summary.all_confirmed: true` before reporting delivery. `summary` counts files by `total`, `confirmed`, `failed`, `uncertain`, `stopped`, `not_started` and `running`. A preview or submission alone cannot confirm delivery. The top-level `total` on a job is bytes, not files.

Folders become ZIP files. Hidden entries and symlinks are skipped by default. Use `--` before paths starting with a dash. For standard input, choose a named stream or a NUL-separated list of paths.

```sh
printf 'hello' | flitkin send phone - --name hello.txt
find ./artifacts -type f -print0 | flitkin send phone --files-from - --null
```

The CLI temporarily caches named input on disk (up to 64 GiB). Path lists must end in NUL and fit in 8 MiB. A batch accepts up to 10,000 items. Confirmation is required at 50 loose files, 500 files in folders, 512 MiB of folder contents, or ZIP64. Check `approval_required` in a preview. To confirm the batch without a prompt, add `--yes` to `send`, including with `--files-from - --null`. `--timeout` cannot accompany a preview or detached submission.

Filter history by filename or peer name, direction (`sent`, `received`) and status (`confirmed`, `failed`, `uncertain`, `stopped`). Each filter and the device are optional. `flitkin history delete ID` requires confirmation and removes only the record.

History returns the newest 50 matches by default. Use `--limit N` for a positive count or `--all` for all matches. `total` counts matches before the limit and `truncated` indicates omitted records.

Use `history[].one_shot` to identify a temporary transfer. If no peer name is available, `history[].peer` shows a label in the CLI language. File names and peer names are never translated.

```sh
flitkin history phone --limit 10 --search report --direction sent --status confirmed --json
```

## Inbox and permissions

Scripts and agents can use `--yes` to confirm a single command without a terminal. For example, `flitkin folder grant phone ~/results --access read --ttl 1h --yes --json` grants access immediately. Check the device fingerprint, path and permissions first. Before `flitkin inbox accept REQUEST_ID --yes --json`, check the exact request ID and files with `flitkin inbox pending --json`.

| Task | Command |
| --- | --- |
| Review pending requests | `flitkin inbox pending` |
| Accept or reject within 60 seconds | `flitkin inbox accept REQUEST_ID` or `flitkin inbox reject REQUEST_ID` |
| View or change the inbox | `flitkin inbox dir` or `flitkin inbox dir ~/incoming` |
| Change trust or route | `flitkin trust phone trusted` or `flitkin route phone auto` |
| Grant read access for an hour | `flitkin folder grant phone ~/results --name Results --access read --ttl 1h` |
| Review grants and activity | `flitkin folder list phone --json` or `flitkin folder activity phone` |
| Revoke a grant | `flitkin folder revoke phone GRANT_ID` |

Only trusted peers can receive grants. The defaults are `read`, LAN only and `1h`. Use `add` for uploads and new folders with read access, `drop` for upload only. Expiration options are `10m`, `1h`, `24h` and `forever`. Remote access via `--tailscale` also requires permission on both devices.

`flitkin inbox progress --json` shows the oldest active incoming batch. No active batch does not prove receipt. Modify a grant using its exact ID. You can change access, network scope and duration individually or together. Use the same `--ttl` values as for a new grant. A new duration starts at confirmation. Omitting `--ttl` keeps the current expiry. Pausing preserves the original expiration. Allowing reads on a drop-only share may expose earlier uploads.

```sh
flitkin folder update phone GRANT_ID --access read --lan-only
flitkin folder update phone GRANT_ID --ttl 24h
flitkin folder pause phone GRANT_ID
flitkin folder resume phone GRANT_ID
```

## Clipboard

The status query never returns clipboard content. Other commands require a trusted device and confirmation. Use `--yes` to confirm without prompting, for example `flitkin clipboard allow phone direct off --yes --json`. Pushing sends the current copy; pulling replaces your local clipboard. The daemon needs an active clipboard session for sync; headless Linux does not provide one.

```sh
flitkin clipboard status phone --json
flitkin clipboard allow phone direct on
flitkin clipboard push phone
flitkin clipboard pull phone
```

Choose one permission and `on` or `off`. `share-text` and `share-image` share future copies in the background. `receive-text` and `receive-image` enable receiving; `auto-copy` can overwrite local text and needs text reception to enable. `direct` enables directed sending. `write-text` and `write-image` control manual writes from the peer (images from phones only).

## Temporary transfers

Choose one mode, not a fallback. Use regular files and replace the address with your local LAN IP. Keep the terminal open and review the request before approving. Ctrl+C closes the session. Unlike a job, it cannot run detached.

```sh
flitkin share send --ip 192.168.1.10 ./report.pdf
flitkin share receive
```

The sender displays a private QR code and `FKT1` string for encrypted, unpaired transfer. Paste the string at the receiver’s prompt, never in shell arguments. Do not log codes or links. **Browser sharing uses unencrypted HTTP**: `flitkin share web --ip 192.168.1.10 ./public.pdf` is only for non-sensitive files on a trusted LAN. Check the browser download separately.

## Remote files

`folder` controls your own shares. `remote` operates on a peer's grants. Start with `device:/` and use the exact share name. Quote paths. For example, `flitkin remote ls '@macos:/Docs'` uses a selector, while `@favoriteID` without `:/` refers to a favorite. Remote previews require an online peer. Uploads and downloads accept `--wait-online` or `--no-wait` and the same `--dry-run`, `--detach` or `--timeout` options as send.

```sh
flitkin remote ls 'phone:/' --json
flitkin remote search 'phone:/Docs' 'report' --json
flitkin remote upload ./report.pdf 'phone:/Docs' --dry-run --json
flitkin remote download 'phone:/Docs/report.pdf'
flitkin remote favorite add 'phone:/Docs'
flitkin remote favorite list phone --json
flitkin remote ls '@favoriteID'
```

Search matches names. Prefix the query with `?` for fuzzy matching. Replace `favoriteID` with the returned ID. Uploads preserve existing files. Upload-only grants accept files at the share root and prohibit browsing.

Preview a directory before downloading it to a new folder in the inbox. Review counts and size, then replace `HASH` with `tree_hash` from the preview. If the tree changed, preview again.

```sh
flitkin remote download --recursive 'phone:/Docs' --dry-run --json
flitkin remote download --recursive 'phone:/Docs' --tree-hash HASH --detach --json
```

`truncated: true` means search results are partial. Use `flitkin remote mkdir 'phone:/Docs/Reports'` with an add grant. Adding a favorite requires an explicit device path; use `flitkin remote favorite remove ID` to remove it. A multi-file download must use paths on one peer and cannot include a favorite.

## Read the device list

`flitkin devices --json` reads a local snapshot without probing peers. Combine `--online`, `--os` and `--type` to narrow the list, for example `flitkin devices --online --os linux --type computer`. Both platform filters accept `unknown`.

- Identify a device by `pin`. The local `name`, sorted `aliases` and `icon` can change. Never infer the OS from the name or icon.
- `device_type` is `mobile`, `computer` or `unknown`. The `os` field is `android`, `macos`, `windows`, `linux` or `unknown`. Connected computers save each other’s reported platform for offline use.
- `trust` is `trusted` or `temporary`. `expires` is zero for permanent trust or the expiry time in Unix milliseconds. Trust alone does not grant access to shares or the clipboard.
- `connection_state` is `online`, `standby`, `sleeping`, `parked`, `on_demand`, `offline` or `unknown`. Use `online` for the same filter as `--online`. A sleeping peer can still be connected. For a parked peer, FlitKin has paused automatic connection retries after backing off. On-demand setup does not prove reachability.
- `policy` is `lan`, `auto` or `tail`. `active_routes` lists observed connections (`lan`, `tailscale`), not configured preferences. It can be empty. `activity.sending` and `activity.receiving` are booleans, not receipts.
- `presence.standby`, `presence.sleeping` and `presence.parked` can overlap. Optional `presence.lan_issue` and `presence.tail_issue` are localized messages. The list omits raw addresses and diagnostic samples.

## Script results

`--json` emits one object with `schema_version: 1` and `snake_case` fields for every command. For example, the `receive-text` permission becomes `permissions.receive_text`. Exit status 0 means the requested operation succeeded, including a preview or submission. Invalid arguments return 2 and other failures return 1. Branch on `error.code`. For invalid arguments, `hint` gives usage for a recognized command. Treat names and paths as data and keep private JSON out of logs.

`--json` implies `--non-interactive`. Neither flag confirms an operation. Use `--yes` before `--` for `trust`, `forget`, `route`, `pair discoverable on|off`, `inbox accept`, `inbox dir PATH`, `folder grant|update|pause|resume`, `clipboard allow|push|pull`, `history delete` and large `send` batches. It replaces only the `yes` prompt, not permission checks. Pairing invitations, joining, `pair accept`, `rediscover` and temporary `share` sessions still require all three standard streams to be terminals.

Check `flitkin --help` and daemon `capabilities` rather than relying on a version string alone. Field names are case-sensitive:

| Operation | Fields |
| --- | --- |
| Device and route | `devices[].pin`, `devices[].presence.standby`, `devices[].policy` |
| Job | `job_id`, `target.pin`, `summary.all_confirmed`, `files[].status`, `files[].history_saved`, `active.bytes` |
| History | `history[].id`, `batch_id`, `direction`, `status`, `bytes`, `elapsed_ms`, `history_saved` |
| Requests and grants | `offer.id`, `offer.files[].bytes`, `requests[].id`, `folders[].id`, `folders[].paused`, `folders[].access` (default `read`), `activity[].action`, `favorites[].id` |
| Incoming transfer | `active`, `saved`, `count`, `transferred`, `total` |

`target`, `device` and `candidates[]` use the same summary: `pin`, `name`, `aliases`, `os`, `device_type`, `trust`, `online`, `connection_state`, `policy`. Successful changes to device settings, clipboard actions, folder grant changes, inbox decisions and history deletions return `status` and the affected `pin` or `id`.

On `TRANSFER_BUSY`, check existing jobs instead of cancelling them. On `ACCESS_REVOKED`, stop. Do not retry without renewed permission.

- `WAIT_TIMEOUT` or `WAIT_INTERRUPTED` — check the same job. `running` means work is in progress; `waiting` means the connection is pending. `OFFLINE_TIMEOUT` ends the connection attempt.
- `SUBMISSION_UNKNOWN`, `JOB_NOT_FOUND` or `RECEIPT_UNCERTAIN` — check jobs, history and destination. Never resend automatically.
- `APPROVAL_REQUIRED`: check whether the command supports `--yes` or requires an interactive terminal. `TRUST_REQUIRED`: the device must be trusted; `--yes` does not change its trust level automatically. For `ACCESS_LOST` or `FILE_CHANGED`, refresh permissions and inspect the source before retrying.

Coding agents can load `.agents/skills/flitkin-cli/SKILL.md` automatically for explicit requests to operate the installed CLI, not for source development, builds or tests.
