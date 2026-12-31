package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"lever/internal/cloudclient"
	"lever/internal/model"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

const (
	relayConfigSettingKey = "remote_relay_config"
	cloudConfigSettingKey = "remote_cloud_config"

	defaultCloudControlPlaneURL = "https://api.lever.wang"
)

var relayLeaseRefreshCooldown = 15 * time.Second

type relayRoute struct {
	relayID        string
	endpoint       string
	quicPort       int
	customRelayURL string
}

type failedLeaseDial struct {
	ticket string
	auth   bool
}

type hostLeaseSlot struct {
	key          string
	ticket       cloudclient.HostTicket
	flight       singleflight.Group
	refreshAfter time.Time
	verifiedAt   time.Time
}

type connectLeaseSlot struct {
	ticket       cloudclient.ConnectTicket
	flight       singleflight.Group
	refreshAfter time.Time
	verifiedAt   time.Time
}

func hostLeaseKeyFor(cfg CloudConfig) string {
	return cfg.AccountID + "|" + cfg.ControlPlaneURL + "|" + cfg.PreferredRegion + "|" + cfg.CustomRelayURL
}

func hostTicketRoute(t cloudclient.HostTicket, customRelayURL string) relayRoute {
	if custom := strings.TrimRight(strings.TrimSpace(customRelayURL), "/"); custom != "" {
		return relayRoute{
			endpoint:       custom,
			quicPort:       effectiveRelayQUICPort(custom, 0),
			customRelayURL: custom,
		}
	}
	return relayRoute{
		relayID:  strings.TrimSpace(t.Relay.ID),
		endpoint: strings.TrimRight(strings.TrimSpace(t.Relay.Endpoint), "/"),
		quicPort: t.Relay.QUICPort,
	}
}

func connectTicketRoute(t cloudclient.ConnectTicket) relayRoute {
	if custom := strings.TrimRight(strings.TrimSpace(t.CustomRelayURL), "/"); custom != "" {
		return relayRoute{
			endpoint:       custom,
			quicPort:       effectiveRelayQUICPort(custom, 0),
			customRelayURL: custom,
		}
	}
	return relayRoute{
		relayID:  strings.TrimSpace(t.Relay.ID),
		endpoint: strings.TrimRight(strings.TrimSpace(t.Relay.Endpoint), "/"),
		quicPort: t.Relay.QUICPort,
	}
}

func connectLeaseStaleForDevice(ticket cloudclient.ConnectTicket, dev cloudclient.Device) bool {
	devCustom := strings.TrimRight(strings.TrimSpace(dev.CustomRelayURL), "/")
	leaseCustom := strings.TrimRight(strings.TrimSpace(ticket.CustomRelayURL), "/")
	if devCustom != leaseCustom {
		return true
	}
	if devCustom != "" {
		return false
	}
	devRelay := strings.TrimSpace(dev.RelayNodeID)
	leaseRelay := strings.TrimSpace(ticket.Relay.ID)
	return devRelay != "" && leaseRelay != "" && devRelay != leaseRelay
}

func isDefinitiveLeaseAPIError(err error) bool {
	var apiErr *cloudclient.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusPaymentRequired:
		return true
	default:
		return false
	}
}

// RelayConfig persists standalone zero-knowledge lever-relay settings.
type RelayConfig struct {
	Enabled   bool   `json:"enabled"`
	Endpoint  string `json:"endpoint"`
	QUICPort  int    `json:"quicPort,omitempty"`
	Secret    string `json:"secret,omitempty"`
	HasSecret bool   `json:"hasSecret,omitempty"`
	TLSPin    string `json:"tlsPin,omitempty"`
}

// RelayStatus reports runtime state of the standalone relay connection.
type RelayStatus struct {
	Enabled   bool   `json:"enabled"`
	Endpoint  string `json:"endpoint,omitempty"`
	QUICPort  int    `json:"quicPort,omitempty"`
	TLSPin    string `json:"tlsPin,omitempty"`
	HasSecret bool   `json:"hasSecret"`
	Online    bool   `json:"online"`
	Transport string `json:"transport,omitempty"`
	Error     string `json:"error,omitempty"`
	DeviceID  string `json:"deviceId"`
}

// CloudConfig persists Lever Cloud account, session, and cryptographic root pin.
type CloudConfig struct {
	Enabled          bool                       `json:"enabled"`
	ControlPlaneURL  string                     `json:"controlPlaneUrl"`
	Email            string                     `json:"email,omitempty"`
	DisplayName      string                     `json:"displayName,omitempty"`
	Avatar           *cloudclient.AccountAvatar `json:"avatar,omitempty"`
	CreatedAt        time.Time                  `json:"createdAt,omitempty"`
	AccountID        string                     `json:"accountId,omitempty"`
	HasSession       bool                       `json:"hasSession,omitempty"`
	AccessToken      string                     `json:"accessToken,omitempty"`
	RefreshToken     string                     `json:"refreshToken,omitempty"`
	AccessExpiresAt  time.Time                  `json:"accessExpiresAt,omitempty"`
	RefreshExpiresAt time.Time                  `json:"refreshExpiresAt,omitempty"`
	Registered       bool                       `json:"registered"`
	IsRoot           bool                       `json:"isRoot"`
	Endorsed         bool                       `json:"endorsed"`
	PinnedRootPub    []byte                     `json:"pinnedRootPub,omitempty"`
	PreferredRegion  string                     `json:"preferredRegion,omitempty"`
	CustomRelayURL   string                     `json:"customRelayUrl,omitempty"`
	RelayTLSPin      string                     `json:"relayTlsPin,omitempty"`
	PolicyVersion    int64                      `json:"policyVersion,omitempty"`
}

// CloudStatus reports live Lever Cloud state to Settings UI and CLI.
type CloudStatus struct {
	Enabled          bool                       `json:"enabled"`
	SignedIn         bool                       `json:"signedIn"`
	ControlPlaneURL  string                     `json:"controlPlaneUrl"`
	Email            string                     `json:"email,omitempty"`
	DisplayName      string                     `json:"displayName,omitempty"`
	Avatar           *cloudclient.AccountAvatar `json:"avatar,omitempty"`
	CreatedAt        *time.Time                 `json:"createdAt,omitempty"`
	AccountID        string                     `json:"accountId,omitempty"`
	DeviceID         string                     `json:"deviceId"`
	Registered       bool                       `json:"registered"`
	IsRoot           bool                       `json:"isRoot"`
	Endorsed         bool                       `json:"endorsed"`
	Online           bool                       `json:"online"`
	Transport        string                     `json:"transport,omitempty"`
	RelayID          string                     `json:"relayId,omitempty"`
	RelayEndpoint    string                     `json:"relayEndpoint,omitempty"`
	PreferredRegion  string                     `json:"preferredRegion,omitempty"`
	CustomRelayURL   string                     `json:"customRelayUrl,omitempty"`
	RelayTLSPin      string                     `json:"relayTlsPin,omitempty"`
	Error            string                     `json:"error,omitempty"`
	SessionExpired   bool                       `json:"sessionExpired,omitempty"`
	Cached           bool                       `json:"cached,omitempty"`
	PolicyVersion    int64                      `json:"policyVersion,omitempty"`
	FreshPrimaryAuth bool                       `json:"freshPrimaryAuth"`
	Ephemeral        bool                       `json:"ephemeral,omitempty"`
	Entitlements     *cloudclient.Entitlements  `json:"entitlements,omitempty"`
	Devices          []CloudDeviceView          `json:"devices,omitempty"`
	Identities       []cloudclient.AuthIdentity `json:"identities,omitempty"`
	Sessions         []cloudclient.SessionInfo  `json:"sessions,omitempty"`
}

// CloudDeviceView augments a cloud device record with local endorsement verification.
type CloudDeviceView struct {
	cloudclient.Device
	VerifiedEndorsed bool   `json:"verifiedEndorsed"`
	Current          bool   `json:"current"`
	SafetyCode       string `json:"safetyCode,omitempty"`
}

// CloudHandshakeInput is sent over TLS 1.3 (pinned to Host's Ed25519 cert) by a
// Cloud-endorsed controller to obtain a standard revocable DirectPairReceipt
// without requiring a one-time pairing code.
type CloudHandshakeInput struct {
	AccountID string `json:"accountId"`
	DeviceID  string `json:"deviceId"`
	Name      string `json:"name"`
	PublicKey []byte `json:"publicKey"`
	Timestamp int64  `json:"timestamp"`
	Signature []byte `json:"signature"`
}

func cloudHandshakeMessage(accountID, hostID, deviceID string, pub ed25519.PublicKey, ts int64) []byte {
	return []byte(strings.Join([]string{
		"lever-cloud-handshake-v1",
		accountID,
		hostID,
		deviceID,
		base64.RawURLEncoding.EncodeToString(pub),
		strconv.FormatInt(ts, 10),
	}, "\n"))
}

// DropboxEnvelope is the plaintext structure sealed end-to-end with
// cloudclient.SealDropboxPayload before uploading to /relay/v1/dropbox.
type DropboxEnvelope struct {
	MessageID     string               `json:"msgId,omitempty"`
	Kind          string               `json:"kind"` // "mailbox" | "cursor"
	Method        string               `json:"method,omitempty"`
	Path          string               `json:"path,omitempty"`
	Body          json.RawMessage      `json:"body,omitempty"`
	ReadMarks     []p.ReadMark         `json:"readMarks,omitempty"`
	ClearMarks    []p.ClearMark        `json:"clearMarks,omitempty"`
	PinMarks      []model.PinMark      `json:"pinMarks,omitempty"`
	SyncMutations []model.SyncMutation `json:"syncMutations,omitempty"`
	Timestamp     int64                `json:"ts"`
}

type dropboxDrainTarget struct {
	ctx      context.Context
	endpoint string
	tlsPin   string
	deviceID string
	ticketFn func(context.Context) (string, error)
}

const maxDropboxRetries = 5

const (
	dropboxMaxPastAge    = 8 * 24 * time.Hour // 7d dropbox TTL + 1d clock skew margin
	dropboxMaxFutureSkew = 10 * time.Minute
)

func dropboxDedupID(senderDeviceID string, env DropboxEnvelope, ciphertext []byte) string {
	sender := strings.TrimSpace(senderDeviceID)
	prefix := "dropbox"
	if env.Kind == "cursor" {
		prefix = "dropbox-cursor"
	}
	if id := strings.TrimSpace(env.MessageID); id != "" {
		boundedID := id
		if len(boundedID) > 128 {
			sum := sha256.Sum256([]byte(boundedID))
			boundedID = hex.EncodeToString(sum[:])
		}
		return prefix + ":" + sender + ":" + boundedID
	}
	sum := sha256.Sum256(ciphertext)
	return prefix + "-sha256:" + sender + ":" + hex.EncodeToString(sum[:])
}

type relayCloudManager struct {
	host           *Host
	wakeCh         chan struct{}
	reconnectCh    chan struct{}
	presencePushCh chan struct{}
	httpClient     *http.Client

	cloudCfgMu        sync.Mutex
	cloudCfgCached    bool
	cloudCfgRaw       string
	cloudCfgVal       CloudConfig
	relayCfgMu        sync.RWMutex
	relayCfgCached    bool
	relayCfgRaw       string
	relayCfgVal       RelayConfig
	cloudCliMu        sync.Mutex
	cloudCli          *cloudclient.Client
	cloudCliBase      string
	cloudCliDevID     string
	cloudCliAccountID string

	activeConnMu           sync.Mutex
	activeCloudCancel      context.CancelFunc
	activeStandaloneCancel context.CancelFunc
	lastNetReconnectAt     time.Time

	leaseMu       sync.Mutex
	hostLease     *hostLeaseSlot
	connectLeases map[string]*connectLeaseSlot

	dropboxMu        sync.Mutex
	dropboxExecMu    sync.Mutex
	dropboxRunning   bool
	dropboxDirty     bool
	dropboxRetry     *time.Timer
	dropboxRetryStep int
	dropboxTargets   map[string]*dropboxDrainTarget

	mu               sync.RWMutex
	standaloneOnline bool
	standaloneTrans  string
	standaloneErr    string

	cloudOnline          bool
	cloudSessionExpired  bool
	cloudDraining        bool
	cloudDeviceName      string
	cloudTrans           string
	cloudRelayID         string
	cloudRelayEndpoint   string
	cloudErr             string
	verifiedDevices      map[string]cloudclient.Device
	cloudHostIDs         map[string]bool
	lastEntitlements     *cloudclient.Entitlements
	lastDevices          []CloudDeviceView
	lastDevicesDigest    string
	lastIdentities       []cloudclient.AuthIdentity
	lastSessions         []cloudclient.SessionInfo
	lastFreshPrimaryAuth bool
	lastEphemeral        bool
	lastProviders        *cloudclient.AuthProvidersResult
	lastProvidersURL     string
	lastProvidersAt      time.Time
	activeInvites        map[string]activeCloudInvite
}

type activeCloudInvite struct {
	InviteID  string
	MACKey    []byte
	ExpiresAt time.Time
}

// cloudTunnelSpec captures only the CloudConfig fields that change the
// host<->relay tunnel topology. Volatile fields like rotated access/refresh
// tokens, policyVersion, or endorsement flags must never tear down an active tunnel.
type cloudTunnelSpec struct {
	Enabled         bool
	SignedIn        bool
	Registered      bool
	ControlPlaneURL string
	AccountID       string
	PreferredRegion string
	CustomRelayURL  string
	RelayTLSPin     string
}

func tunnelSpecForCloud(cfg CloudConfig) cloudTunnelSpec {
	return cloudTunnelSpec{
		Enabled:         cfg.Enabled,
		SignedIn:        cfg.AccessToken != "",
		Registered:      cfg.Registered,
		ControlPlaneURL: cfg.ControlPlaneURL,
		AccountID:       cfg.AccountID,
		PreferredRegion: cfg.PreferredRegion,
		CustomRelayURL:  cfg.CustomRelayURL,
		RelayTLSPin:     cfg.RelayTLSPin,
	}
}

func newRelayCloudManager(h *Host) *relayCloudManager {
	return &relayCloudManager{
		host:            h,
		wakeCh:          make(chan struct{}, 1),
		reconnectCh:     make(chan struct{}, 1),
		presencePushCh:  make(chan struct{}, 1),
		httpClient:      cloudclient.DefaultHTTPClient(),
		connectLeases:   map[string]*connectLeaseSlot{},
		verifiedDevices: map[string]cloudclient.Device{},
		cloudHostIDs:    map[string]bool{},
		activeInvites:   map[string]activeCloudInvite{},
	}
}

