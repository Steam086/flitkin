<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="desktop/icons/FlitKin-Dark.svg" />
  <img src="desktop/icons/FlitKin.svg" width="112" height="112" alt="FlitKin 互联桥图标" />
</picture>

# FlitKin · 互联桥

**文件、剪贴板与媒体，在你的设备之间直达。**

面向电脑、Android 设备与无桌面 Linux 服务器的跨平台互联工具：文件传输、剪贴板同步、远程文件夹浏览与视频播放一应俱全。设备之间通过局域网或 Tailscale 网络直连，全程双向 TLS 1.3 加密，无需账号，也无需云服务器。

[English](README.md) · **简体中文**

[![桌面版](https://img.shields.io/github/v/release/Steam086/flitkin?filter=desktop-v%2A&label=desktop&style=flat-square&labelColor=1F2A2E&color=D4F26A)](../../releases?q=tag%3Adesktop-v+prerelease%3Afalse+draft%3Afalse)
[![Android 版](https://img.shields.io/github/v/release/Steam086/flitkin?filter=android-v%2A&label=android&style=flat-square&labelColor=1F2A2E&color=D4F26A)](../../releases?q=tag%3Aandroid-v+prerelease%3Afalse+draft%3Afalse)
[![支持平台](https://img.shields.io/badge/platforms-macOS%20%7C%20Windows%20%7C%20Linux%20%7C%20Android-D4F26A?style=flat-square&labelColor=1F2A2E)](#平台支持)
[![许可证](https://img.shields.io/badge/license-Apache%202.0-D4F26A?style=flat-square&labelColor=1F2A2E)](LICENSE)

**[下载](#下载)** · **[功能](#为什么选择-flitkin)** · **[截图](#产品预览)** · **[文档](#文档导航)** · **[参与贡献](#参与贡献)**

</div>

<!-- 最新动态：首次正式发布后，在此按日期倒序添加至多三条重要动态，并附完整更新日志链接。 -->

## 下载

桌面版与 Android 版分别发布。请使用下方按钮下载，不要直接选 GitHub 的 **Latest**，它只指向最新的稳定桌面版。

<div align="center">

[![下载桌面版](https://img.shields.io/badge/Desktop-macOS%20%C2%B7%20Windows%20%C2%B7%20Linux-D4F26A?style=for-the-badge&labelColor=1F2A2E)](../../releases?q=tag%3Adesktop-v+prerelease%3Afalse+draft%3Afalse)
&nbsp;
[![下载 Android 版](https://img.shields.io/badge/Android-12%2B%20APK-D4F26A?style=for-the-badge&labelColor=1F2A2E)](../../releases?q=tag%3Aandroid-v+prerelease%3Afalse+draft%3Afalse)

[全部版本](../../releases) · [从源码构建](docs/zh-CN/installation.md) · [Docker](docs/zh-CN/docker.md)

</div>

发行包上线前，请先[从源码构建](docs/zh-CN/installation.md)。在发行版的 **Assets** 中按设备选择文件：

| 平台 | 发行版 | 下载文件 |
| --- | --- | --- |
| macOS | `desktop-v*` | 通用 `.zip`（Apple 芯片与 Intel） |
| Windows | `desktop-v*` | 对应 `amd64` 或 `arm64` 的 `.zip` |
| Linux 桌面 | `desktop-v*` | 对应 `amd64` 或 `arm64` 的 `.tar.gz` |
| 无桌面 Linux / Docker | `desktop-v*` | 对应 `amd64` 或 `arm64` 的 `linux-headless` `.tar.gz` |
| Android | `android-v*` | `FlitKin-<version>-android.apk`（不是 `android-notices.zip`） |

安装前请用同一发行版的 `SHA256SUMS` 核对文件。各平台安装步骤见[快速开始](#安装)。

## 产品预览

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/assets/devices-desktop.png" alt="FlitKin 桌面端窗口，显示已配对设备、文件暂存区和剪贴板快捷栏" /><br />
      <sub>已配对设备、文件暂存发送与剪贴板快捷栏</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/assets/remote-folder-grid.png" alt="以照片和视频缩略图网格展示的远程共享文件夹" /><br />
      <sub>远程共享文件夹、媒体预览与视频直连播放</sub>
    </td>
  </tr>
</table>

<table>
  <tr>
    <td width="33%" align="center">
      <img src="docs/assets/android-devices.jpg" alt="FlitKin 安卓首页显示通过局域网连接的 Mac 和通过 Tailscale 连接的 Ubuntu 服务器" /><br />
      <sub>设备列表与最近传输</sub>
    </td>
    <td width="33%" align="center">
      <img src="docs/assets/android-shared-folder.jpg" alt="Mac 共享的只读文件夹中的照片、视频与文档" /><br />
      <sub>共享文件夹与媒体预览</sub>
    </td>
    <td width="33%" align="center">
      <img src="docs/assets/android-send.jpg" alt="已选择一张照片和一个 ZIP 压缩包，准备发送到两台电脑" /><br />
      <sub>同时发送到多台设备</sub>
    </td>
  </tr>
</table>

<details>
<summary><b>更多截图</b>：连接路由、文件夹权限、传输进度与传输记录</summary>
<br />

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/assets/clipboard-sync.png" alt="设备详情中的局域网与 Tailscale 路由、信任等级和剪贴板同步开关" /><br />
      <sub>局域网 / Tailscale 路由、信任等级与剪贴板同步</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/assets/folder-permissions.png" alt="文件夹共享对话框，包含访问权限、有效期选项和 Tailscale 开关" /><br />
      <sub>按文件夹设置访问权限、有效期与 Tailscale 访问</sub>
    </td>
  </tr>
</table>

<table>
  <tr>
    <td width="33%" align="center">
      <img src="docs/assets/android-transfer-progress.jpg" alt="两台接收设备中，第一台正在接收第二个文件" /><br />
      <sub>批量传输进度</sub>
    </td>
    <td width="33%" align="center">
      <img src="docs/assets/android-clipboard-sync.jpg" alt="分别控制剪贴板文本和图片的共享与接收" /><br />
      <sub>按设备设置剪贴板权限</sub>
    </td>
    <td width="33%" align="center">
      <img src="docs/assets/android-transfer-history.jpg" alt="按日期分组的已发送文件，可按设备和传输方向筛选" /><br />
      <sub>传输记录与筛选</sub>
    </td>
  </tr>
</table>

</details>

## 为什么选择 FlitKin

- **原生轻量。** Android APK 约 5 MB，基于 Kotlin 与 Jetpack Compose；桌面套件约 30 MB，采用纯 Go 原生界面（[Mygo](https://github.com/egoist/mygo)），不含 Electron，也不内嵌 WebView。关闭桌面窗口即退出界面进程，后台只保留轻量的守护进程（`flitkind`）。
- **无账号，无云端。** 设备点对点配对，核对六位确认码后，仅通过绑定的双向 TLS 1.3 身份通信。
- **文件与剪贴板一并打通。** 单文件最高 64 GiB 断点续传，支持文件夹打包、拖放发送和 Android 系统分享。文本与图片剪贴板可在 macOS、Windows、Linux（Wayland）与 Android 间按设备规则同步。
- **远程文件夹与媒体。** 按设备共享指定文件夹，对方可远程浏览、按名搜索、预览照片，并按需直连播放视频，无需转码。
- **信任由你掌控。** 「临时设备」24 小时后失效，每批文件都需确认；「受信任设备」可自动收件，文件夹访问、剪贴板同步与远程访问均单独授权，并可随时撤销。
- **在家在外都能连。** 通过局域网或可选的低功耗蓝牙发现设备，扫码或输入配对码即可配对；借助已有的 Tailscale 网络，跨网络也能直连。
- **面向服务器与自动化。** 可在无桌面 Linux 或 Docker 中运行，零图形依赖；`flitkin` 命令行支持结构化 `--json` 输出，方便脚本调用。

<details>
<summary><b>完整功能列表</b></summary>
<br />

- **可靠的文件传输：** 支持拖放、Android 系统分享、粘贴截图、文件夹自动打包、符合条件的大文件断点续传（8 MiB 及以上）和 Android 端逐块源文件校验。
- **跨设备剪贴板同步：** 可按设备分别控制发送与接收方向，支持快捷键定向分享（⌘⇧J / Ctrl+Shift+J）、手动拉取与可选文本自动写入。共享内容自动过期，且不写入日志或历史。Linux 同步需要 Wayland 合成器支持数据控制协议。
- **查找与转发文件：** 按名称搜索自己选定的本机目录和传输记录。添加本机目录不会开启共享。桌面端默认包含在线受信任设备的可读共享目录，Android 端选中受信任设备后才会纳入对方的共享目录。还可以从传输记录选择文件，核对后发给一台或多台设备。详见[桌面指南](docs/zh-CN/desktop.md#本机目录与搜索)和 [Android 指南](docs/zh-CN/android.md#查找本机文件)。
- **共享文件夹与直连媒体：** 按设备、按文件夹单独授予只读（`read`）、可新增（`add`）或仅上传（`drop`）权限，可选有效期（`10m`、`1h`、`24h`、`forever`）。远程搜索索引与媒体缓存均有明确上限。
- **多方式发现与配对：** 支持局域网及可选低功耗蓝牙「附近设备」发现、扫码或手动输入配对码，并区分「临时设备」与「受信任设备」。
- **Tailscale 跨网访问：** 电脑之间、Android 与电脑之间无需先连同一局域网即可配对。已信任的设备可在两端启用自动连接。远程收件和远程目录访问单独授权。
- **免配对临时分享：** 双端都安装互联桥时可一次性加密直传，也可向未安装应用的设备提供临时局域网浏览器下载（明文 HTTP，仅限非敏感文件）。
- **命令行与 Agent 自动化：** 通过 `flitkin` CLI 完成收发、授权、诊断与远程文件操作，并提供可在用户明确要求操作时自动加载的 [CLI Agent 技能](.agents/skills/flitkin-cli/SKILL.md)。

</details>

## 平台支持

| 平台 | 系统要求 | 剪贴板 | 媒体播放 | 蓝牙 / Tailscale |
| --- | --- | --- | --- | --- |
| **macOS** | macOS 13+ · `arm64`、`amd64` | 双向同步与手动写入 | 窗口内（AVFoundation）或外部播放器 | ✓ / ✓ |
| **Windows** | Windows 10/11 · `amd64`、`arm64` | 双向同步与手动写入 | 窗口内（Media Foundation）或外部播放器 | ✓（1703+）/ ✓ |
| **Linux 桌面** | `amd64`、`arm64` | [双向同步与手动写入（Wayland）](docs/zh-CN/linux.md#剪贴板同步) | 窗口内（GStreamer）、mpv 或 VLC | ✓（BlueZ）/ ✓ |
| **无桌面 Linux / Docker** | `amd64`、`arm64` | 不支持 | 向对端提供媒体流 | ✓（BlueZ / 代理）/ ✓ |
| **Android** | Android 12+（API 31+） | 自动接收、主动发送 | 照片预览；内置或外部视频播放器 | ✓ / ✓（连电脑） |

所有平台均支持文件传输与共享文件夹，并基于同一套双向 TLS 1.3 协议互通。桌面版包含图形界面、`flitkind` 守护进程和命令行工具，单架构套件解压后约 30 MB（Windows ZIP 约 14 MB）。无桌面 Linux 与 Docker 部署完全不含图形依赖。Android 仅在开启接收时运行前台服务。

> [!NOTE]
> **关于 Android 剪贴板同步。** 受 Android 隐私限制，FlitKin 无法在后台读取手机剪贴板。
>
> - **电脑 → 手机：** 自动接收共享内容，可按需开启短文本自动复制。
> - **手机 → 电脑：** 需要主动发送，可通过通知栏「发送剪贴板」、系统分享菜单、桌面快捷方式或应用内操作完成（也可在快捷发送预览中主动发布，供电脑拉取）。

## 快速开始

### 安装

当前版本：桌面版 **6.3.0**、Android 版 **5.2.0**（沿用开源前的内部版本号）。桌面发行压缩包请解压到新建空目录；从源码构建时请在仓库根目录执行命令。

| 平台 | 指南 | 安装发行包（或从源码构建） |
| --- | --- | --- |
| macOS | [桌面端](docs/zh-CN/desktop.md) | 将 ZIP 解压到新建空目录，运行 `./scripts/macos/install.sh`，再打开 `~/Applications/FlitKin.app`（[从源码构建](docs/zh-CN/installation.md#macos)） |
| Windows | [便携版与 CLI](docs/zh-CN/windows.md) | 将 ZIP 解压到新建空目录并打开 `dist/flitkin-windows-<arch>.exe`（源码：`./build.sh windows`） |
| Linux | [用户级安装](docs/zh-CN/linux.md) | 将 `.tar.gz` 解压到新建空目录并运行 `./install.sh`（源码：`./build.sh linux` 或 `./build.sh linux-headless`） |
| Linux 上的 Docker | [无桌面部署与可选蓝牙](docs/zh-CN/docker.md) | 克隆仓库（获取 `docker/`），将无桌面压缩包复制到 `dist/` 后运行 `docker compose up -d --build`（暂未提供预构建镜像） |
| Android 12 及以上 | [手机与平板](docs/zh-CN/android.md) | 安装已核验的发行版 `.apk`（源码：`./build.sh android`） |

**已有安装？** 更换应用前请先[保留设备身份和原签名](docs/zh-CN/installation.md#升级)。单独构建不会切换已安装的后台。

### 第一次互传

两端装好应用并连入同一 Wi-Fi 后，试着发一张照片：

1. **配对：** 两端打开「附近设备」，或在电脑选择「扫码 / 配对码」、在手机点「其他配对方式 → 扫一扫」。
2. **核验：** 确认两端显示的六位确认码一致后再接受。偶尔互传选「临时设备」，需要自动收件和共享文件夹等能力时选「受信任设备」。
3. **发送：** 在 Android 相册把照片分享给「互联桥」并选择电脑，按提示接收即可。从[电脑回传](docs/zh-CN/desktop.md)时，拖到文件区可先核对再发送；将普通文件直接拖到在线设备卡片可能**立即发送**。

**不在同一局域网？** 两端加入同一 Tailscale 网络，在电脑打开「添加设备 → Tailscale」，或在[无桌面 Linux 服务器](docs/zh-CN/linux.md)上运行 `flitkin pair --tailscale --qr`。用另一台电脑加入或用 [Android 版互联桥](docs/zh-CN/android.md)扫码。核对双方确认码后再授予长期信任。

### 命令行

可在终端中管理后台服务、为无桌面服务器配对、发送文件或临时开放共享目录。Linux 的 `install.sh` 会自动安装 `flitkin` 命令；macOS 与 Windows 可在解压后的发行包或源码目录中运行对应平台的命令行安装脚本：

```sh
flitkin status
flitkin pair --nearby
flitkin send phone ./report.pdf
flitkin folder grant phone ~/results --name Results --access read --ttl 1h
```

JSON 输出、远程目录操作、后台任务与退出码等说明，见[命令行指南](docs/zh-CN/cli.md)。

## 安全与隐私

- 配对前务必核对两端屏幕上的六位确认码；访客或偶尔互传建议使用「临时设备」。
- 共享文件夹、剪贴板同步和 Tailscale 远程访问均需单独授权，并可随时暂停或撤销。
- 浏览器快传使用**明文 HTTP**，链接、文件名与内容对网络可见，仅适合在可信局域网分享非敏感文件。
- macOS 应用标识为 `com.flitkin.desktop`，登录项为 `com.flitkin.daemon`，Android 包名为 `com.flitkin.bridge`。
- 详见[安全策略](SECURITY.zh-CN.md)，发现安全漏洞请通过[私密漏洞报告](../../security/advisories/new)提交。

## 开发路线

- **Rust 性能优化** — 正在使用 Rust 加速目录扫描、文件搜索、压缩打包、缩略图生成与媒体处理，重点改善海量文件场景和低功耗服务器上的性能表现。

## 文档导航

- **安装与使用：** [构建与安装](docs/zh-CN/installation.md) · [桌面端](docs/zh-CN/desktop.md) · [Windows](docs/zh-CN/windows.md) · [Linux](docs/zh-CN/linux.md) · [Docker](docs/zh-CN/docker.md) · [Android](docs/zh-CN/android.md)
- **命令行与支持：** [命令行](docs/zh-CN/cli.md) · [CLI Agent 技能](.agents/skills/flitkin-cli/SKILL.md) · [故障排查](docs/zh-CN/troubleshooting.md) · [安全与隐私](SECURITY.zh-CN.md)
- **技术细节：** [架构](docs/zh-CN/architecture.md) · [协议](docs/zh-CN/protocol.md) · [开发](docs/zh-CN/development.md) · [发布与 CI](docs/zh-CN/releases.md) · [更新日志](CHANGELOG.md)

## 参与贡献

FlitKin 最初是我为解决自己日常跨设备协作需求而开发的工具。我日常使用的设备主要运行 macOS、Android 和 Fedora Linux，这些平台的实际使用和测试相对更多。项目通过 CI 进行跨平台自动化测试，但无法覆盖所有设备和系统环境，尤其欢迎 Windows 用户、其他 Linux 发行版用户以及不同品牌的 Android 用户反馈使用体验。

- **反馈问题或提出建议：** 欢迎[提交 Issue](../../issues)。
- **提交代码：** 请先阅读[贡献指南](CONTRIBUTING.zh-CN.md)，了解构建、测试与跨端兼容要求。
- **报告安全漏洞：** 请使用[私密漏洞报告](../../security/advisories/new)，不要公开提交 Issue。

感谢每一位帮助完善 FlitKin 的用户！

## 许可证

互联桥采用 [Apache License 2.0](LICENSE)。第三方组件保留各自的许可条款，详见 [NOTICE](NOTICE)。

Android 机器人图标改绘自 [Google 创作并分享的作品](https://developer.android.com/distribute/marketing-tools/brand-guidelines)，按 [知识共享署名 3.0 许可协议](https://creativecommons.org/licenses/by/3.0/)使用。Linux 设备图标改绘自 Larry Ewing 使用 GIMP 创作的企鹅 [Tux](https://www.kernel.org/faq.html)。
