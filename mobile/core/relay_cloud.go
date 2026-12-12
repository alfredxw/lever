package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"lever/internal/cloudclient"
	"lever/internal/multinode"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

const (
	mobileRelayConfigKey = "lever.relay.config.v1"
	mobileCloudConfigKey = "lever.cloud.config.v1"
	mobileIdentityKey    = "lever.device.identity.v1"

	defaultMobileCloudOrigin = "https://api.lever.wang"
)

type mobileDeviceIdentity struct {
	ID         string `json:"id"`
	PrivateKey []byte `json:"privateKey"`
}

type mobileRelayConfig struct {
	Enabled  bool   `json:"enabled"`
	Endpoint string `json:"endpoint"`
	QUICPort int    `json:"quicPort,omitempty"`
	Secret   string `json:"secret"`
	TLSPin   string `json:"tlsPin,omitempty"`
}

type mobileCloudConfig struct {
	Enabled          bool      `json:"enabled"`
	ControlPlaneURL  string    `json:"controlPlaneUrl"`
	Email            string    `json:"email,omitempty"`
	AccountID        string    `json:"accountId,omitempty"`
	AccessToken      string    `json:"accessToken,omitempty"`
	RefreshToken     string    `json:"refreshToken,omitempty"`
	AccessExpiresAt  time.Time `json:"accessExpiresAt,omitempty"`
	RefreshExpiresAt time.Time `json:"refreshExpiresAt,omitempty"`
	Registered       bool      `json:"registered"`
	IsRoot           bool      `json:"isRoot"`
	Endorsed         bool      `json:"endorsed"`
	PinnedRootPub    []byte    `json:"pinnedRootPub,omitempty"`
	RelayTLSPin      string    `json:"relayTlsPin,omitempty"`
}

func (c *core) loadOrCreateMobileIdentity() (mobileDeviceIdentity, error) {
	// Reuse existing controller keypair if already paired so device IDs stay unified.
	if acc, err := c.accounts(); err == nil && acc.Membership.DeviceID != "" && len(acc.Key) == ed25519.PrivateKeySize {
		return mobileDeviceIdentity{ID: acc.Membership.DeviceID, PrivateKey: acc.Key}, nil
	}
	if raw, err := c.secretGet(mobileIdentityKey); err == nil {
		var id mobileDeviceIdentity
		if json.Unmarshal(raw, &id) == nil && id.ID != "" && len(id.PrivateKey) == ed25519.PrivateKeySize {
			return id, nil
		}
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return mobileDeviceIdentity{}, err
	}
	id := mobileDeviceIdentity{ID: uuid.NewString(), PrivateKey: priv}
	raw, _ := json.Marshal(id)
	if err := c.secretSet(mobileIdentityKey, raw); err != nil {
		return mobileDeviceIdentity{}, err
	}
	return id, nil
}

func (c *core) loadMobileRelayConfig() mobileRelayConfig {
	var cfg mobileRelayConfig
	if raw, err := c.secretGet(mobileRelayConfigKey); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	return cfg
}

func (c *core) saveMobileRelayConfig(cfg mobileRelayConfig) error {
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	cfg.TLSPin = strings.TrimSpace(cfg.TLSPin)
	raw, _ := json.Marshal(cfg)
	return c.secretSet(mobileRelayConfigKey, raw)
}

func (c *core) loadMobileCloudConfig() mobileCloudConfig {
	cfg := mobileCloudConfig{ControlPlaneURL: defaultMobileCloudOrigin}
	if raw, err := c.secretGet(mobileCloudConfigKey); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	if strings.TrimSpace(cfg.ControlPlaneURL) == "" {
		cfg.ControlPlaneURL = defaultMobileCloudOrigin
	}
	return cfg
}

func (c *core) saveMobileCloudConfig(cfg mobileCloudConfig) error {
	cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cfg.ControlPlaneURL), "/")
	if cfg.ControlPlaneURL == "" {
		cfg.ControlPlaneURL = defaultMobileCloudOrigin
	}
	raw, _ := json.Marshal(cfg)
	return c.secretSet(mobileCloudConfigKey, raw)
}