func (m *relayCloudManager) wake() {
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

func (m *relayCloudManager) pushPresenceNow() {
	select {
	case m.presencePushCh <- struct{}{}:
	default:
	}
}

// ForceReconnect immediately aborts any stuck tunnel, clears cached transport
// hints/leases as needed, interrupts reconnect backoff, and wakes both loops.
func (m *relayCloudManager) ForceReconnect() {
	m.resetLeaseRefreshCooldowns()
	relay.ResetTransportHints()
	cloudclient.ResetIdleConnections()
	m.host.lanClient.ResetIdle()
	m.activeConnMu.Lock()
	cCancel := m.activeCloudCancel
	sCancel := m.activeStandaloneCancel
	m.activeConnMu.Unlock()
	if cCancel != nil {
		cCancel()
	}
	if sCancel != nil {
		sCancel()
	}
	select {
	case m.reconnectCh <- struct{}{}:
	default:
	}
	m.wake()
}

// OnNetworkChanged responds to local Wi-Fi / IP transitions by clearing QUIC
// hints, recycling stale control-plane sockets, pushing updated LAN hints, and
// proactively re-establishing tunnels (debounced) so half-open sockets after an
// interface handoff recover in ~1-2s instead of waiting 30-55s for idle timeout.
func (m *relayCloudManager) OnNetworkChanged() {
	m.resetLeaseRefreshCooldowns()
	cloudclient.ResetIdleConnections()
	m.pushPresenceNow()
	m.activeConnMu.Lock()
	recentlyReconnected := !m.lastNetReconnectAt.IsZero() && time.Since(m.lastNetReconnectAt) < 2*time.Second
	if !recentlyReconnected {
		m.lastNetReconnectAt = time.Now()
	}
	m.activeConnMu.Unlock()
	if !recentlyReconnected {
		m.ForceReconnect()
		return
	}
	m.mu.RLock()
	online := m.cloudOnline || m.standaloneOnline
	m.mu.RUnlock()
	if !online {
		select {
		case m.reconnectCh <- struct{}{}:
		default:
		}
		m.wake()
	}
}

// HandleSystemResume is invoked when the host OS wakes from sleep (e.g. macOS
// lid open). Half-open TCP/QUIC sockets are proactively recycled and peer
// watchers are woken immediately so recovery takes 1-2s instead of 30-60s.
func (h *Host) HandleSystemResume() {
	relay.ResetTransportHints()
	h.lanClient.NetworkChanged()
	h.lanClient.ResetIdle()
	if h.relayCloud != nil {
		h.relayCloud.ForceReconnect()
	}
	h.nodesMu.RLock()
	nodes := make([]*connectedNode, 0, len(h.nodes))
	for _, n := range h.nodes {
		nodes = append(nodes, n)
	}
	h.nodesMu.RUnlock()
	for _, n := range nodes {
		n.wakeWatch()
	}
	h.reload()
}

func (m *relayCloudManager) resetLeaseRefreshCooldowns() {
	m.leaseMu.Lock()
	if m.hostLease != nil {
		m.hostLease.refreshAfter = time.Time{}
	}
	for _, slot := range m.connectLeases {
		if slot != nil {
			slot.refreshAfter = time.Time{}
		}
	}
	m.leaseMu.Unlock()
}

func (m *relayCloudManager) invalidateHostLease() {
	m.leaseMu.Lock()
	m.hostLease = nil
	m.leaseMu.Unlock()
}

func (m *relayCloudManager) invalidateConnectLease(targetHostID string) {
	m.leaseMu.Lock()
	if targetHostID == "" {
		clear(m.connectLeases)
	} else {
		delete(m.connectLeases, targetHostID)
	}
	m.leaseMu.Unlock()
}

func (m *relayCloudManager) reconcileConnectLeasesWithDevices(devices map[string]cloudclient.Device) []string {
	if len(devices) == 0 {
		return nil
	}
	var changed []string
	m.leaseMu.Lock()
	for id, dev := range devices {
		slot := m.connectLeases[id]
		if slot == nil || slot.ticket.Ticket == "" {
			continue
		}
		if connectLeaseStaleForDevice(slot.ticket, dev) {
			delete(m.connectLeases, id)
			changed = append(changed, id)
		}
	}
	m.leaseMu.Unlock()
	return changed
}

func (m *relayCloudManager) clearStatusCaches() {
	m.mu.Lock()
	m.cloudSessionExpired = false
	m.lastEntitlements = nil
	m.lastDevices = nil
	m.lastIdentities = nil
	m.lastSessions = nil
	m.lastFreshPrimaryAuth = false
	m.lastEphemeral = false
	m.mu.Unlock()
	m.invalidateHostLease()
	m.invalidateConnectLease("")
}

func jitteredBackoff(base time.Duration) time.Duration {
	if base <= 0 {
		return time.Second
	}
	jitter := time.Duration(rand.IntN(400)) * time.Millisecond
	return base + jitter
}

const (
	relaySecretVaultKey = "relay_secret"
	cloudTokensVaultKey = "cloud_tokens"
)

type storedCloudTokens struct {
	AccessToken  string `json:"accessToken,omitempty"`
	RefreshToken string `json:"refreshToken,omitempty"`
}

func (m *relayCloudManager) hostIdentity(_ context.Context) (string, ed25519.PrivateKey, ed25519.PublicKey, error) {
	priv, err := m.host.App.Store.RemotePrivateKey()
	if err != nil {
		return "", nil, nil, err
	}
	return m.host.App.Store.DeviceID, priv, priv.Public().(ed25519.PublicKey), nil
}

func cloneCloudConfig(cfg CloudConfig) CloudConfig {
	if len(cfg.PinnedRootPub) > 0 {
		cfg.PinnedRootPub = append([]byte(nil), cfg.PinnedRootPub...)
	}
	if cfg.Avatar != nil {
		av := *cfg.Avatar
		cfg.Avatar = &av
	}
	return cfg
}

func (m *relayCloudManager) invalidateConfigCache() {
	m.relayCfgMu.Lock()
	m.relayCfgCached = false
	m.relayCfgMu.Unlock()
	m.cloudCfgMu.Lock()
	m.cloudCfgCached = false
	m.cloudCfgMu.Unlock()
}

func (m *relayCloudManager) loadRelayConfig(ctx context.Context) RelayConfig {
	var raw string
	err := m.host.App.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", relayConfigSettingKey).Scan(&raw)
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		m.relayCfgMu.RLock()
		if m.relayCfgCached && m.relayCfgRaw == raw {
			cfg := m.relayCfgVal
			m.relayCfgMu.RUnlock()
			return cfg
		}
		m.relayCfgMu.RUnlock()
	}
	var cfg RelayConfig
	if err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	secrets := m.host.App.Store.Secrets
	if secrets != nil {
		if val, ok, err := secrets.Get(store.HostSecretNamespace, relaySecretVaultKey); err == nil && ok {
			cfg.Secret = string(val)
			clear(val)
			cfg.HasSecret = cfg.Secret != ""
		} else if cfg.Secret != "" {
			// Legacy plaintext SQLite entry: migrate to vault and scrub DB.
			if err := secrets.Set(store.HostSecretNamespace, relaySecretVaultKey, []byte(cfg.Secret)); err == nil {
				scrub := cfg
				scrub.Secret = ""
				scrub.HasSecret = true
				scrubJSON := store.JSON(scrub)
				_ = m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
						relayConfigSettingKey, scrubJSON)
					return err
				})
				raw = scrubJSON
				cfg.HasSecret = true
			}
		}
	}
	if (err == nil || errors.Is(err, sql.ErrNoRows)) && ctx.Err() == nil {
		m.relayCfgMu.Lock()
		m.relayCfgRaw = raw
		m.relayCfgVal = cfg
		m.relayCfgCached = true
		m.relayCfgMu.Unlock()
	}
	return cfg
}

func (m *relayCloudManager) saveRelayConfig(ctx context.Context, cfg RelayConfig) error {
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	cfg.TLSPin = strings.TrimSpace(cfg.TLSPin)
	if cfg.Enabled {
		if cfg.Endpoint == "" || cfg.Secret == "" {
			return errors.New("standalone relay requires endpoint and secret")
		}
		if cfg.TLSPin != "" && !p.ValidTLSPin(cfg.TLSPin) {
			return errors.New("invalid relay TLS SPKI pin")
		}
	}
	if secrets := m.host.App.Store.Secrets; secrets != nil {
		if cfg.Secret != "" {
			if err := secrets.Set(store.HostSecretNamespace, relaySecretVaultKey, []byte(cfg.Secret)); err != nil {
				return err
			}
		} else {
			if err := secrets.Delete(store.HostSecretNamespace, relaySecretVaultKey); err != nil {
				return err
			}
		}
	}
	dbCfg := cfg
	dbCfg.HasSecret = cfg.Secret != ""
	dbCfg.Secret = ""
	dbCfgJSON := store.JSON(dbCfg)
	err := m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
			relayConfigSettingKey, dbCfgJSON)
		return err
	})
	if err == nil {
		m.relayCfgMu.Lock()
		cached := cfg
		cached.HasSecret = cached.Secret != ""
		m.relayCfgRaw = dbCfgJSON
		m.relayCfgVal = cached
		m.relayCfgCached = true
		m.relayCfgMu.Unlock()
		m.wake()
		m.host.wakeDirectPush()
		m.host.reload()
	}
	return err
}

func (m *relayCloudManager) loadCloudConfigLocked(ctx context.Context) CloudConfig {
	var raw string
	err := m.host.App.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", cloudConfigSettingKey).Scan(&raw)
	if (err == nil || errors.Is(err, sql.ErrNoRows)) && m.cloudCfgCached && m.cloudCfgRaw == raw {
		return cloneCloudConfig(m.cloudCfgVal)
	}
	cfg := CloudConfig{ControlPlaneURL: defaultCloudControlPlaneURL}
	if err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	if strings.TrimSpace(cfg.ControlPlaneURL) == "" {
		cfg.ControlPlaneURL = defaultCloudControlPlaneURL
	}
	if secrets := m.host.App.Store.Secrets; secrets != nil {
		var tok storedCloudTokens
		if ok, err := secrets.GetJSON(store.HostSecretNamespace, cloudTokensVaultKey, &tok); err == nil && ok {
			cfg.AccessToken = tok.AccessToken
			cfg.RefreshToken = tok.RefreshToken
			cfg.HasSession = cfg.AccessToken != ""
		} else if cfg.AccessToken != "" || cfg.RefreshToken != "" {
			// Legacy plaintext SQLite tokens: migrate to vault and scrub DB.
			if err := secrets.SetJSON(store.HostSecretNamespace, cloudTokensVaultKey, storedCloudTokens{
				AccessToken:  cfg.AccessToken,
				RefreshToken: cfg.RefreshToken,
			}); err == nil {
				scrub := cfg
				scrub.HasSession = cfg.AccessToken != ""
				scrub.AccessToken = ""
				scrub.RefreshToken = ""
				scrubJSON := store.JSON(scrub)
				_ = m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
						cloudConfigSettingKey, scrubJSON)
					return err
				})
				raw = scrubJSON
				cfg.HasSession = cfg.AccessToken != ""
			}
		}
	}
	if (err == nil || errors.Is(err, sql.ErrNoRows)) && ctx.Err() == nil {
		m.cloudCfgRaw = raw
		m.cloudCfgVal = cloneCloudConfig(cfg)
		m.cloudCfgCached = true
	}
	return cfg
}

func (m *relayCloudManager) loadCloudConfig(ctx context.Context) CloudConfig {
	m.cloudCfgMu.Lock()
	defer m.cloudCfgMu.Unlock()
	return m.loadCloudConfigLocked(ctx)
}

func (m *relayCloudManager) persistCloudConfigLocked(ctx context.Context, cfg CloudConfig) error {
	cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cfg.ControlPlaneURL), "/")
	if cfg.ControlPlaneURL == "" {
		cfg.ControlPlaneURL = defaultCloudControlPlaneURL
	}
	if secrets := m.host.App.Store.Secrets; secrets != nil {
		if cfg.AccessToken != "" || cfg.RefreshToken != "" {
			if err := secrets.SetJSON(store.HostSecretNamespace, cloudTokensVaultKey, storedCloudTokens{
				AccessToken:  cfg.AccessToken,
				RefreshToken: cfg.RefreshToken,
			}); err != nil {
				return err
			}
		} else {
			if err := secrets.Delete(store.HostSecretNamespace, cloudTokensVaultKey); err != nil {
				return err
			}
		}
	}
	dbCfg := cfg
	dbCfg.HasSession = cfg.AccessToken != ""
	dbCfg.AccessToken = ""
	dbCfg.RefreshToken = ""
	dbCfgJSON := store.JSON(dbCfg)
	err := m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
			cloudConfigSettingKey, dbCfgJSON)
		return err
	})
	if err == nil {
		cached := cfg
		cached.HasSession = cached.AccessToken != ""
		m.cloudCfgRaw = dbCfgJSON
		m.cloudCfgVal = cloneCloudConfig(cached)
		m.cloudCfgCached = true
	}
	return err
}

func (m *relayCloudManager) currentCloudClient(cli *cloudclient.Client, accountID string) bool {
	m.cloudCliMu.Lock()
	defer m.cloudCliMu.Unlock()
	return m.cloudCli == cli && m.cloudCliAccountID == accountID
}

func (m *relayCloudManager) syncCloudClientTokens(cfg CloudConfig) {
	base := strings.TrimRight(strings.TrimSpace(cfg.ControlPlaneURL), "/")
	if base == "" {
		base = defaultCloudControlPlaneURL
	}
	m.cloudCliMu.Lock()
	defer m.cloudCliMu.Unlock()
	if m.cloudCli == nil {
		return
	}
	if m.cloudCliBase != base || m.cloudCliAccountID != cfg.AccountID || cfg.AccessToken == "" {
		m.cloudCli = nil
		m.cloudCliBase = ""
		m.cloudCliDevID = ""
		m.cloudCliAccountID = ""
		return
	}
	m.cloudCli.SetTokensWithExpiry(cfg.AccessToken, cfg.RefreshToken, cfg.AccessExpiresAt)
}

func (m *relayCloudManager) saveCloudConfig(ctx context.Context, cfg CloudConfig) error {
	m.cloudCfgMu.Lock()
	err := m.persistCloudConfigLocked(ctx, cfg)
	m.cloudCfgMu.Unlock()
	if err == nil {
		if cfg.AccessToken == "" {
			m.clearStatusCaches()
		} else {
			m.mu.Lock()
			m.cloudSessionExpired = false
			m.mu.Unlock()
		}
		m.syncCloudClientTokens(cfg)
		m.wake()
		m.host.wakeDirectPush()
		m.host.reload()
	}
	return err
}

// patchCloudConfig atomically mutates selected CloudConfig fields under lock
// without clobbering access/refresh tokens that may have rotated concurrently
// during an API call.
func (m *relayCloudManager) patchCloudConfig(ctx context.Context, mutate func(cfg *CloudConfig)) (CloudConfig, error) {
	m.cloudCfgMu.Lock()
	cur := m.loadCloudConfigLocked(ctx)
	mutate(&cur)
	err := m.persistCloudConfigLocked(ctx, cur)
	m.cloudCfgMu.Unlock()
	if err == nil {
		m.syncCloudClientTokens(cur)
		m.wake()
		m.host.wakeDirectPush()
		m.host.reload()
	}
	return cur, err
}

