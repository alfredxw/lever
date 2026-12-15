package realtime

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// LANToken is a short-lived, single-use Ed25519-signed Centrifuge connect token
// minted locally by a paired direct-LAN or Blind Relay controller on every
// WebSocket connect or reconnect to a Host's `/peer/v1/realtime` endpoint.
type LANToken struct {
	Grant     string `json:"g"`
	Timestamp int64  `json:"t"`
	Nonce     string `json:"n"`
	Signature []byte `json:"sig"`
}

func (t LANToken) signPayload() []byte {
	return []byte("lever-lan-rt-v1\n" + t.Grant + "\n" + strconv.FormatInt(t.Timestamp, 10) + "\n" + t.Nonce)
}

// SignLANToken creates a fresh single-use signed connect token backed by a
// Host-issued LAN grant and signed by the controller's Ed25519 private key.
func SignLANToken(grant string, key ed25519.PrivateKey) (string, error) {
	if grant == "" || len(key) != ed25519.PrivateKeySize {
		return "", errors.New("invalid LAN credentials")
	}
	var rawNonce [16]byte
	if _, err := rand.Read(rawNonce[:]); err != nil {
		return "", err
	}
	tok := LANToken{
		Grant:     grant,
		Timestamp: time.Now().Unix(),
		Nonce:     base64.RawURLEncoding.EncodeToString(rawNonce[:]),
	}
	tok.Signature = ed25519.Sign(key, tok.signPayload())
	raw, err := json.Marshal(tok)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// ParseLANToken decodes and structurally validates a LANToken prior to Host
// grant verification and signature/nonce validation.
func ParseLANToken(encoded string) (LANToken, error) {
	var tok LANToken
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return tok, fmt.Errorf("decode LAN token: %w", err)
	}
	if err := json.Unmarshal(raw, &tok); err != nil {
		return tok, fmt.Errorf("parse LAN token: %w", err)
	}
	if tok.Grant == "" || tok.Nonce == "" || len(tok.Signature) != ed25519.SignatureSize {
		return tok, errors.New("malformed LAN token")
	}
	return tok, nil
}

// Verify checks the timestamp skew (±60s) and Ed25519 signature against pub.
func (t LANToken) Verify(pub ed25519.PublicKey, now time.Time) bool {
	if len(pub) != ed25519.PublicKeySize {
		return false
	}
	skew := now.Unix() - t.Timestamp
	if skew < -60 || skew > 60 {
		return false
	}
	return ed25519.Verify(pub, t.signPayload(), t.Signature)
}
