// Package cloudclient implements the authenticated zero-knowledge HTTP client
// for the Lever Cloud control plane (Email OTP, Ed25519 device registration &
// endorsement chain verification, per-request Ed25519 PoP signing, blind relay
// ticket minting, blind push & Live Activity coordination, and Stripe billing).
package cloudclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	p "lever/internal/remoteproto"
)

// APIError represents a structured HTTP error from lever-cloud.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("lever-cloud (%d): %s", e.Status, e.Message)
	}
	return fmt.Sprintf("lever-cloud HTTP %d", e.Status)
}

type Account struct {
	ID              string    `json:"id"`
	Email           string    `json:"email"`
	Status          string    `json:"status"`
	PolicyVersion   int64     `json:"policyVersion"`
	RootInitialized bool      `json:"rootInitialized"`
	CreatedAt       time.Time `json:"createdAt"`
}

type SessionTokens struct {
	SessionID        string    `json:"sessionId"`
	AccessToken      string    `json:"accessToken"`
	RefreshToken     string    `json:"refreshToken"`
	AccessExpiresAt  time.Time `json:"accessExpiresAt"`
	RefreshExpiresAt time.Time `json:"refreshExpiresAt"`
}

type SessionInfo struct {
	ID               string    `json:"id"`
	UserAgent        string    `json:"userAgent"`
	AccessExpiresAt  time.Time `json:"accessExpiresAt"`
	RefreshExpiresAt time.Time `json:"refreshExpiresAt"`
	CreatedAt        time.Time `json:"createdAt"`
	Current          bool      `json:"current"`
}

type Entitlements struct {
	AccountID          string     `json:"accountId"`
	Plan               string     `json:"plan"`
	Status             string     `json:"status"`
	Provider           string     `json:"provider"`
	ExternalCustomerID string     `json:"externalCustomerId,omitempty"`
	ExternalSubID      string     `json:"externalSubId,omitempty"`
	MaxOnlineHosts     int        `json:"maxOnlineHosts"`
	MaxDevices         int        `json:"maxDevices"`
	MonthlyRelayBytes  int64      `json:"monthlyRelayBytes"`
	AllowPremiumRelay  bool       `json:"allowPremiumRelay"`
	CurrentPeriodEnd   *time.Time `json:"currentPeriodEnd,omitempty"`
	UsedBytesIn        int64      `json:"usedBytesIn"`
	UsedBytesOut       int64      `json:"usedBytesOut"`
	MonthKey           string     `json:"monthKey"`
}

type Device struct {
	ID             string     `json:"id"`
	AccountID      string     `json:"accountId"`
	Name           string     `json:"name"`
	Platform       string     `json:"platform"`
	Role           string     `json:"role"`
	PublicKey      []byte     `json:"publicKey"`
	IsRoot         bool       `json:"isRoot"`
	EndorsedBy     string     `json:"endorsedBy,omitempty"`
	EndorsementSig []byte     `json:"endorsementSig,omitempty"`
	EndorsementExp *time.Time `json:"endorsementExp,omitempty"`
	RelayRegion    string     `json:"relayRegion,omitempty"`
	RelayNodeID    string     `json:"relayNodeId,omitempty"`
	LANHints       []string   `json:"lanHints,omitempty"`
	CustomRelayURL string     `json:"customRelayUrl,omitempty"`
	Online         bool       `json:"online"`
	LastSeenAt     *time.Time `json:"lastSeenAt,omitempty"`
	RevokedAt      *time.Time `json:"revokedAt,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
}

type RelayNode struct {
	ID        string    `json:"id"`
	Region    string    `json:"region"`
	Endpoint  string    `json:"endpoint"`
	QUICPort  int       `json:"quicPort"`
	Tier      string    `json:"tier"`
	Healthy   bool      `json:"healthy"`
	LoadScore int       `json:"loadScore"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type HostTicket struct {
	Ticket        string    `json:"ticket"`
	ExpiresAt     time.Time `json:"expiresAt"`
	Relay         RelayNode `json:"relay"`
	QuotaExceeded bool      `json:"quotaExceeded"`
}

type ConnectTicket struct {
	Ticket         string    `json:"ticket"`
	ExpiresAt      time.Time `json:"expiresAt"`
	Relay          RelayNode `json:"relay"`
	TargetHostPub  []byte    `json:"targetHostPub"`
	TargetLANHints []string  `json:"targetLanHints,omitempty"`
	CustomRelayURL string    `json:"customRelayUrl,omitempty"`
	QuotaExceeded  bool      `json:"quotaExceeded"`
}

type PushConfig struct {
	Available bool              `json:"available"`
	IOS       bool              `json:"ios"`
	Android   bool              `json:"android"`
	Firebase  *p.FirebaseClient `json:"firebase,omitempty"`
}

type AuthResult struct {
	Account      Account       `json:"account"`
	Session      SessionTokens `json:"session"`
	Entitlements Entitlements  `json:"entitlements"`
}

type RegisterResult struct {
	Device      Device `json:"device"`
	Endorsed    bool   `json:"endorsed"`
	RecoveryKey string `json:"recoveryKey,omitempty"`
}

type DevicesResult struct {
	PolicyVersion int64    `json:"policyVersion"`
	Devices       []Device `json:"devices"`
}

type AuthProviderInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	WebFlow   bool   `json:"webFlow"`
	NativeIOS bool   `json:"nativeIos"`
}