// updateCloudConfigQuiet atomically mutates non-topology CloudConfig metadata
// (such as refreshed tokens, pinned root key, endorsement status, or policyVersion)
// without tearing down the live Cloud Relay tunnel or triggering host.reload().
func (m *relayCloudManager) updateCloudConfigQuiet(ctx context.Context, mutate func(cfg *CloudConfig) bool) error {
	m.cloudCfgMu.Lock()
	defer m.cloudCfgMu.Unlock()
	cur := m.loadCloudConfigLocked(ctx)
	if !mutate(&cur) {
		return nil
	}
	return m.persistCloudConfigLocked(ctx, cur)
}

// unboundCloudClient returns a fresh, uncached cloudclient.Client with no
// bound session tokens or refresh callbacks for unauthenticated / login flows
// so they can never mutate or hijack the live cached m.cloudCli singleton.
func (m *relayCloudManager) unboundCloudClient(ctx context.Context, controlPlaneURL string) (*cloudclient.Client, error) {
	devID, priv, _, err := m.hostIdentity(ctx)
	if err != nil {
		return nil, err
	}
	rawBase := strings.TrimSpace(controlPlaneURL)
	if rawBase == "" {
		rawBase = defaultCloudControlPlaneURL
	}
	base, err := cloudclient.ValidateControlPlaneURL(rawBase)
	if err != nil {
		return nil, err
	}
	return &cloudclient.Client{
		BaseURL:    base,
		HTTPClient: m.httpClient,
		UserAgent:  "Lever-Desktop/1 (" + runtime.GOOS + ")",
		DeviceID:   devID,
		DevicePriv: priv,
	}, nil
}

func (m *relayCloudManager) cloudClientFor(ctx context.Context, cfg CloudConfig) (*cloudclient.Client, error) {
	devID, priv, _, err := m.hostIdentity(ctx)
	if err != nil {
		return nil, err
	}
	rawBase := strings.TrimSpace(cfg.ControlPlaneURL)
	if rawBase == "" {
		rawBase = defaultCloudControlPlaneURL
	}
	base, err := cloudclient.ValidateControlPlaneURL(rawBase)
	if err != nil {
		return nil, err
	}
	m.cloudCliMu.Lock()
	defer m.cloudCliMu.Unlock()
	if m.cloudCli != nil && m.cloudCliBase == base && m.cloudCliDevID == devID && m.cloudCliAccountID == cfg.AccountID {
		return m.cloudCli, nil
	}
	var cli *cloudclient.Client
	cli = &cloudclient.Client{
		BaseURL:         base,
		HTTPClient:      m.httpClient,
		UserAgent:       "Lever-Desktop/1 (" + runtime.GOOS + ")",
		DeviceID:        devID,
		DevicePriv:      priv,
		AccessToken:     cfg.AccessToken,
		RefreshToken:    cfg.RefreshToken,
		AccessExpiresAt: cfg.AccessExpiresAt,
		OnTokensRefreshed: func(acc cloudclient.Account, toks cloudclient.SessionTokens) {
			persisted := false
			if err := m.updateCloudConfigQuiet(m.host.ctx, func(cur *CloudConfig) bool {
				if cur.AccessToken == "" || !m.currentCloudClient(cli, cur.AccountID) {
					return false
				}
				if cur.AccountID != "" && acc.ID != "" && acc.ID != cur.AccountID {
					slog.Warn("ignoring cloud token refresh for mismatched account", "expected", cur.AccountID, "got", acc.ID)
					return false
				}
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
				persisted = true
				return true
			}); err != nil {
				slog.Warn("failed to persist refreshed cloud tokens", "error", err)
			} else if persisted {
				m.mu.Lock()
				m.cloudSessionExpired = false
				m.mu.Unlock()
			}
		},
		OnAuthExpired: func(err error) {
			cur := m.loadCloudConfig(m.host.ctx)
			if !m.currentCloudClient(cli, cur.AccountID) {
				return
			}
			m.mu.Lock()
			m.cloudSessionExpired = true
			m.cloudErr = err.Error()
			m.mu.Unlock()
		},
	}
	m.cloudCli = cli
	m.cloudCliBase = base
	m.cloudCliDevID = devID
	m.cloudCliAccountID = cfg.AccountID
	return cli, nil
}

// --- Background Supervisor Loops (Standalone + Cloud) ---

func (m *relayCloudManager) run() {
	defer m.host.wg.Done()

	var (
		standaloneRunning bool
		standaloneCfg     RelayConfig
		standaloneCancel  context.CancelFunc
		standaloneDone    chan struct{}

		cloudRunning bool
		cloudSpec    cloudTunnelSpec
		cloudCancel  context.CancelFunc
		cloudDone    chan struct{}
	)
	stopStandalone := func() {
		if !standaloneRunning {
			return
		}
		standaloneCancel()
		<-standaloneDone
		standaloneRunning = false
		standaloneCancel = nil
		standaloneDone = nil
		standaloneCfg = RelayConfig{}
		m.setStandaloneStatus(false, "", "")
	}
	stopCloud := func() {
		if !cloudRunning {
			return
		}
		cloudCancel()
		<-cloudDone
		cloudRunning = false
		cloudCancel = nil
		cloudDone = nil
		cloudSpec = cloudTunnelSpec{}
		m.setCloudStatus(false, "", "", "", "")
	}
	defer func() {
		stopStandalone()
		stopCloud()
	}()

	for {
		if m.host.ctx.Err() != nil {
			return
		}
		rcfg := m.loadRelayConfig(m.host.ctx)
		ccfg := m.loadCloudConfig(m.host.ctx)

		wantStandalone := rcfg.Enabled
		if standaloneRunning && (!wantStandalone || standaloneCfg != rcfg) {
			stopStandalone()
		}
		if wantStandalone && !standaloneRunning {
			ctx, cancel := context.WithCancel(m.host.ctx)
			done := make(chan struct{})
			standaloneRunning = true
			standaloneCfg = rcfg
			standaloneCancel = cancel
			standaloneDone = done
			go func(cfg RelayConfig) {
				defer close(done)
				m.runStandaloneLoop(ctx, cfg)
			}(rcfg)
		} else if !wantStandalone {
			m.setStandaloneStatus(false, "", "")
		}

		nextSpec := tunnelSpecForCloud(ccfg)
		wantCloud := nextSpec.Enabled && nextSpec.SignedIn && nextSpec.Registered
		if cloudRunning && (!wantCloud || cloudSpec != nextSpec) {
			stopCloud()
		}
		if wantCloud && !cloudRunning {
			ctx, cancel := context.WithCancel(m.host.ctx)
			done := make(chan struct{})
			cloudRunning = true
			cloudSpec = nextSpec
			cloudCancel = cancel
			cloudDone = done
			go func() {
				defer close(done)
				m.runCloudLoop(ctx)
			}()
		} else if !wantCloud {
			m.setCloudStatus(false, "", "", "", "")
		}

		select {
		case <-m.host.ctx.Done():
			return
		case <-m.wakeCh:
		}
	}
}

func (m *relayCloudManager) runStandaloneLoop(ctx context.Context, cfg RelayConfig) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			m.setStandaloneStatus(false, "", "")
			return
		}
		connectedAt, err := m.connectStandaloneOnce(ctx, cfg)
		if ctx.Err() != nil {
			m.setStandaloneStatus(false, "", "")
			return
		}
		if !connectedAt.IsZero() && time.Since(connectedAt) >= 30*time.Second {
			backoff = time.Second
		}
		if err != nil {
			m.setStandaloneStatus(false, "", err.Error())
		}
		select {
		case <-ctx.Done():
			m.setStandaloneStatus(false, "", "")
			return
		case <-m.reconnectCh:
			backoff = time.Second
		case <-time.After(jitteredBackoff(backoff)):
			if backoff < 15*time.Second {
				backoff = min(15*time.Second, backoff*2)
			}
		}
	}
}

func (m *relayCloudManager) connectStandaloneOnce(ctx context.Context, cfg RelayConfig) (time.Time, error) {
	devID, _, _, err := m.hostIdentity(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if _, _, err := m.host.ensureDirectScope(ctx, true); err != nil {
		return time.Time{}, err
	}
	var tlsCfg *tls.Config
	if cfg.TLSPin != "" {
		tlsCfg = p.PinnedTLSConfig(cfg.TLSPin)
	}
	hc, err := relay.DialHost(ctx, relay.DialOptions{
		Endpoint:  cfg.Endpoint,
		QUICPort:  cfg.QUICPort,
		Ticket:    cfg.Secret,
		DeviceID:  devID,
		TLSConfig: tlsCfg,
	})
	if err != nil {
		return time.Time{}, err
	}
	defer hc.Close()
	connectedAt := time.Now()
	m.setStandaloneStatus(true, hc.Transport, "")

	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()
	m.activeConnMu.Lock()
	m.activeStandaloneCancel = connCancel
	m.activeConnMu.Unlock()
	defer func() {
		m.activeConnMu.Lock()
		m.activeStandaloneCancel = nil
		m.activeConnMu.Unlock()
	}()

	m.setDropboxTarget("standalone", &dropboxDrainTarget{
		ctx:      connCtx,
		endpoint: cfg.Endpoint,
		tlsPin:   cfg.TLSPin,
		deviceID: devID,
		ticketFn: func(context.Context) (string, error) {
			return cfg.Secret, nil
		},
	})
	defer m.setDropboxTarget("standalone", nil)
	if hc.Hello.DropboxEnabled && hc.Hello.PendingDropbox > 0 {
		m.triggerDropboxDrain()
	}

	return connectedAt, m.serveHostConnOverLAN(connCtx, hc, func(f relay.ControlFrame) {
		if f.Type == "dropbox_notify" {
			m.triggerDropboxDrain()
		}
	})
}

func (m *relayCloudManager) runCloudLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			m.setCloudStatus(false, "", "", "", "")
			return
		}
		cfg := m.loadCloudConfig(ctx)
		connectedAt, err := m.connectCloudOnce(ctx, cfg)
		if ctx.Err() != nil {
			m.setCloudStatus(false, "", "", "", "")
			return
		}
		if !connectedAt.IsZero() && time.Since(connectedAt) >= 30*time.Second {
			backoff = time.Second
		}
		if err != nil {
			m.setCloudStatus(false, "", "", "", err.Error())
		}
		select {
		case <-ctx.Done():
			m.setCloudStatus(false, "", "", "", "")
			return
		case <-m.reconnectCh:
			backoff = time.Second
		case <-time.After(jitteredBackoff(backoff)):
			if backoff < 15*time.Second {
				backoff = min(15*time.Second, backoff*2)
			}
		}
	}
}

