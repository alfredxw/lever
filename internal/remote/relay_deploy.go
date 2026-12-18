package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"

	relaydeploy "lever/deploy/relay"
	"lever/internal/device"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

func (h *Host) deployRelay(ctx context.Context, target, address string) (RelayStatus, error) {
	var empty RelayStatus
	target = strings.TrimSpace(target)
	if err := validateSSHHost(target); err != nil {
		return empty, err
	}
	initial := h.relayCloud.loadRelayConfig(ctx)
	if initial.Enabled {
		return empty, errors.New("请先断开当前独立中继")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	address = strings.TrimSpace(address)
	if address == "" {
		cmd := exec.CommandContext(ctx, "ssh", "-G", "--", target)
		device.HideWindow(cmd)
		raw, err := cmd.Output()
		if err != nil {
			return empty, errors.New("无法读取 SSH 配置，请检查 SSH 主机名")
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if v, ok := strings.CutPrefix(line, "hostname "); ok {
				address = strings.TrimSpace(v)
				break
			}
		}
	}
	address = strings.Trim(address, "[]")
	if address == "" || strings.ContainsAny(address, "/@?# \\%") || (strings.Contains(address, ":") && net.ParseIP(address) == nil) {
		return empty, errors.New("请填写公网 IP 或域名，不含协议和端口")
	}
	command := "if [ \"$(id -u)\" = 0 ]; then exec bash -s; else exec sudo -n bash -s; fi"
	cmd := exec.CommandContext(ctx, "ssh", sshExecArgs(target, command, false)...)
	device.HideWindow(cmd)
	cmd.Stdin = strings.NewReader(relaydeploy.Installer)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return empty, errors.New("SSH 部署超时，服务可能已安装，请检查服务器后重试")
		}
		return empty, classifySSHError(stderr.String(), err)
	}
	cfg, err := installedRelay(address, raw)
	if err != nil {
		return empty, err
	}
	probe, stop := context.WithTimeout(ctx, 12*time.Second)
	defer stop()
	conn, err := relay.DialHost(probe, relay.DialOptions{Endpoint: cfg.Endpoint, Ticket: cfg.Secret, DeviceID: p.NewID(), TLSConfig: p.PinnedTLSConfig(cfg.TLSPin)})
	if err != nil {
		return empty, fmt.Errorf("已安装，无法连接 %s。请确认公网地址并放行 TCP %d（QUIC 另需 UDP 同端口），然后重试：%w", cfg.Endpoint, cfg.QUICPort, err)
	}
	conn.Close()
	h.configMu.Lock()
	defer h.configMu.Unlock()
	if h.relayCloud.loadRelayConfig(ctx) != initial {
		return empty, errors.New("部署期间中继配置已改变，未覆盖当前配置")
	}
	if err = h.relayCloud.saveRelayConfig(ctx, cfg); err != nil {
		return empty, err
	}
	return h.relayCloud.RelayStatus(ctx), nil
}

func installedRelay(address string, raw []byte) (RelayConfig, error) {
	var credentials struct {
		Secret string
		TLSPin string
	}
	var port int
	d := json.NewDecoder(bytes.NewReader(raw))
	if d.Decode(&port) != nil || port < 1 || port > 65535 || d.Decode(&credentials) != nil || !p.ValidTLSPin(credentials.TLSPin) || len(credentials.Secret) < 16 {
		return RelayConfig{}, errors.New("未收到有效的中继安装结果，请检查 SSH 登录输出")
	}
	return RelayConfig{Enabled: true, Endpoint: "https://" + net.JoinHostPort(address, strconv.Itoa(port)), QUICPort: port, Secret: credentials.Secret, TLSPin: credentials.TLSPin}, nil
}

func (h *Host) relayInvitation(ctx context.Context) (LANTicketResult, error) {
	// Initial registration follows the deployment probe asynchronously.
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for status := h.relayCloud.RelayStatus(ctx); status.Enabled && !status.Online; status = h.relayCloud.RelayStatus(ctx) {
		select {
		case <-wait.Done():
			return LANTicketResult{}, errors.New("电脑尚未连上中继，请在中继上线后重试")
		case <-time.After(200 * time.Millisecond):
		}
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	cfg := h.relayCloud.loadRelayConfig(ctx)
	if !cfg.Enabled {
		return LANTicketResult{}, errors.New("请先启用独立中继")
	}
	var tc *tls.Config
	if cfg.TLSPin != "" {
		tc = p.PinnedTLSConfig(cfg.TLSPin)
	}
	token, err := relay.IssueEnrollment(ctx, cfg.Endpoint, h.App.Store.DeviceID, cfg.Secret, tc)
	if err != nil {
		return LANTicketResult{}, err
	}
	ticket, err := h.IssueLANTicket(ctx)
	if err != nil {
		return LANTicketResult{}, err
	}
	u, err := url.Parse(ticket.Link)
	if err != nil {
		return LANTicketResult{}, err
	}
	q := u.Query()
	q.Set("relay", cfg.Endpoint)
	q.Set("enroll", token)
	if cfg.TLSPin != "" {
		q.Set("pin", cfg.TLSPin)
	}
	if cfg.QUICPort > 0 {
		q.Set("quic", strconv.Itoa(cfg.QUICPort))
	}
	u.RawQuery = q.Encode()
	ticket.Link = u.String()
	return ticket, nil
}
