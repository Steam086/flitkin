# 协议

[English](../en/protocol.md)

用 `flitkin version --json` 查看本机 CLI 和后台能力。跨设备操作以当前连接实际协商的能力为准。

## 能力协商

每条已配对数据连接都必须使用双向 TLS 1.3，核对证书指纹并确认协商出的 ALPN 完全匹配。涉及 Android 的连接用 `flitkin-phone/2`，电脑间局域网连接用 `flitkin-data/2`，电脑间 Tailscale 连接用 `flitkin-tail/2`。Tailscale 监听器在 TLS 握手时按已保存的设备角色核对 ALPN。协议缺失或不匹配就拒绝连接。发现、配对和临时传输继续使用各自的独立协议。

发起方发送 `OPEN`，响应方在原有建连往返中返回 `READY` 或 `ERROR`。整数均为无符号大端序。长度不含三字节帧头。分配内存前先拒绝超过 1024 字节的载荷。

```text
Frame      = type:u8 | payloadLen:u16 | payload
OPEN  0x01 = channel:u8 | offered:u64 | required:u64 | TLVs
READY 0x02 = selected:u64 | TLVs
ERROR 0x03 = reason:u8 | TLVs
TLV        = tag:u16 | length:u16 | value[length]
```

| 通道 | 用途 |
| --- | --- |
| `0x00 PROBE` | 检查可达性。Android 尚未保存配对时，只允许来自预期地址的配对探测使用此通道。 |
| `0x01 UPLOAD`、`0x02 STANDBY`、`0x03 BROWSE` | 在获准的路线上发送文件、保持反向连接或访问目录。 |
| `0x04 TAIL_ADDR`、`0x06 ENROLL`、`0x07 LAN_ENDPOINT` | 在局域网请求电脑的 Tailscale 地址、登记局域网发现信息，或通过电脑间 Tailscale 连接请求局域网端点。 |
| `0x05 CONTROL`、`0x08 CALLBACK`、`0x09 TAIL_HINT` | 电脑与 Android 间的局域网控制、重连回调和已验证的 Tailscale 地址提示。 |
| `0x43 CLIP` | 剪贴板专用连接。双方必须选中 `clip1` 和 `clipCodec`，无需单独回显版本号。 |

只允许监听器、路线、对端角色和授权范围共同允许的通道。响应方将对端通告与本地允许的能力取交集。双方都要检查 `required ⊆ selected ⊆ offered` 和下表中的依赖关系。忽略未知通告位。无法满足必需能力时返回 `ERROR`（拒绝原因码为 `1`），禁止降低要求重试。协商结果只对当前连接有效，包含这条待机连接上的反向流量。缓存的探测结果只用于调度和展示。

第 0–5 位依次为 `batch`、`tree2`、`media1`、`screen1`、`search1` 和 `clip1`。第 6–10 位依次为 `framedStandby`、`rootAccess`、`typedOffer`、`mediaCodec` 和 `clipCodec`。CONTROL 和 STANDBY 要求 `framedStandby`，STANDBY 和 BROWSE 要求 `rootAccess`，STANDBY、BROWSE 和 UPLOAD 要求 `typedOffer`。

每帧最多 32 个 TLV。标签低 15 位为非零且严格递增的 ID。即使第 15 位不同，也要拒绝重复 ID。执行操作前拒绝截断、尾随残片和未知关键标签。未知可选值按长度跳过。接收方强制检查安全字段的关键位。标签 `0x8002` 表示唤醒检查，值为单字节 `1`，仅用于电脑在局域网发给 Android 的待机 `OPEN`。清除其关键位无效。

