package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"lever/internal/analytics"
	"lever/internal/device"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

const (
	SSHTransportAuto   = "auto"
	SSHTransportCloud  = "cloud"
	SSHTransportRelay  = "relay"
	SSHTransportDirect = "direct"
	SSHTransportSSH    = "ssh"
)

var errDirectUnreachable = errors.New("无法通过内网端口直连远端主机，可能被防火墙隔离")

func normalizeSSHTransport(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return SSHTransportAuto, nil
	}
	switch s {
	case SSHTransportAuto, SSHTransportCloud, SSHTransportRelay, SSHTransportDirect, SSHTransportSSH:
		return s, nil
	default:
		return "", fmt.Errorf("不支持的连接方式 %q（可选：auto、cloud、relay、direct、ssh）", raw)
	}
}

// inferSSHPeerTransport classifies how an SSH-provisioned peer currently
// communicates based on its persisted remote_peers.address and active Cloud/Relay state.
func (h *Host) inferSSHPeerTransport(ctx context.Context, nodeID, peerAddr string) string {
	addr := strings.TrimSpace(peerAddr)
	if addr == "" || p.IsSSHAddr(addr) {
		return SSHTransportSSH
	}
	if h.relayCloud != nil {
		ccfg := h.relayCloud.loadCloudConfig(ctx)
		if ccfg.Enabled && h.relayCloud.isCloudHost(ctx, ccfg.AccountID, nodeID) {
			return SSHTransportCloud
		}
		if p.IsRelayAddr(addr) {
			rcfg := h.relayCloud.loadRelayConfig(ctx)
			if rcfg.Enabled && rcfg.Endpoint != "" && (!ccfg.Enabled || !ccfg.Registered) {
				return SSHTransportRelay
			}
			if ccfg.Enabled && ccfg.Registered {
				return SSHTransportCloud
			}
			return SSHTransportRelay
		}
	}
	if p.IsRelayAddr(addr) {
		return SSHTransportRelay
	}
	return SSHTransportDirect
}

// sanitizeProxyURL validates an HTTP/HTTPS/SOCKS proxy URL and returns:
//   - display: credential-free host summary ("http://proxy.example.test:8080") for UI
//   - systemdSafe: raw URL ONLY when it contains no embedded credentials and no
//     control/quoting characters (safe to persist in systemd Environment=).
func sanitizeProxyURL(raw string) (display, systemdSafe string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 {
		return "", ""
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f || r == '"' || r == '\'' || r == '\\' || r == '\n' || r == '\r' {
			return "", ""
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", ""
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", ""
	}
	clean := &url.URL{Scheme: scheme, Host: u.Host}
	display = clean.String()
	if u.User == nil {
		systemdSafe = display
	}
	return display, systemdSafe
}

func filterRoutableRemoteIPs(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, tok := range strings.Fields(raw) {
		tok = strings.TrimSpace(tok)
		if tok == "" || seen[tok] {
			continue
		}
		ip := net.ParseIP(tok)
		if ip == nil {
			continue
		}
		v4 := ip.To4()
		if v4 == nil || v4.IsLoopback() || v4.IsUnspecified() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() || v4.IsMulticast() {
			continue
		}
		s := v4.String()
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// resolveSSHDirectCandidate parses `ssh -G -- <host>` locally to extract the
// effective HostName when the SSH entry does not require ProxyJump/ProxyCommand.
func resolveSSHDirectCandidate(ctx context.Context, sshHost string) string {
	gctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(gctx, "ssh", "-G", "--", sshHost)
	device.HideWindow(cmd)
	raw, err := cmd.Output()
	if err != nil {
		return ""
	}
	var hostname string
	var hasProxy bool
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(k) {
		case "hostname":
			hostname = strings.Trim(v, "[]")
		case "proxyjump", "proxycommand":
			if v != "" && !strings.EqualFold(v, "none") {
				hasProxy = true
			}
		}
	}
	if hasProxy || hostname == "" || strings.EqualFold(hostname, "localhost") {
		return ""
	}
	if ip := net.ParseIP(hostname); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return ""
	}
	if strings.ContainsAny(hostname, "/@?# \\%") {
		return ""
	}
	return hostname
}

func recommendSSHTransport(probe SSHProbeResult) (transport, reason string) {
	switch {
	case probe.LocalCloudReady && probe.RemoteCloudReachable:
		return SSHTransportCloud, "远端可连接 Lever Cloud，推荐脱离 SSH，直接走 Lever 原生云端/直连通道"
	case probe.LocalRelayReady && probe.RemoteRelayReachable:
		return SSHTransportRelay, "远端可连接你的独立中继，推荐脱离 SSH，走中继原生通道"
	case len(probe.RemoteLANIPs) > 0 || probe.DirectCandidateHost != "":
		return SSHTransportDirect, "自动模式将优先验证内网 Lever 直连（脱离 SSH），端口受限时自动回退 SSH 隧道"
	default:
		return SSHTransportSSH, "远端暂不可达云端/中继且未检测到直连地址，将使用 SSH 加密隧道"
	}
}

type wakeDaemonOutput struct {
	Version   int      `json:"version"`
	Ready     bool     `json:"ready"`
	NodeID    string   `json:"nodeId"`
	LocalAddr string   `json:"localAddr"`
	Advertise string   `json:"advertise,omitempty"`
	LANAddrs  []string `json:"lanAddrs,omitempty"`
	PID       int      `json:"pid,omitempty"`
}

// sshRemoteOps holds remote SSH execution hooks so production code uses OpenSSH
// while end-to-end tests can execute against real in-process Lever Hosts.
type sshRemoteOps struct {
	probe            func(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error)
	deploy           func(ctx context.Context, sshHost, remoteBin, localBinPath string, installSystemd, requireSharing bool, proxyEnv string) (string, error)
	bootstrap        func(ctx context.Context, sshHost, remoteBin string, access p.AccessLevel, browseRoots []string, directLAN, disableDirectLAN, issueTicket bool) (remoteBootstrapOutput, error)
	cloudJoinInvite  func(ctx context.Context, sshHost, remoteBin, qrLink, displayName, role string) error
	relayEnroll      func(ctx context.Context, sshHost, remoteBin, endpoint, inviterHostID, token string, quicPort int, tlsPin string) error
	relaySet         func(ctx context.Context, sshHost, remoteBin string, cfg RelayConfig) error
	wakeDaemon       func(ctx context.Context, sshHost, remoteBin string) (wakeDaemonOutput, error)
	directCandidates func(ctx context.Context, sshHost string) []string
}

func (h *Host) setSSHRemoteOps(ops *sshRemoteOps) {
	h.sshOps = ops
}

func (h *Host) effectiveSSHOps() sshRemoteOps {
	ops := sshRemoteOps{
		probe:            h.probeSSHExec,
		deploy:           deployBinarySSH,
		bootstrap:        runRemoteBootstrapSSHWithOptions,
		cloudJoinInvite:  runRemoteCloudJoinInviteSSH,
		relayEnroll:      runRemoteRelayEnrollSSH,
		relaySet:         runRemoteRelaySetSSH,
		wakeDaemon:       runRemoteWakeDaemonSSH,
		directCandidates: collectSSHDirectCandidates,
	}
	if h.sshOps != nil {
		if h.sshOps.probe != nil {
			ops.probe = h.sshOps.probe
		}
		if h.sshOps.deploy != nil {
			ops.deploy = h.sshOps.deploy
		}
		if h.sshOps.bootstrap != nil {
			ops.bootstrap = h.sshOps.bootstrap
		}
		if h.sshOps.cloudJoinInvite != nil {
			ops.cloudJoinInvite = h.sshOps.cloudJoinInvite
		}
		if h.sshOps.relayEnroll != nil {
			ops.relayEnroll = h.sshOps.relayEnroll
		}
		if h.sshOps.relaySet != nil {
			ops.relaySet = h.sshOps.relaySet
		}
		if h.sshOps.wakeDaemon != nil {
			ops.wakeDaemon = h.sshOps.wakeDaemon
		}
		if h.sshOps.directCandidates != nil {
			ops.directCandidates = h.sshOps.directCandidates
		}
	}
	return ops
}

func collectSSHDirectCandidates(ctx context.Context, sshHost string) []string {
	host := resolveSSHDirectCandidate(ctx, sshHost)
	if host == "" {
		return nil
	}
	return p.SanitizePeerAddrs([]string{
		net.JoinHostPort(host, "8091"),
		net.JoinHostPort(host, strconv.Itoa(p.DefaultLANPort)),
	})
}

func (h *Host) isSSHPeerShared(ctx context.Context, nodeID string) bool {
	if nodeID == "" {
		return false
	}
	var shared bool
	_ = h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_ssh_shares WHERE node_id=?)", nodeID).Scan(&shared)
	return shared
}

