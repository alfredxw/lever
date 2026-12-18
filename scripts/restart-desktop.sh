#!/bin/bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"

if [ "$(uname -s)" != Darwin ]; then
    echo "Error: this script requires macOS." >&2
    exit 1
fi
case "$(uname -m)" in
    arm64) BUNDLE_DIR="${ROOT_DIR}/desktop/dist/mac-arm64" ;;
    x86_64) BUNDLE_DIR="${ROOT_DIR}/desktop/dist/mac" ;;
    *) echo "Error: unsupported macOS architecture." >&2; exit 1 ;;
esac

for tool in go node pnpm clang shlock osascript lsof ps; do
    if ! command -v "${tool}" >/dev/null 2>&1; then
        echo "Error: ${tool} is required." >&2
        exit 1
    fi
done

FORCE_RESTART=false
WAIT_NON_INTERACTIVE=false
PASS_ARGS=()
while [ $# -gt 0 ]; do
    case "$1" in
        -f|--force)
            FORCE_RESTART=true
            shift
            ;;
        --wait)
            WAIT_NON_INTERACTIVE=true
            shift
            ;;
        --)
            shift
            while [ $# -gt 0 ]; do
                PASS_ARGS+=("$1")
                shift
            done
            ;;
        *)
            PASS_ARGS+=("$1")
            shift
            ;;
    esac
done

cd "${ROOT_DIR}"
DEV_PATH="${ROOT_DIR}/bin/desktop/lever"
RESOURCES_BIN_PATH="${ROOT_DIR}/desktop/resources/bin/lever"
mkdir -p bin/desktop
LOCK_PATH="${ROOT_DIR}/bin/.restart-desktop.lock"
if ! shlock -f "${LOCK_PATH}" -p "$$"; then
    echo "Error: another desktop restart is in progress or the build directory is not writable." >&2
    exit 1
fi
SAVED_STTY=""
if [ -t 0 ]; then
    SAVED_STTY="$(stty -g 2>/dev/null || true)"
fi
cleanup() {
    if [ -n "${SAVED_STTY}" ]; then
        stty "${SAVED_STTY}" 2>/dev/null || true
    fi
    rm -f "${LOCK_PATH}"
}
trap cleanup EXIT

checkout_desktop() {
    local executable
    executable="$(ps -ww -p "$1" -o comm=)" || return 1
    case "${executable}" in
        "${DEV_PATH}"|"${RESOURCES_BIN_PATH}"|"${ROOT_DIR}/bin/lever"|"${BUNDLE_DIR}/"[Ll]ever.app/Contents/MacOS/[Ll]ever|"${BUNDLE_DIR}/"[Ll]ever.app/Contents/Resources/bin/lever|"${ROOT_DIR}/desktop/node_modules/"*"/Electron.app/Contents/MacOS/Electron") return 0 ;;
        *) return 1 ;;
    esac
}

verify_lock_holders() {
    local holders pid
    holders="$(lsof -w -t -- "${DATA_DIR}/lever.lock" 2>/dev/null || true)"
    for pid in ${holders}; do
        if ! checkout_desktop "${pid}" && kill -0 "${pid}" 2>/dev/null; then
            echo "Error: ${DATA_DIR} is in use by another Lever server (PID ${pid})." >&2
            exit 1
        fi
    done
    [ -n "${holders}" ]
}

