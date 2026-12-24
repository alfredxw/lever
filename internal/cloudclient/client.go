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
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	p "lever/internal/remoteproto"
)

var (
	defaultCloudTransportMu sync.Mutex
	defaultCloudTransport   *http.Transport
)

func sharedCloudTransport() *http.Transport {
	defaultCloudTransportMu.Lock()
	defer defaultCloudTransportMu.Unlock()
	if defaultCloudTransport == nil {
		defaultCloudTransport = p.HubTransport()
	}
	return defaultCloudTransport
}

// DefaultHTTPClient returns a shared HTTP client tuned for Lever Cloud control
// plane requests under weak/mobile networks (fast IPv6->IPv4 fallback, TLS
// session resumption, and HTTP/2 keepalive pings).
func DefaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: sharedCloudTransport(),
	}
}

// ResetIdleConnections closes cached idle TCP/TLS sockets to Lever Cloud so
// network handoffs (Wi-Fi <-> 5G / system resume) never stall on dead sockets.
func ResetIdleConnections() {
	defaultCloudTransportMu.Lock()
	tr := defaultCloudTransport
	defaultCloudTransportMu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// ValidateControlPlaneURL validates that raw is an origin-only Lever Cloud
// control plane URL: https:// for any host, or http:// strictly for loopback
// (127.0.0.1, localhost, [::1]), with no userinfo, path, query, or fragment.
func ValidateControlPlaneURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("control plane URL is required")
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || strings.TrimSpace(u.Hostname()) == "" || u.User != nil || u.Opaque != "" {
		return "", errors.New("invalid control plane URL")
	}
	if (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("control plane URL must not contain path, query, or fragment")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
	case "http":
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		if host != "localhost" {
			ip := net.ParseIP(host)
			if ip == nil || !ip.IsLoopback() {
				return "", errors.New("control plane URL must use https")
			}
		}
	default:
		return "", errors.New("control plane URL must use https")
	}
	return scheme + "://" + u.Host, nil
}

// sanitizeAPIErrorMessage collapses control characters and whitespace into a
// single-line summary capped at 256 bytes for non-JSON error responses.
func sanitizeAPIErrorMessage(raw []byte) string {
	const maxBytes = 256
	var b strings.Builder
	b.Grow(min(len(raw), maxBytes))
	prevSpace := false
	truncated := false
	for _, r := range string(raw) {
		if r == '\r' || r == '\n' || r == '\t' || r == ' ' {
			if !prevSpace && b.Len() > 0 {
				if b.Len()+1 > maxBytes {
					truncated = true
					break
				}
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		rl := utf8.RuneLen(r)
		if b.Len()+rl > maxBytes {
			truncated = true
			break
		}
		b.WriteRune(r)
		prevSpace = false
	}
	out := strings.TrimSpace(b.String())
	if truncated {
		for len(out) > maxBytes-3 {
			_, size := utf8.DecodeLastRuneInString(out)
			out = out[:len(out)-size]
		}
		out = strings.TrimSpace(out) + "..."
	}
	return out
}

// APIError represents a structured HTTP error from lever-cloud.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("lever-cloud (%d): %s", e.Status, e.Message)
	}
	return fmt.Sprintf("lever-cloud HTTP %d", e.Status)
}

// IsReauthRequired reports whether err indicates step-up primary auth is required.
func IsReauthRequired(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden {
		return false
	}
	return apiErr.Code == "reauth_required" || strings.Contains(strings.ToLower(apiErr.Message), "recent sign-in verification")
}

// IsDefinitiveAuthError reports whether err represents a confirmed credential
// rejection (HTTP 401 or 403 account suspended) from lever-cloud, as opposed to
// a transient network error, timeout, cancellation, or 5xx outage.
func IsDefinitiveAuthError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.Status == http.StatusUnauthorized ||
		(apiErr.Status == http.StatusForbidden && strings.Contains(strings.ToLower(apiErr.Message), "suspended"))
}

