# 互联桥命令行

[English](../en/cli.md)

以运行 `flitkind` 的用户执行 `flitkin`。使用 SSH 时在远端终端内执行。请保护本地控制套接字。运行 `flitkin --help` 或在命令后加 `--help` 查看完整参数。

## 安装与检查

下文示例使用安装后的命令 `flitkin`。[Linux 压缩包](linux.md)中的命令行程序就叫这个名字。macOS 应用内的命令行程序名为 `flitkinctl`，Windows 压缩包中则为 `flitkinctl-windows-<arch>.exe`。运行命令行安装脚本后，两者都可用 `flitkin` 调用。

macOS 和 Windows 发行版 ZIP 分别附带 `desktop/install-cli.sh` 和 `desktop/install-cli.ps1`。直接在解压后的目录中执行命令，无需构建。使用源码时，请先构建本机版本。

- **macOS** — **先**执行 `./scripts/macos/install.sh`，**再**执行 `./desktop/install-cli.sh`，这样新建的链接会指向 `~/Applications/FlitKin.app` 内的程序。否则链接可能指向解压目录中的 `dist/`，删除解压目录后就会失效。
- **Linux** — 直接安装压缩包中的独立命令行程序。若要链接本地源码构建的版本，执行 `./desktop/install-cli.sh` 并保留链接指向的程序。
- **Windows** — 在 PowerShell 中执行 `.\desktop\install-cli.ps1`。用 `-Status` 或 `-Uninstall` 检查或移除脚本管理的副本。

在 macOS 和 Linux 上，将 `~/.local/bin` 加入 PATH。若用脚本安装了链接，可给脚本加上 `--status` 检查链接或 `--uninstall` 移除链接。

```sh
flitkin version --json
flitkin status
flitkin devices
flitkin --lang en --help
```

终端输出和 `--json` 中的提示默认跟随系统语言。未设置系统语言变量时，命令行使用应用的语言偏好。可用 `FLITKIN_LANG` 覆盖默认语言，或用 `--lang en`、`--lang zh-CN` 指定单次命令的语言。脚本应根据 `devices[].online`、`error.code` 等字段判断结果，不要匹配提示文本。

## 配对与辨认设备

在交互终端执行 `flitkin pair --nearby`，发现受限时用 `flitkin pair --qr`。另一台电脑可用 `flitkin pair join --nearby` 查找附近的电脑，或用 `flitkin pair join` 手动输入。交互提示中的六位数字可以连写，也可每三位一组，中间加一个空格。核对两端新显示的确认码。邀请两分钟后过期，断开终端前用 Ctrl+C 取消。不要把配对码写入日志或命令历史。

Windows 和 [Linux](linux.md) 上的附近发现还会尝试使用蓝牙，用于广播邀请（`flitkin pair --nearby`）或扫描附近电脑（`flitkin pair join --nearby`）。附近设备能通过蓝牙读取临时编号和局域网地址时，终端会显示提示。扫码配对不会通过蓝牙广播邀请。有多个网卡时，选择手机能访问的局域网地址，或用 `--ip` 指定。

通过 Tailscale 配对时，在接收端执行 `flitkin pair --tailscale`，例如通过 SSH 登录[无桌面 Linux 服务器](linux.md)后执行。加 `--qr` 可为 Android 显示私密二维码。监听就绪后终端立即显示已绑定地址。另一台电脑用 `flitkin pair join --tailscale` 查找设备，或直接指定节点名、MagicDNS 名称或 IP（`flitkin pair join --tailscale ubuntu-server`）。TCP 27485 临时发现持续 5 分钟，收到请求后另有 2 分钟确认。核对并重新输入六位确认码后建立长期信任，启用自动连接。随后通过 TCP 27484 检查数据通道，检查失败不会撤销已保存的配对。

如需后台持续发现，执行 `flitkin pair discoverable on`，用 `flitkin pair pending --json` 查看请求，再用 `flitkin pair accept REQUEST_ID` 或 `flitkin pair reject REQUEST_ID` 批准或拒绝。批准只代表本端同意，对端仍需确认并保存。

可使用设备名、别名或唯一指纹前缀。名称和别名优先精确匹配，无匹配时再忽略大小写。把 `01234567` 换成已核对的前缀。解除配对后，别名仍绑定原身份。新别名不能以 `@` 开头。