type AuthProvidersResult struct {
	EmailOTP bool               `json:"emailOtp"`
	OAuth    []AuthProviderInfo `json:"oauth"`
}

type AuthIdentity struct {
	Provider  string    `json:"provider"`
	Email     string    `json:"email,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type OAuthStartInput struct {
	ClientType    string `json:"clientType"`
	HandoffMode   string `json:"handoffMode,omitempty"`
	ReturnURL     string `json:"returnUrl,omitempty"`
	CodeChallenge string `json:"codeChallenge,omitempty"`
	Intent        string `json:"intent,omitempty"`
}

type OAuthStartResult struct {
	LoginID     string    `json:"loginId"`
	Provider    string    `json:"provider"`
	AuthURL     string    `json:"authUrl"`
	HandoffMode string    `json:"handoffMode"`
	PollSecret  string    `json:"pollSecret,omitempty"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

type OAuthCompletionResult struct {
	Status       string         `json:"status"` // pending | completed | failed | expired
	Intent       string         `json:"intent,omitempty"`
	Provider     string         `json:"provider,omitempty"`
	Email        string         `json:"email,omitempty"`
	Error        string         `json:"error,omitempty"`
	Account      *Account       `json:"account,omitempty"`
	Session      *SessionTokens `json:"session,omitempty"`
	Entitlements *Entitlements  `json:"entitlements,omitempty"`
}

// NewPKCE generates an RFC 7636 S256 PKCE (verifier, challenge) pair.
func NewPKCE() (verifier, challenge string, err error) {
	var raw [32]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// Client talks to a Lever Cloud control plane instance.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client

	DeviceID   string
	DevicePriv ed25519.PrivateKey

	mu                sync.Mutex
	refreshMu         sync.Mutex
	AccessToken       string
	RefreshToken      string
	OnTokensRefreshed func(Account, SessionTokens)
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c *Client) SetTokens(access, refresh string) {
	c.mu.Lock()
	c.AccessToken = strings.TrimSpace(access)
	c.RefreshToken = strings.TrimSpace(refresh)
	c.mu.Unlock()
}

func (c *Client) tokens() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.AccessToken, c.RefreshToken
}

// --- Cryptographic canonical messages (wire-identical to lever-cloud/internal/crypto) ---

func DeviceRegisterMessage(accountID, deviceID string, pub ed25519.PublicKey, role string, ts int64) []byte {
	return []byte(strings.Join([]string{
		"lever-device-register-v1",
		accountID,
		deviceID,
		base64.RawURLEncoding.EncodeToString(pub),
		role,
		strconv.FormatInt(ts, 10),
	}, "\n"))
}

func DevicePoPMessage(method, path, deviceID string, ts int64, body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte(strings.Join([]string{
		"lever-device-pop-v1",
		strings.ToUpper(strings.TrimSpace(method)),
		path,
		deviceID,
		strconv.FormatInt(ts, 10),
		hex.EncodeToString(sum[:]),
	}, "\n"))
}