// tryUpgradeSSHPeerDirectNoSSH verifies whether an already-paired SSH node is
// directly reachable over TLS 1.3 using its existing pinned Ed25519 identity
// and signed grant (requiring no SSH/Kerberos round-trip). On success it
// switches remote_peers.address to the verified direct endpoint and drops the
// persistent SSH tunnel.
func (h *Host) tryUpgradeSSHPeerDirectNoSSH(ctx context.Context, nodeID, sshHost string) (string, error) {
	nodeID = strings.TrimSpace(nodeID)
	sshHost = strings.TrimSpace(sshHost)
	if nodeID == "" || sshHost == "" {
		return "", errDirectUnreachable
	}
	ops := h.effectiveSSHOps()
	candidates := p.SanitizePeerAddrs(ops.directCandidates(ctx, sshHost))
	if len(candidates) == 0 {
		return "", errDirectUnreachable
	}
	var key []byte
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); err != nil {
		return "", err
	}
	if len(key) != ed25519.PrivateKeySize {
		return "", errors.New("invalid local identity key")
	}
	var membershipRaw, grant, addr, name, platform string
	if err := h.App.Store.ReadDB().QueryRowContext(
		ctx,
		"SELECT membership, grant, address, name, platform FROM remote_peers WHERE node_id=?",
		nodeID,
	).Scan(&membershipRaw, &grant, &addr, &name, &platform); err != nil {
		return "", err
	}
	var m p.Membership
	if err := json.Unmarshal([]byte(membershipRaw), &m); err != nil || m.Hub.ID != nodeID || len(m.Hub.PublicKey) != ed25519.PublicKeySize {
		return "", errors.New("invalid peer membership")
	}
	st := p.ClientState{
		Key:          key,
		Membership:   m,
		DirectGrant:  grant,
		LANAddr:      addr,
		HostName:     name,
		HostPlatform: platform,
		Direct:       true,
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	verified, _, err := h.lanClient.VerifyAndPinDirectAddr(probeCtx, st, nodeID, candidates)
	if err != nil {
		return "", err
	}
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE remote_peers SET address=? WHERE node_id=?", verified, nodeID); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE remote_ssh_peers SET last_error='' WHERE node_id=?", nodeID); err != nil {
			return err
		}
		return saveSSHSharing(tx, nodeID, "", false)
	}); err != nil {
		return "", err
	}
	if h.sshPool != nil {
		h.sshPool.Reset(nodeID)
	}
	h.wakeNode(nodeID)
	h.reload()
	return verified, nil
}

