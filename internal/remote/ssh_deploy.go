package remote

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"lever/internal/analytics"
	"lever/internal/device"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

// SSHProbeResult reports remote environment capabilities discovered over SSH.
type SSHProbeResult struct {
	SSHHost           string   `json:"sshHost"`
	Hostname          string   `json:"hostname"`
	OS                string   `json:"os"`
	Arch              string   `json:"arch"`
	Home              string   `json:"home"`
	RemoteBin         string   `json:"remoteBin"`
	Installed         bool     `json:"installed"`
	RemoteVersion     string   `json:"remoteVersion,omitempty"`
	LocalVersion      string   `json:"localVersion,omitempty"`
	SupportsSharing   bool     `json:"supportsSharing"`
	NeedsDeploy       bool     `json:"needsDeploy"`
	SystemdUser       bool     `json:"systemdUser"`
	DetectedRuntimes  []string `json:"detectedRuntimes,omitempty"`
	BinaryAvailable   bool     `json:"binaryAvailable"`
	BinarySource      string   `json:"binarySource,omitempty"`
	BinaryUnavailable string   `json:"binaryUnavailable,omitempty"`
}

// SSHAddConfig configures probing, deploying, bootstrapping, and pairing an SSH node.
type SSHAddConfig struct {
	Shared         bool          `json:"shared,omitempty"`
	SSHHost        string        `json:"sshHost"`
	Name           string        `json:"name,omitempty"`
	RemoteBin      string        `json:"remoteBin,omitempty"`
	Access         p.AccessLevel `json:"access,omitempty"`
	Deploy         *bool         `json:"deploy,omitempty"`
	RebuildBinary  bool          `json:"rebuildBinary,omitempty"`
	BinaryPath     string        `json:"binaryPath,omitempty"`
	InstallSystemd *bool         `json:"installSystemd,omitempty"`
	BrowseRoots    []string      `json:"browseRoots,omitempty"`
}

// SSHAddResult returns the paired SSH peer summary.
type SSHAddResult struct {
	NodeID        string         `json:"nodeId"`
	Name          string         `json:"name"`
	SSHHost       string         `json:"sshHost"`
	RemoteBin     string         `json:"remoteBin"`
	RemoteOS      string         `json:"remoteOs"`
	RemoteArch    string         `json:"remoteArch"`
	RemoteVersion string         `json:"remoteVersion"`
	Deployed      bool           `json:"deployed"`
	BrowseRoots   []string       `json:"browseRoots,omitempty"`
	Probe         SSHProbeResult `json:"probe"`
}

func normalizeTargetOS(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "linux", "darwin":
		return s
	default:
		return s
	}
}

func normalizeTargetArch(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return s
	}
}

// Older CLIs treat an unknown command like "version" as a request to start
// a host. Check the side-effect-free command help before invoking version.
const sshCapabilityCheck = `
supports_ssh() {
  help="$("$1" remote bootstrap --help 2>&1 || true)"
  for opt in access expose-all add-default-roots ticket browse-root; do
    printf '%s\n' "$help" | grep -Eq "^[[:space:]]+-$opt([[:space:]]|$)" || return 1
  done
  "$1" serve --help 2>&1 | grep -Eq '^[[:space:]]+-stdio([[:space:]]|$)'
}
supports_sharing() {
  "$1" version --json 2>/dev/null | grep -q '"sshIngress":"` + p.FeatureSSHIngress + `"'
}
`