所有接受设备参数的命令都可用 `@android`、`@macos`、`@windows`、`@linux`、`@mobile` 或 `@computer` 按系统或类型选择唯一的配对设备。`@mobile` 包括手机和平板。选择器不看名称、图标或在线状态。多台匹配时返回 `DEVICE_AMBIGUOUS`。没有匹配但存在平台未知的潜在同类设备时返回 `DEVICE_PLATFORM_UNKNOWN`，否则返回 `DEVICE_NOT_FOUND`。请核对 `candidates` 并指定已确认的指纹，不要猜测。

```sh
flitkin alias set phone 01234567
flitkin alias list
flitkin ping phone
flitkin reconnect phone
flitkin diagnose phone
flitkin history phone
```

`reconnect` 只提交重连请求，结果需另行核对。用 `flitkin diagnose phone --tailscale` 检查尾网。在共享电脑执行 `flitkin stats --json` 可查看本地扫描、缓存和队列计数。比较同一后台实例的多次采样。

排查预览缓慢时，在共享文件的电脑上对照 `stats.media.first_frame`、`stats.media.duration`（纳秒）和 `cache_hits`、`cache_lookups`。前者计时至首项回复写出，后者统计整批耗时。Android 诊断中的 `folder.preview` 事件会抽样记录选中图片时的状态：`preview_hit` 和 `thumbnail_hit` 表示已有预览图或缩略图，`preview_pending` 表示请求正在进行但暂无可显示的图片，`preview_miss` 表示既无图片也无在途预览。批次的 `ElapsedMS` 包含连接等待、传输和解码。抽样受限流影响，不能当作完整请求计数。

当 `flitkin version --json` 列出的后台能力包含 `tail-auto` 时，`flitkin status --json` 中的 `tail_available` 只表示检测到本机接口，不代表对端可达。按需连接的手机请从 Android 端测试，不必为了电脑端探测而开启远程收件。

用 `flitkin pair discoverable --json` 查询后台持续发现状态，用 `flitkin pair discoverable off --yes --json` 可直接关闭。`flitkin pair pending` 仅在交互终端显示确认码。JSON、`--non-interactive` 和重定向输出均省略确认码，但仍含网络身份信息，请勿公开。

`flitkin devices --online` 包含待机设备。用 `flitkin rename phone "Work phone" --icon android` 更改本机显示的设备名和图标。省略 `--icon` 保留图标，可选 `default`、`laptop`、`workstation`、`linux`、`mac`、`android`、`windows`、`server`、`mini-pc`。`flitkin alias remove phone` 只移除别名；`flitkin forget phone` 经确认后解除配对。

已互相信任的电脑先在**两端**执行 `flitkin route DEVICE auto`，将 `DEVICE` 换成对方的设备名或已核对的指纹。无需重新邀请，互联桥会用原配对身份匹配地址。用 `flitkin reconnect DEVICE` 重试。`flitkin route DEVICE lan` 会停用远程连接；再次启用后可重新验证上次保存的地址。

自动匹配失败时，在邀请方查询地址，再在加入方更新。请替换示例名称和地址。可输入 Tailscale IP；更新后台后也可使用 MagicDNS 名称，例如 `flitkin tail-address inviter files.example.ts.net`。后台验证邀请方身份后才保存。

```sh
flitkin lan-address joiner --json
flitkin tail-address joiner --json
```

```sh
flitkin lan-address inviter 192.168.1.10:40123
flitkin tail-address inviter 100.64.0.10
```

局域网地址只能在电脑离线且允许局域网连接时更新。Tailscale 地址只能在受信任电脑已启用但尚未连上 Tailscale 路线时更新，必要时先执行 `flitkin route inviter auto`。写入地址不再询问确认。对于已配对的 Android 手机，可在终端执行 `flitkin rediscover phone` 显示私密重连二维码。

诊断时可查看 `lan_event.method`、`lan_listener`、`sample.micros`、`sample.peer_ip` 和 `sample.peer_node`。若蓝牙正常但局域网不通，先检查 Wi-Fi、IPv4 和 VPN 路由。Android 缺少 IPv6 默认路由时仍可能使用 IPv4 或同网段 IPv6。先尝试重新连接 Wi-Fi 或改用同一个热点，不要急于重新配对。

## 发送和跟踪

只有一台 Android 设备时可直接执行 `flitkin send --json --timeout 60s -- '@android' './report.pdf'`。同一目标的多个路径放在同一批次。如果需要先预览再后台提交，改用以下示例。把 `JOB_ID` 替换为返回的 `job_id`。