func runRemoteCloudJoinInviteSSH(ctx context.Context, sshHost, remoteBin, qrLink, displayName, role string) error {
	if role == "" {
		role = "executor"
	}
	args := []string{
		shellQuoteRemotePath(effectiveRemoteBin(remoteBin)),
		"remote", "cloud", "join-invite",
		"--link-stdin",
		"--role", posixSingleQuote(role),
	}
	if strings.TrimSpace(displayName) != "" {
		args = append(args, "--name", posixSingleQuote(strings.TrimSpace(displayName)))
	}
	joinCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(joinCtx, "ssh", sshExecArgs(sshHost, strings.Join(args, " "), false)...)
	device.HideWindow(cmd)
	cmd.Stdin = strings.NewReader(strings.TrimSpace(qrLink) + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return classifySSHError(stderr.String(), fmt.Errorf("远端加入 Lever Cloud 失败: %s", firstLine(stderr.String()+"\n"+stdout.String(), err)))
	}
	return nil
}

func runRemoteRelayEnrollSSH(ctx context.Context, sshHost, remoteBin, endpoint, inviterHostID, token string, quicPort int, tlsPin string) error {
	args := []string{
		shellQuoteRemotePath(effectiveRemoteBin(remoteBin)),
		"remote", "relay", "enroll",
		"--endpoint", posixSingleQuote(strings.TrimSpace(endpoint)),
		"--host", posixSingleQuote(strings.TrimSpace(inviterHostID)),
		"--token-stdin",
	}
	if quicPort > 0 {
		args = append(args, "--quic-port", strconv.Itoa(quicPort))
	}
	if strings.TrimSpace(tlsPin) != "" {
		args = append(args, "--tls-pin", posixSingleQuote(strings.TrimSpace(tlsPin)))
	}
	enrollCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(enrollCtx, "ssh", sshExecArgs(sshHost, strings.Join(args, " "), false)...)
	device.HideWindow(cmd)
	cmd.Stdin = strings.NewReader(strings.TrimSpace(token) + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return classifySSHError(stderr.String(), fmt.Errorf("远端接入独立中继失败: %s", firstLine(stderr.String()+"\n"+stdout.String(), err)))
	}
	return nil
}

func runRemoteRelaySetSSH(ctx context.Context, sshHost, remoteBin string, cfg RelayConfig) error {
	args := []string{
		shellQuoteRemotePath(effectiveRemoteBin(remoteBin)),
		"remote", "relay", "set",
		"--endpoint", posixSingleQuote(strings.TrimSpace(cfg.Endpoint)),
		"--secret-stdin",
	}
	if cfg.QUICPort > 0 {
		args = append(args, "--quic-port", strconv.Itoa(cfg.QUICPort))
	}
	if strings.TrimSpace(cfg.TLSPin) != "" {
		args = append(args, "--tls-pin", posixSingleQuote(strings.TrimSpace(cfg.TLSPin)))
	}
	setCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(setCtx, "ssh", sshExecArgs(sshHost, strings.Join(args, " "), false)...)
	device.HideWindow(cmd)
	cmd.Stdin = strings.NewReader(strings.TrimSpace(cfg.Secret) + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return classifySSHError(stderr.String(), fmt.Errorf("远端配置独立中继失败: %s", firstLine(stderr.String()+"\n"+stdout.String(), err)))
	}
	return nil
}

func runRemoteWakeDaemonSSH(ctx context.Context, sshHost, remoteBin string) (wakeDaemonOutput, error) {
	var out wakeDaemonOutput
	quotedBin := shellQuoteRemotePath(effectiveRemoteBin(remoteBin))
	script := fmt.Sprintf(`
set -e
BIN=%s
if "$BIN" serve --help 2>&1 | grep -Eq '^[[:space:]]+-daemon([[:space:]]|$)'; then
  exec "$BIN" serve --daemon
fi
exec "$BIN" remote bootstrap --ticket=false
`, quotedBin)
	wakeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(wakeCtx, "ssh", sshExecArgs(sshHost, "sh -c "+posixSingleQuote(script), false)...)
	device.HideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return out, classifySSHError(stderr.String(), err)
	}
	raw := strings.TrimSpace(stdout.String())
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
			if err := json.Unmarshal([]byte(line), &out); err == nil && out.NodeID != "" {
				return out, nil
			}
		}
	}
	return out, nil
}

func (h *Host) persistSSHNodePeer(ctx context.Context, receipt p.DirectPairReceipt, sshCfg SSHPeerConfig, shareAccount string, shareEnabled bool) error {
	return h.App.Store.Write(ctx, func(tx *sql.Tx) error {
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
		return saveSSHSharing(tx, sshCfg.NodeID, shareAccount, shareEnabled)
	})
}

