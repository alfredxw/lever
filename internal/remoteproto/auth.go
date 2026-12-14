package remoteproto

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

func NewID() string { return uuid.NewString() }
func Token() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func Digest(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }

func (p PairInput) challenge() []byte {
	recGrant := ""
	if p.Reciprocal != nil {
		recGrant = p.Reciprocal.Grant
	}
	return []byte(strings.Join([]string{
		"lever-pair-v2",
		p.ID,
		base64.RawURLEncoding.EncodeToString(p.PublicKey),
		strings.ToUpper(strings.TrimSpace(p.Code)),
		string(p.Role),
		p.Name,
		p.Platform,
		recGrant,
	}, "\n"))
}
func (p *PairInput) Sign(key ed25519.PrivateKey) { p.Proof = ed25519.Sign(key, p.challenge()) }
func (p PairInput) Valid() bool {
	_, err := uuid.Parse(p.ID)
	return err == nil && len(p.PublicKey) == ed25519.PublicKeySize && p.Role.Valid() && len(p.Name) > 0 && len(p.Name) <= 160 && len(p.Platform) <= 64 && ed25519.Verify(p.PublicKey, p.challenge(), p.Proof)
}

func Origin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" || (u.Scheme != "https" && !(u.Scheme == "http" && Loopback(u.Hostname()))) {
		return "", errors.New("use an HTTPS Hub origin or HTTP on loopback")
	}
	return u.Scheme + "://" + u.Host, nil
}
func Loopback(name string) bool { return name == "localhost" || net.ParseIP(name).IsLoopback() }

func signedMessage(r *http.Request, body []byte) []byte {
	return []byte(strings.Join([]string{"lever-device-v1", r.Method, r.URL.RequestURI(), r.Header.Get("X-Lever-Time"), r.Header.Get("X-Lever-Nonce"), Digest([]byte(r.Header.Get("Authorization"))), Digest(body)}, "\n"))
}
func Sign(r *http.Request, token string, key ed25519.PrivateKey, body []byte) {
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Lever-Time", strconv.FormatInt(time.Now().Unix(), 10))
	r.Header.Set("X-Lever-Nonce", NewID())
	r.Header.Set("X-Lever-Signature", base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, signedMessage(r, body))))
}
func Verify(r *http.Request, key ed25519.PublicKey, body []byte, now time.Time) bool {
	ts, err := strconv.ParseInt(r.Header.Get("X-Lever-Time"), 10, 64)
	if err != nil || ts < now.Unix()-60 || ts > now.Unix()+60 || len(r.Header.Get("X-Lever-Nonce")) != 36 || len(key) != ed25519.PublicKeySize {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Lever-Signature"))
	return err == nil && ed25519.Verify(key, signedMessage(r, body), sig)
}

// QUICAuthHandshake is sent on Stream #1 of a QUIC reverse tunnel to authenticate
// a Host before entering the JSON control loop. Path must be "/ws/tunnel".
type QUICAuthHandshake struct {
	Path    string      `json:"path"`
	Headers http.Header `json:"headers"`
}

// QUICAuthReply reports the Hub's authentication result for a QUIC reverse tunnel.
type QUICAuthReply struct {
	OK      bool   `json:"ok"`
	Status  int    `json:"status,omitempty"`
	Revoked bool   `json:"revoked,omitempty"`
	Error   string `json:"error,omitempty"`
}

var (
	rootCAPool         *x509.CertPool
	hubTLSSessionCache = tls.NewLRUClientSessionCache(64)
	hubDialer          = &net.Dialer{
		Timeout:       10 * time.Second,
		KeepAlive:     30 * time.Second,
		FallbackDelay: 150 * time.Millisecond,
	}
)

// HubDialContext dials Hub TCP endpoints with a fast IPv6->IPv4 Happy Eyeballs
// fallback delay (150ms) and keepalive tuned for mobile networks.
func HubDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return hubDialer.DialContext(ctx, network, addr)
}

var Client = &http.Client{
	Timeout:       20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport:     HubTransport(),
}

func init() {
	if ca := os.Getenv("LEVER_CA_CERT"); ca != "" {
		_ = ConfigureRootCA(ca)
	}
}

func ConfigureRootCA(pemPath string) error {
	pemPath = strings.TrimSpace(pemPath)
	if pemPath == "" {
		return nil
	}
	raw, err := os.ReadFile(pemPath)
	if err != nil {
		return err
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(raw) {
		return errors.New("no valid PEM certificates in CA file")
	}
	rootCAPool = pool
	Client = &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     HubTransport(),
	}
	return nil
}

func RootCAs() *x509.CertPool { return rootCAPool }

func HubTLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		RootCAs:            rootCAPool,
		ClientSessionCache: hubTLSSessionCache,
	}
}

func HubTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           HubDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   12,
		IdleConnTimeout:       45 * time.Second,
		TLSHandshakeTimeout:   12 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       HubTLSConfig(),
		HTTP2: &http.HTTP2Config{
			SendPingTimeout:  20 * time.Second,
			PingTimeout:      10 * time.Second,
			WriteByteTimeout: 15 * time.Second,
		},
	}
}

// IsRetryableTransportError reports whether err looks like a dropped or stale
// underlying TCP/TLS/HTTP2 connection (e.g. io.EOF after server idle close or
// mobile background socket reclamation) before an HTTP response was received.
func IsRetryableTransportError(err error) bool {
	if err == nil {
		return false
	}
	var he *HTTPError
	if errors.As(err, &he) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "http2: client conn is closed") ||
		strings.Contains(msg, "http2: client conn not usable") ||
		strings.Contains(msg, "connection reset by peer") ||
		strings.Contains(msg, "broken pipe")
}

func Exchange(client *http.Client, r *http.Request, out any) error {
	resp, err := client.Do(reqOrNil(r))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &HTTPError{
			Status:  resp.StatusCode,
			Message: strings.TrimSpace(string(b)),
			Revoked: resp.Header.Get(HeaderRevoked) == "1",
		}
	}
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func reqOrNil(r *http.Request) *http.Request { return r }

const HeaderRevoked = "X-Lever-Revoked"

type HTTPError struct {
	Status  int
	Message string
	Revoked bool
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message) }
func Decode(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}