```sh
flitkin send phone ./report.pdf --dry-run --json
flitkin send phone ./report.pdf --wait-online --detach --json
flitkin jobs
flitkin job status JOB_ID
flitkin job wait JOB_ID --timeout 30s --json
```

- `--dry-run` 预览普通发送，无需连接。直接发送给永久配对且仅使用局域网的 Android 设备时，默认最多快速重连 8 秒。`--wait-online` 最多等两分钟上线，`--no-wait` 只尝试一次连接，仍会等待保存回执。两者互斥。
- `--detach` 提交后返回 `job_id` 和 `count`，不代表已送达。递归下载在获取目录树前数量为零。`--timeout` 只限制命令行等待时长。失败时逐文件核对。Ctrl+C、等待超时和断开 SSH 不会取消已提交任务。用 `flitkin job cancel JOB_ID` 请求停止，再确认结果。
- 后台在内存保留最近八项任务，重启后丢失。重新提交前先核对历史和目标目录。

发送完成后，或用 `job status`、`job wait` 查询时，只有 `status: confirmed` 且 `summary.all_confirmed: true` 才表示整批已送达。`summary` 按文件统计 `total`、`confirmed`、`failed`、`uncertain`、`stopped`、`not_started` 和 `running`。仅预览或提交不代表送达。任务顶层 `total` 以字节计，不是文件数。

文件夹打包为 ZIP，默认跳过隐藏项和符号链接。以连字符开头的路径前加 `--`。标准输入可选择命名数据流或以空字符分隔的路径清单。

```sh
printf 'hello' | flitkin send phone - --name hello.txt
find ./artifacts -type f -print0 | flitkin send phone --files-from - --null
```

命名输入会临时缓存到磁盘，最大 64 GiB。路径清单以空字符结尾，最大 8 MiB。每批最多 10,000 项。独立文件达到 50 个、文件夹内文件达到 500 个、文件夹内容达到 512 MiB 或需要 ZIP64 时需确认。预览时查看 `approval_required`。在 `send` 命令中加 `--yes` 可直接确认本批次，也适用于 `--files-from - --null` 管道输入。预览或后台提交不能同时指定 `--timeout`。

可按文件名或对方名称、方向（`sent`、`received`）、状态（`confirmed`、`failed`、`uncertain`、`stopped`）筛选历史。各筛选条件和设备均可省略。`flitkin history delete ID` 经确认后只删除记录，不删除文件。

历史默认返回最近 50 条匹配记录。用 `--limit N` 指定正整数条数，或用 `--all` 查看全部。`total` 是限制条数前的匹配总数，`truncated` 表示是否省略了部分记录。

用 `history[].one_shot` 判断是否为临时传输。临时传输没有对端名称时，`history[].peer` 按命令行语言显示占位名称。文件名和真实设备名保留原文。

```sh
flitkin history phone --limit 10 --search report --direction sent --status confirmed --json
```

## 收件与授权

脚本和 Agent 可用 `--yes` 确认单次操作，无需交互终端。例如 `flitkin folder grant phone ~/results --access read --ttl 1h --yes --json` 会立即授权，请先核对设备指纹、路径和权限。执行 `flitkin inbox accept REQUEST_ID --yes --json` 前，用 `flitkin inbox pending --json` 核对请求 ID 和文件清单。

| 操作 | 命令 |
| --- | --- |
| 查看待处理批次 | `flitkin inbox pending` |
| 60 秒内接收或拒绝 | `flitkin inbox accept REQUEST_ID` 或 `flitkin inbox reject REQUEST_ID` |
| 查看或更改接收目录 | `flitkin inbox dir` 或 `flitkin inbox dir ~/incoming` |
| 更改信任或路线 | `flitkin trust phone trusted` 或 `flitkin route phone auto` |
| 授予一小时只读权限 | `flitkin folder grant phone ~/results --name Results --access read --ttl 1h` |
| 查看授权与活动 | `flitkin folder list phone --json` 或 `flitkin folder activity phone` |
| 撤销授权 | `flitkin folder revoke phone GRANT_ID` |

仅可授权受信任设备。默认 `read`、仅局域网、`1h`。`add` 可读、上传和新建目录，`drop` 仅可投递。期限可选 `10m`、`1h`、`24h` 或 `forever`。使用 `--tailscale` 还需在两端允许远程访问。