// enrollSSHHostCloud uses SSH strictly as an out-of-band bootstrap channel to
// enroll the remote node into Lever Cloud via the zero-knowledge invite flow,
// verifies its Ed25519 endorsement chain, and switches the peer route onto
// Lever Cloud (direct LAN-first + Cloud Relay) with zero persistent SSH tunnel.
func (h *Host) enrollSSHHostCloud(
	ctx context.Context,
	ops sshRemoteOps,
	sshHost, remoteBin, displayName string,
	probe SSHProbeResult,
	boot remoteBootstrapOutput,
) (p.DirectPairReceipt, error) {
	var zero p.DirectPairReceipt
	if h.relayCloud == nil {
		return zero, errors.New("Lever Cloud 未初始化")
	}
	cfg := h.relayCloud.loadCloudConfig(ctx)
	if !cfg.Enabled || cfg.AccessToken == "" || cfg.AccountID == "" || !cfg.Endorsed {
		return zero, errors.New("本机尚未登录并背书 Lever Cloud，请先在「设置 → 远程访问」登录 Lever Cloud，或切换其他连接方式")
	}

	// Check if the remote node is already a verified device in this Cloud account.
	_, _ = h.relayCloud.SyncCloudDevices(ctx)
	h.relayCloud.mu.RLock()
	targetDev, alreadyVerified := h.relayCloud.verifiedDevices[boot.NodeID]
	h.relayCloud.mu.RUnlock()

	if !alreadyVerified {
		invMap, err := h.relayCloud.startCloudInvite(ctx, "")
		if err != nil {
			return zero, fmt.Errorf("创建 Lever Cloud 设备邀请失败: %w", err)
		}
		inviteID, _ := invMap["inviteId"].(string)
		qrLink, _ := invMap["qrLink"].(string)
		if inviteID == "" || qrLink == "" {
			return zero, errors.New("创建 Lever Cloud 设备邀请返回无效")
		}
		defer func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = h.relayCloud.cancelCloudInvite(cleanCtx, inviteID)
		}()

		approveCtx, cancelApprove := context.WithCancel(ctx)
		defer cancelApprove()
		type approveRes struct {
			err error
		}
		approveCh := make(chan approveRes, 1)
		go func() {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				res, perr := h.relayCloud.pollCloudInvite(approveCtx, inviteID)
				if perr != nil {
					approveCh <- approveRes{err: perr}
					return
				}
				status, _ := res["status"].(string)
				if status == "approved" {
					approveCh <- approveRes{}
					return
				}
				if status != "pending" && status != "" {
					approveCh <- approveRes{err: fmt.Errorf("设备邀请状态异常: %s", status)}
					return
				}
				select {
				case <-approveCtx.Done():
					approveCh <- approveRes{err: approveCtx.Err()}
					return
				case <-ticker.C:
				}
			}
		}()

		if err := ops.cloudJoinInvite(ctx, sshHost, remoteBin, qrLink, displayName, "executor"); err != nil {
			cancelApprove()
			return zero, err
		}
		select {
		case ar := <-approveCh:
			if ar.err != nil {
				return zero, fmt.Errorf("签发远端节点云端背书失败: %w", ar.err)
			}
		case <-time.After(10 * time.Second):
			cancelApprove()
			return zero, errors.New("等待远端节点云端背书超时")
		case <-ctx.Done():
			cancelApprove()
			return zero, ctx.Err()
		}

		if _, err := h.relayCloud.SyncCloudDevices(ctx); err != nil {
			return zero, fmt.Errorf("同步 Lever Cloud 设备列表失败: %w", err)
		}
		h.relayCloud.mu.RLock()
		targetDev, alreadyVerified = h.relayCloud.verifiedDevices[boot.NodeID]
		h.relayCloud.mu.RUnlock()
		if !alreadyVerified {
			return zero, errors.New("远端节点尚未通过 Lever Cloud 背书验证，请稍后重试")
		}
	}

	// Wait briefly for the remote node's outbound Cloud Relay tunnel to come online
	// and complete the zero-code Ed25519 Cloud handshake.
	var receipt p.DirectPairReceipt
	var lastErr error
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		h.relayCloud.invalidateConnectLease(targetDev.ID)
		r, err := h.relayCloud.pairCloudPeerViaRelay(ctx, cfg.AccountID, targetDev, displayName)
		if err == nil {
			receipt = r
			lastErr = nil
			break
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	if lastErr != nil {
		return zero, fmt.Errorf("远端节点已加入 Lever Cloud，但暂未连上云端中继（请检查远端出网/代理设置）: %w", lastErr)
	}
	if receipt.LANAddr == "" || isLoopbackPeerAddr(receipt.LANAddr) || p.IsSSHAddr(receipt.LANAddr) {
		receipt.LANAddr = p.RelayAddrPrefix + targetDev.ID
	}
	receipt.Host.Name = displayName

	sshCfg := SSHPeerConfig{
		NodeID:        targetDev.ID,
		SSHHost:       sshHost,
		RemoteBin:     remoteBin,
		RemoteOS:      probe.OS,
		RemoteArch:    probe.Arch,
		RemoteVersion: boot.Version,
		Name:          displayName,
		Platform:      receipt.Host.Platform,
		Transport:     SSHTransportCloud,
		PeerAddress:   receipt.LANAddr,
	}
	if sshCfg.RemoteVersion == "" {
		sshCfg.RemoteVersion = probe.RemoteVersion
	}
	if err := h.persistSSHNodePeer(ctx, receipt, sshCfg, "", false); err != nil {
		return zero, err
	}
	if h.sshPool != nil {
		h.sshPool.Reset(targetDev.ID)
	}
	h.wakeNode(targetDev.ID)
	h.reload()
	return receipt, nil
}

