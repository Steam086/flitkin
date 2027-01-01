# Linux 用户安装

简体中文 | [English](../en/linux.md)

从源码构建时，在仓库根目录运行 `./build.sh linux` 或 `./build.sh linux-headless`，从 `dist/` 选择匹配架构的压缩包。

正式发布的桌面包名为 `FlitKin-<version>-linux-<arch>.tar.gz`，无桌面包名为 `FlitKin-<version>-linux-headless-<arch>.tar.gz`。对照 `SHA256SUMS` 核验后，按下方相同步骤解压和安装。

压缩包中的 `INSTALL.md` 和 `CLI.md` 是英文指南，`INSTALL.zh-CN.md` 和 `CLI.zh-CN.md` 是简体中文指南。

包内的 `flitkin` 是独立 CLI，不依赖 macOS 的 `.app`，也不需要运行源码目录的 `install-cli.sh`。如果此前用源码安装过链接，请先在原仓库执行 `./desktop/install-cli.sh --uninstall`，再切换到安装包。

用普通用户操作，不要用 `sudo` 启动后台。`x86_64` 用 `amd64`，`aarch64` 用 `arm64`。将已核验的发布包解压到新的空目录。若从源码构建，则解压本地生成的 `flitkin-headless-linux-<arch>.tar.gz`（无桌面版）或 `flitkin-linux-<arch>.tar.gz`（桌面版）。在解压后的目录中执行下列命令。先用 `type -a flitkin` 检查同名命令，备份已有文件。不要覆盖其他软件的命令。

```sh
./install.sh
export PATH="$HOME/.local/bin:$PATH"
flitkin status
```

`install.sh` 会将 `flitkin` 和 `flitkind` 安装到 `~/.local/bin/`，将 `flitkind.service` 安装到 `${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/`，并在 `${XDG_DATA_HOME:-$HOME/.local/share}/flitkin/uninstall.sh` 保存一份可随时使用的 `uninstall.sh`。桌面版压缩包还会安装 `flitkin-desktop`，并将 `flitkin-desktop.png` 和 `flitkin-desktop.desktop` 分别装到 `${XDG_DATA_HOME:-$HOME/.local/share}/icons/hicolor/256x256/apps/` 与 `${XDG_DATA_HOME:-$HOME/.local/share}/applications/`。存在用户级 systemd 会话时，脚本会自动重载并启用 `flitkind`，启动失败则自动回滚；没有用户级 systemd 时，脚本仍会安装文件，随后可手动启动 `~/.local/bin/flitkind`。

如希望不通过 `install.sh` 手动安装，可自行将上述文件复制到对应目录，再执行 `systemctl --user daemon-reload && systemctl --user enable --now flitkind`。手动安装不会生成 `install.env` 清单，后续升级和卸载也须手动完成。

使用桌面版时，请保留 `flitkin-desktop` 这个文件名，从应用菜单打开 **FlitKin 互联桥**。Wayland 桌面会根据同名的 `.desktop` 启动项查找任务栏图标。如果启动项找不到程序，请确认桌面会话的 `PATH` 包含 `~/.local/bin`，然后注销并重新登录。

