package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cloudclient"
	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func TestDesktopHostLeaseFailoverOnNonAuthRelayFailure(t *testing.T) {
	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	host := Start(a, nil)
	defer host.Close()
	m := newRelayCloudManager(host)

	var deadRelayHits atomic.Int32
	deadRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadRelayHits.Add(1)
		http.Error(w, "upstream overloaded", http.StatusServiceUnavailable)
	}))
	defer deadRelay.Close()

	var fallbackRelayHits atomic.Int32
	fallbackRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackRelayHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer fresh-host-ticket" {
			t.Errorf("unexpected host ticket on fallback relay: %q", r.Header.Get("Authorization"))
		}
		// Return 402 to stop cleanly after proving we dialed the fresh fallback endpoint.
		http.Error(w, "reached fallback relay", http.StatusPaymentRequired)
	}))
	defer fallbackRelay.Close()

	var mintCalls atomic.Int32
	var cloudMode atomic.Int32 // 0 = fallbackRelay, 1 = deadRelay, 2 = 500 error
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/relay/host-ticket":
			mintCalls.Add(1)
			switch cloudMode.Load() {
			case 0:
				_ = json.NewEncoder(w).Encode(cloudclient.HostTicket{
					Ticket:    "fresh-host-ticket",
					ExpiresAt: time.Now().Add(24 * time.Hour),
					Relay:     cloudclient.RelayNode{ID: "relay-b", Region: "asia-northeast1", Endpoint: fallbackRelay.URL},
				})
			case 1:
				_ = json.NewEncoder(w).Encode(cloudclient.HostTicket{
					Ticket:    "still-dead-ticket",
					ExpiresAt: time.Now().Add(24 * time.Hour),
					Relay:     cloudclient.RelayNode{ID: "relay-a", Region: "cn-shanghai", Endpoint: deadRelay.URL},
				})
			default:
				http.Error(w, "control plane down", http.StatusInternalServerError)
			}
		case "/v1/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []any{}, "policyVersion": 1})
		default:
			http.NotFound(w, r)
		}
	}))
	defer cloudSrv.Close()

	cfg := CloudConfig{
		Enabled:         true,
		ControlPlaneURL: cloudSrv.URL,
		AccountID:       "acc-1",
		AccessToken:     "tok-1",
		Registered:      true,
		Endorsed:        true,
	}
	// Do not persist Enabled:true into host's shared settings DB so host.relayCloud's
	// background runCloudLoop stays idle and cannot race with our direct connectCloudOnce calls.
	// Pre-populate verifiedDevices so connectCloudOnce does not trigger a synchronous SyncCloudDevices.
	m.mu.Lock()
	m.verifiedDevices = map[string]cloudclient.Device{"self": {ID: "self"}}
	m.mu.Unlock()

	// 1. Seed a 24h hostLease pinned to deadRelay (cooldown already elapsed).
	// Non-auth HTTP 503 must refresh hostLease and immediately dial fallbackRelay.
	m.leaseMu.Lock()
	m.hostLease = &hostLeaseSlot{
		key: hostLeaseKeyFor(cfg),
		ticket: cloudclient.HostTicket{
			Ticket:    "cached-24h-ticket",
			ExpiresAt: time.Now().Add(23 * time.Hour),
			Relay:     cloudclient.RelayNode{ID: "relay-a", Region: "cn-shanghai", Endpoint: deadRelay.URL},
		},
		verifiedAt: time.Now().Add(-time.Minute),
	}
	m.leaseMu.Unlock()

	_, _ = m.connectCloudOnce(ctx, cfg)
	if deadRelayHits.Load() != 1 || fallbackRelayHits.Load() != 1 || mintCalls.Load() != 1 {
		t.Fatalf("expected dead=1 fallback=1 mint=1, got dead=%d fallback=%d mint=%d",
			deadRelayHits.Load(), fallbackRelayHits.Load(), mintCalls.Load())
	}

	// 2. When control plane still returns deadRelay, cooldown rate-limits repeated refreshes,
	// and ForceReconnect clears the cooldown without discarding the cached valid ticket.
	deadRelayHits.Store(0)
	mintCalls.Store(0)
	cloudMode.Store(1)
	m.leaseMu.Lock()
	m.hostLease = &hostLeaseSlot{
		key: hostLeaseKeyFor(cfg),
		ticket: cloudclient.HostTicket{
			Ticket:    "cached-24h-ticket",
			ExpiresAt: time.Now().Add(23 * time.Hour),
			Relay:     cloudclient.RelayNode{ID: "relay-a", Region: "cn-shanghai", Endpoint: deadRelay.URL},
		},
		verifiedAt: time.Now().Add(-time.Minute),
	}
	m.leaseMu.Unlock()

	_, _ = m.connectCloudOnce(ctx, cfg) // mint #1 (updates to still-dead-ticket, sets 15s cooldown)
	_, _ = m.connectCloudOnce(ctx, cfg) // cooldown active -> 0 extra mints
	if mintCalls.Load() != 1 {
		t.Fatalf("expected cooldown to suppress duplicate mints, got mint=%d", mintCalls.Load())
	}

	// ForceReconnect clears cooldown without dropping the cached ticket.
	m.ForceReconnect()
	m.leaseMu.Lock()
	retained := m.hostLease != nil && m.hostLease.ticket.Ticket == "still-dead-ticket"
	m.leaseMu.Unlock()
	if !retained {
		t.Fatal("ForceReconnect unexpectedly discarded still-valid cached hostLease")
	}

	// Now simulate control plane outage (HTTP 500): cached valid ticket must remain preserved.
	cloudMode.Store(2)
	_, _ = m.connectCloudOnce(ctx, cfg)
	if mintCalls.Load() != 2 {
		t.Fatalf("expected post-ForceReconnect refresh attempt, got mint=%d", mintCalls.Load())
	}
	m.leaseMu.Lock()
	stillRetained := m.hostLease != nil && m.hostLease.ticket.Ticket == "still-dead-ticket"
	m.leaseMu.Unlock()
	if !stillRetained {
		t.Fatal("control plane 500 error discarded still-valid cached hostLease")
	}
}