// ProbeSSH checks SSH connectivity, remote OS/Arch, installed lever binary,
// systemd user service availability, and detected local agent CLIs.
func (h *Host) ProbeSSH(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error) {
	var out SSHProbeResult
	if err := validateSSHHost(sshHost); err != nil {
		return out, err
	}
	if err := validateRemoteBinPath(remoteBin); err != nil {
		return out, err
	}
	bin := effectiveRemoteBin(remoteBin)
	quotedBin := shellQuoteRemotePath(bin)

	script := sshCapabilityCheck + fmt.Sprintf(`
set -e
printf 'OS=%%s\n' "$(uname -s 2>/dev/null || echo unknown)"
printf 'ARCH=%%s\n' "$(uname -m 2>/dev/null || echo unknown)"
printf 'HOST=%%s\n' "$(hostname 2>/dev/null || echo remote)"
printf 'HOME=%%s\n' "$HOME"
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  printf 'SYSTEMD_USER=1\n'
else
  printf 'SYSTEMD_USER=0\n'
fi
BIN=%s
if [ -x "$BIN" ]; then
  printf 'INSTALLED=1\n'
  VER=""
  if supports_ssh "$BIN"; then
    if supports_sharing "$BIN"; then echo SHARING=1; fi
    VER="$("$BIN" version --short 2>/dev/null || true)"
  fi
  printf 'VER=%%s\n' "$(printf '%%s' "$VER" | head -n 1)"
else
  printf 'INSTALLED=0\n'
  printf 'VER=\n'
fi
RUNTIMES=""
for cmd in codex claude agy pi dsh traex; do
  if command -v "$cmd" >/dev/null 2>&1 || [ -x "$HOME/.local/bin/$cmd" ]; then
    RUNTIMES="$RUNTIMES $cmd"
  fi
done
printf 'RUNTIMES=%%s\n' "$RUNTIMES"
`, quotedBin)

	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, "ssh", sshExecArgs(sshHost, "sh -c "+posixSingleQuote(script), false)...)
	device.HideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return out, classifySSHError(stderr.String(), err)
	}

	out.SSHHost = sshHost
	out.RemoteBin = bin
	out.LocalVersion = h.App.Version
	for _, line := range strings.Split(stdout.String(), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "OS":
			out.OS = normalizeTargetOS(v)
		case "ARCH":
			out.Arch = normalizeTargetArch(v)
		case "HOST":
			out.Hostname = v
		case "HOME":
			out.Home = v
		case "SYSTEMD_USER":
			out.SystemdUser = v == "1"
		case "INSTALLED":
			out.Installed = v == "1"
		case "SHARING":
			out.SupportsSharing = v == "1"
		case "VER":
			out.RemoteVersion = v
		case "RUNTIMES":
			for _, rt := range strings.Fields(v) {
				out.DetectedRuntimes = append(out.DetectedRuntimes, rt)
			}
		}
	}
	if out.OS != "linux" && out.OS != "darwin" {
		return out, fmt.Errorf("暂不支持目标系统 %q/%q（目前支持 Linux 和 macOS）", out.OS, out.Arch)
	}
	if out.Arch != "amd64" && out.Arch != "arm64" {
		return out, fmt.Errorf("暂不支持目标架构 %q（目前支持 amd64 和 arm64）", out.Arch)
	}
	out.NeedsDeploy = !out.Installed || out.RemoteVersion == "" || (out.LocalVersion != "" && out.RemoteVersion != out.LocalVersion)

	if src, err := h.checkBinarySource(out.OS, out.Arch, ""); err == nil {
		out.BinaryAvailable = true
		out.BinarySource = src
	} else {
		out.BinaryUnavailable = err.Error()
	}
	return out, nil
}

func (h *Host) nodeBinaryCachePath(targetOS, targetArch string) string {
	return filepath.Join(h.App.Store.Dir, "node-binaries", fmt.Sprintf("lever-%s-%s", targetOS, targetArch))
}

func findLeverSourceRoot() string {
	candidates := []string{}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates, wd)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		dir := filepath.Dir(exe)
		for i := 0; i < 6; i++ {
			candidates = append(candidates, dir)
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	seen := map[string]bool{}
	for _, root := range candidates {
		root = filepath.Clean(root)
		if seen[root] {
			continue
		}
		seen[root] = true
		goMod := filepath.Join(root, "go.mod")
		mainGo := filepath.Join(root, "cmd", "lever", "main.go")
		raw, err := os.ReadFile(goMod)
		if err != nil {
			continue
		}
		if _, err := os.Stat(mainGo); err != nil {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(string(raw)), "module lever") {
			return root
		}
	}
	return ""
}

