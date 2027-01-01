# 使用 Docker 部署无桌面版互联桥

简体中文 | [English](../en/docker.md)

适用于原生 Linux Docker Engine，需启用 BuildKit 并安装 Docker Compose，支持 `amd64` 和 `arm64`。容器运行 [Linux 无桌面版后台](linux.md)及命令行。局域网配对和传输无需 Tailscale 或蓝牙。精简镜像不含 Shell、桌面窗口或视频封面工具。

## 构建与启动

Linux 无桌面版的 `.tar.gz` 发布包不含 `docker/Dockerfile` 和 `docker/compose.yaml`。请获取项目源码，或复制仓库中的 `docker/` 目录。用有权运行 Docker 的普通用户，在包含 `docker/` 的目录中执行以下命令。

如已有核验过的[发布包](installation.md)，请放到当前目录。将 `<version>` 和 `<arch>` 替换为文件名中的实际版本和架构，再按 Dockerfile 要求的名称复制一份。

```sh
mkdir -p dist
cp "FlitKin-<version>-linux-headless-<arch>.tar.gz" "dist/flitkin-headless-linux-<arch>.tar.gz"
```

若从源码构建，改为执行以下命令。

```sh
./build.sh linux-headless
```

压缩包就位后，启动服务。

```sh
cd docker
export FLITKIN_UID="$(id -u)" FLITKIN_GID="$(id -g)"
export FLITKIN_HOME="$HOME/.local/share/flitkin-docker"
mkdir -p -m 700 "$FLITKIN_HOME"
docker compose up -d --build
docker compose exec flitkin flitkin status
```

每个终端都要进入同一目录，设置相同的环境变量。专用数据目录须归容器运行用户所有，Compose 默认使用 `1000:1000`。请使用新目录，切勿挂载自己的主目录或其他后台的配置目录。Docker 可能为挂载目录树设置专用 SELinux 标签（`Z`）。

后台的根文件系统只读，无额外特权。可写挂载点 `/home/flitkin` 下保存 `.config/FlitKin`（私钥、授权、配对记录及控制套接字）、`.cache`（临时压缩包）和 `Downloads/FlitKin`（收到的文件）。请保护该挂载目录，只共享专用子目录，切勿转发控制套接字。

## 配对与传输

容器共享[宿主机网络](https://docs.docker.com/engine/network/drivers/host/)，可以访问宿主机网卡和本地网络服务。无需发布端口。使用网桥模式时，二维码可能写入手机无法访问的容器地址。配对使用临时 TCP 端口，电脑还会回连手机的 TCP `27481` 端口进行验证。

```sh
docker compose exec flitkin flitkin pair --qr
docker compose exec flitkin flitkin devices
docker compose exec flitkin flitkin jobs
```

请使用交互终端。选择宿主机上与手机同一子网的 Wi-Fi 或以太网地址，也可加上 `--ip 192.168.1.10`，换成实际局域网地址。互联桥在 Linux 上查找地址时，会最后检查常见的 Docker 网桥（`docker0` 和 `br-` 后跟 12 位十六进制数字）。自定义名称的网桥保留原有优先级。

用 Android 扫码，核对两端确认码，再选择 `temporary` 或 `trusted`。断开终端前用 Ctrl+C 取消未使用的邀请。若两端无法互访，请检查防火墙规则和客户端隔离。

如需向受信任设备共享目录，请把 `phone` 换成核对过的设备名或指纹前缀。先创建专用目录，再授予一小时只读权限。传给[命令行](cli.md)的路径均为容器内路径。

```sh
mkdir -p "$FLITKIN_HOME/reports"
docker compose exec flitkin flitkin folder grant phone reports --access read --ttl 1h
```

## 可选的蓝牙发现

默认 Compose 文件不挂载系统总线。启用 BLE 时，请在宿主机上安装 `xdg-dbus-proxy` 并开启 BlueZ 适配器。广播需要适配器支持外设角色，扫描需要支持中心角色。请使用同一普通用户另开终端，在仓库根目录启动代理并保持运行。

```sh
./docker/bluez-proxy.sh
```

代理允许列举 BlueZ 对象、读取属性和 GATT 特征值、注册和注销 GATT 应用及广播、执行低功耗扫描并接收相关信号。代理还允许建立和断开设备连接及低功耗蓝牙连接，包括通过 `Adapter1.ConnectDevice` 建立连接。这会暴露蓝牙元数据，并允许容器扫描、发送广播和更改蓝牙连接。附加配置以只读方式挂载专用目录 `$XDG_RUNTIME_DIR/flitkin-bluez`。配对命令行和负责重连的后台均需访问代理套接字。请勿挂载宿主机系统总线、使用特权模式或关闭 SELinux。

回到原终端的 `docker` 目录，等待传输结束后再重建服务。

```sh
docker compose -f compose.yaml -f compose.bluetooth.yaml up -d
docker compose exec flitkin flitkin pair --nearby
docker compose exec flitkin flitkin pair join --nearby
docker compose exec flitkin flitkin reconnect phone
```

请在 Android 上开启附近发现。`flitkin status` 中的 `pair-ble` 表示后台可以尝试蓝牙发现。请等命令行提示广播已启动，此时附近的手机可在邀请有效期内读取临时配对编号和局域网地址。已配对的手机重连时，后台可广播加密的重连信息。传输仍需可达的 IP 路线。请在容器中执行 `flitkin devices` 核对重连结果。

代理停止时，仍可使用局域网发现和二维码配对。注销或重启后，请先启动代理，确保运行目录存在，再启动带蓝牙配置的容器。遇到权限问题，请核对 UID、D-Bus 和 SELinux 策略。恢复仅局域网部署时，只用基础配置执行 `docker compose up -d --force-recreate`，再停止代理。

## 升级与测试

等待传输结束，执行 `docker compose down` 后离线备份数据目录。更新压缩包，使用同一数据路径和 Compose 文件，重新构建并启动。移除容器会保留绑定挂载的数据。请勿用同一身份启动两个后台。

生成压缩包后，在仓库根目录执行 `python3 docker/smoke.py`。测试使用临时身份，为第二个客户端创建独立 Docker 网络，检查交互式配对码配对、双向传输、目录共享、重建后数据保留，以及代理不可用时的局域网回退。实际 BLE 发现需要另用 Android 真机验证。
