# 部署 Lever Relay

`lever-relay` 是 Lever 的**端到端加密中继**（无状态、无 SQLite、无账号密码库，仅转发密文，不接触任何聊天/代码/文件明文），同时支持**个人自建中继（Standalone）**与 **Lever Cloud 托管/私有节点（Cloud）**两种模式。所有原生客户端（桌面端、执行节点、iOS、Android）之间建立端到端 `mtls-v1` 加密通道，浏览器工作台则通过 `web-e2ee-v2` 与目标主机端到端加密通信。

## 1. 个人零知识自部署（Standalone 模式）

### 桌面端 SSH 快速部署

在「设置 → 远程与设备 → 高级中继与自托管通道」选择「SSH 快速部署」，选择已保存的主机或输入 `user@host`、SSH 别名。默认取 SSH 配置解析出的主机地址。如果通过私网、跳板或不同域名访问服务器，填写手机可达的公网 IP 或域名。点击「部署并连接」，再用手机 Lever 的添加设备入口扫码。无需域名、Docker 或 Lever Cloud 账号。

- 服务器需要 Linux amd64/arm64、systemd、Bash、curl、sha256sum、ss 和 flock。桌面端需要能通过系统 SSH 非交互登录并已信任主机指纹，远端使用 root 或免密 sudo。
- 桌面端通过 SSH 传入与客户端同版本的安装脚本（仓库源码位于 `deploy/relay/install.sh`）。服务器从 GitHub 最新正式版下载 `lever-relay-linux-<架构>` 并核对 `SHA256SUMS`。正式版需包含这些文件。
- 脚本按顺序选择 TCP 和 UDP 均空闲的 8443、9443、10443，不修改防火墙。若连通性检查失败，按提示放行所选 TCP 端口，QUIC 另需放行同号 UDP 端口。重试会复用已有安装和证书，不会重新安装或重启正在运行的服务。
- 服务名为 `lever-relay-standalone.service`，由 systemd 以动态用户运行。状态目录 `/var/lib/lever-relay-standalone` 保存接入密钥、证书私钥和加密离线投递数据，请妥善保管。桌面端断开连接不会卸载服务。
- 扫码使用十分钟有效的一次性凭证，扫码者可领取中继密钥并配对电脑，请勿分享二维码。重新生成会替换上一张二维码，电脑断开中继后旧码也会失效。手机若已启用其他自建中继，需先在设置里关闭原中继。旧版服务可继续手动配置。
- 快速部署仅安装原生中继。需要浏览器工作台、自有域名或推送配置时，请按下面的 Compose 方式部署。已有支持扫码的自建中继也可直接在桌面端点「手机扫码接入」。

### 手动使用 Docker Compose 部署