func (h *Host) checkBinarySource(targetOS, targetArch, explicitPath string) (string, error) {
	if explicitPath != "" {
		if info, err := os.Stat(explicitPath); err == nil && !info.IsDir() && info.Size() > 0 {
			return "explicit", nil
		}
		return "", fmt.Errorf("指定的二进制文件不存在: %s", explicitPath)
	}
	if envDir := strings.TrimSpace(os.Getenv("LEVER_NODE_BINARY_DIR")); envDir != "" {
		cand := filepath.Join(envDir, fmt.Sprintf("lever-%s-%s", targetOS, targetArch))
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Size() > 0 {
			return "env", nil
		}
	}
	if targetOS == runtime.GOOS && targetArch == runtime.GOARCH {
		if exe, err := os.Executable(); err == nil && exe != "" {
			return "self", nil
		}
	}
	cached := h.nodeBinaryCachePath(targetOS, targetArch)
	if info, err := os.Stat(cached); err == nil && !info.IsDir() && info.Size() > 0 {
		return "cache", nil
	}
	if root := findLeverSourceRoot(); root != "" {
		if _, err := exec.LookPath("go"); err == nil {
			return "build", nil
		}
	}
	return "", fmt.Errorf("本机未找到 %s/%s 的 Lever 节点程序，请将其放到 %s 或在源码目录配置 Go 环境", targetOS, targetArch, cached)
}

func (h *Host) resolveNodeBinary(ctx context.Context, targetOS, targetArch, explicitPath string, rebuild bool) (string, error) {
	if explicitPath != "" {
		info, err := os.Stat(explicitPath)
		if err != nil || info.IsDir() || info.Size() == 0 {
			return "", fmt.Errorf("指定的节点二进制不可用: %s", explicitPath)
		}
		return explicitPath, nil
	}
	if envDir := strings.TrimSpace(os.Getenv("LEVER_NODE_BINARY_DIR")); envDir != "" && !rebuild {
		cand := filepath.Join(envDir, fmt.Sprintf("lever-%s-%s", targetOS, targetArch))
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Size() > 0 {
			return cand, nil
		}
	}
	if targetOS == runtime.GOOS && targetArch == runtime.GOARCH && !rebuild {
		if exe, err := os.Executable(); err == nil && exe != "" {
			return exe, nil
		}
	}
	cached := h.nodeBinaryCachePath(targetOS, targetArch)
	srcRoot := findLeverSourceRoot()
	if !rebuild {
		if info, err := os.Stat(cached); err == nil && !info.IsDir() && info.Size() > 0 {
			// If we are running from source and the local binary is newer than the cached cross-build, rebuild.
			stale := false
			if srcRoot != "" {
				if exe, err := os.Executable(); err == nil {
					if exeInfo, err := os.Stat(exe); err == nil && exeInfo.ModTime().After(info.ModTime()) {
						stale = true
					}
				}
			}
			if !stale {
				return cached, nil
			}
		}
	}
	if srcRoot != "" {
		if goBin, err := exec.LookPath("go"); err == nil {
			if err := os.MkdirAll(filepath.Dir(cached), 0o700); err != nil {
				return "", err
			}
			tmp := cached + fmt.Sprintf(".tmp.%d", os.Getpid())
			buildCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			ldflags := "-s -w"
			if ver := strings.TrimSpace(h.App.Version); ver != "" {
				ldflags += " -X lever/internal/host.DesktopVersion=" + ver
			}
			cmd := exec.CommandContext(buildCtx, goBin, "build", "-trimpath", "-ldflags", ldflags, "-o", tmp, "./cmd/lever")
			device.HideWindow(cmd)
			cmd.Dir = srcRoot
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+targetOS, "GOARCH="+targetArch)
			out, err := cmd.CombinedOutput()
			if err != nil {
				_ = os.Remove(tmp)
				return "", fmt.Errorf("交叉编译 %s/%s 节点失败: %s", targetOS, targetArch, firstLine(string(out), err))
			}
			if err := os.Rename(tmp, cached); err != nil {
				_ = os.Remove(tmp)
				return "", err
			}
			return cached, nil
		}
	}
	return "", fmt.Errorf("本机未找到 %s/%s 的 Lever 节点程序，请将其放到 %s", targetOS, targetArch, cached)
}

