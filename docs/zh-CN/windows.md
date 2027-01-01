# Windows 安装

[English](../en/windows.md)

互联桥提供便携桌面程序和用户级后台，命令行按需安装。三者请使用同一个普通 Windows 账号运行。

## 构建与启动

如果下载了 Windows 发行版 ZIP，请解压到新的空目录，跳过构建步骤。包内的 `dist/` 目录已包含单一架构的全部程序。

从源码构建时，请准备 Go 1.27.5 或更新版本和 Git Bash。在仓库根目录用 Git Bash 执行下列命令。

```sh
./build.sh windows
```

在 `dist` 中选择架构，x64 用 `amd64`，Windows on ARM 用 `arm64`。以下程序须保留原名并放在同一目录。用所选架构替换 `<arch>`。

- `flitkin-windows-<arch>.exe` 打开窗口。
- `flitkind-windows-<arch>.exe` 在后台运行，由窗口按需启动。
- `flitkinctl-windows-<arch>.exe` 是命令行客户端。

窗口和任务栏使用桌面程序内置的图标。如果升级后任务栏上固定的快捷方式仍显示默认图标，请先取消固定，打开新版桌面程序，再将运行中的应用固定到任务栏。

打开窗口并[配对设备](desktop.md)。关闭窗口后后台继续运行。发现失败时，确认两台设备在专用局域网内可以互访，检查应用的防火墙权限。

后台运行时，任务栏通知区域会显示互联桥图标，有时会收在「显示隐藏的图标」中。单击可打开或切回互联桥。右键菜单显示「互联桥 · 后台运行中」，可选「打开互联桥」或「收件目录」。选择「退出」并确认后，窗口和后台服务都会关闭，正在进行的传输、配对和串流会中断。托盘不需要系统通知权限。

## 系统通知

配对后或在「设置 → 收件提示」点「允许通知」。Windows 通常不会再弹出授权框。互联桥为当前账号注册通知来源和点击操作，系统允许时会发送一条确认通知。若已关闭通知，请检查 Windows「设置 → 系统 → 通知」。管理员策略也可能限制通知。

点击通知会打开互联桥，不会直接打开收到的文件或批准收件请求。请将程序保存在可信目录，移动后需在新位置重新开启通知。移除程序前，可清理 `HKEY_CURRENT_USER\Software\Classes` 下的 `AppUserModelId\FlitKin.Desktop` 和 `flitkin-notice` 两个注册表项。仅在确认两项的 `FlitKinOwner` 均为 `FlitKin.Desktop` 且点击命令指向要移除的程序时删除。

## 可选的蓝牙发现

需要 Windows 10 版本 1703 或更高版本，蓝牙适配器和驱动须支持低功耗蓝牙外设角色。请开启电脑蓝牙，并在 Android 上允许访问附近设备。无需在 Windows 设置中进行蓝牙配对。

打开「附近设备」或运行 `flitkin pair --nearby`。广播启动后，附近设备可读取临时编号和局域网地址，最长两分钟。桌面窗口和 `flitkin pair join --nearby` 还会扫描其他电脑的蓝牙邀请。接受前请核对两端确认码。若不想通过蓝牙广播邀请，请使用 `flitkin pair --qr`。

地址变化后，在手机上点「重新连接」，或运行 `flitkin reconnect phone`，将 `phone` 换成已配对的手机名。即使关闭窗口，后台也可自动广播短时有效的加密重连信息。两端仍需通过网络互访。Windows 无法广播服务时，仍可通过局域网发现和扫码配对。

在「设备管理器 → 蓝牙」中打开蓝牙适配器的「属性 → 详细信息」。如果「蓝牙无线电支持低能耗外设角色」为 `True`，说明驱动报告支持此功能。Windows 仍可能因资源占用或广播数据不完整而无法发布服务。可暂停其他应用的蓝牙广播，再重新查找。

如果仍然失败，请从电脑端设置导出[诊断日志](troubleshooting.md)，查看 `lan.bluetooth` 的 `Stage` 和 `Reason`。其中 `gatt_service` 表示注册服务，`gatt_characteristic` 表示创建特征，`gatt_advertise` 表示启动或维持广播，`gatt_status` 记录 Windows 广播状态事件相关的错误，`gatt_scan` 表示扫描附近的电脑。手机日志无法提供这些信息。

`started_after_abort` 表示 Windows 在启动时短暂报告中止，随后成功启动了广播，无需处理。`advertising_aborted` 表示启动时限已到，Windows 仍报告中止，或广播启动后又中止。

## 文件身份与私有数据

FlitKin 在选择文件时记录卷号和文件 ID，并在发送前复核。如果文件已被替换或无法核实身份，请从支持文件 ID 的磁盘重新选择原文件。

新建的设备密钥、配对记录、诊断导出等私有文件只允许当前 Windows 用户、系统账户（SYSTEM）和本机管理员访问。如果已有文件向其他账户授予了访问权限，FlitKin 会拒绝读取。请在“属性 → 安全”中检查继承的权限，并保留原有设备密钥和配对记录。FlitKin 不会自动改写这些文件的权限。

## 播放共享视频

在[媒体预览](desktop.md#预览图片和播放视频)中点「窗口内播放」，使用 Windows Media Foundation 播放，可用格式取决于本机解码器。也可使用 VLC、PotPlayer 或 mpv。使用便携版播放器时，点「选择本机应用…」，选中播放器的 `.exe` 文件。请确保桌面程序与后台版本一致。

## 可选命令行

在解压后的目录（或源码根目录）打开 PowerShell，先检查是否有同名命令。

```powershell
Get-Command flitkin -ErrorAction SilentlyContinue
```

确认没有冲突后运行安装脚本。它将 `dist\flitkinctl-windows-<arch>.exe` 复制到 `%LOCALAPPDATA%\Programs\FlitKinCLI\flitkin.exe`，按需更新用户 PATH。

```powershell
.\desktop\install-cli.ps1
.\desktop\install-cli.ps1 -Status
```

核对发行包来源、校验和和发行说明中的签名状态。Windows 发行使用 `unsigned`（未签名）或 `azure`（已签名）模式。若系统策略阻止 `desktop/install-cli.ps1`，请保留原策略，直接运行 `dist\flitkinctl-windows-<arch>.exe`。

新开终端，执行 `flitkin version` 和 `flitkin status`。如果后台不可用，请先启动桌面应用。详见[命令行指南](cli.md)。

## 更新或移除

请先完成传输，关闭窗口并停止 `flitkind` 进程。请一起更新桌面程序和后台。

如果使用脚本管理命令行，安装脚本会记录 CLI 可执行文件的原始绝对路径。

- **路径不变**：在更新后的目录运行 `.\desktop\install-cli.ps1`，无需先卸载。
- **路径变更**：如果旧目录中的可执行文件仍在，请先在旧目录运行 `.\desktop\install-cli.ps1 -Uninstall`，避免出现 `Another checkout manages this installation.` 错误。然后在新目录运行 `.\desktop\install-cli.ps1`。

如需移除脚本管理的命令行，请在解压后的目录（或源码根目录）执行 `.\desktop\install-cli.ps1 -Uninstall`。若要删除该目录，请先完成卸载。仅移除自己安装的便携程序，保留配置目录和已接收文件。停用设备前先撤销授权。
