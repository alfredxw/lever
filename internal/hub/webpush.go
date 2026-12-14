package hub

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
	"lever/internal/pushclient"
)

type WebPushSubscription struct {
	Endpoint       string `json:"endpoint"`
	P256DH         string `json:"p256dh"`
	Auth           string `json:"auth"`
	NotifyRequests bool   `json:"notifyRequests"`
	NotifyAlerts   bool   `json:"notifyAlerts"`
	NotifyResults  bool   `json:"notifyResults"`
	NotifyFailures bool   `json:"notifyFailures"`
}

type WebPushPayload struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag,omitempty"`
	URL   string `json:"url,omitempty"`
}

func (h *Hub) ensureVAPIDKey(ctx context.Context) (*ecdsa.PrivateKey, string, error) {
	var rawPriv []byte
	err := h.db.QueryRowContext(ctx, "SELECT private_key FROM webpush_vapid WHERE singleton=1").Scan(&rawPriv)
	if errors.Is(err, sql.ErrNoRows) {
		priv, genErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if genErr != nil {
			return nil, "", genErr
		}
		ecdhKey, convErr := priv.ECDH()
		if convErr != nil {
			return nil, "", convErr
		}
		privBytes := ecdhKey.Bytes()
		pubBytes := ecdhKey.PublicKey().Bytes()
		if err := write(h.db, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO webpush_vapid(singleton,private_key,public_key) VALUES(1,?,?)`, privBytes, pubBytes)
			return err
		}); err != nil {
			return nil, "", err
		}
		if err := h.db.QueryRowContext(ctx, "SELECT private_key FROM webpush_vapid WHERE singleton=1").Scan(&rawPriv); err != nil {
			return nil, "", err
		}
	} else if err != nil {
		return nil, "", err
	}
	ecdhKey, err := ecdh.P256().NewPrivateKey(rawPriv)
	if err != nil {
		return nil, "", err
	}
	pubUncompressed := ecdhKey.PublicKey().Bytes()
	priv := &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(pubUncompressed[1:33]),
			Y:     new(big.Int).SetBytes(pubUncompressed[33:65]),
		},
		D: new(big.Int).SetBytes(rawPriv),
	}
	return priv, base64.RawURLEncoding.EncodeToString(pubUncompressed), nil
}

func (h *Hub) webPushVAPIDKey(w http.ResponseWriter, r *http.Request, a principal) error {
	if a.user == "" {
		return denied
	}
	_, pub, err := h.ensureVAPIDKey(r.Context())
	if err != nil {
		return err
	}
	return send(w, map[string]any{
		"available": true,
		"publicKey": pub,
	})
}

func (h *Hub) webPushSubscription(w http.ResponseWriter, r *http.Request, a principal) error {
	if a.user == "" {
		return denied
	}
	sessionID := a.session
	if sessionID == "" {
		sessionID = a.device
	}
	switch r.Method {
	case http.MethodGet:
		var endpoint string
		var req, alert, res, fail int
		err := h.db.QueryRowContext(r.Context(), `SELECT endpoint,notify_requests,notify_alerts,notify_results,notify_failures
			FROM webpush_subscriptions WHERE user_id=? AND session_id=?`, a.user, sessionID).Scan(&endpoint, &req, &alert, &res, &fail)
		if errors.Is(err, sql.ErrNoRows) {
			return send(w, map[string]any{
				"enabled":        false,
				"notifyRequests": true,
				"notifyAlerts":   true,
				"notifyResults":  true,
				"notifyFailures": true,
			})
		}
		if err != nil {
			return err
		}
		return send(w, map[string]any{
			"enabled":        true,
			"endpoint":       endpoint,
			"notifyRequests": req != 0,
			"notifyAlerts":   alert != 0,
			"notifyResults":  res != 0,
			"notifyFailures": fail != 0,
		})
	case http.MethodPut:
		var in struct {
			Endpoint string `json:"endpoint"`
			Keys     struct {
				P256DH string `json:"p256dh"`
				Auth   string `json:"auth"`
			} `json:"keys"`
			Locale         string `json:"locale,omitempty"`
			NotifyRequests *bool  `json:"notifyRequests,omitempty"`
			NotifyAlerts   *bool  `json:"notifyAlerts,omitempty"`
			NotifyResults  *bool  `json:"notifyResults,omitempty"`
			NotifyFailures *bool  `json:"notifyFailures,omitempty"`
		}
		if err := read(r, &in); err != nil {
			return err
		}
		u, err := url.Parse(strings.TrimSpace(in.Endpoint))
		if err != nil || u.Host == "" || len(in.Endpoint) > 2048 || !h.isAllowedWebPushURL(u) {
			return invalid("invalid web push endpoint")
		}
		p256Bytes, err := decodeB64URL(in.Keys.P256DH)
		if err != nil || len(p256Bytes) != 65 || p256Bytes[0] != 0x04 {
			return invalid("invalid web push p256dh key")
		}
		if _, err := ecdh.P256().NewPublicKey(p256Bytes); err != nil {
			return invalid("invalid web push p256dh key")
		}
		authBytes, err := decodeB64URL(in.Keys.Auth)
		if err != nil || len(authBytes) != 16 {
			return invalid("invalid web push auth secret")
		}
		reqVal, alertVal, resVal, failVal := 1, 1, 1, 1
		if in.NotifyRequests != nil {
			reqVal = boolToInt(*in.NotifyRequests)
		}
		if in.NotifyAlerts != nil {
			alertVal = boolToInt(*in.NotifyAlerts)
		}
		if in.NotifyResults != nil {
			resVal = boolToInt(*in.NotifyResults)
		}
		if in.NotifyFailures != nil {
			failVal = boolToInt(*in.NotifyFailures)
		}
		loc := pushclient.NormalizeLocale(in.Locale)
		if loc == "" {
			loc = reqLocale(r)
		}
		nowUnix := time.Now().Unix()
		if err := write(h.db, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(r.Context(), `INSERT INTO webpush_subscriptions(
				user_id,session_id,endpoint,p256dh,auth,locale,notify_requests,notify_alerts,notify_results,notify_failures,updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(user_id,session_id) DO UPDATE SET
				endpoint=excluded.endpoint,p256dh=excluded.p256dh,auth=excluded.auth,
				locale=CASE WHEN excluded.locale<>'' THEN excluded.locale ELSE webpush_subscriptions.locale END,
				notify_requests=excluded.notify_requests,notify_alerts=excluded.notify_alerts,
				notify_results=excluded.notify_results,notify_failures=excluded.notify_failures,updated_at=excluded.updated_at`,
				a.user, sessionID, strings.TrimSpace(in.Endpoint), in.Keys.P256DH, in.Keys.Auth, loc, reqVal, alertVal, resVal, failVal, nowUnix)
			return err
		}); err != nil {
			return err
		}
		return send(w, map[string]any{
			"enabled":        true,
			"endpoint":       strings.TrimSpace(in.Endpoint),
			"notifyRequests": reqVal != 0,
			"notifyAlerts":   alertVal != 0,
			"notifyResults":  resVal != 0,
			"notifyFailures": failVal != 0,
		})
	case http.MethodDelete:
		_, err := h.db.ExecContext(r.Context(), "DELETE FROM webpush_subscriptions WHERE user_id=? AND session_id=?", a.user, sessionID)
		if err != nil {
			return err
		}
		return send(w, map[string]any{"enabled": false})
	default:
		return problem{405, "method not allowed"}
	}
}

func (h *Hub) webPushTest(w http.ResponseWriter, r *http.Request, a principal) error {
	if a.user == "" {
		return denied
	}
	sessionID := a.session
	if sessionID == "" {
		sessionID = a.device
	}
	reqLoc := reqLocale(r)
	var sub WebPushSubscription
	var subLoc string
	err := h.db.QueryRowContext(r.Context(), `SELECT endpoint,p256dh,auth,locale FROM webpush_subscriptions WHERE user_id=? AND session_id=?`, a.user, sessionID).Scan(&sub.Endpoint, &sub.P256DH, &sub.Auth, &subLoc)
	if errors.Is(err, sql.ErrNoRows) {
		return problem{400, trLocale(reqLoc, "请先开启浏览器推送通知", "Enable browser push notifications first")}
	}
	if err != nil {
		return err
	}
	loc := subLoc
	if loc == "" {
		loc = reqLoc
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := h.sendWebPush(ctx, sub, WebPushPayload{
		Kind:  "test",
		Title: "Lever Hub",
		Body:  trLocale(loc, "浏览器后台推送通知工作正常", "Browser background push notifications are working"),
		Tag:   "lever:test",
		URL:   "/",
	}); err != nil {
		if errors.Is(err, errWebPushGone) {
			_, _ = h.db.ExecContext(r.Context(), "DELETE FROM webpush_subscriptions WHERE user_id=? AND session_id=?", a.user, sessionID)
			return problem{410, trLocale(loc, "浏览器推送订阅已失效，请重新开启", "Browser push subscription expired. Please re-enable it")}
		}
		slog.Warn("web push test failed", "user", a.user, "error", err)
		return problem{502, trLocale(loc, "浏览器推送网关请求失败", "Browser push gateway request failed")}
	}
	return send(w, true)
}

func isPrivateOrReservedAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	// Block RFC 6598 CGNAT (100.64.0.0/10).
	if addr.Is4() {
		b := addr.As4()
		if b[0] == 100 && (b[1]&0xc0) == 64 {
			return true
		}
	}
	return false
}

func (h *Hub) isAllowedWebPushURL(u *url.URL) bool {
	if u == nil || u.Host == "" || u.User != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if h.allowLoopbackWebPush && (scheme == "http" || scheme == "https") && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
		return true
	}
	if scheme != "https" {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return !isPrivateOrReservedAddr(ip)
	}
	return host != "localhost" && !strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".localhost")
}

func (h *Hub) webPushHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if h.allowLoopbackWebPush && ip.Unmap().IsLoopback() {
					return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				}
				if !isPrivateOrReservedAddr(ip) {
					return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				}
			}
			return nil, errors.New("web push endpoint resolved to disallowed private/local address")
		},
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// DispatchWebPushUser asynchronously sends a Web Push notification to all
// eligible, non-expired browser session subscriptions for the given user.
func (h *Hub) DispatchWebPushUser(userID, kind string, payload WebPushPayload) {
	h.DispatchWebPushUserLocalized(userID, kind, func(string) WebPushPayload { return payload })
}

// DispatchWebPushUserLocalized sends a localized Web Push payload tailored to
// each subscription's recorded locale.
func (h *Hub) DispatchWebPushUserLocalized(userID, kind string, build func(locale string) WebPushPayload) {
	if userID == "" || build == nil {
		return
	}
	filterExpr := "w.notify_results=1"
	switch kind {
	case "request":
		filterExpr = "w.notify_requests=1"
	case "failure":
		filterExpr = "w.notify_failures=1"
	case "alert":
		filterExpr = "w.notify_alerts=1"
	case "alert_failure":
		filterExpr = "(w.notify_alerts=1 OR w.notify_failures=1)"
	case "script", "notify":
		filterExpr = ""
	}
	nowUnix := time.Now().Unix()
	query := `SELECT w.session_id,w.endpoint,w.p256dh,w.auth,w.locale
		FROM webpush_subscriptions w
		JOIN sessions s ON s.id=w.session_id AND s.user_id=w.user_id AND s.expires>?
		WHERE w.user_id=?`
	if filterExpr != "" {
		query += " AND " + filterExpr
	}
	rows, err := h.rdb().Query(query, nowUnix, userID)
	if err != nil {
		return
	}
	type target struct {
		sessionID string
		locale    string
		sub       WebPushSubscription
	}
	var targets []target
	for rows.Next() {
		var t target
		if rows.Scan(&t.sessionID, &t.sub.Endpoint, &t.sub.P256DH, &t.sub.Auth, &t.locale) == nil {
			targets = append(targets, t)
		}
	}
	_ = rows.Close()
	if len(targets) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		for _, t := range targets {
			if err := h.sendWebPush(ctx, t.sub, build(t.locale)); err != nil {
				if errors.Is(err, errWebPushGone) {
					_, _ = h.db.Exec("DELETE FROM webpush_subscriptions WHERE user_id=? AND session_id=?", userID, t.sessionID)
				} else {
					slog.Debug("web push failed", "user", userID, "error", err)
				}
			}
		}
	}()
}

var errWebPushGone = errors.New("web push subscription expired")

func (h *Hub) sendWebPush(ctx context.Context, sub WebPushSubscription, payload WebPushPayload) error {
	priv, pubB64, err := h.ensureVAPIDKey(ctx)
	if err != nil {
		return err
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	body, err := encryptWebPushRFC8291(rawJSON, sub.P256DH, sub.Auth)
	if err != nil {
		return err
	}
	u, err := url.Parse(sub.Endpoint)
	if err != nil || !h.isAllowedWebPushURL(u) {
		return errors.New("disallowed web push endpoint")
	}
	audHost := u.Host
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		audHost = u.Hostname()
	}
	aud := u.Scheme + "://" + audHost
	subClaim := strings.TrimSpace(os.Getenv("LEVER_WEBPUSH_SUB"))
	if subClaim == "" {
		subClaim = "mailto:noreply@lever.example.com"
	}
	jwtToken, err := signVAPIDJWT(priv, aud, subClaim, time.Now().Add(12*time.Hour))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", "3600")
	if payload.Kind == "request" || payload.Kind == "failure" {
		req.Header.Set("Urgency", "high")
	}
	req.Header.Set("Authorization", fmt.Sprintf("vapid t=%s, k=%s", jwtToken, pubB64))
	client := h.webPushHTTPClient()
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return errWebPushGone
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("web push server returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func decodeB64URL(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

func signVAPIDJWT(priv *ecdsa.PrivateKey, aud, sub string, exp time.Time) (string, error) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claimsRaw, err := json.Marshal(map[string]any{
		"aud": aud,
		"exp": exp.Unix(),
		"sub": sub,
	})
	if err != nil {
		return "", err
	}
	claims := base64.RawURLEncoding.EncodeToString(claimsRaw)
	signingInput := header + "." + claims
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// encryptWebPushRFC8291 encodes plaintext using RFC 8291 / RFC 8188 aes128gcm.
func encryptWebPushRFC8291(plaintext []byte, p256dhB64, authB64 string) ([]byte, error) {
	uaPubBytes, err := decodeB64URL(p256dhB64)
	if err != nil {
		return nil, err
	}
	authSecret, err := decodeB64URL(authB64)
	if err != nil {
		return nil, err
	}
	uaPub, err := ecdh.P256().NewPublicKey(uaPubBytes)
	if err != nil {
		return nil, err
	}
	asPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	asPubBytes := asPriv.PublicKey().Bytes()
	sharedSecret, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}

	// RFC 8291 Section 3.3: IKM = HKDF(salt=auth_secret, IKM=ecdh_secret, info="WebPush: info\x00" || ua_public || as_public, L=32)
	keyInfo := make([]byte, 0, len("WebPush: info\x00")+len(uaPubBytes)+len(asPubBytes))
	keyInfo = append(keyInfo, "WebPush: info\x00"...)
	keyInfo = append(keyInfo, uaPubBytes...)
	keyInfo = append(keyInfo, asPubBytes...)
	ikm := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, sharedSecret, authSecret, keyInfo), ikm); err != nil {
		return nil, err
	}

	// RFC 8188 Section 2.2: CEK (16 bytes) and Nonce (12 bytes)
	cek := make([]byte, 16)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: aes128gcm\x00")), cek); err != nil {
		return nil, err
	}
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: nonce\x00")), nonce); err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// RFC 8188 single-record delimiter 0x02 appended to plaintext.
	record := make([]byte, len(plaintext)+1)
	copy(record, plaintext)
	record[len(plaintext)] = 0x02
	ciphertext := aead.Seal(nil, nonce, record, nil)

	// Header: salt (16) || rs (4, uint32 BE) || idlen (1) || keyid (asPubBytes, 65)
	const recordSize uint32 = 4096
	out := make([]byte, 0, 16+4+1+len(asPubBytes)+len(ciphertext))
	out = append(out, salt...)
	var rsBuf [4]byte
	binary.BigEndian.PutUint32(rsBuf[:], recordSize)
	out = append(out, rsBuf[:]...)
	out = append(out, byte(len(asPubBytes)))
	out = append(out, asPubBytes...)
	out = append(out, ciphertext...)
	return out, nil
}
