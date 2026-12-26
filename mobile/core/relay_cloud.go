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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"lever/internal/cloudclient"
	"lever/internal/model"
	"lever/internal/multinode"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

const (
	mobileRelayConfigKey      = "lever.relay.config.v1"
	mobileCloudConfigKey      = "lever.cloud.config.v1"
	mobileCloudStatusCacheKey = "lever.cloud.status.cache.v1"
	mobileIdentityKey         = "lever.device.identity.v1"
	mobileOAuthPendingKey     = "lever.cloud.oauth.pending.v1"

	defaultMobileCloudOrigin = "https://api.lever.wang"
)

type mobileCloudDeviceView struct {
	cloudclient.Device
	VerifiedEndorsed bool   `json:"verifiedEndorsed"`
	Current          bool   `json:"current"`
	SafetyCode       string `json:"safetyCode,omitempty"`
}

type mobileCloudStatusCache struct {
	AccountID        string                     `json:"accountId,omitempty"`
	Entitlements     *cloudclient.Entitlements  `json:"entitlements,omitempty"`
	Devices          []mobileCloudDeviceView    `json:"devices,omitempty"`
	Identities       []cloudclient.AuthIdentity `json:"identities,omitempty"`
	Sessions         []cloudclient.SessionInfo  `json:"sessions,omitempty"`
	FreshPrimaryAuth bool                       `json:"freshPrimaryAuth,omitempty"`
	Ephemeral        bool                       `json:"ephemeral,omitempty"`
	UpdatedAt        int64                      `json:"updatedAt,omitempty"`
}

type mobilePendingOAuth struct {
	LoginID         string    `json:"loginId"`
	Provider        string    `json:"provider"`
	Intent          string    `json:"intent"`
	CodeVerifier    string    `json:"codeVerifier"`
	ControlPlaneURL string    `json:"controlPlaneUrl"`
	ExpiresAt       time.Time `json:"expiresAt"`
}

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
	Enabled          bool                       `json:"enabled"`
	ControlPlaneURL  string                     `json:"controlPlaneUrl"`
	Email            string                     `json:"email,omitempty"`
	DisplayName      string                     `json:"displayName,omitempty"`
	Avatar           *cloudclient.AccountAvatar `json:"avatar,omitempty"`
	CreatedAt        time.Time                  `json:"createdAt,omitempty"`
	AccountID        string                     `json:"accountId,omitempty"`
	AccessToken      string                     `json:"accessToken,omitempty"`
	RefreshToken     string                     `json:"refreshToken,omitempty"`
	AccessExpiresAt  time.Time                  `json:"accessExpiresAt,omitempty"`
	RefreshExpiresAt time.Time                  `json:"refreshExpiresAt,omitempty"`
	Registered       bool                       `json:"registered"`
	IsRoot           bool                       `json:"isRoot"`
	Endorsed         bool                       `json:"endorsed"`
	PinnedRootPub    []byte                     `json:"pinnedRootPub,omitempty"`
	RelayTLSPin      string                     `json:"relayTlsPin,omitempty"`
}

func mobileAvatarEqual(a, b *cloudclient.AccountAvatar) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Kind == b.Kind && a.Color == b.Color && a.Value == b.Value
}

func (c *core) loadOrCreateMobileIdentity() (mobileDeviceIdentity, error) {
	// Reuse existing controller keypair if already paired so device IDs stay unified.
	if acc, err := c.accounts(); err == nil && acc.Membership.DeviceID != "" && len(acc.Key) == ed25519.PrivateKeySize {
		return mobileDeviceIdentity{ID: acc.Membership.DeviceID, PrivateKey: acc.Key}, nil
	} else if err != nil && !errors.Is(err, errSecretNotFound) {
		return mobileDeviceIdentity{}, err
	}
	if raw, err := c.secretGet(mobileIdentityKey); err == nil {
		var id mobileDeviceIdentity
		if json.Unmarshal(raw, &id) == nil && id.ID != "" && len(id.PrivateKey) == ed25519.PrivateKeySize {
			return id, nil
		}
	} else if !errors.Is(err, errSecretNotFound) {
		return mobileDeviceIdentity{}, err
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

func (c *core) loadMobileCloudConfigLockedErr() (mobileCloudConfig, error) {
	cfg := mobileCloudConfig{ControlPlaneURL: defaultMobileCloudOrigin}
	raw, err := c.secretGet(mobileCloudConfigKey)
	if err != nil {
		if errors.Is(err, errSecretNotFound) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, err
	}
	if strings.TrimSpace(cfg.ControlPlaneURL) == "" {
		cfg.ControlPlaneURL = defaultMobileCloudOrigin
	}
	return cfg, nil
}

func (c *core) loadMobileCloudConfigLocked() mobileCloudConfig {
	cfg, err := c.loadMobileCloudConfigLockedErr()
	if err != nil {
		return mobileCloudConfig{ControlPlaneURL: defaultMobileCloudOrigin}
	}
	return cfg
}

func (c *core) loadMobileCloudConfig() mobileCloudConfig {
	c.cloudCfgMu.Lock()
	defer c.cloudCfgMu.Unlock()
	return c.loadMobileCloudConfigLocked()
}

func (c *core) saveMobileCloudConfigLocked(cfg mobileCloudConfig) error {
	cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cfg.ControlPlaneURL), "/")
	if cfg.ControlPlaneURL == "" {
		cfg.ControlPlaneURL = defaultMobileCloudOrigin
	}
	prev := c.loadMobileCloudConfigLocked()
	raw, _ := json.Marshal(cfg)
	if err := c.secretSet(mobileCloudConfigKey, raw); err != nil {
		return err
	}
	c.cloudStateMu.Lock()
	c.cloudSessionExpired = false
	c.cloudStateMu.Unlock()
	if cfg.AccessToken == "" || !cfg.Enabled || !cfg.Registered || prev.AccountID != cfg.AccountID || prev.ControlPlaneURL != cfg.ControlPlaneURL {
		c.clearMobileLeasesLocked()
	}
	if cfg.AccessToken == "" {
		_ = c.secretDelete(mobileCloudStatusCacheKey)
	}
	c.syncMobileCloudClientTokens(cfg)
	return nil
}

func (c *core) saveMobileCloudConfig(cfg mobileCloudConfig) error {
	c.cloudCfgMu.Lock()
	defer c.cloudCfgMu.Unlock()
	return c.saveMobileCloudConfigLocked(cfg)
}

// patchMobileCloudConfig atomically reloads, mutates, and persists selected
// non-token metadata fields without ever overwriting concurrently rotated
// access/refresh tokens.
func (c *core) patchMobileCloudConfig(mutate func(*mobileCloudConfig) bool) (mobileCloudConfig, error) {
	c.cloudCfgMu.Lock()
	defer c.cloudCfgMu.Unlock()
	cur, err := c.loadMobileCloudConfigLockedErr()
	if err != nil {
		return cur, err
	}
	if !mutate(&cur) {
		return cur, nil
	}
	cur.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cur.ControlPlaneURL), "/")
	if cur.ControlPlaneURL == "" {
		cur.ControlPlaneURL = defaultMobileCloudOrigin
	}
	raw, _ := json.Marshal(cur)
	if err := c.secretSet(mobileCloudConfigKey, raw); err != nil {
		return cur, err
	}
	return cur, nil
}

func (c *core) loadMobileCloudStatusCache(accountID string) mobileCloudStatusCache {
	var cache mobileCloudStatusCache
	if accountID == "" {
		return cache
	}
	if raw, err := c.secretGet(mobileCloudStatusCacheKey); err == nil {
		if json.Unmarshal(raw, &cache) == nil && cache.AccountID == accountID {
			return cache
		}
	}
	return mobileCloudStatusCache{}
}

func (c *core) saveMobileCloudStatusCache(cache mobileCloudStatusCache) {
	if cache.AccountID == "" {
		return
	}
	cache.UpdatedAt = time.Now().Unix()
	if raw, err := json.Marshal(cache); err == nil {
		_ = c.secretSet(mobileCloudStatusCacheKey, raw)
	}
}

func (c *core) syncMobileCloudClientTokens(cfg mobileCloudConfig) {
	c.cloudCliMu.Lock()
	defer c.cloudCliMu.Unlock()
	if c.cloudCli == nil {
		return
	}
	if c.cloudCliBase != cfg.ControlPlaneURL || c.cloudCliAccountID != cfg.AccountID || cfg.AccessToken == "" {
		c.cloudCli = nil
		c.cloudCliBase = ""
		c.cloudCliDevID = ""
		c.cloudCliAccountID = ""
		return
	}
	c.cloudCli.SetTokensWithExpiry(cfg.AccessToken, cfg.RefreshToken, cfg.AccessExpiresAt)
}

// unboundMobileCloudClient returns a fresh, uncached cloudclient.Client with no
// bound session tokens or refresh callbacks for unauthenticated / login flows so
// they can never mutate or hijack the live cached c.cloudCli singleton.
func (c *core) unboundMobileCloudClient(controlPlaneURL string) (*cloudclient.Client, error) {
	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(strings.TrimSpace(controlPlaneURL), "/")
	if base == "" {
		base = defaultMobileCloudOrigin
	}
	plat := c.clientPlatform()
	if plat == "" {
		plat = "mobile"
	}
	return &cloudclient.Client{
		BaseURL:    base,
		DeviceID:   id.ID,
		DevicePriv: ed25519.PrivateKey(id.PrivateKey),
		UserAgent:  "Lever-Mobile/1 (" + plat + ")",
	}, nil
}

