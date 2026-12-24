#!/usr/bin/env bash
set -euo pipefail

MODE="${1:-simulator}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IOS_DIR="$ROOT/mobile/ios"
PROJ="$IOS_DIR/Lever.xcodeproj"
BUILD_ROOT="$IOS_DIR/build"
STAGE_DIR=""

cleanup() {
  if [[ -n "$STAGE_DIR" && -d "$STAGE_DIR" ]]; then
    rm -rf "$STAGE_DIR"
  fi
}
trap cleanup EXIT

prepare_project() {
  bash "$IOS_DIR/build-core.sh"
  node "$ROOT/web/scripts/build-mobile-desktop.mjs" "$IOS_DIR/Lever/Resources/Desktop"
  pnpm --dir "$ROOT/web" exec vite build --mode mobile-note
  rm -rf "$IOS_DIR/Lever/Resources/NoteEditor"
  mkdir -p "$IOS_DIR/Lever/Resources/NoteEditor"
  cp -R "$ROOT/web/dist-mobile-note/." "$IOS_DIR/Lever/Resources/NoteEditor/"
  IOS_BUILD_NUMBER=1 python3 "$IOS_DIR/generate-xcodeproj.py"
}

resolve_team() {
  local team="${IOS_TEAM:-}"
  if [[ -z "$team" ]]; then
    for cert in "Apple Distribution" "Apple Development"; do
      team="$(security find-certificate -c "$cert" -p 2>/dev/null | openssl x509 -noout -subject 2>/dev/null | sed -n 's/.*OU=\([A-Z0-9]\{10\}\).*/\1/p' | head -n 1 || true)"
      if [[ -n "$team" ]]; then
        break
      fi
    done
  fi
  if [[ -z "$team" ]]; then
    echo "error: no Apple signing team found; pass IOS_TEAM=<TEAM_ID>" >&2
    exit 1
  fi
  printf '%s\n' "$team"
}

resolve_version() {
  ROOT="$ROOT" python3 - <<'PY'
import json
import os
import re
import sys
from pathlib import Path

raw = (os.environ.get("IOS_VERSION") or os.environ.get("VERSION") or "").strip()
if not raw:
    pkg = Path(os.environ["ROOT"]) / "desktop" / "package.json"
    if pkg.exists():
        raw = str(json.loads(pkg.read_text(encoding="utf-8")).get("version", "")).strip()
if not raw:
    raw = "0.7.0"
version = raw.split("-", 1)[0].strip()
if not re.fullmatch(r"\d+(?:\.\d+){0,2}", version):
    print(f"error: invalid iOS version {raw!r}; expected MAJOR.MINOR.PATCH", file=sys.stderr)
    sys.exit(1)
print(version)
PY
}

