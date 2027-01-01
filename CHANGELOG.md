# Changelog · 更新日志

## Unreleased · 尚未发布

The first open-source releases keep their internal version numbers. Desktop and Android ship separately.

首次开源发布沿用内部版本号。桌面版和 Android 版分别提供下载。

### Desktop 6.3.0 · 桌面版 6.3.0

Send files to several devices at once, share clipboard text and images, or play a video directly from a shared folder. Pair devices by comparing a six-digit code. No FlitKin account or cloud storage is required.

- **Find and send files.** Search local folders, transfer history and readable shares on trusted devices by name. Adding a folder to local search does not share it. Review files before forwarding them from history.
- **Connect across networks.** Trusted computers can find each other over Tailscale without a shared LAN. Temporary discovery lasts up to five minutes. Each request gets two minutes for confirmation. Pairing and the data connection have separate results.
- **Receive reliably.** FlitKin checks that the destination can save files and keeps completed downloads in history even if a receipt is lost. If browser approval times out, request it again before the link expires.
- **Update between transfers.** The daemon defers updates while receiving a batch, including between files. The macOS and Linux installers check the running service before stopping it. Linux also verifies installed files against the manifest.

**Downloads:** Choose the Universal ZIP for macOS 13+, or the `amd64` or `arm64` archive for Windows 10/11 or Linux. For a server without a desktop, use `linux-headless`; its installer explains remote setup and how to keep the service running after logout. Check `SHA256SUMS` before extracting to an empty directory. The Mac app is ad hoc signed and not notarized. Windows binaries are unsigned. Gatekeeper or SmartScreen may prompt you on first launch.

#### 简体中文

一次把文件发给多台设备，在设备间共享剪贴板文字和图片，也可以直接播放共享文件夹里的视频。配对时在两端核对六位验证码，无需注册互联桥账号或使用云盘。

- **搜索与转发。** 按名称搜索本机目录、传输记录和受信任设备上可读取的共享目录。添加到本机搜索的目录不会自动共享。从传输记录转发前，可以先核对文件。
- **跨网络连接。** 受信任的电脑不在同一局域网时，也能通过 Tailscale 找到对方。临时发现最长开放五分钟，每次请求另有两分钟确认时间。配对和数据连接分别显示结果。
- **接收文件。** 接收前先检查目标位置能否保存文件。即使回执丢失，已下载的文件仍会留在传输记录中。浏览器下载等待批准超时后，只要链接仍有效，就能重新申请。
- **避开传输时段更新。** 后台服务会等整批文件接收完毕再更新，不会在两份文件之间中断服务。macOS 和 Linux 安装程序停止服务前会先核对运行中的进程，Linux 还会按清单逐一校验已安装的文件。

**下载：** macOS 13 及以上选择通用版 ZIP；Windows 10/11 和 Linux 按架构选择 `amd64` 或 `arm64`。无桌面的服务器请选 `linux-headless`，安装程序会说明如何远程配置，以及退出登录后如何保持服务运行。请先用 `SHA256SUMS` 校验，再解压到空目录。Mac 应用采用 ad hoc 签名，未经 Apple 公证；Windows 程序未签名。首次启动时，Gatekeeper 或 SmartScreen 可能会提示风险。

### Android 5.2.0

Use the Android share sheet to send files to a computer, browse its shared folders, or pair over Tailscale with an address or QR code. Clipboard items can arrive automatically. Sending from the phone requires an explicit action because Android restricts background clipboard access.

- **Send the file you selected.** FlitKin checks each block before sending it. If the document changes between recipients or retries, remaining sends stop and earlier receipts stay intact. A confirmed batch can continue even if saving local history fails.
- **Manage downloads.** If removing a matching partial download would free enough space, FlitKin asks before deleting it.
- **Return to a video.** Leaving the app pauses playback. When you return to a local video, FlitKin checks that it is unchanged and still accessible. Tap **Play** to continue.

**Install:** On Android 12 or later, verify `FlitKin-5.2.0-android.apk` against `SHA256SUMS`. The notices ZIP is not an installer. The app ID is `com.flitkin.bridge` and `versionCode` is 92.

**Upgrading an internal build:** Public APKs use a dedicated release key and cannot update a personally signed installation. For an in-place update, use a build signed with the original key. Uninstalling or clearing data can lose pairings. Transfer history uses schema 8; FlitKin does not open, migrate or delete older history databases. If you used the old Linux share shortcut, bind **Send to Linux** again. This does not require pairing again.

#### 简体中文

从 Android 系统分享菜单把文件发到电脑，浏览电脑上的共享目录，或通过 Tailscale 地址或二维码配对。手机可以自动接收剪贴板内容。由于 Android 限制后台读取剪贴板，从手机发送时需要手动操作。

- **确保发送的是选中的文件。** 每个数据块发送前都会校验。如果文档在切换收件人或重试时发生变化，互联桥会停止后续发送，保留此前的回执。即使本机传输记录写入失败，已确认的批次也能继续。
- **管理下载。** 如果删除同一文件未下完的部分就能腾出足够空间，互联桥会先征求你的同意。
- **继续播放视频。** 离开应用时视频会暂停。返回本地视频时，互联桥会重新检查文件是否有变化、是否仍有读取权限。点「播放」即可继续。

**安装：** 需要 Android 12 或更高版本。请用 `SHA256SUMS` 校验 `FlitKin-5.2.0-android.apk`。另附的许可声明 ZIP 不是安装包。应用 ID 为 `com.flitkin.bridge`，`versionCode` 为 92。

**从内部版本升级：** 公开版 APK 使用独立发行密钥，不能覆盖安装到个人签名版上。要保留现有安装，请使用原密钥签名的构建进行升级。卸载或清除数据可能导致配对丢失。传输记录使用第 8 版数据库结构，不会打开、迁移或删除更早版本的历史数据库。曾用旧版 Linux 分享入口的用户需要重新绑定「发送到 Linux」，无需重新配对。
