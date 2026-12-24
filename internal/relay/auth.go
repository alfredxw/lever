package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TicketClaims matches lever-cloud's RelayTicketClaims JWT wire contract.
type TicketClaims struct {
	Issuer       string `json:"iss"`
	Subject      string `json:"sub"`
	Action       string `json:"act"` // "host" | "connect"
	AccountID    string `json:"aid"`
	TargetHostID string `json:"tgt,omitempty"`
	RelayID      string `json:"rid"`
	Protocol     string `json:"proto,omitempty"` // "mtls-v1" | "web-e2ee-v1"
	Plan         string `json:"plan"`
	MaxBytes     int64  `json:"maxBytes,omitempty"`
	RateLimitBPS int64  `json:"rateLimitBps,omitempty"`
	TurnBlocked  bool   `json:"turnBlocked,omitempty"`
	Reusable     bool   `json:"reuse,omitempty"`
	IssuedAt     int64  `json:"iat"`
	ExpiresAt    int64  `json:"exp"`
	JWTID        string `json:"jti"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
}

// MintTicket signs a compact RFC 8037 EdDSA JWT using priv and kid.
func MintTicket(priv ed25519.PrivateKey, kid string, claims TicketClaims) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("invalid Ed25519 private key")
	}
	hdrBytes, err := json.Marshal(jwtHeader{Alg: "EdDSA", Typ: "JWT", Kid: kid})
	if err != nil {
		return "", err
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := ed25519.Sign(priv, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// ParseEd25519PublicKey decodes a 32-byte Ed25519 public key from base64url or standard base64.
func ParseEd25519PublicKey(raw string) (ed25519.PublicKey, error) {
	raw = strings.TrimSpace(raw)
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		b, err = base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return nil, errors.New("invalid base64 Ed25519 public key")
		}
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid Ed25519 public key length %d (want 32)", len(b))
	}
	return ed25519.PublicKey(b), nil
}

// KeySet stores trusted control-plane Ed25519 public keys keyed by kid and
// refreshes them from /.well-known/lever-control.json to support seamless rotation.
type KeySet struct {
	mu                 sync.RWMutex
	refreshMu          sync.Mutex
	keys               map[string]ed25519.PublicKey
	staticKeys         map[string]ed25519.PublicKey
	wellKnownURL       string
	issuer             string
	httpClient         *http.Client
	lastUnknownRefresh time.Time
}

func newKeySet(controlPlaneOrigin string, staticKeys map[string]ed25519.PublicKey, client *http.Client) *KeySet {
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	ks := &KeySet{
		keys:       map[string]ed25519.PublicKey{},
		staticKeys: map[string]ed25519.PublicKey{},
		httpClient: client,
	}
	for kid, pub := range staticKeys {
		if len(pub) == ed25519.PublicKeySize {
			ks.staticKeys[kid] = append(ed25519.PublicKey(nil), pub...)
			ks.keys[kid] = append(ed25519.PublicKey(nil), pub...)
		}
	}
	origin := strings.TrimRight(strings.TrimSpace(controlPlaneOrigin), "/")
	if origin != "" {
		ks.wellKnownURL = origin + "/.well-known/lever-control.json"
	}
	return ks
}

func (k *KeySet) Count() int {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return len(k.keys)
}

func (k *KeySet) lookup(kid string) (ed25519.PublicKey, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if kid != "" {
		pub, ok := k.keys[kid]
		return pub, ok
	}
	if len(k.keys) == 1 {
		for _, pub := range k.keys {
			return pub, true
		}
	}
	return nil, false
}

// Refresh fetches /.well-known/lever-control.json and merges discovered Ed25519 keys.
func (k *KeySet) Refresh(ctx context.Context) error {
	if k.wellKnownURL == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.wellKnownURL, nil)
	if err != nil {
		return err
	}
	resp, err := k.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("well-known HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var doc struct {
		Issuer           string `json:"issuer"`
		SigningKeyID     string `json:"signingKeyId"`
		Ed25519PublicKey string `json:"ed25519PublicKey"`
		JWKS             struct {
			Keys []struct {
				Kty string `json:"kty"`
				Crv string `json:"crv"`
				Alg string `json:"alg"`
				Kid string `json:"kid"`
				X   string `json:"x"`
			} `json:"keys"`
		} `json:"jwks"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&doc); err != nil {
		return fmt.Errorf("decode well-known: %w", err)
	}
	discovered := map[string]ed25519.PublicKey{}
	for _, jwk := range doc.JWKS.Keys {
		if jwk.Kty != "OKP" || jwk.Crv != "Ed25519" || jwk.X == "" {
			continue
		}
		pub, err := ParseEd25519PublicKey(jwk.X)
		if err != nil {
			continue
		}
		kid := jwk.Kid
		if kid == "" {
			kid = doc.SigningKeyID
		}
		discovered[kid] = pub
	}
	if doc.Ed25519PublicKey != "" {
		if pub, err := ParseEd25519PublicKey(doc.Ed25519PublicKey); err == nil {
			discovered[doc.SigningKeyID] = pub
		}
	}
	if len(discovered) == 0 {
		return errors.New("well-known contained no valid Ed25519 keys")
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	merged := make(map[string]ed25519.PublicKey, len(k.staticKeys)+len(discovered))
	for kid, pub := range k.staticKeys {
		merged[kid] = pub
	}
	for kid, pub := range discovered {
		merged[kid] = pub
	}
	k.keys = merged
	if doc.Issuer != "" {
		k.issuer = strings.TrimRight(doc.Issuer, "/")
	}
	return nil
}

