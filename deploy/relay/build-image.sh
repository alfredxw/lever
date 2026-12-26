#!/usr/bin/env bash
set -euo pipefail
version=${1:-0.7.0}
root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$root"
arch=${RELAY_ARCH:-$(go env GOARCH)}
export DOCKER_BUILDKIT="${DOCKER_BUILDKIT:-1}"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/data" "$stage/tmp" "$stage/web"
chmod 700 "$stage/data" "$stage/tmp"
chmod 755 "$stage/web"

if [[ -d web/dist-cloud ]] && [[ -f web/dist-cloud/cloud.html || -f web/dist-cloud/index.html ]]; then
  cp -R web/dist-cloud/. "$stage/web/"
  chmod -R a+rX "$stage/web"
elif [[ ${REQUIRE_WEB:-0} == 1 ]]; then
  echo "Missing web/dist-cloud bundle. Build it first with: pnpm --dir web build:cloud" >&2
  exit 1
fi
for bundle in /etc/ssl/certs/ca-certificates.crt /etc/ssl/cert.pem; do
  if test -f "$bundle"; then cp -L "$bundle" "$stage/ca-certificates.crt"; break; fi
done
test -s "$stage/ca-certificates.crt"
cp deploy/relay/Dockerfile "$stage/"

# Build lever-relay (and lever when WITH_NODE=1) in parallel to utilize multi-core runners.
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags='-s -w' -o "$stage/lever-relay" ./cmd/lever-relay &
relay_go_pid=$!

node_go_pid=""
if [[ ${WITH_NODE:-0} == 1 ]]; then
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags='-s -w' -o "$stage/lever" ./cmd/lever &
  node_go_pid=$!
fi

relay_go_status=0
wait "$relay_go_pid" || relay_go_status=$?
if (( relay_go_status == 0 )) && [[ -n "${RELAY_BIN_OUT:-}" ]]; then
  mkdir -p "$(dirname "$RELAY_BIN_OUT")"
  cp "$stage/lever-relay" "$RELAY_BIN_OUT"
fi

relay_docker_pid=""
if (( relay_go_status == 0 )); then
  docker build --platform "linux/$arch" -t "lever-relay:$version" "$stage" &
  relay_docker_pid=$!
fi

node_go_status=0
node_docker_pid=""
if [[ -n "$node_go_pid" ]]; then
  wait "$node_go_pid" || node_go_status=$?
  if (( node_go_status == 0 )); then
    docker build --platform "linux/$arch" -f deploy/relay/Dockerfile.node -t "lever-node:$version" "$stage" &
    node_docker_pid=$!
  fi
fi

relay_docker_status=0
if [[ -n "$relay_docker_pid" ]]; then
  wait "$relay_docker_pid" || relay_docker_status=$?
fi

node_docker_status=0
if [[ -n "$node_docker_pid" ]]; then
  wait "$node_docker_pid" || node_docker_status=$?
fi

if (( relay_go_status != 0 || node_go_status != 0 || relay_docker_status != 0 || node_docker_status != 0 )); then
  exit 1
fi
