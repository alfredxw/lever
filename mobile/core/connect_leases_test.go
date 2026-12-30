package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/cloudclient"
	"lever/internal/multinode"
)

func leaseClient(t *testing.T, c *core) *cloudclient.Client {
	t.Helper()
	cli, err := c.mobileCloudClient(c.loadMobileCloudConfig())
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

func leaseCloud(t *testing.T, c *core, mint func(int32) cloudclient.ConnectTicket) *atomic.Int32 {
	t.Helper()
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/relay/connect-ticket" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mint(count.Add(1)))
	}))
	t.Cleanup(srv.Close)
	if err := c.saveMobileCloudConfig(mobileCloudConfig{Enabled: true, Registered: true, Endorsed: true, AccountID: "a", AccessToken: "access", ControlPlaneURL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	return &count
}

func testLease(ticket string, ttl time.Duration) cloudclient.ConnectTicket {
	return cloudclient.ConnectTicket{Ticket: ticket, Reusable: true, ExpiresAt: time.Now().Add(ttl), Relay: cloudclient.RelayNode{Endpoint: "https://relay.example.org"}, CustomRelayURL: "https://custom.example.org"}
}

func TestMobileLeaseColdStartManualReconnect(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	st.CloudAccountID = "a"
	host := st.Membership.Hub.ID
	raw, _ := json.Marshal(multinode.Accounts{ClientState: st})
	if err := c.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}
	count := leaseCloud(t, c, func(n int32) cloudclient.ConnectTicket { return testLease("cached", 30*time.Minute) })
	if _, err := c.getOrMintMobileConnectTicket(t.Context(), leaseClient(t, c), host, nil); err != nil {
		t.Fatal(err)
	}
	restarted := newCore()
	restarted.memStore = c.memStore
	cli := leaseClient(t, restarted)
	addr, stop := startTestDirectHost(t, host, "Mac", priv)
	defer stop()
	restarted.lan.SetLANAvailable(false)
	restarted.lan.DialCustom = func(ctx context.Context, id, _ string) (net.Conn, error) {
		ct, err := restarted.getOrMintMobileConnectTicket(ctx, cli, id, nil)
		if err != nil {
			return nil, err
		}
		if ct.CustomRelayURL != "https://custom.example.org" || ct.Ticket != "cached" {
			return nil, errors.New("lost custom route")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	dev, err := restarted.reconnectAnyPeer(t.Context(), host)
	if err != nil || !dev.Online || count.Load() != 1 {
		t.Fatalf("online=%v err=%v mints=%d", dev.Online, err, count.Load())
	}
	if _, err := restarted.forget(st); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.secretGet(mobileLeasesKey); !errors.Is(err, errSecretNotFound) {
		t.Fatal("unpair retained lease")
	}
}

func TestMobileLeaseRefreshDoesNotBlockOrResurrectLogout(t *testing.T) {
	c := newCore()
	started, release := make(chan struct{}), make(chan struct{})
	count := leaseCloud(t, c, func(n int32) cloudclient.ConnectTicket {
		if n == 1 {
			return testLease("old", time.Minute)
		}
		if n == 2 {
			close(started)
			<-release
		}
		return testLease("new", time.Hour)
	})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	cli := leaseClient(t, c)
	if _, err := c.getOrMintMobileConnectTicket(t.Context(), cli, "h", nil); err != nil {
		t.Fatal(err)
	}
	c.cloudLeases = nil // cold start within the renewal window
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for range 5 {
		ct, err := c.getOrMintMobileConnectTicket(ctx, cli, "h", nil)
		if err != nil || ct.Ticket != "old" {
			t.Fatalf("cache blocked: %v", err)
		}
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("refresh not started")
	}
	done := c.cloudLeases.Hosts["h"].flight.DoChan("mint", func() (any, error) { return nil, errors.New("expected pending renewal") })
	if err := c.saveMobileCloudConfig(mobileCloudConfig{}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if res := <-done; !errors.Is(res.Err, context.Canceled) {
		t.Fatalf("late refresh: %v", res.Err)
	}
	cli.OnTokensRefreshed(cloudclient.Account{ID: "a"}, cloudclient.SessionTokens{AccessToken: "late"})
	if count.Load() != 2 || c.loadMobileCloudConfig().AccessToken != "" {
		t.Fatal("late refresh restored session or minted repeatedly")
	}
	if _, err := c.secretGet(mobileLeasesKey); !errors.Is(err, errSecretNotFound) {
		t.Fatal("late refresh restored credential")
	}
}

func TestMobileLeaseExpiryAndRejection(t *testing.T) {
	c := newCore()
	count := leaseCloud(t, c, func(n int32) cloudclient.ConnectTicket {
		switch n {
		case 1:
			return testLease("expiring", 10*time.Second)
		case 2:
			return testLease("rejected", time.Hour)
		case 3:
			return testLease("replacement", time.Hour)
		default:
			return testLease("other", time.Hour)
		}
	})
	cli := leaseClient(t, c)
	rejected := &failedRelayDial{ticket: "rejected", auth: true}
	for _, tc := range []struct {
		fail *failedRelayDial
		want string
	}{{nil, "expiring"}, {nil, "rejected"}, {rejected, "replacement"}, {rejected, "replacement"}} {
		ct, err := c.getOrMintMobileConnectTicket(t.Context(), cli, "h", tc.fail)
		if err != nil || ct.Ticket != tc.want {
			t.Fatalf("expected %s, err=%v mints=%d", tc.want, err, count.Load())
		}
	}
	cfg := c.loadMobileCloudConfig()
	cfg.AccountID = "b"
	if err := c.saveMobileCloudConfig(cfg); err != nil {
		t.Fatal(err)
	}
	ct, err := c.getOrMintMobileConnectTicket(t.Context(), leaseClient(t, c), "h", nil)
	if err != nil || ct.Ticket != "other" || count.Load() != 4 {
		t.Fatalf("wrong account lease: %v", err)
	}
}

func TestMobileLeaseRouteChangeAfterRestart(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var oldHits, newHits atomic.Int32
			old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				oldHits.Add(1)
				http.Error(w, "stale route", status)
			}))
			defer old.Close()
			next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				newHits.Add(1)
				if r.Header.Get("Authorization") != "Bearer updated" {
					t.Error("wrong ticket on new route")
				}
				http.Error(w, "new relay reached", http.StatusPaymentRequired)
			}))
			defer next.Close()
			c := newCore()
			count := leaseCloud(t, c, func(n int32) cloudclient.ConnectTicket {
				ct := testLease("updated", time.Hour)
				ct.CustomRelayURL = next.URL
				if n == 1 {
					ct.Ticket = "original"
					ct.CustomRelayURL = old.URL
				}
				return ct
			})
			if _, err := c.getOrMintMobileConnectTicket(t.Context(), leaseClient(t, c), "target", nil); err != nil {
				t.Fatal(err)
			}
			restarted := newCore()
			restarted.memStore = c.memStore
			_, err := restarted.dialRelayPeer(t.Context(), "target", "")
			if err == nil || oldHits.Load() != 1 || newHits.Load() != 1 || count.Load() != 2 {
				t.Fatalf("old=%d new=%d mint=%d err=%v", oldHits.Load(), newHits.Load(), count.Load(), err)
			}
		})
	}
}

