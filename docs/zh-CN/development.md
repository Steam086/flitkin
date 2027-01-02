# 开发指南

[English](../en/development.md)

先查看[构建环境](installation.md)、[架构](architecture.md)与[协议](protocol.md)。在仓库根目录执行命令。测试身份和临时文件应与正在使用的应用隔离。

## 本地检查

根据改动选择检查。新文档先加入 Git 暂存区，使路径检查能识别。文档检查还会在临时目录组装 Linux 离线指南。

```sh
python3 scripts/check-source.py
python3 scripts/check-docs.py
python3 -B -m unittest discover -s scripts/tests
(cd desktop && go vet ./... && go test ./...)
(cd android && ./gradlew testDebugUnitTest lintDebug)
./desktop/tests/install-cli.sh
./desktop/tests/linux-install.sh
```

并发改动在 `desktop/` 下执行 `go test -race ./...`。桌面 UI 改动须遵守[交互测试规范](../maintainers/ui-guidelines.md)。安装脚本改动先构建 macOS 应用，再执行 `python3 scripts/macos/test-install.py`，使用临时用户目录验证迁移与回滚。

## 图标规范

- 复用现有图标。新图标用 24 × 24 画布、圆头圆角描边，常规线宽 Android 1.75–1.8，桌面 1.65。
- 普通入口和列表用无底色线条图标（Android 用 `LeadingIcon`）。文件按类型着色，收发箭头放在设备名前，大字号和读屏保留文字方向。
- 设备头像和接收状态保留浅色底托。网格占位图保留双色填充，品牌、播放控件和微小细节可用实心。
- 按实际尺寸检查浅色、深色和大字号，保持点击区域与文字对齐。

## 跨端测试

准备 JDK 17 和 Android SDK。第一条命令通过本机回环地址验证 Android 手机发现、电脑邀请、Tailscale 配对、反向数据通道、共享文件夹权限、图片预览和视频跳转。JDK 17 没有 TLS exporter 接口，因此仅在测试中由 Go 提供本次连接的导出密钥。Android 的密钥导出需另用真机验证。第二条命令需要私网 IPv4 地址，以临时身份测试配对和重连。检查结果，确认用例实际运行且没有跳过。

```sh
(cd desktop && FLITKIN_INTEROP=1 go test -race -count=1 -timeout=400s -run '^TestInterop(Tail|AndroidTailPair|Playback|PhoneDiscovery|FolderAccess)$' ./internal/core)
(cd desktop && FLITKIN_INTEROP=1 FLITKIN_INTEROP_NEARBY=1 go test -race -count=1 -timeout=130s -run '^TestInterop$' ./internal/core)
```

