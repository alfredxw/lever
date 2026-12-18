package cloudclient

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"
)

func TestDropboxCryptoRoundTripAndTamperRejection(t *testing.T) {
	senderPub, senderPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	recipPub, recipPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, wrongPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	aad := []byte("lever-dropbox-v1\nsender-1\nrecip-1\ncursor")
	plain := []byte(`{"kind":"cursor","readMarks":[{"chatId":"c1","lastReadSeq":42}]}`)

	ciphertext, err := SealDropboxPayload(senderPriv, recipPub, aad, plain)
	if err != nil {
		t.Fatalf("SealDropboxPayload: %v", err)
	}
	if bytes.Contains(ciphertext, []byte("lastReadSeq")) || bytes.Contains(ciphertext, []byte("c1")) {
		t.Fatalf("ciphertext leaked plaintext bytes")
	}

	got, err := OpenDropboxPayload(recipPriv, senderPub, aad, ciphertext)
	if err != nil {
		t.Fatalf("OpenDropboxPayload: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted mismatch: got %q want %q", got, plain)
	}

	// Wrong recipient key must fail.
	if _, err := OpenDropboxPayload(wrongPriv, senderPub, aad, ciphertext); err == nil {
		t.Fatalf("expected error opening with wrong recipient private key")
	}
	// Tampered AAD must fail.
	if _, err := OpenDropboxPayload(recipPriv, senderPub, []byte("wrong-aad"), ciphertext); err == nil {
		t.Fatalf("expected error opening with tampered AAD")
	}
	// Tampered ciphertext must fail.
	tampered := append([]byte(nil), ciphertext...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := OpenDropboxPayload(recipPriv, senderPub, aad, tampered); err == nil {
		t.Fatalf("expected error opening tampered ciphertext")
	}
}

func TestVerifyEndorsementChain(t *testing.T) {
	accountID := "acc-123"
	rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
	childPub, childPriv, _ := ed25519.GenerateKey(rand.Reader)
	grandPub, _, _ := ed25519.GenerateKey(rand.Reader)
	roguePub, _, _ := ed25519.GenerateKey(rand.Reader)

	endorse := func(endorserPriv ed25519.PrivateKey, targetID string, targetPub ed25519.PublicKey, role string, expUnix int64) []byte {
		msg := EndorsementMessage(accountID, targetID, targetPub, role, expUnix)
		return ed25519.Sign(endorserPriv, msg)
	}

	now := time.Now().UTC()
	futureExp := now.Add(24 * time.Hour).Truncate(time.Second)
	pastExp := now.Add(-time.Hour).Truncate(time.Second)

	devices := []Device{
		{
			ID:        "root",
			AccountID: accountID,
			Role:      "workstation",
			PublicKey: rootPub,
			IsRoot:    true,
		},
		{
			ID:             "child",
			AccountID:      accountID,
			Role:           "workstation",
			PublicKey:      childPub,
			EndorsedBy:     "root",
			EndorsementSig: endorse(rootPriv, "child", childPub, "workstation", 0),
		},
		{
			ID:             "grand",
			AccountID:      accountID,
			Role:           "controller",
			PublicKey:      grandPub,
			EndorsedBy:     "child",
			EndorsementSig: endorse(childPriv, "grand", grandPub, "controller", futureExp.Unix()),
			EndorsementExp: &futureExp,
		},
		{
			ID:             "expired",
			AccountID:      accountID,
			Role:           "controller",
			PublicKey:      roguePub,
			EndorsedBy:     "root",
			EndorsementSig: endorse(rootPriv, "expired", roguePub, "controller", pastExp.Unix()),
			EndorsementExp: &pastExp,
		},
		{
			ID:             "forged",
			AccountID:      accountID,
			Role:           "controller",
			PublicKey:      roguePub,
			EndorsedBy:     "root",
			EndorsementSig: make([]byte, ed25519.SignatureSize),
		},
	}

	verified := VerifyEndorsementChain(accountID, devices, rootPub, now)
	for _, want := range []string{"root", "child", "grand"} {
		if _, ok := verified[want]; !ok {
			t.Fatalf("expected %s to verify, got %v", want, verified)
		}
	}
	for _, reject := range []string{"expired", "forged"} {
		if _, ok := verified[reject]; ok {
			t.Fatalf("expected %s to be rejected, but verified", reject)
		}
	}

	// Wrong pinned root key must reject everything (including root swap).
	wrongVerified := VerifyEndorsementChain(accountID, devices, roguePub, now)
	if len(wrongVerified) != 0 {
		t.Fatalf("wrong pinned root key should verify 0 devices, got %d", len(wrongVerified))
	}
}

func TestDeviceSafetyCodeCrossLanguageVector(t *testing.T) {
	pub := make(ed25519.PublicKey, ed25519.PublicKeySize)
	for i := range pub {
		pub[i] = byte(i)
	}
	if got := DeviceSafetyCode("dev-vector-1", pub); got != "B114 · 35E0" {
		t.Fatalf("DeviceSafetyCode = %q, want %q", got, "B114 · 35E0")
	}
	if got := DeviceSafetyCode("", pub); got != "" {
		t.Fatalf("expected empty code for empty id, got %q", got)
	}
	if got := DeviceSafetyCode("dev-vector-1", pub[:8]); got != "" {
		t.Fatalf("expected empty code for invalid key len, got %q", got)
	}
}