func TestKnownCloudRelayForHost(t *testing.T) {
	c := newCore()
	leaseCloud(t, c, func(n int32) cloudclient.ConnectTicket {
		ct := testLease("t-1", time.Hour)
		if n == 1 {
			ct.CustomRelayURL = ""
		}
		ct.Relay = cloudclient.RelayNode{ID: "cn-shanghai-1", Region: "cn-shanghai", Endpoint: "https://relay.denova-ai.com"}
		return ct
	})
	cfg := c.loadMobileCloudConfig()
	c.saveMobileCloudStatusCache(mobileCloudStatusCache{
		AccountID: cfg.AccountID,
		Devices: []mobileCloudDeviceView{
			{Device: cloudclient.Device{ID: "host-cached", RelayNodeID: "tokyo-1", RelayRegion: "asia-northeast1"}},
			{Device: cloudclient.Device{ID: "host-live", RelayNodeID: "tokyo-1", RelayRegion: "asia-northeast1"}},
		},
	})

	// Before minting a connect lease, falls back to cached Cloud device directory.
	id, region := c.knownCloudRelayForHost("host-cached")
	if id != "tokyo-1" || region != "asia-northeast1" {
		t.Fatalf("cached fallback = (%q, %q), want (tokyo-1, asia-northeast1)", id, region)
	}

	// After minting a connect lease, prefers the live lease relay over stale device cache.
	if _, err := c.getOrMintMobileConnectTicket(t.Context(), leaseClient(t, c), "host-live", nil); err != nil {
		t.Fatal(err)
	}
	id, region = c.knownCloudRelayForHost("host-live")
	if id != "cn-shanghai-1" || region != "cn-shanghai" {
		t.Fatalf("live lease = (%q, %q), want (cn-shanghai-1, cn-shanghai)", id, region)
	}

	// CustomRelayURL surfaces its hostname when configured.
	if _, err := c.getOrMintMobileConnectTicket(t.Context(), leaseClient(t, c), "host-custom", nil); err != nil {
		t.Fatal(err)
	}
	id, region = c.knownCloudRelayForHost("host-custom")
	if id != "custom.example.org" || region != "" {
		t.Fatalf("custom relay lease = (%q, %q), want (custom.example.org, \"\")", id, region)
	}
}

