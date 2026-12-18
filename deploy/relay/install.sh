#!/usr/bin/env bash
# Standalone native relay. stdout is private JSON for the SSH client.
set -euo pipefail
fail() { echo "$*" >&2; exit 1; }
[[ $(uname -s) == Linux && -d /run/systemd/system ]] || fail "需要运行 systemd 的 Linux 服务器"
(( EUID == 0 )) || fail "请使用 root 或免密 sudo"
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) fail "仅支持 amd64 和 arm64" ;;
esac
for tool in curl sha256sum systemctl ss flock; do
  command -v "$tool" >/dev/null || fail "请先安装 $tool"
done
umask 077
exec 9>/run/lever-relay-install.lock
flock -n 9 || fail "另一项中继安装正在进行"
unit=lever-relay-standalone.service
file=/etc/systemd/system/$unit
bin=/usr/local/bin/lever-relay-standalone
data=/var/lib/lever-relay-standalone
marker='# Managed by Lever Relay installer v1'
if [[ -f $file ]] && grep -Fxq "$marker" "$file"; then
  port=$(sed -n 's/^ExecStart=.* --listen :\([0-9]*\)$/\1/p' "$file")
  [[ $port =~ ^[0-9]+$ && -x $bin ]] || fail "已有安装不完整，请检查 $file"
else
  [[ ! -e $file && ! -e $bin && ! -e $data ]] || fail "检测到已有文件，未覆盖安装"
  ! systemctl cat "$unit" >/dev/null 2>&1 || fail "已有同名服务，未覆盖安装"
  for port in 8443 9443 10443; do
    sockets=$(ss -H -lntu "sport = :$port")
    [[ -n $sockets ]] || break
  done
  [[ -z $sockets ]] || fail "8443、9443、10443 均已占用"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  asset=lever-relay-linux-$arch
  base=https://github.com/alfredxw/lever/releases/latest/download
  fetch() { curl --proto '=https' --proto-redir '=https' -fsSL --max-time 90 "$base/$1" -o "$tmp/$1"; }
  fetch SHA256SUMS
  digest=$(awk -v name="$asset" '$2==name {print $1}' "$tmp/SHA256SUMS")
  [[ $digest =~ ^[0-9a-f]{64}$ ]] || fail "GitHub 最新正式版缺少独立中继程序或校验值"
  fetch "$asset"
  echo "$digest  $tmp/$asset" | sha256sum -c - >/dev/null || fail "中继程序校验失败"
  cat > "$tmp/unit" <<UNIT
$marker
[Unit]
Description=Lever Standalone Relay
After=network.target
[Service]
DynamicUser=yes
StateDirectory=lever-relay-standalone
StateDirectoryMode=0700
Environment=LEVER_RELAY_DATA_DIR=$data
ExecStart=$bin --mode standalone --tls-self-signed --listen :$port
Restart=on-failure
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ProtectHome=yes
[Install]
WantedBy=multi-user.target
UNIT
  install -D -m755 "$tmp/$asset" "$bin"
  install -m644 "$tmp/unit" "$file"
  systemctl daemon-reload
fi
systemctl enable --now "$unit" >&2
for i in {1..20}; do
  if systemctl is-active --quiet "$unit" && [[ -s $data/relay.secret && -s $data/relay-tls.key ]]; then
    echo "$port"
    LEVER_RELAY_DATA_DIR="$data" "$bin" secret --tls-self-signed
    exit 0
  fi
  sleep .5
done
fail "中继未就绪，请检查 systemctl status $unit"