func effectiveRelayQUICPort(customRelayURL string, fallbackPort int) int {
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

func (m *relayCloudManager) mintHostLease(ctx context.Context, cli *cloudclient.Client, cfg CloudConfig, slot *hostLeaseSlot) (cloudclient.HostTicket, error) {
	mintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	ticket, err := cli.MintHostTicket(mintCtx, cfg.PreferredRegion, "")
	m.leaseMu.Lock()
	defer m.leaseMu.Unlock()
	if m.hostLease != slot {
		if err != nil {
			return cloudclient.HostTicket{}, err
		}
		return cloudclient.HostTicket{}, context.Canceled
	}
	if err != nil {
		if isDefinitiveLeaseAPIError(err) {
			slot.ticket = cloudclient.HostTicket{}
			slot.verifiedAt = time.Time{}
		}
		return cloudclient.HostTicket{}, err
	}
	now := time.Now()
	slot.ticket = ticket
	slot.verifiedAt = now
	return ticket, nil
}

func (m *relayCloudManager) getOrMintHostTicket(ctx context.Context, cli *cloudclient.Client, cfg CloudConfig, forceFresh bool) (cloudclient.HostTicket, error) {
	leaseKey := hostLeaseKeyFor(cfg)
	m.leaseMu.Lock()
	if m.hostLease == nil || m.hostLease.key != leaseKey {
		m.hostLease = &hostLeaseSlot{key: leaseKey}
	}
	slot := m.hostLease
	cached := slot.ticket
	if !forceFresh && cached.Ticket != "" && time.Until(cached.ExpiresAt) > 10*time.Minute {
		m.leaseMu.Unlock()
		return cached, nil
	}
	slot.refreshAfter = time.Now().Add(relayLeaseRefreshCooldown)
	resCh := slot.flight.DoChan("mint", func() (any, error) {
		return m.mintHostLease(ctx, cli, cfg, slot)
	})
	m.leaseMu.Unlock()

	select {
	case res := <-resCh:
		if res.Err != nil {
			// If control plane is momentarily unreachable but we still have a non-expired
			// lease with at least 30s left, allow reconnecting directly to the Relay.
			if !forceFresh && !isDefinitiveLeaseAPIError(res.Err) && cached.Ticket != "" && time.Until(cached.ExpiresAt) > 30*time.Second {
				return cached, nil
			}
			return cloudclient.HostTicket{}, res.Err
		}
		return res.Val.(cloudclient.HostTicket), nil
	case <-ctx.Done():
		return cloudclient.HostTicket{}, ctx.Err()
	}
}

// refreshHostTicketAfterFailure handles Relay dial failures: auth errors (401/403)
// immediately discard the rejected ticket and re-mint, while non-auth/5xx failures
// rate-limit route refreshes against the control plane without discarding a still-usable
// credential (preserving control-plane outage tolerance).
func (m *relayCloudManager) refreshHostTicketAfterFailure(ctx context.Context, cli *cloudclient.Client, cfg CloudConfig, failed failedLeaseDial) (cloudclient.HostTicket, bool, error) {
	leaseKey := hostLeaseKeyFor(cfg)
	m.leaseMu.Lock()
	if m.hostLease == nil || m.hostLease.key != leaseKey {
		m.hostLease = &hostLeaseSlot{key: leaseKey}
	}
	slot := m.hostLease
	if failed.auth && slot.ticket.Ticket == failed.ticket {
		slot.ticket = cloudclient.HostTicket{}
		slot.verifiedAt = time.Time{}
		slot.refreshAfter = time.Time{}
	}
	cached := slot.ticket
	usable := cached.Ticket != "" && time.Until(cached.ExpiresAt) > 30*time.Second
	if !failed.auth && usable {
		if failed.ticket != cached.Ticket {
			m.leaseMu.Unlock()
			return cached, true, nil
		}
		if time.Now().Before(slot.refreshAfter) {
			m.leaseMu.Unlock()
			return cached, false, nil
		}
	}
	slot.refreshAfter = time.Now().Add(relayLeaseRefreshCooldown)
	resCh := slot.flight.DoChan("mint", func() (any, error) {
		return m.mintHostLease(ctx, cli, cfg, slot)
	})
	m.leaseMu.Unlock()

	select {
	case res := <-resCh:
		if res.Err != nil {
			return cloudclient.HostTicket{}, false, res.Err
		}
		return res.Val.(cloudclient.HostTicket), true, nil
	case <-ctx.Done():
		return cloudclient.HostTicket{}, false, ctx.Err()
	}
}

func (m *relayCloudManager) connectCloudOnce(ctx context.Context, cfg CloudConfig) (time.Time, error) {
	cli, err := m.cloudClientFor(ctx, cfg)
	if err != nil {
		return time.Time{}, err
	}
	if _, _, err := m.host.ensureDirectScope(ctx, true); err != nil {
		return time.Time{}, err
	}

	// Only block on initial device sync if we haven't loaded any verified devices yet;
	// otherwise refresh asynchronously so control-plane latency never stalls reconnect.
	m.mu.RLock()
	hasVerified := len(m.verifiedDevices) > 0
	m.mu.RUnlock()
	if !hasVerified {
		_, _ = m.SyncCloudDevices(ctx)
	} else {
		go func() {
			sCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			_, _ = m.SyncCloudDevices(sCtx)
		}()
	}

	ticket, err := m.getOrMintHostTicket(ctx, cli, cfg, false)
	if err != nil {
		return time.Time{}, err
	}
	dialWithTicket := func(t cloudclient.HostTicket) (*relay.HostConn, string, error) {
		ep := strings.TrimRight(t.Relay.Endpoint, "/")
		qp := t.Relay.QUICPort
		if cfg.CustomRelayURL != "" {
			ep = strings.TrimRight(cfg.CustomRelayURL, "/")
			qp = effectiveRelayQUICPort(cfg.CustomRelayURL, 0)
		}
		var tlsCfg *tls.Config
		if cfg.RelayTLSPin != "" {
			tlsCfg = p.PinnedTLSConfig(cfg.RelayTLSPin)
		}
		hc, dErr := relay.DialHost(ctx, relay.DialOptions{
			Endpoint:  ep,
			QUICPort:  qp,
			Ticket:    t.Ticket,
			DeviceID:  cli.DeviceID,
			TLSConfig: tlsCfg,
		})
		return hc, ep, dErr
	}
	hc, endpoint, err := dialWithTicket(ticket)
	if err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		var authErr relay.AuthError
		var connErr relay.ConnectError
		isAuth := errors.As(err, &authErr)
		if isAuth || !errors.As(err, &connErr) || connErr.Status >= 500 {
			if fresh, refreshed, fErr := m.refreshHostTicketAfterFailure(ctx, cli, cfg, failedLeaseDial{
				ticket: ticket.Ticket,
				auth:   isAuth,
			}); fErr == nil && refreshed && ctx.Err() == nil && (isAuth || hostTicketRoute(fresh, cfg.CustomRelayURL) != hostTicketRoute(ticket, cfg.CustomRelayURL)) {
				ticket = fresh
				hc, endpoint, err = dialWithTicket(ticket)
			}
		}
	}
	if err != nil {
		return time.Time{}, err
	}
	defer hc.Close()
	connectedAt := time.Now()

	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()
	m.activeConnMu.Lock()
	m.activeCloudCancel = connCancel
	m.activeConnMu.Unlock()
	defer func() {
		m.activeConnMu.Lock()
		m.activeCloudCancel = nil
		m.activeConnMu.Unlock()
	}()

	m.setCloudStatus(true, hc.Transport, ticket.Relay.ID, endpoint, "")
	m.host.wakeDirectPush()

	// Publish presence + live LAN hints so same-Wi-Fi devices upgrade directly.
	pubPresence := func(online bool) {
		pCtx, cancel := context.WithTimeout(connCtx, 5*time.Second)
		defer cancel()
		m.host.mu.Lock()
		hints := append([]string(nil), m.host.lanAddrs...)
		m.host.mu.Unlock()
		_ = cli.UpdatePresence(pCtx, online, ticket.Relay.Region, ticket.Relay.ID, cfg.CustomRelayURL, hints)
	}
	go pubPresence(true)
	defer func() {
		// Only advertise immediate offline on intentional shutdown/disable/sign-out.
		// On transient drops, keep presence stable while reconnecting (Relay's
		// event-driven active-host report reconciles genuine offline states).
		if ctx.Err() != nil {
			offCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = cli.UpdatePresence(offCtx, false, ticket.Relay.Region, ticket.Relay.ID, cfg.CustomRelayURL, nil)
		}
	}()

	m.setDropboxTarget("cloud", &dropboxDrainTarget{
		ctx:      connCtx,
		endpoint: endpoint,
		tlsPin:   cfg.RelayTLSPin,
		deviceID: cli.DeviceID,
		ticketFn: func(dCtx context.Context) (string, error) {
			fresh, err := m.getOrMintHostTicket(dCtx, cli, cfg, false)
			if err != nil {
				return "", err
			}
			return fresh.Ticket, nil
		},
	})
	defer m.setDropboxTarget("cloud", nil)
	if hc.Hello.DropboxEnabled && hc.Hello.PendingDropbox > 0 {
		m.triggerDropboxDrain()
	}

	// Event-driven pure-count Live Activity reporting (<400ms latency, 90s
	// completion dwell, 45s keepalive while active) + periodic presence & lease refresh.
	hbCtx, hbCancel := context.WithCancel(connCtx)
	defer hbCancel()
	go func() {
		presenceTicker := time.NewTicker(2 * time.Minute)
		keepaliveTicker := time.NewTicker(15 * time.Second)
		defer presenceTicker.Stop()
		defer keepaliveTicker.Stop()

		storeChanged, unsubStore := m.host.App.Store.Subscribe()
		defer unsubStore()

		var debounce *time.Timer
		var debounceCh <-chan time.Time
		stopDebounce := func() {
			if debounce != nil {
				debounce.Stop()
				debounce = nil
				debounceCh = nil
			}
		}
		defer stopDebounce()

		lastLiveDigest := ""
		var lastSentAt time.Time
		// Initial snapshot right on connect so existing active runs sync immediately.
		m.reportLiveRunsIfChanged(hbCtx, cli, &lastLiveDigest, &lastSentAt, false)

		for {
			select {
			case <-hbCtx.Done():
				return
			case <-m.presencePushCh:
				pubPresence(true)
			case <-presenceTicker.C:
				pubPresence(true)
				_, _ = m.SyncCloudDevices(hbCtx)
				// Proactively refresh cached Host Lease when <1h remains so future
				// reconnects never stall on the control plane.
				m.leaseMu.Lock()
				var exp time.Time
				if m.hostLease != nil {
					exp = m.hostLease.ticket.ExpiresAt
				}
				m.leaseMu.Unlock()
				if !exp.IsZero() && time.Until(exp) < time.Hour {
					_, _ = m.getOrMintHostTicket(hbCtx, cli, cfg, true)
				}
			case <-storeChanged:
				if debounce == nil {
					debounce = time.NewTimer(350 * time.Millisecond)
					debounceCh = debounce.C
				}
			case <-debounceCh:
				stopDebounce()
				m.reportLiveRunsIfChanged(hbCtx, cli, &lastLiveDigest, &lastSentAt, false)
			case <-keepaliveTicker.C:
				m.reportLiveRunsIfChanged(hbCtx, cli, &lastLiveDigest, &lastSentAt, true)
			}
		}
	}()

	return connectedAt, m.serveHostConnOverLAN(connCtx, hc, func(f relay.ControlFrame) {
		switch f.Type {
		case "dropbox_notify":
			m.triggerDropboxDrain()
		case "devices_changed":
			go func() {
				sCtx, cancel := context.WithTimeout(connCtx, 15*time.Second)
				defer cancel()
				_, _ = m.SyncCloudDevices(sCtx)
			}()
		case "revoke":
			slog.Warn("Lever Relay severed host tunnel", "reason", f.Reason)
			if f.Reason != "replaced by newer tunnel" {
				m.invalidateHostLease()
			}
		}
	})
}

func (m *relayCloudManager) reportLiveRunsIfChanged(ctx context.Context, cli *cloudclient.Client, lastDigest *string, lastSentAt *time.Time, keepalive bool) {
	scopeID := m.host.directScopeID()
	if scopeID == "" {
		return
	}
	items, err := liveRunsSnapshot(ctx, m.host.App.Store.ReadDB(), scopeID, scopeID)
	if err != nil {
		return
	}
	// Preserve terminal completed/failed counts for 90s dwell matching Hub/Direct Live Activity UX.
	st := aggregateLiveRunItems(items, time.Now().Unix()-90)
	active := m.host.App.DesktopActive()
	digest := fmt.Sprintf("%d:%d:%d:%d:%d:%v", st.RunningCount, st.WaitingCount, st.CompletedCount, st.FailedCount, st.StartedAt, active)
	isRunning := st.RunningCount > 0 || st.WaitingCount > 0
	if digest == *lastDigest {
		// Refresh heartbeat every ~45s only while runs are active so cloud's 90s window stays fresh.
		if !keepalive || !isRunning || time.Since(*lastSentAt) < 40*time.Second {
			return
		}
	}
	// Skip sending initial all-zero idle report on fresh connect if we never reported active runs.
	if *lastDigest == "" && !isRunning && st.CompletedCount == 0 && st.FailedCount == 0 {
		*lastDigest = digest
		return
	}
	if err := cli.ReportHostLiveRuns(ctx, st.RunningCount, st.WaitingCount, st.CompletedCount, st.FailedCount, st.StartedAt, active); err == nil {
		*lastDigest = digest
		*lastSentAt = time.Now()
	}
}

// --- Zero-Knowledge Host Stream Listener -> Ed25519 TLS 1.3 (mtls-v1) & WebCrypto E2EE (web-e2ee-v1) ---