桌面版关闭窗口后，后台仍会运行。KDE Plasma 的系统托盘支持互联桥使用的 StatusNotifierItem 协议。GNOME 通常需要启用 [AppIndicator 扩展](https://extensions.gnome.org/extension/615/appindicator-support/)。单击图标可打开或切回互联桥；部分桌面会先弹出菜单。右键菜单显示后台运行状态，可选「打开互联桥」或「收件目录」。选择「退出」并确认后，窗口和后台服务都会关闭，正在进行的传输、配对和串流会中断。没有托盘或使用无桌面版时，后台照常运行，可用 `flitkin status` 查看状态。确认退出后，重新打开已安装的桌面版时，若用户级 systemd 可用，程序会通过匹配的用户服务启动 `flitkind`。若启动被拒绝，先用 `systemctl --user status flitkind` 检查服务状态。

将 `PATH` 设置加入自己的 Shell 启动文件。在有用户级 systemd 的 SSH 会话中执行。用 `journalctl --user -u flitkind` 查看服务日志。若要注销所有会话后继续运行，可按本机策略用 `loginctl enable-linger "$USER"`，这会影响该用户的所有服务。如果仅为互联桥启用了此功能，可用 `loginctl disable-linger "$USER"` 恢复。没有用户服务时可在独立会话中前台运行 `~/.local/bin/flitkind`，该进程退出即中断任务。

## 桌面通知

在「设置 → 收件提示」点「允许通知」，为当前用户开启提醒。桌面通知服务需要在当前用户的会话 D-Bus 上运行。可以发送测试通知，分别开关收件和请求提醒，或点「关闭通知」。

若桌面支持通知操作，点通知会打开互联桥。请在窗口内确认收件或配对请求。通知中不会显示文件名或配对码。桌面通知服务不可用时，窗口内的收件卡片和文件传输仍可使用。无桌面版不发送桌面通知。

## 配对无桌面服务器

**通过 Tailscale：** 两端加入同一尾网后，在服务器的私密 SSH 终端执行：

```sh
flitkin pair --tailscale --qr
```

在另一台电脑打开「添加设备 → Tailscale」，或用服务器节点名或 IP 替换 `flitkin pair join --tailscale ubuntu-server` 中的 `ubuntu-server`。Android 选择「其他配对方式 → 通过 Tailscale 配对」，扫描终端二维码或输入 IP。无需先连同一局域网。保持终端开启，核对两端六位确认码，按提示重新输入。发现窗口为 5 分钟，收到请求后另有 2 分钟确认。

**已经配对？** 无需重新配对。在服务器执行 `flitkin devices`，核对设备后用其名称、别名或指纹前缀替换 `flitkin route DEVICE auto` 中的 `DEVICE`。另一台电脑选择「自动」，或在手机添加 Tailscale。电脑之间可执行 `flitkin diagnose DEVICE --tailscale`，按需连接的手机请从手机端测试。配对成功却无法传输时，除了配对端口 TCP 27485，还要检查数据端口 TCP 27484。无桌面安装脚本在能查询时显示 systemd linger 状态，不会自动修改。退出最后一个 SSH 会话后，请再检查服务是否可用。

如需共享已有的专用目录，执行 `flitkin folder grant DEVICE ~/results --access read --tailscale --ttl 1h`。只有确实需要长期开放、直到手动撤销时才用 `--ttl forever`。

**通过局域网：** 执行 `flitkin pair --qr` 或 `flitkin pair --nearby`，后续步骤见[命令行指南](cli.md)。偶尔互传可选 `temporary`。两种方式都不需要图形桌面。不要转发或共享后台的本机控制套接字。

## 剪贴板同步

在 Wayland 会话中运行 `flitkind`。打开受信任设备的「连接方式 → 剪贴板同步」，分别选择要共享或接收的文本和图片。开启共享后只会同步新复制的内容。若只想发送当前内容，仅启用定向发送，在设备页按 Ctrl+Shift+J。互联桥会跳过文件列表和来源应用标记为敏感的内容。

如果看不到同步选项，在桌面终端运行 `wayland-info | grep data_control_manager`。同步需要 `ext_data_control_manager_v1` 或 `zwlr_data_control_manager_v1`。后台启动时会检查协议支持。如果后台早于图形登录启动，请等传输完成后，在 Wayland 会话中运行 `systemctl --user restart flitkind`。若两个协议都不支持，仍可用 `wl-clipboard` 提供的 `wl-copy` 手动写入剪贴板，需单独授权。X11 和无桌面会话不支持同步。

## 可选的蓝牙发现

「附近设备」和 `flitkin pair --nearby` 可通过蓝牙发布临时编号和局域网地址，最长两分钟。附近的 Android 手机和运行 macOS、Windows 或 Linux 的电脑可以读取这些信息。桌面窗口和 `flitkin pair join --nearby` 也会通过蓝牙扫描其他电脑的邀请。接受前请核对两端确认码。想单独出示邀请、不广播发现信息时，使用 `flitkin pair --qr`。

广播需要已开启且支持外设角色的低功耗蓝牙适配器，且当前用户有权通过系统 D-Bus 向 BlueZ 注册广播和 GATT 服务。扫描需要已开启且支持中心角色的适配器及 BlueZ 扫描权限。请在 Android 上允许访问附近设备。无需图形会话，也无需在系统设置里进行蓝牙配对。蓝牙关闭或不可用时，仍可通过局域网发现和扫码配对。

换网后，在手机上点「重新连接」，或运行 `flitkin reconnect phone`，将 `phone` 替换为设备名。即使没有桌面窗口，后台也可为离线手机自动发布短时有效的加密重连信息。两端仍需通过网络互访。重启 BlueZ 或重新插入适配器后，请重新查找或再次请求连接。

## 共享视频播放与封面

在桌面窗口内播放需要 GStreamer 1.x、基础插件、HTTP 读取插件和视频对应的解码器。也可以选择 mpv 或 VLC，支持两者的 Flatpak 版本。播放器需要能访问本机回环地址。无桌面版后台共享视频无需安装播放器或启动图形会话。

共享视频时，Android 和桌面客户端可以按需请求封面，无需下载整部视频。后台先尝试视频内嵌封面，再查找已有的 freedesktop 缩略图，最后才抽帧。解码内嵌封面和抽帧都需要支持文件描述符输入的 `/usr/bin/ffmpeg`、`/usr/bin/bwrap`、`/usr/bin/prlimit`、`/usr/bin/nice` 和用户命名空间。识别内嵌封面、读取尺寸和时长需要 `/usr/bin/ffprobe`，仅抽帧时可不安装。若无法隔离解码进程且没有合适的缓存缩略图，客户端会显示视频图标，仍可播放。请保留系统安全限制。

## 更新、切换与卸载

- 用 `flitkin jobs` 查看任务。等传输结束、处理完收件请求、结束配对和播放后，关闭桌面窗口。离线备份配置。若手动启动过 `flitkind`，更新或卸载前先将它停止。同一配置只能有一个后台进程。
- 更新或切换版本时，将目标压缩包解压到新目录，运行 `./install.sh`。脚本用 `sha256sum` 或 `shasum` 按 `${XDG_DATA_HOME:-$HOME/.local/share}/flitkin/install.env` 逐项核对文件。清单缺失或不完整时，脚本拒绝替换已有文件。文件发生改动时，操作也会停止。先备份自己的改动，再还原已安装版本的文件。切换到无桌面版只会移除清单中的桌面文件。
- 在用户级 systemd 下，安装器会检查重启后的服务。若原服务正在运行并且可读取，还会比对更新前后的指纹。原服务已停止或需要手动启动时，请在传输前自行核对指纹。若回滚不完整，保留提示中的私有备份目录并检查失败步骤。保留当前身份和备份后发生的变更。
- 卸载时，在解压目录运行 `./uninstall.sh`，也可运行 `${XDG_DATA_HOME:-$HOME/.local/share}/flitkin/uninstall.sh`。使用 systemd 时，脚本会核对进程号，停止并禁用服务，确认控制套接字消失，移出 `${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/flitkind.service` 后执行 `systemctl --user daemon-reload`。若有报错，请先处理再重试。卸载保留 `${XDG_CONFIG_HOME:-$HOME/.config}/FlitKin` 和收件文件。请妥善保护私钥，重新安装前撤销不再需要的授权。