从 [GitHub Releases](https://github.com/alfredxw/lever/releases/latest) 下载部署包 `lever-relay-deploy-<版本>.tar.gz` 与对应服务器架构的镜像包 `lever-relay-<版本>-linux-<架构>.tar.gz`（Intel/AMD 选 `amd64`，ARM 选 `arm64`，镜像包内含 `lever-relay` 与可选 `lever-node`）。

新建独立目录解压部署包（部署包根目录直接包含 `compose.yaml` 与 `.env.example`）并导入镜像后，即可一键启动（无需初始化管理员密码、无需数据库备份；首次启动会自动在数据目录生成高熵接入密钥 `relay.secret`，并默认通过 `/srv/web` 提供内置的零知识 Cloud Web 工作台）：

```sh
mkdir -p lever-relay && tar -xzf lever-relay-deploy-<版本>.tar.gz -C lever-relay && cd lever-relay
docker load -i ../lever-relay-<版本>-linux-<架构>.tar.gz
cp .env.example .env
docker compose up -d relay
docker compose exec relay /lever-relay secret
```

将输出的 `secret` 与 Relay 地址填入桌面端「设置 → 远程与设备」或移动端即可完成零知识接入。若仅需中继通道、不提供 Web 工作台页面，可在 `.env` 中将 `LEVER_RELAY_WEB_DIR=` 留空。

### HTTPS 与证书模式

- **反向代理**：保持默认 `LEVER_RELAY_BIND=127.0.0.1` 与 `LEVER_RELAY_PORT=8090`，由 Nginx / Caddy 转发 HTTPS 与 WebSocket 即可。如需在反代之外单独开放直连 QUIC（UDP），可在 `.env` / Compose 中额外配置 `LEVER_RELAY_QUIC_LISTEN`、`LEVER_RELAY_QUIC_TLS_CERT` 与 `LEVER_RELAY_QUIC_TLS_KEY`。
- **公网自动证书（ACME）**：将 `LEVER_RELAY_ACME_DOMAIN` 设为解析到服务器的公网域名，`LEVER_RELAY_BIND` 设为公网网卡地址（如 `0.0.0.0`），`LEVER_RELAY_PORT=443`，并开放公网 **TCP 443 + UDP 443**，Relay 将自动签发并续期证书，同时承载 HTTPS/WSS 与 QUIC（ALPN `lever-relay/1`）。
- **静态自有证书**：挂载证书文件并在 `.env` 中设置 `LEVER_RELAY_TLS_CERT` 与 `LEVER_RELAY_TLS_KEY`（容器以 UID `65532` 运行，需确保挂载的证书和私钥对其可读）。若不经过反代直接对外提供服务，同样需将 `LEVER_RELAY_BIND` 设为 `0.0.0.0`（或服务器网卡 IP）、按需调整 `LEVER_RELAY_PORT`（如 `443` 或 `8443`）并放行对应 TCP + UDP 端口。
- **内网无域名（自签名 + SPKI 指纹固定）**：在 `.env` 中设置 `LEVER_RELAY_TLS_SELF_SIGNED=1`（独立二进制使用 `--tls-self-signed`，默认监听 `:8443`），**在 Compose 模式下若不经过反代须同时将 `LEVER_RELAY_BIND` 设为 `0.0.0.0`（或内网 IP）并开放 `LEVER_RELAY_PORT`（默认 `8090`，可改为 `8443`）的 TCP + UDP**，先执行 `docker compose up -d relay` 使配置生效，再执行以下命令同时获取接入密钥与 SPKI 证书指纹（`tlsPin`），桌面端与手机端无需安装根证书即可校验直连：

```sh
docker compose up -d relay
docker compose exec relay /lever-relay secret --tls-self-signed
```

### 可选的远程桌面中继

远程桌面优先直连。需要跨网络连接时，可给同一台 Relay 增加 STUN/TURN 服务。此服务默认关闭，独立部署和托管模式都能使用。请使用包含此功能的镜像，并核对 `.env` 的 `LEVER_RELAY_IMAGE`。旧版 0.6.0 镜像只支持原有通道。

1. 确保桌面端已通过 HTTPS 连接该 Relay，反向代理需转发 `POST /relay/v1/turn`。自签名证书沿用现有指纹配置。
2. 在 `.env` 中填写客户端可达的 IPv4 地址 `LEVER_RELAY_TURN_PUBLIC_IP`，向同一实例开放 `LEVER_RELAY_TURN_PORT` 的 UDP 和 TCP，默认均为 3478。若使用端口映射，内外端口须相同。无需开放其他媒体端口或主机的 5900、3389 端口。
3. 在部署目录执行以下命令。已有容器可能被重建，请避开正在进行的会话。

```sh
docker compose -f compose.yaml -f compose.turn.yaml config --quiet
docker compose -f compose.yaml -f compose.turn.yaml up -d relay
```

连接双方分别获得短期凭证，只能在同一会话内互通。视频、声音和输入由 WebRTC 加密，中继按转发量统计流量。连接后可在远程桌面查看「直连」或「中继」。仅允许 HTTPS 的网络仍可能无法连接，中继不可用时仍可尝试直连。

## 2. Lever Cloud 托管 / 自建私有中继（Cloud 模式）

纯无状态运行，自动从 `LEVER_RELAY_CONTROL_PLANE/.well-known/lever-control.json` 拉取并轮换 Ed25519 公钥离线验票，并定期向控制面上报节点健康态与流量增量（独立二进制默认不托管静态页面；若使用 Docker Compose 部署，可将 `.env` 中的 `LEVER_RELAY_WEB_DIR=` 留空以关闭静态 Web 页面）：

```sh
lever-relay --mode=cloud \
  --tls-domain=relay-tokyo.lever.wang \
  --id=tokyo-1 \
  --region=asia-northeast1 \
  --endpoint=https://relay-tokyo.lever.wang \
  --control-plane=https://api.lever.wang \
  --internal-token="$RELAY_INTERNAL_TOKEN" \
  --push-config=/run/lever-push/config.json
```

开放公网 **TCP 443 + UDP 443** 即可同时承载 HTTPS/WSS 与 QUIC（ALPN `lever-relay/1`）。注意：若通过 `compose.yaml` 运行 Cloud 模式，默认 `command` 在容器内监听 `:8090`；跨端口映射（如 `443:8090`）会导致心跳上报容器内监听端口（`8090`）而非宿主机端口，建议在 Cloud 模式下使容器内监听端口与对外公网端口一致（如 `--listen :443` 或使用 `network_mode: host`）。

## 3. 手机系统推送

如需通过自建 Relay 转发零知识 APNs / FCM 锁屏唤醒通知，可在 `compose.override.yaml` 中挂载推送配置目录，并在 `.env` 中设置 `LEVER_RELAY_PUSH_CONFIG=/run/lever-push/config.json`（容器 UID `65532` 需有读取权限）：

```yaml
services:
  relay:
    volumes:
      - ./push:/run/lever-push:ro
```

自行签发 App 时可配置直连 APNs / FCM 凭据：

```json
{
  "apns": {"keyFile":"AuthKey.p8","keyId":"APPLE_KEY_ID","teamId":"APPLE_TEAM_ID","topic":"app.lever.mobile","environment":"auto"},
  "fcm": {"serviceAccountFile":"service-account.json","firebase":{"projectId":"PROJECT_ID","appId":"ANDROID_APP_ID","apiKey":"ANDROID_API_KEY","senderId":"PROJECT_NUMBER"}}
}
```

若改为使用发行方提供的推送中继，则配置互斥的 `relay` 字段：

```json
{
  "relay": {"origin":"https://push.example.com","tokenFile":"push.token","ios":true,"firebase":{"projectId":"PROJECT_ID","appId":"ANDROID_APP_ID","apiKey":"ANDROID_API_KEY","senderId":"PROJECT_NUMBER"}}
}
```

推送转发只接触设备 token 与加密定位载荷，聊天正文、审批命令与解密密钥始终保留在手机与执行机之间。

## 4. 同机或独立主机运行无界面执行节点（`lever-node`）

官方发布镜像包已同时包含 `lever-relay` 与 `lever-node`；从源码构建可执行：

```sh
pnpm --dir web build
pnpm --dir web build:cloud
WITH_NODE=1 ./deploy/relay/build-image.sh 0.7.0
```

在部署目录启用 `node` profile 与 Relay 同机运行（两个容器共享网络命名空间，各自使用独立数据卷）：

```sh
docker compose --profile node up -d
```

### 无界面执行节点接入与配对

- **接入自建中继（Self-hosted Relay）**：

```sh
printf '%s\n' "$RELAY_SECRET" | docker compose exec -T node lever remote relay set \
  --endpoint https://relay.example.com \
  --secret-stdin
# 如使用自签名证书，附加 --tls-pin "$TLS_PIN"；使用自定义 QUIC 端口可加 --quic-port 8443
docker compose exec node lever remote relay status
# 如需与另一台设备完成身份配对，执行 remote relay pair 或一次性 remote relay enroll
```

- **接入 Lever Cloud（方式 A：通过已有可信设备的一次性邀请链接加入，推荐）**：

在已登录 Lever Cloud 的桌面端或手机端生成邀请链接，再通过标准输入传给无界面节点（避免凭据进入进程参数与 Shell 历史）：

```sh
printf '%s\n' "$INVITE_LINK" | docker compose exec -T node lever remote cloud join-invite --role executor --link-stdin
docker compose exec node lever remote cloud status
```

- **接入 Lever Cloud（方式 B：邮箱验证码或 OAuth 登录）**：

```sh
# 邮箱验证码登录
docker compose exec node lever remote cloud login --email you@example.com
docker compose exec node lever remote cloud verify --email you@example.com --code 123456 --role executor

# 或 OAuth 登录（无图形界面主机加 --no-open 打印授权链接到本机浏览器打开）
docker compose exec node lever remote cloud login --provider github --no-open --role executor
```

### 独立 Linux 主机（systemd）

在独立 Linux 主机上，将 `lever` 二进制安装到 `/usr/local/bin/lever`：

- **个人账号常驻**：将 `systemd/lever-node-user.service` 复制到 `~/.config/systemd/user/`（默认设置 `LEVER_DATA_DIR=%h/.local/share/lever`），执行 `loginctl enable-linger "$USER"` 与 `systemctl --user enable --now lever-node-user`。
- **系统服务常驻**：参考 `systemd/lever-node.service` 以专用 `lever` 账号运行 `lever serve`（该模板默认设置 `LEVER_DATA_DIR=/var/lib/lever`）。

服务启动后，以同一运行账号执行上述 `lever remote relay set` 或 `lever remote cloud join-invite` / `login` 命令完成接入。注意：`lever` 仅会自动探测 `systemctl --user` 用户级服务的数据目录；**使用系统级 `systemd/lever-node.service` 时，管理命令必须显式传入 `--data-dir /var/lib/lever`（或设置 `LEVER_DATA_DIR=/var/lib/lever`）**，例如：

```sh
printf '%s\n' "$INVITE_LINK" | sudo -u lever lever --data-dir /var/lib/lever remote cloud join-invite --role executor --link-stdin
```

## 5. 常见排障

- **手机或外部主机连不上自签名/静态证书 Compose 中继**：检查 `.env` 是否仍为默认 `LEVER_RELAY_BIND=127.0.0.1`（需改为 `0.0.0.0` 或网卡地址）、是否已放行对应端口的 TCP + UDP，且修改 `.env` 后已执行 `docker compose up -d relay` 重建容器。
- **挂载的 TLS 证书或推送配置读取失败**：容器以非 root 用户 UID `65532` 运行，确认宿主机文件权限允许 UID `65532` 读取。
- **systemd 节点执行 `lever remote ...` 报本机服务不可达**：确认使用了与服务一致的运行账号和 `--data-dir`（`lever-node.service` 为 `/var/lib/lever`，`lever-node-user.service` 为 `~/.local/share/lever`）。
- **远程桌面 TURN 连接失败**：确认 `LEVER_RELAY_TURN_PUBLIC_IP` 为客户端可达的 IPv4 地址、宿主机与容器端口同号映射（默认 `3478` UDP + TCP），且反向代理已转发 `POST /relay/v1/turn`。