type relayStreamListener struct {
	hc     *relay.HostConn
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newRelayStreamListener(hc *relay.HostConn) *relayStreamListener {
	return &relayStreamListener{
		hc:     hc,
		conns:  make(chan net.Conn, 32),
		closed: make(chan struct{}),
	}
}

func (l *relayStreamListener) enqueue(c net.Conn) bool {
	select {
	case l.conns <- c:
		return true
	case <-l.closed:
		_ = c.Close()
		return false
	}
}

func (l *relayStreamListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *relayStreamListener) Close() error {
	l.once.Do(func() {
		close(l.closed)
		for {
			select {
			case c := <-l.conns:
				_ = c.Close()
			default:
				return
			}
		}
	})
	return l.hc.Close()
}

func (l *relayStreamListener) Addr() net.Addr {
	return relayDummyAddr("lever-relay")
}

type relayDummyAddr string

func (a relayDummyAddr) Network() string { return "relay" }
func (a relayDummyAddr) String() string  { return string(a) }

func (m *relayCloudManager) serveHostConnOverLAN(ctx context.Context, hc *relay.HostConn, onFrame func(relay.ControlFrame)) error {
	tlsCfg, err := m.host.hostTLSConfig()
	if err != nil {
		return err
	}
	ln := newRelayStreamListener(hc)
	httpSrv := &http.Server{
		Handler:           http.HandlerFunc(m.host.ServeLAN),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       180 * time.Second,
		MaxHeaderBytes:    16 << 10,
		HTTP2: &http.HTTP2Config{
			MaxReceiveBufferPerConnection: 3 << 20,
			MaxReceiveBufferPerStream:     2 << 20,
			SendPingTimeout:               25 * time.Second,
			PingTimeout:                   12 * time.Second,
		},
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpSrv.ServeTLS(ln, "", "")
	}()

	// Demultiplex incoming Relay streams by protocol preamble asynchronously so
	// one slow or aborted client stream can never stall Accept or kill the tunnel:
	//   - "web-e2ee-v1" -> native WebCrypto / CryptoKit E2EE handler (Browser + iOS NSE)
	//   - "mtls-v1" (or default) -> existing pinned Ed25519 TLS 1.3 ServeLAN server
	demuxCtx, demuxCancel := context.WithCancel(ctx)
	defer demuxCancel()
	preambleSem := make(chan struct{}, 64)
	webSem := make(chan struct{}, 64)
	go func() {
		for {
			rawConn, err := hc.AcceptRawStream()
			if err != nil {
				_ = ln.Close()
				return
			}
			select {
			case preambleSem <- struct{}{}:
				go func(c net.Conn) {
					inc, err := relay.ReadIncomingStream(c)
					<-preambleSem
					if err != nil {
						return
					}
					if inc.Preamble.Protocol == relay.ProtocolWebE2EE {
						select {
						case webSem <- struct{}{}:
							go func(stream relay.IncomingStream) {
								defer func() { <-webSem }()
								m.host.handleWebE2EEStream(demuxCtx, &stream)
							}(inc)
						default:
							_ = inc.Conn.Close()
						}
						return
					}
					ln.enqueue(inc.Conn)
				}(rawConn)
			default:
				_ = rawConn.Close()
			}
		}
	}()

	ctrlErr := hc.RunControlLoop(ctx, onFrame)
	demuxCancel()
	_ = httpSrv.Close()
	_ = ln.Close()
	<-serveErr
	return ctrlErr
}

// --- Client-Side Relay Dialing & LAN-First Automatic Fallback ---

// isCloudHost reports whether hostID is a verified workstation/executor device
// belonging to accountID on Lever Cloud. Before the first Cloud device sync
// completes after startup, it falls back to previously persisted Cloud-endorsed
// entries in remote_trusted_controllers so non-Cloud direct peers are never
// misclassified as Cloud Relay targets.
func (m *relayCloudManager) isCloudHost(ctx context.Context, accountID, hostID string) bool {
	if m == nil || hostID == "" {
		return false
	}
	m.mu.RLock()
	if m.cloudHostIDs[hostID] {
		m.mu.RUnlock()
		return true
	}
	synced := m.lastDevicesDigest != ""
	m.mu.RUnlock()
	if synced || strings.TrimSpace(accountID) == "" {
		return false
	}
	var known bool
	_ = m.host.App.Store.ReadDB().QueryRowContext(
		ctx,
		"SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE controller=? AND cloud_account_id=?)",
		hostID, accountID,
	).Scan(&known)
	return known
}

func (h *Host) canDialRelayPeer(hostID string) bool {
	if h.relayCloud == nil || hostID == "" {
		return false
	}
	rcfg := h.relayCloud.loadRelayConfig(h.ctx)
	if rcfg.Enabled && rcfg.Endpoint != "" && rcfg.Secret != "" {
		return true
	}
	ccfg := h.relayCloud.loadCloudConfig(h.ctx)
	if ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered && h.relayCloud.isCloudHost(h.ctx, ccfg.AccountID, hostID) {
		return true
	}
	return false
}

func (h *Host) dialCustomPeer(ctx context.Context, hostID, addr string) (net.Conn, error) {
	if p.IsSSHAddr(addr) {
		if h.sshPool == nil {
			return nil, errors.New("SSH transport is not configured")
		}
		return h.sshPool.Dial(ctx, hostID, addr)
	}
	if p.IsRelayAddr(addr) {
		target := p.RelayHostFromAddr(addr)
		if target == "" {
			target = hostID
		}
		return h.relayCloud.dialPeerViaRelay(ctx, target)
	}
	return nil, fmt.Errorf("unsupported custom peer address %q", addr)
}

func (m *relayCloudManager) mintConnectLease(ctx context.Context, cli *cloudclient.Client, targetHostID string, slot *connectLeaseSlot) (cloudclient.ConnectTicket, error) {
	mintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	ct, err := cli.MintConnectTicket(mintCtx, targetHostID, relay.ProtocolMTLS)
	m.leaseMu.Lock()
	defer m.leaseMu.Unlock()
	if m.connectLeases[targetHostID] != slot {
		if err != nil {
			return cloudclient.ConnectTicket{}, err
		}
		return cloudclient.ConnectTicket{}, context.Canceled
	}
	if err != nil {
		if isDefinitiveLeaseAPIError(err) {
			delete(m.connectLeases, targetHostID)
		}
		return cloudclient.ConnectTicket{}, err
	}
	if ct.Reusable {
		slot.ticket = ct
		slot.verifiedAt = time.Now()
	} else {
		delete(m.connectLeases, targetHostID)
	}
	return ct, nil
}

func (m *relayCloudManager) getOrMintConnectTicket(ctx context.Context, cli *cloudclient.Client, targetHostID string, failed *failedLeaseDial) (cloudclient.ConnectTicket, error) {
	m.leaseMu.Lock()
	slot := m.connectLeases[targetHostID]
	if slot == nil {
		slot = &connectLeaseSlot{}
		m.connectLeases[targetHostID] = slot
	}
	if failed != nil && failed.auth && slot.ticket.Ticket == failed.ticket {
		slot.ticket = cloudclient.ConnectTicket{}
		slot.verifiedAt = time.Time{}
		slot.refreshAfter = time.Time{}
	}
	cached := slot.ticket
	usable := cached.Reusable && cached.Ticket != "" && time.Until(cached.ExpiresAt) > 15*time.Second
	refresh := time.Until(cached.ExpiresAt) <= 2*time.Minute
	if failed != nil {
		refresh = failed.ticket == cached.Ticket
	}
	if usable && (!refresh || time.Now().Before(slot.refreshAfter)) {
		m.leaseMu.Unlock()
		return cached, nil
	}
	slot.refreshAfter = time.Now().Add(relayLeaseRefreshCooldown)
	resCh := slot.flight.DoChan("mint", func() (any, error) {
		return m.mintConnectLease(ctx, cli, targetHostID, slot)
	})
	m.leaseMu.Unlock()
	if usable && failed == nil {
		return cached, nil
	}
	select {
	case res := <-resCh:
		if res.Err != nil {
			if usable && failed == nil && !isDefinitiveLeaseAPIError(res.Err) {
				return cached, nil
			}
			return cloudclient.ConnectTicket{}, res.Err
		}
		return res.Val.(cloudclient.ConnectTicket), nil
	case <-ctx.Done():
		return cloudclient.ConnectTicket{}, ctx.Err()
	}
}

// getFreshConnectTicketForDropbox ensures the cached connect lease was verified
// with the control plane recently before uploading to an offline Relay Dropbox,
// preventing 201 Created stranding on an old Relay after the target Host migrated.
func (m *relayCloudManager) getFreshConnectTicketForDropbox(ctx context.Context, cli *cloudclient.Client, targetHostID string) (cloudclient.ConnectTicket, error) {
	m.leaseMu.Lock()
	slot := m.connectLeases[targetHostID]
	if slot == nil {
		slot = &connectLeaseSlot{}
		m.connectLeases[targetHostID] = slot
	}
	cached := slot.ticket
	usable := cached.Reusable && cached.Ticket != "" && time.Until(cached.ExpiresAt) > 15*time.Second
	if usable && !slot.verifiedAt.IsZero() && time.Since(slot.verifiedAt) < relayLeaseRefreshCooldown {
		m.leaseMu.Unlock()
		return cached, nil
	}
	slot.refreshAfter = time.Now().Add(relayLeaseRefreshCooldown)
	resCh := slot.flight.DoChan("mint", func() (any, error) {
		return m.mintConnectLease(ctx, cli, targetHostID, slot)
	})
	m.leaseMu.Unlock()
	select {
	case res := <-resCh:
		if res.Err != nil {
			if usable && !isDefinitiveLeaseAPIError(res.Err) {
				return cached, nil
			}
			return cloudclient.ConnectTicket{}, res.Err
		}
		ct := res.Val.(cloudclient.ConnectTicket)
		if usable && connectTicketRoute(ct) != connectTicketRoute(cached) && m.host != nil {
			m.host.nodesMu.RLock()
			n := m.host.nodes[targetHostID]
			m.host.nodesMu.RUnlock()
			if n != nil {
				n.wakeWatch()
			}
		}
		return ct, nil
	case <-ctx.Done():
		return cloudclient.ConnectTicket{}, ctx.Err()
	}
}

func (m *relayCloudManager) rememberCloudPeerLANHints(hostID string, hints []string) {
	if hostID == "" || len(hints) == 0 || m.host == nil {
		return
	}
	m.host.nodesMu.RLock()
	n := m.host.nodes[hostID]
	m.host.nodesMu.RUnlock()
	if n == nil {
		return
	}
	st, ok := n.router.DirectState()
	if !ok || st.Via != nil || p.IsSSHAddr(st.LANAddr) {
		return
	}
	if m.host.lanClient.RememberHostAddrs(st, hostID, hints) && n.router.Status().Route == "relay" {
		n.wakeWatch()
	}
}

func (m *relayCloudManager) dialPeerViaRelay(ctx context.Context, targetHostID string) (net.Conn, error) {
	var cloudErr error
	ccfg := m.loadCloudConfig(ctx)
	rcfg := m.loadRelayConfig(ctx)
	standaloneReady := rcfg.Enabled && rcfg.Endpoint != "" && rcfg.Secret != ""
	tryCloud := ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered && (!standaloneReady || m.isCloudHost(ctx, ccfg.AccountID, targetHostID))
	if tryCloud {
		cli, err := m.cloudClientFor(ctx, ccfg)
		if err != nil {
			cloudErr = err
		} else {
			ct, err := m.getOrMintConnectTicket(ctx, cli, targetHostID, nil)
			if err == nil {
				if len(ct.TargetLANHints) > 0 {
					m.rememberCloudPeerLANHints(targetHostID, ct.TargetLANHints)
				}
				dialCT := func(t cloudclient.ConnectTicket) (net.Conn, error) {
					route := connectTicketRoute(t)
					var tlsCfg *tls.Config
					if ccfg.RelayTLSPin != "" {
						tlsCfg = p.PinnedTLSConfig(ccfg.RelayTLSPin)
					}
					return relay.DialConnect(ctx, relay.DialOptions{
						Endpoint:     route.endpoint,
						QUICPort:     route.quicPort,
						Ticket:       t.Ticket,
						DeviceID:     cli.DeviceID,
						TargetHostID: targetHostID,
						Protocol:     relay.ProtocolMTLS,
						TLSConfig:    tlsCfg,
					})
				}
				conn, dErr := dialCT(ct)
				if dErr != nil && !errors.Is(ctx.Err(), context.Canceled) {
					var authErr relay.AuthError
					var connErr relay.ConnectError
					isAuth := errors.As(dErr, &authErr)
					if isAuth || !errors.As(dErr, &connErr) || connErr.Status >= 500 {
						failed := failedLeaseDial{ticket: ct.Ticket, auth: isAuth}
						if fresh, fErr := m.getOrMintConnectTicket(ctx, cli, targetHostID, &failed); fErr == nil && ctx.Err() == nil && (isAuth || connectTicketRoute(fresh) != connectTicketRoute(ct)) {
							if len(fresh.TargetLANHints) > 0 {
								m.rememberCloudPeerLANHints(targetHostID, fresh.TargetLANHints)
							}
							conn, dErr = dialCT(fresh)
						}
					}
				}
				if dErr != nil {
					return nil, wrapRelayDialStageError(dErr, true)
				}
				return conn, nil
			}
			cloudErr = wrapCloudTicketStageError(err)
			// If cloud ticket minting failed because target is not a cloud host, fall through to standalone.
			var apiErr *cloudclient.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
				if !standaloneReady {
					return nil, cloudErr
				}
			}
		}
	}

	if standaloneReady {
		devID, _, _, err := m.hostIdentity(ctx)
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
			DeviceID:     devID,
			TargetHostID: targetHostID,
			Protocol:     relay.ProtocolMTLS,
			TLSConfig:    tlsCfg,
		})
		if dErr != nil {
			return nil, wrapRelayDialStageError(dErr, false)
		}
		return conn, nil
	}
	if cloudErr != nil {
		return nil, cloudErr
	}
	return nil, errors.New("no cloud or standalone relay is configured")
}

func wrapCloudTicketStageError(err error) error {
	if err == nil {
		return nil
	}
	if cloudclient.IsDefinitiveAuthError(err) {
		return &p.TransportError{Stage: "cloud_auth_expired", Message: err.Error(), Err: err}
	}
	return &p.TransportError{Stage: "cloud_unreachable", Message: err.Error(), Err: err}
}

func wrapRelayDialStageError(err error, cloudMode bool) error {
	if err == nil {
		return nil
	}
	var rce relay.ConnectError
	if errors.As(err, &rce) {
		if rce.Status == http.StatusServiceUnavailable || strings.Contains(strings.ToLower(rce.Message), "offline") {
			return &p.TransportError{Stage: "host_offline", Message: rce.Message, Err: err}
		}
		return &p.TransportError{Stage: "relay_unreachable", Message: rce.Message, Err: err}
	}
	var rae relay.AuthError
	if errors.As(err, &rae) {
		if cloudMode {
			return &p.TransportError{Stage: "cloud_auth_expired", Message: rae.Message, Err: err}
		}
		return &p.TransportError{Stage: "relay_unreachable", Message: rae.Message, Err: err}
	}
	return &p.TransportError{Stage: "relay_unreachable", Message: err.Error(), Err: err}
}

// --- Zero-Code Cloud Device Sync, Local Chain Verification & Auto-Handshake ---

func (m *relayCloudManager) isVerifiedCloudDevice(ctx context.Context, accountID, deviceID string, pub ed25519.PublicKey) (cloudclient.Device, bool) {
	cfg := m.loadCloudConfig(ctx)
	if !cfg.Enabled || cfg.AccountID == "" || cfg.AccountID != accountID {
		return cloudclient.Device{}, false
	}
	m.mu.RLock()
	dev, ok := m.verifiedDevices[deviceID]
	m.mu.RUnlock()
	if ok && bytes.Equal(dev.PublicKey, pub) {
		return dev, true
	}
	// Refresh once on cache miss in case the peer was just endorsed.
	if _, err := m.SyncCloudDevices(ctx); err == nil {
		m.mu.RLock()
		dev, ok = m.verifiedDevices[deviceID]
		m.mu.RUnlock()
		if ok && bytes.Equal(dev.PublicKey, pub) {
			return dev, true
		}
	}
	return cloudclient.Device{}, false
}

// SyncCloudDevices fetches the account device list from lever-cloud, verifies
// every Ed25519 endorsement chain locally against the pinned root key, updates
// local trusted controllers, and hands off verified remote hosts to remote_peers.
func (m *relayCloudManager) SyncCloudDevices(ctx context.Context) ([]CloudDeviceView, error) {
	cfg := m.loadCloudConfig(ctx)
	if !cfg.Enabled || cfg.AccessToken == "" {
		return nil, errors.New("not signed in to Lever Cloud")
	}
	cli, err := m.cloudClientFor(ctx, cfg)
	if err != nil {
		return nil, err
	}
	res, err := cli.ListDevices(ctx)
	if err != nil {
		if cloudclient.IsDefinitiveAuthError(err) {
			m.mu.Lock()
			m.cloudSessionExpired = true
			m.mu.Unlock()
			m.purgeAllCloudDevices(ctx, cfg.AccountID)
		}
		return nil, err
	}

	pinnedRoot := ed25519.PublicKey(cfg.PinnedRootPub)
	verified := cloudclient.VerifyEndorsementChain(cfg.AccountID, res.Devices, pinnedRoot, time.Now().UTC())

	// Pin root public key and sync endorsement/policy metadata quietly so routine
	// sync never tears down the active Cloud Relay tunnel or overwrites rotated tokens.
	var newRootPub []byte
	if len(cfg.PinnedRootPub) != ed25519.PublicKeySize {
		for _, d := range verified {
			if d.IsRoot && len(d.PublicKey) == ed25519.PublicKeySize {
				newRootPub = append([]byte(nil), d.PublicKey...)
				break
			}
		}
	}
	me, meVerified := verified[cli.DeviceID]
	becameEndorsed := false
	_ = m.updateCloudConfigQuiet(ctx, func(cur *CloudConfig) bool {
		dirty := false
		if len(cur.PinnedRootPub) != ed25519.PublicKeySize && len(newRootPub) == ed25519.PublicKeySize {
			cur.PinnedRootPub = newRootPub
			dirty = true
		}
		if meVerified && (!cur.Endorsed || cur.IsRoot != me.IsRoot) {
			if !cur.Endorsed {
				becameEndorsed = true
			}
			cur.Endorsed = true
			cur.IsRoot = me.IsRoot
			dirty = true
		}
		if res.PolicyVersion > cur.PolicyVersion {
			cur.PolicyVersion = res.PolicyVersion
			dirty = true
		}
		cfg = *cur
		return dirty
	})
	if becameEndorsed {
		m.host.wakeDirectPush()
	}

	hostIDs := map[string]bool{}
	meInList := false
	views := make([]CloudDeviceView, 0, len(res.Devices))
	for _, d := range res.Devices {
		if d.ID == cli.DeviceID && d.RevokedAt == nil {
			meInList = true
		}
		_, isVer := verified[d.ID]
		if isVer && d.ID != cli.DeviceID && (d.Role == "workstation" || d.Role == "executor") {
			hostIDs[d.ID] = true
		}
		views = append(views, CloudDeviceView{
			Device:           d,
			VerifiedEndorsed: isVer,
			Current:          d.ID == cli.DeviceID,
			SafetyCode:       cloudclient.DeviceSafetyCode(d.ID, d.PublicKey),
		})
	}

	if cfg.Registered && !meInList && len(verified) > 0 {
		// A verified root chain is present on the control plane, yet this host
		// is no longer in the active device list (remotely revoked).
		_ = m.updateCloudConfigQuiet(ctx, func(cur *CloudConfig) bool {
			if !cur.Endorsed && !cur.IsRoot {
				return false
			}
			cur.Endorsed = false
			cur.IsRoot = false
			return true
		})
		m.purgeAllCloudDevices(ctx, cfg.AccountID)
		return views, nil
	}

	digest := cloudDevicesDigest(views)
	m.mu.Lock()
	hostIDsChanged := !maps.Equal(m.cloudHostIDs, hostIDs)
	m.verifiedDevices = verified
	m.cloudHostIDs = hostIDs
	m.lastDevices = append([]CloudDeviceView(nil), views...)
	devicesChanged := m.lastDevicesDigest != digest
	m.lastDevicesDigest = digest
	if meVerified {
		m.cloudDraining = me.Draining
		m.cloudDeviceName = strings.TrimSpace(me.Name)
	} else {
		for _, d := range res.Devices {
			if d.ID == cli.DeviceID {
				m.cloudDraining = d.Draining
				m.cloudDeviceName = strings.TrimSpace(d.Name)
				break
			}
		}
	}
	m.mu.Unlock()
	if hostIDsChanged && m.host != nil {
		select {
		case m.host.nodesChanged <- struct{}{}:
		default:
		}
	}
	if devicesChanged && m.host != nil && m.host.App != nil && m.host.App.Store != nil {
		_ = m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
			return store.Event(tx, model.Event{Type: "cloud-devices"})
		})
	}

	// Declaratively reconcile Cloud-managed trusted controllers against the
	// locally cryptographically verified device set. Any previously trusted
	// controller for cfg.AccountID that is absent from verified (revoked,
	// expired, or cascade-unendorsed) or whose key changed is purged locally,
	// while non-Cloud LAN/Hub controllers (cloud_account_id='') stay untouched.
	var staleIDs []string
	seenStale := map[string]bool{}
	addStale := func(id string) {
		if id != "" && id != cli.DeviceID && !seenStale[id] {
			seenStale[id] = true
			staleIDs = append(staleIDs, id)
		}
	}
	for _, d := range res.Devices {
		if d.RevokedAt != nil {
			addStale(d.ID)
		}
	}
	if scope, _, err := m.host.ensureDirectScope(ctx, true); err == nil {
		_ = m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
			for _, d := range verified {
				if d.ID == cli.DeviceID {
					continue
				}
				if err := saveCloudController(tx, scope, p.Identity{ID: d.ID, PublicKey: d.PublicKey}, d.Name, cfg.AccountID, cloudDeviceExpiresAtUnix(d)); err != nil {
					return err
				}
			}
			return nil
		})
		if cfg.AccountID != "" && len(verified) > 0 {
			if rows, qerr := m.host.App.Store.ReadDB().QueryContext(
				ctx,
				"SELECT controller, pub FROM remote_trusted_controllers WHERE hub=? AND space=? AND cloud_account_id=?",
				scope.HubID, scope.SpaceID, cfg.AccountID,
			); qerr == nil {
				for rows.Next() {
					var ctrlID string
					var pub []byte
					if rows.Scan(&ctrlID, &pub) == nil {
						v, ok := verified[ctrlID]
						if !ok || !bytes.Equal(pub, v.PublicKey) {
							addStale(ctrlID)
						}
					}
				}
				_ = rows.Close()
			}
		}
	}
	for _, staleID := range staleIDs {
		m.purgeRevokedCloudDevice(ctx, staleID)
	}
	if changedLeaseIDs := m.reconcileConnectLeasesWithDevices(verified); len(changedLeaseIDs) > 0 && m.host != nil {
		m.host.nodesMu.RLock()
		for _, id := range changedLeaseIDs {
			if n := m.host.nodes[id]; n != nil {
				n.wakeWatch()
			}
		}
		m.host.nodesMu.RUnlock()
	}

	// Attempt zero-code handshake with verified online cloud hosts so they appear in remote_peers,
	// and feed fresh LAN endpoint hints to lanclient so existing peers upgrade off Relay without mDNS.
	if cfg.Endorsed {
		for _, d := range verified {
			if d.ID == cli.DeviceID || (d.Role != "workstation" && d.Role != "executor") {
				continue
			}
			if len(d.LANHints) > 0 {
				m.rememberCloudPeerLANHints(d.ID, d.LANHints)
			}
			go m.ensureCloudPeerPaired(m.host.ctx, cfg.AccountID, d)
		}
	}
	// Newly verified sender public keys may unblock queued encrypted Dropbox items.
	m.triggerDropboxDrain()
	return views, nil
}