| 功能 | 连接要求 |
| --- | --- |
| 批次与续传 | Android 在 Tailscale 上传、待机和非串流目录请求中必须协商 `batch`。视频串流不受此限制。 |
| 目录搜索 | 流式遍历要求本机支持 `remote-tree` 并协商 `tree2`，后者依赖 `batch`。手机浏览电脑目录时，操作码 13 要求 `search1`，它依赖 `media1`。 |
| 媒体 | 操作码 12（`mediaBatch`）要求 `mediaCodec`，它依赖 `media1`，而 `media1` 依赖 `tree2`。操作码 7 和 12 只接受目录列表返回的 `FKT1` 句柄。临时传输二维码的 `FKT1` 前缀与此无关。播放使用操作码 6，要求共享目录可读。 |
| 电脑操作系统 | 电脑间待机 `OPEN` 和 `READY` 可携带可选标签 `0x0001`，用一个字节表示 macOS（`1`）、Windows（`2`）、Linux（`3`）或未知（`0`）。 |
| 休眠与唤醒通知 | Android 待机或局域网控制连接协商 `screen1`。 |
| 剪贴板同步 | macOS、Windows、[Linux（Wayland）](linux.md#剪贴板同步) 和 Android 均需单独授权。桌面端检查 `clip-sync`。 |
| Tailscale | `tail-pair` 提供发现协议 `flitkin-tail-discover/1` 和配对协议 `flitkin-tail-pair/1`。`tail-auto` 支持核验身份后匹配地址、更新 MagicDNS 地址和 Android 加入。 |

## 待机与控制

沿用三字节帧头、载荷上限和 TLV 规则。

```text
0x10 PING       empty
0x11 PONG       empty
0x12 STATUS     state:u32 | TLVs
0x13 OFFER      channel:u8 | TLVs
0x14 ACCEPT     channel:u8 | TLVs
0x15 SCREEN     state:u8
0x16 SCREEN_ACK state:u8
```

在 CONTROL 上，Android 在连接建立时和收到 PING 后发送 STATUS。状态位 0–5 依次表示增强模式、已豁免电池优化、休眠、持有连接唤醒锁、被动待机和允许发送 Tailscale 地址提示。静态能力以 READY 为准。CONTROL 必须携带标签 `0x0003`，值为四字节私有 IPv4 地址。若对端使用 IPv4 连接，两者必须一致。STATUS 可携带操作系统标签 `0x0001`。

在 STANDBY 上，用 PONG 应答 PING。被动待机的手机可在 PONG 前用 STATUS 报告休眠状态。协商 `screen1` 后，SCREEN 表示休眠（1）或唤醒（0），用 SCREEN_ACK（0）确认唤醒。处理穿插的屏幕通知时，保留未完成的检查和原有截止时间。OFFER 请求 UPLOAD（1）或 BROWSE（3）。收到对应的 ACCEPT 后，按原协商结果将连接移交给相应通道。

## 桌面本机 IPC

`v1.sock` 的 `IPCVersion` 固定为 `1`。破坏性变更需要另开 `v2.sock`。请求可通过 `RequiredCaps` 列出所需能力。后台在分发操作前统一检查，包括 `prepare-update` 和 `restart-daemon`。缺少任一能力就返回 `UNSUPPORTED_CAPABILITY`。

请求解码后，字段缺失或非法返回 `INVALID_REQUEST`，能力不可用返回 `UNSUPPORTED_CAPABILITY`，未知操作返回 `UNKNOWN_OPERATION`。客户端按错误码判断，不依赖消息语言。提交后遇到 EOF 时结果不确定，禁止重放写操作。

- 桌面图形界面在共享文件夹内搜索时需要 `live-search`。连续输入的搜索词共用同一个会话，每次最多 220 个 UTF-8 字节。
- `inbox-thumbnails` 接收一个近期收件事件标识，按样本顺序返回最多三张缩略图。`history-thumbnails` 每次接收最多 12 个记录标识，按请求顺序返回结果。两者均不接受路径。
- `folder-media` 提供封面和预览，`video-playback` 提供视频串流。播放失败时不得自动下载。
- `automatic-lan` 启用周期性局域网检查。`automatic-ble` 通过蓝牙辅助恢复局域网连接。
- `restart-daemon` 要求后台空闲且 `DaemonInstance` 与当前实例匹配。通过实例标识变化确认重启。

## 身份与发现

回写配对记录和偏好设置时保留未知可选 JSON 字段。Android 按 ID 匹配目录授权并保留无法识别的记录。遇到不支持的必需数据仍须阻止使用或覆盖。

桌面端只报告程序的编译目标系统（`runtime.GOOS`）。最近一次识别出的系统随配对指纹保存；未报告或收到未知编码时保留原值。该信息只用于展示、设备选择和诊断，不参与身份验证或授权。桌面后台在日志中用临时编号 `PeerRef` 关联对端系统，不记录指纹。

[Go 配对](../../desktop/internal/core/pair.go)和 [Kotlin 配对](../../android/src/main/kotlin/com/flitkin/bridge/Pairing.kt)使用临时邀请。配对码和六位确认码用途不同。双方核对确认码后再接受对方指纹。后续连接通过双向 TLS 1.3 核对配对身份。配对监听与数据协议应保持分离。

桌面端配对二维码以 `FK3` 或 `FK4` 开头，Android 端以 `FK3A` 开头。`FKR1` 表示重连码，`FKT1` 表示一次性传输。UDP 配对发现使用 `FP1?` / `FP1!`，一次性传输发现使用 `FT1?` / `FT1!`。蓝牙配对使用 UUID 前缀 `464b5001`，重连使用 `464b4201` 和 `464b4202`。`FKP1` 记录长 63–82 字节，含 56 字节前缀和一个或两个端点（IPv4 占 7 字节，IPv6 占 19 字节）。

桌面应用打开「附近设备」时，Android 可通过邀请端口上的 TLS 1.3 连接回传本次搜索的 16 字节随机编号。专用协议 `flitkin-phone-discover/1` 不发送客户端证书。Android 先用临时邀请编号核对电脑证书，再发送 28 字节邀请编号、手机编号和一个路线字节。路线 `0` 只允许普通局域网范围，路线 `1` 另附本次连接的 32 字节蓝牙证明，遵循蓝牙配对的地址限制。电脑采用连接的实际来源地址。手机原样回复状态 `0`（可见）或 `1`（已邀请）。关闭发现即结束会话。邀请不能批准配对。在手机输入电脑配对码后，仍需另行建立双向认证的配对连接并检查回连。

桌面端 [Tailscale 配对](../../desktop/internal/core/tail_pair.go)仅在开启临时或后台持续发现时，在独立端口 TCP 27485 上绑定本机 Tailscale 地址。发现探测使用临时 TLS 1.3 证书和带随机盐的盲化标识，避免未配对节点采集静态指纹。配对握手从双向 TLS 1.3 密钥材料派生六位确认码与局域网发现密钥，需双端确认，并与 TCP 27484 数据通道严格隔离。

[Android](../../android/src/main/kotlin/com/flitkin/bridge/TailRoute.kt) 加入时发送类型 `2` 的问候消息。桌面端使用类型 `1`，拒绝未知类型。可选的 `flitkin-tail:1:<pin>:<IP>` 二维码只包含 64 位小写十六进制桌面证书指纹和 Tailscale IP，不代表批准。扫码后先核对指纹，再发送问候消息。双方核对确认码、确认并交换保存回执，加入端先保存。局域网发现密钥使用 `FlitKin/5/computer-discovery` 标签。手机尚无局域网地址时，桌面端在记录中写入 `0.0.0.0`，不将其作为连接目标。

临时发现 5 分钟后或接手请求时关闭，确认有独立的 2 分钟期限。已保存配对不代表数据路线可用，需在 TCP 27484 上验证固定身份的探测或已认证的待机连接。按需连接的手机不必保持待机。

局域网通知、Bonjour、蓝牙和重连二维码可以提供候选地址。使用前验证既有身份和允许的路线。地址变化不能授予权限或触发文件重发。浏览器临时分享使用独立的明文 HTTP 通道。

## 传输与回执

```text
Offer = kind:u8 | extensionLen:u16 | TLVs | fields
Entry = nameLen:u16 | size:u64 | name[nameLen]
1 FILE      Entry | [receiptID:16]
2 BATCH     count:u32 | index:u32 | batchID:16 | entries | [receiptID:16]
3 RECEIPT   receiptID:16 | digest:32
4 CLIP_TEXT size:u32
5 CLIP_PNG  size:u32
```

扩展区上限为 1024 字节，仅计算 TLV。清单和正文另行传输。拒绝未知类型。每批含 2–10,000 个文件，索引 0 携带完整清单，后续索引各携带下一个匹配的条目。协商 `batch` 后，符合条件的收件箱投递和共享目录上传附带回执 ID。RECEIPT 只读查询回执。回执文件名占 1–255 字节。手动投递文本和 PNG 的权限与剪贴板同步权限相互独立。

1. 在已核对指纹的数据连接上通过 `OPEN` 和 `READY` [协商扩展](../../desktop/internal/core/batch_transport.go)。只用只读操作探测能力。每次接收正文前检查清单、序号、保存位置和权限。失败时停止批次。
2. 对符合条件且至少 8 MiB 的文件，续传前按 4 MiB 分块用 SHA-256 核对缓存前缀，按确认的偏移量继续，最终仍校验完整文件摘要。见 [Go 数据处理](../../desktop/internal/core/payload.go)与 [Android 批次传输](../../android/src/main/kotlin/com/flitkin/bridge/BatchTransport.kt)。
3. 成功保存后再返回回执。普通投递和共享上传支持时，可用原回执标识及摘要查询丢失的回执。接收端在内存为每个设备保留最近至多 16 条回执，有效期两分钟。重启或过期后结果可能无法确认，禁止自动重发。

本地主动下载校验并保存后，回执丢失不会撤销已保存的副本。完整性校验覆盖实际发送的字节。Android 发送端还会先在本地[校验文件版本](android.md#文件版本校验)，再发出对应的数据块，无需增加协议字段或对端能力。

## 独立权限

目录操作码为 0–13，拒绝其他操作码。协商 `batch` 后，文件传输用 `0x80` 位表示后续请求。根目录行在句柄、名称、大小（−1）和修改时间（0）之后追加 `access:u8`。1、2、3 分别表示 READ、ADD、DROP。隐藏权限未知的根目录。续传要求实际传输连接协商出 `batch`。

操作码 12 使用 23 字节项头。编码 0 表示无正文，1 表示 JPEG，2 和 3 为 WebP 和 AVIF 预留。成功项仅接受长度受限的非空 JPEG。未知失败状态若项头合法、编码和长度均为零，则该项不可用且不重试。拒绝非法项头或长度不一致的响应。

```text
status:u8 | kind:u8 | sourceW:u16 | sourceH:u16 | w:u16 | h:u16 | duration:u64 | encoding:u8 | length:u32
```

[文件夹请求](../../desktop/internal/core/browse.go)重新检查授权、路线和文件身份。媒体区间读取使用操作码 6。流式目录树操作枚举名称和元数据。两条路径执行相同的撤权规则。见[架构](architecture.md)。

操作码 13 使用可读目录句柄，偏移量为零，随后是刷新标记（1 字节，取 0 或 1）、关键词长度（1 字节）和 1～220 字节的 UTF-8 关键词。不得记录关键词。响应包含操作码 13、部分结果标记、已扫描数和匹配数（各 32 位）、返回条数（16 位，最多 256 项）及排序后的结果。每项依次为 16 位字节长度、以 `/` 起始且相对于请求目录的 NFC 路径、64 位大小和 64 位修改时间。整数使用大端序。打开前沿原路线在原授权下重新解析路径，不能将部分遍历当成完整结果。

[剪贴板同步](../../desktop/internal/core/clip_sync.go)使用独立的已认证会话，参见 [Android 帧定义](../../android/src/main/kotlin/com/flitkin/bridge/ClipWire.kt)。分别检查文本、图片、方向和自动复制授权。新增授权不能追溯读取旧副本。交付时复核权限，普通共享最多保留十分钟，定向提示五分钟。正文不进入日志和历史。

剪贴板同步使用 75 字节头。编码 0 表示无编码，1 表示 UTF-8，2 表示 PNG，3 和 4 为 WebP 和 AVIF 预留。提供和拉取内容时必须核对编码及其他元数据。交付前校验内容摘要，并检查 UTF-8 有效性或 PNG 文件签名。

```text
op:u8 | type:u8 | encoding:u8 | id:u64 | epoch:u64 | seq:u64 | age:u64 | size:u32 | hash:32 | bodyLen:u32
```
