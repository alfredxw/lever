package relay

import (
	"context"

	"crypto/tls"

	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	p "lever/internal/remoteproto"
)

// Only the latest invitation per host is valid. Restarting the relay clears all invitations.
type enrollment struct {
	token string
	until time.Time
}

func (r *Relay) issueEnrollment(w http.ResponseWriter, req *http.Request) {
	host := req.Header.Get("X-Lever-Target-Host")
	if !constantTimeSecretMatch(bearerToken(req), r.cfg.Secret) || host == "" || len(host) > 256 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	tunnel := r.lookupHost(StandaloneAccountID, host)
	if tunnel == nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	invite := enrollment{token: p.Token(), until: time.Now().Add(10 * time.Minute)}
	tunnel.mu.Lock()
	tunnel.invite = invite
	tunnel.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(invite.token)
}

func (r *Relay) redeemEnrollment(w http.ResponseWriter, req *http.Request) {
	host := req.Header.Get("X-Lever-Target-Host")
	tunnel := r.lookupHost(StandaloneAccountID, host)
	if tunnel == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	tunnel.mu.Lock()
	invite := tunnel.invite
	valid := time.Now().Before(invite.until) && constantTimeSecretMatch(bearerToken(req), invite.token)
	if valid {
		tunnel.invite = enrollment{}
	}
	tunnel.mu.Unlock()
	if !valid {
		w.WriteHeader(http.StatusGone)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(r.cfg.Secret)
}

func enrollmentRequest(ctx context.Context, endpoint, host, credential, path string, cfg *tls.Config) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || credential == "" || host == "" {
		return "", errors.New("无效的中继接入参数")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/relay/v1/enroll/"+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("X-Lever-Target-Host", host)
	client := http.Client{
		Timeout:       12 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true, Proxy: http.ProxyFromEnvironment},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusConflict:
		return "", errors.New("电脑尚未连上中继，请在中继上线后重试")
	case http.StatusGone:
		return "", errors.New("二维码已失效，请在电脑上重新生成")
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return "", errors.New("中继不支持扫码接入，请升级中继或手动配置")
	case http.StatusOK:
	default:
		return "", fmt.Errorf("中继接入失败 (HTTP %d)", res.StatusCode)
	}
	var value string
	if json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&value) != nil || value == "" {
		return "", errors.New("中继响应无效")
	}
	return value, nil
}

func IssueEnrollment(ctx context.Context, endpoint, host, secret string, cfg *tls.Config) (string, error) {
	return enrollmentRequest(ctx, endpoint, host, secret, "issue", cfg)
}

func RedeemEnrollment(ctx context.Context, endpoint, host, token string, cfg *tls.Config) (string, error) {
	return enrollmentRequest(ctx, endpoint, host, token, "redeem", cfg)
}