resolve_build_number() {
  local mode="$1"
  local build="${IOS_BUILD_NUMBER:-}"
  if [[ -z "$build" ]]; then
    if [[ "$mode" == "testflight" ]]; then
      build="$(date -u +%Y%m%d%H%M)"
    else
      build="1"
    fi
  fi
  if [[ ! "$build" =~ ^[0-9]+(\.[0-9]+){0,2}$ || ${#build} -gt 18 ]]; then
    echo "error: invalid IOS_BUILD_NUMBER '$build'; expected 1-3 dot-separated integers (max 18 chars)" >&2
    exit 1
  fi
  printf '%s\n' "$build"
}

AUTH_ARGS=()
resolve_auth_args() {
  AUTH_ARGS=()
  local key_path="${APPLE_API_KEY_PATH:-${APPLE_API_KEY:-}}"
  local key_id="${APPLE_API_KEY_ID:-}"
  local issuer_id="${APPLE_API_ISSUER_ID:-${APPLE_API_ISSUER:-}}"
  if [[ -z "$key_path" && -z "$key_id" && -z "$issuer_id" ]]; then
    return 0
  fi
  if [[ -z "$key_path" || -z "$key_id" || -z "$issuer_id" ]]; then
    echo "error: APPLE_API_KEY_PATH (or APPLE_API_KEY), APPLE_API_KEY_ID, and APPLE_API_ISSUER_ID (or APPLE_API_ISSUER) must all be set together" >&2
    exit 1
  fi
  if [[ ! -f "$key_path" ]]; then
    echo "error: App Store Connect API key file not found: $key_path" >&2
    exit 1
  fi
  AUTH_ARGS=(
    -authenticationKeyPath "$key_path"
    -authenticationKeyID "$key_id"
    -authenticationKeyIssuerID "$issuer_id"
  )
}

verify_archive_bundle() {
  local archive="$1"
  local expected_version="$2"
  local expected_build="$3"
  local app="$archive/Products/Applications/Lever.app"

  local bundle plist ver bld
  for bundle in \
    "$app" \
    "$app/PlugIns/LeverLiveActivityExtension.appex" \
    "$app/PlugIns/LeverNotificationServiceExtension.appex" \
    "$app/PlugIns/LeverShareExtension.appex"; do
    if [[ ! -f "$bundle/PrivacyInfo.xcprivacy" ]]; then
      echo "error: missing PrivacyInfo.xcprivacy in $(basename "$bundle")" >&2
      exit 1
    fi
    plist="$bundle/Info.plist"
    ver="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$plist")"
    bld="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleVersion' "$plist")"
    if [[ "$ver" != "$expected_version" || "$bld" != "$expected_build" ]]; then
      echo "error: version mismatch in $(basename "$bundle"): got $ver ($bld), expected $expected_version ($expected_build)" >&2
      exit 1
    fi
  done
}

resolve_ios_device() {
  if [[ -n "${IOS_DEVICE:-}" ]]; then
    printf '%s\n' "$IOS_DEVICE"
    return 0
  fi

  python3 - <<'PY'
import json
import subprocess
import sys

proc = subprocess.run(
    ["xcrun", "devicectl", "list", "devices", "--json-output", "-"],
    capture_output=True,
    text=True,
)
if proc.returncode != 0:
    msg = (proc.stderr or proc.stdout).strip()
    print(f"error: failed to list iOS devices via devicectl: {msg}", file=sys.stderr)
    sys.exit(1)

data = json.loads(proc.stdout)
devices = []
for item in data.get("result", {}).get("devices", []):
    props = item.get("properties") or {}
    hw = props.get("hardware") or item.get("hardwareProperties") or {}
    conn = props.get("connection") or item.get("connectionProperties") or {}
    state = props.get("state") or item.get("deviceProperties") or {}
    if hw.get("reality") != "physical":
        continue
    if hw.get("platform") != "iOS":
        continue
    if conn.get("pairingState") != "paired":
        continue
    transport = conn.get("transportType")
    if not transport:
        continue
    udid = hw.get("udid") or item.get("identifier")
    name = state.get("name") or (item.get("deviceProperties") or {}).get("name") or udid
    if udid:
        devices.append((name, udid, transport))

if not devices:
    print(
        "error: no reachable paired physical iOS device found; connect via USB or the same Wi-Fi, or pass IOS_DEVICE=<UDID|NAME>",
        file=sys.stderr,
    )
    sys.exit(1)

if len(devices) > 1:
    print("error: multiple reachable paired iOS devices found; pass IOS_DEVICE=<UDID|NAME>:", file=sys.stderr)
    for name, udid, transport in devices:
        print(f"  - {name} ({udid}, {transport})", file=sys.stderr)
    sys.exit(1)

name, udid, transport = devices[0]
print(f"Target iOS device: {name} ({udid}, {transport})", file=sys.stderr)
print(udid)
PY
}

build_device() {
  TEAM="$(resolve_team)"
  APP_VERSION="$(resolve_version)"
  BUILD_NUMBER="$(resolve_build_number device)"
  resolve_auth_args

  prepare_project

  ARCHIVE="$BUILD_ROOT/Lever.xcarchive"
  EXPORT_DIR="$BUILD_ROOT/export"
  EXPORT_PLIST="$BUILD_ROOT/ExportOptions.plist"
  rm -rf "$ARCHIVE" "$EXPORT_DIR"
  mkdir -p "$BUILD_ROOT"

  cat > "$EXPORT_PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>method</key>
	<string>debugging</string>
	<key>signingStyle</key>
	<string>automatic</string>
	<key>teamID</key>
	<string>${TEAM}</string>
</dict>
</plist>
EOF

  xcodebuild \
    -project "$PROJ" \
    -scheme Lever \
    -clonedSourcePackagesDirPath "$BUILD_ROOT/sim/SourcePackages" \
    -configuration Release \
    -destination 'generic/platform=iOS' \
    -archivePath "$ARCHIVE" \
    DEVELOPMENT_TEAM="$TEAM" \
    MARKETING_VERSION="$APP_VERSION" \
    CURRENT_PROJECT_VERSION="$BUILD_NUMBER" \
    -allowProvisioningUpdates \
    ${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"} \
    archive

  verify_archive_bundle "$ARCHIVE" "$APP_VERSION" "$BUILD_NUMBER"

  xcodebuild \
    -exportArchive \
    -archivePath "$ARCHIVE" \
    -exportPath "$EXPORT_DIR" \
    -exportOptionsPlist "$EXPORT_PLIST" \
    -allowProvisioningUpdates \
    ${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}

  OUT_DIR="$ROOT/mobile/dist/ios-arm64"
  mkdir -p "$OUT_DIR"
  cp "$EXPORT_DIR/Lever.ipa" "$OUT_DIR/Lever.ipa"
  echo "Built $OUT_DIR/Lever.ipa (v${APP_VERSION} build ${BUILD_NUMBER})"
}

build_testflight() {
  TEAM="$(resolve_team)"
  APP_VERSION="$(resolve_version)"
  BUILD_NUMBER="$(resolve_build_number testflight)"
  resolve_auth_args

  local upload="${IOS_UPLOAD:-1}"
  local export_dest="upload"
  if [[ "$upload" == "0" ]]; then
    export_dest="export"
  elif [[ "$upload" != "1" ]]; then
    echo "error: IOS_UPLOAD must be 0 or 1 (got '$upload')" >&2
    exit 1
  fi

  prepare_project

  ARCHIVE="$BUILD_ROOT/Lever-TestFlight.xcarchive"
  EXPORT_DIR="$BUILD_ROOT/export-testflight"
  EXPORT_PLIST="$BUILD_ROOT/ExportOptions-TestFlight.plist"
  rm -rf "$ARCHIVE" "$EXPORT_DIR"
  mkdir -p "$BUILD_ROOT"

  cat > "$EXPORT_PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>destination</key>
	<string>${export_dest}</string>
	<key>manageAppVersionAndBuildNumber</key>
	<false/>
	<key>method</key>
	<string>app-store-connect</string>
	<key>signingStyle</key>
	<string>automatic</string>
	<key>teamID</key>
	<string>${TEAM}</string>
	<key>uploadSymbols</key>
	<true/>
</dict>
</plist>
EOF

  echo "Archiving Lever v${APP_VERSION} (build ${BUILD_NUMBER}) for TestFlight (team ${TEAM})..."
  xcodebuild \
    -project "$PROJ" \
    -scheme Lever \
    -clonedSourcePackagesDirPath "$BUILD_ROOT/sim/SourcePackages" \
    -configuration Release \
    -destination 'generic/platform=iOS' \
    -archivePath "$ARCHIVE" \
    DEVELOPMENT_TEAM="$TEAM" \
    MARKETING_VERSION="$APP_VERSION" \
    CURRENT_PROJECT_VERSION="$BUILD_NUMBER" \
    -allowProvisioningUpdates \
    ${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"} \
    archive

  verify_archive_bundle "$ARCHIVE" "$APP_VERSION" "$BUILD_NUMBER"

  xcodebuild \
    -exportArchive \
    -archivePath "$ARCHIVE" \
    -exportPath "$EXPORT_DIR" \
    -exportOptionsPlist "$EXPORT_PLIST" \
    -allowProvisioningUpdates \
    ${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}

  if [[ "$upload" == "0" ]]; then
    OUT_DIR="$ROOT/mobile/dist/ios-testflight"
    mkdir -p "$OUT_DIR"
    cp "$EXPORT_DIR/Lever.ipa" "$OUT_DIR/Lever.ipa"
    echo "Exported TestFlight IPA to $OUT_DIR/Lever.ipa (v${APP_VERSION} build ${BUILD_NUMBER})"
  else
    echo "Uploaded Lever v${APP_VERSION} (build ${BUILD_NUMBER}) to App Store Connect / TestFlight"
  fi
}

install_device() {
  local device="$1"
  local ipa="$ROOT/mobile/dist/ios-arm64/Lever.ipa"
  STAGE_DIR="$(mktemp -d)"
  ditto -xk "$ipa" "$STAGE_DIR"

  local app_bundle="$STAGE_DIR/Payload/Lever.app"
  if [[ ! -d "$app_bundle" ]]; then
    echo "error: Payload/Lever.app not found inside $ipa" >&2
    exit 1
  fi

  xcrun devicectl device install app --device "$device" "$app_bundle"
  if [[ "${IOS_LAUNCH:-0}" == "1" ]]; then
    xcrun devicectl device process launch --device "$device" app.lever.mobile
  fi
}

case "$MODE" in
  simulator)
    prepare_project
    DERIVED="$BUILD_ROOT/sim"
    xcodebuild \
      -project "$PROJ" \
      -scheme Lever \
      -configuration Debug \
      -destination 'generic/platform=iOS Simulator' \
      -derivedDataPath "$DERIVED" \
      ARCHS=arm64 \
      ENABLE_DEBUG_DYLIB=NO \
      CODE_SIGN_ENTITLEMENTS="" \
      CODE_SIGN_IDENTITY="-" \
      CODE_SIGN_STYLE=Manual \
      build

    OUT_DIR="$ROOT/mobile/dist/ios-simulator"
    mkdir -p "$OUT_DIR"
    rm -rf "$OUT_DIR/Lever.app"
    cp -R "$DERIVED/Build/Products/Debug-iphonesimulator/Lever.app" "$OUT_DIR/Lever.app"
    echo "Built $OUT_DIR/Lever.app"
    ;;

  device)
    build_device
    ;;

  install)
    DEVICE="$(resolve_ios_device)"
    build_device
    install_device "$DEVICE"
    ;;

  testflight)
    build_testflight
    ;;

  *)
    echo "usage: $0 [simulator|device|install|testflight]" >&2
    exit 1
    ;;
esac
