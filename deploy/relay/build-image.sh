#!/usr/bin/env bash
set -euo pipefail
version=${1:-0.5.0}
root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$root"
arch=${RELAY_ARCH:-$(go env GOARCH)}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/data" "$stage/tmp" "$stage/web"
chmod 700 "$stage/data" "$stage/tmp"
chmod 755 "$stage/web"
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags='-s -w' -o "$stage/lever-relay" ./cmd/lever-relay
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
docker build --platform "linux/$arch" -t "lever-relay:$version" "$stage"

if [[ ${WITH_NODE:-0} == 1 ]]; then
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags='-s -w' -o "$stage/lever" ./cmd/lever
  docker build --platform "linux/$arch" -f deploy/relay/Dockerfile.node -t "lever-node:$version" "$stage"
fi