在 Linux 上准备[封面提取工具](linux.md#共享视频播放与封面)，包括 ffprobe 和支持 libx264 的 FFmpeg。用合成文件验证文件描述符访问、带静音双声道音轨的视频元数据、撤权和缓存失效。

```sh
(cd desktop && FLITKIN_TEST_LINUX_VIDEO=1 go test -count=1 -v -run '^TestThumbnailLinux' ./internal/core)
```

在测试设备上检查双向传输、取消、回执丢失、撤销目录和换网。Android 还应测试切换应用、锁屏和解锁，并用固定文件向多台设备发送。记录版本和实际验证过的升级路径。

## 复现性能问题

分开测量 Android 应用启动后首次播放和后续切换视频的耗时。按 `Task` 查看 `stream.session` 诊断记录。`ElapsedMS` 从点击播放、切换视频或确认播放器选择时开始累计。以 `first_frame`（解码器报告开始渲染）而非 `prepared` 衡量首帧耗时。以下两组操作并行进行：

- 串流：`channel` 表示已认证通道就绪，`stream_header` 表示文件版本校验通过，`first_range` 表示收到首个完整数据块，`first_read` 表示首次向播放器交付数据。
- 播放器：`player_source` 表示已设置数据源，`prepared` 表示播放器准备完成，`surface_bound` 表示已为准备好的播放器首次绑定有效的渲染表面。已收到串流数据时，`prepared` 和 `first_frame` 还会附带累计拉取的数据块数量 `Count` 和字节范围 `SizeBucket`。

守护进程的 `stream.request` 从收到文件请求开始计时，`open` 和 `write` 分别表示已打开文件和已发出首个数据块。两端的时钟和任务编号互相独立。诊断记录有频率限制，不能将缺失的样本计为零。

对照版本使用相同硬件、文件系统和样本，分别报告冷启动与预热结果。大目录测试同时记录扫描等待、缓存复核和耗时。缓存命中仍可能产生磁盘访问。

```sh
(cd desktop && go test ./internal/core -run '^$' -bench '^Benchmark(FileBatch|TreeMemory|Stream)' -benchtime=1x -count=3)
(cd android && FLITKIN_SEEK_BENCH=1 FLITKIN_SEEK_SAMPLES=10 ./gradlew testDebugUnitTest --tests '*StreamSeekBenchmarkTest' --rerun)
```

对比两个版本时使用相同的基准测试文件。在 macOS 或 Linux 上运行 ZIP 基准时，临时目录至少需要 256 MiB 可用空间。

```sh
(cd desktop && go test ./internal/files -run '^$' -bench '^BenchmarkArchiveBuild$/^Folders$' -benchmem -benchtime=5x -count=5)
(cd desktop && go test ./internal/core -run '^$' -bench '^BenchmarkFolderSort$/^10000$/^mixed$' -benchmem -benchtime=150ms -count=5)
(cd desktop && go test ./internal/core -run '^$' -bench '^BenchmarkMediaCacheHit$' -benchmem -benchtime=150ms -count=5)
```

- `Folders` 在同一任务中打包 100 个各含一个文件的目录。同时比较每个任务的内存分配量和耗时。各任务独立持有缓冲区和压缩器。
- `BenchmarkFolderSort` 用内存中的同一批 10,000 条记录比较原有比较器与预计算排序键。评估首次排序时应计入 `Index` 的开销。`Size` 和 `Time` 在大小或时间相同时复用名称升序。
- `BenchmarkMediaCacheHit` 在 12 项或 1,024 项缓存中反复访问最久未使用的一项，仅测量查找和更新顺序的开销。实际返回缩略图时仍需复核文件和访问权限。

在相同的文件系统和 CPU 限制下比较搜索性能。索引基准在内存中构建 10 万个文件和 100 个目录的索引，`MiB/retained` 估算垃圾回收后保留的堆内存。提供端基准分别创建 1 万和 10 万个临时文件，通过内存连接测量请求耗时。`First` 在每次请求前清空搜索索引和目录快照缓存，系统页缓存可能已经预热。`Refresh` 重建搜索索引，可能复用目录快照。其余查询命中搜索索引缓存。`MiB/index-est` 是缓存预算的估算值。

```sh
(cd desktop && go test -race -count=1 -run '^Test(Provider|Search|LiveSearch|Ranking)' ./internal/core)
(cd desktop && GOMAXPROCS=4 go test -run '^$' -bench '^BenchmarkProvider(Index|Search)$' -benchmem -benchtime=5x -count=6 ./internal/core)
```

在 Linux 上运行以下目录和封面检查。验证 NTFS3 驱动时，将 `TMPDIR` 设为 `ntfs3` 挂载卷上的可写目录，核对 `TestProviderDirectorySnapshot` 输出的文件系统类型是否为 `0x7366746e`。FUSE 挂载卷会走回退路径。

```sh
(cd desktop && go test -race -count=1 -v -run '^Test(DirectorySnapshotVersionFence|DirectoryTreeSameBatchChange|DirectoryVerificationScope|DirectoryCoarseClock|ProviderDirectorySnapshot|LinuxCache|ThumbnailLinuxExistingCover)' ./internal/core)
(cd desktop && go test -run '^$' -bench '^BenchmarkScanBaseline$/(BrowseFirst|SortedNew|Stream|FindChild)$' -benchmem -benchtime=1x -count=6 ./internal/core)
(cd desktop && go test -run '^$' -bench '^BenchmarkLinuxCachedCover$' -benchmem -benchtime=300ms -count=6 ./internal/core)
```

每个扫描基准都在应用缓存为空时测量包含 10,000 个文件的目录的首次请求。系统页缓存可能已经预热。封面基准读取合成的 256 × 256 freedesktop PNG 并编码为 JPEG，不含视频探测或抽帧。

剪贴板基准自行生成图片，对比重新编码与校验后复用 PNG 的开销。Windows 基准包含 CF_DIB 编码，可在各桌面平台运行。两项基准都不会访问系统剪贴板。

```sh
(cd desktop && GOMAXPROCS=4 go test -run '^$' -bench '^Benchmark(Desktop|Windows)ClipboardPNG$' -benchmem -benchtime=2x -count=5 ./internal/core)
(cd android && ./gradlew testDebugUnitTest --tests '*ClipboardPngTest' --tests '*ClipNoticeTest')
```

在相同的网卡环境下测试后台网络检查。`BenchmarkNetworkMonitor` 将一轮共享扫描与广播服务和各设备分别检查局域网的方式对比；有设备时，后者还包含两次 Tailscale 检查。它衡量的是枚举开销，不代表整个后台服务的 CPU 占用或配对延迟。

```sh
(cd desktop && go test ./internal/core -run '^$' -bench '^BenchmarkNetworkMonitor$' -benchmem -count=5)
```

后台服务每 3 秒检查一次，只有后台监视器共享结果。配对、主动刷新、绑定监听地址和验证路由仍实时查询。测试时先在传输中改变无关网卡，再移除当前使用的地址并检查自动恢复。测量空闲开销时，将后台主进程与媒体子进程分别统计，在相同设备状态下对照窗口是否轮询。

在 Linux 上安装 `dbus-daemon` 后可运行 BlueZ 隔离测试。第一条命令在私有总线上检查 GATT 读写、LE 发现扫描、取消和适配器断开。第二条命令仅限已开启 BLE 适配器的测试机，会通过本机 BlueZ 短暂注册虚构的服务和广播并执行一次并发 LE 扫描，随后清理。

```sh
(cd desktop && go test -race -count=1 ./internal/beacon)
(cd desktop && FLITKIN_TEST_BLUEZ=1 go test -count=1 -v -run '^TestBlueZHardware$' ./internal/beacon)
```

验证 macOS 与 Linux 配对时，选用两台没有系统蓝牙绑定的电脑，使用临时互联桥身份。两端都打开「附近设备」，系统应全程不弹出蓝牙配对请求。输入互联桥邀请码，核对两端的验证码并分别确认。检查系统没有新增蓝牙绑定。实机结果和排查边界见[蓝牙排查记录](../maintainers/nearby-bluetooth.zh-CN.md)。

在允许 TCP 直连、屏蔽发现广播和 mDNS 的测试网络上重复验证。Linux [诊断记录](troubleshooting.md)中，`lan.bluetooth` 事件的 `Stage` 为 `gatt_read` 且 `Status` 为 `ok`，表示扫描器读到了长度符合邀请格式的特征值。还需确认对方出现在列表中且配对成功。验证局域网回退时，恢复广播和 mDNS，在蓝牙不可用的条件下重复配对。

Linux 会尽量复用入站 LE 连接。主动连接时，`gatt_le_connect` 表示尝试使用 LE 专用接口。若 BlueZ 未提供该接口，FlitKin 可对随机地址或声明仅支持 LE 的设备使用 `gatt_legacy_connect`，也可对公共地址使用 `gatt_adapter_connect` 显式指定 LE。如果系统没有提供任何可指定 LE 的接口，双模设备需要依靠入站 LE 连接或局域网发现。通用连接可能启动经典蓝牙音频服务并触发系统配对。

当警告的 `Reason` 为 `timeout` 时，阶段表示共用的 5 秒时限在哪一步耗尽。连接阶段超时表示 BlueZ 尚未回复，`gatt_resolve` 涵盖等待服务就绪和查找特征，`gatt_read` 表示正在读取特征值。超时期间若没有更新的信号，扫描器会等到收到新的 RSSI 或 UUID 更新才再次连接已断开的设备，同时保留中途到达的新信号，且仍可复用入站 LE 连接。若主动 LE 连接在取消或超时后才完成，扫描器会在保留的总线上继续跟踪，实时核验配对与承载状态后断开自有未配对 LE 连接，而不在建连中途调用 `Device1.Disconnect`。

要验证 Linux 是否主动建连，请在本机查看 LE 连接完成事件，确认 Linux 承担中心设备角色。如果没有发起连接，比较广播中的邀请 UUID 和 BlueZ 的 `Device1.UUIDs`。BlueZ 5.88 可能返回此前解析的服务，导致新邀请不可见。请让两台电脑同时扫描后复测，以便任一端发起连接。请勿分享原始蓝牙跟踪记录。

验证设备重新出现的情况时，让 Linux 保持扫描，在 Mac 上关闭邀请，等待超过 10 秒后重新发起邀请。如果 BlueZ 仍列出上一次的邀请 UUID，超过 10 秒读取有效期后重新发现设备应再次读取 GATT，且多次轮换也应能使用新邀请。如果 BlueZ 没有列出任何邀请 UUID，Linux 会等待入站 LE 连接或通过局域网发现设备。

如果 BlueZ 收到了连接请求，但控制器始终未收到 LE 建连指令（或重试建连后阻塞了新的出站 LE 连接），请检查是否有长期停留在 `BT_OPEN` 或 `BT_CONNECT` 且没有有效连接句柄的条目。记录内核版本，并核对是否包含[上游针对取消建连的修复](https://github.com/torvalds/linux/commit/2e9a9a7bfe4faa0210d5de8fe8bbfc3334bec64c)。在未修复内核上，只有重启适配器供电才能清除已泄漏的条目，仅凭残留条目本身也无法确定其最初成因。

在已开启蓝牙且支持 BLE 外设角色的 Windows 测试机上，用 Git Bash 执行以下命令。测试通过 WinRT 分别短暂发布模拟配对（只读）和重连（读写）的虚构 GATT 服务，随后停止广播。失败时请查看输出的阶段和原因。常规 Windows 测试使用模拟接口。

```sh
(cd desktop && FLITKIN_TEST_WINRT=1 go test -count=1 -v -run '^TestWindowsHardware$' ./internal/beacon)
```

注册成功仍需验证无线发现。使用专用 Android 设备检查附近配对和地址变化后的重连，再关闭蓝牙验证局域网回退。[Docker](docker.md) 部署需分别验证两种 Compose 配置。

## 构建目标

各平台原生运行环境、测试包下载、签名和发布标签见 [GitHub Actions 与发布](releases.md)。

在 Apple Silicon 上只构建 Mac 应用时，运行 `./build.sh darwin`。签名选项和安装步骤见 [macOS](installation.md#macos)。运行 `./build.sh` 查看构建目标。`./build.sh android` 运行单测并构建使用本地密钥签名的 Android release 变体 APK。公开发行版使用单独的签名密钥。`./build.sh universal` 包含两种 Mac 架构。`./build.sh all` 只构建桌面目标，不生成 Linux 压缩包。发行时参阅[发布检查表](../maintainers/release.md)。
