package relay

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEnrollmentIsAuthenticatedHostBoundAndSingleUse(t *testing.T) {
	const secret = "private-standalone-owner-secret"
	r, err := New(Config{Mode: ModeStandalone, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	tunnel := &hostTunnel{}
	r.hosts[hostKey{accountID: StandaloneAccountID, hostID: "host"}] = tunnel
	s := httptest.NewTLSServer(r.Handler())
	defer s.Close()
	cfg := s.Client().Transport.(*http.Transport).TLSClientConfig
	ctx := t.Context()
	if _, err := IssueEnrollment(ctx, s.URL, "host", "wrong", cfg); err == nil {
		t.Fatal("unauthorized issue")
	}
	token, err := IssueEnrollment(ctx, s.URL, "host", secret, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RedeemEnrollment(ctx, s.URL, "other", token, cfg); err == nil {
		t.Fatal("wrong host")
	}
	var n atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if value, err := RedeemEnrollment(ctx, s.URL, "host", token, cfg); err == nil && value == secret {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("redemptions: %d", n.Load())
	}
	tunnel.mu.Lock()
	tunnel.invite = enrollment{token: token, until: time.Now().Add(-time.Second)}
	tunnel.mu.Unlock()
	if _, err := RedeemEnrollment(ctx, s.URL, "host", token, cfg); err == nil {
		t.Fatal("expired invite accepted")
	}
}
