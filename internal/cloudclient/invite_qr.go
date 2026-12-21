package cloudclient

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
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
	"time"
)

type DeviceInviteLink struct {
	ControlPlaneURL string            `json:"controlPlaneUrl"`
	InviteID        string            `json:"inviteId"`
	QRSecret        []byte            `json:"-"`
	RootPub         ed25519.PublicKey `json:"-"`
	InviterName     string            `json:"inviterName,omitempty"`
}

type DeviceInviteJoiner struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Platform   string `json:"platform"`
	Role       string `json:"role"`
	PublicKey  []byte `json:"publicKey"`
	ClaimMAC   []byte `json:"claimMac"`
}

type DeviceInviteState struct {
	InviteID    string              `json:"inviteId"`
	InviterName string              `json:"inviterName,omitempty"`
	Status      string              `json:"status"` // pending | claimed | approved | consumed | expired
	ExpiresAt   time.Time           `json:"expiresAt"`
	Joiner      *DeviceInviteJoiner `json:"joiner,omitempty"`
}

func GenerateInviteSecret() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// DeriveInviteKeys splits a local 32-byte qrSecret into:
//   - serverSecret / serverSecretHash: used to authenticate the claim against lever-cloud
//   - macKey: NEVER sent to lever-cloud; authenticates the joiner's public key out-of-band
//     so even a compromised cloud server cannot swap the joiner's public key in transit.
func DeriveInviteKeys(qrSecret []byte) (serverSecret, serverSecretHash string, macKey []byte) {
	h1 := sha256.New()
	h1.Write([]byte("lever-invite-server-v1\n"))
	h1.Write(qrSecret)
	serverSecret = base64.RawURLEncoding.EncodeToString(h1.Sum(nil))
	sum := sha256.Sum256([]byte(serverSecret))
	serverSecretHash = hex.EncodeToString(sum[:])

	h2 := sha256.New()
	h2.Write([]byte("lever-invite-mac-v1\n"))
	h2.Write(qrSecret)
	macKey = h2.Sum(nil)
	return serverSecret, serverSecretHash, macKey
}

func DeviceInviteClaimMessage(inviteID, deviceID string, pub ed25519.PublicKey, platform, role string, ts int64) []byte {
	return []byte(strings.Join([]string{
		"lever-device-invite-claim-v1",
		inviteID,
		deviceID,
		base64.RawURLEncoding.EncodeToString(pub),
		platform,
		role,
		strconv.FormatInt(ts, 10),
	}, "\n"))
}

func ComputeDeviceInviteMAC(macKey []byte, inviteID, deviceID string, pub ed25519.PublicKey, platform, role string) []byte {
	mac := hmac.New(sha256.New, macKey)
	mac.Write([]byte(strings.Join([]string{
		"lever-device-invite-mac-v1",
		inviteID,
		deviceID,
		base64.RawURLEncoding.EncodeToString(pub),
		platform,
		role,
	}, "\n")))
	return mac.Sum(nil)
}

func VerifyDeviceInviteMAC(macKey []byte, inviteID, deviceID string, pub ed25519.PublicKey, platform, role string, got []byte) bool {
	if len(macKey) != 32 || len(pub) != ed25519.PublicKeySize || len(got) != 32 {
		return false
	}
	want := ComputeDeviceInviteMAC(macKey, inviteID, deviceID, pub, platform, role)
	return hmac.Equal(want, got)
}

func BuildDeviceInviteLink(controlPlaneURL, inviteID string, qrSecret, rootPub []byte, inviterName string) string {
	q := url.Values{}
	if cp := strings.TrimRight(strings.TrimSpace(controlPlaneURL), "/"); cp != "" {
		q.Set("cp", cp)
	}
	q.Set("id", strings.TrimSpace(inviteID))
	q.Set("k", base64.RawURLEncoding.EncodeToString(qrSecret))
	if len(rootPub) == ed25519.PublicKeySize {
		q.Set("r", base64.RawURLEncoding.EncodeToString(rootPub))
	}
	if name := strings.TrimSpace(inviterName); name != "" {
		q.Set("name", name)
	}
	return "leverdevice://cloud-invite?" + q.Encode()
}