// enrollSSHHostRelay uses SSH once to enroll the remote node onto the local
// user's configured Standalone Relay, pairs over Blind Relay, and exits SSH.
func (h *Host) enrollSSHHostRelay(
	ctx context.Context,
	ops sshRemoteOps,
	sshHost, remoteBin, displayName string,
	probe SSHProbeResult,
	boot remoteBootstrapOutput,
) (p.DirectPairReceipt, error) {
	var zero p.DirectPairReceipt
	if h.relayCloud == nil {
		return zero, errors.New("独立中继未初始化")
	}
	rcfg := h.relayCloud.loadRelayConfig(ctx)
	if !rcfg.Enabled || strings.TrimSpace(rcfg.Endpoint) == "" || strings.TrimSpace(rcfg.Secret) == "" {
		return zero, errors.New("本机尚未启用独立中继，请先在「设置 → 远程访问」配置独立中继")
	}
	params, direct, err := p.ParseDirectPairLink(boot.Ticket.Link)
	if err != nil || !direct || len(params.HostPub) != ed25519.PublicKeySize {
		return zero, fmt.Errorf("解析远端配对凭据失败: %w", err)
	}

	// Prefer short-lived one-time enrollment token when using HTTPS relay and local host is online.
	enrolled := false
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rcfg.Endpoint)), "https://") && h.relayCloud.RelayStatus(ctx).Online {
		var tc *tls.Config
		if rcfg.TLSPin != "" {
			tc = p.PinnedTLSConfig(rcfg.TLSPin)
		}
		if token, ierr := relay.IssueEnrollment(ctx, rcfg.Endpoint, h.App.Store.DeviceID, rcfg.Secret, tc); ierr == nil && token != "" {
			if eerr := ops.relayEnroll(ctx, sshHost, remoteBin, rcfg.Endpoint, h.App.Store.DeviceID, token, rcfg.QUICPort, rcfg.TLSPin); eerr == nil {
				enrolled = true
			}
		}
	}
	if !enrolled {
		if err := ops.relaySet(ctx, sshHost, remoteBin, rcfg); err != nil {
			return zero, err
		}
	}

	var receipt p.DirectPairReceipt
	var lastErr error
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		r, perr := h.relayCloud.PairViaStandaloneRelay(ctx, boot.NodeID, params.HostPub, boot.Ticket.Code, displayName)
		if perr == nil {
			receipt = r
			lastErr = nil
			break
		}
		lastErr = perr
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	if lastErr != nil {
		return zero, fmt.Errorf("远端节点已配置独立中继，但暂未连上中继服务器: %w", lastErr)
	}
	if receipt.LANAddr == "" || isLoopbackPeerAddr(receipt.LANAddr) || p.IsSSHAddr(receipt.LANAddr) {
		receipt.LANAddr = p.RelayAddrPrefix + boot.NodeID
	}
	receipt.Host.Name = displayName

	sshCfg := SSHPeerConfig{
		NodeID:        boot.NodeID,
		SSHHost:       sshHost,
		RemoteBin:     remoteBin,
		RemoteOS:      probe.OS,
		RemoteArch:    probe.Arch,
		RemoteVersion: boot.Version,
		Name:          displayName,
		Platform:      receipt.Host.Platform,
		Transport:     SSHTransportRelay,
		PeerAddress:   receipt.LANAddr,
	}
	if sshCfg.RemoteVersion == "" {
		sshCfg.RemoteVersion = probe.RemoteVersion
	}
	if err := h.persistSSHNodePeer(ctx, receipt, sshCfg, "", false); err != nil {
		return zero, err
	}
	if h.sshPool != nil {
		h.sshPool.Reset(boot.NodeID)
	}
	h.wakeNode(boot.NodeID)
	h.reload()
	return receipt, nil
}

func collectDirectCandidates(boot remoteBootstrapOutput, probe SSHProbeResult) []string {
	var raw []string
	var detectedPort string
	addAddr := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" || isLoopbackPeerAddr(addr) {
			return
		}
		if _, port, err := net.SplitHostPort(addr); err == nil && port != "" && detectedPort == "" {
			detectedPort = port
		}
		raw = append(raw, addr)
	}
	for _, a := range boot.LANAddrs {
		addAddr(a)
	}
	if boot.LANAddr != "" {
		addAddr(boot.LANAddr)
	}
	if boot.Ticket.LAN != "" {
		addAddr(boot.Ticket.LAN)
	}
	if detectedPort == "" {
		detectedPort = "8091"
	}
	if probe.DirectCandidateHost != "" {
		raw = append(raw, net.JoinHostPort(probe.DirectCandidateHost, detectedPort))
	}
	for _, ip := range probe.RemoteLANIPs {
		raw = append(raw, net.JoinHostPort(ip, detectedPort))
	}
	return p.SanitizePeerAddrs(raw)
}

