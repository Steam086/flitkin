# Protocol

[简体中文](../zh-CN/protocol.md)

Use `flitkin version --json` to inspect local CLI and daemon capabilities. For remote operations, use the capabilities negotiated on that connection.

## Capability negotiation

Every paired data connection requires mutual TLS 1.3, a pinned certificate and the exact negotiated ALPN. Use `flitkin-phone/2` for links involving Android, `flitkin-data/2` for desktop LAN and `flitkin-tail/2` for desktop Tailscale. The Tailscale listener checks the ALPN against the saved peer role during TLS. Reject missing or mismatched protocols. Discovery, pairing and one-shot transfers keep their own protocols.

The initiator sends `OPEN` and the responder returns `READY` or `ERROR` in the existing channel opening exchange. All integers are unsigned and big-endian. The length excludes the three-byte header. Reject payloads over 1024 bytes before allocation.

```text
Frame      = type:u8 | payloadLen:u16 | payload
OPEN  0x01 = channel:u8 | offered:u64 | required:u64 | TLVs
READY 0x02 = selected:u64 | TLVs
ERROR 0x03 = reason:u8 | TLVs
TLV        = tag:u16 | length:u16 | value[length]
```

| Channel | Use |
| --- | --- |
| `0x00 PROBE` | Check reachability. An unsaved Android pairing probe is restricted to this channel and its expected source. |
| `0x01 UPLOAD`, `0x02 STANDBY`, `0x03 BROWSE` | Send files, maintain a reverse connection or access a folder on an authorized route. |
| `0x04 TAIL_ADDR`, `0x06 ENROLL`, `0x07 LAN_ENDPOINT` | Request a desktop Tailscale address on LAN, enroll for LAN discovery or request a LAN endpoint over desktop Tailscale. |
| `0x05 CONTROL`, `0x08 CALLBACK`, `0x09 TAIL_HINT` | Desktop and Android LAN control, reconnect callback and verified Tailscale address hint. |
| `0x43 CLIP` | Dedicated clipboard connection. Both sides must select `clip1` and `clipCodec`. There is no separate version echo. |

Allow only channels valid for the listener, route, peer role and grant. The responder intersects the offer with its allowed capabilities. Both sides enforce `required ⊆ selected ⊆ offered` and the dependencies below. Ignore unknown offered bits. Reject unsupported requirements with `ERROR` (reason `1` for rejection), and never retry with weaker requirements. Selection lasts for this connection only, including its reverse standby traffic. Cached probe results may guide scheduling and display only.

Bits 0–5 are `batch`, `tree2`, `media1`, `screen1`, `search1` and `clip1` in order. Bits 6–10 are `framedStandby`, `rootAccess`, `typedOffer`, `mediaCodec` and `clipCodec` in order. Require `framedStandby` on CONTROL and STANDBY, `rootAccess` on STANDBY and BROWSE, and `typedOffer` on STANDBY, BROWSE and UPLOAD.

Accept at most 32 TLVs. The low 15 bits of the tag form a nonzero, strictly increasing ID. Reject duplicates even if bit 15 differs. Reject truncation, trailing fragments and unknown critical tags before taking action. Skip unknown optional values by length. The receiver enforces criticality for security fields. Tag `0x8002` is a one-byte wake check with value `1` on a desktop’s LAN `OPEN` for Android standby. Clearing its critical bit is invalid.

