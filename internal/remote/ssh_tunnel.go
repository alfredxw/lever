package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"lever/internal/device"
	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

const (
	defaultRemoteLeverBin = "~/.local/bin/lever"
	sshDialTimeout        = 20 * time.Second
)

var sshFailureCooldown = 3 * time.Second

// SSHPeerConfig holds persisted SSH provisioning/ops metadata for a paired
// remote node. Data-plane traffic may run over Lever Cloud, Standalone Relay,
// Direct Intranet TLS, or SSH tunnel fallback depending on Transport/PeerAddress.
type SSHPeerConfig struct {
	Shared        bool   `json:"shared"`
	NodeID        string `json:"nodeId"`
	SSHHost       string `json:"sshHost"`
	RemoteBin     string `json:"remoteBin,omitempty"`
	RemoteOS      string `json:"remoteOs,omitempty"`
	RemoteArch    string `json:"remoteArch,omitempty"`
	RemoteVersion string `json:"remoteVersion,omitempty"`
	LastError     string `json:"lastError,omitempty"`
	Name          string `json:"name,omitempty"`
	Platform      string `json:"platform,omitempty"`
	Transport     string `json:"transport,omitempty"`   // "cloud" | "relay" | "direct" | "ssh"
	PeerAddress   string `json:"peerAddress,omitempty"` // actual data-plane address in remote_peers
}

// SSHDialFunc overrides how an SSH SMUX session is created (used by tests).
type SSHDialFunc func(ctx context.Context, sshHost, remoteBin string) (*sshTunnel, error)

type sshTunnel struct {
	session   tunnelmux.Session
	handshake tunnelmux.StdioHandshake
	cmd       *exec.Cmd
	stderr    *cappedBuffer
	closeOnce sync.Once
	closed    chan struct{}
}

func (t *sshTunnel) Close() error {
	var err error
	t.closeOnce.Do(func() {
		close(t.closed)
		if t.session != nil {
			err = t.session.Close()
		}
		if t.cmd != nil && t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
			_ = t.cmd.Wait()
		}
	})
	return err
}

func (t *sshTunnel) Alive() bool {
	if t == nil || t.session == nil {
		return false
	}
	select {
	case <-t.closed:
		return false
	case <-t.session.CloseChan():
		return false
	default:
		return true
	}
}

func (t *sshTunnel) OpenStream(ctx context.Context) (net.Conn, error) {
	if !t.Alive() {
		return nil, errors.New("SSH tunnel closed")
	}
	return t.session.OpenStream(ctx)
}

type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func newCappedBuffer(maxBytes int) *cappedBuffer {
	return &cappedBuffer{max: maxBytes}
}

func (b *cappedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < b.max {
		rem := b.max - b.buf.Len()
		if len(data) > rem {
			b.buf.Write(data[:rem])
		} else {
			b.buf.Write(data)
		}
	}
	return len(data), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

// validateSSHHost rejects flag injection, whitespace, control characters, and
// shell metacharacters in an SSH host or ~/.ssh/config alias.
func validateSSHHost(host string) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return errors.New("请输入 SSH 主机地址或 ~/.ssh/config 别名")
	}
	if len(host) > 253 {
		return errors.New("SSH 主机地址过长")
	}
	if strings.HasPrefix(host, "-") {
		return errors.New("SSH 主机地址不能以 '-' 开头")
	}
	for _, r := range host {
		if r <= 0x20 || r == 0x7f {
			return errors.New("SSH 主机地址不能包含空格或控制字符")
		}
		switch r {
		case ';', '&', '|', '$', '`', '(', ')', '{', '}', '<', '>', '\\', '\'', '"', '*', '?', '!', '#':
			return errors.New("SSH 主机地址包含非法字符")
		}
	}
	return nil
}

func validateRemoteBinPath(bin string) error {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		return nil
	}
	if len(bin) > 512 {
		return errors.New("远端程序路径过长")
	}
	for _, r := range bin {
		if r < 0x20 || r == 0x7f {
			return errors.New("远端程序路径包含非法字符")
		}
		switch r {
		case ';', '&', '|', '$', '`', '(', ')', '{', '}', '<', '>', '\\', '\'', '"', '*', '?':
			return errors.New("远端程序路径包含非法字符")
		}
	}
	return nil
}

func effectiveRemoteBin(bin string) string {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		return defaultRemoteLeverBin
	}
	return bin
}

