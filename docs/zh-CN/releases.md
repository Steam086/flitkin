# GitHub Actions 与发布

[English](../en/releases.md)

## 检查改动

新建或重新打开拉取请求、向拉取请求推送新提交时，都会触发 [Checks](../../.github/workflows/checks.yml)。推送分支或合并到 `main` 不会额外触发检查。评审前可以创建草稿拉取请求或手动运行 Checks，提前验证改动。

新提交会取消同一拉取请求中尚未完成的自动检查。手动运行和重新运行互不影响。发布标签通过发布工作流调用 Checks，其他标签直接触发 Checks。

每次运行都会执行 `documentation` 基础检查，覆盖源码路径、双语指南、打包和安装测试。对于拉取请求，该任务会比较预合并结果与目标分支，按整个拉取请求的改动选择检查范围。移动文件时同时计入新旧路径。

- 如果只修改仓库根目录或 `docs/` 下的 Markdown 文件，或 `docs/assets/` 下的 PNG、JPG 图片，只需通过基础检查。
- 修改 `android/` 或 `desktop/` 下的文件时，运行对应客户端的检查和[跨端测试](development.md#跨端测试)。同时修改上述文档不会扩大检查范围。
- 同时修改两端、涉及其他路径、差异为空或无法确定改动范围时，运行全部检查。手动触发和标签构建也会运行全部检查。

`desktop` 和 `secondary` 矩阵在 Linux、Windows 和 macOS 的两种架构上执行 Go 静态检查和测试，并使用临时用户目录运行包内 CLI。Linux 还会测试无桌面运行和视频封面。macOS 会测试 Apple Silicon 和通用版构建、签名、安装与回滚。`macos-race` 和 `linux-integration` 与打包并行执行，只有 `secondary-smoke` 需要等待桌面端打包完成。

CI 产物通常保留 7 天，`ci-android-mapping-encrypted` 保留 30 天。Checks 生成的 Mac 应用使用临时签名，Windows 程序和 Android APK 未签名。请勿直接发布这些测试下载包。Linux 发布包则直接使用同一次运行中通过测试的 `ci-linux` 压缩包，不再重新打包。

在仓库根目录使用 Python 3.12 或更新版本可运行打包测试。

```sh
python3 -B -m unittest discover -s scripts/tests
```

Android 由 `android` 任务构建未签名 APK、测试临时签名并验证安装包，`android-tests` 执行单元测试，`android-lint` 执行 Lint，`android-interop` 执行跨端测试。构建 APK 时禁用 Gradle 构建缓存，避免将 R8 映射写入共享任务缓存。仍须等所有检查通过后才能签名。

在 `main` 的分支规则集中要求通过拉取请求合并，禁止强制推送和删除。将本工作流的汇总任务 `required` 设为必需检查。它会确认基础检查和本次选中的所有任务均已通过。该任务在 PR 中出现并设为必需后，移除原先逐项设置的检查要求，以免未运行的矩阵任务阻塞合并。启用 **Require branches to be up to date before merging**，确保每个拉取请求都基于最新的 `main` 通过检查后才能合并。

另建标签规则集，限制 `desktop-v*` 和 `android-v*` 的创建、更新和删除，仅允许发布维护者绕过。

## 配置发布环境

推送发布标签前，将标签创建、修改和删除权限限制给维护者，保护默认分支并配置 [GitHub 环境](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments)。各环境仅允许表中列出的标签模式。平台支持时启用人工审批。机密只保存在对应环境的 Secrets 中。不要把密钥放进仓库文件、普通变量或日常 CI。二进制机密使用单行 Base64。

在 `release-macos` 和 `release-windows` 两个环境中分别设置普通变量 `SIGNING_MODE`。免费发布时，macOS 填 `adhoc`（沿用 CI 临时签名，不公证），Windows 填 `unsigned`（不签名），无需填写表中对应平台的凭据。正式签名时分别填 `developer-id` 和 `azure`，并配置该平台的表列项。两端可独立选择。模式缺失、无效或签名失败都会阻止发布，不会自动降级。核对草稿中的签名状态。

| 环境 | 允许的标签 | 机密 | 普通变量 |
| --- | --- | --- | --- |
| `release-macos` | `desktop-v*` | `MAC_P12_BASE64`、`MAC_P12_PASSWORD`、`APPLE_API_KEY_BASE64` | `SIGNING_MODE`<br>仅 `developer-id` 需要以下变量<br>`FLITKIN_MAC_SIGN_IDENTITY`、`APPLE_API_KEY_ID`、`APPLE_API_ISSUER` |
| `release-windows` | `desktop-v*` | 无 | `SIGNING_MODE`<br>仅 `azure` 需要以下变量<br>`AZURE_CLIENT_ID`、`AZURE_TENANT_ID`、`AZURE_SUBSCRIPTION_ID`、`SIGNING_ENDPOINT`、`SIGNING_ACCOUNT`、`SIGNING_PROFILE` |
| `release-android` | `android-v*` | `ANDROID_P12_BASE64`、`ANDROID_SIGN_PASSWORD` | `FLITKIN_SIGNER_SHA256` |
| `release` | `desktop-v*`、`android-v*` | 无 | 无 |

- macOS 需要装有 Developer ID Application 证书与私钥的 PKCS#12 文件、口令、完整签名身份，以及 App Store Connect 团队 API 的 P8 密钥、密钥 ID 和签发者 UUID。任务会启用强化运行时逐层签名，为主应用附加 Apple Events 权限配置，提交公证，附加公证票据并验证 Gatekeeper 放行。
- Windows 使用 [Microsoft Artifact Signing 与 OIDC](https://github.com/Azure/artifact-signing-action/blob/main/docs/OIDC.md)。将 Azure 联合凭据绑定到 `repo:OWNER/REPO:environment:release-windows`，为签名身份授予公共信任证书配置的签名角色。提供区域终结点、账号名和证书配置名。核对六个程序和 `desktop/install-cli.ps1` 的签名与时间戳。
- 首次公开发布 Android 版前，在仓库外创建独立的发行签名密钥，不要复用个人或开发密钥。离线备份 `app.p12` 和 `sign.pass`，并用 64 位小写十六进制字符记录证书的 SHA-256 指纹。后续公开更新沿用同一把发行密钥。发布更新前递增 `versionCode`。流程会核对应用 ID、版本与签名。Android 标签构建会写入 12 位提交哈希。
- 允许草稿任务使用 `contents: write`。只有 Windows 签名任务需要 `id-token: write`。所有检查通过后，签名任务从同一次运行中获取产物。缺少凭据会终止发布。

### 私下归档 Android R8 映射

首次发布 Android 版前，在可信机器上安装 [age](https://github.com/FiloSottile/age)。在仓库外的私有目录中创建一次专用密钥并离线备份，不要复用 APK 签名密钥。

```sh
umask 077
age-keygen -o r8-identity.key
age-keygen -y r8-identity.key
```

将最后一条命令输出的单个 `age1…` 公钥填入**仓库级 Actions 变量** `ANDROID_MAPPING_RECIPIENT`。Checks 先于 `release-android` 执行，无法使用该环境中的变量。切勿把 `r8-identity.key` 上传到 GitHub。更换密钥后保留旧私钥，以便读取旧归档。

仅 `android-v*` 标签构建会压缩并加密与未签名 APK 同次生成的 `mapping.txt`。公钥缺失或无效、映射文件缺失或为空、加密失败都会阻止签名。流程仅将 `mapping.txt.gz.age` 上传为 `ci-android-mapping-encrypted`。在公开仓库中，其他人可在 30 天内下载密文。明文和密文均不作为发行版附件。

发布草稿前，从生成该发行版的同一次运行中下载并解压上述产物，放在新建的私有目录中。在该目录用对应私钥解密：

```sh
umask 077
age -d -i /absolute/path/to/r8-identity.key -o mapping.txt.gz mapping.txt.gz.age &&
  gzip -d mapping.txt.gz && test -s mapping.txt
```

恢复失败时停止发布。公钥格式有效不代表你持有对应私钥。将映射连同 `versionCode`、完整提交哈希和 APK 校验值一起私下归档，不要用重新构建的映射代替。

## 生成和审核草稿

[Release](../../.github/workflows/release.yml) 接受指向默认分支历史提交的标签。桌面与 Android 独立发布。示例中，`desktop-v6.3.0` 对应桌面 API 及两个 plist 版本字段，`android-v5.2.0` 对应 Android 版本名。发布时使用实际版本。推送匹配的标签会启动工作流。也可以在仓库中通过已登录的 GitHub CLI 对已有标签手动运行。

```sh
gh workflow run release.yml --ref desktop-v6.3.0
gh workflow run release.yml --ref android-v5.2.0
```

工作流创建包含 `SHA256SUMS` 和自动生成说明的草稿。桌面版包括一个 Mac 通用 ZIP、两个 Windows ZIP 和四个 Linux 压缩包，覆盖两种架构的桌面与无桌面版本。Android 包括签名 APK 和许可声明 ZIP。流程不会覆盖已有发行版。重试前先检查是否有未完成的草稿。

将全部文件下载到空目录，Linux 用 `sha256sum -c SHA256SUMS`，macOS 用 `shasum -a 256 -c SHA256SUMS` 核对。完成[发布检查表](../maintainers/release.md)，测试升级与回滚，在草稿中补充已验证的版本、平台与跨端能力，审核后手动发布。

仅在发布最新稳定桌面版时勾选 **Set as the latest release**。草稿和 README 都提供桌面稳定版、Android 稳定版和全部版本三个入口。前两个入口按标签前缀筛选，排除草稿和预发布版。发布后检查 Latest 和三个下载入口。