用 `flitkin inbox progress --json` 查看最早开始且仍在接收的批次。没有活动批次并不代表已收到。用准确的授权 ID 修改权限，可单独或同时更改访问权限、网络范围和有效期。`--ttl` 的选项与新授权相同，新期限从确认时算起。省略 `--ttl` 会保留原到期时间。暂停不会延长原有效期。将仅投递改为可读可能会公开此前上传的文件。

```sh
flitkin folder update phone GRANT_ID --access read --lan-only
flitkin folder update phone GRANT_ID --ttl 24h
flitkin folder pause phone GRANT_ID
flitkin folder resume phone GRANT_ID
```

## 剪贴板

状态查询不返回剪贴板内容。其余命令需要受信任设备，可用 `--yes` 免交互确认，例如 `flitkin clipboard allow phone direct off --yes --json`。推送发送当前剪贴板内容，拉取会覆盖本机剪贴板。同步需要后台连接有效的剪贴板会话，无桌面 Linux 不提供该功能。

```sh
flitkin clipboard status phone --json
flitkin clipboard allow phone direct on
flitkin clipboard push phone
flitkin clipboard pull phone
```

选择一个权限并指定 `on` 或 `off`。`share-text` 和 `share-image` 会在后台共享后续复制的内容。`receive-text` 和 `receive-image` 控制接收；`auto-copy` 可覆盖本机剪贴板，开启前需允许接收文本。`direct` 允许定向发送。`write-text` 和 `write-image` 控制对方手动写入本机剪贴板的权限（图片仅限手机）。

## 临时传输

请按需选择一种方式，不要自动降级。只能传入普通文件，将地址换成本机局域网 IP。保持终端打开，核对请求后再批准。按 Ctrl+C 关闭会话。临时传输不能像任务一样脱离终端运行。

```sh
flitkin share send --ip 192.168.1.10 ./report.pdf
flitkin share receive
```

发送方显示私密二维码和 `FKT1` 字符串，用于免配对加密传输。请在接收方提示时粘贴字符串，不要写入命令行参数。不要记录取件码或链接。**浏览器分享使用明文 HTTP**：`flitkin share web --ip 192.168.1.10 ./public.pdf` 仅适用于可信局域网中的非敏感文件。请另行核对浏览器下载结果。

## 远程文件

`folder` 管理本机共享，`remote` 操作对方授权的目录。从 `device:/` 开始，使用准确的共享名称。路径请加引号。例如 `flitkin remote ls '@macos:/Docs'` 使用设备选择器，不含 `:/` 的 `@favoriteID` 则指向收藏。远程预览需要对方在线。上传和下载支持 `--wait-online` 或 `--no-wait`，也可像普通发送一样选择 `--dry-run`、`--detach` 或 `--timeout`。

```sh
flitkin remote ls 'phone:/' --json
flitkin remote search 'phone:/Docs' 'report' --json
flitkin remote upload ./report.pdf 'phone:/Docs' --dry-run --json
flitkin remote download 'phone:/Docs/report.pdf'
flitkin remote favorite add 'phone:/Docs'
flitkin remote favorite list phone --json
flitkin remote ls '@favoriteID'
```

搜索匹配文件和文件夹名称。在查询前加 `?` 可模糊匹配。将 `favoriteID` 换成返回的收藏 ID。上传保留已有文件。仅投递授权只接收共享根目录的文件，不能浏览。

下载整个目录前先预览。核对数量和大小后，将 `HASH` 换成预览返回的 `tree_hash`。下载会在接收目录新建文件夹。目录变化时请重新预览。

```sh
flitkin remote download --recursive 'phone:/Docs' --dry-run --json
flitkin remote download --recursive 'phone:/Docs' --tree-hash HASH --detach --json
```

`truncated: true` 表示搜索结果不完整。具备添加权限后可用 `flitkin remote mkdir 'phone:/Docs/Reports'` 创建文件夹。添加收藏需使用明确的设备路径，移除用 `flitkin remote favorite remove ID`。一次下载多个文件时，路径必须属于同一设备且不能使用收藏引用。

## 读取设备列表

`flitkin devices --json` 读取本机快照，不探测对端。可组合使用 `--online`、`--os` 和 `--type` 筛选，例如 `flitkin devices --online --os linux --type computer`。系统和类型筛选均支持 `unknown`。