// AccountAvatar stores lightweight structured avatar metadata (monogram or emoji).
type AccountAvatar struct {
	Kind  string `json:"kind"`
	Color string `json:"color,omitempty"`
	Value string `json:"value,omitempty"`
}

type Account struct {
	ID              string         `json:"id"`
	Email           string         `json:"email"`
	DisplayName     string         `json:"displayName,omitempty"`
	Avatar          *AccountAvatar `json:"avatar,omitempty"`
	Status          string         `json:"status"`
	PolicyVersion   int64          `json:"policyVersion"`
	RootInitialized bool           `json:"rootInitialized"`
	CreatedAt       time.Time      `json:"createdAt"`
}

type MeSessionMeta struct {
	ID               string     `json:"id"`
	DeviceID         string     `json:"deviceId,omitempty"`
	Ephemeral        bool       `json:"ephemeral"`
	MaxExpiresAt     *time.Time `json:"maxExpiresAt,omitempty"`
	FreshPrimaryAuth bool       `json:"freshPrimaryAuth"`
}

type SessionTokens struct {
	SessionID        string     `json:"sessionId"`
	AccessToken      string     `json:"accessToken"`
	RefreshToken     string     `json:"refreshToken"`
	AccessExpiresAt  time.Time  `json:"accessExpiresAt"`
	RefreshExpiresAt time.Time  `json:"refreshExpiresAt"`
	Ephemeral        bool       `json:"ephemeral,omitempty"`
	MaxExpiresAt     *time.Time `json:"maxExpiresAt,omitempty"`
}

type SessionInfo struct {
	ID               string     `json:"id"`
	DeviceID         string     `json:"deviceId,omitempty"`
	DeviceName       string     `json:"deviceName,omitempty"`
	DevicePlatform   string     `json:"devicePlatform,omitempty"`
	DeviceRole       string     `json:"deviceRole,omitempty"`
	UserAgent        string     `json:"userAgent"`
	AccessExpiresAt  time.Time  `json:"accessExpiresAt"`
	RefreshExpiresAt time.Time  `json:"refreshExpiresAt"`
	Ephemeral        bool       `json:"ephemeral,omitempty"`
	MaxExpiresAt     *time.Time `json:"maxExpiresAt,omitempty"`
	CreatedAt        time.Time  `json:"createdAt"`
	Current          bool       `json:"current"`
}

// IsWebPlatform reports whether platform identifies a browser client.
func IsWebPlatform(platform string) bool {
	return platform == "web" || platform == "web_ephemeral"
}

type Entitlements struct {
	AccountID          string     `json:"accountId"`
	Plan               string     `json:"plan"`
	Status             string     `json:"status"`
	Provider           string     `json:"provider"`
	PlanSource         string     `json:"planSource,omitempty"`
	ExternalCustomerID string     `json:"externalCustomerId,omitempty"`
	ExternalSubID      string     `json:"externalSubId,omitempty"`
	MaxOnlineHosts     int        `json:"maxOnlineHosts"`
	MaxDevices         int        `json:"maxDevices"`
	MonthlyRelayBytes  int64      `json:"monthlyRelayBytes"`
	RelayUnmetered     bool       `json:"relayUnmetered,omitempty"`
	AllowPremiumRelay  bool       `json:"allowPremiumRelay"`
	CurrentPeriodEnd   *time.Time `json:"currentPeriodEnd,omitempty"`
	ReferralProUntil   *time.Time `json:"referralProUntil,omitempty"`
	UsedBytesIn        int64      `json:"usedBytesIn"`
	UsedBytesOut       int64      `json:"usedBytesOut"`
	MonthKey           string     `json:"monthKey"`
	CheckoutEnabled    bool       `json:"checkoutEnabled"`
	MaxCheckoutEnabled bool       `json:"maxCheckoutEnabled,omitempty"`
	PortalEnabled      bool       `json:"portalEnabled"`
}

