# 构建与安装

[English](../en/installation.md)

在仓库根目录执行命令，按需选择目标。构建和安装分开进行。

使用发布包时，先对照 `SHA256SUMS` 核验文件的 SHA-256，跳过构建步骤。将 macOS 或 Windows 的 ZIP 包或 Linux 的 `.tar.gz` 包解压到**新的空目录**。在解压后的目录中，macOS 执行 `./scripts/macos/install.sh`，Windows 打开 `dist` 中的桌面程序，Linux 按 [Linux 安装指南](linux.md) 操作。Android 直接安装已核验的发行版 APK。

## 环境准备

- 桌面端需要 Bash 和 Go 1.27.5 或更新版本。请确保 `PATH` 中有 `go`。构建 macOS 应用还需在 Mac 上准备 Xcode 命令行工具、`swiftc` 和 `codesign`。
- Android 需要 JDK 17、Android SDK Platform 37（`platforms;android-37.0`）、Build Tools 37.0.0、OpenSSL 和 unzip。将 `JAVA_HOME` 指向 JDK，`ANDROID_HOME` 指向 SDK。仓库已包含 Gradle Wrapper。
- 首次构建会下载依赖。不带参数运行 `./build.sh` 可查看构建目标。

## macOS

本地构建默认使用临时签名。macOS 可能在每次升级后重新请求权限。若要沿用同一签名身份，先运行 `security find-identity -v -p codesigning`，再将环境变量 `FLITKIN_MAC_SIGN_IDENTITY` 设为有效身份的名称或哈希值，然后构建。若指定的身份不可用，签名会失败。

在 Apple Silicon 上，从仓库根目录执行以下命令。`./build.sh darwin` 始终只构建 `arm64` 版本，在 Intel Mac 上也一样。Intel Mac 请用 `./build.sh universal` 完成构建。

```sh
./build.sh darwin &&
  codesign --verify --deep --strict dist/FlitKin.app
```

验证通过后，若[已有 Mac 后台](#已有的-mac-后台)，请先完成升级检查。然后安装并打开应用。

```sh
./scripts/macos/install.sh &&
  open "$HOME/Applications/FlitKin.app"
```

只运行安装后的 `~/Applications/FlitKin.app`，不要启动 `dist/FlitKin.app`。安装脚本会注册用户登录服务。需要命令行时再运行 `./desktop/install-cli.sh`，把 `~/.local/bin` 加入 PATH。用 `./desktop/install-cli.sh --status` 检查。`--uninstall` 会移除脚本管理的 CLI 链接。

查看发行说明中的签名状态。若 Gatekeeper 仅因应用未经公证而拦截，确认来源可信且校验值一致后，在尝试打开后的一小时内前往“系统设置 → 隐私与安全性”，选择“仍要打开”。若系统报告恶意软件或文件损坏，请停止安装。

## Windows 与 Linux

未签名版本可能触发 SmartScreen。仅在确认来源和校验值后，若系统允许，可选择“更多信息 → 仍要运行”。若策略阻止运行 `install-cli.ps1`，请直接使用 `dist` 中的便携程序，不要关闭系统防护。

- [Windows 指南](windows.md)介绍便携程序与 PowerShell 命令行安装脚本。
- [Linux 指南](linux.md)介绍桌面与无桌面压缩包、用户服务、更新和卸载。
- [Linux 上的 Docker 部署](docker.md)使用无桌面压缩包和宿主机网络，可选用蓝牙。

## Android

执行 `./build.sh android`。在 Android 12 或更新系统上首次安装时，将 `dist/FlitKin.apk` 复制到手机，用系统安装程序打开。仅允许可信来源安装。详见 [Android 指南](android.md)。

首次使用 `local` 模式时，开发签名保存在仓库外的 `$XDG_CONFIG_HOME/flitkin-build/android-local`（默认 `~/.config/flitkin-build/android-local`）。移动或重建前请将 `app.p12` 和 `sign.pass` 一起私下备份。

若已在使用个人签名密钥，请按[已有的 Android 应用](#已有的-android-应用)中的步骤沿用原密钥构建。仅在可信源码上使用个人密钥，不要用发行密钥做本地构建。

## 升级

先完成传输、处理待确认收件、结束配对和播放，再关闭窗口。macOS 请在关闭窗口前检查[已有的 Mac 后台](#已有的-mac-后台)。离线备份[配置目录](architecture.md)和签名材料。安装后请核对指纹和授权，并验证双向传输与登录后重连。

macOS 和 Linux 安装器会在停止受管服务前核对进程号、设备身份和空闲状态。核验失败时，服务会继续运行。请检查安装并完成待处理的任务后再试。

### 已有的 Mac 后台

关闭窗口前，运行 `~/Applications/FlitKin.app/Contents/MacOS/flitkinctl version`。如果正在运行的后台能力列表中没有 `prepare-update`，请停止升级。安装器需要后台确认空闲，并在停服前阻止新任务。不要强制退出后台。

退出桌面窗口，保持后台运行，再按 [macOS 安装步骤](#macos)替换整个应用并重启受管服务。不要单独替换可执行文件，也不要重建 CLI 链接。安装器会核对服务路径、`com.flitkin.daemon` 和 `com.flitkin.desktop` 的签名。服务正在运行时，还会比对更新前后的设备指纹。系统可能要求重新授权。

安装失败时请检查回滚结果，并保留 `~/Library/Application Support/FlitKin Backups/` 下的私有备份。手动恢复前先停止服务，避免覆盖备份后的更改。

### 已有的 Android 应用

后续更新 `com.flitkin.bridge` 时，请使用相同签名覆盖安装。**卸载或清除数据可能导致配对丢失。** 构建个人版时，请将 `/absolute/path/to/external-keys` 替换为仓库外保存原始 `app.p12` 和 `sign.pass` 的私有目录。

```sh
FLITKIN_ANDROID_MODE=personal \
  FLITKIN_ANDROID_SIGNING_DIR="/absolute/path/to/external-keys" \
  ./build.sh android
```

使用 `dist/personal/FlitKin.apk`。APK 签名密钥与设备证书用途不同。