func (c *core) mobileCloudClient(cfg mobileCloudConfig) (*cloudclient.Client, error) {
	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		return nil, err
	}
	return &cloudclient.Client{
		BaseURL:      cfg.ControlPlaneURL,
		DeviceID:     id.ID,
		DevicePriv:   ed25519.PrivateKey(id.PrivateKey),
		AccessToken:  cfg.AccessToken,
		RefreshToken: cfg.RefreshToken,
		OnTokensRefreshed: func(acc cloudclient.Account, toks cloudclient.SessionTokens) {
			cur := c.loadMobileCloudConfig()
			cur.AccessToken = toks.AccessToken
			cur.RefreshToken = toks.RefreshToken
			cur.AccessExpiresAt = toks.AccessExpiresAt
			cur.RefreshExpiresAt = toks.RefreshExpiresAt
			if acc.ID != "" {
				cur.AccountID = acc.ID
			}
			_ = c.saveMobileCloudConfig(cur)
		},
	}, nil
}

// --- lanclient.Client Relay Transport Hooks (Automatic LAN-First -> Relay Fallback) ---

func (c *core) canDialRelayPeer(hostID string) bool {
	if hostID == "" {
		return false
	}
	rcfg := c.loadMobileRelayConfig()
	if rcfg.Enabled && rcfg.Endpoint != "" && rcfg.Secret != "" {
		return true
	}
	ccfg := c.loadMobileCloudConfig()
	return ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered
}

func (c *core) dialRelayPeer(ctx context.Context, hostID, addr string) (net.Conn, error) {
	target := hostID
	if p.IsRelayAddr(addr) {
		if parsed := p.RelayHostFromAddr(addr); parsed != "" {
			target = parsed
		}
	}
	ccfg := c.loadMobileCloudConfig()
	if ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered {
		if cli, err := c.mobileCloudClient(ccfg); err == nil {
			ct, err := cli.MintConnectTicket(ctx, target, relay.ProtocolMTLS)
			if err == nil {
				endpoint := strings.TrimRight(ct.Relay.Endpoint, "/")
				if ct.CustomRelayURL != "" {
					endpoint = strings.TrimRight(ct.CustomRelayURL, "/")
				}
				var tlsCfg *tls.Config
				if ccfg.RelayTLSPin != "" {
					tlsCfg = p.PinnedTLSConfig(ccfg.RelayTLSPin)
				}
				return relay.DialConnect(ctx, relay.DialOptions{
					Endpoint:     endpoint,
					QUICPort:     ct.Relay.QUICPort,
					Ticket:       ct.Ticket,
					DeviceID:     cli.DeviceID,
					TargetHostID: target,
					Protocol:     relay.ProtocolMTLS,
					TLSConfig:    tlsCfg,
				})
			}
		}
	}
	rcfg := c.loadMobileRelayConfig()
	if rcfg.Enabled && rcfg.Endpoint != "" && rcfg.Secret != "" {
		id, err := c.loadOrCreateMobileIdentity()
		if err != nil {
			return nil, err
		}
		var tlsCfg *tls.Config
		if rcfg.TLSPin != "" {
			tlsCfg = p.PinnedTLSConfig(rcfg.TLSPin)
		}
		return relay.DialConnect(ctx, relay.DialOptions{
			Endpoint:     rcfg.Endpoint,
			QUICPort:     rcfg.QUICPort,
			Ticket:       rcfg.Secret,
			DeviceID:     id.ID,
			TargetHostID: target,
			Protocol:     relay.ProtocolMTLS,
			TLSConfig:    tlsCfg,
		})
	}
	return nil, errors.New("no cloud or standalone relay is configured")
}