func cloudDeviceExpiresAtUnix(d cloudclient.Device) int64 {
	if d.EndorsementExp != nil {
		return d.EndorsementExp.UTC().Unix()
	}
	return 0
}

func cloudDevicesDigest(views []CloudDeviceView) string {
	if len(views) == 0 {
		return "empty"
	}
	parts := make([]string, 0, len(views))
	for _, v := range views {
		rev := "0"
		if v.RevokedAt != nil {
			rev = "1"
		}
		parts = append(parts, fmt.Sprintf("%s:%t:%s:%t:%t:%s", v.ID, v.VerifiedEndorsed, rev, v.Draining, v.Online, v.Name))
	}
	return strings.Join(parts, "|")
}

// purgeAllCloudDevices removes every locally cached trusted controller, peer
// tunnel, LAN realtime session, and WebE2EE session associated with accountID
// (leaving independently paired LAN/Hub controllers intact).
func (m *relayCloudManager) purgeAllCloudDevices(ctx context.Context, accountID string) {
	m.mu.Lock()
	m.verifiedDevices = nil
	m.cloudHostIDs = nil
	m.mu.Unlock()
	if strings.TrimSpace(accountID) == "" {
		return
	}
	scopeID := m.host.directScopeID()
	var ids []string
	if rows, err := m.host.App.Store.ReadDB().QueryContext(
		ctx,
		"SELECT controller FROM remote_trusted_controllers WHERE hub=? AND space=? AND cloud_account_id=?",
		scopeID, scopeID, accountID,
	); err == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && id != "" {
				ids = append(ids, id)
			}
		}
		_ = rows.Close()
	}
	for _, id := range ids {
		m.purgeRevokedCloudDevice(ctx, id)
	}
}

func (m *relayCloudManager) purgeRevokedCloudDevice(ctx context.Context, targetID string) {
	if targetID == "" || targetID == m.host.App.Store.DeviceID {
		return
	}
	scopeID := m.host.directScopeID()
	var hadLocal bool
	_ = m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if res, err := tx.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?", scopeID, scopeID, targetID); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				hadLocal = true
			}
		}
		if res, err := tx.Exec("DELETE FROM remote_peers WHERE node_id=?", targetID); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				hadLocal = true
			}
		}
		return nil
	})
	m.host.nodesMu.Lock()
	if n := m.host.nodes[targetID]; n != nil {
		n.cancel()
		delete(m.host.nodes, targetID)
		hadLocal = true
	}
	m.host.nodesMu.Unlock()
	m.host.disconnectPeerRealtime(scopeID, scopeID, targetID)
	m.host.closeWebE2EESessions(model.SharedScope{HubID: scopeID, SpaceID: scopeID}, targetID, webE2EEGoAwayRevoked, "device revoked")
	if hadLocal {
		m.host.reload()
	}
}

func (m *relayCloudManager) ensureCloudPeerPaired(parent context.Context, accountID string, target cloudclient.Device) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()

	// Skip if already paired in remote_peers with a non-SSH native route.
	// An existing ssh:// peer is intentionally upgraded to native Cloud routing.
	var existingGrant, existingAddr string
	if err := m.host.App.Store.DB.QueryRowContext(ctx, "SELECT grant, address FROM remote_peers WHERE node_id=?", target.ID).Scan(&existingGrant, &existingAddr); err == nil && existingGrant != "" && !p.IsSSHAddr(existingAddr) {
		return
	}
	_, _ = m.pairCloudPeerViaRelay(ctx, accountID, target, "")
}

// pairCloudPeerViaRelay performs a zero-code Ed25519 Cloud handshake with
// target over Blind Relay, persists the DirectPairReceipt in remote_peers
// (replacing any legacy ssh:// route), and returns the receipt.
func (m *relayCloudManager) pairCloudPeerViaRelay(ctx context.Context, accountID string, target cloudclient.Device, displayName string) (p.DirectPairReceipt, error) {
	var zero p.DirectPairReceipt
	devID, priv, pub, err := m.hostIdentity(ctx)
	if err != nil {
		return zero, err
	}
	name, _ := os.Hostname()
	if name == "" {
		name = "Lever"
	}
	ts := time.Now().UTC().Unix()
	in := CloudHandshakeInput{
		AccountID: accountID,
		DeviceID:  devID,
		Name:      name,
		PublicKey: pub,
		Timestamp: ts,
		Signature: ed25519.Sign(priv, cloudHandshakeMessage(accountID, target.ID, devID, pub, ts)),
	}
	raw, _ := json.Marshal(in)

	// Dial target Host over Blind Relay using TLS 1.3 pinned to target.PublicKey.
	tr := &http.Transport{
		DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
			return m.dialPeerViaRelay(dCtx, target.ID)
		},
		DisableKeepAlives: true,
		TLSClientConfig:   p.LANTLSConfig(target.PublicKey),
	}
	httpCli := &http.Client{Timeout: 10 * time.Second, Transport: tr}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://relay-peer.invalid/cloud-handshake", bytes.NewReader(raw))
	if err != nil {
		return zero, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpCli.Do(req)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return zero, fmt.Errorf("cloud handshake failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var receipt p.DirectPairReceipt
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&receipt); err != nil {
		return zero, err
	}
	if receipt.LANAddr == "" || isLoopbackPeerAddr(receipt.LANAddr) {
		if len(target.LANHints) > 0 && !isLoopbackPeerAddr(target.LANHints[0]) {
			receipt.LANAddr = target.LANHints[0]
		} else {
			receipt.LANAddr = p.RelayAddrPrefix + target.ID
		}
	}
	if strings.TrimSpace(displayName) != "" {
		receipt.Host.Name = strings.TrimSpace(displayName)
	} else if strings.TrimSpace(target.Name) != "" {
		receipt.Host.Name = strings.TrimSpace(target.Name)
	}
	if err := m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
		return savePeer(tx, receipt)
	}); err != nil {
		return zero, err
	}
	if m.host.sshPool != nil {
		m.host.sshPool.Reset(target.ID)
	}
	m.host.reload()
	return receipt, nil
}

// handleCloudHandshake is served inside Host.ServeLAN on POST /cloud-handshake.
// It verifies that the calling device belongs to our Cloud account with a
// locally verified Ed25519 endorsement chain, and issues a standard revocable
// DirectPairReceipt without needing a one-time pairing code.
func (h *Host) handleCloudHandshake(w http.ResponseWriter, r *http.Request, body []byte) {
	var in CloudHandshakeInput
	if err := p.Decode(body, &in); err != nil {
		http.Error(w, "invalid cloud handshake", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	if in.Timestamp < now.Unix()-300 || in.Timestamp > now.Unix()+300 || len(in.PublicKey) != ed25519.PublicKeySize || len(in.Signature) != ed25519.SignatureSize {
		http.Error(w, "invalid cloud handshake signature or clock skew", http.StatusUnauthorized)
		return
	}
	msg := cloudHandshakeMessage(in.AccountID, h.App.Store.DeviceID, in.DeviceID, ed25519.PublicKey(in.PublicKey), in.Timestamp)
	if !ed25519.Verify(ed25519.PublicKey(in.PublicKey), msg, in.Signature) {
		http.Error(w, "invalid cloud handshake signature", http.StatusUnauthorized)
		return
	}
	if h.relayCloud == nil {
		http.Error(w, "cloud handshake unavailable", http.StatusServiceUnavailable)
		return
	}
	dev, ok := h.relayCloud.isVerifiedCloudDevice(r.Context(), in.AccountID, in.DeviceID, ed25519.PublicKey(in.PublicKey))
	if !ok {
		http.Error(w, "device is not cryptographically endorsed in this cloud account", http.StatusForbidden)
		return
	}
	_, priv, pub, err := h.relayCloud.hostIdentity(r.Context())
	if err != nil {
		http.Error(w, "host identity unavailable", http.StatusInternalServerError)
		return
	}
	scope, _, err := h.ensureDirectScope(r.Context(), true)
	if err != nil {
		http.Error(w, "failed to prepare direct scope", http.StatusInternalServerError)
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = dev.Name
	}
	if name == "" {
		name = "Lever"
	}
	var policy int64
	if err := h.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT policy FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&policy); err != nil {
			return err
		}
		return saveCloudController(tx, scope, p.Identity{ID: in.DeviceID, PublicKey: in.PublicKey}, name, in.AccountID, cloudDeviceExpiresAtUnix(dev))
	}); err != nil {
		http.Error(w, "failed to save cloud controller trust", http.StatusInternalServerError)
		return
	}
	hostID := p.Identity{ID: h.App.Store.DeviceID, PublicKey: pub}
	grant := p.IssueGrant(p.Grant{
		HubID:      scope.HubID,
		SpaceID:    scope.SpaceID,
		UserID:     "local",
		Controller: p.Identity{ID: in.DeviceID, PublicKey: in.PublicKey},
		Host:       hostID,
		Policy:     policy,
		Expires:    time.Now().Unix() - 1,
	}, priv)
	hostName, _ := os.Hostname()
	if hostName == "" {
		hostName = "Lever"
	}
	h.mu.Lock()
	lanAddr := h.lanAddr
	h.mu.Unlock()
	if isLoopbackPeerAddr(lanAddr) {
		lanAddr = ""
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(p.DirectPairReceipt{
		Membership: p.Membership{
			Hub:      hostID,
			SpaceID:  scope.SpaceID,
			UserID:   "local",
			DeviceID: in.DeviceID,
			Role:     p.Controller,
		},
		Grant: grant,
		Host: p.Device{
			Identity: hostID,
			SpaceID:  scope.SpaceID,
			Name:     hostName,
			Role:     p.Workstation,
			Platform: runtime.GOOS,
			Online:   true,
		},
		LANAddr: lanAddr,
	})
}

// --- Zero-Knowledge Encrypted Offline Dropbox (Pull on Host / Push from Client) ---

func (m *relayCloudManager) httpClientForRelay(tlsPin string) *http.Client {
	if tlsPin != "" {
		return p.PinnedClient(tlsPin)
	}
	return m.httpClient
}

func (m *relayCloudManager) lookupSenderPublicKey(ctx context.Context, senderDeviceID string) (ed25519.PublicKey, bool) {
	now := time.Now().UTC()
	m.mu.RLock()
	if dev, ok := m.verifiedDevices[senderDeviceID]; ok &&
		len(dev.PublicKey) == ed25519.PublicKeySize &&
		(dev.EndorsementExp == nil || dev.EndorsementExp.After(now)) {
		m.mu.RUnlock()
		return ed25519.PublicKey(dev.PublicKey), true
	}
	m.mu.RUnlock()
	scopeID := m.host.directScopeID()
	var pub []byte
	if err := m.host.App.Store.DB.QueryRowContext(
		ctx,
		"SELECT pub FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=? AND (expires_at=0 OR expires_at>?) LIMIT 1",
		scopeID, scopeID, senderDeviceID, now.Unix(),
	).Scan(&pub); err == nil && len(pub) == ed25519.PublicKeySize {
		return ed25519.PublicKey(pub), true
	}
	return nil, false
}

func (m *relayCloudManager) setDropboxTarget(slot string, target *dropboxDrainTarget) {
	m.dropboxMu.Lock()
	if m.dropboxTargets == nil {
		m.dropboxTargets = map[string]*dropboxDrainTarget{}
	}
	if target == nil {
		delete(m.dropboxTargets, slot)
		if len(m.dropboxTargets) == 0 && m.dropboxRetry != nil {
			m.dropboxRetry.Stop()
			m.dropboxRetry = nil
			m.dropboxRetryStep = 0
		}
	} else {
		m.dropboxTargets[slot] = target
	}
	m.dropboxMu.Unlock()
}