- 用 `pin` 确认设备身份。本地名称 `name`、已排序的别名列表 `aliases` 和图标 `icon` 都可修改，不要根据名称或图标判断系统。
- `device_type` 为 `mobile`、`computer` 或 `unknown`。`os` 为 `android`、`macos`、`windows`、`linux` 或 `unknown`。两台电脑连接后会保存对方报告的系统，离线也能查看。
- `trust` 为 `trusted` 或 `temporary`。永久信任时 `expires` 为零，临时配对时为到期时间（Unix 毫秒）。信任关系不代表已获得共享目录或剪贴板权限。
- `connection_state` 为 `online`、`standby`、`sleeping`、`parked`、`on_demand`、`offline` 或 `unknown`。要与 `--online` 的筛选结果一致，请读取 `online`。睡眠中的设备可能仍在线。暂停状态表示自动重连的间隔逐步延长后，后台已暂停重试。按需连接不代表当前可达。
- `policy` 为 `lan`、`auto` 或 `tail`。`active_routes` 列出当前观察到的连接（`lan`、`tailscale`），而非路线偏好，列表可能为空。`activity.sending` 和 `activity.receiving` 是布尔值，不代表已收到回执。
- `presence.standby`、`presence.sleeping` 和 `presence.parked` 可同时为真。可选的 `presence.lan_issue` 和 `presence.tail_issue` 是本地化提示。列表不包含原始地址和诊断样本。

## 脚本结果

所有命令的 `--json` 均输出一个对象，使用 `schema_version: 1` 和 `snake_case` 字段。例如权限 `receive-text` 对应 `permissions.receive_text`。退出码 0 表示请求的操作成功，也可能只是预览或提交。参数错误返回 2，其他错误返回 1。按 `error.code` 判断。参数错误且命令可识别时，`hint` 提供对应的用法。设备名和路径只作数据处理，避免记录私密 JSON。

`--json` 隐含 `--non-interactive`，两者都不代表同意操作。以下命令可在 `--` 前加 `--yes`：`trust`、`forget`、`route`、`pair discoverable on|off`、`inbox accept`、`inbox dir PATH`、`folder grant|update|pause|resume`、`clipboard allow|push|pull`、`history delete` 和大批量 `send`。它只代替输入 `yes`，不跳过权限检查。发起或加入配对、`pair accept`、`rediscover` 和临时传输 `share` 仍要求标准输入、输出、错误流都连接终端。

请检查 `flitkin --help` 和后台 `capabilities`，不要只看版本号。字段名区分大小写：

| 操作 | 字段 |
| --- | --- |
| 设备与路线 | `devices[].pin`, `devices[].presence.standby`, `devices[].policy` |
| 任务 | `job_id`, `target.pin`, `summary.all_confirmed`, `files[].status`, `files[].history_saved`, `active.bytes` |
| 历史 | `history[].id`, `batch_id`, `direction`, `status`, `bytes`, `elapsed_ms`, `history_saved` |
| 请求与授权 | `offer.id`, `offer.files[].bytes`, `requests[].id`, `folders[].id`, `folders[].paused`, `folders[].access`（默认 `read`）, `activity[].action`, `favorites[].id` |
| 接收进度 | `active`, `saved`, `count`, `transferred`, `total` |

`target`、`device` 和 `candidates[]` 使用相同的设备摘要：`pin`、`name`、`aliases`、`os`、`device_type`、`trust`、`online`、`connection_state`、`policy`。更改设备设置、操作剪贴板、管理文件夹授权、处理收件请求或删除历史记录成功后，返回 `status` 及对应的 `pin` 或 `id`。

遇到 `TRANSFER_BUSY` 请检查现有任务，不要直接取消。遇到 `ACCESS_REVOKED` 请停止，未重新获得授权时不要重试。

- `WAIT_TIMEOUT` 或 `WAIT_INTERRUPTED` 表示等待中断，请用原 ID 查询。`running` 表示任务在执行，`waiting` 表示仍在等待连接。`OFFLINE_TIMEOUT` 表示后台已停止等待连接。
- `SUBMISSION_UNKNOWN`、`JOB_NOT_FOUND` 或 `RECEIPT_UNCERTAIN` 时核对任务、记录和目标，严禁自动重发。
- 遇到 `APPROVAL_REQUIRED` 时，检查该命令是否支持 `--yes`，否则请使用交互终端。`TRUST_REQUIRED` 表示设备须已受信任，`--yes` 不会自动提升信任级别。出现 `ACCESS_LOST` 或 `FILE_CHANGED` 时先复核授权和源文件。

明确要求 AI Agent 操作已安装的命令行时，可自动加载 `.agents/skills/flitkin-cli/SKILL.md`，不用于源码开发、构建或测试。