| Feature | Connection requirements |
| --- | --- |
| Batch and resume | Android requires `batch` for Tailscale uploads, standby and non-streaming folder requests. Video streaming is exempt. |
| Directory search | Streaming traversal requires local `remote-tree` and `tree2`, which requires `batch`. Operation 13 on a phone browsing a desktop requires `search1`, which requires `media1`. |
| Media | Operation 12 (`mediaBatch`) requires `mediaCodec`, which depends on `media1`. In turn, `media1` requires `tree2`. Operations 7 and 12 accept only `FKT1` handles from a folder listing. The `FKT1` one-shot QR prefix is independent. Playback uses operation 6 and requires a readable share. |
| Desktop OS | Desktop standby `OPEN` and `READY` may carry optional tag `0x0001` with one byte for macOS (`1`), Windows (`2`), Linux (`3`) or unknown (`0`). |
| Sleep and wake notices | Negotiate `screen1` for Android standby or LAN control. |
| Clipboard sync | Requires separate grants on macOS, Windows, [Linux (Wayland)](linux.md#clipboard-sync) and Android. Check `clip-sync` on desktop. |
| Tailscale | `tail-pair` enables discovery with `flitkin-tail-discover/1` and pairing with `flitkin-tail-pair/1`. `tail-auto` adds verified address matching, MagicDNS updates and Android joining. |

## Standby and control

Use the same three-byte frame header, payload limit and TLV rules.

```text
0x10 PING       empty
0x11 PONG       empty
0x12 STATUS     state:u32 | TLVs
0x13 OFFER      channel:u8 | TLVs
0x14 ACCEPT     channel:u8 | TLVs
0x15 SCREEN     state:u8
0x16 SCREEN_ACK state:u8
```

On CONTROL, Android sends STATUS initially and in response to PING. State bits 0–5 indicate enhanced mode, battery optimization exemption, sleep, a held connection wake lock, passive standby and permission to send Tailscale hints. Static features come from READY. CONTROL requires tag `0x0003` with four private IPv4 bytes matching the IPv4 peer address when present. STATUS may carry the OS tag `0x0001`.

On STANDBY, answer PING with PONG. A passive phone may report sleep in STATUS before PONG. With `screen1`, SCREEN reports sleep (1) or wake (0). Acknowledge wake with SCREEN_ACK (0). Process intervening screen changes without losing an outstanding check or extending its deadline. OFFER requests UPLOAD (1) or BROWSE (3). After a matching ACCEPT, hand the stream to that channel under the original selection.

## Local desktop IPC

`v1.sock` keeps `IPCVersion` at `1`. Breaking changes require a separate `v2.sock`. A request can list `RequiredCaps`. Before dispatch, including `prepare-update` and `restart-daemon`, the daemon returns `UNSUPPORTED_CAPABILITY` if any listed capability is missing.

For decoded requests, return `INVALID_REQUEST` for missing or invalid fields, `UNSUPPORTED_CAPABILITY` for unavailable features and `UNKNOWN_OPERATION` for unknown operations. Clients check the code independently of the message language. EOF after submission leaves the outcome uncertain. Do not replay the write.

- Searching within a shared folder in the desktop GUI requires `live-search`. A single session handles successive queries of up to 220 UTF-8 bytes each.
- `inbox-thumbnails` takes one recent arrival ID and returns up to three thumbnails in sample order. `history-thumbnails` takes up to 12 record IDs and returns results in request order. Neither accepts paths.
- `folder-media` provides artwork and previews. `video-playback` streams video. Playback failure must never trigger a download.
- `automatic-lan` enables periodic LAN checks. `automatic-ble` uses Bluetooth to help restore LAN connections.
- `restart-daemon` requires an idle service and the current `DaemonInstance`. Verify restart by checking that the instance changed.

## Identity and discovery

Keep unknown optional JSON fields when rewriting paired devices and preferences. Android matches shared folder grants by ID and retains opaque entries. Unsupported required data must still block use or replacement.

Desktop peers report only their build target (`runtime.GOOS`). Cache the last recognized value with the paired fingerprint. Missing or unknown codes never replace a known value. Use the report for display, selection and diagnostics, never for authentication or authorization. In diagnostic logs, the desktop service associates the platform with a temporary `PeerRef` and omits the fingerprint.

[Go](../../desktop/internal/core/pair.go) and [Kotlin](../../android/src/main/kotlin/com/flitkin/bridge/Pairing.kt) clients pair using a temporary invitation. The pairing code and the six-digit verification code have distinct roles. Both users compare the latter before accepting the peer fingerprint. Subsequent connections check the paired identity over mutual TLS 1.3. Keep pairing listeners separate from data protocols.

Pairing QR codes start with `FK3` or `FK4` on desktop and `FK3A` on Android. `FKR1` identifies a reconnect code and `FKT1` a one-shot transfer. UDP discovery uses `FP1?` / `FP1!` for pairing and `FT1?` / `FT1!` for one-shot transfers. Bluetooth pairing uses the `464b5001` UUID prefix; reconnection uses `464b4201` and `464b4202`. The `FKP1` record spans 63–82 bytes with a 56-byte prefix and one or both endpoints (7 bytes for IPv4, 19 for IPv6).

During **Nearby devices** discovery in the desktop app, Android can return a random 16-byte search ID over TLS 1.3 on the invitation port. The dedicated `flitkin-phone-discover/1` protocol uses no client certificate. Android checks the desktop certificate against the temporary invitation ID before sending the 28-byte invitation ID, phone ID and a route byte. Route `0` requires the ordinary LAN scope. Route `1` also sends the 32-byte BLE proof for this connection and follows the BLE address rules. The desktop uses the connection’s source address. The phone echoes status `0` (visible) or `1` (invited). Closing discovery ends the session. A request cannot approve a pairing. Entering the desktop code on Android starts the usual separate, mutually authenticated pairing and reverse connection check.

Desktop [Tailscale pairing](../../desktop/internal/core/tail_pair.go) runs a separate listener on TCP port 27485 bound only to local Tailscale addresses while temporary or always-on discovery is enabled. Discovery probes use an ephemeral TLS 1.3 certificate and blinded nonce IDs so unpaired peers cannot collect static fingerprints. Pairing handshakes derive the six-digit verification code and LAN discovery key from mutual TLS 1.3 keying material, require confirmation on both devices, and remain isolated from the TCP 27484 data listener.

[Android](../../android/src/main/kotlin/com/flitkin/bridge/TailRoute.kt) joins with hello kind `2`. Desktop peers use kind `1`. Reject unknown kinds. The optional `flitkin-tail:1:<pin>:<IP>` QR carries a lower-case 64-hex desktop certificate fingerprint and a Tailscale IP, not approval. Check that pin before sending a QR-based hello. Both sides verify the code, approve and exchange save receipts. The joining device saves first. The LAN discovery key uses the `FlitKin/5/computer-discovery` label. A phone record with no known LAN IP stores `0.0.0.0`. Never dial this address.

Temporary discovery closes after five minutes or when a request is claimed. Confirmation has its own two-minute deadline. A saved pairing does not prove the data route: check a pinned probe or authenticated standby on TCP 27484. On-demand phones need not maintain a standby.

LAN notices, Bonjour, Bluetooth and reconnect QR codes can supply candidate addresses. Validate the existing identity and route before using them. Address changes cannot grant access or trigger a file replay. Browser Quick Share uses a separate, unencrypted HTTP path.

## Transfers and receipts

```text
Offer = kind:u8 | extensionLen:u16 | TLVs | fields
Entry = nameLen:u16 | size:u64 | name[nameLen]
1 FILE      Entry | [receiptID:16]
2 BATCH     count:u32 | index:u32 | batchID:16 | entries | [receiptID:16]
3 RECEIPT   receiptID:16 | digest:32
4 CLIP_TEXT size:u32
5 CLIP_PNG  size:u32
```

Only the TLVs count toward the 1024-byte extension limit. The manifest and body follow separately. Reject unknown kinds. A batch contains 2–10,000 files. Index zero supplies all entries, later indices each supply the next matching entry. Include a receipt ID for eligible inbox and shared uploads with `batch`. RECEIPT is a read-only query. Receipt filenames occupy 1–255 bytes. Manual text and PNG delivery have separate permissions from clipboard sync.

1. [Negotiate extensions](../../desktop/internal/core/batch_transport.go) with `OPEN` and `READY` on pinned data connections. Probe support only with read-only operations. Validate the manifest, item order, destination and permission before accepting each body. Stop the batch on failure.
2. For eligible transfers of at least 8 MiB, verify a cached prefix using SHA-256 per 4 MiB block before resuming at the accepted offset. Verify the full file digest as well. See [Go payload handling](../../desktop/internal/core/payload.go) and [Android batch transport](../../android/src/main/kotlin/com/flitkin/bridge/BatchTransport.kt).
3. Save before acknowledging success. For eligible inbox deliveries and shared uploads, query a lost receipt with the original receipt ID and digest. The receiver keeps up to 16 recent receipts per peer for two minutes in memory. A restart or expiry can leave the outcome uncertain. Never replay automatically.

A verified local download stays saved if its outgoing receipt is lost. Integrity checks cover bytes actually sent. The Android sender also [checks file versions](android.md#file-version-checks) locally before sending each block. This requires no extra fields or peer capabilities.

## Independent permissions

Folder operations use codes 0–13. Reject other codes. Bit `0x80` signals continuation for file transfers with `batch`. Root rows append `access:u8` after the handle, name, size (−1) and modification time (0). Values 1, 2 and 3 mean READ, ADD and DROP. Hide roots with unknown access. Resume requires negotiated `batch` on the transfer connection.

Operation 12 uses a 23-byte item header. Encoding 0 means no body, 1 means JPEG, and 2 and 3 are reserved for WebP and AVIF. Success requires JPEG and a bounded nonempty body. Treat an unknown failure with a valid header, no encoding and zero length as unavailable without retrying. Reject malformed headers and inconsistent lengths.

```text
status:u8 | kind:u8 | sourceW:u16 | sourceH:u16 | w:u16 | h:u16 | duration:u64 | encoding:u8 | length:u32
```

[Folder requests](../../desktop/internal/core/browse.go) recheck the grant, route and file identity. Media range reads use operation 6. The streamed tree operation enumerates names and metadata. These paths enforce the same revocation rules. See [Architecture](architecture.md).

Operation 13 takes a readable directory handle, zero offset, a refresh byte (0 or 1) and a one-byte length followed by 1–220 UTF-8 bytes of query text. Never log the query. The reply contains opcode 13, a partial flag, 32-bit scanned and matched counts, then a 16-bit count of up to 256 ranked rows. Each row has a 16-bit byte length, an NFC path relative to the requested scope starting with `/`, and 64-bit size and modification time. Integers are big-endian. Resolve paths again under the original grant and route before opening. Never treat a partial traversal as complete.

[Clipboard sync](../../desktop/internal/core/clip_sync.go) uses a dedicated authenticated session with [Android framing](../../android/src/main/kotlin/com/flitkin/bridge/ClipWire.kt). Verify separate text, image, direction and auto-copy grants. A later grant cannot expose an older copy. Recheck permissions at delivery and expire shared copies after ten minutes and directed offers after five. Keep contents out of logs and history.

Clipboard sync uses a 75-byte header. Encoding 0 means none, 1 means UTF-8 and 2 means PNG. Values 3 and 4 are reserved for WebP and AVIF. Match the encoding as part of offer and fetch metadata. Check the content digest and validate UTF-8 or the PNG signature before delivery.

```text
op:u8 | type:u8 | encoding:u8 | id:u64 | epoch:u64 | seq:u64 | age:u64 | size:u32 | hash:32 | bodyLen:u32
```