func pickVerifiedDirectAddr(ctx context.Context, candidates []string, hostPub ed25519.PublicKey, timeout time.Duration) (string, error) {
	if len(candidates) == 0 {
		return "", errDirectUnreachable
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	winner := make(chan string, 1)
	var wg sync.WaitGroup
	for _, addr := range candidates {
		wg.Add(1)
		go func(candidate string) {
			defer wg.Done()
			if _, err := p.VerifyLANTLS(probeCtx, candidate, hostPub, timeout); err == nil {
				select {
				case winner <- candidate:
					cancel()
				default:
				}
			}
		}(addr)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case addr := <-winner:
		return addr, nil
	case <-done:
		select {
		case addr := <-winner:
			return addr, nil
		default:
			return "", errDirectUnreachable
		}
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// connectSSHHostDirect enables non-loopback intranet TLS listening on the
// remote node, verifies end-to-end Ed25519 TLS 1.3 reachability from the local
// host, pairs directly without an SSH tunnel, and exits SSH. If the intranet
// port is blocked, it cleanly reverts the remote listener back to loopback.
func (h *Host) connectSSHHostDirect(
	ctx context.Context,
	ops sshRemoteOps,
	sshHost, remoteBin, displayName string,
	access p.AccessLevel,
	browseRoots []string,
	probe SSHProbeResult,
	boot remoteBootstrapOutput,
) (p.DirectPairReceipt, error) {
	var zero p.DirectPairReceipt
	params, direct, err := p.ParseDirectPairLink(boot.Ticket.Link)
	if err != nil || !direct || len(params.HostPub) != ed25519.PublicKeySize {
		return zero, fmt.Errorf("解析远端配对凭据失败: %w", err)
	}

	candidates := collectDirectCandidates(boot, probe)
	verifiedAddr, verr := pickVerifiedDirectAddr(ctx, candidates, params.HostPub, 2500*time.Millisecond)
	if verr != nil {
		// Revert remote listener back to loopback so no unreachable port stays open.
		_, _ = ops.bootstrap(ctx, sshHost, remoteBin, access, browseRoots, false, true, false)
		return zero, errDirectUnreachable
	}

	var key []byte
	if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); err != nil {
		return zero, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return zero, errors.New("invalid local identity key")
	}
	priv := ed25519.PrivateKey(key)
	localName, _ := os.Hostname()
	if localName == "" {
		localName = "Lever"
	}
	params.LANAddr = verifiedAddr
	pi := p.PairInput{
		Code:     params.Code,
		Name:     localName,
		Platform: runtime.GOOS,
		Role:     p.Controller,
		Identity: p.Identity{ID: h.App.Store.DeviceID, PublicKey: priv.Public().(ed25519.PublicKey)},
	}
	st, receipt, err := p.PairDirect(ctx, params, pi, priv)
	if err != nil {
		return zero, fmt.Errorf("内网直连配对失败: %w", err)
	}
	receipt.LANAddr = verifiedAddr
	receipt.Host.Name = displayName

	sshCfg := SSHPeerConfig{
		NodeID:        st.Membership.Hub.ID,
		SSHHost:       sshHost,
		RemoteBin:     remoteBin,
		RemoteOS:      probe.OS,
		RemoteArch:    probe.Arch,
		RemoteVersion: boot.Version,
		Name:          displayName,
		Platform:      receipt.Host.Platform,
		Transport:     SSHTransportDirect,
		PeerAddress:   verifiedAddr,
	}
	if sshCfg.RemoteVersion == "" {
		sshCfg.RemoteVersion = probe.RemoteVersion
	}
	if err := h.persistSSHNodePeer(ctx, receipt, sshCfg, "", false); err != nil {
		return zero, err
	}
	if h.sshPool != nil {
		h.sshPool.Reset(sshCfg.NodeID)
	}
	h.wakeNode(sshCfg.NodeID)
	h.reload()
	return receipt, nil
}

// connectSSHHostTunnel establishes the classic SMUX-over-SSH tunnel fallback
// for strictly isolated hosts with neither relay egress nor direct intranet TCP.
func (h *Host) connectSSHHostTunnel(
	ctx context.Context,
	sshHost, remoteBin, displayName string,
	shared bool,
	account string,
	probe SSHProbeResult,
	boot remoteBootstrapOutput,
) (p.DirectPairReceipt, error) {
	var zero p.DirectPairReceipt
	h.sshPool.mu.Lock()
	dialFn := h.sshPool.dialFn
	h.sshPool.mu.Unlock()
	tunnel, err := dialFn(ctx, sshHost, remoteBin)
	if err != nil {
		return zero, err
	}
	adopted := false
	defer func() {
		if !adopted {
			_ = tunnel.Close()
		}
	}()

	params, direct, err := p.ParseDirectPairLink(boot.Ticket.Link)
	if err != nil || !direct {
		return zero, fmt.Errorf("解析远端配对凭据失败: %w", err)
	}
	params.LANAddr = p.SSHAddrPrefix + sshHost
	params.DialContext = func(dctx context.Context, _, _ string) (net.Conn, error) {
		return tunnel.OpenStream(dctx)
	}

	var key []byte
	if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); err != nil {
		return zero, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return zero, errors.New("invalid local identity key")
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
		return zero, err
	}
	receipt.LANAddr = p.SSHAddrPrefix + sshHost
	receipt.Host.Name = displayName

	sshCfg := SSHPeerConfig{
		NodeID:        st.Membership.Hub.ID,
		SSHHost:       sshHost,
		RemoteBin:     remoteBin,
		RemoteOS:      probe.OS,
		RemoteArch:    probe.Arch,
		RemoteVersion: boot.Version,
		Name:          displayName,
		Platform:      receipt.Host.Platform,
		Transport:     SSHTransportSSH,
		PeerAddress:   receipt.LANAddr,
	}
	if sshCfg.RemoteVersion == "" {
		sshCfg.RemoteVersion = probe.RemoteVersion
	}
	if err := h.persistSSHNodePeer(ctx, receipt, sshCfg, account, shared); err != nil {
		return zero, err
	}
	h.sshPool.Adopt(sshCfg, tunnel)
	adopted = true
	h.wakeNode(sshCfg.NodeID)
	h.reload()
	return receipt, nil
}

// UpgradeSSHHostTransport migrates an already-paired SSH-managed node in-place
// to Lever Cloud, Standalone Relay, Direct Intranet TLS, or back to SSH tunnel,
// preserving nodeId, Agents, and Chat history.
func (h *Host) UpgradeSSHHostTransport(ctx context.Context, nodeID, requestedTransport string) (SSHPeerConfig, error) {
	var cfg SSHPeerConfig
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return cfg, errors.New("请选择需要切换连接方式的节点")
	}
	transport, err := normalizeSSHTransport(requestedTransport)
	if err != nil {
		return cfg, err
	}
	err = h.App.Store.DB.QueryRowContext(ctx, `SELECT s.node_id,s.ssh_host,s.remote_bin,s.remote_os,s.remote_arch,s.remote_version,s.last_error,p.name,p.platform,p.address
		FROM remote_ssh_peers s JOIN remote_peers p ON p.node_id=s.node_id WHERE s.node_id=?`, nodeID).
		Scan(&cfg.NodeID, &cfg.SSHHost, &cfg.RemoteBin, &cfg.RemoteOS, &cfg.RemoteArch, &cfg.RemoteVersion, &cfg.LastError, &cfg.Name, &cfg.Platform, &cfg.PeerAddress)
	if err != nil {
		return cfg, err
	}
	cfg.RemoteBin = effectiveRemoteBin(cfg.RemoteBin)

	// Fast path: if migrating to Direct Intranet TLS and the remote node's TLS
	// port is already reachable with its existing pinned key & grant, switch
	// immediately without requiring SSH/Kerberos authentication.
	if transport == SSHTransportDirect {
		if verified, derr := h.tryUpgradeSSHPeerDirectNoSSH(ctx, cfg.NodeID, cfg.SSHHost); derr == nil && verified != "" {
			cfg.LastError = ""
			cfg.PeerAddress = verified
			cfg.Transport = SSHTransportDirect
			cfg.Shared = false
			return cfg, nil
		}
	}

	ops := h.effectiveSSHOps()
	probe, err := ops.probe(ctx, cfg.SSHHost, cfg.RemoteBin)
	if err != nil {
		// In auto mode, if SSH fails (e.g. expired Kerberos ticket) but the
		// remote node is already directly reachable over TLS 1.3, rescue onto
		// Direct Intranet TLS instead of stranding the user on SSH.
		if transport == SSHTransportAuto {
			if verified, derr := h.tryUpgradeSSHPeerDirectNoSSH(ctx, cfg.NodeID, cfg.SSHHost); derr == nil && verified != "" {
				cfg.LastError = ""
				cfg.PeerAddress = verified
				cfg.Transport = SSHTransportDirect
				cfg.Shared = false
				return cfg, nil
			}
		}
		return cfg, err
	}
	// Resolve auto choice and upgrade remote binary if needed for native bootstrap.
	wantNative := transport != SSHTransportSSH
	if wantNative && !probe.SupportsNativeBootstrap {
		if !probe.BinaryAvailable {
			return cfg, errors.New("远端节点版本较旧，不支持 Lever 原生引导，请先在本机准备匹配版本的二进制并更新节点")
		}
		localBin, rerr := h.resolveNodeBinary(ctx, probe.OS, probe.Arch, "", false)
		if rerr != nil {
			return cfg, rerr
		}
		ver, derr := ops.deploy(ctx, cfg.SSHHost, cfg.RemoteBin, localBin, probe.SystemdUser, false, probe.remoteProxySystemd)
		if derr != nil {
			return cfg, derr
		}
		if ver != "" {
			probe.RemoteVersion = ver
		}
		probe.SupportsNativeBootstrap = true
	}

	displayName := cfg.Name
	if displayName == "" {
		displayName = probe.Hostname
	}
	if displayName == "" {
		displayName = cfg.SSHHost
	}

	// Preserve existing access level when known; default to admin for SSH-managed nodes.
	access := p.AccessAdmin
	h.nodesMu.RLock()
	if n := h.nodes[nodeID]; n != nil {
		if lvl := n.router.Status().AccessLevel; lvl.Allows(p.AccessChat) {
			access = lvl
		}
	}
	h.nodesMu.RUnlock()

	chosen, receipt, err := h.establishSSHNodeTransport(ctx, ops, transport, cfg.SSHHost, cfg.RemoteBin, displayName, access, nil, false, "", probe)
	if err != nil {
		return cfg, err
	}
	cfg.RemoteOS = probe.OS
	cfg.RemoteArch = probe.Arch
	if probe.RemoteVersion != "" {
		cfg.RemoteVersion = probe.RemoteVersion
	}
	cfg.LastError = ""
	cfg.PeerAddress = receipt.LANAddr
	cfg.Transport = chosen
	cfg.Shared = false
	return cfg, nil
}

