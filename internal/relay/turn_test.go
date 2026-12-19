package relay

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTURNLeaseAuthRevocationAndUsage(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var lease TURNLease
	r, err := New(Config{Mode: ModeCloud, RelayID: "local", SigningKeys: map[string]ed25519.PublicKey{"test": pub}, IssueTURN: func(l TURNLease) *TURNCredentials {
		lease = l
		return &TURNCredentials{Endpoint: "127.0.0.1:3478"}
	}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	expiry := now.Add(time.Minute).Truncate(time.Second)
	h := &hostTunnel{key: hostKey{accountID: "account", hostID: "computer"}, connected: now, maxBytes: 20}
	r.hosts[h.key] = h
	issue := func(action string, want int) {
		t.Helper()
		token, err := MintTicket(key, "test", TicketClaims{Issuer: "cloud", Subject: "computer", Action: action, AccountID: "account", TargetHostID: "computer", Protocol: ProtocolMTLS, RelayID: "local", JWTID: "unique", IssuedAt: now.Unix(), ExpiresAt: expiry.Unix(), MaxBytes: 20})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/relay/v1/turn", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.Handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("got %d want %d: %s", w.Code, want, w.Body)
		}
		if w.Code == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable TURN response")
		}
	}
	issue(ActionConnect, 403)
	issue(ActionHost, 200)
	if !lease.Active() || !lease.Expiry.Equal(expiry) || h.turnRooms.Load() != 1 {
		t.Fatal("unexpected lease")
	}
	expired := lease
	expired.Expiry = now.Add(-time.Second)
	if expired.Charge(1, true) {
		t.Fatal("expired lease")
	}
	if !lease.Charge(3, true) || !lease.Charge(16, false) || lease.Charge(2, false) || !lease.Charge(1, true) {
		t.Fatal("quota was not enforced at the ticket boundary")
	}
	if d := r.usage.swap()["account"]; d.BytesIn != 4 || d.BytesOut != 16 || r.metrics.quotaBlocked.Load() != 1 {
		t.Fatalf("usage: %+v", d)
	}
	issue(ActionHost, 429)
	lease.Release()
	if h.turnRooms.Load() != 0 {
		t.Fatal("room leaked")
	}
	h.turnBytes.Store(0)
	issue(ActionHost, 200)
	r.hosts[h.key] = &hostTunnel{key: h.key}
	if lease.Active() || lease.Charge(1, false) {
		t.Fatal("stale host session still active")
	}
	r.hosts[h.key] = h
	r.recordRevocation("account", "computer")
	if lease.Active() || lease.Charge(1, false) {
		t.Fatal("revoked device still active")
	}
	issue(ActionHost, 401)
	lease.Release()
}