func (c *core) mobileCloudClient(cfg mobileCloudConfig) (*cloudclient.Client, error) {
	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.ControlPlaneURL), "/")
	if base == "" {
		base = defaultMobileCloudOrigin
	}
	c.cloudCliMu.Lock()
	defer c.cloudCliMu.Unlock()
	if c.cloudCli != nil && c.cloudCliBase == base && c.cloudCliDevID == id.ID && c.cloudCliAccountID == cfg.AccountID {
		return c.cloudCli, nil
	}
	plat := c.clientPlatform()
	if plat == "" {
		plat = "mobile"
	}
	var cli *cloudclient.Client
	cli = &cloudclient.Client{
		BaseURL:         base,
		DeviceID:        id.ID,
		DevicePriv:      ed25519.PrivateKey(id.PrivateKey),
		AccessToken:     cfg.AccessToken,
		RefreshToken:    cfg.RefreshToken,
		AccessExpiresAt: cfg.AccessExpiresAt,
		UserAgent:       "Lever-Mobile/1 (" + plat + ")",
		OnTokensRefreshed: func(acc cloudclient.Account, toks cloudclient.SessionTokens) {
			c.cloudCfgMu.Lock()
			defer c.cloudCfgMu.Unlock()
			cur, err := c.loadMobileCloudConfigLockedErr()
			if err != nil || cur.AccessToken == "" || !c.currentCloudClient(cli, cur.AccountID) {
				return
			}
			if cur.AccountID != "" && acc.ID != "" && acc.ID != cur.AccountID {
				return
			}
			c.cloudStateMu.Lock()
			c.cloudSessionExpired = false
			c.cloudStateMu.Unlock()
			cur.AccessToken = toks.AccessToken
			cur.RefreshToken = toks.RefreshToken
			cur.AccessExpiresAt = toks.AccessExpiresAt
			cur.RefreshExpiresAt = toks.RefreshExpiresAt
			if cur.AccountID == "" && acc.ID != "" {
				cur.AccountID = acc.ID
			}
			if acc.Email != "" {
				cur.Email = acc.Email
			}
			if acc.ID != "" {
				cur.DisplayName = acc.DisplayName
				cur.Avatar = acc.Avatar
				if !acc.CreatedAt.IsZero() {
					cur.CreatedAt = acc.CreatedAt
				}
			}
			raw, _ := json.Marshal(cur)
			_ = c.secretSet(mobileCloudConfigKey, raw)
		},
		OnAuthExpired: func(_ error) {
			c.cloudCfgMu.Lock()
			defer c.cloudCfgMu.Unlock()
			if !c.currentCloudClient(cli, c.loadMobileCloudConfigLocked().AccountID) {
				return
			}
			c.clearMobileLeasesLocked()
			c.cloudStateMu.Lock()
			c.cloudSessionExpired = true
			c.cloudStateMu.Unlock()
		},
	}
	c.cloudCli = cli
	c.cloudCliBase = base
	c.cloudCliDevID = id.ID
	c.cloudCliAccountID = cfg.AccountID
	return cli, nil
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

type mobileRelayRoute struct {
	endpoint string
	quicPort int
}

func mobileTicketRoute(t cloudclient.ConnectTicket) mobileRelayRoute {
	if t.CustomRelayURL != "" {
		return mobileRelayRoute{strings.TrimRight(t.CustomRelayURL, "/"), mobileRelayQUICPort(t.CustomRelayURL, 0)}
	}
	return mobileRelayRoute{strings.TrimRight(t.Relay.Endpoint, "/"), t.Relay.QUICPort}
}

func mobileRelayQUICPort(customRelayURL string, fallbackPort int) int {
	if strings.TrimSpace(customRelayURL) == "" {
		return fallbackPort
	}
	u, err := url.Parse(strings.TrimSpace(customRelayURL))
	if err != nil {
		return 0
	}
	if portStr := u.Port(); portStr != "" {
		if n, err := strconv.Atoi(portStr); err == nil && n > 0 && n <= 65535 {
			return n
		}
		return 0
	}
	if strings.EqualFold(u.Scheme, "https") {
		return 443
	}
	return 0
}

func extractNodeRouteFromPath(spacePath, path string) (string, string) {
	suffix, matched := strings.CutPrefix(path, "/api/nodes/")
	if !matched && spacePath != "" {
		suffix, matched = strings.CutPrefix(path, spacePath+"/nodes/")
	}
	if !matched {
		if rest, ok := strings.CutPrefix(path, "/api/spaces/"); ok {
			if _, afterSpace, hasSlash := strings.Cut(rest, "/"); hasSlash {
				suffix, matched = strings.CutPrefix(afterSpace, "nodes/")
			}
		}
	}
	if !matched {
		return "", ""
	}
	nodeID, route, ok := strings.Cut(suffix, "/")
	if !ok {
		return "", ""
	}
	return strings.TrimSpace(nodeID), "/" + route
}

func wrapMobileCloudTicketError(err error) error {
	if err == nil {
		return nil
	}
	if cloudclient.IsDefinitiveAuthError(err) {
		return &p.TransportError{Stage: multinode.DisconnectCloudAuthExpired, Message: err.Error(), Err: err}
	}
	return &p.TransportError{Stage: multinode.DisconnectCloudUnreachable, Message: err.Error(), Err: err}
}

func wrapMobileRelayDialError(err error, cloudMode bool, endpoint string) error {
	if err == nil {
		return nil
	}
	stage, message := multinode.DisconnectRelayUnreachable, err.Error()
	var rce relay.ConnectError
	var rae relay.AuthError
	var timeout net.Error
	var requestErr *url.Error
	switch {
	case errors.As(err, &rce):
		message = rce.Message
		if rce.Status == http.StatusServiceUnavailable || strings.Contains(strings.ToLower(message), "offline") {
			stage = multinode.DisconnectHostOffline
		}
	case errors.As(err, &rae):
		message = rae.Message
		if cloudMode {
			stage = multinode.DisconnectCloudAuthExpired
		}
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()):
		message = "Relay connection timed out"
	case errors.As(err, &requestErr):
		message = requestErr.Err.Error()
	}
	// Never display credentials, ticket parameters or the endpoint path.
	if u, parseErr := url.Parse(endpoint); parseErr == nil && u.Hostname() != "" {
		message = u.Hostname() + " · " + message
	}
	return &p.TransportError{Stage: stage, Message: message, Err: err}
}

func (c *core) rememberMobilePeerLANHints(hostID string, hints []string) bool {
	if hostID == "" || len(hints) == 0 {
		return false
	}
	acc, err := c.accounts()
	if err != nil {
		return false
	}
	for _, peer := range acc.DirectPeers() {
		if peer.Membership.Hub.ID == hostID && peer.Via == nil && !p.IsSSHAddr(peer.LANAddr) {
			return c.lan.RememberHostAddrs(peer, hostID, hints)
		}
	}
	return false
}