func (k *KeySet) maybeRefreshForUnknownKid(ctx context.Context, kid string) {
	if k.wellKnownURL == "" {
		return
	}
	k.refreshMu.Lock()
	defer k.refreshMu.Unlock()
	if _, ok := k.lookup(kid); ok {
		return
	}
	if !k.lastUnknownRefresh.IsZero() && time.Since(k.lastUnknownRefresh) < 10*time.Second {
		return
	}
	k.lastUnknownRefresh = time.Now()
	rCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_ = k.Refresh(rCtx)
}

// Verify parses and verifies an EdDSA RelayTicket JWT using the KeySet.
func (k *KeySet) Verify(ctx context.Context, token string, expectedRelayID string, now time.Time) (TicketClaims, error) {
	var claims TicketClaims
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims, errors.New("malformed jwt")
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return claims, errors.New("invalid jwt header encoding")
	}
	var hdr jwtHeader
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil || hdr.Alg != "EdDSA" {
		return claims, errors.New("unsupported jwt alg")
	}
	pub, ok := k.lookup(hdr.Kid)
	if !ok {
		k.maybeRefreshForUnknownKid(ctx, hdr.Kid)
		pub, ok = k.lookup(hdr.Kid)
		if !ok {
			return claims, errors.New("unknown signing key id")
		}
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return claims, errors.New("invalid jwt signature encoding")
	}
	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(pub, []byte(signingInput), sig) {
		return claims, errors.New("invalid jwt signature")
	}
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims, errors.New("invalid jwt payload encoding")
	}
	if err := json.Unmarshal(payloadRaw, &claims); err != nil {
		return claims, fmt.Errorf("invalid jwt claims: %w", err)
	}
	if claims.ExpiresAt <= now.Unix() {
		return claims, errors.New("ticket expired")
	}
	if claims.IssuedAt > now.Unix()+60 {
		return claims, errors.New("ticket issued in future")
	}
	if claims.Subject == "" || claims.AccountID == "" {
		return claims, errors.New("ticket missing subject or accountId")
	}
	if expectedRelayID != "" && claims.RelayID != "" && claims.RelayID != expectedRelayID {
		return claims, fmt.Errorf("ticket minted for relay %q, not %q", claims.RelayID, expectedRelayID)
	}
	k.mu.RLock()
	iss := k.issuer
	k.mu.RUnlock()
	if iss != "" && claims.Issuer != "" && strings.TrimRight(claims.Issuer, "/") != iss {
		return claims, errors.New("ticket issuer mismatch")
	}
	return claims, nil
}

// jtiCache prevents single-use connect ticket replay within the ticket's TTL.
type jtiCache struct {
	mu      sync.Mutex
	entries map[string]int64
}

func newJTICache() *jtiCache {
	return &jtiCache{entries: map[string]int64{}}
}

func (c *jtiCache) isUsed(jti string, nowUnix int64) bool {
	if jti == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, exists := c.entries[jti]
	return exists && exp >= nowUnix
}

func (c *jtiCache) consume(jti string, expUnix, nowUnix int64) bool {
	if jti == "" {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if exp, exists := c.entries[jti]; exists && exp >= nowUnix {
		return false
	}
	if len(c.entries) >= 16384 {
		c.pruneLocked(nowUnix)
	}
	if len(c.entries) >= 32768 {
		// Safety valve under flood: drop everything expired or oldest entries.
		clear(c.entries)
	}
	c.entries[jti] = expUnix
	return true
}

func (c *jtiCache) prune(nowUnix int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(nowUnix)
}

func (c *jtiCache) pruneLocked(nowUnix int64) {
	for k, exp := range c.entries {
		if exp < nowUnix {
			delete(c.entries, k)
		}
	}
}

type authPrincipal struct {
	AccountID    string
	DeviceID     string
	TargetHostID string
	Protocol     string
	Action       string
	Plan         string
	MaxBytes     int64
	RateLimitBPS int64
	TurnBlocked  bool
	Reusable     bool
	JWTID        string
	ExpiresAt    time.Time
}

func validDeviceID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func validProtocol(proto string) bool {
	return proto == ProtocolMTLS || proto == ProtocolWebE2EE
}

func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) >= 8 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// extractRequestTicket extracts a credential from Authorization: Bearer,
// Sec-WebSocket-Protocol (lever-ticket.<tok>), or ?ticket= query fallback.
func extractRequestTicket(r *http.Request) (token string, matchedSubproto string) {
	if tok := bearerToken(r); tok != "" {
		return tok, ""
	}
	for _, hdr := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(hdr, ",") {
			p := strings.TrimSpace(part)
			if tok, ok := strings.CutPrefix(p, SubprotocolTicketPrefix); ok && tok != "" {
				return tok, p
			}
		}
	}
	if tok := strings.TrimSpace(r.URL.Query().Get("ticket")); tok != "" {
		return tok, ""
	}
	return "", ""
}

