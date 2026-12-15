package remoteproto

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// CertSPKIPin returns the canonical base64url-encoded SHA-256 hash of a
// certificate's SubjectPublicKeyInfo bytes.
func CertSPKIPin(cert *x509.Certificate) string {
	if cert == nil || len(cert.RawSubjectPublicKeyInfo) == 0 {
		return ""
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// PublicKeySPKIPin returns the canonical base64url-encoded SHA-256 hash of a
// public key's PKIX SubjectPublicKeyInfo encoding.
func PublicKeySPKIPin(pub any) (string, error) {
	spki, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(spki)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// ValidTLSPin reports whether pin is a canonical 43-character base64url
// SHA-256 SPKI fingerprint.
func ValidTLSPin(pin string) bool {
	pin = strings.TrimSpace(pin)
	if len(pin) != 43 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(pin)
	return err == nil && len(raw) == sha256.Size && base64.RawURLEncoding.EncodeToString(raw) == pin
}

// VerifyPinnedPeerCert verifies that the peer presented a currently valid leaf
// certificate whose SubjectPublicKeyInfo matches the pinned SHA-256 digest.
func VerifyPinnedPeerCert(cs tls.ConnectionState, pin string) error {
	pin = strings.TrimSpace(pin)
	if !ValidTLSPin(pin) {
		return errors.New("invalid server TLS pin")
	}
	expected, _ := base64.RawURLEncoding.DecodeString(pin)
	if len(cs.PeerCertificates) == 0 {
		return errors.New("server presented no TLS certificate")
	}
	leaf := cs.PeerCertificates[0]
	now := time.Now()
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return errors.New("server TLS certificate is expired or not yet valid")
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	if subtle.ConstantTimeCompare(sum[:], expected) != 1 {
		return errors.New("server TLS certificate fingerprint mismatch")
	}
	return nil
}

// PinnedTLSConfig returns a TLS client configuration pinned to a Hub's SPKI
// fingerprint rather than the system WebPKI trust store.
func PinnedTLSConfig(pin string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true,
		ClientSessionCache: hubTLSSessionCache,
		VerifyConnection: func(cs tls.ConnectionState) error {
			return VerifyPinnedPeerCert(cs, pin)
		},
	}
}

var (
	pinnedTransportsMu sync.Mutex
	pinnedTransports   = map[string]*http.Transport{}
)

// PinnedTransport returns a pooled HTTP/1.1 transport verified by the given
// Hub SPKI pin. HTTP/1.1 is preserved so WebSocket upgrades work over the same
// transport.
func PinnedTransport(pin string) *http.Transport {
	pinnedTransportsMu.Lock()
	defer pinnedTransportsMu.Unlock()
	if tr := pinnedTransports[pin]; tr != nil {
		return tr
	}
	if len(pinnedTransports) >= 32 {
		for k, tr := range pinnedTransports {
			tr.CloseIdleConnections()
			delete(pinnedTransports, k)
		}
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           HubDialContext,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   12,
		IdleConnTimeout:       45 * time.Second,
		TLSHandshakeTimeout:   12 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       PinnedTLSConfig(pin),
	}
	pinnedTransports[pin] = tr
	return tr
}

// PinnedClient returns an HTTP client configured with the standard Hub timeout,
// redirect policy, and SPKI-pinned transport.
func PinnedClient(pin string) *http.Client {
	return &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: Client.CheckRedirect,
		Transport:     PinnedTransport(pin),
	}
}