func EndorsementMessage(accountID, targetDeviceID string, targetPub ed25519.PublicKey, targetRole string, expiresAtUnix int64) []byte {
	return []byte(strings.Join([]string{
		"lever-endorse-v1",
		accountID,
		targetDeviceID,
		base64.RawURLEncoding.EncodeToString(targetPub),
		targetRole,
		strconv.FormatInt(expiresAtUnix, 10),
	}, "\n"))
}

// VerifyEndorsementChain locally verifies each device's Ed25519 endorsement
// chain up to pinnedRootPub (or the unique isRoot device if pinnedRootPub is empty).
// Even if the cloud DB were compromised, devices without a valid signature chain
// rooted in pinnedRootPub are rejected.
func VerifyEndorsementChain(accountID string, devices []Device, pinnedRootPub ed25519.PublicKey, now time.Time) map[string]Device {
	byID := make(map[string]Device, len(devices))
	for _, d := range devices {
		if d.RevokedAt == nil && len(d.PublicKey) == ed25519.PublicKeySize {
			byID[d.ID] = d
		}
	}
	verified := map[string]Device{}
	for id, dev := range byID {
		if verifyOneDevice(accountID, dev, byID, pinnedRootPub, now) {
			verified[id] = dev
		}
	}
	return verified
}

func verifyOneDevice(accountID string, target Device, byID map[string]Device, pinnedRootPub ed25519.PublicKey, now time.Time) bool {
	cur := target
	visited := map[string]bool{}
	for depth := 0; depth < 16; depth++ {
		if visited[cur.ID] {
			return false
		}
		visited[cur.ID] = true
		if cur.IsRoot {
			if len(pinnedRootPub) == ed25519.PublicKeySize {
				return bytes.Equal(cur.PublicKey, pinnedRootPub)
			}
			return true
		}
		if cur.EndorsedBy == "" || len(cur.EndorsementSig) != ed25519.SignatureSize {
			return false
		}
		if cur.EndorsementExp != nil && !cur.EndorsementExp.After(now) {
			return false
		}
		parent, ok := byID[cur.EndorsedBy]
		if !ok || parent.Platform == "web_ephemeral" {
			return false
		}
		var expUnix int64
		if cur.EndorsementExp != nil {
			expUnix = cur.EndorsementExp.Unix()
		}
		msg := EndorsementMessage(accountID, cur.ID, ed25519.PublicKey(cur.PublicKey), cur.Role, expUnix)
		if !ed25519.Verify(ed25519.PublicKey(parent.PublicKey), msg, cur.EndorsementSig) {
			return false
		}
		cur = parent
	}
	return false
}

// --- Core HTTP transport with automatic PoP signing & session refresh ---

func (c *Client) do(ctx context.Context, method, path string, body any, out any, auth, pop bool) error {
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	var usedAccess string
	if auth {
		usedAccess, _ = c.tokens()
	}
	err := c.doOnce(ctx, method, path, raw, out, auth, pop)
	var apiErr *APIError
	if auth && errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
		if c.refreshIfStale(ctx, usedAccess) {
			return c.doOnce(ctx, method, path, raw, out, auth, pop)
		}
	}
	return err
}

// refreshIfStale serializes concurrent 401 session refreshes on this Client so
// rotating refresh tokens are never submitted twice in parallel.
func (c *Client) refreshIfStale(ctx context.Context, failedAccess string) bool {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	curAccess, curRefresh := c.tokens()
	if curAccess != "" && curAccess != failedAccess {
		return true
	}
	if curRefresh == "" {
		return false
	}
	acc, toks, err := c.Refresh(ctx, curRefresh)
	if err != nil {
		return false
	}
	c.SetTokens(toks.AccessToken, toks.RefreshToken)
	if c.OnTokensRefreshed != nil {
		c.OnTokensRefreshed(acc, toks)
	}
	return true
}

