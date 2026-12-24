package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestMeteredWriterSoftThrottleKeepsStreamAlive(t *testing.T) {
	r, err := New(Config{Mode: ModeStandalone, Secret: "secret"})
	if err != nil {
		t.Fatalf("New relay: %v", err)
	}
	var dst bytes.Buffer
	var rem atomic.Int64
	rem.Store(64)

	// High enough rate for fast deterministic unit execution while proving
	// transition past remaining budget does not return errQuotaExceeded.
	lim := rate.NewLimiter(rate.Limit(10<<20), 64<<10)
	mw := &meteredWriter{
		ctx:         context.Background(),
		dst:         &dst,
		relay:       r,
		accountID:   "acc-soft",
		enforced:    true,
		remaining:   &rem,
		softLimiter: lim,
	}

	payload := bytes.Repeat([]byte("a"), 256)
	n, err := mw.Write(payload)
	if err != nil || n != len(payload) {
		t.Fatalf("expected soft-throttled write to succeed without disconnect, got n=%d err=%v", n, err)
	}
	if dst.Len() != len(payload) {
		t.Fatalf("expected %d bytes written, got %d", len(payload), dst.Len())
	}
}

func TestHandleTURNRejectsTurnBlockedTicket(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	r, err := New(Config{
		Mode:        ModeCloud,
		RelayID:     "relay-1",
		SigningKeys: map[string]ed25519.PublicKey{"k1": pub},
		IssueTURN: func(TURNLease) *TURNCredentials {
			return &TURNCredentials{Endpoint: "turn:127.0.0.1:3478"}
		},
	})
	if err != nil {
		t.Fatalf("New relay: %v", err)
	}

	// Seed an online host tunnel marked TurnBlocked.
	key := hostKey{accountID: "acc-free", hostID: "host-1"}
	r.mu.Lock()
	r.hosts[key] = &hostTunnel{
		key:         key,
		turnBlocked: true,
		connected:   time.Now().UTC(),
		bridges:     map[*activeBridge]struct{}{},
	}
	r.mu.Unlock()

	now := time.Now().UTC()
	tok, err := MintTicket(priv, "k1", TicketClaims{
		Issuer:       "https://api.test",
		Subject:      "host-1",
		Action:       ActionHost,
		AccountID:    "acc-free",
		RelayID:      "relay-1",
		Plan:         "free",
		RateLimitBPS: 256 << 10,
		TurnBlocked:  true,
		IssuedAt:     now.Unix(),
		ExpiresAt:    now.Add(time.Hour).Unix(),
		JWTID:        "jti-turn-blocked",
	})
	if err != nil {
		t.Fatalf("MintTicket: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/relay/v1/turn", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Lever-Device-ID", "host-1")
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when turnBlocked, got %d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["code"] != "relay_quota_turn_paused" {
		t.Fatalf("expected relay_quota_turn_paused code, got %+v", out)
	}
}