// establishSSHNodeTransport executes the requested (or auto-selected) transport
// handoff over SSH and returns the effective transport mode and pair receipt.
func (h *Host) establishSSHNodeTransport(
	ctx context.Context,
	ops sshRemoteOps,
	requestedTransport, sshHost, remoteBin, displayName string,
	access p.AccessLevel,
	browseRoots []string,
	shared bool,
	account string,
	probe SSHProbeResult,
) (string, p.DirectPairReceipt, error) {
	var zero p.DirectPairReceipt

	// Resolve execution order for auto vs explicit transport selection.
	var order []string
	if requestedTransport == SSHTransportAuto {
		if probe.LocalCloudReady && probe.RemoteCloudReachable {
			order = append(order, SSHTransportCloud)
		}
		if probe.LocalRelayReady && probe.RemoteRelayReachable {
			order = append(order, SSHTransportRelay)
		}
		if len(probe.RemoteLANIPs) > 0 || probe.DirectCandidateHost != "" {
			order = append(order, SSHTransportDirect)
		}
		order = append(order, SSHTransportSSH)
	} else {
		order = []string{requestedTransport}
	}

	var lastErr error
	for _, mode := range order {
		switch mode {
		case SSHTransportCloud:
			boot, err := ops.bootstrap(ctx, sshHost, remoteBin, access, browseRoots, false, false, true)
			if err != nil {
				return "", zero, err
			}
			if boot.NodeID == h.App.Store.DeviceID {
				return "", zero, errors.New("不能将本机与自身配对")
			}
			receipt, err := h.enrollSSHHostCloud(ctx, ops, sshHost, remoteBin, displayName, probe, boot)
			if err == nil {
				h.App.RecordAnalyticsAction(analytics.ActionDevicePairedLAN)
				return SSHTransportCloud, receipt, nil
			}
			lastErr = err
			if requestedTransport != SSHTransportAuto {
				return "", zero, err
			}

		case SSHTransportRelay:
			boot, err := ops.bootstrap(ctx, sshHost, remoteBin, access, browseRoots, false, false, true)
			if err != nil {
				return "", zero, err
			}
			if boot.NodeID == h.App.Store.DeviceID {
				return "", zero, errors.New("不能将本机与自身配对")
			}
			receipt, err := h.enrollSSHHostRelay(ctx, ops, sshHost, remoteBin, displayName, probe, boot)
			if err == nil {
				h.App.RecordAnalyticsAction(analytics.ActionDevicePairedLAN)
				return SSHTransportRelay, receipt, nil
			}
			lastErr = err
			if requestedTransport != SSHTransportAuto {
				return "", zero, err
			}

		case SSHTransportDirect:
			boot, err := ops.bootstrap(ctx, sshHost, remoteBin, access, browseRoots, true, false, true)
			if err != nil {
				if requestedTransport != SSHTransportAuto {
					return "", zero, err
				}
				lastErr = err
				continue
			}
			if boot.NodeID == h.App.Store.DeviceID {
				return "", zero, errors.New("不能将本机与自身配对")
			}
			receipt, err := h.connectSSHHostDirect(ctx, ops, sshHost, remoteBin, displayName, access, browseRoots, probe, boot)
			if err == nil {
				h.App.RecordAnalyticsAction(analytics.ActionDevicePairedLAN)
				return SSHTransportDirect, receipt, nil
			}
			lastErr = err
			if requestedTransport != SSHTransportAuto {
				return "", zero, err
			}

		case SSHTransportSSH:
			boot, err := ops.bootstrap(ctx, sshHost, remoteBin, access, browseRoots, false, false, true)
			if err != nil {
				return "", zero, err
			}
			if shared && !boot.SupportsSharing {
				return "", zero, errors.New("远端运行中的节点程序不支持共享，请更新节点后重试")
			}
			if boot.NodeID == h.App.Store.DeviceID {
				return "", zero, errors.New("不能将本机与自身配对")
			}
			receipt, err := h.connectSSHHostTunnel(ctx, sshHost, remoteBin, displayName, shared, account, probe, boot)
			if err != nil {
				return "", zero, err
			}
			h.App.RecordAnalyticsAction(analytics.ActionDevicePairedLAN)
			return SSHTransportSSH, receipt, nil
		}
	}
	if lastErr != nil {
		return "", zero, lastErr
	}
	return "", zero, errors.New("未能建立与远端节点的连接")
}