func (c *core) dialRelayPeer(ctx context.Context, hostID, addr string) (net.Conn, error) {
	target := hostID
	if p.IsRelayAddr(addr) {
		if parsed := p.RelayHostFromAddr(addr); parsed != "" {
			target = parsed
		}
	}
	var cloudErr error
	ccfg := c.loadMobileCloudConfig()
	if ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered {
		cli, err := c.mobileCloudClient(ccfg)
		if err != nil {
			cloudErr = err
		} else {
			ct, err := c.getOrMintMobileConnectTicket(ctx, cli, target, nil)
			if err == nil {
				if len(ct.TargetLANHints) > 0 {
					c.rememberMobilePeerLANHints(target, ct.TargetLANHints)
				}
				dialCT := func(t cloudclient.ConnectTicket) (net.Conn, error) {
					route := mobileTicketRoute(t)
					var tlsCfg *tls.Config
					if ccfg.RelayTLSPin != "" {
						tlsCfg = p.PinnedTLSConfig(ccfg.RelayTLSPin)
					}
					conn, dialErr := relay.DialConnect(ctx, relay.DialOptions{
						Endpoint:     route.endpoint,
						QUICPort:     route.quicPort,
						Ticket:       t.Ticket,
						DeviceID:     cli.DeviceID,
						TargetHostID: target,
						Protocol:     relay.ProtocolMTLS,
						TLSConfig:    tlsCfg,
					})
					return conn, wrapMobileRelayDialError(dialErr, true, route.endpoint)
				}
				conn, dErr := dialCT(ct)
				if dErr != nil && !errors.Is(ctx.Err(), context.Canceled) {
					var authErr relay.AuthError
					var rejection relay.ConnectError
					failed := failedRelayDial{ticket: ct.Ticket, auth: errors.As(dErr, &authErr)}
					if !errors.As(dErr, &rejection) || rejection.Status >= 500 {
						fresh, refreshErr := c.getOrMintMobileConnectTicket(ctx, cli, target, &failed)
						if refreshErr != nil && failed.auth {
							return nil, wrapMobileCloudTicketError(refreshErr)
						}
						if refreshErr == nil && ctx.Err() == nil && (failed.auth || mobileTicketRoute(fresh) != mobileTicketRoute(ct)) {
							return dialCT(fresh)
						}
					}
				}
				return conn, dErr
			}
			cloudErr = wrapMobileCloudTicketError(err)
			var apiErr *cloudclient.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
				rcfg := c.loadMobileRelayConfig()
				if !rcfg.Enabled || rcfg.Endpoint == "" || rcfg.Secret == "" {
					return nil, cloudErr
				}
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
		conn, dErr := relay.DialConnect(ctx, relay.DialOptions{
			Endpoint:     rcfg.Endpoint,
			QUICPort:     rcfg.QUICPort,
			Ticket:       rcfg.Secret,
			DeviceID:     id.ID,
			TargetHostID: target,
			Protocol:     relay.ProtocolMTLS,
			TLSConfig:    tlsCfg,
		})
		if dErr != nil {
			return nil, wrapMobileRelayDialError(dErr, false, rcfg.Endpoint)
		}
		return conn, nil
	}
	if cloudErr != nil {
		return nil, cloudErr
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

	routePath, rawQuery, _ := strings.Cut(path, "?")
	queryValues, _ := url.ParseQuery(rawQuery)

	switch {
	// --- Standalone Relay ---
	case method == http.MethodGet && routePath == "/native/relay/config":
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

	case method == http.MethodPost && routePath == "/native/relay/pair":
		var in struct {
			Link          string `json:"link,omitempty"`
			TargetHostID  string `json:"targetHostId,omitempty"`
			TargetHostPub string `json:"targetHostPub,omitempty"`
			Code          string `json:"code,omitempty"`
			HostName      string `json:"hostName,omitempty"`
			DeviceName    string `json:"deviceName,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		var params p.DirectPairParams
		if strings.TrimSpace(in.Link) != "" {
			parsed, isDirect, err := p.ParseDirectPairLink(in.Link)
			if err != nil || !isDirect {
				return nil, true, errors.New(c.tr("无效的配对链接", "Invalid pairing link"))
			}
			params = parsed
		} else {
			pubBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(in.TargetHostPub))
			if err != nil {
				pubBytes, err = base64.StdEncoding.DecodeString(strings.TrimSpace(in.TargetHostPub))
			}
			if err != nil || len(pubBytes) != ed25519.PublicKeySize || strings.TrimSpace(in.TargetHostID) == "" || strings.TrimSpace(in.Code) == "" {
				return nil, true, errors.New("targetHostId, targetHostPub, and code are required")
			}
			params = p.DirectPairParams{
				HostID:   strings.TrimSpace(in.TargetHostID),
				HostPub:  ed25519.PublicKey(pubBytes),
				Code:     strings.TrimSpace(in.Code),
				HostName: strings.TrimSpace(in.HostName),
			}
		}
		c.accountMu.Lock()
		accounts, accErr := c.accounts()
		if accErr != nil && !errors.Is(accErr, errSecretNotFound) {
			c.accountMu.Unlock()
			return nil, true, accErr
		}
		devName := strings.TrimSpace(in.DeviceName)
		if devName == "" {
			devName = c.clientDefaultName()
		}
		if err := c.pairDirectViaRelay(ctx, &accounts, params, devName); err != nil {
			c.accountMu.Unlock()
			return nil, true, err
		}
		rawAcc, err := json.Marshal(accounts)
		if err != nil {
			c.accountMu.Unlock()
			return nil, true, err
		}
		if err := c.secretSet(accountKey, rawAcc); err != nil {
			c.accountMu.Unlock()
			return nil, true, err
		}
		c.clearDemoModeLocked()
		c.accountMu.Unlock()
		c.lan.ClearDiscoveryBackoff()
		c.directory.Clear()
		c.restartWatchIfActive()
		c.emit("refresh", "")
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPost && strings.HasPrefix(path, "/native/relay/dropbox/"):
		targetHostID := strings.TrimPrefix(path, "/native/relay/dropbox/")
		var in struct {
			TargetHostPub []byte          `json:"targetHostPub"`
			Kind          string          `json:"kind"`
			ReplaceSlot   string          `json:"replaceSlot,omitempty"`
			Payload       json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		if err := c.enqueueMobileDropbox(ctx, targetHostID, ed25519.PublicKey(in.TargetHostPub), in.Kind, in.ReplaceSlot, in.Payload); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	// --- Lever Cloud ---
	case method == http.MethodGet && routePath == "/native/cloud/status":
		cfg := c.loadMobileCloudConfig()
		id, _ := c.loadOrCreateMobileIdentity()
		cachedOnly := queryValues.Get("cached") == "1" || queryValues.Get("cached") == "true"
		scope := strings.ToLower(strings.TrimSpace(queryValues.Get("scope")))
		includeSecurity := scope != "summary"
		cache := c.loadMobileCloudStatusCache(cfg.AccountID)
		c.cloudStateMu.RLock()
		sessionExpired := c.cloudSessionExpired
		c.cloudStateMu.RUnlock()

		out := map[string]any{
			"enabled":         cfg.Enabled,
			"signedIn":        cfg.AccessToken != "",
			"sessionExpired":  sessionExpired,
			"cached":          cachedOnly,
			"controlPlaneUrl": cfg.ControlPlaneURL,
			"email":           cfg.Email,
			"displayName":     cfg.DisplayName,
			"accountId":       cfg.AccountID,
			"deviceId":        id.ID,
			"registered":      cfg.Registered,
			"isRoot":          cfg.IsRoot,
			"endorsed":        cfg.Endorsed,
		}
		if cfg.Avatar != nil {
			out["avatar"] = cfg.Avatar
		}
		if !cfg.CreatedAt.IsZero() {
			out["createdAt"] = cfg.CreatedAt
		}
		if cache.Entitlements != nil {
			out["entitlements"] = *cache.Entitlements
		}
		if len(cache.Devices) > 0 {
			for i := range cache.Devices {
				if cache.Devices[i].SafetyCode == "" {
					cache.Devices[i].SafetyCode = cloudclient.DeviceSafetyCode(cache.Devices[i].ID, cache.Devices[i].PublicKey)
				}
			}
			out["devices"] = cache.Devices
		}
		if len(cache.Identities) > 0 {
			out["identities"] = cache.Identities
		}
		if len(cache.Sessions) > 0 {
			out["sessions"] = cache.Sessions
		}
		if cache.FreshPrimaryAuth {
			out["freshPrimaryAuth"] = true
		}
		if cache.Ephemeral {
			out["ephemeral"] = true
		}

		if !cachedOnly && cfg.Enabled && cfg.AccessToken != "" {
			if cli, err := c.mobileCloudClient(cfg); err == nil {
				var (
					wg        sync.WaitGroup
					meAcc     cloudclient.Account
					ent       cloudclient.Entitlements
					meSess    *cloudclient.MeSessionMeta
					meOK      bool
					devRes    cloudclient.DevicesResult
					devOK     bool
					ids       []cloudclient.AuthIdentity
					idsOK     bool
					sessions  []cloudclient.SessionInfo
					sessOK    bool
					authErrMu sync.Mutex
					authErr   error
				)
				noteAuthErr := func(err error) {
					if cloudclient.IsDefinitiveAuthError(err) {
						authErrMu.Lock()
						if authErr == nil {
							authErr = err
						}
						authErrMu.Unlock()
					}
				}
				if !cfg.Registered && cfg.AccountID != "" {
					nextCfg, regErr := c.ensureMobileCloudDeviceRegistered(ctx, cfg, cli)
					if regErr == nil {
						cfg = nextCfg
						out["registered"] = cfg.Registered
						out["isRoot"] = cfg.IsRoot
						out["endorsed"] = cfg.Endorsed
					} else {
						noteAuthErr(regErr)
					}
				}
				wg.Add(2)
				go func() {
					defer wg.Done()
					acc, e, sess, err := cli.MeFull(ctx)
					if err == nil {
						meAcc = acc
						ent = e
						meSess = sess
						meOK = true
					} else {
						noteAuthErr(err)
					}
				}()
				go func() {
					defer wg.Done()
					res, err := cli.ListDevices(ctx)
					if err == nil {
						devRes = res
						devOK = true
					} else {
						noteAuthErr(err)
					}
				}()
				if includeSecurity {
					wg.Add(2)
					go func() {
						defer wg.Done()
						res, err := cli.ListIdentities(ctx)
						if err == nil {
							ids = res
							idsOK = true
						} else {
							noteAuthErr(err)
						}
					}()
					go func() {
						defer wg.Done()
						res, err := cli.ListSessions(ctx)
						if err == nil {
							sessions = res
							sessOK = true
						} else {
							noteAuthErr(err)
						}
					}()
				}
				wg.Wait()

				if authErr != nil {
					cli.OnAuthExpired(authErr)
					out["sessionExpired"] = true
					out["error"] = authErr.Error()
				}
				cacheDirty := false
				if cache.AccountID == "" {
					cache.AccountID = cfg.AccountID
				}
				if meOK && cfg.AccountID != "" && meAcc.ID != "" && meAcc.ID != cfg.AccountID {
					out["error"] = "cloud session account mismatch"
					meOK = false
				}
				if meOK {
					c.cloudStateMu.Lock()
					c.cloudSessionExpired = false
					c.cloudStateMu.Unlock()
					out["sessionExpired"] = false
					out["entitlements"] = ent
					entCopy := ent
					cache.Entitlements = &entCopy
					cacheDirty = true
					if meAcc.Email != "" {
						out["email"] = meAcc.Email
					}
					out["displayName"] = meAcc.DisplayName
					if meAcc.Avatar != nil {
						out["avatar"] = meAcc.Avatar
					} else {
						delete(out, "avatar")
					}
					if !meAcc.CreatedAt.IsZero() {
						out["createdAt"] = meAcc.CreatedAt
					}
					if meSess != nil {
						out["freshPrimaryAuth"] = meSess.FreshPrimaryAuth
						out["ephemeral"] = meSess.Ephemeral
						cache.FreshPrimaryAuth = meSess.FreshPrimaryAuth
						cache.Ephemeral = meSess.Ephemeral
					}
					_, _ = c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
						if cur.AccountID != "" && meAcc.ID != "" && meAcc.ID != cur.AccountID {
							return false
						}
						changed := false
						if meAcc.Email != "" && meAcc.Email != cur.Email {
							cur.Email = meAcc.Email
							changed = true
						}
						if meAcc.DisplayName != cur.DisplayName {
							cur.DisplayName = meAcc.DisplayName
							changed = true
						}
						if !mobileAvatarEqual(meAcc.Avatar, cur.Avatar) {
							cur.Avatar = meAcc.Avatar
							changed = true
						}
						if !meAcc.CreatedAt.IsZero() && !meAcc.CreatedAt.Equal(cur.CreatedAt) {
							cur.CreatedAt = meAcc.CreatedAt
							changed = true
						}
						return changed
					})
				}
				if devOK {
					verified := cloudclient.VerifyEndorsementChain(cfg.AccountID, devRes.Devices, ed25519.PublicKey(cfg.PinnedRootPub), time.Now().UTC())
					if me, ok := verified[id.ID]; ok {
						_, _ = c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
							if cur.Registered && cur.Endorsed && cur.IsRoot == me.IsRoot {
								return false
							}
							cur.Registered = true
							cur.Endorsed = true
							cur.IsRoot = me.IsRoot
							return true
						})
						out["registered"] = true
						out["endorsed"] = true
						out["isRoot"] = me.IsRoot
					} else if cfg.Registered && len(verified) > 0 {
						_, _ = c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
							if !cur.Endorsed && !cur.IsRoot {
								return false
							}
							cur.Endorsed = false
							cur.IsRoot = false
							return true
						})
						out["endorsed"] = false
						out["isRoot"] = false
						c.purgeCloudAccountPeers(cfg.AccountID, nil, false)
					}
					views := make([]mobileCloudDeviceView, 0, len(devRes.Devices))
					for _, d := range devRes.Devices {
						_, isVer := verified[d.ID]
						views = append(views, mobileCloudDeviceView{
							Device:           d,
							VerifiedEndorsed: isVer,
							Current:          d.ID == id.ID,
							SafetyCode:       cloudclient.DeviceSafetyCode(d.ID, d.PublicKey),
						})
					}
					out["devices"] = views
					cache.Devices = views
					cacheDirty = true
				}
				if idsOK {
					out["identities"] = ids
					cache.Identities = ids
					cacheDirty = true
				}
				if sessOK {
					out["sessions"] = sessions
					cache.Sessions = sessions
					cacheDirty = true
				}
				if cacheDirty {
					c.saveMobileCloudStatusCache(cache)
				}
			}
		}
		raw, err := json.Marshal(out)
		return raw, true, err

	case method == http.MethodGet && routePath == "/native/cloud/providers":
		cfg := c.loadMobileCloudConfig()
		if cp := strings.TrimSpace(queryValues.Get("controlPlaneUrl")); cp != "" {
			cfg.ControlPlaneURL = strings.TrimRight(cp, "/")
		}
		c.cloudStateMu.RLock()
		if c.cloudProvidersCache != nil && c.cloudProvidersURL == cfg.ControlPlaneURL && time.Since(c.cloudProvidersAt) < 5*time.Minute {
			cached := *c.cloudProvidersCache
			c.cloudStateMu.RUnlock()
			raw, err := json.Marshal(cached)
			return raw, true, err
		}
		c.cloudStateMu.RUnlock()
		cli, err := c.unboundMobileCloudClient(cfg.ControlPlaneURL)
		if err != nil {
			return nil, true, err
		}
		res, err := cli.AuthProviders(ctx)
		if err != nil {
			c.cloudStateMu.RLock()
			if c.cloudProvidersCache != nil && c.cloudProvidersURL == cfg.ControlPlaneURL {
				cached := *c.cloudProvidersCache
				c.cloudStateMu.RUnlock()
				raw, mErr := json.Marshal(cached)
				return raw, true, mErr
			}
			c.cloudStateMu.RUnlock()
			return nil, true, err
		}
		c.cloudStateMu.Lock()
		cpRes := res
		c.cloudProvidersCache = &cpRes
		c.cloudProvidersURL = cfg.ControlPlaneURL
		c.cloudProvidersAt = time.Now()
		c.cloudStateMu.Unlock()
		raw, err := json.Marshal(res)
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/oauth/start":
		var in struct {
			Provider        string `json:"provider"`
			ControlPlaneURL string `json:"controlPlaneUrl,omitempty"`
			Intent          string `json:"intent,omitempty"`
			ReferralCode    string `json:"referralCode,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		provider := strings.ToLower(strings.TrimSpace(in.Provider))
		if provider == "" {
			return nil, true, errors.New("provider is required")
		}
		intent := strings.ToLower(strings.TrimSpace(in.Intent))
		if intent == "" {
			intent = "login"
		}
		if intent != "login" && intent != "link" && intent != "reauth" {
			return nil, true, errors.New("invalid OAuth intent")
		}
		cfg := c.loadMobileCloudConfig()
		var (
			cli *cloudclient.Client
			err error
		)
		if intent == "link" || intent == "reauth" {
			if cfg.AccessToken == "" || cfg.AccountID == "" {
				return nil, true, errors.New("sign in to Lever Cloud first")
			}
			cli, err = c.mobileCloudClient(cfg)
		} else {
			if strings.TrimSpace(in.ControlPlaneURL) != "" {
				cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(in.ControlPlaneURL), "/")
				_ = c.saveMobileCloudConfig(cfg)
			}
			cli, err = c.unboundMobileCloudClient(cfg.ControlPlaneURL)
		}
		if err != nil {
			return nil, true, err
		}
		verifier, challenge, err := cloudclient.NewPKCE()
		if err != nil {
			return nil, true, err
		}
		plat := c.clientPlatform()
		if plat != "ios" && plat != "android" {
			plat = "ios"
		}
		started, err := cli.OAuthStart(ctx, provider, cloudclient.OAuthStartInput{
			ClientType:    plat,
			HandoffMode:   "redirect",
			ReturnURL:     "leverdevice://oauth-callback",
			CodeChallenge: challenge,
			Intent:        intent,
			ReferralCode:  strings.TrimSpace(in.ReferralCode),
		})
		if err != nil {
			return nil, true, err
		}
		c.saveMobilePendingOAuth(mobilePendingOAuth{
			LoginID:         started.LoginID,
			Provider:        started.Provider,
			Intent:          intent,
			CodeVerifier:    verifier,
			ControlPlaneURL: cfg.ControlPlaneURL,
			ExpiresAt:       started.ExpiresAt,
		})
		raw, err := json.Marshal(map[string]any{
			"loginId":   started.LoginID,
			"provider":  started.Provider,
			"authUrl":   started.AuthURL,
			"expiresAt": started.ExpiresAt,
		})
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/oauth/exchange":
		var in struct {
			Code       string `json:"code"`
			LoginID    string `json:"loginId,omitempty"`
			DeviceName string `json:"deviceName,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		code := strings.TrimSpace(in.Code)
		if code == "" {
			return nil, true, errors.New("authorization code is required")
		}
		pending, ok := c.takeMobilePendingOAuth(strings.TrimSpace(in.LoginID))
		if !ok || pending.CodeVerifier == "" {
			return nil, true, errors.New("sign-in session expired, please try again")
		}
		cfg := c.loadMobileCloudConfig()
		if pending.ControlPlaneURL != "" {
			cfg.ControlPlaneURL = pending.ControlPlaneURL
		}
		cli, err := c.unboundMobileCloudClient(cfg.ControlPlaneURL)
		if err != nil {
			return nil, true, err
		}
		res, err := cli.OAuthExchange(ctx, code, pending.CodeVerifier)
		if err != nil {
			return nil, true, err
		}
		expectedIntent := strings.ToLower(strings.TrimSpace(pending.Intent))
		if expectedIntent == "" {
			expectedIntent = "login"
		}
		if expectedIntent == "link" || expectedIntent == "reauth" {
			if res.Intent != expectedIntent || res.Account != nil || res.Session != nil {
				return nil, true, errors.New("unexpected OAuth exchange response from server")
			}
			raw, err := json.Marshal(map[string]any{
				"ok":               true,
				"intent":           res.Intent,
				"provider":         res.Provider,
				"email":            res.Email,
				"freshPrimaryAuth": res.Intent == "reauth",
			})
			return raw, true, err
		}
		if res.Intent == "link" || res.Intent == "reauth" || res.Account == nil || res.Session == nil || res.Session.AccessToken == "" {
			return nil, true, errors.New("incomplete OAuth exchange response")
		}
		authRes := cloudclient.AuthResult{
			Account: *res.Account,
			Session: *res.Session,
		}
		if res.Entitlements != nil {
			authRes.Entitlements = *res.Entitlements
		}
		return c.completeMobileCloudSignIn(ctx, cfg, cli, in.DeviceName, authRes)

	case method == http.MethodPost && routePath == "/native/cloud/oauth/apple/native":
		var in struct {
			IDToken           string `json:"idToken"`
			AuthorizationCode string `json:"authorizationCode,omitempty"`
			RawNonce          string `json:"rawNonce"`
			ControlPlaneURL   string `json:"controlPlaneUrl,omitempty"`
			DeviceName        string `json:"deviceName,omitempty"`
			DisplayName       string `json:"displayName,omitempty"`
			Intent            string `json:"intent,omitempty"`
			ReferralCode      string `json:"referralCode,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		intent := strings.ToLower(strings.TrimSpace(in.Intent))
		if intent == "" {
			intent = "login"
		}
		if intent != "login" && intent != "link" && intent != "reauth" {
			return nil, true, errors.New("invalid OAuth intent")
		}
		cfg := c.loadMobileCloudConfig()
		var (
			cli *cloudclient.Client
			err error
		)
		if intent == "link" || intent == "reauth" {
			if cfg.AccessToken == "" || cfg.AccountID == "" {
				return nil, true, errors.New("sign in to Lever Cloud first")
			}
			cli, err = c.mobileCloudClient(cfg)
		} else {
			if strings.TrimSpace(in.ControlPlaneURL) != "" {
				cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(in.ControlPlaneURL), "/")
			}
			cli, err = c.unboundMobileCloudClient(cfg.ControlPlaneURL)
		}
		if err != nil {
			return nil, true, err
		}
		res, err := cli.OAuthAppleNative(ctx, cloudclient.AppleNativeOAuthInput{
			IDToken:           in.IDToken,
			AuthorizationCode: in.AuthorizationCode,
			RawNonce:          in.RawNonce,
			DisplayName:       strings.TrimSpace(in.DisplayName),
			Intent:            intent,
			ReferralCode:      strings.TrimSpace(in.ReferralCode),
		})
		if err != nil {
			return nil, true, err
		}
		if intent == "link" || intent == "reauth" {
			if !res.OK || res.Intent != intent || res.Account != nil || res.Session != nil {
				return nil, true, errors.New("unexpected Apple OAuth response from server")
			}
			if intent == "reauth" && !res.FreshPrimaryAuth {
				return nil, true, errors.New("Apple step-up verification did not confirm fresh primary authentication")
			}
			provider := res.Provider
			if provider == "" {
				provider = "apple"
			}
			resp := map[string]any{
				"ok":               res.OK,
				"intent":           res.Intent,
				"provider":         provider,
				"freshPrimaryAuth": res.FreshPrimaryAuth,
			}
			if res.Email != "" {
				resp["email"] = res.Email
			}
			raw, err := json.Marshal(resp)
			return raw, true, err
		}
		if res.Intent == "link" || res.Intent == "reauth" || res.Account == nil || res.Session == nil || res.Session.AccessToken == "" {
			return nil, true, errors.New("incomplete Apple OAuth sign-in response")
		}
		authRes := cloudclient.AuthResult{
			Account: *res.Account,
			Session: *res.Session,
		}
		if res.Entitlements != nil {
			authRes.Entitlements = *res.Entitlements
		}
		return c.completeMobileCloudSignIn(ctx, cfg, cli, in.DeviceName, authRes)

	case method == http.MethodGet && routePath == "/native/cloud/identities":
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		ids, err := cli.ListIdentities(ctx)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"identities": ids})
		return raw, true, err

	case method == http.MethodDelete && strings.HasPrefix(routePath, "/native/cloud/identities/"):
		provider := strings.TrimSpace(strings.TrimPrefix(routePath, "/native/cloud/identities/"))
		if provider == "" {
			return nil, true, errors.New("provider is required")
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.UnlinkIdentity(ctx, provider); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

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
		cli, err := c.unboundMobileCloudClient(cfg.ControlPlaneURL)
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
			ReferralCode    string `json:"referralCode,omitempty"`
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
		cli, err := c.unboundMobileCloudClient(cfg.ControlPlaneURL)
		if err != nil {
			return nil, true, err
		}
		authRes, err := cli.EmailVerifyWithReferral(ctx, strings.TrimSpace(in.Email), strings.TrimSpace(in.Code), strings.TrimSpace(in.ReferralCode))
		if err != nil {
			return nil, true, err
		}
		return c.completeMobileCloudSignIn(ctx, cfg, cli, in.DeviceName, authRes)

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
			Persistent     bool   `json:"persistent,omitempty"`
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
		if cloudclient.IsWebPlatform(target.Platform) {
			if in.Persistent {
				exp = 0
			} else if exp <= time.Now().UTC().Unix() {
				exp = time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
			}
		}
		endorsed, err := cli.EndorseDevice(ctx, cfg.AccountID, *target, exp)
		if err != nil {
			return nil, true, err
		}
		_, _ = c.syncMobileCloudHosts(ctx)
		raw, err := json.Marshal(map[string]any{"device": endorsed, "persistent": exp == 0})
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/web-qr/approve":
		var in struct {
			QRLink     string `json:"qrLink"`
			ExpiresAt  int64  `json:"expiresAt,omitempty"`
			Persistent bool   `json:"persistent,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		req, ok := cloudclient.ParseWebQRAuthLink(in.QRLink)
		if !ok {
			return nil, true, errors.New(c.tr("无效的扫码登录二维码链接", "Invalid login QR code link"))
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" || cfg.AccountID == "" || !cfg.Endorsed {
			return nil, true, errors.New(c.tr("请先在手机端登录并信任 Lever Cloud 账号", "Sign in and endorse this device on Lever Cloud first"))
		}
		if req.ControlPlaneURL != "" && cfg.ControlPlaneURL != "" && !strings.EqualFold(strings.TrimRight(req.ControlPlaneURL, "/"), strings.TrimRight(cfg.ControlPlaneURL, "/")) {
			return nil, true, errors.New(c.tr("二维码所属的 Lever Cloud 控制面与当前账号不一致", "This QR code belongs to a different Lever Cloud control plane"))
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		exp := in.ExpiresAt
		if req.IsWebEphemeral() {
			if in.Persistent {
				exp = 0
			} else if exp <= time.Now().UTC().Unix() {
				exp = time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
			}
		}
		dev, err := cli.ApproveWebQR(ctx, cfg.AccountID, req, exp)
		if err != nil {
			return nil, true, err
		}
		_, _ = c.syncMobileCloudHosts(ctx)
		raw, err := json.Marshal(map[string]any{
			"ok":             true,
			"device":         dev,
			"isWebEphemeral": req.IsWebEphemeral(),
			"persistent":     exp == 0,
		})
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/invite/start":
		var in struct {
			DeviceName string `json:"deviceName,omitempty"`
		}
		if strings.TrimSpace(body) != "" {
			_ = json.Unmarshal([]byte(body), &in)
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" || cfg.AccountID == "" || !cfg.Endorsed {
			return nil, true, errors.New(c.tr("请先在手机端登录并信任 Lever Cloud 账号", "Sign in and endorse this device on Lever Cloud first"))
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		qrSecret, err := cloudclient.GenerateInviteSecret()
		if err != nil {
			return nil, true, err
		}
		_, serverSecretHash, macKey := cloudclient.DeriveInviteKeys(qrSecret)
		inviterName := strings.TrimSpace(in.DeviceName)
		if inviterName == "" {
			inviterName = c.clientDefaultName()
		}
		if inviterName == "" {
			inviterName = "Lever Mobile"
		}
		inviteID, expiresAt, err := cli.CreateDeviceInvite(ctx, serverSecretHash, inviterName)
		if err != nil {
			return nil, true, err
		}
		c.oauthMu.Lock()
		if c.activeCloudInvites == nil {
			c.activeCloudInvites = map[string]mobileActiveCloudInvite{}
		}
		now := time.Now().UTC()
		for k, v := range c.activeCloudInvites {
			if now.After(v.ExpiresAt) {
				delete(c.activeCloudInvites, k)
			}
		}
		c.activeCloudInvites[inviteID] = mobileActiveCloudInvite{
			InviteID:  inviteID,
			MACKey:    macKey,
			ExpiresAt: expiresAt,
		}
		c.oauthMu.Unlock()
		qrLink := cloudclient.BuildDeviceInviteLink(cfg.ControlPlaneURL, inviteID, qrSecret, cfg.PinnedRootPub, inviterName)
		raw, err := json.Marshal(map[string]any{
			"inviteId":  inviteID,
			"expiresAt": expiresAt,
			"qrLink":    qrLink,
		})
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/invite/poll":
		var in struct {
			InviteID string `json:"inviteId"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		inviteID := strings.TrimSpace(in.InviteID)
		if inviteID == "" {
			return nil, true, errors.New("inviteId is required")
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" || cfg.AccountID == "" || !cfg.Endorsed {
			return nil, true, errors.New(c.tr("请先在手机端登录并信任 Lever Cloud 账号", "Sign in and endorse this device on Lever Cloud first"))
		}
		c.oauthMu.Lock()
		active, ok := c.activeCloudInvites[inviteID]
		c.oauthMu.Unlock()
		if !ok {
			return json.RawMessage(`{"status":"expired"}`), true, nil
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		st, err := cli.GetDeviceInvite(ctx, inviteID)
		if err != nil {
			return nil, true, err
		}
		switch st.Status {
		case "pending":
			raw, err := json.Marshal(map[string]any{"status": "pending", "expiresAt": st.ExpiresAt})
			return raw, true, err
		case "claimed":
			if st.Joiner == nil {
				raw, err := json.Marshal(map[string]any{"status": "pending", "expiresAt": st.ExpiresAt})
				return raw, true, err
			}
			if !cloudclient.VerifyDeviceInviteMAC(
				active.MACKey,
				inviteID,
				st.Joiner.DeviceID,
				ed25519.PublicKey(st.Joiner.PublicKey),
				st.Joiner.Platform,
				st.Joiner.Role,
				st.Joiner.ClaimMAC,
			) {
				c.oauthMu.Lock()
				delete(c.activeCloudInvites, inviteID)
				c.oauthMu.Unlock()
				_ = cli.CancelDeviceInvite(ctx, inviteID)
				return nil, true, errors.New(c.tr("二维码安全校验失败，请重新生成", "QR code security verification failed; please regenerate"))
			}
			dev, err := cli.ApproveDeviceInvite(ctx, cfg.AccountID, inviteID, *st.Joiner)
			if err != nil {
				return nil, true, err
			}
			c.oauthMu.Lock()
			delete(c.activeCloudInvites, inviteID)
			c.oauthMu.Unlock()
			_, _ = c.syncMobileCloudHosts(ctx)
			raw, err := json.Marshal(map[string]any{"status": "approved", "device": dev})
			return raw, true, err
		default:
			c.oauthMu.Lock()
			delete(c.activeCloudInvites, inviteID)
			c.oauthMu.Unlock()
			raw, err := json.Marshal(map[string]any{"status": st.Status})
			return raw, true, err
		}

	case method == http.MethodPost && path == "/native/cloud/invite/cancel":
		var in struct {
			InviteID string `json:"inviteId"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		inviteID := strings.TrimSpace(in.InviteID)
		if inviteID != "" {
			c.oauthMu.Lock()
			delete(c.activeCloudInvites, inviteID)
			c.oauthMu.Unlock()
			cfg := c.loadMobileCloudConfig()
			if cfg.AccessToken != "" {
				if cli, err := c.mobileCloudClient(cfg); err == nil {
					_ = cli.CancelDeviceInvite(ctx, inviteID)
				}
			}
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPost && path == "/native/cloud/invite/join":
		var in struct {
			QRLink     string `json:"qrLink"`
			DeviceName string `json:"deviceName,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		out, err := c.joinMobileCloudInvite(ctx, in.QRLink, in.DeviceName)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(out)
		return raw, true, err

	case method == http.MethodPatch && strings.HasPrefix(path, "/native/cloud/devices/"):
		targetID := strings.TrimSpace(strings.TrimPrefix(path, "/native/cloud/devices/"))
		if targetID == "" {
			return nil, true, errors.New("deviceId is required")
		}
		var in struct {
			Name     *string `json:"name,omitempty"`
			Draining *bool   `json:"draining,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		dev, err := cli.UpdateDevice(ctx, targetID, in.Name, in.Draining)
		if err != nil {
			return nil, true, err
		}
		_, _ = c.syncMobileCloudHosts(ctx)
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
		// Forget local direct peer record under accountMu if this was one of our paired hosts.
		c.accountMu.Lock()
		if accounts, aerr := c.accounts(); aerr == nil {
			if peer, ok := accounts.DirectPeer(targetID); ok {
				_, _ = c.forget(peer)
			}
		}
		c.accountMu.Unlock()
		c.emit("refresh", "")
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPost && (path == "/native/cloud/reset-root" || path == "/native/cloud/recover-root"):
		var in struct {
			DeviceName string `json:"deviceName,omitempty"`
		}
		if strings.TrimSpace(body) != "" {
			_ = json.Unmarshal([]byte(body), &in)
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
		reg, err := cli.ResetRoot(ctx, cfg.AccountID, name, plat, "controller", "")
		if err != nil {
			return nil, true, err
		}
		c.purgeCloudAccountPeers(cfg.AccountID, nil, false)
		if _, err := c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
			cur.Registered = true
			cur.IsRoot = true
			cur.Endorsed = true
			cur.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
			return true
		}); err != nil {
			return nil, true, err
		}
		_, _ = c.syncMobileCloudHosts(ctx)
		raw, err := json.Marshal(reg)
		return raw, true, err

	case method == http.MethodPost && path == "/native/cloud/logout":
		cfg := c.loadMobileCloudConfig()
		oldAccountID := cfg.AccountID
		if cfg.AccessToken != "" {
			if cli, err := c.mobileCloudClient(cfg); err == nil {
				_ = cli.DeletePushEndpoint(ctx)
				_ = cli.DeleteLiveActivityStart(ctx)
				_ = cli.Logout(ctx)
			}
		}
		_ = c.saveMobileCloudConfig(mobileCloudConfig{ControlPlaneURL: cfg.ControlPlaneURL})
		c.purgeCloudAccountPeers(oldAccountID, nil, true)
		c.lan.ClearDiscoveryBackoff()
		c.directory.Clear()
		c.emit("refresh", "")
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodDelete && path == "/native/cloud/account":
		cfg := c.loadMobileCloudConfig()
		oldAccountID := cfg.AccountID
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.DeleteAccount(ctx); err != nil {
			return nil, true, err
		}
		_ = c.saveMobileCloudConfig(mobileCloudConfig{ControlPlaneURL: cfg.ControlPlaneURL})
		c.purgeCloudAccountPeers(oldAccountID, nil, true)
		c.lan.ClearDiscoveryBackoff()
		c.directory.Clear()
		c.emit("refresh", "")
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPatch && routePath == "/native/cloud/profile":
		var in struct {
			DisplayName *string                    `json:"displayName,omitempty"`
			AvatarSet   bool                       `json:"avatarSet,omitempty"`
			Avatar      *cloudclient.AccountAvatar `json:"avatar,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		avatarSet := in.AvatarSet || in.Avatar != nil
		if in.DisplayName == nil && !avatarSet {
			return nil, true, errors.New("displayName or avatar is required")
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		updated, err := cli.UpdateProfile(ctx, in.DisplayName, avatarSet, in.Avatar)
		if err != nil {
			return nil, true, err
		}
		c.cloudCfgMu.Lock()
		cur := c.loadMobileCloudConfigLocked()
		cur.DisplayName = updated.DisplayName
		cur.Avatar = updated.Avatar
		if updated.Email != "" {
			cur.Email = updated.Email
		}
		_ = c.saveMobileCloudConfigLocked(cur)
		c.cloudCfgMu.Unlock()
		c.emit("refresh", "")
		raw, err := json.Marshal(map[string]any{"ok": true, "account": updated})
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/email/change/start":
		var in struct {
			Email string `json:"email"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		cid, exp, err := cli.StartEmailChange(ctx, strings.TrimSpace(in.Email))
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"challengeId": cid, "expiresIn": exp})
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/email/change/confirm":
		var in struct {
			Email string `json:"email"`
			Code  string `json:"code"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		updated, err := cli.ConfirmEmailChange(ctx, strings.TrimSpace(in.Email), strings.TrimSpace(in.Code))
		if err != nil {
			return nil, true, err
		}
		c.cloudCfgMu.Lock()
		cur := c.loadMobileCloudConfigLocked()
		if updated.Email != "" {
			cur.Email = updated.Email
		}
		cur.DisplayName = updated.DisplayName
		cur.Avatar = updated.Avatar
		_ = c.saveMobileCloudConfigLocked(cur)
		c.cloudCfgMu.Unlock()
		c.emit("refresh", "")
		raw, err := json.Marshal(map[string]any{"ok": true, "account": updated})
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/reauth/email/start":
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		cid, email, exp, err := cli.ReauthEmailStart(ctx)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"challengeId": cid, "email": email, "expiresIn": exp})
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/reauth/email/verify":
		var in struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.ReauthEmailVerify(ctx, strings.TrimSpace(in.Code)); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true,"freshPrimaryAuth":true}`), true, nil

	case method == http.MethodGet && routePath == "/native/cloud/sessions":
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		sessions, err := cli.ListSessions(ctx)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"sessions": sessions})
		return raw, true, err

	case method == http.MethodDelete && strings.HasPrefix(routePath, "/native/cloud/sessions/"):
		sid := strings.TrimSpace(strings.TrimPrefix(routePath, "/native/cloud/sessions/"))
		if sid == "" {
			return nil, true, errors.New("sessionId is required")
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		if err := cli.RevokeSession(ctx, sid); err != nil {
			return nil, true, err
		}
		return json.RawMessage(`{"ok":true}`), true, nil

	case method == http.MethodPost && routePath == "/native/cloud/sessions/revoke-others":
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		revoked, err := cli.RevokeOtherSessions(ctx)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"ok": true, "revoked": revoked})
		return raw, true, err

	case method == http.MethodGet && routePath == "/native/cloud/referrals":
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		summary, err := cli.GetReferrals(ctx)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(summary)
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/referrals/claim":
		var in struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		res, err := cli.ClaimReferral(ctx, strings.TrimSpace(in.Code))
		if err != nil {
			return nil, true, err
		}
		if res.Entitlements != nil {
			cache := c.loadMobileCloudStatusCache(cfg.AccountID)
			entCopy := *res.Entitlements
			cache.Entitlements = &entCopy
			c.saveMobileCloudStatusCache(cache)
		}
		raw, err := json.Marshal(res)
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/billing/checkout":
		var in struct {
			Plan       string `json:"plan"`
			SuccessURL string `json:"successUrl,omitempty"`
			CancelURL  string `json:"cancelUrl,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, true, err
		}
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		u, err := cli.CreateCheckout(ctx, strings.TrimSpace(in.Plan), strings.TrimSpace(in.SuccessURL), strings.TrimSpace(in.CancelURL))
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"url": u})
		return raw, true, err

	case method == http.MethodPost && routePath == "/native/cloud/billing/portal":
		var in struct {
			ReturnURL string `json:"returnUrl,omitempty"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		cfg := c.loadMobileCloudConfig()
		if cfg.AccessToken == "" {
			return nil, true, errors.New("sign in to Lever Cloud first")
		}
		cli, err := c.mobileCloudClient(cfg)
		if err != nil {
			return nil, true, err
		}
		u, err := cli.CreateBillingPortal(ctx, strings.TrimSpace(in.ReturnURL))
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(map[string]any{"url": u})
		return raw, true, err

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

func (c *core) saveMobilePendingOAuth(p mobilePendingOAuth) {
	c.oauthMu.Lock()
	if c.pendingOAuth == nil {
		c.pendingOAuth = map[string]mobilePendingOAuth{}
	}
	c.pendingOAuth[p.LoginID] = p
	c.pendingOAuth["__latest__"] = p
	c.oauthMu.Unlock()
	if raw, err := json.Marshal(p); err == nil {
		_ = c.secretSet(mobileOAuthPendingKey, raw)
	}
}

func (c *core) takeMobilePendingOAuth(loginID string) (mobilePendingOAuth, bool) {
	c.oauthMu.Lock()
	var found mobilePendingOAuth
	var ok bool
	if loginID != "" {
		found, ok = c.pendingOAuth[loginID]
	}
	if !ok {
		found, ok = c.pendingOAuth["__latest__"]
	}
	if ok {
		delete(c.pendingOAuth, found.LoginID)
		delete(c.pendingOAuth, "__latest__")
	}
	c.oauthMu.Unlock()

	if !ok {
		// Fall back to persistent keystore in case the OS recreated the mobile process while the browser was open.
		if raw, err := c.secretGet(mobileOAuthPendingKey); err == nil {
			var persisted mobilePendingOAuth
			if json.Unmarshal(raw, &persisted) == nil && persisted.CodeVerifier != "" {
				if loginID == "" || persisted.LoginID == loginID {
					found = persisted
					ok = true
				}
			}
		}
	}
	_ = c.secretDelete(mobileOAuthPendingKey)
	if !ok {
		return mobilePendingOAuth{}, false
	}
	if !found.ExpiresAt.IsZero() && time.Now().UTC().After(found.ExpiresAt.Add(2*time.Minute)) {
		return mobilePendingOAuth{}, false
	}
	return found, true
}

func (c *core) ensureMobileCloudDeviceRegistered(
	ctx context.Context,
	cfg mobileCloudConfig,
	cli *cloudclient.Client,
) (mobileCloudConfig, error) {
	if !cfg.Enabled || cfg.AccessToken == "" || cfg.Registered || cfg.AccountID == "" {
		return cfg, nil
	}
	plat := c.clientPlatform()
	if plat != "ios" && plat != "android" {
		plat = "ios"
	}
	name := c.clientDefaultName()
	if name == "" {
		name = "Lever Mobile"
	}
	reg, regErr := cli.RegisterDevice(ctx, cfg.AccountID, name, plat, "controller", "")
	if regErr == nil {
		updated, err := c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
			if cur.AccessToken == "" || cur.AccountID != cfg.AccountID {
				return false
			}
			cur.Registered = true
			cur.IsRoot = reg.Device.IsRoot
			cur.Endorsed = reg.Endorsed
			if reg.Device.IsRoot && len(reg.Device.PublicKey) == ed25519.PublicKeySize {
				cur.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
			}
			return true
		})
		return updated, err
	}
	var apiErr *cloudclient.APIError
	if errors.As(regErr, &apiErr) && apiErr.Status == http.StatusConflict {
		updated, err := c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
			if cur.AccessToken == "" || cur.AccountID != cfg.AccountID || cur.Registered {
				return false
			}
			cur.Registered = true
			return true
		})
		return updated, err
	}
	if cloudclient.IsDefinitiveAuthError(regErr) {
		cli.OnAuthExpired(regErr)
	}
	return cfg, regErr
}

func (c *core) completeMobileCloudSignIn(
	ctx context.Context,
	cfg mobileCloudConfig,
	cli *cloudclient.Client,
	deviceName string,
	authRes cloudclient.AuthResult,
) (json.RawMessage, bool, error) {
	prevAccountID := cfg.AccountID
	if prevAccountID != authRes.Account.ID {
		cfg.Registered = false
		cfg.IsRoot = false
		cfg.Endorsed = false
		cfg.PinnedRootPub = nil
	}
	cfg.Enabled = true
	cfg.Email = authRes.Account.Email
	cfg.DisplayName = authRes.Account.DisplayName
	cfg.Avatar = authRes.Account.Avatar
	cfg.CreatedAt = authRes.Account.CreatedAt
	cfg.AccountID = authRes.Account.ID
	cfg.AccessToken = authRes.Session.AccessToken
	cfg.RefreshToken = authRes.Session.RefreshToken
	cfg.AccessExpiresAt = authRes.Session.AccessExpiresAt
	cfg.RefreshExpiresAt = authRes.Session.RefreshExpiresAt

	// Always perform device registration with a fresh unbound client so any
	// live cached c.cloudCli singleton is never mutated before saveMobileCloudConfig commits.
	regCli, err := c.unboundMobileCloudClient(cfg.ControlPlaneURL)
	if err != nil {
		return nil, true, err
	}
	if cli != nil && cli.HTTPClient != nil {
		regCli.HTTPClient = cli.HTTPClient
	}
	regCli.SetTokensWithExpiry(cfg.AccessToken, cfg.RefreshToken, cfg.AccessExpiresAt)

	c.cbMu.RLock()
	plat, defName := c.platformName, c.defaultName
	c.cbMu.RUnlock()
	if plat == "" {
		plat = "ios"
	}
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name = defName
	}
	if name == "" {
		name = "Lever Mobile"
	}
	reg, regErr := regCli.RegisterDevice(ctx, cfg.AccountID, name, plat, "controller", "")
	if regErr == nil {
		cfg.Registered = true
		cfg.IsRoot = reg.Device.IsRoot
		cfg.Endorsed = reg.Endorsed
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
	if prevAccountID != "" && prevAccountID != authRes.Account.ID {
		c.purgeCloudAccountPeers(prevAccountID, nil, false)
	}
	synced, _ := c.syncMobileCloudHosts(ctx)
	cfg = c.loadMobileCloudConfig()
	out := map[string]any{
		"account":      authRes.Account,
		"entitlements": authRes.Entitlements,
		"registered":   cfg.Registered,
		"isRoot":       cfg.IsRoot,
		"endorsed":     cfg.Endorsed,
		"syncedHosts":  synced,
	}
	raw, err := json.Marshal(out)
	return raw, true, err
}

type mobileActiveCloudInvite struct {
	InviteID  string
	MACKey    []byte
	ExpiresAt time.Time
}

func (c *core) joinMobileCloudInvite(ctx context.Context, qrLink, deviceName string) (map[string]any, error) {
	inv, ok := cloudclient.ParseDeviceInviteLink(qrLink)
	if !ok {
		return nil, errors.New(c.tr("无效的设备邀请二维码链接", "Invalid device invite QR code link"))
	}
	cfg := c.loadMobileCloudConfig()
	if strings.TrimSpace(cfg.AccessToken) != "" {
		return nil, errors.New(c.tr(
			"当前已登录 Lever Cloud 账号，请先退出当前账号后再使用邀请二维码加入",
			"Already signed in to a Lever Cloud account. Sign out first before joining with an invite QR code.",
		))
	}
	if inv.ControlPlaneURL != "" {
		cfg.ControlPlaneURL = inv.ControlPlaneURL
	}
	cli, err := c.unboundMobileCloudClient(cfg.ControlPlaneURL)
	if err != nil {
		return nil, err
	}
	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		return nil, err
	}
	c.cbMu.RLock()
	plat, defName := c.platformName, c.defaultName
	c.cbMu.RUnlock()
	if plat != "ios" && plat != "android" {
		plat = "ios"
	}
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name = defName
	}
	if name == "" {
		name = "Lever Mobile"
	}
	pub := ed25519.PrivateKey(id.PrivateKey).Public().(ed25519.PublicKey)
	serverSecret, _, macKey := cloudclient.DeriveInviteKeys(inv.QRSecret)
	claimMAC := cloudclient.ComputeDeviceInviteMAC(macKey, inv.InviteID, id.ID, pub, plat, "controller")
	pollSecret, _, err := cli.ClaimDeviceInvite(ctx, inv.InviteID, serverSecret, name, plat, "controller", claimMAC)
	if err != nil {
		return nil, err
	}

	pollCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ticker := time.NewTicker(600 * time.Millisecond)
	defer ticker.Stop()

	for {
		polled, err := cli.PollDeviceInvite(pollCtx, inv.InviteID, pollSecret)
		if err != nil {
			return nil, err
		}
		if polled.Status == "approved" {
			if polled.Account == nil || polled.Session == nil {
				return nil, errors.New("invite approval missing account or session")
			}
			cfg.Enabled = true
			cfg.Email = polled.Account.Email
			cfg.DisplayName = polled.Account.DisplayName
			cfg.Avatar = polled.Account.Avatar
			cfg.CreatedAt = polled.Account.CreatedAt
			cfg.AccountID = polled.Account.ID
			cfg.AccessToken = polled.Session.AccessToken
			cfg.RefreshToken = polled.Session.RefreshToken
			cfg.AccessExpiresAt = polled.Session.AccessExpiresAt
			cfg.RefreshExpiresAt = polled.Session.RefreshExpiresAt
			cfg.Registered = true
			cfg.IsRoot = polled.Device != nil && polled.Device.IsRoot
			cfg.Endorsed = true
			if len(inv.RootPub) == ed25519.PublicKeySize {
				cfg.PinnedRootPub = append([]byte(nil), inv.RootPub...)
			} else {
				cfg.PinnedRootPub = nil
			}
			if err := c.saveMobileCloudConfig(cfg); err != nil {
				return nil, err
			}
			synced, _ := c.syncMobileCloudHosts(ctx)
			c.emit("refresh", "")
			out := map[string]any{
				"account":     polled.Account,
				"registered":  true,
				"isRoot":      cfg.IsRoot,
				"endorsed":    true,
				"syncedHosts": synced,
			}
			if polled.Entitlements != nil {
				out["entitlements"] = polled.Entitlements
			}
			return out, nil
		}
		if polled.Status == "expired" {
			return nil, errors.New(c.tr("邀请二维码已过期或已取消，请在原设备重新生成", "Invite QR code expired or canceled; please regenerate on the existing device"))
		}
		select {
		case <-pollCtx.Done():
			return nil, errors.New(c.tr("等待原设备签发背书超时，请保持原设备的二维码弹窗打开后重试", "Timed out waiting for endorsement; keep the QR sheet open on the existing device and retry"))
		case <-ticker.C:
		}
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
	if !cfg.Registered && cfg.AccountID != "" {
		nextCfg, regErr := c.ensureMobileCloudDeviceRegistered(ctx, cfg, cli)
		if regErr == nil {
			cfg = nextCfg
		} else if cloudclient.IsDefinitiveAuthError(regErr) {
			return 0, regErr
		}
	}
	res, err := cli.ListDevices(ctx)
	if err != nil {
		if cloudclient.IsDefinitiveAuthError(err) {
			cli.OnAuthExpired(err)
		}
		return 0, err
	}
	verified := cloudclient.VerifyEndorsementChain(cfg.AccountID, res.Devices, ed25519.PublicKey(cfg.PinnedRootPub), time.Now().UTC())
	var newRootPub []byte
	if len(cfg.PinnedRootPub) != ed25519.PublicKeySize {
		for _, d := range verified {
			if d.IsRoot && len(d.PublicKey) == ed25519.PublicKeySize {
				newRootPub = append([]byte(nil), d.PublicKey...)
				break
			}
		}
	}
	meDev, meVerifiedNow := verified[cli.DeviceID]
	cfg, _ = c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
		changed := false
		if len(cur.PinnedRootPub) != ed25519.PublicKeySize && len(newRootPub) == ed25519.PublicKeySize {
			cur.PinnedRootPub = newRootPub
			changed = true
		}
		if meVerifiedNow && (!cur.Endorsed || cur.IsRoot != meDev.IsRoot) {
			cur.Endorsed = true
			cur.IsRoot = meDev.IsRoot
			changed = true
		}
		return changed
	})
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

	c.accountMu.Lock()
	existingAccounts, existingErr := c.accounts()
	c.accountMu.Unlock()
	if existingErr != nil && !errors.Is(existingErr, errSecretNotFound) {
		return 0, existingErr
	}
	pairedPeers := make(map[string]p.ClientState)
	if existingErr == nil {
		for _, peer := range existingAccounts.DirectPeers() {
			if peer.Membership.Hub.ID != "" {
				pairedPeers[peer.Membership.Hub.ID] = peer
			}
		}
	}

	targets := make([]cloudclient.Device, 0, len(verified))
	hintUpdates := make([]cloudclient.Device, 0)
	keepHostIDs := make(map[string]bool, len(verified))
	alreadyPaired := 0
	for _, dev := range verified {
		if dev.ID == id.ID || (dev.Role != "workstation" && dev.Role != "executor") {
			continue
		}
		keepHostIDs[dev.ID] = true
		if peer, ok := pairedPeers[dev.ID]; ok && peer.DirectGrant != "" && bytes.Equal(peer.Membership.Hub.PublicKey, dev.PublicKey) {
			alreadyPaired++
			if len(dev.LANHints) > 0 && peer.Via == nil && !p.IsSSHAddr(peer.LANAddr) {
				c.lan.RememberHostAddrs(peer, dev.ID, dev.LANHints)
			}
			if !slices.Equal(peer.LANAddrs, dev.LANHints) || peer.CloudAccountID != cfg.AccountID {
				hintUpdates = append(hintUpdates, dev)
			}
			continue
		}
		targets = append(targets, dev)
	}

	pruned := false
	if cfg.Registered && len(verified) > 0 {
		if _, meVerified := verified[id.ID]; !meVerified {
			_, _ = c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
				if !cur.Endorsed && !cur.IsRoot {
					return false
				}
				cur.Endorsed = false
				cur.IsRoot = false
				return true
			})
			pruned = c.purgeCloudAccountPeers(cfg.AccountID, nil, false)
			if pruned {
				c.lan.ClearDiscoveryBackoff()
				c.restartWatchIfActive()
				c.emit("refresh", "")
			}
			return 0, nil
		}
		if cfg.AccountID != "" {
			pruned = c.purgeCloudAccountPeers(cfg.AccountID, keepHostIDs, false)
		}
	}
	if len(targets) == 0 && len(hintUpdates) == 0 {
		if pruned {
			c.lan.ClearDiscoveryBackoff()
			c.restartWatchIfActive()
			c.emit("refresh", "")
		}
		return alreadyPaired, nil
	}

	// Run zero-code handshakes concurrently (bounded) only for newly discovered
	// or un-paired hosts instead of re-handshaking already-paired hosts over Relay.
	type handshakeOutcome struct {
		dev     cloudclient.Device
		receipt p.DirectPairReceipt
		ok      bool
	}
	outcomes := make([]handshakeOutcome, len(targets))
	if len(targets) > 0 {
		const maxConcurrentHandshakes = 6
		sem := make(chan struct{}, maxConcurrentHandshakes)
		var wg sync.WaitGroup
		for i, dev := range targets {
			wg.Add(1)
			go func(idx int, dev cloudclient.Device) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				receipt, err := c.mobileCloudHandshake(ctx, cfg.AccountID, id, myName, dev)
				if err != nil {
					return
				}
				outcomes[idx] = handshakeOutcome{dev: dev, receipt: receipt, ok: true}
			}(i, dev)
		}
		wg.Wait()
	}

	newlySynced := 0
	hintsChanged := false
	c.accountMu.Lock()
	accounts, accErr := c.accounts()
	if accErr != nil {
		if !errors.Is(accErr, errSecretNotFound) {
			c.accountMu.Unlock()
			return 0, accErr
		}
		accounts = multinode.Accounts{}
	}
	for _, dev := range hintUpdates {
		for _, peer := range accounts.DirectPeers() {
			if peer.Membership.Hub.ID == dev.ID && bytes.Equal(peer.Membership.Hub.PublicKey, dev.PublicKey) {
				peer.LANAddrs = dev.LANHints
				peer.CloudAccountID = cfg.AccountID
				if accounts.UpsertDirectPeer(peer) == nil {
					hintsChanged = true
				}
				break
			}
		}
	}
	for _, out := range outcomes {
		if !out.ok {
			continue
		}
		receipt := out.receipt
		dev := out.dev
		if receipt.LANAddr == "" {
			if len(dev.LANHints) > 0 {
				receipt.LANAddr = dev.LANHints[0]
			} else {
				receipt.LANAddr = p.RelayAddrPrefix + dev.ID
			}
		}
		hostName := strings.TrimSpace(dev.Name)
		if hostName == "" {
			hostName = strings.TrimSpace(receipt.Host.Name)
		}
		hostPlatform := strings.TrimSpace(dev.Platform)
		if hostPlatform == "" {
			hostPlatform = strings.TrimSpace(receipt.Host.Platform)
		}
		peerState := p.ClientState{
			Direct:         true,
			CloudAccountID: cfg.AccountID,
			Membership:     receipt.Membership,
			Key:            id.PrivateKey,
			DirectGrant:    receipt.Grant,
			LANAddr:        receipt.LANAddr,
			LANAddrs:       dev.LANHints,
			HostName:       hostName,
			HostPlatform:   hostPlatform,
		}
		if err := accounts.UpsertDirectPeer(peerState); err != nil {
			continue
		}
		newlySynced++
	}
	if newlySynced > 0 || hintsChanged {
		raw, _ := json.Marshal(accounts)
		_ = c.secretSet(accountKey, raw)
	}
	if newlySynced > 0 {
		c.clearDemoModeLocked()
	}
	c.accountMu.Unlock()
	if newlySynced > 0 {
		if pref := c.pushPreference(); pref.Token != "" {
			go func(tok string) { _ = c.registerPushToken(tok, "") }(pref.Token)
		}
	}
	if newlySynced > 0 || hintsChanged || pruned {
		c.lan.ClearDiscoveryBackoff()
		c.restartWatchIfActive()
		c.emit("refresh", "")
	}
	return alreadyPaired + newlySynced, nil
}

// purgeCloudAccountPeers removes locally paired DirectPeers managed by
// accountID that are absent from keepHostIDs (when keepHostIDs is nil, removes
// all Cloud-managed peers for accountID), tearing down active realtime,
// terminal, and port-forward sessions. Independent manually paired LAN/Relay
// peers are preserved. When resetIdentityOnEmpty is true and no paired peers
// remain afterwards, the standalone mobileIdentityKey is also deleted so
// signing into a different Cloud account starts with a fresh device identity.
func (c *core) purgeCloudAccountPeers(accountID string, keepHostIDs map[string]bool, resetIdentityOnEmpty bool) bool {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()

	accounts, err := c.accounts()
	if err != nil {
		if resetIdentityOnEmpty && errors.Is(err, errSecretNotFound) {
			_ = c.secretDelete(mobileIdentityKey)
		}
		return false
	}
	standaloneRelayEnabled := c.loadMobileRelayConfig().Enabled
	var toForget []p.ClientState
	for _, peer := range accounts.DirectPeers() {
		hostID := peer.Membership.Hub.ID
		if keepHostIDs != nil && keepHostIDs[hostID] {
			continue
		}
		managedByAccount := accountID != "" && peer.CloudAccountID == accountID
		// Also clean up legacy Cloud-synced relay peers saved before CloudAccountID
		// existed when signing out / deleting account / resetting root (keepHostIDs == nil).
		legacyCloudPeer := keepHostIDs == nil && peer.CloudAccountID == "" && !standaloneRelayEnabled && p.IsRelayAddr(peer.LANAddr)
		if managedByAccount || legacyCloudPeer {
			toForget = append(toForget, peer)
		}
	}
	removedAny := false
	for _, peer := range toForget {
		if removed, _ := c.forget(peer); removed {
			removedAny = true
		}
	}
	if resetIdentityOnEmpty {
		if _, remErr := c.accounts(); errors.Is(remErr, errSecretNotFound) {
			_ = c.secretDelete(mobileIdentityKey)
		}
	}
	return removedAny
}

func (c *core) pairDirectViaRelay(ctx context.Context, accounts *multinode.Accounts, params p.DirectPairParams, deviceName string) error {
	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		return err
	}
	priv := ed25519.PrivateKey(id.PrivateKey)
	pub := priv.Public().(ed25519.PublicKey)
	if strings.TrimSpace(deviceName) == "" {
		deviceName = c.clientDefaultName()
	}
	pi := p.PairInput{
		Code:     params.Code,
		Name:     deviceName,
		Platform: c.clientPlatform(),
		Role:     p.Controller,
		Identity: p.Identity{ID: id.ID, PublicKey: pub},
	}
	relayParams := params
	relayParams.LANAddr = "relay-peer.invalid:443"
	if relayParams.DialContext == nil {
		relayParams.DialContext = func(dCtx context.Context, _, _ string) (net.Conn, error) {
			return c.dialRelayPeer(dCtx, params.HostID, p.RelayAddrPrefix+params.HostID)
		}
	}
	_, receipt, err := p.PairDirect(ctx, relayParams, pi, priv)
	if err != nil {
		return err
	}
	if receipt.LANAddr == "" || receipt.LANAddr == "relay-peer.invalid:443" {
		receipt.LANAddr = p.RelayAddrPrefix + params.HostID
	}
	hostName := strings.TrimSpace(receipt.Host.Name)
	if hostName == "" {
		hostName = strings.TrimSpace(params.HostName)
	}
	peerState := p.ClientState{
		Direct:       true,
		Membership:   receipt.Membership,
		Key:          priv,
		DirectGrant:  receipt.Grant,
		LANAddr:      receipt.LANAddr,
		LANAddrs:     []string{receipt.LANAddr},
		HostName:     hostName,
		HostPlatform: receipt.Host.Platform,
	}
	return accounts.UpsertDirectPeer(peerState)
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
	defer tr.CloseIdleConnections()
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

func (c *core) enqueueMobileDropbox(ctx context.Context, targetHostID string, targetHostPub ed25519.PublicKey, kind, replaceSlot string, payload []byte) error {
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
	var replaceKey string
	if strings.TrimSpace(replaceSlot) != "" {
		if derived, derr := cloudclient.DeriveDropboxReplaceKey(ed25519.PrivateKey(id.PrivateKey), targetHostPub, replaceSlot); derr == nil {
			replaceKey = derived
		}
	}

	var endpoint, tlsPin, ticket string
	var cloudCli *cloudclient.Client
	usedCloud := false
	ccfg := c.loadMobileCloudConfig()
	if ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered {
		if cli, cerr := c.mobileCloudClient(ccfg); cerr == nil {
			if ct, terr := c.getOrMintMobileConnectTicket(ctx, cli, targetHostID, nil); terr == nil {
				endpoint = mobileTicketRoute(ct).endpoint
				tlsPin = ccfg.RelayTLSPin
				ticket = ct.Ticket
				cloudCli = cli
				usedCloud = true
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

	uploadTo := func(ep, pin, tok string) (int, string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(ep, "/")+"/relay/v1/dropbox/"+url.PathEscape(targetHostID), bytes.NewReader(ciphertext))
		if err != nil {
			return 0, "", err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("X-Lever-Device-ID", id.ID)
		req.Header.Set("X-Lever-Dropbox-Kind", kind)
		if replaceKey != "" {
			req.Header.Set(p.HeaderDropboxReplaceKey, replaceKey)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		httpCli := cloudclient.DefaultHTTPClient()
		if pin != "" {
			httpCli = p.PinnedClient(pin)
		}
		resp, err := httpCli.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp.StatusCode, "", nil
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return resp.StatusCode, strings.TrimSpace(string(b)), nil
	}

	status, msg, err := uploadTo(endpoint, tlsPin, ticket)
	if err == nil && usedCloud && cloudCli != nil && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		failed := failedRelayDial{ticket: ticket, auth: true}
		if fresh, fErr := c.getOrMintMobileConnectTicket(ctx, cloudCli, targetHostID, &failed); fErr == nil {
			endpoint = mobileTicketRoute(fresh).endpoint
			ticket = fresh.Ticket
			status, msg, err = uploadTo(endpoint, tlsPin, ticket)
		}
	}
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("dropbox upload HTTP %d: %s", status, msg)
	}
	return nil
}

// tryEnqueueMobileDropboxForRequest seals and uploads offline-safe writes to the
// target Host's encrypted Relay dropbox when the Host is currently offline.
// Monotonic cursor writes (/sessions/read, /sessions/cleared, /sessions/pinned)
// are always allowed; stateful MailboxAllows writes require explicit allowMailbox opt-in.
func (c *core) tryEnqueueMobileDropboxForRequest(ctx context.Context, targetHostID string, targetHostPub ed25519.PublicKey, method, routePath string, body []byte, allowMailbox bool, msgID, replaceSlot string) bool {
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

	msgID = strings.TrimSpace(msgID)
	if msgID == "" {
		msgID = uuid.NewString()
	}
	var kind string
	var envelope map[string]any
	slot := strings.TrimSpace(replaceSlot)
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
			"msgId":     msgID,
			"kind":      "cursor",
			"readMarks": in.Items,
			"ts":        time.Now().UTC().Unix(),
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
			"msgId":      msgID,
			"kind":       "cursor",
			"clearMarks": in.Items,
			"ts":         time.Now().UTC().Unix(),
		}
	case method == http.MethodPost && cleanPath == "/sessions/pinned":
		var in struct {
			Items []model.PinMark `json:"items"`
		}
		if err := json.Unmarshal(body, &in); err != nil || len(in.Items) == 0 {
			return false
		}
		kind = "cursor"
		envelope = map[string]any{
			"msgId":    msgID,
			"kind":     "cursor",
			"pinMarks": in.Items,
			"ts":       time.Now().UTC().Unix(),
		}
	case allowMailbox && p.MailboxAllows(method, cleanPath):
		kind = "mailbox"
		if slot == "" {
			slot = p.MailboxReplaceSlot(method, cleanPath, body)
		}
		envelope = map[string]any{
			"msgId":  msgID,
			"kind":   "mailbox",
			"method": method,
			"path":   routePath,
			"ts":     time.Now().UTC().Unix(),
		}
		if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 {
			envelope["body"] = json.RawMessage(trimmed)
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
	return c.enqueueMobileDropbox(dbCtx, targetHostID, targetHostPub, kind, slot, raw) == nil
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

// Pair over the new relay before replacing any persisted connection settings.
func (c *core) enrollAndPair(ctx context.Context, accounts *multinode.Accounts, link, name string, q url.Values) (*mobileRelayConfig, error) {
	params, direct, err := p.ParseDirectPairLink(link)
	if err != nil || !direct || params.HostID == "" || len(params.HostPub) != ed25519.PublicKeySize {
		return nil, errors.New("中继配对链接无效")
	}
	cfg := mobileRelayConfig{Enabled: true, Endpoint: q.Get("relay"), TLSPin: q.Get("pin")}
	if q.Has("quic") {
		cfg.QUICPort, err = strconv.Atoi(q.Get("quic"))
		if err != nil || cfg.QUICPort < 1 || cfg.QUICPort > 65535 {
			return nil, errors.New("中继端口无效")
		}
	}
	var tc *tls.Config
	if cfg.TLSPin != "" {
		if !p.ValidTLSPin(cfg.TLSPin) {
			return nil, errors.New("中继指纹无效")
		}
		tc = p.PinnedTLSConfig(cfg.TLSPin)
	}
	old := c.loadMobileRelayConfig()
	if old.Enabled && (old.Endpoint != cfg.Endpoint || old.TLSPin != cfg.TLSPin) {
		return nil, errors.New("正在使用其他独立中继。如需切换，请先在设置中关闭原中继")
	}
	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		return nil, err
	}
	cfg.Secret, err = relay.RedeemEnrollment(ctx, cfg.Endpoint, params.HostID, q.Get("enroll"), tc)
	if err != nil {
		return nil, err
	}
	params.DialContext = func(dCtx context.Context, _, _ string) (net.Conn, error) {
		return relay.DialConnect(dCtx, relay.DialOptions{Endpoint: cfg.Endpoint, QUICPort: cfg.QUICPort, Ticket: cfg.Secret, DeviceID: id.ID, TargetHostID: params.HostID, Protocol: relay.ProtocolMTLS, TLSConfig: tc})
	}
	if err = c.pairDirectViaRelay(ctx, accounts, params, name); err != nil {
		return nil, fmt.Errorf("中继配对失败，请重新生成二维码：%w", err)
	}
	return &cfg, nil
}