type ReferralItem struct {
	ID           string     `json:"id"`
	RefereeEmail string     `json:"refereeEmail"`
	Status       string     `json:"status"`
	RewardDays   int        `json:"rewardDays"`
	RewardType   string     `json:"rewardType,omitempty"`
	CreditCents  int        `json:"creditCents,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	ActivatedAt  *time.Time `json:"activatedAt,omitempty"`
	RewardedAt   *time.Time `json:"rewardedAt,omitempty"`
}

type ReferredByInfo struct {
	Code          string     `json:"code"`
	ReferrerEmail string     `json:"referrerEmail"`
	Status        string     `json:"status"`
	RewardDays    int        `json:"rewardDays"`
	CreatedAt     time.Time  `json:"createdAt"`
	RewardedAt    *time.Time `json:"rewardedAt,omitempty"`
}

type ReferralSummary struct {
	Code                   string          `json:"code"`
	InviteURL              string          `json:"inviteUrl"`
	RewardDays             int             `json:"rewardDays"`
	MaxYearlyRewards       int             `json:"maxYearlyRewards"`
	ClaimWindowDays        int             `json:"claimWindowDays"`
	ActivateWindowDays     int             `json:"activateWindowDays"`
	RewardedCount          int             `json:"rewardedCount"`
	PendingCount           int             `json:"pendingCount"`
	TotalRewardDays        int             `json:"totalRewardDays"`
	TotalCreditCents       int             `json:"totalCreditCents,omitempty"`
	YearlyRewardedCount    int             `json:"yearlyRewardedCount"`
	RemainingYearlyRewards int             `json:"remainingYearlyRewards"`
	CanClaim               bool            `json:"canClaim"`
	ClaimDeadline          *time.Time      `json:"claimDeadline,omitempty"`
	ReferredBy             *ReferredByInfo `json:"referredBy,omitempty"`
	Items                  []ReferralItem  `json:"items"`
}

type ReferralClaimResult struct {
	OK           bool             `json:"ok"`
	Rewarded     bool             `json:"rewarded"`
	Referral     *ReferralSummary `json:"referral,omitempty"`
	Entitlements *Entitlements    `json:"entitlements,omitempty"`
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
	Draining       bool       `json:"draining,omitempty"`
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
	Reusable       bool      `json:"reusable,omitempty"`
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
	Web       bool              `json:"web,omitempty"`
	Firebase  *p.FirebaseClient `json:"firebase,omitempty"`
}

type AuthResult struct {
	Account      Account       `json:"account"`
	Session      SessionTokens `json:"session"`
	Entitlements Entitlements  `json:"entitlements"`
}

type RegisterResult struct {
	Device   Device `json:"device"`
	Endorsed bool   `json:"endorsed"`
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
	ReferralCode  string `json:"referralCode,omitempty"`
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
	Status           string         `json:"status"` // pending | completed | failed | expired
	OK               bool           `json:"ok,omitempty"`
	Intent           string         `json:"intent,omitempty"`
	Provider         string         `json:"provider,omitempty"`
	Email            string         `json:"email,omitempty"`
	FreshPrimaryAuth bool           `json:"freshPrimaryAuth,omitempty"`
	Error            string         `json:"error,omitempty"`
	Account          *Account       `json:"account,omitempty"`
	Session          *SessionTokens `json:"session,omitempty"`
	Entitlements     *Entitlements  `json:"entitlements,omitempty"`
}

type AppleNativeOAuthInput struct {
	IDToken           string
	AuthorizationCode string
	RawNonce          string
	DisplayName       string
	Intent            string // "", "login", "link", "reauth"
	ReferralCode      string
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
	UserAgent  string

	DeviceID   string
	DevicePriv ed25519.PrivateKey

	mu                sync.Mutex
	refreshMu         sync.Mutex
	AccessToken       string
	RefreshToken      string
	AccessExpiresAt   time.Time
	OnTokensRefreshed func(Account, SessionTokens)
	OnAuthExpired     func(error)
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return DefaultHTTPClient()
}

func (c *Client) SetTokens(access, refresh string) {
	c.mu.Lock()
	access = strings.TrimSpace(access)
	refresh = strings.TrimSpace(refresh)
	if access != c.AccessToken {
		c.AccessExpiresAt = time.Time{}
	}
	c.AccessToken = access
	c.RefreshToken = refresh
	c.mu.Unlock()
}

func (c *Client) SetTokensWithExpiry(access, refresh string, accessExp time.Time) {
	c.mu.Lock()
	c.AccessToken = strings.TrimSpace(access)
	c.RefreshToken = strings.TrimSpace(refresh)
	c.AccessExpiresAt = accessExp
	c.mu.Unlock()
}

func (c *Client) tokens() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.AccessToken, c.RefreshToken
}

func (c *Client) tokensWithExpiry() (string, string, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.AccessToken, c.RefreshToken, c.AccessExpiresAt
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

// DeviceSafetyCode derives an 8-character human-verifiable fingerprint
// ("XXXX · XXXX") bound to a device's ID and 32-byte Ed25519 public key.
func DeviceSafetyCode(deviceID string, pub ed25519.PublicKey) string {
	id := strings.TrimSpace(deviceID)
	if id == "" || len(pub) != ed25519.PublicKeySize {
		return ""
	}
	h := sha256.New()
	h.Write([]byte("lever-safety-code-v1\n"))
	h.Write([]byte(id))
	h.Write([]byte("\n"))
	h.Write(pub)
	sum := h.Sum(nil)
	return fmt.Sprintf("%02X%02X · %02X%02X", sum[0], sum[1], sum[2], sum[3])
}

// VerifyEndorsementChain locally verifies each device's Ed25519 endorsement
// chain up to pinnedRootPub (or the unique isRoot device if pinnedRootPub is empty).
// Even if the cloud DB were compromised, devices without a valid signature chain
// rooted in pinnedRootPub are rejected.
func VerifyEndorsementChain(accountID string, devices []Device, pinnedRootPub ed25519.PublicKey, now time.Time) map[string]Device {
	if len(pinnedRootPub) != 0 && len(pinnedRootPub) != ed25519.PublicKeySize {
		return map[string]Device{}
	}
	byID := make(map[string]Device, len(devices))
	rootCount := 0
	for _, d := range devices {
		if d.RevokedAt == nil && len(d.PublicKey) == ed25519.PublicKeySize {
			byID[d.ID] = d
			if d.IsRoot {
				rootCount++
			}
		}
	}
	if len(pinnedRootPub) == 0 && rootCount != 1 {
		return map[string]Device{}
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
		if !ok || IsWebPlatform(parent.Platform) {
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

const proactiveRefreshLead = 5 * time.Minute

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
		acc, ref, exp := c.tokensWithExpiry()
		// Proactively rotate before access token expiry so steady-state RPCs do not
		// trip reactive 401 bursts. Ignore transient refresh errors here while the
		// current access token still has time remaining.
		if acc != "" && ref != "" && !exp.IsZero() && time.Until(exp) <= proactiveRefreshLead {
			if _, refreshErr := c.refreshIfStale(ctx, acc); refreshErr != nil && IsDefinitiveAuthError(refreshErr) && time.Now().After(exp) {
				return refreshErr
			}
		}
		usedAccess, _ = c.tokens()
	}
	err := c.doOnce(ctx, method, path, raw, out, auth, pop)
	var apiErr *APIError
	if auth && errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
		refreshed, refreshErr := c.refreshIfStale(ctx, usedAccess)
		if refreshed {
			return c.doOnce(ctx, method, path, raw, out, auth, pop)
		}
		if refreshErr != nil {
			// Return the refresh error (e.g. network timeout / 503) instead of the
			// original 401 so callers never misinterpret a transient outage as revoked auth.
			return refreshErr
		}
	}
	return err
}

// refreshIfStale serializes concurrent 401/proactive session refreshes on this
// Client and detaches the refresh HTTP call from short caller contexts so a
// rotating refresh token response is never dropped mid-flight.
func (c *Client) refreshIfStale(ctx context.Context, failedAccess string) (bool, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	curAccess, curRefresh := c.tokens()
	if curAccess != "" && failedAccess != "" && curAccess != failedAccess {
		return true, nil
	}
	if curRefresh == "" {
		return false, nil
	}
	// Detach from caller cancellation (e.g. settings tab switch or 5s presence timeout)
	// so once lever-cloud rotates the session we always read and persist the new tokens.
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	acc, toks, err := c.Refresh(refreshCtx, curRefresh)
	if err != nil {
		if IsDefinitiveAuthError(err) && c.OnAuthExpired != nil {
			c.OnAuthExpired(err)
		}
		return false, err
	}
	c.SetTokensWithExpiry(toks.AccessToken, toks.RefreshToken, toks.AccessExpiresAt)
	if c.OnTokensRefreshed != nil {
		c.OnTokensRefreshed(acc, toks)
	}
	return true, nil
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
	ua := strings.TrimSpace(c.UserAgent)
	if ua == "" {
		ua = "Lever-Client/1 (" + runtime.GOOS + ")"
	}
	req.Header.Set("User-Agent", ua)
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
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(respRaw, &errBody)
		msg := errBody.Error
		if msg == "" {
			msg = sanitizeAPIErrorMessage(respRaw)
		}
		return &APIError{Status: resp.StatusCode, Code: errBody.Code, Message: msg}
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
	return c.EmailVerifyWithReferral(ctx, email, code, "")
}

func (c *Client) EmailVerifyWithReferral(ctx context.Context, email, code, referralCode string) (AuthResult, error) {
	var out AuthResult
	payload := map[string]string{"email": email, "code": code}
	if rc := strings.TrimSpace(referralCode); rc != "" {
		payload["referralCode"] = rc
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/email/verify", payload, &out, false, false)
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

func (c *Client) canSignPoP() bool {
	return c.DeviceID != "" && len(c.DevicePriv) == ed25519.PrivateKeySize
}

func (c *Client) OAuthStart(ctx context.Context, provider string, in OAuthStartInput) (OAuthStartResult, error) {
	var out OAuthStartResult
	intent := strings.ToLower(strings.TrimSpace(in.Intent))
	isLink := intent == "link"
	isReauth := intent == "reauth"
	auth := isLink || isReauth
	err := c.do(ctx, http.MethodPost, "/v1/auth/oauth/"+url.PathEscape(strings.ToLower(strings.TrimSpace(provider)))+"/start", in, &out, auth, isLink && c.canSignPoP())
	return out, err
}

func (c *Client) OAuthPoll(ctx context.Context, loginID, pollSecret, codeVerifier string) (OAuthCompletionResult, error) {
	var out OAuthCompletionResult
	err := c.do(ctx, http.MethodPost, "/v1/auth/oauth/poll", map[string]string{
		"loginId":      strings.TrimSpace(loginID),
		"pollSecret":   strings.TrimSpace(pollSecret),
		"codeVerifier": strings.TrimSpace(codeVerifier),
	}, &out, false, false)
	return out, err
}

func (c *Client) OAuthExchange(ctx context.Context, code, codeVerifier string) (OAuthCompletionResult, error) {
	var out OAuthCompletionResult
	err := c.do(ctx, http.MethodPost, "/v1/auth/oauth/exchange", map[string]string{
		"code":         strings.TrimSpace(code),
		"codeVerifier": strings.TrimSpace(codeVerifier),
	}, &out, false, false)
	return out, err
}

func (c *Client) OAuthAppleNative(ctx context.Context, in AppleNativeOAuthInput) (OAuthCompletionResult, error) {
	var out OAuthCompletionResult
	normIntent := strings.ToLower(strings.TrimSpace(in.Intent))
	if normIntent == "" {
		normIntent = "login"
	}
	if normIntent != "login" && normIntent != "link" && normIntent != "reauth" {
		return out, fmt.Errorf("invalid Apple OAuth intent %q", in.Intent)
	}
	isLink := normIntent == "link"
	isReauth := normIntent == "reauth"
	payload := map[string]string{
		"idToken":           strings.TrimSpace(in.IDToken),
		"authorizationCode": strings.TrimSpace(in.AuthorizationCode),
		"rawNonce":          strings.TrimSpace(in.RawNonce),
		"intent":            normIntent,
	}
	if dn := strings.TrimSpace(in.DisplayName); dn != "" && normIntent == "login" {
		payload["displayName"] = dn
	}
	if rc := strings.TrimSpace(in.ReferralCode); rc != "" && normIntent == "login" {
		payload["referralCode"] = rc
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/oauth/apple/native", payload, &out, isLink || isReauth, isLink && c.canSignPoP())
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
	return c.do(ctx, http.MethodDelete, "/v1/auth/identities/"+url.PathEscape(strings.ToLower(strings.TrimSpace(provider))), nil, nil, true, c.canSignPoP())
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
	acc, ent, _, err := c.MeFull(ctx)
	return acc, ent, err
}

func (c *Client) MeFull(ctx context.Context) (Account, Entitlements, *MeSessionMeta, error) {
	var out struct {
		Account      Account        `json:"account"`
		Entitlements Entitlements   `json:"entitlements"`
		Session      *MeSessionMeta `json:"session,omitempty"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/me", nil, &out, true, false)
	return out.Account, out.Entitlements, out.Session, err
}