// shellQuoteRemotePath quotes a POSIX path while preserving leading `~/`.
func shellQuoteRemotePath(path string) string {
	if strings.HasPrefix(path, "~/") {
		rest := strings.TrimPrefix(path, "~/")
		return `"$HOME"/` + posixSingleQuote(rest)
	}
	return posixSingleQuote(path)
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sshExecArgs(host, command string, compress bool) []string {
	args := []string{
		"-T",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=15",
		"-o", "ControlMaster=no",
		"-o", "ControlPath=none",
		"-o", "ClearAllForwardings=yes",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
	}
	if compress {
		args = append(args, "-o", "Compression=yes")
	}
	args = append(args, "--", host, command)
	return args
}

// classifySSHError turns common raw OpenSSH stderr messages into concise,
// actionable guidance for users.
func classifySSHError(stderr string, err error) error {
	raw := strings.TrimSpace(stderr)
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "permission denied"),
		strings.Contains(lower, "gssapi"),
		strings.Contains(lower, "kerberos"),
		strings.Contains(lower, "ticket expired"),
		strings.Contains(lower, "no credentials cache"):
		return fmt.Errorf("SSH 认证失败（请检查 SSH 密钥，或如为 Kerberos/Devbox 环境先在终端执行 kinit 后重试）: %s", firstLine(raw, err))
	case strings.Contains(lower, "host key verification failed"),
		strings.Contains(lower, "remote host identification has changed"):
		return fmt.Errorf("SSH 主机指纹未确认或已变更，请先在终端执行一次 ssh 确认主机密钥: %s", firstLine(raw, err))
	case strings.Contains(lower, "could not resolve hostname"),
		strings.Contains(lower, "nodename nor servname"),
		strings.Contains(lower, "name or service not known"):
		return fmt.Errorf("无法解析 SSH 主机名，请检查地址或 ~/.ssh/config 配置: %s", firstLine(raw, err))
	case strings.Contains(lower, "connection refused"),
		strings.Contains(lower, "operation timed out"),
		strings.Contains(lower, "connection timed out"),
		strings.Contains(lower, "no route to host"),
		strings.Contains(lower, "network is unreachable"):
		return fmt.Errorf("无法连接到 SSH 主机，请确认办公网/VPN 或主机状态: %s", firstLine(raw, err))
	case strings.Contains(lower, "no such file or directory"),
		strings.Contains(lower, "command not found"),
		strings.Contains(lower, "not found"):
		return fmt.Errorf("远端主机尚未安装 Lever 节点程序，请点击「部署/更新节点」: %s", firstLine(raw, err))
	}
	if raw != "" {
		return fmt.Errorf("SSH 连接失败: %s", firstLine(raw, err))
	}
	return err
}

func firstLine(text string, fallback error) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	if fallback != nil {
		return fallback.Error()
	}
	return "unknown error"
}

// openSSHTunnel launches `ssh <host> '<remoteBin> serve --stdio'` and upgrades
// the stdio pipe into a multiplexed SMUX session.
func openSSHTunnel(ctx context.Context, sshHost, remoteBin string) (*sshTunnel, error) {
	if err := validateSSHHost(sshHost); err != nil {
		return nil, err
	}
	if err := validateRemoteBinPath(remoteBin); err != nil {
		return nil, err
	}
	remoteCmd := shellQuoteRemotePath(effectiveRemoteBin(remoteBin)) + " serve --stdio"
	// Use background context for the long-lived child process; cancel explicitly via Close().
	cmd := exec.Command("ssh", sshExecArgs(sshHost, remoteCmd, true)...)
	device.HideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderrBuf := newCappedBuffer(16 << 10)
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("启动 ssh 进程失败: %w", err)
	}

	type hsResult struct {
		br  io.Reader
		hs  tunnelmux.StdioHandshake
		err error
	}
	hsCh := make(chan hsResult, 1)
	go func() {
		br, hs, herr := tunnelmux.ReadStdioHandshake(stdout)
		hsCh <- hsResult{br: br, hs: hs, err: herr}
	}()

	waitCtx, cancel := context.WithTimeout(ctx, sshDialTimeout)
	defer cancel()

	var res hsResult
	select {
	case res = <-hsCh:
	case <-waitCtx.Done():
		_ = cmd.Process.Kill()
		_ = stdin.Close()
		_ = stdout.Close()
		<-hsCh
		_ = cmd.Wait()
		return nil, classifySSHError(stderrBuf.String(), fmt.Errorf("等待远端 Lever 节点握手超时: %w", waitCtx.Err()))
	}
	if res.err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, classifySSHError(stderrBuf.String(), res.err)
	}

	t := &sshTunnel{
		handshake: res.hs,
		cmd:       cmd,
		stderr:    stderrBuf,
		closed:    make(chan struct{}),
	}
	conn := tunnelmux.NewStdioConn(res.br, stdin, "ssh:"+sshHost, func() error {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil
	})
	sess, err := tunnelmux.NewSMUXClient(conn)
	if err != nil {
		_ = t.Close()
		return nil, fmt.Errorf("建立 SSH 多路复用通道失败: %w", err)
	}
	t.session = sess
	go func() {
		<-sess.CloseChan()
		_ = t.Close()
	}()
	return t, nil
}