func ParseDeviceInviteLink(raw string) (DeviceInviteLink, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DeviceInviteLink{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "leverdevice") || !strings.EqualFold(u.Host, "cloud-invite") {
		return DeviceInviteLink{}, false
	}
	q := u.Query()
	id := strings.TrimSpace(q.Get("id"))
	sec, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(q.Get("k")))
	if id == "" || err != nil || len(sec) != 32 {
		return DeviceInviteLink{}, false
	}
	var cpURL string
	if cpRaw := strings.TrimSpace(q.Get("cp")); cpRaw != "" {
		validated, valErr := ValidateControlPlaneURL(cpRaw)
		if valErr != nil {
			return DeviceInviteLink{}, false
		}
		cpURL = validated
	}
	var rootPub ed25519.PublicKey
	if rRaw := strings.TrimSpace(q.Get("r")); rRaw != "" {
		if decoded, decErr := base64.RawURLEncoding.DecodeString(rRaw); decErr == nil && len(decoded) == ed25519.PublicKeySize {
			rootPub = ed25519.PublicKey(decoded)
		}
	}
	return DeviceInviteLink{
		ControlPlaneURL: cpURL,
		InviteID:        id,
		QRSecret:        sec,
		RootPub:         rootPub,
		InviterName:     strings.TrimSpace(q.Get("name")),
	}, true
}

func (c *Client) CreateDeviceInvite(ctx context.Context, serverSecretHash, inviterName string) (inviteID string, expiresAt time.Time, err error) {
	var out struct {
		InviteID  string    `json:"inviteId"`
		ExpiresAt time.Time `json:"expiresAt"`
	}
	err = c.do(ctx, http.MethodPost, "/v1/auth/device-invite", map[string]any{
		"serverSecretHash": serverSecretHash,
		"inviterName":      inviterName,
	}, &out, true, true)
	return out.InviteID, out.ExpiresAt, err
}

func (c *Client) GetDeviceInvite(ctx context.Context, inviteID string) (DeviceInviteState, error) {
	var out DeviceInviteState
	err := c.do(ctx, http.MethodGet, "/v1/auth/device-invite/"+url.PathEscape(strings.TrimSpace(inviteID)), nil, &out, true, true)
	return out, err
}

func (c *Client) CancelDeviceInvite(ctx context.Context, inviteID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/auth/device-invite/"+url.PathEscape(strings.TrimSpace(inviteID)), nil, nil, true, true)
}

func (c *Client) ApproveDeviceInvite(ctx context.Context, accountID, inviteID string, joiner DeviceInviteJoiner) (Device, error) {
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return Device{}, errors.New("inviter device Ed25519 key is required")
	}
	if len(joiner.PublicKey) != ed25519.PublicKeySize {
		return Device{}, errors.New("invalid joiner public key")
	}
	sig := ed25519.Sign(c.DevicePriv, EndorsementMessage(accountID, joiner.DeviceID, ed25519.PublicKey(joiner.PublicKey), joiner.Role, 0))
	var out struct {
		Device Device `json:"device"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/device-invite/"+url.PathEscape(strings.TrimSpace(inviteID))+"/approve", map[string]any{
		"deviceId":  joiner.DeviceID,
		"publicKey": joiner.PublicKey,
		"signature": sig,
	}, &out, true, true)
	return out.Device, err
}

func (c *Client) ClaimDeviceInvite(ctx context.Context, inviteID, serverSecret, deviceName, platform, role string, claimMAC []byte) (pollSecret string, expiresAt time.Time, err error) {
	if c.DeviceID == "" || len(c.DevicePriv) != ed25519.PrivateKeySize {
		return "", time.Time{}, errors.New("device Ed25519 key is required")
	}
	pub := c.DevicePriv.Public().(ed25519.PublicKey)
	ts := time.Now().UTC().Unix()
	proof := ed25519.Sign(c.DevicePriv, DeviceInviteClaimMessage(inviteID, c.DeviceID, pub, platform, role, ts))
	var out struct {
		PollSecret string    `json:"pollSecret"`
		ExpiresAt  time.Time `json:"expiresAt"`
	}
	err = c.do(ctx, http.MethodPost, "/v1/auth/device-invite/"+url.PathEscape(strings.TrimSpace(inviteID))+"/claim", map[string]any{
		"serverSecret": serverSecret,
		"deviceId":     c.DeviceID,
		"deviceName":   deviceName,
		"platform":     platform,
		"role":         role,
		"publicKey":    []byte(pub),
		"timestamp":    ts,
		"proof":        proof,
		"claimMac":     claimMAC,
	}, &out, false, false)
	return out.PollSecret, out.ExpiresAt, err
}

func (c *Client) PollDeviceInvite(ctx context.Context, inviteID, pollSecret string) (WebQRPollResult, error) {
	var out WebQRPollResult
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return out, errors.New("lever-cloud base URL is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/auth/device-invite/"+url.PathEscape(strings.TrimSpace(inviteID))+"/poll", nil)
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
	if out.Status == "approved" && out.Session != nil {
		c.SetTokens(out.Session.AccessToken, out.Session.RefreshToken)
	}
	return out, nil
}