stop_checkout_pids() {
    local label="$1"
    shift
    [ $# -gt 0 ] || return 0
    local pids=("$@")
    local alive=() pid
    for pid in "${pids[@]}"; do
        if kill -0 "${pid}" 2>/dev/null; then
            alive+=("${pid}")
        fi
    done
    [ ${#alive[@]} -gt 0 ] || return 0

    echo "==> Stopping ${label} (PID ${alive[*]})"
    for pid in "${alive[@]}"; do
        kill -TERM "${pid}" 2>/dev/null || true
    done
    local attempt remaining
    for ((attempt = 0; attempt < 50; attempt++)); do
        remaining=()
        for pid in "${alive[@]}"; do
            if kill -0 "${pid}" 2>/dev/null; then
                remaining+=("${pid}")
            fi
        done
        if [ ${#remaining[@]} -eq 0 ]; then
            return 0
        fi
        sleep 0.2
    done

    echo "==> ${label} did not exit after 10s; sending SIGKILL (PID ${remaining[*]})"
    for pid in "${remaining[@]}"; do
        kill -KILL "${pid}" 2>/dev/null || true
    done
    for ((attempt = 0; attempt < 25; attempt++)); do
        local still=()
        for pid in "${remaining[@]}"; do
            if kill -0 "${pid}" 2>/dev/null; then
                still+=("${pid}")
            fi
        done
        if [ ${#still[@]} -eq 0 ]; then
            return 0
        fi
        sleep 0.2
    done
}

echo "==> Installing dependencies and building the Go sidecar and Electron shell"
pnpm --dir web install --frozen-lockfile
pnpm --dir desktop install --frozen-lockfile
pnpm --dir desktop build
go build -tags dev -o "${DEV_PATH}" ./cmd/lever
DATA_DIR="$("${DEV_PATH}" --print-data-dir ${PASS_ARGS[@]+"${PASS_ARGS[@]}"})"
[ -n "${DATA_DIR}" ] || exit 0  # --help already printed usage.

# Verify lock ownership before waiting or forcing a restart.
if verify_lock_holders; then
    if [ "${FORCE_RESTART}" = false ]; then
        announced=false
        while verify_lock_holders; do
            blockers="$("${DEV_PATH}" --data-dir "${DATA_DIR}" --print-restart-blockers)"
            [ -n "${blockers}" ] || break
            if [ ! -t 0 ] && [ "${WAIT_NON_INTERACTIVE}" = false ]; then
                echo "Error: active runs are still using ${DATA_DIR}:" >&2
                printf '%s\n' "${blockers}" >&2
                echo "Rerun with --force (-f) to stop the current backend and restart now, or --wait to wait for them to finish." >&2
                exit 1
            fi
            if [ "${announced}" = false ]; then
                echo "==> Active runs are still using ${DATA_DIR}:"
                printf '%s\n' "${blockers}"
                if [ -t 0 ]; then
                    echo "==> Waiting for them to finish. Press [f] to force restart now, or Ctrl+C to cancel."
                else
                    echo "==> Waiting for them to finish (Ctrl+C cancels the restart)."
                fi
                announced=true
            fi
            if [ -t 0 ]; then
                key=""
                if read -r -s -n 1 -t 1 key; then
                    case "${key}" in
                        f|F)
                            FORCE_RESTART=true
                            echo "==> Force restart requested."
                            break
                            ;;
                    esac
                fi
            else
                sleep 1
            fi
        done
    else
        echo "==> Force restart enabled; active runs will be interrupted."
    fi
fi

echo "==> Closing desktop windows for ${DATA_DIR}"
# Each window holds desktop.log open in its own data directory. The backend
# holds lever.lock independently and shuts down after the last window detaches.
WINDOW_PIDS=()
while IFS= read -r pid; do
    if [ -n "${pid}" ] && checkout_desktop "${pid}"; then
        WINDOW_PIDS+=("${pid}")
    fi
done < <(lsof -w -t -- "${DATA_DIR}/desktop.log" 2>/dev/null || true)
request_window_quit() {
    osascript -l JavaScript - "$@" <<'JXA'
ObjC.import('AppKit')

function run(pids) {
    for (const pid of pids) {
        const app = $.NSRunningApplication.runningApplicationWithProcessIdentifier(Number(pid))
        if (!app.isNil() && !app.isTerminated && !app.terminate && !app.isTerminated) {
            throw new Error('Could not request a normal quit for Lever (PID ' + pid + ').')
        }
    }
}
JXA
}

wait_for_windows() {
    local timeout=120 pid deadline remaining
    if [ "${FORCE_RESTART}" = true ]; then
        timeout=10
    fi
    deadline=$((SECONDS + timeout))
    # AppKit can still report a running app after Electron has exited.
    # Check the original processes directly, ignoring unreaped zombies.
    while true; do
        remaining=()
        for pid in "$@"; do
            if kill -0 "${pid}" 2>/dev/null && [[ "$(ps -p "${pid}" -o stat=)" != Z* ]]; then
                remaining+=("${pid}")
            fi
        done
        [ ${#remaining[@]} -gt 0 ] || return 0
        if [ "${SECONDS}" -ge "${deadline}" ]; then
            echo "Timed out after ${timeout}s waiting for Lever (PID ${remaining[*]}). Check for an unsaved changes dialog." >&2
            return 1
        fi
        sleep 0.25
    done
}

if [ ${#WINDOW_PIDS[@]} -gt 0 ]; then
    if ! request_window_quit "${WINDOW_PIDS[@]}" || ! wait_for_windows "${WINDOW_PIDS[@]}"; then
        if [ "${FORCE_RESTART}" = false ]; then
            exit 1
        fi
        stop_checkout_pids "desktop window" "${WINDOW_PIDS[@]}"
    fi
fi

if [ "${FORCE_RESTART}" = true ]; then
    verify_lock_holders || true
    BACKEND_PIDS=()
    while IFS= read -r pid; do
        if [ -n "${pid}" ] && checkout_desktop "${pid}"; then
            BACKEND_PIDS+=("${pid}")
        fi
    done < <(lsof -w -t -- "${DATA_DIR}/lever.lock" 2>/dev/null || true)
    stop_checkout_pids "running backend" ${BACKEND_PIDS[@]+"${BACKEND_PIDS[@]}"}
fi

if [ -n "${SAVED_STTY}" ]; then
    stty "${SAVED_STTY}" 2>/dev/null || true
fi
rm -f "${LOCK_PATH}"
trap - EXIT
echo "==> Starting the newly built Go backend and desktop with Vite hot updates"
exec node "${ROOT_DIR}/web/scripts/dev-desktop.mjs" --prebuilt --reload-on-sighup --fresh-backend ${PASS_ARGS[@]+"${PASS_ARGS[@]}"}