// deployBinarySSH streams a gzip-compressed binary over SSH, runs `version`
// self-check before swapping atomically (backing up `.prev`), and optionally
// installs/restarts the systemd user service (or stops an older detached daemon).
func deployBinarySSH(ctx context.Context, sshHost, remoteBin, localBinPath string, installSystemd, requireSharing bool) (string, error) {
	if err := validateSSHHost(sshHost); err != nil {
		return "", err
	}
	if err := validateRemoteBinPath(remoteBin); err != nil {
		return "", err
	}
	f, err := os.Open(localBinPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	quotedBin := shellQuoteRemotePath(effectiveRemoteBin(remoteBin))
	systemdFlag := "0"
	if installSystemd {
		systemdFlag = "1"
	}

	script := sshCapabilityCheck + fmt.Sprintf(`
set -e
BIN=%s
DIR="$(dirname "$BIN")"
mkdir -p "$DIR"
TMP="$BIN.new.$$"
trap 'rm -f "$TMP"' EXIT
gzip -dc > "$TMP"
chmod 0755 "$TMP"
if ! supports_ssh "$TMP"; then
  echo "待上传的节点程序不支持 SSH 配对，请重新编译后重试" >&2
  exit 1
fi
if [ "%t" = true ] && ! supports_sharing "$TMP"; then
  echo "待上传的节点程序不支持共享，请重新编译后重试" >&2
  exit 1
fi
NEW_VER="$("$TMP" version --short 2>/dev/null || true)"
if [ -z "$NEW_VER" ]; then
  echo "self-check failed: remote binary did not return version" >&2
  exit 1
fi
SERVICE="$("$TMP" --print-ssh-service "$BIN" 2>&1)" || {
  echo "无法识别远端服务，请检查服务配置或重新编译节点程序：$SERVICE" >&2
  exit 1
}
UNIT="$(printf '%%s\n' "$SERVICE" | sed -n '1p')"
DATA_DIR="$(printf '%%s\n' "$SERVICE" | sed -n '2p')"
[ -n "$DATA_DIR" ] || exit 1
BUSY="$("$TMP" --data-dir "$DATA_DIR" --print-restart-busy)"
if [ "$BUSY" != false ]; then
  echo "远端仍有任务在运行或等待处理，已保留原服务，请在任务结束后重试" >&2
  exit 1
fi
if [ -z "$UNIT" ] && command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  for name in lever-node.service lever-node-user.service; do
    state="$(systemctl --user show -p LoadState --value "$name")"
    if [ "$state" != not-found ]; then
      echo "已有 $name，但无法确认它的数据目录。请先检查服务状态，再重试升级" >&2
      exit 1
    fi
  done
fi
if [ -f "$BIN" ]; then
  cp -f "$BIN" "$BIN.prev"
fi
# A stale peer.addr can refer to a recycled PID. Only stop a verified
# detached node, and do so before switching the executable.
if [ -z "$UNIT" ] && [ -f "$DATA_DIR/peer.addr" ]; then
  OLD_PID="$(sed -n 's/.*"pid":\([0-9][0-9]*\).*/\1/p' "$DATA_DIR/peer.addr" | head -n 1)"
  if [ -n "$OLD_PID" ] && [ "$OLD_PID" -gt 1 ] && kill -0 "$OLD_PID" 2>/dev/null; then
    EXE="/proc/$OLD_PID/exe"
    if [ "$(uname -s)" = Darwin ]; then
      EXE="$(ps -p "$OLD_PID" -o comm=)"
    fi
    if ! [ "$EXE" -ef "$BIN" ] || ! ps -ww -p "$OLD_PID" -o args= | grep -q ' serve '; then
      echo "无法确认已有节点进程，已取消升级" >&2
      exit 1
    fi
    kill "$OLD_PID"
    n=0
    while kill -0 "$OLD_PID" 2>/dev/null; do
      n=$((n+1))
      if [ "$n" -ge 60 ]; then
        echo "等待原节点退出超时，已取消升级" >&2
        exit 1
      fi
      sleep 0.25
    done
  fi
fi
mv -f "$TMP" "$BIN"
trap - EXIT
if [ -n "$UNIT" ]; then
  systemctl --user restart "$UNIT"
elif [ %s = "1" ] && command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  UNIT=lever-node-user.service
  UNIT_DIR="$HOME/.config/systemd/user"
  mkdir -p "$UNIT_DIR"
  cat > "$UNIT_DIR/lever-node-user.service" <<EOF
[Unit]
Description=Personal Lever execution node
StartLimitIntervalSec=300
StartLimitBurst=5

[Service]
ExecStart=$BIN serve --listen 127.0.0.1:8091 --json
Restart=on-failure
RestartSec=5
UMask=0077
NoNewPrivileges=true

[Install]
WantedBy=default.target
EOF
  systemctl --user daemon-reload
  systemctl --user enable "$UNIT" >/dev/null
  systemctl --user restart "$UNIT"
  if command -v loginctl >/dev/null 2>&1; then
    loginctl enable-linger "$USER" >/dev/null 2>&1 || true
  fi
fi
if [ -n "$UNIT" ]; then
  ready=0
  for i in $(seq 1 60); do
    PID="$(systemctl --user show -p MainPID --value "$UNIT")"
    if [ "$PID" -gt 0 ] && [ "/proc/$PID/exe" -ef "$BIN" ] &&
       grep -q "\"pid\":$PID," "$DATA_DIR/peer.addr" 2>/dev/null; then
      ready=1
      break
    fi
    sleep 0.25
  done
  if [ "$ready" = 0 ]; then
    echo "远端节点未就绪，请检查 $UNIT 的启动日志" >&2
    exit 1
  fi
fi
printf 'DEPLOYED_VERSION=%%s\n' "$NEW_VER"
`, quotedBin, requireSharing, systemdFlag)

	pr, pw := io.Pipe()
	go func() {
		gz, gzErr := gzip.NewWriterLevel(pw, gzip.BestSpeed)
		if gzErr != nil {
			_ = pw.CloseWithError(gzErr)
			return
		}
		_, copyErr := io.Copy(gz, f)
		closeErr := gz.Close()
		if copyErr != nil {
			_ = pw.CloseWithError(copyErr)
			return
		}
		_ = pw.CloseWithError(closeErr)
	}()

	deployCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(deployCtx, "ssh", sshExecArgs(sshHost, "sh -c "+posixSingleQuote(script), false)...)
	device.HideWindow(cmd)
	cmd.Stdin = pr
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	_ = pr.Close()
	if err != nil {
		return "", classifySSHError(stderr.String(), err)
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "DEPLOYED_VERSION="); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", errors.New("未收到远端节点部署结果")
}

type remoteBootstrapOutput struct {
	SupportsSharing bool            `json:"supportsSharing"`
	NodeID          string          `json:"nodeId"`
	HostName        string          `json:"hostName"`
	Version         string          `json:"version"`
	Access          p.AccessLevel   `json:"access"`
	BrowseRoots     []string        `json:"browseRoots"`
	Ticket          LANTicketResult `json:"ticket"`
}

func runRemoteBootstrapSSH(ctx context.Context, sshHost, remoteBin string, access p.AccessLevel, browseRoots []string) (remoteBootstrapOutput, error) {
	var out remoteBootstrapOutput
	if !access.Allows(p.AccessChat) {
		access = p.AccessAdmin
	}
	args := []string{
		shellQuoteRemotePath(effectiveRemoteBin(remoteBin)),
		"remote", "bootstrap",
		"--access", posixSingleQuote(string(access)),
		"--expose-all",
		"--add-default-roots",
		"--ticket",
	}
	for _, root := range browseRoots {
		root = strings.TrimSpace(root)
		if root != "" {
			args = append(args, "--browse-root", posixSingleQuote(root))
		}
	}
	bootCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(bootCtx, "ssh", sshExecArgs(sshHost, strings.Join(args, " "), false)...)
	device.HideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return out, classifySSHError(stderr.String(), err)
	}
	raw := strings.TrimSpace(stdout.String())
	// Find the JSON object line in case shell startup emitted extra lines.
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
			if err := json.Unmarshal([]byte(line), &out); err == nil && out.NodeID != "" {
				return out, nil
			}
		}
	}
	return out, fmt.Errorf("远端节点初始化返回格式无效: %s", firstLine(raw+"\n"+stderr.String(), errors.New("empty response")))
}

