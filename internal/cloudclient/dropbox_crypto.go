package cloudclient

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"

	"golang.org/x/crypto/curve25519"
)

var (
	// ed25519FieldPrime is p = 2^255 - 19.
	ed25519FieldPrime = func() *big.Int {
		p := new(big.Int).Lsh(big.NewInt(1), 255)
		return p.Sub(p, big.NewInt(19))
	}()
	bigOne = big.NewInt(1)
)

// ed25519PrivateKeyToCurve25519 derives the RFC 8032 / X25519 scalar from an
// Ed25519 private key seed.
func ed25519PrivateKeyToCurve25519(priv ed25519.PrivateKey) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key")
	}
	h := sha512.Sum512(priv.Seed())
	h[0] &= 248
	h[31] &= 127
	h[31] |= 64
	out := make([]byte, 32)
	copy(out, h[:32])
	return out, nil
}

// ed25519PublicKeyToCurve25519 converts an Edwards25519 public key into its
// birationally equivalent Montgomery X25519 u-coordinate: u = (1 + y) / (1 - y) mod p.
func ed25519PublicKeyToCurve25519(pub ed25519.PublicKey) ([]byte, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 public key")
	}
	// Little-endian y-coordinate with top sign bit cleared.
	var yLE [32]byte
	copy(yLE[:], pub)
	yLE[31] &= 0x7f
	// Reverse to big-endian for math/big.
	var yBE [32]byte
	for i := 0; i < 32; i++ {
		yBE[i] = yLE[31-i]
	}
	y := new(big.Int).SetBytes(yBE[:])
	if y.Cmp(ed25519FieldPrime) >= 0 {
		return nil, errors.New("Ed25519 public key y out of range")
	}
	num := new(big.Int).Add(bigOne, y)
	num.Mod(num, ed25519FieldPrime)
	den := new(big.Int).Sub(bigOne, y)
	den.Mod(den, ed25519FieldPrime)
	inv := new(big.Int).ModInverse(den, ed25519FieldPrime)
	if inv == nil {
		return nil, errors.New("degenerate Ed25519 public key")
	}
	u := new(big.Int).Mul(num, inv)
	u.Mod(u, ed25519FieldPrime)
	uBE := u.FillBytes(make([]byte, 32))
	uLE := make([]byte, 32)
	for i := 0; i < 32; i++ {
		uLE[i] = uBE[31-i]
	}
	return uLE, nil
}

// DeriveDropboxKey performs X25519 ECDH between two paired Lever devices'
// Ed25519 keys so offline dropbox items can be sealed end-to-end without
// requiring both devices to be online simultaneously.
func DeriveDropboxKey(localPriv ed25519.PrivateKey, peerPub ed25519.PublicKey) ([]byte, error) {
	xPriv, err := ed25519PrivateKeyToCurve25519(localPriv)
	if err != nil {
		return nil, err
	}
	xPub, err := ed25519PublicKeyToCurve25519(peerPub)
	if err != nil {
		return nil, err
	}
	shared, err := curve25519.X25519(xPriv, xPub)
	if err != nil {
		return nil, err
	}
	// Domain-separated SHA-256 key derivation over the X25519 shared secret.
	h := sha256.New()
	h.Write([]byte("lever-dropbox-e2ee-v1\n"))
	h.Write(shared)
	return h.Sum(nil), nil
}

// DeriveDropboxReplaceKey derives an opaque 64-character lowercase hex slot key
// from the ECDH dropbox key and logical slot name. The relay only sees the
// blind HMAC tag and can atomically supersede stale un-drained blobs from the
// same sender for the same resource without learning resource IDs or content.
func DeriveDropboxReplaceKey(localPriv ed25519.PrivateKey, peerPub ed25519.PublicKey, slot string) (string, error) {
	slot = strings.TrimSpace(slot)
	if slot == "" {
		return "", nil
	}
	key, err := DeriveDropboxKey(localPriv, peerPub)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("lever-dropbox-slot-v1\n"))
	mac.Write([]byte(slot))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// SealDropboxPayload encrypts plaintext with AES-256-GCM using the ECDH key
// derived between senderPriv and recipientPub, authenticated with context aad.
func SealDropboxPayload(senderPriv ed25519.PrivateKey, recipientPub ed25519.PublicKey, aad, plaintext []byte) ([]byte, error) {
	key, err := DeriveDropboxKey(senderPriv, recipientPub)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nil, nil, plaintext, aad), nil
}

// OpenDropboxPayload decrypts an AES-256-GCM dropbox ciphertext sealed by senderPub.
func OpenDropboxPayload(recipientPriv ed25519.PrivateKey, senderPub ed25519.PublicKey, aad, ciphertext []byte) ([]byte, error) {
	key, err := DeriveDropboxKey(recipientPriv, senderPub)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nil, ciphertext, aad)
}
