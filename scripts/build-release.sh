#!/usr/bin/env bash
set -euo pipefail

package_dir=output/release
mkdir -p "$package_dir"

check_relay_deploy_files() {
  grep -Fxq "LEVER_RELAY_IMAGE=lever-relay:$VERSION" deploy/relay/.env.example
  grep -Fxq "LEVER_NODE_IMAGE=lever-node:$VERSION" deploy/relay/.env.example
  grep -Fq "\${LEVER_RELAY_IMAGE:-lever-relay:$VERSION}" deploy/relay/compose.yaml
  grep -Fq "\${LEVER_NODE_IMAGE:-lever-node:$VERSION}" deploy/relay/compose.yaml
  docker compose --env-file deploy/relay/.env.example -f deploy/relay/compose.yaml config --quiet
}

check_mobile_note_bundle() {
  local dir="$1"
  if [[ ! -s "$dir/mobile-note.html" ]]; then
    echo "Missing mobile note editor bundle in $dir." >&2
    echo "Rebuild with: pnpm --dir web exec vite build --mode mobile-note" >&2
    return 1
  fi
  local js_files=("$dir"/assets/mobile-note-*.js)
  if [[ ${#js_files[@]} -ne 1 || ! -s "${js_files[0]}" ]]; then
    echo "Expected exactly one mobile-note JS bundle in $dir/assets/." >&2
    return 1
  fi
  if ! grep -Fq "baseMarkdown" "${js_files[0]}" || grep -Fq "baseContent" "${js_files[0]}"; then
    echo "Stale mobile-note bundle detected in $dir (${js_files[0]}): expected Markdown protocol (baseMarkdown) without legacy baseContent." >&2
    return 1
  fi
}

check_mobile_note_bundles() {
  local android_dir="mobile/android/app/src/main/assets/NoteEditor"
  local ios_dir="mobile/ios/Lever/Resources/NoteEditor"
  check_mobile_note_bundle "$android_dir"
  check_mobile_note_bundle "$ios_dir"
  if ! diff -rq "$android_dir" "$ios_dir"; then
    echo "Android and iOS NoteEditor bundles are out of sync!" >&2
    echo "Rebuild with: pnpm --dir web exec vite build --mode mobile-note and copy web/dist-mobile-note/. to both $android_dir and $ios_dir." >&2
    return 1
  fi
}

build_relay_arch() {
  local arch="$1"
  local check_health="$2"
  local image="lever-relay:$VERSION"
  local node_image="lever-node:$VERSION"
  local relay_bin="$package_dir/lever-relay-linux-$arch"
  REQUIRE_WEB=1 WITH_NODE=1 RELAY_ARCH="$arch" RELAY_BIN_OUT="$relay_bin" \
    bash deploy/relay/build-image.sh "$VERSION"
  [[ "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$image")" == "linux/$arch" ]]
  [[ "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$node_image")" == "linux/$arch" ]]
  test -s "$relay_bin"

  local compressor=(gzip -n)
  if command -v pigz >/dev/null 2>&1; then
    compressor=(pigz -n)
  fi

  # Compress image archive and run read-only container health check concurrently.
  (docker save "$image" "$node_image" | "${compressor[@]}" > "$package_dir/lever-relay-$VERSION-linux-$arch.tar.gz") &
  local save_pid=$!

  local health_status=0
  if [[ "$check_health" == true ]]; then
    local container endpoint
    container=$(docker run --rm -d -p 127.0.0.1::8090 -e LEVER_RELAY_WEB_DIR=/srv/web "$image" --listen :8090)
    if ! endpoint=$(docker port "$container" 8090/tcp) || \
       ! curl --fail --silent --show-error --retry 10 --retry-delay 1 --retry-all-errors "http://$endpoint/healthz" || \
       ! curl --fail --silent --show-error --retry 3 --retry-delay 1 "http://$endpoint/" | grep -qi "<!doctype html>"; then
      docker logs "$container" >&2 || true
      docker stop "$container" >/dev/null || true
      health_status=1
    else
      docker stop "$container" >/dev/null
    fi
  fi

  local save_status=0
  wait "$save_pid" || save_status=$?
  if (( health_status != 0 || save_status != 0 )); then
    return 1
  fi
}

case "$1" in
  check-mobile-note)
    check_mobile_note_bundles
    ;;
  macos)
    if [[ "${SKIP_WEB_BUILD:-0}" == "1" ]]; then
      test -s web/dist/index.html
    else
      pnpm --dir web install --frozen-lockfile
      pnpm --dir web build
    fi
    rm -rf desktop/resources/bin
    mkdir -p desktop/resources/bin
    # Force arm64 CGO cross-compilation so Apple native Bonjour (internal/bonjour/apple.go)
    # is always linked even when packaging on an Intel macOS runner.
    CGO_ENABLED=1 \
      CC="clang -arch arm64" \
      GOOS=darwin GOARCH=arm64 go build -trimpath \
      -ldflags "-X lever/internal/host.DesktopVersion=$VERSION" \
      -o desktop/resources/bin/lever ./cmd/lever
    pnpm --dir desktop install --frozen-lockfile
    if [[ "$SIGN_RELEASE" == true ]]; then
      : "${MACOS_SIGNING_P12_BASE64:?Set the MACOS_SIGNING_P12_BASE64 secret}"
      : "${MACOS_SIGNING_P12_PASSWORD:?Set the MACOS_SIGNING_P12_PASSWORD secret}"
      : "${APPLE_NOTARY_KEY_P8:?Set the APPLE_NOTARY_KEY_P8 secret}"
      : "${APPLE_NOTARY_KEY_ID:?Set the APPLE_NOTARY_KEY_ID secret}"
      : "${APPLE_NOTARY_ISSUER_ID:?Set the APPLE_NOTARY_ISSUER_ID secret}"
      umask 077
      signing_dir=$(mktemp -d)
      trap 'rm -rf "$signing_dir"' EXIT
      printf '%s\n' "$APPLE_NOTARY_KEY_P8" > "$signing_dir/AuthKey.p8"
      export CSC_LINK="$MACOS_SIGNING_P12_BASE64"
      export CSC_KEY_PASSWORD="$MACOS_SIGNING_P12_PASSWORD"
      export APPLE_API_KEY="$signing_dir/AuthKey.p8"
      export APPLE_API_KEY_ID="$APPLE_NOTARY_KEY_ID"
      export APPLE_API_ISSUER="$APPLE_NOTARY_ISSUER_ID"
      unset MACOS_SIGNING_P12_BASE64 MACOS_SIGNING_P12_PASSWORD APPLE_NOTARY_KEY_P8
      umask 022
    else
      export CSC_IDENTITY_AUTO_DISCOVERY=false
    fi

    rm -rf desktop/dist
    app=desktop/dist/mac-arm64/Lever.app
    dmg="desktop/dist/lever-$VERSION-macos-arm64.dmg"
    zip="desktop/dist/lever-$VERSION-macos-arm64.zip"
    blockmap="$zip.blockmap"
    manifest="desktop/dist/latest-mac.yml"
    darwin_addons=(
      "$app/Contents/Resources/app.asar.unpacked/out/main/display_darwin.node"
      "$app/Contents/Resources/app.asar.unpacked/out/main/input_darwin.node"
      "$app/Contents/Resources/app.asar.unpacked/out/main/tray_appearance_darwin.node"
      "$app/Contents/Resources/app.asar.unpacked/out/main/keychain_darwin.node"
    )

    if [[ "$SIGN_RELEASE" == true ]]; then
      # Sign and package DMG first without electron-builder's separate .app notarization pass.
      # Apple's notary service recursively notarizes both the DMG and embedded Lever.app in one pass.
      LEVER_MAC_ARCH=arm64 pnpm --dir desktop build
      pnpm --dir desktop exec electron-builder --mac dmg --arm64 --publish never -c.mac.notarize=false
    else
      pnpm --dir desktop pack:mac
    fi

    if [[ "$(lipo -archs "$app/Contents/MacOS/Lever")" != arm64 ]]; then
      echo 'Expected an Apple Silicon Electron executable.' >&2
      exit 1
    fi
    if [[ "$(lipo -archs "$app/Contents/Resources/bin/lever")" != arm64 ]]; then
      echo 'Expected an Apple Silicon Go sidecar executable.' >&2
      exit 1
    fi
    if ! nm -u "$app/Contents/Resources/bin/lever" | grep -q '_DNSServiceRegister'; then
      echo 'Expected Go sidecar to link native Apple Bonjour (CGO).' >&2
      exit 1
    fi
    for addon in "${darwin_addons[@]}"; do
      if [[ "$(lipo -archs "$addon")" != arm64 ]]; then
        echo "Expected an Apple Silicon macOS native addon: $addon" >&2
        exit 1
      fi
    done

    if [[ "$SIGN_RELEASE" == true ]]; then
      test -s "$dmg"
      xcrun notarytool submit "$dmg" \
        --key "$APPLE_API_KEY" \
        --key-id "$APPLE_API_KEY_ID" \
        --issuer "$APPLE_API_ISSUER" \
        --wait
      xcrun stapler staple "$dmg"
      xcrun stapler staple "$app"
      # Build auto-update ZIP, blockmap, and latest-mac.yml directly from the signed & stapled .app.
      pnpm --dir desktop exec electron-builder --mac zip --arm64 --prepackaged "$PWD/$app" --publish never -c.mac.notarize=false
      # Append the post-stapled DMG entry to latest-mac.yml so the manifest stays complete and hash-accurate.
      node - "$manifest" "$dmg" <<'EOF'
const crypto = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");
const [manifestPath, dmgPath] = process.argv.slice(2);
const dmgName = path.basename(dmgPath);
const dmgBytes = fs.readFileSync(dmgPath);
const sha512 = crypto.createHash("sha512").update(dmgBytes).digest("base64");
const size = dmgBytes.length;
const text = fs.readFileSync(manifestPath, "utf8");
if (!text.includes(`url: ${dmgName}`)) {
  const entry = `  - url: ${dmgName}\n    sha512: ${sha512}\n    size: ${size}\n`;
  const idx = text.indexOf("\npath: ");
  if (idx === -1) {
    throw new Error(`Unexpected latest-mac.yml layout in ${manifestPath}`);
  }
  fs.writeFileSync(manifestPath, text.slice(0, idx + 1) + entry + text.slice(idx + 1));
}
EOF
      codesign --verify --deep --strict "$app"
      codesign --verify --strict "$app/Contents/Resources/bin/lever"
      for addon in "${darwin_addons[@]}"; do
        codesign --verify --strict "$addon"
      done
      xcrun stapler validate "$app"
      xcrun stapler validate "$dmg"
    fi

    for f in "$dmg" "$zip" "$blockmap" "$manifest"; do
      test -s "$f"
    done
    hdiutil verify "$dmg"
    cp "$dmg" "$zip" "$blockmap" "$manifest" "$package_dir/"
    ;;
  windows)
    if [[ "${SKIP_WEB_BUILD:-0}" == "1" ]]; then
      test -s web/dist/index.html
    else
      pnpm --dir web install --frozen-lockfile
      pnpm --dir web build
    fi
    rm -rf desktop/resources/bin
    mkdir -p desktop/resources/bin
    GOOS=windows GOARCH=amd64 go build -trimpath \
      -ldflags "-X lever/internal/host.DesktopVersion=$VERSION" \
      -o desktop/resources/bin/lever.exe ./cmd/lever
    pnpm --dir desktop install --frozen-lockfile
    rm -rf desktop/dist
    pnpm --dir desktop pack:win
    installer="desktop/dist/lever-$VERSION-windows-amd64-setup.exe"
    blockmap="$installer.blockmap"
    manifest="desktop/dist/latest.yml"
    for f in "$installer" "$blockmap" "$manifest"; do
      test -s "$f"
    done
    cp "$installer" "$blockmap" "$manifest" "$package_dir/"
    ;;
  android)
    check_mobile_note_bundle "mobile/android/app/src/main/assets/NoteEditor"
    apk="$package_dir/lever-mobile-$VERSION-android.apk"
    build_tools="$ANDROID_HOME/build-tools/36.0.0"
    source_apk="mobile/dist/android/lever-mobile-$VERSION.apk"
    if [[ "$SIGN_RELEASE" == true ]]; then
      : "${ANDROID_KEYSTORE_BASE64:?Set the ANDROID_KEYSTORE_BASE64 secret}"
      : "${ANDROID_KEYSTORE_PASSWORD:?Set the ANDROID_KEYSTORE_PASSWORD secret}"
      : "${ANDROID_KEY_ALIAS:?Set the ANDROID_KEY_ALIAS secret}"
      umask 077
      signing_dir=$(mktemp -d)
      trap 'rm -rf "$signing_dir"' EXIT
      printf '%s' "$ANDROID_KEYSTORE_BASE64" | base64 -d > "$signing_dir/lever.keystore"
      export ANDROID_KEY_PASSWORD="${ANDROID_KEY_PASSWORD:-$ANDROID_KEYSTORE_PASSWORD}"
      "$build_tools/apksigner" sign --ks "$signing_dir/lever.keystore" \
        --ks-key-alias "$ANDROID_KEY_ALIAS" --ks-pass env:ANDROID_KEYSTORE_PASSWORD \
        --key-pass env:ANDROID_KEY_PASSWORD --out "$apk" "$source_apk"
    else
      cp "$source_apk" "$apk"
    fi
    signer=$("$build_tools/apksigner" verify --print-certs "$apk")
    printf '%s\n' "$signer"
    if [[ "$SIGN_RELEASE" == true && "$signer" == *'CN=Android Debug'* ]]; then
      echo 'The release APK requires a distribution key.' >&2
      exit 1
    fi
    package=$("$build_tools/aapt" dump badging "$apk")
    [[ "$package" == *"package: name='app.lever.mobile'"*"versionName='$VERSION'"* ]]
    [[ "$package" == *"'arm64-v8a'"* ]]
    ;;
  relay-amd64)
    check_relay_deploy_files
    build_relay_arch amd64 true
    make relay-deploy VERSION="$VERSION"
    mv "output/remote/lever-relay-deploy-$VERSION.tar.gz" "$package_dir/"
    ;;
  relay-arm64)
    build_relay_arch arm64 true
    ;;
  relay)
    check_relay_deploy_files
    host_arch=$(go env GOARCH)
    for arch in arm64 amd64; do
      check_health=false
      if [[ "$host_arch" == "$arch" ]]; then
        check_health=true
      fi
      build_relay_arch "$arch" "$check_health"
    done
    make relay-deploy VERSION="$VERSION"
    mv "output/remote/lever-relay-deploy-$VERSION.tar.gz" "$package_dir/"
    ;;
  *)
    echo "Unknown release target: $1" >&2
    exit 1
    ;;
esac