func TestDesktopConnectLeaseFailoverOn503AndDeviceReconcile(t *testing.T) {
	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	host := Start(a, nil)
	defer host.Close()
	m := newRelayCloudManager(host)
	targetID := p.NewID()

	var oldRelayHits, newRelayHits atomic.Int32
	oldRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldRelayHits.Add(1)
		http.Error(w, "target host is offline", http.StatusServiceUnavailable)
	}))
	defer oldRelay.Close()

	newRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newRelayHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer connect-relay-b" {
			t.Errorf("unexpected connect ticket on new relay: %q", r.Header.Get("Authorization"))
		}
		// 402 terminates cleanly once we've proven the new relay was dialed.
		http.Error(w, "new relay reached", http.StatusPaymentRequired)
	}))
	defer newRelay.Close()

	var mintCalls atomic.Int32
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/relay/connect-ticket" {
			mintCalls.Add(1)
			_ = json.NewEncoder(w).Encode(cloudclient.ConnectTicket{
				Ticket:    "connect-relay-b",
				Reusable:  true,
				ExpiresAt: time.Now().Add(30 * time.Minute),
				Relay:     cloudclient.RelayNode{ID: "relay-b", Endpoint: newRelay.URL},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer cloudSrv.Close()

	if err := m.saveCloudConfig(ctx, CloudConfig{
		Enabled:         true,
		ControlPlaneURL: cloudSrv.URL,
		AccountID:       "acc-1",
		AccessToken:     "tok-1",
		Registered:      true,
		Endorsed:        true,
	}); err != nil {
		t.Fatal(err)
	}

	// Seed stale 30m connectLease pointing to oldRelay (no active cooldown).
	m.leaseMu.Lock()
	m.connectLeases[targetID] = &connectLeaseSlot{
		ticket: cloudclient.ConnectTicket{
			Ticket:    "connect-relay-a",
			Reusable:  true,
			ExpiresAt: time.Now().Add(25 * time.Minute),
			Relay:     cloudclient.RelayNode{ID: "relay-a", Endpoint: oldRelay.URL},
		},
		verifiedAt: time.Now().Add(-time.Minute),
	}
	m.leaseMu.Unlock()

	_, err = m.dialPeerViaRelay(ctx, targetID)
	if err == nil {
		t.Fatal("expected terminal 402 error from newRelay")
	}
	if oldRelayHits.Load() != 1 || newRelayHits.Load() != 1 || mintCalls.Load() != 1 {
		t.Fatalf("expected old=1 new=1 mint=1, got old=%d new=%d mint=%d (err=%v)",
			oldRelayHits.Load(), newRelayHits.Load(), mintCalls.Load(), err)
	}

	// Device sync reconciliation proactively evicts connectLease when RelayNodeID or CustomRelayURL changes.
	changed := m.reconcileConnectLeasesWithDevices(map[string]cloudclient.Device{
		targetID: {ID: targetID, RelayNodeID: "relay-c"},
	})
	if len(changed) != 1 || changed[0] != targetID {
		t.Fatalf("expected reconcile to evict %s, got %v", targetID, changed)
	}
	m.leaseMu.Lock()
	_, exists := m.connectLeases[targetID]
	m.leaseMu.Unlock()
	if exists {
		t.Fatal("expected stale connectLease to be deleted after RelayNodeID change")
	}

	// CustomRelayURL change also evicts cached lease.
	m.leaseMu.Lock()
	m.connectLeases[targetID] = &connectLeaseSlot{
		ticket: cloudclient.ConnectTicket{
			Ticket:         "connect-custom-a",
			Reusable:       true,
			ExpiresAt:      time.Now().Add(25 * time.Minute),
			Relay:          cloudclient.RelayNode{ID: "relay-c", Endpoint: newRelay.URL},
			CustomRelayURL: "https://custom-a.example.org",
		},
	}
	m.leaseMu.Unlock()
	changed = m.reconcileConnectLeasesWithDevices(map[string]cloudclient.Device{
		targetID: {ID: targetID, RelayNodeID: "relay-c", CustomRelayURL: "https://custom-b.example.org"},
	})
	if len(changed) != 1 || changed[0] != targetID {
		t.Fatalf("expected custom relay change to evict %s, got %v", targetID, changed)
	}
}

func TestDesktopEnqueueDropboxRefreshesStaleRoutePreventsStranding(t *testing.T) {
	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	host := Start(a, nil)
	defer host.Close()
	m := newRelayCloudManager(host)

	targetID := p.NewID()
	targetPub, _, _ := ed25519.GenerateKey(rand.Reader)

	var oldRelayUploads, newRelayUploads atomic.Int32
	// Both relays return 201 Created — proving stale-relay uploads would silently succeed without pre-upload verification!
	oldRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldRelayUploads.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer oldRelay.Close()

	newRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newRelayUploads.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Header.Get("Authorization") != "Bearer dropbox-relay-b" {
			http.Error(w, "wrong ticket", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer newRelay.Close()

	var mintCalls atomic.Int32
	var cloudDown atomic.Bool
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/relay/connect-ticket" {
			mintCalls.Add(1)
			if cloudDown.Load() {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(cloudclient.ConnectTicket{
				Ticket:    "dropbox-relay-b",
				Reusable:  true,
				ExpiresAt: time.Now().Add(30 * time.Minute),
				Relay:     cloudclient.RelayNode{ID: "relay-b", Endpoint: newRelay.URL},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer cloudSrv.Close()

	if err := m.saveCloudConfig(ctx, CloudConfig{
		Enabled:         true,
		ControlPlaneURL: cloudSrv.URL,
		AccountID:       "acc-1",
		AccessToken:     "tok-1",
		Registered:      true,
		Endorsed:        true,
	}); err != nil {
		t.Fatal(err)
	}

	// Seed a stale cached lease pointing to oldRelay (verified 1 minute ago).
	m.leaseMu.Lock()
	m.connectLeases[targetID] = &connectLeaseSlot{
		ticket: cloudclient.ConnectTicket{
			Ticket:    "dropbox-relay-a",
			Reusable:  true,
			ExpiresAt: time.Now().Add(25 * time.Minute),
			Relay:     cloudclient.RelayNode{ID: "relay-a", Endpoint: oldRelay.URL},
		},
		verifiedAt: time.Now().Add(-time.Minute),
	}
	m.leaseMu.Unlock()

	env := DropboxEnvelope{
		Kind:     "cursor",
		PinMarks: []model.PinMark{{SessionID: "s1", PinnedAt: 1}},
	}
	if err := m.EnqueueDropbox(ctx, targetID, targetPub, env); err != nil {
		t.Fatalf("EnqueueDropbox failed: %v", err)
	}
	if oldRelayUploads.Load() != 0 || newRelayUploads.Load() != 1 || mintCalls.Load() != 1 {
		t.Fatalf("expected old=0 new=1 mint=1, got old=%d new=%d mint=%d",
			oldRelayUploads.Load(), newRelayUploads.Load(), mintCalls.Load())
	}

	// Second immediate upload within freshness window reuses cached verified route with 0 extra mints.
	if err := m.EnqueueDropbox(ctx, targetID, targetPub, env); err != nil {
		t.Fatalf("second EnqueueDropbox failed: %v", err)
	}
	if oldRelayUploads.Load() != 0 || newRelayUploads.Load() != 2 || mintCalls.Load() != 1 {
		t.Fatalf("expected cached reuse old=0 new=2 mint=1, got old=%d new=%d mint=%d",
			oldRelayUploads.Load(), newRelayUploads.Load(), mintCalls.Load())
	}

	// Control-plane outage falls back to still-usable cached lease instead of failing offline queueing.
	m.leaseMu.Lock()
	m.connectLeases[targetID].verifiedAt = time.Now().Add(-time.Minute)
	m.leaseMu.Unlock()
	cloudDown.Store(true)
	if err := m.EnqueueDropbox(ctx, targetID, targetPub, env); err != nil {
		t.Fatalf("EnqueueDropbox should fall back to cached lease when control plane is down: %v", err)
	}
	if newRelayUploads.Load() != 3 || mintCalls.Load() != 2 {
		t.Fatalf("expected fallback upload new=3 mint=2, got new=%d mint=%d", newRelayUploads.Load(), mintCalls.Load())
	}
}