func (m *relayCloudManager) triggerDropboxDrain() {
	m.dropboxMu.Lock()
	if len(m.dropboxTargets) == 0 {
		m.dropboxMu.Unlock()
		return
	}
	if m.dropboxRetry != nil {
		m.dropboxRetry.Stop()
		m.dropboxRetry = nil
	}
	if m.dropboxRunning {
		m.dropboxDirty = true
		m.dropboxMu.Unlock()
		return
	}
	m.dropboxRunning = true
	m.dropboxDirty = false
	m.dropboxMu.Unlock()
	go m.runDropboxDrainLoop()
}

func (m *relayCloudManager) runDropboxDrainLoop() {
	for {
		m.dropboxMu.Lock()
		targets := make([]*dropboxDrainTarget, 0, len(m.dropboxTargets))
		for _, t := range m.dropboxTargets {
			if t != nil && t.ctx.Err() == nil {
				targets = append(targets, t)
			}
		}
		m.dropboxMu.Unlock()

		needsRetry := false
		for _, t := range targets {
			if t.ctx.Err() != nil {
				continue
			}
			dCtx, cancel := context.WithTimeout(t.ctx, 60*time.Second)
			ticket, err := t.ticketFn(dCtx)
			if err != nil {
				cancel()
				if t.ctx.Err() == nil {
					needsRetry = true
				}
				continue
			}
			incomplete := m.drainDropbox(dCtx, t.endpoint, t.tlsPin, ticket, t.deviceID)
			cancel()
			if incomplete && t.ctx.Err() == nil {
				needsRetry = true
			}
		}

		m.dropboxMu.Lock()
		if m.dropboxDirty {
			m.dropboxDirty = false
			m.dropboxRetryStep = 0
			m.dropboxMu.Unlock()
			continue
		}
		m.dropboxRunning = false
		if needsRetry && len(m.dropboxTargets) > 0 && m.dropboxRetryStep < maxDropboxRetries {
			delay := min(5*time.Second<<min(m.dropboxRetryStep, 4), 60*time.Second)
			m.dropboxRetryStep++
			if m.dropboxRetry != nil {
				m.dropboxRetry.Stop()
			}
			m.dropboxRetry = time.AfterFunc(delay, func() {
				m.triggerDropboxDrain()
			})
		} else {
			m.dropboxRetryStep = 0
		}
		m.dropboxMu.Unlock()
		return
	}
}

func (m *relayCloudManager) drainDropbox(ctx context.Context, endpoint, tlsPin, ticket, deviceID string) bool {
	m.dropboxExecMu.Lock()
	defer m.dropboxExecMu.Unlock()

	_, priv, _, err := m.hostIdentity(ctx)
	if err != nil {
		return true
	}
	cli := m.httpClientForRelay(tlsPin)
	baseURL := strings.TrimRight(endpoint, "/")
	deleteItem := func(id string) {
		delCtx := ctx
		var delCancel context.CancelFunc
		if delCtx.Err() != nil {
			delCtx, delCancel = context.WithTimeout(context.Background(), 5*time.Second)
			defer delCancel()
		}
		delReq, err := http.NewRequestWithContext(delCtx, http.MethodDelete, baseURL+"/relay/v1/dropbox/"+url.PathEscape(id), nil)
		if err != nil {
			return
		}
		delReq.Header.Set("Authorization", "Bearer "+ticket)
		delReq.Header.Set("X-Lever-Device-ID", deviceID)
		if delResp, derr := cli.Do(delReq); derr == nil {
			_ = delResp.Body.Close()
		}
	}

	listReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/relay/v1/dropbox", nil)
	if err != nil {
		return true
	}
	listReq.Header.Set("Authorization", "Bearer "+ticket)
	listReq.Header.Set("X-Lever-Device-ID", deviceID)
	listResp, err := cli.Do(listReq)
	if err != nil || listResp.StatusCode != http.StatusOK {
		if listResp != nil {
			_ = listResp.Body.Close()
		}
		return true
	}
	var listed struct {
		Items []relay.DropboxItem `json:"items"`
	}
	decodeErr := json.NewDecoder(listResp.Body).Decode(&listed)
	_ = listResp.Body.Close()
	if decodeErr != nil {
		return true
	}

	needsRetry := false
	for _, item := range listed.Items {
		if ctx.Err() != nil {
			return true
		}
		senderPub, ok := m.lookupSenderPublicKey(ctx, item.SenderDeviceID)
		if !ok {
			needsRetry = true
			continue
		}
		getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/relay/v1/dropbox/"+url.PathEscape(item.ID), nil)
		if err != nil {
			needsRetry = true
			continue
		}
		getReq.Header.Set("Authorization", "Bearer "+ticket)
		getReq.Header.Set("X-Lever-Device-ID", deviceID)
		getResp, err := cli.Do(getReq)
		if err != nil {
			needsRetry = true
			continue
		}
		if getResp.StatusCode == http.StatusNotFound {
			_ = getResp.Body.Close()
			continue
		}
		if getResp.StatusCode != http.StatusOK {
			_ = getResp.Body.Close()
			needsRetry = true
			continue
		}
		expectedLen := getResp.ContentLength
		ciphertext, err := io.ReadAll(io.LimitReader(getResp.Body, 21<<20))
		_ = getResp.Body.Close()
		if err != nil || (expectedLen >= 0 && int64(len(ciphertext)) != expectedLen) {
			needsRetry = true
			continue
		}
		aad := []byte(item.SenderDeviceID + "->" + deviceID + ":" + item.Kind)
		plain, err := cloudclient.OpenDropboxPayload(priv, senderPub, aad, ciphertext)
		if err != nil {
			// Sender key is verified and payload arrived intact; delete permanently
			// undecryptable poison items so they cannot starve the queue for 7 days.
			deleteItem(item.ID)
			continue
		}
		var env DropboxEnvelope
		if err := json.Unmarshal(plain, &env); err != nil {
			deleteItem(item.ID)
			continue
		}
		if !m.applyDropboxEnvelope(ctx, dropboxDedupID(item.SenderDeviceID, env, ciphertext), item.SenderDeviceID, env) {
			needsRetry = true
			continue
		}
		deleteItem(item.ID)
	}
	return needsRetry
}

func (m *relayCloudManager) applyDropboxEnvelope(ctx context.Context, dedupID, senderDeviceID string, env DropboxEnvelope) bool {
	now := time.Now().UTC().Unix()
	if env.Timestamp <= 0 ||
		env.Timestamp < now-int64(dropboxMaxPastAge/time.Second) ||
		env.Timestamp > now+int64(dropboxMaxFutureSkew/time.Second) {
		return true
	}
	scopeID := m.host.directScopeID()
	if dedupID != "" {
		var existing string
		if err := m.host.App.Store.DB.QueryRowContext(ctx, "SELECT result FROM remote_mailbox WHERE hub=? AND space=? AND id=?", scopeID, scopeID, dedupID).Scan(&existing); err == nil {
			return true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false
		}
	}
	scope := model.SharedScope{HubID: scopeID, SpaceID: scopeID}
	actor := peerActor{scope: scope, user: "local", device: senderDeviceID}
	switch env.Kind {
	case "cursor":
		pp, err := m.host.peerPolicy(ctx, actor)
		if err != nil {
			// A missing grant is final. A failed lookup must not acknowledge the item.
			return errors.Is(err, sql.ErrNoRows)
		}
		if !pp.level.Allows(p.AccessChat) {
			return true
		}
		if len(env.SyncMutations) > 0 && len(env.SyncMutations) <= 200 {
			for _, mutation := range env.SyncMutations {
				if mutation.ID <= 0 {
					return true // malformed envelopes cannot succeed on redelivery
				}
			}
			_, err := m.host.App.ApplySyncMutations(ctx, scope, senderDeviceID, env.SyncMutations, func(ctx context.Context, tx *sql.Tx, sessionID string) (bool, error) {
				var visible bool
				query := "SELECT EXISTS(SELECT 1 FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.id=?1 AND ((" + sharedChatCond("?2", "?3") + ") OR (" + personalPeerChatCond("?2", "?3") + ")"
				args := []any{sessionID, scopeID, scopeID}
				if senderDeviceID != "" {
					query += " OR (" + controllerPeerChatCond("?2", "?3", "?4") + ")"
					args = append(args, senderDeviceID)
				}
				query += "))"
				err := tx.QueryRowContext(ctx, query, args...).Scan(&visible)
				return visible, err
			})
			if err != nil {
				// Do not deduplicate or delete an envelope whose transaction rolled back.
				return false
			}
		}
		if len(env.ReadMarks) > 0 && len(env.ReadMarks) <= 500 {
			if err := m.host.markScopeSessionsRead(ctx, scopeID, scopeID, senderDeviceID, env.ReadMarks); err != nil {
				return false
			}
		}
		if len(env.ClearMarks) > 0 && len(env.ClearMarks) <= 500 {
			if err := m.host.markScopeSessionsCleared(ctx, scopeID, scopeID, senderDeviceID, env.ClearMarks); err != nil {
				return false
			}
		}
		if len(env.PinMarks) > 0 && len(env.PinMarks) <= 500 {
			if err := m.host.markScopeSessionsPinned(ctx, scopeID, scopeID, senderDeviceID, env.PinMarks); err != nil {
				return false
			}
		}
		if dedupID != "" {
			_, _ = m.host.App.Store.DB.ExecContext(ctx, "INSERT OR IGNORE INTO remote_mailbox VALUES(?,?,?,?)", scopeID, scopeID, dedupID, `{"status":"applied"}`)
		}
		return true
	case "mailbox":
		if !p.MailboxAllows(env.Method, env.Path) {
			return true
		}
		status, body := m.host.servePeerRecorded(ctx, actor, env.Method, env.Path, env.Body)
		if status >= 500 {
			// Keep the encrypted item in the relay dropbox so a transient error can retry.
			return false
		}
		outcome := struct {
			Status string          `json:"status"`
			Result p.MailboxResult `json:"result"`
		}{
			Status: "rejected",
			Result: p.MailboxResult{Status: status, Body: body},
		}
		switch {
		case status < 300:
			outcome.Status = "applied"
		case status == http.StatusConflict && env.Method == http.MethodPut && bytes.Contains(body, []byte(`"task_note_version"`)):
			copyID, err := m.host.keepNoteCopy(ctx, dedupID, env.Body)
			if err != nil {
				return false
			}
			outcome.Status = "conflict"
			outcome.Result.CopyID = copyID
		}
		if dedupID != "" {
			_, _ = m.host.App.Store.DB.ExecContext(ctx, "INSERT OR IGNORE INTO remote_mailbox VALUES(?,?,?,?)", scopeID, scopeID, dedupID, store.JSON(outcome))
		}
		return true
	default:
		return true
	}
}

// EnqueueDropbox encrypts env end-to-end with ECDH (localPriv + targetHostPub)
// and stores the opaque ciphertext in the target Host's Relay dropbox.
func (m *relayCloudManager) EnqueueDropbox(ctx context.Context, targetHostID string, targetHostPub ed25519.PublicKey, env DropboxEnvelope) error {
	return m.enqueueDropboxWithReplaceKey(ctx, targetHostID, targetHostPub, env, "")
}