// handleRelayCloudRequest serves /native/relay/* and /native/cloud/* routes
// before pairing checks so brand-new mobile apps can sign in to Lever Cloud
// or configure a standalone Relay directly.
func (c *core) handleRelayCloudRequest(reqID uint64, method, path, body string) (json.RawMessage, bool, error) {
	if !strings.HasPrefix(path, "/native/relay") && !strings.HasPrefix(path, "/native/cloud") {
		return nil, false, nil
	}
	ctx, finish := c.beginRequestContext(reqID, 20*time.Second)
	defer finish()

	switch {
	// --- Standalone Relay ---
	case method == http.MethodGet && path == "/native/relay/config":
		cfg := c.loadMobileRelayConfig()
		id, _ := c.loadOrCreateMobileIdentity()
		raw, err := json.Marshal(map[string]any{
			"enabled":   cfg.Enabled,
			"endpoint":  cfg.Endpoint,
			"quicPort":  cfg.QUICPort,
			"tlsPin":    cfg.TLSPin,
			"hasSecret": cfg.Secret != "",
			"deviceId":  id.ID,
		})
		return raw, true, err

	case method == http.MethodPut && path == "/native/relay/config":
		var in mobileRelayConfig
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		if in.Secret == "" {
			in.Secret = c.loadMobileRelayConfig().Secret
		}
		if in.Enabled && (strings.TrimSpace(in.Endpoint) == "" || strings.TrimSpace(in.Secret) == "") {
			return nil, true, errors.New("relay endpoint and secret are required")
		}
		if err := c.saveMobileRelayConfig(in); err != nil {
			return nil, true, err
		}
		c.lan.ClearDiscoveryBackoff()
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPost && strings.HasPrefix(path, "/native/relay/dropbox/"):
		targetHostID := strings.TrimPrefix(path, "/native/relay/dropbox/")
		var in struct {
			TargetHostPub []byte          `json:"targetHostPub"`
			Kind          string          `json:"kind"`
			Payload       json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		if err := c.enqueueMobileDropbox(ctx, targetHostID, ed25519.PublicKey(in.TargetHostPub), in.Kind, in.Payload); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	// --- Lever Cloud ---
	case method == http.MethodGet && path == "/native/cloud/status":
		cfg := c.loadMobileCloudConfig()
		id, _ := c.loadOrCreateMobileIdentity()
		out := map[string]any{
			"enabled":         cfg.Enabled,
			"signedIn":        cfg.AccessToken != "",
			"controlPlaneUrl": cfg.ControlPlaneURL,
			"email":           cfg.Email,
			"accountId":       cfg.AccountID,
			"deviceId":        id.ID,
			"registered":      cfg.Registered,
			"isRoot":          cfg.IsRoot,
			"endorsed":        cfg.Endorsed,
		}
		if cfg.Enabled && cfg.AccessToken != "" {
			if cli, err := c.mobileCloudClient(cfg); err == nil {
				if _, ent, err := cli.Me(ctx); err == nil {
					out["entitlements"] = ent
				}
				if res, err := cli.ListDevices(ctx); err == nil {
					verified := cloudclient.VerifyEndorsementChain(cfg.AccountID, res.Devices, ed25519.PublicKey(cfg.PinnedRootPub), time.Now().UTC())
					if me, ok := verified[id.ID]; ok {
						cfg.Endorsed = true
						cfg.IsRoot = me.IsRoot
						_ = c.saveMobileCloudConfig(cfg)
						out["endorsed"] = true
						out["isRoot"] = me.IsRoot
					}
					type mobileCloudDeviceView struct {
						cloudclient.Device
						VerifiedEndorsed bool `json:"verifiedEndorsed"`
						Current          bool `json:"current"`
					}
					views := make([]mobileCloudDeviceView, 0, len(res.Devices))
					for _, d := range res.Devices {
						_, isVer := verified[d.ID]
						views = append(views, mobileCloudDeviceView{
							Device:           d,
							VerifiedEndorsed: isVer,
							Current:          d.ID == id.ID,
						})
					}
					out["devices"] = views
				}
			}
		}
		raw, err := json.Marshal(out)
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/email/start":
		var in struct {
			Email           string `json:"email"`
			ControlPlaneURL string `json:"controlPlaneUrl,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		if strings.TrimSpace(in.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(in.ControlPlaneURL), "/")
			_ = c.saveMobileCloudConfig(cfg)
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		cid, exp, err := cli.EmailStart(ctx, strings.TrimSpace(in.Email))
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"challengeId": cid, "expiresIn": exp})
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/email/verify":
		var in struct {
			Email           string `json:"email"`
			Code            string `json:"code"`
			ControlPlaneURL string `json:"controlPlaneUrl,omitempty"`
			DeviceName      string `json:"deviceName,omitempty"`
			RelayTLSPin     string `json:"relayTlsPin,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		if strings.TrimSpace(in.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(in.ControlPlaneURL), "/")
		}
		if strings.TrimSpace(in.RelayTLSPin) != "" {
			cfg.RelayTLSPin = strings.TrimSpace(in.RelayTLSPin)
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		authRes, err := cli.EmailVerify(ctx, strings.TrimSpace(in.Email), strings.TrimSpace(in.Code))
		if err != nil {
			return nil, true, err
		}
		cfg.Enabled = true
		cfg.Email = authRes.Account.Email
		cfg.AccountID = authRes.Account.ID
		cfg.AccessToken = authRes.Session.AccessToken
		cfg.RefreshToken = authRes.Session.RefreshToken
		cfg.AccessExpiresAt = authRes.Session.AccessExpiresAt
		cfg.RefreshExpiresAt = authRes.Session.RefreshExpiresAt

		c.cbMu.RLock()
		plat, defName := c.platformName, c.defaultName
		c.cbMu.RUnlock()
		if plat == "" {
			plat = "ios"
		}
		name := strings.TrimSpace(in.DeviceName)
		if name == "" {
			name = defName
		}
		if name == "" {
			name = "Lever Mobile"
		}
		var recoveryKey string
		reg, regErr := cli.RegisterDevice(ctx, cfg.AccountID, name, plat, "controller", "")
		if regErr == nil {
			cfg.Registered = true
			cfg.IsRoot = reg.Device.IsRoot
			cfg.Endorsed = reg.Endorsed
			recoveryKey = reg.RecoveryKey
			if reg.Device.IsRoot {
				cfg.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
			}
		} else {
			var apiErr *cloudclient.APIError
			if errors.As(regErr, &apiErr) && apiErr.Status == http.StatusConflict {
				cfg.Registered = true
			}
		}
		if err := c.saveMobileCloudConfig(cfg); err != nil {
			return nil, true, err
		}
		synced, _ := c.syncMobileCloudHosts(ctx)
		out := map[string]any{
			"account":      authRes.Account,
			"entitlements": authRes.Entitlements,
			"registered":   cfg.Registered,
			"endorsed":     cfg.Endorsed,
			"syncedHosts":  synced,
		}
		if recoveryKey != "" {
			out["recoveryKey"] = recoveryKey
		}
		raw, err := json.Marshal(out)
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/sync":
		synced, err := c.syncMobileCloudHosts(ctx)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"syncedHosts": synced})
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/endorse":
		var in struct {
			TargetDeviceID string `json:"targetDeviceId"`
			ExpiresAt      int64  `json:"expiresAt,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		targetID := strings.TrimSpace(in.TargetDeviceID)
		if targetID == "" {
			return nil, true, errors.New("targetDeviceId is required")
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" || cfg.AccountID == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		listed, err := cli.ListDevices(ctx)
		if err != nil {
			return nil, true, err
		}
		var target *cloudclient.Device
		for i := range listed.Devices {
			if listed.Devices[i].ID == targetID {
				target = &listed.Devices[i]
				break
			}
		}
		if target == nil {
			return nil, true, errors.New("target device not found in Lever Cloud account")
		}
		exp := in.ExpiresAt
		if target.Platform == "web_ephemeral" && exp == 0 {
			exp = time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
		}
		endorsed, err := cli.EndorseDevice(ctx, cfg.AccountID, *target, exp)
		if err != nil {
			return nil, true, err
		}
		_, _ = c.syncMobileCloudHosts(ctx)
		raw, err := json.Marshal(map[string]any{"device": endorsed})
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/web-qr/approve":
		var in struct {
			QRLink    string `json:"qrLink"`
			ExpiresAt int64  `json:"expiresAt,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		req, ok := cloudclient.ParseWebQRAuthLink(in.QRLink)
		if !ok {
			return nil, true, errors.New("无效的网页临时登录二维码链接")
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" || cfg.AccountID == "" || !cfg.Endorsed {
			return nil, true, errors.New("请先在手机端登录并信任 Lever Cloud 账号")
		}
		if req.ControlPlaneURL != "" && cfg.ControlPlaneURL != "" && !strings.EqualFold(strings.TrimRight(req.ControlPlaneURL, "/"), strings.TrimRight(cfg.ControlPlaneURL, "/")) {
			return nil, true, errors.New("二维码所属的 Lever Cloud 控制面与当前账号不一致")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		exp := in.ExpiresAt
		if exp <= time.Now().UTC().Unix() {
			exp = time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
		}
		dev, err := cli.ApproveWebQR(ctx, cfg.AccountID, req.ChallengeID, req.DeviceID, req.PublicKey, exp)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"ok": true, "device": dev})
		return raw, true, err

	case (method == http.MethodPost && path == "/native/cloud/revoke") || (method == http.MethodDelete && strings.HasPrefix(path, "/native/cloud/devices/")):
		targetID := ""
		if method == http.MethodDelete {
			targetID = strings.TrimSpace(strings.TrimPrefix(path, "/native/cloud/devices/"))
		} else {
			var in struct {
				TargetDeviceID string `json:"targetDeviceId"`
				DeviceID       string `json:"deviceId"`
			}
			if err := json.Unmarshal([]byte(body), &in); err != nil {
				return nil, true, err
			}
			targetID = strings.TrimSpace(in.TargetDeviceID)
			if targetID == "" {
				targetID = strings.TrimSpace(in.DeviceID)
			}
		}
		if targetID == "" {
			return nil, true, errors.New("targetDeviceId is required")
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.RevokeDevice(ctx, targetID); err != nil {
			return nil, true, err
		}
		// Forget local direct peer record if this was one of our paired hosts.
		if accounts, aerr := c.accounts(); aerr == nil {
			if peer, ok := accounts.DirectPeer(targetID); ok {
				_, _ = c.forget(peer)
			}
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPost && path == "/native/cloud/recover-root":
		var in struct {
			RecoveryKey string `json:"recoveryKey"`
			DeviceName  string `json:"deviceName,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		rk := strings.TrimSpace(in.RecoveryKey)
		if rk == "" {
			return nil, true, errors.New("recoveryKey is required")
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" || cfg.AccountID == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		name := strings.TrimSpace(in.DeviceName)
		if name == "" {
			name = c.clientDefaultName()
		}
		plat := c.clientPlatform()
		if name == "" {
			name = "Lever Mobile"
		}
		if plat != "ios" && plat != "android" {
			plat = "ios"
		}
		reg, err := cli.RecoverRoot(ctx, cfg.AccountID, rk, name, plat, "controller", "")
		if err != nil {
			return nil, true, err
		}
		cfg.Registered = true
		cfg.IsRoot = true
		cfg.Endorsed = true
		cfg.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
		if err := c.saveMobileCloudConfig(cfg); err != nil {
			return nil, true, err
		}
		_, _ = c.syncMobileCloudHosts(ctx)
		raw, err := json.Marshal(reg)
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/logout":
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken != "" {
			if cli, err := c.mobileCloudClient(cfg); err == nil {
				_ = cli.Logout(ctx)
			}
		}
		_ = c.saveMobileCloudConfig(mobileCloudConfig{ControlPlaneURL: cfg.ControlPlaneURL})
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodDelete && path == "/native/cloud/account":
		cfg := c.loadMobileCloudConfig()
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.DeleteAccount(ctx); err != nil {
			return nil, true, err
		}
		_ = c.saveMobileCloudConfig(mobileCloudConfig{ControlPlaneURL: cfg.ControlPlaneURL})
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodGet && path == "/native/cloud/push/config":
		cfg := c.loadMobileCloudConfig()
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		pc, err := cli.GetPushConfig(ctx)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(pc)
		return raw, true, err

	case method == http.MethodPut && path == "/native/cloud/push/endpoint":
		var in struct {
			Platform  string `json:"platform"`
			PushToken string `json:"pushToken"`
			APNsEnv   string `json:"apnsEnv,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.UpsertPushEndpoint(ctx, in.Platform, in.PushToken, in.APNsEnv); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPut && path == "/native/cloud/push/live-activity-start":
		var in struct {
			StartToken     string `json:"startToken"`
			APNsEnv        string `json:"apnsEnv,omitempty"`
			Mode           string `json:"mode,omitempty"`
			SilenceDesktop bool   `json:"silenceDesktop,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.UpsertLiveActivityStart(ctx, in.StartToken, in.APNsEnv, in.Mode, c.currentLocale(), in.SilenceDesktop); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodDelete && path == "/native/cloud/push/live-activity-start":
		cfg := c.loadMobileCloudConfig()
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.DeleteLiveActivityStart(ctx); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPut && path == "/native/cloud/push/live-activity":
		var in struct {
			ActivityID  string `json:"activityId"`
			UpdateToken string `json:"updateToken"`
			APNsEnv     string `json:"apnsEnv,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.UpsertLiveActivityToken(ctx, in.ActivityID, in.UpdateToken, in.APNsEnv, c.currentLocale()); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodDelete && path == "/native/cloud/push/live-activity":
		var in struct {
			ActivityID string `json:"activityId"`
		}
		if strings.TrimSpace(body) != "" {
			_ = json.Unmarshal([]byte(body), &in)
		}
		cfg := c.loadMobileCloudConfig()
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.DeleteLiveActivityToken(ctx, strings.TrimSpace(in.ActivityID)); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	default:
		return nil, true, errors.New("unknown relay/cloud route")
	}
}

// syncMobileCloudHosts fetches account devices from Lever Cloud, locally
// verifies their Ed25519 endorsement chain, performs zero-code /cloud-handshake
// over blind Relay with each online Host, and merges the verified DirectPairReceipts
// into mobile/core's multinode.Accounts so existing iOS/Android UI works directly.
func (c *core) syncMobileCloudHosts(ctx context.Context) (int, error) {
	cfg := c.loadMobileCloudConfig()
	if !cfg.Enabled || cfg.AccessToken == "" {
		return 0, errors.New("not signed in to Lever Cloud")
	}
	cli, err := c.mobileCloudClient(cfg)
	if err != nil {
		return 0, err
	}
	res, err := cli.ListDevices(ctx)
	if err != nil {
		return 0, err
	}
	verified := cloudclient.VerifyEndorsementChain(cfg.AccountID, res.Devices, ed25519.PublicKey(cfg.PinnedRootPub), time.Now().UTC())
	if len(cfg.PinnedRootPub) != ed25519.PublicKeySize {
		for _, d := range verified {
			if d.IsRoot && len(d.PublicKey) == ed25519.PublicKeySize {
				cfg.PinnedRootPub = append([]byte(nil), d.PublicKey...)
				_ = c.saveMobileCloudConfig(cfg)
				break
			}
		}
	}
	if me, ok := verified[cli.DeviceID]; ok && !cfg.Endorsed {
		cfg.Endorsed = true
		cfg.IsRoot = me.IsRoot
		_ = c.saveMobileCloudConfig(cfg)
	}
	if !cfg.Endorsed {
		return 0, nil
	}

	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		return 0, err
	}
	c.cbMu.RLock()
	myName := c.defaultName
	c.cbMu.RUnlock()
	if myName == "" {
		myName = "Lever Mobile"
	}

	accounts, accErr := c.accounts()
	if accErr != nil {
		accounts = multinode.Accounts{}
	}
	synced := 0
	for _, dev := range verified {
		if dev.ID == id.ID || (dev.Role != "workstation" && dev.Role != "executor") {
			continue
		}
		receipt, err := c.mobileCloudHandshake(ctx, cfg.AccountID, id, myName, dev)
		if err != nil {
			continue
		}
		if receipt.LANAddr == "" {
			if len(dev.LANHints) > 0 {
				receipt.LANAddr = dev.LANHints[0]
			} else {
				receipt.LANAddr = p.RelayAddrPrefix + dev.ID
			}
		}
		peerState := p.ClientState{
			Membership:  receipt.Membership,
			Key:         id.PrivateKey,
			DirectGrant: receipt.Grant,
			LANAddr:     receipt.LANAddr,
			LANAddrs:    dev.LANHints,
		}
		if err := accounts.UpsertDirectPeer(peerState); err != nil {
			continue
		}
		synced++
	}
	if synced > 0 {
		raw, _ := json.Marshal(accounts)
		_ = c.secretSet(accountKey, raw)
		c.lan.ClearDiscoveryBackoff()
		c.emit("refresh", "")
	}
	return synced, nil
}

func (c *core) mobileCloudHandshake(ctx context.Context, accountID string, id mobileDeviceIdentity, myName string, target cloudclient.Device) (p.DirectPairReceipt, error) {
	var receipt p.DirectPairReceipt
	priv := ed25519.PrivateKey(id.PrivateKey)
	pub := priv.Public().(ed25519.PublicKey)
	ts := time.Now().UTC().Unix()
	msg := []byte(strings.Join([]string{
		"lever-cloud-handshake-v1",
		accountID,
		target.ID,
		id.ID,
		base64.RawURLEncoding.EncodeToString(pub),
		strconv.FormatInt(ts, 10),
	}, "\n"))
	raw, _ := json.Marshal(map[string]any{
		"accountId": accountID,
		"deviceId":  id.ID,
		"name":      myName,
		"publicKey": pub,
		"timestamp": ts,
		"signature": ed25519.Sign(priv, msg),
	})
	tr := &http.Transport{
		DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
			return c.dialRelayPeer(dCtx, target.ID, p.RelayAddrPrefix+target.ID)
		},
		DisableKeepAlives: true,
		TLSClientConfig:   p.LANTLSConfig(target.PublicKey),
	}
	httpCli := &http.Client{Timeout: 10 * time.Second, Transport: tr}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://relay-peer.invalid/cloud-handshake", bytes.NewReader(raw))
	if err != nil {
		return receipt, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpCli.Do(req)
	if err != nil {
		return receipt, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return receipt, fmt.Errorf("cloud handshake HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&receipt)
	return receipt, err
}

func (c *core) enqueueMobileDropbox(ctx context.Context, targetHostID string, targetHostPub ed25519.PublicKey, kind string, payload []byte) error {
	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		return err
	}
	if kind == "" {
		kind = "mailbox"
	}
	aad := []byte(id.ID + "->" + targetHostID + ":" + kind)
	ciphertext, err := cloudclient.SealDropboxPayload(ed25519.PrivateKey(id.PrivateKey), targetHostPub, aad, payload)
	if err != nil {
		return err
	}

	var endpoint, tlsPin, ticket string
	ccfg := c.loadMobileCloudConfig()
	if ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered {
		if cli, cerr := c.mobileCloudClient(ccfg); cerr == nil {
			if ct, terr := cli.MintConnectTicket(ctx, targetHostID, relay.ProtocolMTLS); terr == nil {
				endpoint = strings.TrimRight(ct.Relay.Endpoint, "/")
				if ct.CustomRelayURL != "" {
					endpoint = strings.TrimRight(ct.CustomRelayURL, "/")
				}
				tlsPin = ccfg.RelayTLSPin
				ticket = ct.Ticket
			}
		}
	}
	if endpoint == "" {
		rcfg := c.loadMobileRelayConfig()
		if !rcfg.Enabled || rcfg.Endpoint == "" || rcfg.Secret == "" {
			return errors.New("no relay configured for encrypted dropbox")
		}
		endpoint, tlsPin, ticket = rcfg.Endpoint, rcfg.TLSPin, rcfg.Secret
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/relay/v1/dropbox/"+url.PathEscape(targetHostID), bytes.NewReader(ciphertext))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+ticket)
	req.Header.Set("X-Lever-Device-ID", id.ID)
	req.Header.Set("X-Lever-Dropbox-Kind", kind)
	req.Header.Set("Content-Type", "application/octet-stream")
	httpCli := http.DefaultClient
	if tlsPin != "" {
		httpCli = p.PinnedClient(tlsPin)
	}
	resp, err := httpCli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("dropbox upload HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// tryEnqueueMobileDropboxForRequest automatically seals and uploads offline-safe
// writes (read/cleared session cursors and MailboxAllows Works/Notes mutations)
// to the target Host's encrypted Relay dropbox when the Host is currently offline.
func (c *core) tryEnqueueMobileDropboxForRequest(ctx context.Context, targetHostID string, targetHostPub ed25519.PublicKey, method, routePath string, body []byte) bool {
	if targetHostID == "" || len(targetHostPub) != ed25519.PublicKeySize || !c.canDialRelayPeer(targetHostID) {
		return false
	}
	cleanPath := routePath
	if idx := strings.IndexByte(cleanPath, '?'); idx >= 0 {
		cleanPath = cleanPath[:idx]
	}
	if !strings.HasPrefix(cleanPath, "/") {
		cleanPath = "/" + cleanPath
	}

	var kind string
	var envelope map[string]any
	switch {
	case method == http.MethodPost && cleanPath == "/sessions/read":
		var in struct {
			Items []p.ReadMark `json:"items"`
		}
		if err := json.Unmarshal(body, &in); err != nil || len(in.Items) == 0 {
			return false
		}
		kind = "cursor"
		envelope = map[string]any{
			"kind":      "cursor",
			"readMarks": in.Items,
			"timestamp": time.Now().UTC().Unix(),
		}
	case method == http.MethodPost && cleanPath == "/sessions/cleared":
		var in struct {
			Items []p.ClearMark `json:"items"`
		}
		if err := json.Unmarshal(body, &in); err != nil || len(in.Items) == 0 {
			return false
		}
		kind = "cursor"
		envelope = map[string]any{
			"kind":       "cursor",
			"clearMarks": in.Items,
			"timestamp":  time.Now().UTC().Unix(),
		}
	case p.MailboxAllows(method, cleanPath):
		kind = "mailbox"
		envelope = map[string]any{
			"kind":      "mailbox",
			"method":    method,
			"path":      routePath,
			"body":      json.RawMessage(body),
			"timestamp": time.Now().UTC().Unix(),
		}
	default:
		return false
	}

	raw, err := json.Marshal(envelope)
	if err != nil {
		return false
	}
	dbCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return c.enqueueMobileDropbox(dbCtx, targetHostID, targetHostPub, kind, raw) == nil
}

func isOfflineTransportError(err error) bool {
	if err == nil {
		return false
	}
	var he *p.HTTPError
	if errors.As(err, &he) {
		// 4xx indicates auth/validation/revocation rejection from a reachable peer; never queue.
		return he.Status >= 500
	}
	return true
}
