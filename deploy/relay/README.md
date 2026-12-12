# 部署 Lever Relay

`lever-relay` 是 Lever 的新一代**零知识盲中继**（无 SQLite、无账号密码库、不接触任何聊天/代码/文件明文），全面取代旧版明文 `lever-hub`。

## 1. 个人零知识自部署（Standalone 模式）

无需初始化管理员密码、无需数据库备份。首次启动会自动在数据目录生成高熵接入密钥 `relay.secret`：

```sh
cp .env.example .env
docker compose up -d relay
docker compose exec relay /lever-relay secret
```

内网或无域名服务器可启用 `--tls-self-signed`（`LEVER_RELAY_TLS_SELF_SIGNED=1`），执行 `lever-relay secret --tls-self-signed` 即可同时获取接入密钥与 SPKI 证书指纹。

## 2. Lever Cloud 托管 / 自建私有中继（Cloud 模式）

纯无状态运行，自动从 `LEVER_RELAY_CONTROL_PLANE/.well-known/lever-control.json` 拉取并轮换 Ed25519 公钥离线验票，并定期向控制面上报节点健康态与流量增量：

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

开放公网 **TCP 443 + UDP 443** 即可同时承载 HTTPS/WSS 与 QUIC（ALPN `lever-relay/1`）。

## 3. 同机运行无界面执行节点（`lever-node`）

```sh
WITH_NODE=1 ./deploy/relay/build-image.sh 0.6.0
docker compose --profile node up -d
```

独立 Linux 主机可参考 `systemd/lever-node.service` 与 `systemd/lever-node-user.service` 以常驻服务方式运行 `lever serve`。