func (c *Client) doOnce(ctx context.Context, method, path string, raw []byte, out any, auth, pop bool) error {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return errors.New("lever-cloud base URL is not configured")
	}
	var bodyReader io.Reader
	if raw != nil {
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bodyReader)
	if err != nil {
		return err
	}
	if raw != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth {
		access, _ := c.tokens()
		if access == "" {
			return errors.New("not signed in to Lever Cloud")
		}
		req.Header.Set("Authorization", "Bearer "+access)
	}
	if pop {
		if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
			return errors.New("device Ed25519 identity is required for signed cloud requests")
		}
		ts := time.Now().UTC().Unix()
		sig := ed25519.Sign(c.DevicePriv, DevicePoPMessage(method, path, c.DeviceID, ts, raw))
		req.Header.Set("X-Lever-Device-ID", c.DeviceID)
		req.Header.Set("X-Lever-Timestamp", strconv.FormatInt(ts, 10))
		req.Header.Set("X-Lever-Signature", base64.RawURLEncoding.EncodeToString(sig))
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respRaw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(respRaw, &errBody)
		msg := errBody.Error
		if msg == "" {
			msg = strings.TrimSpace(string(respRaw))
		}
		return &APIError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(respRaw) > 0 {
		if err := json.Unmarshal(respRaw, out); err != nil {
			return fmt.Errorf("decode lever-cloud response: %w", err)
		}
	}
	return nil
}

// --- Auth & Account APIs ---

func (c *Client) EmailStart(ctx context.Context, email string) (challengeID string, expiresIn int, err error) {
	var out struct {
		ChallengeID string `json:"challengeId"`
		ExpiresIn   int    `json:"expiresIn"`
	}
	err = c.do(ctx, http.MethodPost, "/v1/auth/email/start", map[string]string{"email": email}, &out, false, false)
	return out.ChallengeID, out.ExpiresIn, err
}

func (c *Client) EmailVerify(ctx context.Context, email, code string) (AuthResult, error) {
	var out AuthResult
	err := c.do(ctx, http.MethodPost, "/v1/auth/email/verify", map[string]string{"email": email, "code": code}, &out, false, false)
	if err == nil {
		c.SetTokens(out.Session.AccessToken, out.Session.RefreshToken)
	}
	return out, err
}

func (c *Client) AuthProviders(ctx context.Context) (AuthProvidersResult, error) {
	var out AuthProvidersResult
	err := c.do(ctx, http.MethodGet, "/v1/auth/providers", nil, &out, false, false)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		// Backward-compatible degradation against older control planes.
		return AuthProvidersResult{EmailOTP: true, OAuth: []AuthProviderInfo{}}, nil
	}
	return out, err
}

func (c *Client) OAuthStart(ctx context.Context, provider string, in OAuthStartInput) (OAuthStartResult, error) {
	var out OAuthStartResult
	auth := strings.EqualFold(strings.TrimSpace(in.Intent), "link")
	err := c.do(ctx, http.MethodPost, "/v1/auth/oauth/"+url.PathEscape(strings.ToLower(strings.TrimSpace(provider)))+"/start", in, &out, auth, false)
	return out, err
}

func (c *Client) OAuthPoll(ctx context.Context, loginID, pollSecret, codeVerifier string) (OAuthCompletionResult, error) {
	var out OAuthCompletionResult
	err := c.do(ctx, http.MethodPost, "/v1/auth/oauth/poll", map[string]string{
		"loginId":      strings.TrimSpace(loginID),
		"pollSecret":   strings.TrimSpace(pollSecret),
		"codeVerifier": strings.TrimSpace(codeVerifier),
	}, &out, false, false)
	if err == nil && out.Status == "completed" && out.Intent != "link" && out.Session != nil {
		c.SetTokens(out.Session.AccessToken, out.Session.RefreshToken)
	}
	return out, err
}

func (c *Client) OAuthExchange(ctx context.Context, code, codeVerifier string) (OAuthCompletionResult, error) {
	var out OAuthCompletionResult
	err := c.do(ctx, http.MethodPost, "/v1/auth/oauth/exchange", map[string]string{
		"code":         strings.TrimSpace(code),
		"codeVerifier": strings.TrimSpace(codeVerifier),
	}, &out, false, false)
	if err == nil && out.Intent != "link" && out.Session != nil {
		c.SetTokens(out.Session.AccessToken, out.Session.RefreshToken)
	}
	return out, err
}