func constantTimeSecretMatch(got, want string) bool {
	if want == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (r *Relay) authenticate(ctx context.Context, action, token, deviceID, targetHostID, proto string, checkUsed bool) (authPrincipal, int, error) {
	if token == "" {
		return authPrincipal{}, http.StatusUnauthorized, errors.New("missing relay credential")
	}

	if r.cfg.Mode == ModeStandalone {
		if !constantTimeSecretMatch(token, r.cfg.Secret) {
			r.metrics.rejectedAuth.Add(1)
			return authPrincipal{}, http.StatusUnauthorized, errors.New("invalid relay secret")
		}
		if !validDeviceID(deviceID) {
			return authPrincipal{}, http.StatusBadRequest, errors.New("valid deviceId is required")
		}
		if action == ActionConnect {
			if !validDeviceID(targetHostID) {
				return authPrincipal{}, http.StatusBadRequest, errors.New("valid targetHostId is required")
			}
			if proto == "" {
				proto = ProtocolMTLS
			}
			if !validProtocol(proto) {
				return authPrincipal{}, http.StatusBadRequest, errors.New("unsupported protocol")
			}
		}
		return authPrincipal{
			AccountID:    StandaloneAccountID,
			DeviceID:     deviceID,
			TargetHostID: targetHostID,
			Protocol:     proto,
			Action:       action,
			Plan:         "standalone",
		}, http.StatusOK, nil
	}

	now := time.Now().UTC()
	claims, err := r.keySet.Verify(ctx, token, r.cfg.RelayID, now)
	if err != nil {
		r.metrics.rejectedAuth.Add(1)
		return authPrincipal{}, http.StatusUnauthorized, err
	}
	if claims.Action != action {
		r.metrics.rejectedAuth.Add(1)
		return authPrincipal{}, http.StatusForbidden, fmt.Errorf("ticket action %q not permitted for %q", claims.Action, action)
	}
	if !validDeviceID(claims.Subject) {
		return authPrincipal{}, http.StatusBadRequest, errors.New("invalid ticket subject")
	}
	if r.isRevoked(claims.AccountID, claims.Subject, claims.IssuedAt) ||
		(action == ActionConnect && r.isRevoked(claims.AccountID, claims.TargetHostID, claims.IssuedAt)) {
		r.metrics.rejectedAuth.Add(1)
		return authPrincipal{}, http.StatusUnauthorized, errors.New("device or account has been revoked")
	}
	if action == ActionConnect {
		if !validDeviceID(claims.TargetHostID) {
			return authPrincipal{}, http.StatusBadRequest, errors.New("ticket missing valid target host")
		}
		if claims.Protocol == "" {
			claims.Protocol = ProtocolMTLS
		}
		if !validProtocol(claims.Protocol) {
			return authPrincipal{}, http.StatusBadRequest, errors.New("unsupported ticket protocol")
		}
		if checkUsed && !claims.Reusable && r.jti.isUsed(claims.JWTID, now.Unix()) {
			r.metrics.rejectedAuth.Add(1)
			return authPrincipal{}, http.StatusUnauthorized, errors.New("ticket already used")
		}
	}
	return authPrincipal{
		AccountID:    claims.AccountID,
		DeviceID:     claims.Subject,
		TargetHostID: claims.TargetHostID,
		Protocol:     claims.Protocol,
		Action:       claims.Action,
		Plan:         claims.Plan,
		MaxBytes:     claims.MaxBytes,
		RateLimitBPS: claims.RateLimitBPS,
		TurnBlocked:  claims.TurnBlocked,
		Reusable:     claims.Reusable,
		JWTID:        claims.JWTID,
		ExpiresAt:    time.Unix(claims.ExpiresAt, 0).UTC(),
	}, http.StatusOK, nil
}

// consumeConnectTicket atomically marks a single-use cloud connect ticket as
// spent once the target host has been confirmed online, so a 503 offline reply
// never burns the caller's ticket. Reusable Connect Leases skip single-use burn
// (end-to-end replay protection is enforced by the inner mtls-v1 / web-e2ee-v2 handshake).
func (r *Relay) consumeConnectTicket(p authPrincipal) error {
	if r.cfg.Mode != ModeCloud || p.Action != ActionConnect || p.Reusable {
		return nil
	}
	if !r.jti.consume(p.JWTID, p.ExpiresAt.Unix(), time.Now().UTC().Unix()) {
		r.metrics.rejectedAuth.Add(1)
		return errors.New("ticket already used")
	}
	return nil
}