type sshPoolEntry struct {
	mu          sync.Mutex
	cfg         SSHPeerConfig
	tunnel      *sshTunnel
	removed     bool
	lastFailAt  time.Time
	lastFailErr error
}

// sshTunnelPool owns persistent SMUX-over-SSH sessions keyed by remote nodeId.
type sshTunnelPool struct {
	mu      sync.Mutex
	closed  bool
	entries map[string]*sshPoolEntry
	dialFn  SSHDialFunc
	onError func(nodeID, message string)
}

func newSSHTunnelPool(onError func(nodeID, message string)) *sshTunnelPool {
	return &sshTunnelPool{
		entries: map[string]*sshPoolEntry{},
		dialFn:  openSSHTunnel,
		onError: onError,
	}
}

func (pool *sshTunnelPool) SetDialFunc(fn SSHDialFunc) {
	pool.mu.Lock()
	if fn == nil {
		pool.dialFn = openSSHTunnel
	} else {
		pool.dialFn = fn
	}
	pool.mu.Unlock()
}

func (pool *sshTunnelPool) SyncConfigs(configs []SSHPeerConfig) []string {
	wanted := make(map[string]SSHPeerConfig, len(configs))
	for _, cfg := range configs {
		// Only maintain SSH tunnel entries for nodes whose active data-plane route is ssh://.
		if cfg.PeerAddress != "" && !p.IsSSHAddr(cfg.PeerAddress) {
			continue
		}
		if cfg.Transport != "" && cfg.Transport != SSHTransportSSH {
			continue
		}
		wanted[cfg.NodeID] = cfg
	}
	type updateItem struct {
		id    string
		entry *sshPoolEntry
		cfg   SSHPeerConfig
	}
	var removed []*sshPoolEntry
	var updates []updateItem
	pool.mu.Lock()
	if pool.closed {
		pool.mu.Unlock()
		return nil
	}
	for id, entry := range pool.entries {
		cfg, ok := wanted[id]
		if !ok {
			removed = append(removed, entry)
			delete(pool.entries, id)
			continue
		}
		updates = append(updates, updateItem{id: id, entry: entry, cfg: cfg})
	}
	for id, cfg := range wanted {
		if _, ok := pool.entries[id]; !ok {
			pool.entries[id] = &sshPoolEntry{cfg: cfg}
		}
	}
	pool.mu.Unlock()

	var toClose []*sshTunnel
	var changedIDs []string
	for _, entry := range removed {
		entry.mu.Lock()
		entry.removed = true
		if entry.tunnel != nil {
			toClose = append(toClose, entry.tunnel)
			entry.tunnel = nil
		}
		entry.mu.Unlock()
	}
	for _, u := range updates {
		u.entry.mu.Lock()
		if !u.entry.removed {
			changed := u.entry.cfg.SSHHost != u.cfg.SSHHost || u.entry.cfg.RemoteBin != u.cfg.RemoteBin
			u.entry.cfg = u.cfg
			if changed {
				changedIDs = append(changedIDs, u.id)
				if u.entry.tunnel != nil {
					toClose = append(toClose, u.entry.tunnel)
					u.entry.tunnel = nil
				}
				u.entry.lastFailAt = time.Time{}
				u.entry.lastFailErr = nil
			}
		}
		u.entry.mu.Unlock()
	}
	for _, t := range toClose {
		_ = t.Close()
	}
	return changedIDs
}

