# macOS 与 Linux 附近蓝牙配对排查与改动记录

[English](nearby-bluetooth.md)

测试时间为 2026-12-28 至 2026-12-30，环境为 macOS 27.3.1 与 Fedora 45（Linux `7.3.8-300.fc45.x86_64`、BlueZ `5.88`），并辅以运行同一版 Fedora `7.3.8-300.fc45.x86_64` 内核及原版 `bluetooth.ko`、`hci_vhci.ko` 的隔离 KVM 虚拟机。

互联桥使用低功耗蓝牙（BLE）发现配对邀请，随后桌面端仍通过局域网 TCP、邀请码和身份核验完成配对，两台电脑无需建立系统蓝牙绑定。仅凭配对成功无法判断是蓝牙还是局域网发现了对方。

## 问题汇总与责任边界

| 现象 | 根因 | 责任层 | 当前状态 |
| --- | --- | --- | --- |
| 双方系统弹出六位蓝牙配对确认框。 | 对双模 Mac 调用 BlueZ 通用连接可能误选经典蓝牙。 | FlitKin / BlueZ | 已在 [`scan_linux.go`](../../desktop/internal/beacon/scan_linux.go) 修复：显式选用 LE 承载（`org.bluez.Bearer.LE1`）或复用入站 LE 连接。 |
| Linux 请求 LE 建连但控制器收不到建连命令（`BT_OPEN`、未分配句柄 `0xf00`），或残留 `BT_CONNECT` 阻塞后续全部出站 LE 建连。 | Linux `7.3.8` 的 `hci_abort_conn()` 在 `hci_cancel_connect_sync()` 将排队中的建连任务出队后直接早退，留下 `abort_reason != 0` 的 `hci_conn` 对象。 | Linux 内核 | 上游已在 [`2e9a9a7`](https://github.com/torvalds/linux/commit/2e9a9a7bfe4faa0210d5de8fe8bbfc3334bec64c) 修复。对象一旦泄漏，用户态无法清除；FlitKin 避免在建连中调用高风险的 `Device1.Disconnect`。 |
| 关闭「附近设备」或建连超时后，BlueZ 残留活跃出站 LE 链路，或重试持续返回 `org.bluez.Error.InProgress` 约 41 秒。 | 取消 D-Bus 调用不会取消 BlueZ 进行中的 ATT 建连；挂起期间 `Bearer.LE1.Disconnect` 返回 `NotConnected`；原代码在取消/超时后丢失连接所有权，且断开超时仅 500 毫秒。 | FlitKin / BlueZ | FlitKin 现通过引用计数总线跟踪延迟完成的建连，实时核验配对/承载状态后以 4 秒超时断开自有 LE 链路，并阻止对挂起对端重复建连。对端停播后约 41 秒窗口仍属 BlueZ/内核行为。 |
| Mac 重新出现时反复重放旧邀请、冻结 UUID 下第二次轮换无法发现、或超时抹除中途到达的新信号。 | 原代码重放缓存时刷新了计时、将 `reqID` 永久拉黑进 `stale`、`DeadlineExceeded` 时无条件清空 `lastSeen`，且在 `InProgress` 时直接信任聚合 `ServicesResolved`。 | FlitKin | 已在 [scan_linux.go](../../desktop/internal/beacon/scan_linux.go) 与 [Nearby.swift](../../desktop/mac/Nearby.swift) 修复，并补充私有 D-Bus 回归测试。 |
| Linux 控制器收到广播但从未发起建连，`Device1.UUIDs` 中无任何邀请 UUID。 | BlueZ `5.88` 的 `device_add_eir_uuids()` 在内部 `bredr_state.svc_resolved` 或 `le_state.svc_resolved` 置位后停止写入广播 UUID。 | BlueZ | 上游限制。单向扫描仍受限，继续保留双向主动发起与局域网/二维码回退。 |

## 系统蓝牙配对弹窗

系统弹窗显示的数字与互联桥配对码不同；拒绝系统弹窗后，用户仍能完成互联桥配对。早期测试允许局域网发现。

Mac 日志显示收到经典蓝牙服务发现与数字比对，Fedora 同期记录了对同一对端的免提（Hands-Free）配置文件连接错误，说明经典蓝牙配置文件协商是主要诱因，但日志无法定位到具体单次调用。

LE 发现过滤器不会约束 [BlueZ 通用连接方法](https://github.com/bluez/bluez/blob/5.88/src/device.c) 所选的传输方式。[Linux 扫描器](../../desktop/internal/beacon/scan_linux.go) 现优先复用入站 LE 连接，或在双模对端上显式请求 LE 承载，避免在传输不明确时走通用连接。邀请特征在 [macOS](../../desktop/mac/Nearby.swift) 与 [Linux](../../desktop/internal/beacon/gatt_linux.go) 上保持无需鉴权可读。

## 内核 `BT_OPEN` 与 `BT_CONNECT` 对象残留

### 宿主机故障现象

在早期直连 Mac 的对照测试中，控制器收到了 56 条匹配广播，BlueZ 在 16 秒内未回复 `org.bluez.Bearer.LE1.Connect`，控制器跟踪中没有任何 LE Create Connection 命令。先停止发现再建连并等待 23 秒，同样没有发出任何建连命令。

该残留的出站 `BT_OPEN` 条目（`handle=0xf00`）在一次成功的入站 LE 连接及断开后依然存在。经授权执行一次适配器断电重启后，条目消失，直连约 0.58 秒返回并成功读回 63 字节邀请。FlitKin 绝不自动重置蓝牙适配器。

### 根因分析与虚拟机验证

通过审计 Linux `7.3.8` 源码（`net/bluetooth/hci_conn.c`、`net/bluetooth/hci_sync.c`、`net/bluetooth/hci_event.c`、`net/bluetooth/mgmt.c`）并在运行 Fedora 原版 `7.3.8-300.fc45.x86_64` 内核与 `bluetooth.ko` 的隔离 KVM 虚拟机中复现，明确了精确缺陷链：

1. 另一项同步适配器操作（`StartDiscovery`、`StopDiscovery` 或 `RemoveAdvertising`）正占用 `cmd_sync_work`。
2. 对端可连接广播到达，内核将 `hci_le_create_conn_sync` 排入其后。
3. 在工作线程取出该建连任务前，`hci_conn` 的最后一个引用释放，`hci_conn_timeout()` 调用 `hci_abort_conn(conn, 19)`。
4. `hci_abort_conn()` 写入 `conn->abort_reason = 19`，再调用 `hci_cancel_connect_sync()` 将排队任务出队，触发 `create_le_conn_complete(-ECANCELED)`（仅做 `hci_conn_put()`），并返回 `0`。
5. Linux `7.3.8` 的 `hci_abort_conn()` 在 `hci_cancel_connect_sync()` 返回 `0` 时直接返回 `0`，漏掉 `abort_conn_sync()`，导致 `hci_conn` 以 `abort_reason != 0` 和未分配句柄（`0xf00`）永久留在哈希表中。此后所有常规中止流程因检测到 `abort_reason != 0` 而直接空转返回。

同一缺陷按连接对象创建路径不同，呈现两种状态：

- **出站 `BT_OPEN`（`st=2`、`out=1`、`0xf00`）**：由内核自动建连（`MGMT_OP_ADD_DEVICE` 动作 `0x02` `ALWAYS` → `check_pending_le_conn()` → `hci_connect_le()`）创建，并在 `hci_le_create_conn_sync` 排队期间被 `MGMT_OP_REMOVE_DEVICE` 取消。后续 L2CAP 重试（`hci_connect_le_scan()`）直接复用该 `BT_OPEN` 对象，不启动被动扫描，控制器收到 0 条 `LE Create Connection` 命令；入站 LE 连接会新建独立的外设对象（`role=1`），断开后不影响残留的 `BT_OPEN` 对象。该表现与宿主机历史故障完全吻合。
- **出站 `BT_CONNECT`（`st=5`、`out=1`、`0xf00`）**：由显式 L2CAP 套接字 `connect()`（`hci_connect_le_scan()`）创建，并在 `StartDiscovery` 或 `StopDiscovery` 占用 `cmd_sync_work` 时被关闭套接字取消。收到新广播重试时，未修复内核仍发出 `LE Create Connection`；一旦对端接受建连，`hci_conn_set_handle()` 因 `abort_reason != 0` 拒绝分配真实句柄且不发送 `HCI Disconnect`，留下非扫描态 `BT_CONNECT` 对象，进而阻塞适配器上包括其他无关设备在内的全部出站 LE 建连。

在运行原版 Fedora `7.3.8-300.fc45.x86_64` 的 KVM 虚拟机中，依次验证了 `MGMT_OP_DISCONNECT`、`MGMT_OP_UNPAIR_DEVICE`、`MGMT_OP_REMOVE_DEVICE`、`MGMT_OP_STOP_DISCOVERY`、新 L2CAP 建连与关闭、入站 LE 建连与断开以及超时等待，**均无法清除**已泄漏的 `BT_OPEN` 或 `BT_CONNECT` 对象。只有 `MGMT_OP_SET_POWERED 0`（经由 `hci_disconnect_all_sync()` → `hci_abort_conn_sync()` 绕过 `hci_abort_conn()` 守卫）将其清空。

**应用层责任边界与历史归因说明**：显式 LE 接口（`Bearer.LE1.Connect`、`Adapter1.ConnectDevice`）直接创建的是扫描态 `BT_CONNECT` 而非 `BT_OPEN`。但即便对端未配对，BlueZ `5.88` 仍可能因双模设备的 `device_update_last_used()`（此前偏好经典蓝牙）或配置文件探测间接启用内核自动建连（`MGMT_OP_ADD_DEVICE` `0x02`），并在随后将未配对设备标为 temporary 时下发移除。由于宿主机最初的 `BT_OPEN` 对象在开启监控前已存在，其历史初次触发路径仍不可唯一归因。上游 Linux commit [`2e9a9a7`](https://github.com/torvalds/linux/commit/2e9a9a7bfe4faa0210d5de8fe8bbfc3334bec64c) 移除了 `hci_abort_conn()` 的早退并在 `conn->abort_reason` 已置位时拒绝建连回调，需要包含该修复的内核才能彻底避免泄漏。

## BlueZ 取消行为与为何不采用 `Device1.Disconnect`

macOS 与 Fedora（`BlueZ 5.88`、`Linux 7.3.8`）真机对照实验验证了以下行为：

- 取消 Go 上下文或关闭 D-Bus 连接**不会**让 BlueZ 取消进行中的 ATT 建连。修复前，首轮取消测试中有 5/7、后续短取消对照（`BT_CONNECT` 后 10–200 毫秒取消）中有 3/3 在扫描进程退出后仍建成了有效的出站 `BT_CONNECTED` 孤儿连接。
- 在 `LE1.Connect` 仍挂起时调用 `org.bluez.Bearer.LE1.Disconnect` 会返回 `org.bluez.Error.NotConnected`（3/3 复现），因 BlueZ 先检查 `le_state.connected`。若对端已停播，后续重试持续返回 `org.bluez.Error.InProgress`，约 41 秒后由内核超时正常清理 `BT_CONNECT`。
- 在发现已停止时调用通用的 `org.bluez.Device1.Disconnect` 会立刻关闭挂起的 `device->att_io`，在 19–31 毫秒内清掉 `BT_CONNECT`（停播对照 1/1，持续广播对照 3/3）。但 FlitKin **不能**将 `Device1.Disconnect` 用作常规取消手段：
  1. 在未修复的 Linux `7.3.8` 上，当 `StopDiscovery`（或移除广播）占住 `cmd_sync_work` 时关闭挂起 L2CAP 套接字，会直接触发 KVM 虚拟机中已复现的 `BT_CONNECT` 永久泄漏。
  2. 在双模设备上，`Device1.Disconnect` 会断开全部配置文件并安排同时断开经典蓝牙与 LE 承载，可能误断无关的音频或 HID 设备连接。

## BlueZ 轮换邀请时的 `Device1.UUIDs` 冻结

[BlueZ 5.88](https://github.com/bluez/bluez/blob/5.88/src/device.c#L2497-L2510) 在 `device_add_eir_uuids()` 中以 `dev->bredr_state.svc_resolved || dev->le_state.svc_resolved` 作为守卫。这两个内部标志不同于 D-Bus 的 `ServicesResolved` 属性（读取 `svc_refreshed`），因此已断开且未配对的设备可以对外报告 `ServicesResolved=false`，同时仍忽略所有新广播的 UUID。

在真机轮换对照中，Linux 读完邀请 1 并断开后，Mac 切换广播邀请 2；持续扫描 8 秒期间，BlueZ `5.88` 的 `Device1.UUIDs` 始终仅保留邀请 1。手动对该未配对已断开对象调用 `Adapter1.RemoveDevice`（耗时 9 毫秒）后，BlueZ 在 169 毫秒后即发现邀请 2。FlitKin **不会**自动调用 `RemoveDevice`，因为该接口是全局破坏性操作，会清除存储的设备状态、断开双模连接，并在与配对竞态时删除系统绑定。

发现设备使用 `ServiceUUIDs`。Apple 的 `CBPeripheralManager.startAdvertising` 仅接受本地名称与服务 UUID，无法自定义 `ServiceData` 或 `ManufacturerData`。测试所用的 Fedora 适配器未提供 `org.bluez.AdvertisementMonitorManager1`。

- **旧邀请 UUID 仍可见**：FlitKin 在距实际读取超过 [10 秒有效期](../../desktop/internal/beacon/pair_beacons.go) 后重读 GATT，并不再永久拉黑旧提示，保证同一冻结 UUID 下多次轮换都能刷新。
- **没有任何邀请 UUID 可见**：FlitKin 不会仅凭 RSSI 拨号未知设备，继续依赖双向主动建连（由 macOS 或 Android 连接 Linux 外设 GATT）以及局域网/二维码回退。

## 应用层已实施改动

### Linux（`desktop/internal/beacon/scan_linux.go`、`desktop/internal/beacon/beacon_linux.go`）

- **异步建连所有权与延迟收尾**：出站 `Connect` / `ConnectDevice` 改为在引用计数总线（`scanBus`）上发起异步调用（`Go`），并配合包级挂起追踪器（`pendingOps`）。取消 `ScanPairs` 或触发 `scanReadTimeout` 时，立即停止向界面汇报并调用 `StopDiscovery`，不在挂起期间调用 `Device1.Disconnect`。若该挂起建连在 `scanPendingGrace`（45 秒）内延迟完成，后台清理会等待同一设备上正在进行的 GATT 读取结束、实时复核状态，再通过自有 LE 承载断开。
- **断开前实时复核**：自有断开前核验 `Device1.Paired`、`Device1.Bonded`、`Bearer.LE1.Paired`、`Bearer.LE1.Bonded`、设备代次、实时连接状态。通用连接还需核对 `Bearer.BREDR1.Connected`。一旦发现已配对、已绑定、已移除或状态不确定，即按保守策略跳过断开。
- **符合实测耗时的清理超时与可取消扫描槽**：将 `disconnectDevice` 超时由 500 毫秒提升至 4 秒（`scanDisconnectTimeout`，覆盖实测 1.85–2.69 秒的 BlueZ LE 断开耗时），将 `stopDiscovery` 与 `unregister` 超时提升至 2 秒，并将不可取消的 `scanLock` 互斥锁改为响应上下文取消的通道槽位（`scanSlot`）。
- **`InProgress` 下的实时 LE 校验**：`waitServicesResolved()` 在非本端主动建连时要求存在活跃 LE 连接才接受聚合 `Device1.ServicesResolved`，避免双模设备的经典蓝牙服务解析触发过早读取 GATT。
- **按读取时刻过期缓存、多次轮换与超时保鲜**：按 `(device, uuid)` 区分绝对读取时间 `readAt` 与重放冷却 `replayedAt`，防止持续 RSSI 将旧缓存无限续期；用会过期的提示映射替代永久 `stale[reqID]` 黑名单，支持同一冻结 UUID 下多次轮换；`DeadlineExceeded` 时保留中途到达的 RSSI 信号，阻止对挂起对端重复建连，并正确处理 `InterfacesRemoved` 与属性失效事件。

### macOS（`desktop/mac/Nearby.swift`）

- **外设重置恢复**：在 `.unknown`、`.resetting` 及错误状态下重置 `adding` 与 `status`，并守卫迟到的 `didAdd`/`didStartAdvertising` 回调。
- **中心端读取时间缓存与取消隔离**：缓存记录改为按绝对读取时间 `readAt`（10 秒过期，与 Linux 对齐）；对正在异步取消连接的外设实施隔离直至收到 `didDisconnectPeripheral` / `didFailToConnect`（上限 2 秒），防止旧连接的延迟断开回调中止新一次尝试。

## 验证记录

1. **私有 D-Bus 回归测试（`desktop/internal/beacon/scan_linux_test.go`）**：新增 6 项回归测试，分别覆盖取消后延迟 LE 建连清理、读取期间变为已配对时跳过断开、缓存按绝对读取时间过期及冻结 UUID 多次轮换、超时保留中途 RSSI 信号、`InProgress` 必须等待实时 LE 连接再解析、以及挂起期间阻止重复建连并清理延迟完成。全部 6 项在修复前均稳定复现失败，修复后连跑 3 轮全量测试全部通过。
2. **跨平台构建与静态检查**：完成 [Nearby.swift](../../desktop/mac/Nearby.swift) 的 `swiftc -typecheck`、覆盖 `darwin` / `linux` / `windows` 的 `go vet ./...`、`go test -race -count=1 ./internal/beacon` 以及全量 `(cd desktop && go test ./...)`。
3. **真机验证（macOS ↔ Fedora 45，临时身份、未配对）**：在保持存活的进程中运行更新后的 Linux 扫描器（模拟桌面窗口关闭「附近设备」后的进程生命周期），第 1 轮在观察到 `BT_CONNECT` 后 20 毫秒取消，约 0.6 秒后 BlueZ 延迟建成 LE 链路，FlitKin 后台清理逻辑在无任何外部干预的情况下自动断开并在约 3.5 秒时将内核连接表清空为 `[]`；第 2 轮随即正常读回 63 字节邀请并干净断开。

原始蓝牙跟踪记录请保存在本地。对外汇报时只记录版本、角色、耗时与状态迁移，不要包含设备地址、邀请标识、载荷、配对码或密钥。