func (m *relayCloudManager) enqueueDropboxWithReplaceKey(ctx context.Context, targetHostID string, targetHostPub ed25519.PublicKey, env DropboxEnvelope, replaceSlot string) error {
	devID, priv, _, err := m.hostIdentity(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(env.MessageID) == "" {
		env.MessageID = uuid.NewString()
	}
	if env.Kind == "" {
		env.Kind = "mailbox"
	}
	if env.Timestamp == 0 {
		env.Timestamp = time.Now().UTC().Unix()
	}
	slot := strings.TrimSpace(replaceSlot)
	if slot == "" && env.Kind == "mailbox" {
		slot = p.MailboxReplaceSlot(env.Method, env.Path, env.Body)
	}
	var replaceKey string
	if slot != "" {
		if derived, derr := cloudclient.DeriveDropboxReplaceKey(priv, targetHostPub, slot); derr == nil {
			replaceKey = derived
		}
	}
	plain, err := json.Marshal(env)
	if err != nil {
		return err
	}
	aad := []byte(devID + "->" + targetHostID + ":" + env.Kind)
	ciphertext, err := cloudclient.SealDropboxPayload(priv, targetHostPub, aad, plain)
	if err != nil {
		return err
	}

	var endpoint, tlsPin, ticket string
	var cloudCli *cloudclient.Client
	usedCloud := false
	ccfg := m.loadCloudConfig(ctx)
	if ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered {
		if cli, cerr := m.cloudClientFor(ctx, ccfg); cerr == nil {
			if ct, terr := m.getFreshConnectTicketForDropbox(ctx, cli, targetHostID); terr == nil {
				endpoint = connectTicketRoute(ct).endpoint
				tlsPin = ccfg.RelayTLSPin
				ticket = ct.Ticket
				cloudCli = cli
				usedCloud = true
			}
		}
	}
	if endpoint == "" {
		rcfg := m.loadRelayConfig(ctx)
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
		req.Header.Set("X-Lever-Device-ID", devID)
		req.Header.Set("X-Lever-Dropbox-Kind", env.Kind)
		if replaceKey != "" {
			req.Header.Set(p.HeaderDropboxReplaceKey, replaceKey)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := m.httpClientForRelay(pin).Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp.StatusCode, "", nil
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return resp.StatusCode, strings.TrimSpace(string(msg)), nil
	}

	status, msg, err := uploadTo(endpoint, tlsPin, ticket)
	if usedCloud && cloudCli != nil && !errors.Is(ctx.Err(), context.Canceled) {
		isAuth := err == nil && (status == http.StatusUnauthorized || status == http.StatusForbidden)
		isTransient := err != nil || status >= http.StatusInternalServerError
		if isAuth || isTransient {
			failed := failedLeaseDial{ticket: ticket, auth: isAuth}
			if fresh, fErr := m.getOrMintConnectTicket(ctx, cloudCli, targetHostID, &failed); fErr == nil && ctx.Err() == nil {
				freshEndpoint := connectTicketRoute(fresh).endpoint
				if isAuth || freshEndpoint != endpoint {
					endpoint = freshEndpoint
					ticket = fresh.Ticket
					status, msg, err = uploadTo(endpoint, tlsPin, ticket)
				}
			}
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

// tryEnqueueOfflineDropbox seals and uploads offline-safe writes to the target
// Host's encrypted Relay dropbox when a direct/relay peer is offline.
// Monotonic cursor writes (/sessions/read, /sessions/cleared, /sessions/pinned)
// are always allowed; stateful MailboxAllows writes require explicit caller opt-in
// (allowMailbox) so unadapted callers never decode synthetic 202 queued replies as entities.
func (m *relayCloudManager) tryEnqueueOfflineDropbox(ctx context.Context, targetHostID string, targetHostPub ed25519.PublicKey, method, routePath string, body []byte, allowMailbox bool, msgID, replaceSlot string) bool {
	if targetHostID == "" || len(targetHostPub) != ed25519.PublicKeySize || !m.host.canDialRelayPeer(targetHostID) {
		return false
	}
	cleanPath := routePath
	if idx := strings.IndexByte(cleanPath, '?'); idx >= 0 {
		cleanPath = cleanPath[:idx]
	}
	if !strings.HasPrefix(cleanPath, "/") {
		cleanPath = "/" + cleanPath
	}
	var env DropboxEnvelope
	switch {
	case method == http.MethodPost && cleanPath == "/sessions/read":
		var in struct {
			Items []p.ReadMark `json:"items"`
		}
		if err := json.Unmarshal(body, &in); err != nil || len(in.Items) == 0 {
			return false
		}
		env = DropboxEnvelope{MessageID: strings.TrimSpace(msgID), Kind: "cursor", ReadMarks: in.Items}
	case method == http.MethodPost && cleanPath == "/sessions/cleared":
		var in struct {
			Items []p.ClearMark `json:"items"`
		}
		if err := json.Unmarshal(body, &in); err != nil || len(in.Items) == 0 {
			return false
		}
		env = DropboxEnvelope{MessageID: strings.TrimSpace(msgID), Kind: "cursor", ClearMarks: in.Items}
	case method == http.MethodPost && cleanPath == "/sessions/pinned":
		var in struct {
			Items []model.PinMark `json:"items"`
		}
		if err := json.Unmarshal(body, &in); err != nil || len(in.Items) == 0 {
			return false
		}
		env = DropboxEnvelope{MessageID: strings.TrimSpace(msgID), Kind: "cursor", PinMarks: in.Items}
	case method == http.MethodPost && cleanPath == "/sync/mutations":
		var in model.SyncMutationsRequest
		if err := json.Unmarshal(body, &in); err != nil || len(in.Mutations) == 0 {
			return false
		}
		env = DropboxEnvelope{MessageID: strings.TrimSpace(msgID), Kind: "cursor", SyncMutations: in.Mutations}
	case allowMailbox && p.MailboxAllows(method, cleanPath):
		env = DropboxEnvelope{MessageID: strings.TrimSpace(msgID), Kind: "mailbox", Method: method, Path: routePath, Body: append([]byte(nil), body...)}
	default:
		return false
	}
	dbCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return m.enqueueDropboxWithReplaceKey(dbCtx, targetHostID, targetHostPub, env, replaceSlot) == nil
}

// --- Status & Management Actions ---

func (h *Host) cloudDraining() bool {
	if h == nil || h.relayCloud == nil {
		return false
	}
	h.relayCloud.mu.RLock()
	draining := h.relayCloud.cloudDraining
	h.relayCloud.mu.RUnlock()
	return draining
}

func (h *Host) cloudDeviceName() string {
	if h == nil || h.relayCloud == nil {
		return ""
	}
	h.relayCloud.mu.RLock()
	name := h.relayCloud.cloudDeviceName
	h.relayCloud.mu.RUnlock()
	return name
}

func (m *relayCloudManager) setStandaloneStatus(online bool, transport, errMsg string) {
	m.mu.Lock()
	m.standaloneOnline = online
	m.standaloneTrans = transport
	m.standaloneErr = errMsg
	m.mu.Unlock()
}

func (m *relayCloudManager) setCloudStatus(online bool, transport, relayID, relayEndpoint, errMsg string) {
	m.mu.Lock()
	m.cloudOnline = online
	m.cloudTrans = transport
	m.cloudRelayID = relayID
	m.cloudRelayEndpoint = relayEndpoint
	m.cloudErr = errMsg
	m.mu.Unlock()
}

func (m *relayCloudManager) RelayStatus(ctx context.Context) RelayStatus {
	cfg := m.loadRelayConfig(ctx)
	m.mu.RLock()
	online, trans, errMsg := m.standaloneOnline, m.standaloneTrans, m.standaloneErr
	m.mu.RUnlock()
	return RelayStatus{
		Enabled:   cfg.Enabled,
		Endpoint:  cfg.Endpoint,
		QUICPort:  cfg.QUICPort,
		TLSPin:    cfg.TLSPin,
		HasSecret: cfg.Secret != "",
		Online:    online,
		Transport: trans,
		Error:     errMsg,
		DeviceID:  m.host.App.Store.DeviceID,
	}
}

func (m *relayCloudManager) AuthProvidersCached(ctx context.Context, controlPlaneURL string) (cloudclient.AuthProvidersResult, error) {
	cfg := m.loadCloudConfig(ctx)
	if strings.TrimSpace(controlPlaneURL) != "" {
		validated, err := cloudclient.ValidateControlPlaneURL(controlPlaneURL)
		if err != nil {
			return cloudclient.AuthProvidersResult{}, err
		}
		cfg.ControlPlaneURL = validated
	}
	m.mu.RLock()
	if m.lastProviders != nil && m.lastProvidersURL == cfg.ControlPlaneURL && time.Since(m.lastProvidersAt) < 5*time.Minute {
		cached := *m.lastProviders
		m.mu.RUnlock()
		return cached, nil
	}
	m.mu.RUnlock()
	cli, err := m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
	if err != nil {
		return cloudclient.AuthProvidersResult{}, err
	}
	res, err := cli.AuthProviders(ctx)
	if err != nil {
		m.mu.RLock()
		if m.lastProviders != nil && m.lastProvidersURL == cfg.ControlPlaneURL {
			cached := *m.lastProviders
			m.mu.RUnlock()
			return cached, nil
		}
		m.mu.RUnlock()
		return cloudclient.AuthProvidersResult{}, err
	}
	m.mu.Lock()
	cp := res
	m.lastProviders = &cp
	m.lastProvidersURL = cfg.ControlPlaneURL
	m.lastProvidersAt = time.Now()
	m.mu.Unlock()
	return res, nil
}

func (m *relayCloudManager) CloudStatus(ctx context.Context) CloudStatus {
	return m.CloudStatusWithOptions(ctx, true, false)
}

func (m *relayCloudManager) CloudStatusWithOptions(ctx context.Context, includeSecurity, cachedOnly bool) CloudStatus {
	cfg := m.loadCloudConfig(ctx)
	m.mu.RLock()
	online, trans, rid, rep, errMsg := m.cloudOnline, m.cloudTrans, m.cloudRelayID, m.cloudRelayEndpoint, m.cloudErr
	sessExpired := m.cloudSessionExpired
	ent := m.lastEntitlements
	cachedDevices := append([]CloudDeviceView(nil), m.lastDevices...)
	cachedIdentities := append([]cloudclient.AuthIdentity(nil), m.lastIdentities...)
	cachedSessions := append([]cloudclient.SessionInfo(nil), m.lastSessions...)
	freshPrimary := m.lastFreshPrimaryAuth
	ephemeral := m.lastEphemeral
	m.mu.RUnlock()
	var createdPtr *time.Time
	if !cfg.CreatedAt.IsZero() {
		t := cfg.CreatedAt
		createdPtr = &t
	}
	st := CloudStatus{
		Enabled:          cfg.Enabled,
		SignedIn:         cfg.AccessToken != "",
		ControlPlaneURL:  cfg.ControlPlaneURL,
		Email:            cfg.Email,
		DisplayName:      cfg.DisplayName,
		Avatar:           cfg.Avatar,
		CreatedAt:        createdPtr,
		AccountID:        cfg.AccountID,
		DeviceID:         m.host.App.Store.DeviceID,
		Registered:       cfg.Registered,
		IsRoot:           cfg.IsRoot,
		Endorsed:         cfg.Endorsed,
		Online:           online,
		Transport:        trans,
		RelayID:          rid,
		RelayEndpoint:    rep,
		PreferredRegion:  cfg.PreferredRegion,
		CustomRelayURL:   cfg.CustomRelayURL,
		RelayTLSPin:      cfg.RelayTLSPin,
		Error:            errMsg,
		SessionExpired:   sessExpired,
		Cached:           cachedOnly,
		PolicyVersion:    cfg.PolicyVersion,
		FreshPrimaryAuth: freshPrimary,
		Ephemeral:        ephemeral,
		Entitlements:     ent,
		Devices:          cachedDevices,
		Identities:       cachedIdentities,
		Sessions:         cachedSessions,
	}
	if cachedOnly || !cfg.Enabled || cfg.AccessToken == "" {
		return st
	}
	if cli, err := m.cloudClientFor(ctx, cfg); err == nil {
		var (
			wg        sync.WaitGroup
			freshAcc  cloudclient.Account
			freshEnt  cloudclient.Entitlements
			freshSess *cloudclient.MeSessionMeta
			meOK      bool
			views     []CloudDeviceView
			viewsOK   bool
			ids       []cloudclient.AuthIdentity
			idsOK     bool
			sessions  []cloudclient.SessionInfo
			sessOK    bool
			authErr   error
			authErrMu sync.Mutex
		)
		recordAuthErr := func(err error) {
			if cloudclient.IsDefinitiveAuthError(err) {
				authErrMu.Lock()
				if authErr == nil {
					authErr = err
				}
				authErrMu.Unlock()
			}
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			accRes, entRes, sessRes, err := cli.MeFull(ctx)
			if err == nil {
				freshAcc = accRes
				freshEnt = entRes
				freshSess = sessRes
				meOK = true
			} else {
				recordAuthErr(err)
			}
		}()
		go func() {
			defer wg.Done()
			v, err := m.SyncCloudDevices(ctx)
			if err == nil {
				views = v
				viewsOK = true
			} else {
				recordAuthErr(err)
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
					recordAuthErr(err)
				}
			}()
			go func() {
				defer wg.Done()
				res, err := cli.ListSessions(ctx)
				if err == nil {
					sessions = res
					sessOK = true
				} else {
					recordAuthErr(err)
				}
			}()
		}
		wg.Wait()
		if authErr != nil {
			st.SessionExpired = true
			if st.Error == "" {
				st.Error = authErr.Error()
			}
			m.mu.Lock()
			m.cloudSessionExpired = true
			m.mu.Unlock()
		}
		if meOK && cfg.AccountID != "" && freshAcc.ID != "" && freshAcc.ID != cfg.AccountID {
			slog.Warn("ignoring /v1/me profile for mismatched account", "expected", cfg.AccountID, "got", freshAcc.ID)
			if st.Error == "" {
				st.Error = "cloud session account mismatch"
			}
			meOK = false
		}
		if meOK {
			st.SessionExpired = false
			st.Entitlements = &freshEnt
			if freshAcc.Email != "" {
				st.Email = freshAcc.Email
			}
			st.DisplayName = freshAcc.DisplayName
			st.Avatar = freshAcc.Avatar
			if !freshAcc.CreatedAt.IsZero() {
				t := freshAcc.CreatedAt
				st.CreatedAt = &t
			}
			if freshSess != nil {
				st.FreshPrimaryAuth = freshSess.FreshPrimaryAuth
				st.Ephemeral = freshSess.Ephemeral
			}
			_ = m.updateCloudConfigQuiet(ctx, func(cur *CloudConfig) bool {
				if cur.AccountID != "" && freshAcc.ID != "" && freshAcc.ID != cur.AccountID {
					return false
				}
				changed := false
				if freshAcc.Email != "" && cur.Email != freshAcc.Email {
					cur.Email = freshAcc.Email
					changed = true
				}
				if cur.DisplayName != freshAcc.DisplayName {
					cur.DisplayName = freshAcc.DisplayName
					changed = true
				}
				if !sameAccountAvatar(cur.Avatar, freshAcc.Avatar) {
					cur.Avatar = freshAcc.Avatar
					changed = true
				}
				if !freshAcc.CreatedAt.IsZero() && !cur.CreatedAt.Equal(freshAcc.CreatedAt) {
					cur.CreatedAt = freshAcc.CreatedAt
					changed = true
				}
				return changed
			})
			m.mu.Lock()
			m.cloudSessionExpired = false
			entCopy := freshEnt
			m.lastEntitlements = &entCopy
			if freshSess != nil {
				m.lastFreshPrimaryAuth = freshSess.FreshPrimaryAuth
				m.lastEphemeral = freshSess.Ephemeral
			}
			m.mu.Unlock()
		}
		if viewsOK {
			st.Devices = views
			cfg = m.loadCloudConfig(ctx)
			st.Endorsed = cfg.Endorsed
			st.IsRoot = cfg.IsRoot
			st.PolicyVersion = cfg.PolicyVersion
			m.mu.Lock()
			m.lastDevices = append([]CloudDeviceView(nil), views...)
			m.mu.Unlock()
		}
		if idsOK {
			st.Identities = ids
			m.mu.Lock()
			m.lastIdentities = append([]cloudclient.AuthIdentity(nil), ids...)
			m.mu.Unlock()
		}
		if sessOK {
			st.Sessions = sessions
			m.mu.Lock()
			m.lastSessions = append([]cloudclient.SessionInfo(nil), sessions...)
			m.mu.Unlock()
		}
	}
	return st
}

func sameAccountAvatar(a, b *cloudclient.AccountAvatar) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Kind == b.Kind && a.Color == b.Color && a.Value == b.Value
}

// PairViaStandaloneRelay pairs with a remote Host over the configured standalone
// relay using a Host-issued one-time pairing code (no same-LAN requirement).
func (m *relayCloudManager) PairViaStandaloneRelay(ctx context.Context, targetHostID string, targetHostPub ed25519.PublicKey, code, hostName string) (p.DirectPairReceipt, error) {
	var zero p.DirectPairReceipt
	devID, priv, pub, err := m.hostIdentity(ctx)
	if err != nil {
		return zero, err
	}
	myName, _ := os.Hostname()
	if myName == "" {
		myName = "Lever"
	}
	pi := p.PairInput{
		Code:     code,
		Name:     myName,
		Platform: runtime.GOOS,
		Role:     p.Controller,
		Identity: p.Identity{ID: devID, PublicKey: pub},
	}
	params := p.DirectPairParams{
		LANAddr:  "relay-peer.invalid:443",
		HostID:   targetHostID,
		HostPub:  targetHostPub,
		Code:     code,
		HostName: hostName,
		DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
			return m.dialPeerViaRelay(dCtx, targetHostID)
		},
	}
	_, receipt, err := p.PairDirect(ctx, params, pi, priv)
	if err != nil {
		return zero, err
	}
	if receipt.LANAddr == "" || receipt.LANAddr == "relay-peer.invalid:443" || isLoopbackPeerAddr(receipt.LANAddr) {
		receipt.LANAddr = p.RelayAddrPrefix + targetHostID
	}
	if strings.TrimSpace(hostName) != "" {
		receipt.Host.Name = strings.TrimSpace(hostName)
	}
	if err := m.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
		return savePeer(tx, receipt)
	}); err != nil {
		return zero, err
	}
	m.host.reload()
	return receipt, nil
}