// Adopt installs an already-connected ad-hoc SSH tunnel into the pool.
func (pool *sshTunnelPool) Adopt(cfg SSHPeerConfig, t *sshTunnel) {
	pool.mu.Lock()
	if pool.closed {
		pool.mu.Unlock()
		if t != nil {
			_ = t.Close()
		}
		return
	}
	entry := pool.entries[cfg.NodeID]
	if entry == nil {
		entry = &sshPoolEntry{cfg: cfg}
		pool.entries[cfg.NodeID] = entry
	}
	pool.mu.Unlock()

	entry.mu.Lock()
	if entry.removed {
		entry.mu.Unlock()
		if t != nil {
			_ = t.Close()
		}
		return
	}
	old := entry.tunnel
	entry.cfg = cfg
	entry.tunnel = t
	entry.lastFailAt = time.Time{}
	entry.lastFailErr = nil
	entry.mu.Unlock()
	if old != nil && old != t {
		_ = old.Close()
	}
}

// Reset tears down the active tunnel for nodeID and clears failure cooldown so
// the next Dial immediately reconnects.
func (pool *sshTunnelPool) Reset(nodeID string) {
	pool.mu.Lock()
	entry := pool.entries[nodeID]
	pool.mu.Unlock()
	if entry == nil {
		return
	}
	entry.mu.Lock()
	old := entry.tunnel
	entry.tunnel = nil
	entry.lastFailAt = time.Time{}
	entry.lastFailErr = nil
	entry.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

func (pool *sshTunnelPool) CloseAll() {
	pool.mu.Lock()
	pool.closed = true
	entries := make([]*sshPoolEntry, 0, len(pool.entries))
	for _, e := range pool.entries {
		entries = append(entries, e)
	}
	clear(pool.entries)
	pool.mu.Unlock()
	for _, entry := range entries {
		entry.mu.Lock()
		entry.removed = true
		t := entry.tunnel
		entry.tunnel = nil
		entry.mu.Unlock()
		if t != nil {
			_ = t.Close()
		}
	}
}

func (pool *sshTunnelPool) Dial(ctx context.Context, nodeID, addr string) (net.Conn, error) {
	pool.mu.Lock()
	if pool.closed {
		pool.mu.Unlock()
		return nil, errors.New("SSH 连接池已关闭")
	}
	entry := pool.entries[nodeID]
	dialFn := pool.dialFn
	onError := pool.onError
	pool.mu.Unlock()

	if entry == nil && p.IsSSHAddr(addr) {
		sshHost := p.SSHHostFromAddr(addr)
		pool.mu.Lock()
		if pool.closed {
			pool.mu.Unlock()
			return nil, errors.New("SSH 连接池已关闭")
		}
		entry = pool.entries[nodeID]
		if entry == nil {
			entry = &sshPoolEntry{cfg: SSHPeerConfig{NodeID: nodeID, SSHHost: sshHost}}
			pool.entries[nodeID] = entry
		}
		pool.mu.Unlock()
	}
	if entry == nil {
		return nil, errors.New("未找到该节点的 SSH 连接配置")
	}

	entry.mu.Lock()
	if entry.removed {
		entry.mu.Unlock()
		return nil, errors.New("SSH 连接配置已移除")
	}
	if entry.tunnel != nil && entry.tunnel.Alive() {
		t := entry.tunnel
		entry.mu.Unlock()
		conn, err := t.OpenStream(ctx)
		if err == nil {
			return conn, nil
		}
		// Tunnel died mid-call; close it and fall through to reconnect once.
		entry.mu.Lock()
		if entry.tunnel == t {
			entry.tunnel = nil
		}
		entry.mu.Unlock()
		_ = t.Close()
		entry.mu.Lock()
		if entry.removed {
			entry.mu.Unlock()
			return nil, errors.New("SSH 连接配置已移除")
		}
	}
	if !entry.lastFailAt.IsZero() && time.Since(entry.lastFailAt) < sshFailureCooldown && entry.lastFailErr != nil {
		err := entry.lastFailErr
		entry.mu.Unlock()
		return nil, err
	}
	cfg := entry.cfg
	t, err := dialFn(ctx, cfg.SSHHost, cfg.RemoteBin)
	if err != nil {
		entry.lastFailAt = time.Now()
		entry.lastFailErr = err
		entry.mu.Unlock()
		if onError != nil {
			onError(nodeID, err.Error())
		}
		return nil, err
	}
	pool.mu.Lock()
	poolClosed := pool.closed
	pool.mu.Unlock()
	if entry.removed || poolClosed {
		entry.mu.Unlock()
		_ = t.Close()
		return nil, errors.New("SSH 连接池已关闭")
	}
	entry.tunnel = t
	entry.lastFailAt = time.Time{}
	entry.lastFailErr = nil
	entry.mu.Unlock()
	if onError != nil {
		onError(nodeID, "")
	}
	return t.OpenStream(ctx)
}