func (c *Client) OAuthAppleNative(ctx context.Context, idToken, authorizationCode, rawNonce, intent string) (AuthResult, error) {
	var out AuthResult
	isLink := strings.EqualFold(strings.TrimSpace(intent), "link")
	payload := map[string]string{
		"idToken":           strings.TrimSpace(idToken),
		"authorizationCode": strings.TrimSpace(authorizationCode),
		"rawNonce":          strings.TrimSpace(rawNonce),
	}
	if isLink {
		payload["intent"] = "link"
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/oauth/apple/native", payload, &out, isLink, false)
	if err == nil && !isLink && out.Session.AccessToken != "" {
		c.SetTokens(out.Session.AccessToken, out.Session.RefreshToken)
	}
	return out, err
}

func (c *Client) ListIdentities(ctx context.Context) ([]AuthIdentity, error) {
	var out struct {
		Identities []AuthIdentity `json:"identities"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/auth/identities", nil, &out, true, false)
	return out.Identities, err
}

func (c *Client) UnlinkIdentity(ctx context.Context, provider string) error {
	return c.do(ctx, http.MethodDelete, "/v1/auth/identities/"+url.PathEscape(strings.ToLower(strings.TrimSpace(provider))), nil, nil, true, false)
}

func (c *Client) Refresh(ctx context.Context, refreshToken string) (Account, SessionTokens, error) {
	var out struct {
		Account Account       `json:"account"`
		Session SessionTokens `json:"session"`
	}
	err := c.doOnce(ctx, http.MethodPost, "/v1/auth/refresh", mustJSON(map[string]string{"refreshToken": refreshToken}), &out, false, false)
	return out.Account, out.Session, err
}

func (c *Client) Logout(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/v1/auth/logout", nil, nil, true, false)
}

func (c *Client) Me(ctx context.Context) (Account, Entitlements, error) {
	var out struct {
		Account      Account      `json:"account"`
		Entitlements Entitlements `json:"entitlements"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/me", nil, &out, true, false)
	return out.Account, out.Entitlements, err
}

func (c *Client) ListSessions(ctx context.Context) ([]SessionInfo, error) {
	var out struct {
		Sessions []SessionInfo `json:"sessions"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/auth/sessions", nil, &out, true, false)
	return out.Sessions, err
}

func (c *Client) RevokeSession(ctx context.Context, sessionID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/auth/sessions/"+url.PathEscape(sessionID), nil, nil, true, false)
}

func (c *Client) DeleteAccount(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/v1/account", nil, nil, true, false)
}

// --- Devices & Endorsement APIs ---

func (c *Client) RegisterDevice(ctx context.Context, accountID, name, platform, role, customRelayURL string) (RegisterResult, error) {
	var out RegisterResult
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return out, errors.New("device Ed25519 key is required")
	}
	pub := c.DevicePriv.Public().(ed25519.PublicKey)
	ts := time.Now().UTC().Unix()
	proof := ed25519.Sign(c.DevicePriv, DeviceRegisterMessage(accountID, c.DeviceID, pub, role, ts))
	err := c.do(ctx, http.MethodPost, "/v1/devices", map[string]any{
		"id":             c.DeviceID,
		"name":           name,
		"platform":       platform,
		"role":           role,
		"publicKey":      pub,
		"timestamp":      ts,
		"proof":          proof,
		"customRelayUrl": customRelayURL,
	}, &out, true, false)
	return out, err
}

func (c *Client) RecoverRoot(ctx context.Context, accountID, recoveryKey, name, platform, role, customRelayURL string) (RegisterResult, error) {
	var out RegisterResult
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return out, errors.New("device Ed25519 key is required")
	}
	pub := c.DevicePriv.Public().(ed25519.PublicKey)
	ts := time.Now().UTC().Unix()
	proof := ed25519.Sign(c.DevicePriv, DeviceRegisterMessage(accountID, c.DeviceID, pub, role, ts))
	err := c.do(ctx, http.MethodPost, "/v1/account/recover-root", map[string]any{
		"recoveryKey":    recoveryKey,
		"id":             c.DeviceID,
		"name":           name,
		"platform":       platform,
		"role":           role,
		"publicKey":      pub,
		"timestamp":      ts,
		"proof":          proof,
		"customRelayUrl": customRelayURL,
	}, &out, true, false)
	return out, err
}

func (c *Client) ListDevices(ctx context.Context) (DevicesResult, error) {
	var out DevicesResult
	err := c.do(ctx, http.MethodGet, "/v1/devices", nil, &out, true, false)
	return out, err
}

func (c *Client) EndorseDevice(ctx context.Context, accountID string, target Device, expiresAtUnix int64) (Device, error) {
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return Device{}, errors.New("endorser device Ed25519 key is required")
	}
	sig := ed25519.Sign(c.DevicePriv, EndorsementMessage(accountID, target.ID, ed25519.PublicKey(target.PublicKey), target.Role, expiresAtUnix))
	var out struct {
		Device Device `json:"device"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/devices/"+url.PathEscape(target.ID)+"/endorse", map[string]any{
		"endorserDeviceId": c.DeviceID,
		"signature":        sig,
		"expiresAt":        expiresAtUnix,
	}, &out, true, false)
	return out.Device, err
}

func (c *Client) RevokeDevice(ctx context.Context, deviceID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/devices/"+url.PathEscape(deviceID), nil, nil, true, false)
}

func (c *Client) UpdatePresence(ctx context.Context, online bool, relayRegion, relayNodeID, customRelayURL string, lanHints []string) error {
	return c.do(ctx, http.MethodPut, "/v1/devices/"+url.PathEscape(c.DeviceID)+"/presence", map[string]any{
		"online":         online,
		"relayRegion":    relayRegion,
		"relayNodeId":    relayNodeID,
		"customRelayUrl": customRelayURL,
		"lanHints":       lanHints,
	}, nil, true, true)
}

// --- Relay Ticket APIs ---

func (c *Client) MintHostTicket(ctx context.Context, preferredRegion, preferredRelayID string) (HostTicket, error) {
	var out HostTicket
	err := c.do(ctx, http.MethodPost, "/v1/relay/host-ticket", map[string]any{
		"deviceId":         c.DeviceID,
		"preferredRegion":  preferredRegion,
		"preferredRelayId": preferredRelayID,
	}, &out, true, true)
	return out, err
}

func (c *Client) MintConnectTicket(ctx context.Context, targetHostID, protocol string) (ConnectTicket, error) {
	if protocol == "" {
		protocol = "mtls-v1"
	}
	var out ConnectTicket
	err := c.do(ctx, http.MethodPost, "/v1/relay/connect-ticket", map[string]any{
		"clientDeviceId": c.DeviceID,
		"targetHostId":   targetHostID,
		"protocol":       protocol,
	}, &out, true, true)
	return out, err
}

// --- Push & Live Activity APIs ---

func (c *Client) GetPushConfig(ctx context.Context) (PushConfig, error) {
	var out PushConfig
	err := c.do(ctx, http.MethodGet, "/v1/push/config", nil, &out, false, false)
	return out, err
}

func (c *Client) UpsertPushEndpoint(ctx context.Context, platform, pushToken, apnsEnv string) error {
	return c.do(ctx, http.MethodPut, "/v1/push/endpoint", map[string]any{
		"deviceId":  c.DeviceID,
		"platform":  platform,
		"pushToken": pushToken,
		"apnsEnv":   apnsEnv,
	}, nil, true, true)
}

func (c *Client) DeliverBlindPush(ctx context.Context, targetDeviceID, locale string, env p.PushEnvelope) (bool, error) {
	var out struct {
		Delivered bool `json:"delivered"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/push/deliver", map[string]any{
		"targetDeviceId": targetDeviceID,
		"locale":         locale,
		"envelope":       env,
	}, &out, true, true)
	return out.Delivered, err
}

func (c *Client) UpsertLiveActivityStart(ctx context.Context, startToken, apnsEnv, mode, locale string, silenceDesktop bool) error {
	return c.do(ctx, http.MethodPut, "/v1/push/live-activity-start", map[string]any{
		"startToken":     startToken,
		"apnsEnv":        apnsEnv,
		"mode":           mode,
		"silenceDesktop": silenceDesktop,
		"locale":         locale,
	}, nil, true, true)
}

func (c *Client) DeleteLiveActivityStart(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/v1/push/live-activity-start", nil, nil, true, true)
}

func (c *Client) UpsertLiveActivityToken(ctx context.Context, activityID, updateToken, apnsEnv, locale string) error {
	return c.do(ctx, http.MethodPut, "/v1/push/live-activity", map[string]any{
		"activityId":  activityID,
		"updateToken": updateToken,
		"apnsEnv":     apnsEnv,
		"locale":      locale,
	}, nil, true, true)
}

func (c *Client) DeleteLiveActivityToken(ctx context.Context, activityID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/push/live-activity", map[string]string{"activityId": activityID}, nil, true, true)
}

func (c *Client) ReportHostLiveRuns(ctx context.Context, running, waiting, completed, failed int, startedAt int64, desktopActive bool) error {
	return c.do(ctx, http.MethodPut, "/v1/push/live-runs", map[string]any{
		"runningCount":   running,
		"waitingCount":   waiting,
		"completedCount": completed,
		"failedCount":    failed,
		"startedAt":      startedAt,
		"desktopActive":  desktopActive,
	}, nil, true, true)
}

// --- Billing APIs ---

func (c *Client) CreateCheckout(ctx context.Context, plan, successURL, cancelURL string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/billing/checkout", map[string]string{
		"plan":       plan,
		"successUrl": successURL,
		"cancelUrl":  cancelURL,
	}, &out, true, false)
	return out.URL, err
}

func (c *Client) CreateBillingPortal(ctx context.Context, returnURL string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/billing/portal", map[string]string{"returnUrl": returnURL}, &out, true, false)
	return out.URL, err
}

// --- Ephemeral Web QR Login Approver ---

type WebQRAuthRequest struct {
	ControlPlaneURL string            `json:"controlPlaneUrl"`
	ChallengeID     string            `json:"challengeId"`
	DeviceID        string            `json:"deviceId"`
	DeviceName      string            `json:"deviceName"`
	PublicKey       ed25519.PublicKey `json:"publicKey"`
}

// ParseWebQRAuthLink parses a QR login link of the form:
// leverdevice://web-auth?cp=...&id=...&dev=...&pub=...&name=...
func ParseWebQRAuthLink(raw string) (WebQRAuthRequest, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return WebQRAuthRequest{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "leverdevice") || !strings.EqualFold(u.Host, "web-auth") {
		return WebQRAuthRequest{}, false
	}
	q := u.Query()
	id := strings.TrimSpace(q.Get("id"))
	dev := strings.TrimSpace(q.Get("dev"))
	pubRaw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(q.Get("pub")))
	if id == "" || dev == "" || err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return WebQRAuthRequest{}, false
	}
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		name = "Web Browser"
	}
	return WebQRAuthRequest{
		ControlPlaneURL: strings.TrimRight(strings.TrimSpace(q.Get("cp")), "/"),
		ChallengeID:     id,
		DeviceID:        dev,
		DeviceName:      name,
		PublicKey:       ed25519.PublicKey(pubRaw),
	}, true
}

func (c *Client) ApproveWebQR(ctx context.Context, accountID, challengeID, browserDeviceID string, browserPub ed25519.PublicKey, expiresAtUnix int64) (Device, error) {
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return Device{}, errors.New("approver device Ed25519 key is required")
	}
	if len(browserPub) != ed25519.PublicKeySize {
		return Device{}, errors.New("invalid browser public key")
	}
	now := time.Now().UTC()
	if expiresAtUnix <= now.Unix() {
		expiresAtUnix = now.Add(7 * 24 * time.Hour).Unix()
	}
	maxExp := now.Add(7 * 24 * time.Hour).Unix()
	if expiresAtUnix > maxExp {
		expiresAtUnix = maxExp
	}
	sig := ed25519.Sign(c.DevicePriv, EndorsementMessage(accountID, browserDeviceID, browserPub, "controller", expiresAtUnix))
	var out struct {
		Device Device `json:"device"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/web-qr/"+url.PathEscape(challengeID)+"/approve", map[string]any{
		"endorserDeviceId": c.DeviceID,
		"publicKey":        []byte(browserPub),
		"signature":        sig,
		"expiresAt":        expiresAtUnix,
	}, &out, true, true)
	return out.Device, err
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