func TestMobileDropboxRefreshesStaleLeaseBeforeUpload(t *testing.T) {
	var oldUploads, newUploads atomic.Int32
	oldRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldUploads.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer oldRelay.Close()
	newRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newUploads.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Header.Get("Authorization") != "Bearer updated-dropbox" {
			http.Error(w, "wrong ticket", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer newRelay.Close()

	c := newCore()
	count := leaseCloud(t, c, func(n int32) cloudclient.ConnectTicket {
		if n == 1 {
			return cloudclient.ConnectTicket{
				Ticket:    "stale-dropbox",
				Reusable:  true,
				ExpiresAt: time.Now().Add(30 * time.Minute),
				Relay:     cloudclient.RelayNode{ID: "relay-a", Endpoint: oldRelay.URL},
			}
		}
		return cloudclient.ConnectTicket{
			Ticket:    "updated-dropbox",
			Reusable:  true,
			ExpiresAt: time.Now().Add(30 * time.Minute),
			Relay:     cloudclient.RelayNode{ID: "relay-b", Endpoint: newRelay.URL},
		}
	})
	if _, err := c.getOrMintMobileConnectTicket(t.Context(), leaseClient(t, c), "target", nil); err != nil {
		t.Fatal(err)
	}

	// Simulate cold start: persisted lease is restored from Keychain/Keystore with zero verifiedAt.
	restarted := newCore()
	restarted.memStore = c.memStore
	targetPub, _, _ := ed25519.GenerateKey(rand.Reader)

	if err := restarted.enqueueMobileDropbox(t.Context(), "target", targetPub, "cursor", "pin:s1", []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("enqueueMobileDropbox failed: %v", err)
	}
	if oldUploads.Load() != 0 || newUploads.Load() != 1 || count.Load() != 2 {
		t.Fatalf("expected old=0 new=1 mints=2, got old=%d new=%d mints=%d", oldUploads.Load(), newUploads.Load(), count.Load())
	}

	// Immediate follow-up upload reuses verified route without extra control-plane mint.
	if err := restarted.enqueueMobileDropbox(t.Context(), "target", targetPub, "cursor", "pin:s2", []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("second enqueueMobileDropbox failed: %v", err)
	}
	if oldUploads.Load() != 0 || newUploads.Load() != 2 || count.Load() != 2 {
		t.Fatalf("expected cached reuse old=0 new=2 mints=2, got old=%d new=%d mints=%d", oldUploads.Load(), newUploads.Load(), count.Load())
	}
}

func TestMobileReconcileLeasesWithDevicesAndResetCooldown(t *testing.T) {
	c := newCore()
	leaseCloud(t, c, func(n int32) cloudclient.ConnectTicket {
		return cloudclient.ConnectTicket{
			Ticket:    "lease-a",
			Reusable:  true,
			ExpiresAt: time.Now().Add(30 * time.Minute),
			Relay:     cloudclient.RelayNode{ID: "relay-a", Endpoint: "https://relay-a.example.org"},
		}
	})
	if _, err := c.getOrMintMobileConnectTicket(t.Context(), leaseClient(t, c), "target", nil); err != nil {
		t.Fatal(err)
	}

	// Resetting cooldown clears refreshAfter while keeping the usable ticket intact.
	c.resetMobileLeaseRefreshCooldowns()
	c.cloudCfgMu.Lock()
	slot := c.cloudLeases.Hosts["target"]
	retained := slot != nil && slot.Ticket == "lease-a" && slot.refreshAfter.IsZero()
	c.cloudCfgMu.Unlock()
	if !retained {
		t.Fatal("resetMobileLeaseRefreshCooldowns should clear refreshAfter without deleting ticket")
	}

	// Reconciling against updated Cloud device metadata evicts stale persisted lease.
	restarted := newCore()
	restarted.memStore = c.memStore
	restarted.reconcileMobileLeasesWithDevices("a", map[string]cloudclient.Device{
		"target": {ID: "target", RelayNodeID: "relay-b"},
	})
	if _, err := restarted.secretGet(mobileLeasesKey); !errors.Is(err, errSecretNotFound) {
		t.Fatalf("expected stale mobile lease to be removed from storage, got err=%v", err)
	}
}