func (c *Client) UpdateProfile(ctx context.Context, displayName *string, avatarSet bool, avatar *AccountAvatar) (Account, error) {
	payload := map[string]any{}
	if displayName != nil {
		payload["displayName"] = *displayName
	}
	if avatarSet {
		payload["avatar"] = avatar
	}
	var out struct {
		Account Account `json:"account"`
	}
	err := c.do(ctx, http.MethodPatch, "/v1/me", payload, &out, true, false)
	return out.Account, err
}

func (c *Client) StartEmailChange(ctx context.Context, email string) (challengeID string, expiresIn int, err error) {
	var out struct {
		ChallengeID string `json:"challengeId"`
		ExpiresIn   int    `json:"expiresIn"`
	}
	err = c.do(ctx, http.MethodPost, "/v1/account/email/start", map[string]string{"email": strings.TrimSpace(email)}, &out, true, c.canSignPoP())
	return out.ChallengeID, out.ExpiresIn, err
}

func (c *Client) ConfirmEmailChange(ctx context.Context, email, code string) (Account, error) {
	var out struct {
		Account Account `json:"account"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/account/email/confirm", map[string]string{
		"email": strings.TrimSpace(email),
		"code":  strings.TrimSpace(code),
	}, &out, true, c.canSignPoP())
	return out.Account, err
}

func (c *Client) ReauthEmailStart(ctx context.Context) (challengeID, email string, expiresIn int, err error) {
	var out struct {
		ChallengeID string `json:"challengeId"`
		Email       string `json:"email"`
		ExpiresIn   int    `json:"expiresIn"`
	}
	err = c.do(ctx, http.MethodPost, "/v1/auth/reauth/email/start", nil, &out, true, false)
	return out.ChallengeID, out.Email, out.ExpiresIn, err
}

func (c *Client) ReauthEmailVerify(ctx context.Context, code string) error {
	return c.do(ctx, http.MethodPost, "/v1/auth/reauth/email/verify", map[string]string{"code": strings.TrimSpace(code)}, nil, true, false)
}

func (c *Client) ListSessions(ctx context.Context) ([]SessionInfo, error) {
	var out struct {
		Sessions []SessionInfo `json:"sessions"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/auth/sessions", nil, &out, true, false)
	return out.Sessions, err
}

func (c *Client) RevokeSession(ctx context.Context, sessionID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/auth/sessions/"+url.PathEscape(sessionID), nil, nil, true, c.canSignPoP())
}

func (c *Client) RevokeOtherSessions(ctx context.Context) (int64, error) {
	var out struct {
		Revoked int64 `json:"revoked"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/sessions/revoke-others", nil, &out, true, c.canSignPoP())
	return out.Revoked, err
}

func (c *Client) DeleteAccount(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/v1/account", nil, nil, true, c.canSignPoP())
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

func (c *Client) ResetRoot(ctx context.Context, accountID, name, platform, role, customRelayURL string) (RegisterResult, error) {
	var out RegisterResult
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return out, errors.New("device Ed25519 key is required")
	}
	pub := c.DevicePriv.Public().(ed25519.PublicKey)
	ts := time.Now().UTC().Unix()
	proof := ed25519.Sign(c.DevicePriv, DeviceRegisterMessage(accountID, c.DeviceID, pub, role, ts))
	err := c.do(ctx, http.MethodPost, "/v1/account/reset-root", map[string]any{
		"confirm":        true,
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
	}, &out, true, c.canSignPoP())
	return out.Device, err
}

func (c *Client) UpdateDevice(ctx context.Context, deviceID string, name *string, draining *bool) (Device, error) {
	payload := map[string]any{}
	if name != nil {
		payload["name"] = strings.TrimSpace(*name)
	}
	if draining != nil {
		payload["draining"] = *draining
	}
	var out struct {
		Device Device `json:"device"`
	}
	err := c.do(ctx, http.MethodPatch, "/v1/devices/"+url.PathEscape(deviceID), payload, &out, true, c.canSignPoP())
	return out.Device, err
}

func (c *Client) RevokeDevice(ctx context.Context, deviceID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/devices/"+url.PathEscape(deviceID), nil, nil, true, c.canSignPoP())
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

func (c *Client) DeletePushEndpoint(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/v1/push/endpoint", nil, nil, true, true)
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

// --- Referral APIs ---

func (c *Client) GetReferrals(ctx context.Context) (ReferralSummary, error) {
	var out ReferralSummary
	err := c.do(ctx, http.MethodGet, "/v1/referrals", nil, &out, true, false)
	return out, err
}

func (c *Client) ClaimReferral(ctx context.Context, code string) (ReferralClaimResult, error) {
	var out ReferralClaimResult
	err := c.do(ctx, http.MethodPost, "/v1/referrals/claim", map[string]string{"code": strings.TrimSpace(code)}, &out, true, false)
	return out, err
}

// --- Device & Ephemeral Web QR Login ---

type WebQRAuthRequest struct {
	ControlPlaneURL string            `json:"controlPlaneUrl"`
	ChallengeID     string            `json:"challengeId"`
	DeviceID        string            `json:"deviceId"`
	DeviceName      string            `json:"deviceName"`
	Platform        string            `json:"platform"`
	Role            string            `json:"role"`
	PublicKey       ed25519.PublicKey `json:"publicKey"`
}

func (r WebQRAuthRequest) IsWebEphemeral() bool {
	return r.Platform == "" || IsWebPlatform(r.Platform)
}

type WebQRStartResult struct {
	ChallengeID string    `json:"challengeId"`
	PollSecret  string    `json:"pollSecret"`
	ExpiresAt   time.Time `json:"expiresAt"`
	QRLink      string    `json:"qrLink"`
}

type WebQRPollResult struct {
	Status       string         `json:"status"` // pending | claimed | approved | expired
	Account      *Account       `json:"account,omitempty"`
	Session      *SessionTokens `json:"session,omitempty"`
	Entitlements *Entitlements  `json:"entitlements,omitempty"`
	Device       *Device        `json:"device,omitempty"`
}

func WebQRProofMessage(deviceID string, pub ed25519.PublicKey, ts int64) []byte {
	return []byte(strings.Join([]string{
		"lever-web-qr-v1",
		deviceID,
		base64.RawURLEncoding.EncodeToString(pub),
		strconv.FormatInt(ts, 10),
	}, "\n"))
}

// ParseWebQRAuthLink parses a QR login link of the form:
// leverdevice://web-auth?cp=...&id=...&dev=...&pub=...&name=...[&plat=...&role=...]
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
	plat := strings.TrimSpace(q.Get("plat"))
	if plat == "" {
		plat = "web_ephemeral"
	}
	role := strings.TrimSpace(q.Get("role"))
	if role == "" {
		role = "controller"
	}
	if plat == "web_ephemeral" {
		role = "controller"
	}
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		if plat == "web_ephemeral" {
			name = "Web Browser"
		} else {
			name = "Lever"
		}
	}
	var cpURL string
	if cpRaw := strings.TrimSpace(q.Get("cp")); cpRaw != "" {
		validated, valErr := ValidateControlPlaneURL(cpRaw)
		if valErr != nil {
			return WebQRAuthRequest{}, false
		}
		cpURL = validated
	}
	return WebQRAuthRequest{
		ControlPlaneURL: cpURL,
		ChallengeID:     id,
		DeviceID:        dev,
		DeviceName:      name,
		Platform:        plat,
		Role:            role,
		PublicKey:       ed25519.PublicKey(pubRaw),
	}, true
}

func (c *Client) StartDeviceQRLogin(ctx context.Context, deviceName, platform, role string) (WebQRStartResult, error) {
	var out WebQRStartResult
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return out, errors.New("device Ed25519 key is required")
	}
	pub := c.DevicePriv.Public().(ed25519.PublicKey)
	ts := time.Now().UTC().Unix()
	proof := ed25519.Sign(c.DevicePriv, WebQRProofMessage(c.DeviceID, pub, ts))
	err := c.do(ctx, http.MethodPost, "/v1/auth/web-qr/start", map[string]any{
		"deviceId":   c.DeviceID,
		"deviceName": deviceName,
		"platform":   platform,
		"role":       role,
		"publicKey":  []byte(pub),
		"timestamp":  ts,
		"proof":      proof,
	}, &out, false, false)
	return out, err
}

func (c *Client) PollDeviceQRLogin(ctx context.Context, challengeID, pollSecret string) (WebQRPollResult, error) {
	var out WebQRPollResult
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return out, errors.New("lever-cloud base URL is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/auth/web-qr/"+url.PathEscape(strings.TrimSpace(challengeID)), nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("X-Lever-Poll-Secret", strings.TrimSpace(pollSecret))
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	respRaw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return out, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(respRaw, &errBody)
		msg := errBody.Error
		if msg == "" {
			msg = sanitizeAPIErrorMessage(respRaw)
		}
		return out, &APIError{Status: resp.StatusCode, Message: msg}
	}
	if err := json.Unmarshal(respRaw, &out); err != nil {
		return out, fmt.Errorf("decode lever-cloud response: %w", err)
	}
	return out, nil
}

func (c *Client) ApproveWebQR(ctx context.Context, accountID string, req WebQRAuthRequest, expiresAtUnix int64) (Device, error) {
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return Device{}, errors.New("approver device Ed25519 key is required")
	}
	if len(req.PublicKey) != ed25519.PublicKeySize {
		return Device{}, errors.New("invalid target public key")
	}
	role := req.Role
	if role == "" {
		role = "controller"
	}
	now := time.Now().UTC()
	if req.IsWebEphemeral() {
		role = "controller"
		if expiresAtUnix < 0 {
			expiresAtUnix = now.Add(7 * 24 * time.Hour).Unix()
		} else if expiresAtUnix > 0 {
			if expiresAtUnix <= now.Unix() {
				expiresAtUnix = now.Add(7 * 24 * time.Hour).Unix()
			}
			maxExp := now.Add(7 * 24 * time.Hour).Unix()
			if expiresAtUnix > maxExp {
				expiresAtUnix = maxExp
			}
		}
	} else if expiresAtUnix < 0 {
		expiresAtUnix = 0
	}
	sig := ed25519.Sign(c.DevicePriv, EndorsementMessage(accountID, req.DeviceID, req.PublicKey, role, expiresAtUnix))
	var out struct {
		Device Device `json:"device"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/web-qr/"+url.PathEscape(req.ChallengeID)+"/approve", map[string]any{
		"endorserDeviceId": c.DeviceID,
		"publicKey":        []byte(req.PublicKey),
		"signature":        sig,
		"expiresAt":        expiresAtUnix,
	}, &out, true, true)
	return out.Device, err
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
