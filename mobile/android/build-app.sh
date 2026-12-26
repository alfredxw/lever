#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ANDROID_DIR="$ROOT/mobile/android"
DIST_DIR="$ROOT/mobile/dist/android"
VERSION="${VERSION:-0.7.0}"
ABIS="${ANDROID_ABIS:-arm64-v8a}"
BUILD_TYPE="${ANDROID_BUILD_TYPE:-release}"

# Resolve Java 17 if JAVA_HOME is unset
if [[ -z "${JAVA_HOME:-}" ]]; then
  for candidate in \
    "/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home" \
    "/usr/local/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home"; do
    if [[ -d "$candidate" ]]; then
      export JAVA_HOME="$candidate"
      break
    fi
  done
fi

# Resolve Android SDK if ANDROID_HOME is unset
if [[ -z "${ANDROID_HOME:-}" ]]; then
  for candidate in \
    "$HOME/Library/Android/sdk" \
    "/opt/homebrew/share/android-commandlinetools" \
    "$HOME/Android/Sdk"; do
    if [[ -d "$candidate/platforms" ]]; then
      export ANDROID_HOME="$candidate"
      break
    fi
  done
fi

if [[ -z "${ANDROID_HOME:-}" ]]; then
  echo "ANDROID_HOME is not set and no Android SDK was found." >&2
  exit 1
fi

export ANDROID_SDK_ROOT="${ANDROID_SDK_ROOT:-$ANDROID_HOME}"
export PATH="${JAVA_HOME:+$JAVA_HOME/bin:}$PATH"

# 1 & 2. Build Go Core JNI shared libraries and offline web assets in parallel.
# Both steps write to disjoint directories (jniLibs/build/core vs assets/dist-mobile-note).
ASSETS_DIR="$ANDROID_DIR/app/src/main/assets"
NOTE_SRC="$ROOT/web/dist-mobile-note"
VENDOR_SRC="$ROOT/mobile/ios/Lever/Resources/Vendor"
WEB_MERMAID="$ROOT/web/node_modules/mermaid/dist/mermaid.min.js"

build_web_assets() {
  if [[ ! -d "$ROOT/web/node_modules" ]]; then
    pnpm --dir "$ROOT/web" install --frozen-lockfile
  fi

  if [[ "${SKIP_WEB:-0}" != "1" || ! -f "$NOTE_SRC/mobile-note.html" ]]; then
    echo "Building mobile-note offline editor bundle..."
    pnpm --dir "$ROOT/web" exec vite build --mode mobile-note
  fi

  node "$ROOT/web/scripts/build-mobile-desktop.mjs" "$ASSETS_DIR/Desktop"

  if [[ ! -f "$ASSETS_DIR/Terminal/mobile-terminal.html" ]]; then
    echo "Building mobile-terminal offline xterm bundle..."
    pnpm --dir "$ROOT/web" exec vite build --mode mobile-terminal
  fi

  rm -rf "$ASSETS_DIR/NoteEditor" "$ASSETS_DIR/Vendor"
  mkdir -p "$ASSETS_DIR/NoteEditor" "$ASSETS_DIR/Vendor"
  cp -R "$NOTE_SRC/." "$ASSETS_DIR/NoteEditor/"
  if [[ -f "$VENDOR_SRC/mermaid.min.js" ]]; then
    cp "$VENDOR_SRC/mermaid.min.js" "$ASSETS_DIR/Vendor/mermaid.min.js"
  elif [[ -f "$WEB_MERMAID" ]]; then
    cp "$WEB_MERMAID" "$ASSETS_DIR/Vendor/mermaid.min.js"
  fi
}

core_pid=""
if [[ "${SKIP_CORE:-0}" != "1" ]]; then
  (ANDROID_ABIS="$ABIS" bash "$ANDROID_DIR/build-core.sh") &
  core_pid=$!
fi

build_web_assets &
web_pid=$!

core_status=0
web_status=0
if [[ -n "$core_pid" ]]; then
  wait "$core_pid" || core_status=$?
fi
wait "$web_pid" || web_status=$?
if (( core_status != 0 || web_status != 0 )); then
  exit 1
fi

# 3. Compute numeric versionCode from semver (e.g. 0.3.0 -> 300)
VERSION_CODE="$(echo "$VERSION" | awk -F. '{ printf "%d", ($1 * 10000) + ($2 * 100) + $3 }')"
if [[ -z "$VERSION_CODE" || "$VERSION_CODE" -le 0 ]]; then
  VERSION_CODE=1
fi

GRADLE_ARGS=(
  "-PleverVersionName=$VERSION"
  "-PleverVersionCode=$VERSION_CODE"
  "-PleverAbis=$ABIS"
)

if [[ -n "${ANDROID_KEYSTORE_PATH:-}" ]]; then
  GRADLE_ARGS+=(
    "-PleverKeystore=$ANDROID_KEYSTORE_PATH"
    "-PleverKeystorePassword=${ANDROID_KEYSTORE_PASSWORD:-}"
    "-PleverKeyAlias=${ANDROID_KEY_ALIAS:-}"
    "-PleverKeyPassword=${ANDROID_KEY_PASSWORD:-${ANDROID_KEYSTORE_PASSWORD:-}}"
  )
fi

TASK="assembleRelease"
OUT_SUB="release"
if [[ "$BUILD_TYPE" == "debug" ]]; then
  TASK="assembleDebug"
  OUT_SUB="debug"
fi

echo "Building Android native APK ($TASK, version=$VERSION, code=$VERSION_CODE, abis=$ABIS)..."
(
  cd "$ANDROID_DIR"
  ./gradlew "$TASK" "${GRADLE_ARGS[@]}"
)

APK_SRC="$(find "$ANDROID_DIR/app/build/outputs/apk/$OUT_SUB" -name '*.apk' | head -n 1)"
if [[ -z "$APK_SRC" || ! -f "$APK_SRC" ]]; then
  echo "Expected APK not found under $ANDROID_DIR/app/build/outputs/apk/$OUT_SUB" >&2
  exit 1
fi

mkdir -p "$DIST_DIR"
APK_DST="$DIST_DIR/lever-mobile-$VERSION.apk"
cp "$APK_SRC" "$APK_DST"
ls -lh "$APK_DST"
echo "Built $APK_DST"