func (h *Host) refreshDirectPeerAddrFromWake(ctx context.Context, nodeID string, wake wakeDaemonOutput) string {
	var membershipRaw string
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT membership FROM remote_peers WHERE node_id=?", nodeID).Scan(&membershipRaw); err != nil {
		return ""
	}
	var m p.Membership
	if json.Unmarshal([]byte(membershipRaw), &m) != nil || len(m.Hub.PublicKey) != ed25519.PublicKeySize {
		return ""
	}
	var candidates []string
	for _, a := range wake.LANAddrs {
		if !isLoopbackPeerAddr(a) {
			candidates = append(candidates, a)
		}
	}
	if wake.Advertise != "" && !isLoopbackPeerAddr(wake.Advertise) {
		candidates = append(candidates, wake.Advertise)
	}
	candidates = p.SanitizePeerAddrs(candidates)
	if len(candidates) == 0 {
		return ""
	}
	verified, verr := pickVerifiedDirectAddr(ctx, candidates, m.Hub.PublicKey, 2500*time.Millisecond)
	if verr != nil || verified == "" {
		return ""
	}
	_, _ = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_peers SET address=? WHERE node_id=?", verified, nodeID)
	return verified
}

// WakeSSHHost performs a lightweight Wake-on-SSH: invokes `lever serve --daemon`
// over a one-shot SSH command so a stopped or container-restarted remote daemon
// starts back up, refreshes any changed direct intranet IP, clears transport
// cooldowns, and immediately reconnects over the node's native Lever route.
func (h *Host) WakeSSHHost(ctx context.Context, nodeID string) (SSHPeerConfig, error) {
	var cfg SSHPeerConfig
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return cfg, errors.New("请选择需要唤醒的节点")
	}
	err := h.App.Store.DB.QueryRowContext(ctx, `SELECT s.node_id,s.ssh_host,s.remote_bin,s.remote_os,s.remote_arch,s.remote_version,s.last_error,p.name,p.platform,p.address
		FROM remote_ssh_peers s JOIN remote_peers p ON p.node_id=s.node_id WHERE s.node_id=?`, nodeID).
		Scan(&cfg.NodeID, &cfg.SSHHost, &cfg.RemoteBin, &cfg.RemoteOS, &cfg.RemoteArch, &cfg.RemoteVersion, &cfg.LastError, &cfg.Name, &cfg.Platform, &cfg.PeerAddress)
	if err != nil {
		return cfg, err
	}
	cfg.RemoteBin = effectiveRemoteBin(cfg.RemoteBin)

	ops := h.effectiveSSHOps()
	wake, err := ops.wakeDaemon(ctx, cfg.SSHHost, cfg.RemoteBin)
	if err != nil {
		h.recordSSHPeerError(cfg.NodeID, err.Error())
		return cfg, err
	}

	// For Direct Intranet peers, verify and refresh the saved IP if the container/VM IP changed.
	if !p.IsSSHAddr(cfg.PeerAddress) && !p.IsRelayAddr(cfg.PeerAddress) {
		if verified := h.refreshDirectPeerAddrFromWake(ctx, cfg.NodeID, wake); verified != "" {
			cfg.PeerAddress = verified
		}
	}

	cfg.LastError = ""
	_, _ = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_ssh_peers SET last_error='' WHERE node_id=?", cfg.NodeID)
	if h.sshPool != nil {
		h.sshPool.Reset(cfg.NodeID)
	}
	relay.ResetTransportHints()
	h.lanClient.ResetIdle()
	if h.relayCloud != nil {
		h.relayCloud.invalidateConnectLease(cfg.NodeID)
	}
	h.wakeNode(cfg.NodeID)
	h.reload()
	cfg.Transport = h.inferSSHPeerTransport(ctx, cfg.NodeID, cfg.PeerAddress)
	return cfg, nil
}