// AddSSHHost probes, optionally deploys, bootstraps, and zero-code pairs a
// remote host over an SSH SMUX tunnel without exposing any network port on the
// remote machine or touching any Hub.
func (h *Host) AddSSHHost(ctx context.Context, in SSHAddConfig) (SSHAddResult, error) {
	var res SSHAddResult
	in.SSHHost = strings.TrimSpace(in.SSHHost)
	in.Name = strings.TrimSpace(in.Name)
	in.RemoteBin = effectiveRemoteBin(in.RemoteBin)
	if err := validateSSHHost(in.SSHHost); err != nil {
		return res, err
	}
	if err := validateRemoteBinPath(in.RemoteBin); err != nil {
		return res, err
	}
	if in.Access == "" {
		in.Access = p.AccessAdmin
	}
	if !in.Access.Allows(p.AccessChat) {
		return res, errors.New("access must be chat, workspace or admin")
	}

	account := h.sharingAccount(ctx)
	if in.Shared && (account == "" || in.Access != p.AccessAdmin) {
		return res, errSSHSharing
	}
	probe, err := h.ProbeSSH(ctx, in.SSHHost, in.RemoteBin)
	if err != nil {
		return res, err
	}
	res.Probe = probe
	res.SSHHost = in.SSHHost
	res.RemoteBin = in.RemoteBin
	res.RemoteOS = probe.OS
	res.RemoteArch = probe.Arch
	res.RemoteVersion = probe.RemoteVersion

	needsSharingUpgrade := in.Shared && !probe.SupportsSharing
	shouldDeploy := probe.NeedsDeploy || needsSharingUpgrade || in.RebuildBinary || in.BinaryPath != ""
	if in.Deploy != nil {
		shouldDeploy = *in.Deploy
	}
	if shouldDeploy {
		localBin, err := h.resolveNodeBinary(ctx, probe.OS, probe.Arch, in.BinaryPath, in.RebuildBinary)
		if err != nil {
			return res, err
		}
		installSystemd := probe.SystemdUser
		if in.InstallSystemd != nil {
			installSystemd = *in.InstallSystemd
		}
		ver, err := deployBinarySSH(ctx, in.SSHHost, in.RemoteBin, localBin, installSystemd, in.Shared)
		if err != nil {
			return res, err
		}
		res.Deployed = true
		if ver != "" {
			res.RemoteVersion = ver
		}
	} else if needsSharingUpgrade || !probe.Installed || probe.RemoteVersion == "" {
		return res, errors.New("远端缺少兼容的 Lever 节点程序，请开启自动部署后重试")
	}

	boot, err := runRemoteBootstrapSSH(ctx, in.SSHHost, in.RemoteBin, in.Access, in.BrowseRoots)
	if err != nil {
		return res, err
	}
	if in.Shared && !boot.SupportsSharing {
		return res, errors.New("远端运行中的节点程序不支持共享，请更新节点后重试")
	}
	if boot.NodeID == h.App.Store.DeviceID {
		return res, errors.New("不能将本机与自身配对")
	}
	if boot.Version != "" {
		res.RemoteVersion = boot.Version
	}
	res.BrowseRoots = boot.BrowseRoots

	// Open an SSH SMUX tunnel and redeem the one-time ticket over TLS 1.3 with
	// Ed25519 leaf-key pinning (zero remote ports exposed).
	h.sshPool.mu.Lock()
	dialFn := h.sshPool.dialFn
	h.sshPool.mu.Unlock()
	tunnel, err := dialFn(ctx, in.SSHHost, in.RemoteBin)
	if err != nil {
		return res, err
	}
	adopted := false
	defer func() {
		if !adopted {
			_ = tunnel.Close()
		}
	}()

	params, direct, err := p.ParseDirectPairLink(boot.Ticket.Link)
	if err != nil || !direct {
		return res, fmt.Errorf("解析远端配对凭据失败: %w", err)
	}
	params.LANAddr = p.SSHAddrPrefix + in.SSHHost
	params.DialContext = func(dctx context.Context, _, _ string) (net.Conn, error) {
		return tunnel.OpenStream(dctx)
	}

	var key []byte
	if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); err != nil {
		return res, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return res, errors.New("invalid local identity key")
	}
	priv := ed25519.PrivateKey(key)
	localName, _ := os.Hostname()
	if localName == "" {
		localName = "Lever"
	}
	pi := p.PairInput{
		Code:     params.Code,
		Name:     localName,
		Platform: runtime.GOOS,
		Role:     p.Controller,
		Identity: p.Identity{ID: h.App.Store.DeviceID, PublicKey: priv.Public().(ed25519.PublicKey)},
	}
	st, receipt, err := p.PairDirect(ctx, params, pi, priv)
	if err != nil {
		return res, err
	}
	displayName := in.Name
	if displayName == "" {
		displayName = boot.HostName
	}
	if displayName == "" {
		displayName = st.HostName
	}
	if displayName == "" {
		displayName = in.SSHHost
	}
	receipt.LANAddr = p.SSHAddrPrefix + in.SSHHost
	receipt.Host.Name = displayName

	sshCfg := SSHPeerConfig{
		NodeID:        st.Membership.Hub.ID,
		SSHHost:       in.SSHHost,
		RemoteBin:     in.RemoteBin,
		RemoteOS:      res.RemoteOS,
		RemoteArch:    res.RemoteArch,
		RemoteVersion: res.RemoteVersion,
		Name:          displayName,
		Platform:      receipt.Host.Platform,
	}
	err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := savePeer(tx, receipt); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO remote_ssh_peers(node_id,ssh_host,remote_bin,remote_os,remote_arch,remote_version,last_error)
			VALUES(?,?,?,?,?,?,'')
			ON CONFLICT(node_id) DO UPDATE SET
				ssh_host=excluded.ssh_host,
				remote_bin=excluded.remote_bin,
				remote_os=excluded.remote_os,
				remote_arch=excluded.remote_arch,
				remote_version=excluded.remote_version,
				last_error=''`,
			sshCfg.NodeID, sshCfg.SSHHost, sshCfg.RemoteBin, sshCfg.RemoteOS, sshCfg.RemoteArch, sshCfg.RemoteVersion)
		if err != nil {
			return err
		}
		return saveSSHSharing(tx, sshCfg.NodeID, account, in.Shared)
	})
	if err != nil {
		return res, err
	}

	h.sshPool.Adopt(sshCfg, tunnel)
	adopted = true
	h.wakeNode(sshCfg.NodeID)
	h.reload()
	h.App.RecordAnalyticsAction(analytics.ActionDevicePairedLAN)

	res.NodeID = sshCfg.NodeID
	res.Name = displayName
	return res, nil
}

// RedeploySSHHost upgrades the Lever binary on an already-paired SSH node and
// reconnects its tunnel.
func (h *Host) RedeploySSHHost(ctx context.Context, nodeID string, rebuild bool, explicitBin string) (SSHPeerConfig, error) {
	var cfg SSHPeerConfig
	if strings.TrimSpace(nodeID) == "" {
		return cfg, errors.New("select an SSH host")
	}
	err := h.App.Store.DB.QueryRowContext(ctx, `SELECT s.node_id,s.ssh_host,s.remote_bin,s.remote_os,s.remote_arch,s.remote_version,s.last_error,p.name,p.platform
		FROM remote_ssh_peers s JOIN remote_peers p ON p.node_id=s.node_id WHERE s.node_id=?`, nodeID).
		Scan(&cfg.NodeID, &cfg.SSHHost, &cfg.RemoteBin, &cfg.RemoteOS, &cfg.RemoteArch, &cfg.RemoteVersion, &cfg.LastError, &cfg.Name, &cfg.Platform)
	if err != nil {
		return cfg, err
	}
	probe, err := h.ProbeSSH(ctx, cfg.SSHHost, cfg.RemoteBin)
	if err != nil {
		return cfg, err
	}
	localBin, err := h.resolveNodeBinary(ctx, probe.OS, probe.Arch, explicitBin, rebuild)
	if err != nil {
		return cfg, err
	}
	ver, err := deployBinarySSH(ctx, cfg.SSHHost, cfg.RemoteBin, localBin, probe.SystemdUser, probe.SupportsSharing)
	if err != nil {
		return cfg, err
	}
	if ver != "" {
		cfg.RemoteVersion = ver
	}
	cfg.RemoteOS = probe.OS
	cfg.RemoteArch = probe.Arch
	cfg.LastError = ""
	_, _ = h.App.Store.DB.ExecContext(ctx, `UPDATE remote_ssh_peers SET remote_os=?,remote_arch=?,remote_version=?,last_error='' WHERE node_id=?`,
		cfg.RemoteOS, cfg.RemoteArch, cfg.RemoteVersion, cfg.NodeID)
	h.sshPool.Reset(cfg.NodeID)
	h.wakeNode(cfg.NodeID)
	h.reload()
	return cfg, nil
}

func (h *Host) sshPeerConfigs(ctx context.Context) ([]SSHPeerConfig, error) {
	return h.sshPeerConfigsForAccount(ctx, h.sharingAccount(ctx))
}
func (h *Host) sshPeerConfigsForAccount(ctx context.Context, account string) ([]SSHPeerConfig, error) {
	return store.List[SSHPeerConfig](ctx, h.App.Store.DB, `SELECT json_object(
		'nodeId', s.node_id,
		'shared', json(CASE WHEN EXISTS(SELECT 1 FROM remote_ssh_shares sh WHERE sh.node_id=s.node_id AND sh.account_id=?) THEN 'true' ELSE 'false' END),
		'sshHost', s.ssh_host,
		'remoteBin', s.remote_bin,
		'remoteOs', s.remote_os,
		'remoteArch', s.remote_arch,
		'remoteVersion', s.remote_version,
		'lastError', s.last_error,
		'name', p.name,
		'platform', p.platform
	) FROM remote_ssh_peers s JOIN remote_peers p ON p.node_id=s.node_id ORDER BY p.name, s.node_id`, account)
}

func (h *Host) recordSSHPeerError(nodeID, message string) {
	if nodeID == "" || h.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(h.ctx, 2*time.Second)
	defer cancel()
	_, _ = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_ssh_peers SET last_error=? WHERE node_id=?", message, nodeID)
}
