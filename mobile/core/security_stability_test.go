package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/cloudclient"
	"lever/internal/multinode"
	p "lever/internal/remoteproto"
)

// TestReconcileRealtimeRoutesNoReconnectStormWithoutLANRoute verifies MOB-06:
// reconcileRealtimeRoutes must NOT cycle a relay-connected WebSocket unless
// lanclient actually has a cached non-relay address for the peer.
func TestReconcileRealtimeRoutesNoReconnectStormWithoutLANRoute(t *testing.T) {
	ctx := t.Context()
	c := newCore()
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()

	liveAddr, closeLive := startTestDirectHost(t, hostID, "MacBook", hostPriv)
	defer closeLive()

	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    time.Now().Add(time.Hour).Unix(),
	}, hostPriv)

	st := p.ClientState{
		Direct:       true,
		LANAddr:      liveAddr,
		LANAddrs:     []string{liveAddr},
		DirectGrant:  grant,
		HostName:     "MacBook",
		HostPlatform: "darwin",
		Key:          ctrlPriv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: hostID, PublicKey: hostPub},
			SpaceID:  hostID,
			UserID:   "local",
			DeviceID: ctrlID,
			Role:     p.Controller,
		},
	}
	acc := multinode.Accounts{ClientState: st}

	// Prime directory so c.directory.Route(hostID) == "lan".
	c.directory.Refresh(ctx, acc, &c.lan)
	if got := c.directory.Route(hostID); got != "lan" {
		t.Fatalf("expected directory route \"lan\", got %q", got)
	}

	dr := newDirectPeerRealtime(c, st, hostID)
	dr.connected.Store(true)
	dr.viaRelay.Store(true)
	c.mu.Lock()
	c.directRTs = map[string]*directPeerRealtime{hostID: dr}
	c.mu.Unlock()

	// Case 1: directory reports "lan", but lanclient has no cached active route address.
	c.lan.Forget(st)
	if addr := c.lan.ActiveRouteAddress(st, hostID); addr != "" {
		t.Fatalf("expected empty active route address after Forget, got %q", addr)
	}
	c.reconcileRealtimeRoutes()
	select {
	case <-dr.reconnect:
		t.Fatal("unexpected reconnect signal when lanclient has no cached route address")
	default:
	}

	// Case 2: directory still reports "lan", while lanclient active route is a Relay address.
	c.lan.SetLANAvailable(false)
	c.lan.CanDialRelay = func(id string) bool { return id == hostID }
	c.lan.DialCustom = func(dctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(dctx, "tcp", liveAddr)
	}
	if _, err := c.lan.HostInfo(ctx, st, hostID); err != nil {
		t.Fatalf("relay HostInfo failed: %v", err)
	}
	if addr := c.lan.ActiveRouteAddress(st, hostID); !p.IsRelayAddr(addr) {
		t.Fatalf("expected relay active route address, got %q", addr)
	}
	c.reconcileRealtimeRoutes()
	select {
	case <-dr.reconnect:
		t.Fatal("unexpected reconnect storm when lanclient active route is still relay")
	default:
	}

	// Case 3: lanclient genuinely upgrades to direct LAN address -> Reconnect MUST fire.
	c.lan.Forget(st)
	c.lan.SetLANAvailable(true)
	if _, err := c.lan.HostInfo(ctx, st, hostID); err != nil {
		t.Fatalf("LAN HostInfo failed: %v", err)
	}
	if addr := c.lan.ActiveRouteAddress(st, hostID); addr == "" || p.IsRelayAddr(addr) {
		t.Fatalf("expected non-relay LAN active route address, got %q", addr)
	}
	c.reconcileRealtimeRoutes()
	select {
	case <-dr.reconnect:
		// expected upgrade signal
	default:
		t.Fatal("expected reconnect signal once lanclient cached a verified direct LAN route")
	}
}

// TestSecretCacheStaleFillRace verifies MOB-08 under -race:
// a concurrent secretSet or secretDelete must never be overwritten in
// secretCache by an in-flight secretGet that read an older value.
func TestSecretCacheStaleFillRace(t *testing.T) {
	t.Run("set wins over stale get", func(t *testing.T) {
		c := newCore()
		var storeMu sync.Mutex
		backing := map[string][]byte{"k": []byte("v1")}

		getEntered := make(chan struct{})
		allowGetFinish := make(chan struct{})
		var blockOnce sync.Once

		c.cbMu.Lock()
		c.secretGetHook = func(key string) ([]byte, error) {
			storeMu.Lock()
			val, ok := backing[key]
			cp := append([]byte(nil), val...)
			storeMu.Unlock()
			blockOnce.Do(func() {
				close(getEntered)
				<-allowGetFinish
			})
			if !ok {
				return nil, errSecretNotFound
			}
			return cp, nil
		}
		c.secretSetHook = func(key string, val []byte) error {
			storeMu.Lock()
			backing[key] = append([]byte(nil), val...)
			storeMu.Unlock()
			return nil
		}
		c.secretDelHook = func(key string) error {
			storeMu.Lock()
			delete(backing, key)
			storeMu.Unlock()
			return nil
		}
		c.cbMu.Unlock()

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := c.secretGet("k")
			if err != nil || string(got) != "v1" {
				t.Errorf("in-flight secretGet expected v1, got %q err=%v", string(got), err)
			}
		}()

		<-getEntered
		if err := c.secretSet("k", []byte("v2")); err != nil {
			t.Fatalf("secretSet(v2): %v", err)
		}
		close(allowGetFinish)
		wg.Wait()

		got, err := c.secretGet("k")
		if err != nil {
			t.Fatalf("post-race secretGet: %v", err)
		}
		if string(got) != "v2" {
			t.Fatalf("secretCache poisoned with stale value: got %q, want %q", string(got), "v2")
		}
	})

	t.Run("delete wins over stale get", func(t *testing.T) {
		c := newCore()
		var storeMu sync.Mutex
		backing := map[string][]byte{"k": []byte("v1")}

		getEntered := make(chan struct{})
		allowGetFinish := make(chan struct{})
		var blockOnce sync.Once

		c.cbMu.Lock()
		c.secretGetHook = func(key string) ([]byte, error) {
			storeMu.Lock()
			val, ok := backing[key]
			cp := append([]byte(nil), val...)
			storeMu.Unlock()
			blockOnce.Do(func() {
				close(getEntered)
				<-allowGetFinish
			})
			if !ok {
				return nil, errSecretNotFound
			}
			return cp, nil
		}
		c.secretSetHook = func(key string, val []byte) error {
			storeMu.Lock()
			backing[key] = append([]byte(nil), val...)
			storeMu.Unlock()
			return nil
		}
		c.secretDelHook = func(key string) error {
			storeMu.Lock()
			delete(backing, key)
			storeMu.Unlock()
			return nil
		}
		c.cbMu.Unlock()

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.secretGet("k")
		}()

		<-getEntered
		if err := c.secretDelete("k"); err != nil {
			t.Fatalf("secretDelete: %v", err)
		}
		close(allowGetFinish)
		wg.Wait()

		if got, err := c.secretGet("k"); err == nil {
			t.Fatalf("deleted secret resurrected from stale cache fill: got %q", string(got))
		}
	})

	t.Run("concurrent hammer under race detector", func(t *testing.T) {
		c := newCore()
		var storeMu sync.Mutex
		backing := map[string][]byte{}
		c.cbMu.Lock()
		c.secretGetHook = func(key string) ([]byte, error) {
			storeMu.Lock()
			v, ok := backing[key]
			cp := append([]byte(nil), v...)
			storeMu.Unlock()
			if !ok {
				return nil, errSecretNotFound
			}
			return cp, nil
		}
		c.secretSetHook = func(key string, val []byte) error {
			storeMu.Lock()
			backing[key] = append([]byte(nil), val...)
			storeMu.Unlock()
			return nil
		}
		c.secretDelHook = func(key string) error {
			storeMu.Lock()
			delete(backing, key)
			storeMu.Unlock()
			return nil
		}
		c.cbMu.Unlock()

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 60; i++ {
					switch i % 3 {
					case 0:
						_ = c.secretSet("shared", []byte("val"))
					case 1:
						_, _ = c.secretGet("shared")
					case 2:
						_ = c.secretDelete("shared")
					}
				}
			}(g)
		}
		wg.Wait()
	})
}

// TestMobileCloudAccountSwitchResetsStateAndRetriesRegistration verifies MOB-09:
// 1. Switching accounts in completeMobileCloudSignIn resets Registered/IsRoot/Endorsed/PinnedRootPub.
// 2. When RegisterDevice fails transiently during sign-in, both /native/cloud/status
//    and syncMobileCloudHosts automatically retry RegisterDevice instead of stranding the device.
func TestMobileCloudAccountSwitchResetsStateAndRetriesRegistration(t *testing.T) {
	ctx := t.Context()
	oldRootPub, _, _ := ed25519.GenerateKey(rand.Reader)

	var (
		registerStatus atomic.Int32
		registerCalls  atomic.Int32
		registeredDev  atomic.Bool
		mu             sync.Mutex
		storedDevices  []cloudclient.Device
	)
	registerStatus.Store(http.StatusServiceUnavailable)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/devices":
			registerCalls.Add(1)
			code := int(registerStatus.Load())
			if code != http.StatusOK {
				w.WriteHeader(code)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "transient failure"})
				return
			}
			var in struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Platform  string `json:"platform"`
				Role      string `json:"role"`
				PublicKey []byte `json:"publicKey"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			dev := cloudclient.Device{
				ID:        in.ID,
				AccountID: "acc-B",
				Name:      in.Name,
				Platform:  in.Platform,
				Role:      in.Role,
				PublicKey: in.PublicKey,
				IsRoot:    true,
			}
			mu.Lock()
			storedDevices = []cloudclient.Device{dev}
			mu.Unlock()
			registeredDev.Store(true)
			_ = json.NewEncoder(w).Encode(cloudclient.RegisterResult{
				Device:   dev,
				Endorsed: true,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			mu.Lock()
			devs := append([]cloudclient.Device(nil), storedDevices...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(cloudclient.DevicesResult{Devices: devs})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      cloudclient.Account{ID: "acc-B", Email: "b@example.com", Status: "active"},
				"entitlements": cloudclient.Entitlements{AccountID: "acc-B", Plan: "pro", Status: "active"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/identities":
			_ = json.NewEncoder(w).Encode(map[string]any{"identities": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{"sessions": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newCore()
	// Pre-populate Account A with verified root state and PinnedRootPub.
	initial := mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: srv.URL,
		AccountID:       "acc-A",
		Email:           "a@example.com",
		AccessToken:     "tok-A",
		RefreshToken:    "ref-A",
		Registered:      true,
		IsRoot:          true,
		Endorsed:        true,
		PinnedRootPub:   oldRootPub,
	}
	if err := c.saveMobileCloudConfig(initial); err != nil {
		t.Fatal(err)
	}

	// 1. Switch to Account B while RegisterDevice transiently returns 503.
	cli, err := c.mobileCloudClient(initial)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.completeMobileCloudSignIn(ctx, initial, cli, "Test Phone", cloudclient.AuthResult{
		Account: cloudclient.Account{ID: "acc-B", Email: "b@example.com"},
		Session: cloudclient.SessionTokens{
			AccessToken:  "tok-B",
			RefreshToken: "ref-B",
		},
	})
	if err != nil {
		t.Fatalf("completeMobileCloudSignIn: %v", err)
	}

	afterSwitch := c.loadMobileCloudConfig()
	if afterSwitch.AccountID != "acc-B" {
		t.Fatalf("expected AccountID acc-B, got %q", afterSwitch.AccountID)
	}
	if afterSwitch.Registered || afterSwitch.IsRoot || afterSwitch.Endorsed || len(afterSwitch.PinnedRootPub) != 0 {
		t.Fatalf("stale Account A trust state was not reset on account switch: %+v", afterSwitch)
	}

	// 2. Server recovers -> /native/cloud/status must automatically retry RegisterDevice.
	registerStatus.Store(http.StatusOK)
	callsBeforeStatus := registerCalls.Load()
	statusRaw, handled, err := c.handleRelayCloudRequest(1, http.MethodGet, "/native/cloud/status?scope=summary", "")
	if !handled || err != nil {
		t.Fatalf("GET /native/cloud/status: handled=%v err=%v", handled, err)
	}
	if registerCalls.Load() <= callsBeforeStatus {
		t.Fatal("expected /native/cloud/status to retry RegisterDevice when Registered=false")
	}
	var stResp struct {
		Registered bool `json:"registered"`
		IsRoot     bool `json:"isRoot"`
		Endorsed   bool `json:"endorsed"`
	}
	if err := json.Unmarshal(statusRaw, &stResp); err != nil {
		t.Fatal(err)
	}
	if !stResp.Registered || !stResp.IsRoot || !stResp.Endorsed {
		t.Fatalf("expected recovered status registered/isRoot/endorsed=true, got %+v", stResp)
	}
	recovered := c.loadMobileCloudConfig()
	if !recovered.Registered || !recovered.IsRoot || !recovered.Endorsed || bytes.Equal(recovered.PinnedRootPub, oldRootPub) || len(recovered.PinnedRootPub) != ed25519.PublicKeySize {
		t.Fatalf("unexpected persisted cloud config after recovery: %+v", recovered)
	}

	// 3. Also verify syncMobileCloudHosts retries RegisterDevice (including 409 Conflict).
	if _, err := c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
		cur.Registered = false
		return true
	}); err != nil {
		t.Fatal(err)
	}
	registerStatus.Store(http.StatusConflict)
	callsBeforeSync := registerCalls.Load()
	if _, err := c.syncMobileCloudHosts(ctx); err != nil {
		t.Fatalf("syncMobileCloudHosts after 409 conflict: %v", err)
	}
	if registerCalls.Load() <= callsBeforeSync {
		t.Fatal("expected syncMobileCloudHosts to retry RegisterDevice when Registered=false")
	}
	if !c.loadMobileCloudConfig().Registered {
		t.Fatal("expected Registered=true after 409 Conflict retry in syncMobileCloudHosts")
	}
}

// TestJoinMobileCloudInviteRefusesOverwriteWhenSignedIn verifies MOB-02:
// joinMobileCloudInvite must refuse to silently overwrite an already signed-in
// Lever Cloud account and must leave the existing account config intact.
func TestJoinMobileCloudInviteRefusesOverwriteWhenSignedIn(t *testing.T) {
	rootPubA, _, _ := ed25519.GenerateKey(rand.Reader)
	rootPubB, _, _ := ed25519.GenerateKey(rand.Reader)
	qrSecret, err := cloudclient.GenerateInviteSecret()
	if err != nil {
		t.Fatal(err)
	}
	inviteLink := cloudclient.BuildDeviceInviteLink("https://cloud-b.example.com", "inv-123", qrSecret, rootPubB, "Attacker Mac")

	c := newCore()
	existing := mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: "https://cloud-a.example.com",
		AccountID:       "acc-A",
		Email:           "alice@example.com",
		AccessToken:     "tok-alice",
		RefreshToken:    "ref-alice",
		Registered:      true,
		IsRoot:          true,
		Endorsed:        true,
		PinnedRootPub:   rootPubA,
	}
	if err := c.saveMobileCloudConfig(existing); err != nil {
		t.Fatal(err)
	}

	// Direct /native/cloud/invite/join must reject.
	body, _ := json.Marshal(map[string]string{"qrLink": inviteLink})
	if _, handled, err := c.handleRelayCloudRequest(1, http.MethodPost, "/native/cloud/invite/join", string(body)); !handled || err == nil {
		t.Fatalf("expected /native/cloud/invite/join to fail when already signed in, handled=%v err=%v", handled, err)
	} else if !strings.Contains(strings.ToLower(err.Error()), "sign out") && !strings.Contains(err.Error(), "退出") {
		t.Fatalf("expected error asking user to sign out first, got: %v", err)
	}

	// pair(inviteLink) must also reject.
	if err := c.pair(inviteLink, "Phone"); err == nil {
		t.Fatal("expected pair(cloud-invite) to fail when already signed in")
	}

	// Existing account state must remain completely intact.
	after := c.loadMobileCloudConfig()
	if after.AccountID != "acc-A" || after.AccessToken != "tok-alice" || !bytes.Equal(after.PinnedRootPub, rootPubA) {
		t.Fatalf("existing cloud account config was modified: %+v", after)
	}
}

// TestSecretUnavailableFailsClosedAndRecoversOnUnlock verifies that transient
// Keychain/Keystore unavailability (e.g. iOS BFU errSecInteractionNotAllowed or
// Android Keystore HAL hiccup) is never cached as missing, never reported as
// unpaired, never triggers identity/credential overwrite, and recovers cleanly
// once the store becomes readable again.
func TestSecretUnavailableFailsClosedAndRecoversOnUnlock(t *testing.T) {
	c := newCore()
	_, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostPub, _, _ := ed25519.GenerateKey(rand.Reader)
	hostID := p.NewID()
	ctrlID := p.NewID()

	var accounts multinode.Accounts
	if err := accounts.UpsertDirectPeer(p.ClientState{
		Direct: true,
		Membership: p.Membership{
			Role:     p.Controller,
			DeviceID: ctrlID,
			UserID:   "local",
			SpaceID:  hostID,
			Hub:      p.Identity{ID: hostID, PublicKey: hostPub},
		},
		Key:          ctrlPriv,
		DirectGrant:  "grant-original",
		LANAddr:      "127.0.0.1:4778",
		HostName:     "Work Mac",
		HostPlatform: "darwin",
	}); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}
	rawAccounts, _ := json.Marshal(accounts)
	rawCloud, _ := json.Marshal(mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: "https://api.lever.wang",
		AccountID:       "acc-1",
		AccessToken:     "tok-real",
		RefreshToken:    "ref-real",
		Registered:      true,
		Endorsed:        true,
	})
	rawGrants, _ := json.Marshal(map[string]string{"direct:" + hostID: "saved-grant"})
	rawPush, _ := json.Marshal(pushPreference{
		DeviceID: ctrlID,
		Token:    "apns-tok",
		Key:      bytes.Repeat([]byte{0x42}, 32),
	})

	var locked atomic.Bool
	locked.Store(true)
	var mu sync.Mutex
	backing := map[string][]byte{
		accountKey:           rawAccounts,
		mobileCloudConfigKey: rawCloud,
		grantsKey:            rawGrants,
		pushKey:              rawPush,
	}
	var setCalls atomic.Int32

	c.cbMu.Lock()
	c.secretGetHook = func(key string) ([]byte, error) {
		if locked.Load() {
			return nil, errSecretUnavailable
		}
		mu.Lock()
		defer mu.Unlock()
		val, ok := backing[key]
		if !ok {
			return nil, errSecretNotFound
		}
		return append([]byte(nil), val...), nil
	}
	c.secretSetHook = func(key string, val []byte) error {
		setCalls.Add(1)
		if locked.Load() {
			return errors.New("keychain locked")
		}
		mu.Lock()
		backing[key] = append([]byte(nil), val...)
		mu.Unlock()
		return nil
	}
	c.secretDelHook = func(key string) error {
		mu.Lock()
		delete(backing, key)
		mu.Unlock()
		return nil
	}
	c.cbMu.Unlock()

	// 1. While locked (BFU / Keystore unavailable), statusPayload must fail closed
	// with HTTP 503 instead of reporting {"paired": false}.
	if payload, err := c.statusPayload(); err == nil {
		t.Fatalf("expected 503 error while storage unavailable, got payload=%+v", payload)
	} else {
		var he *p.HTTPError
		if !errors.As(err, &he) || he.Status != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 HTTPError, got %T %v", err, err)
		}
	}

	// 2. Write / identity / demo flows must all fail closed and never mint a new
	// identity or overwrite existing credentials.
	if _, err := c.loadOrCreateMobileIdentity(); !errors.Is(err, errSecretUnavailable) {
		t.Fatalf("expected errSecretUnavailable from loadOrCreateMobileIdentity, got %v", err)
	}
	if err := c.pair("leverdevice://pair?addr=127.0.0.1:4778&code=123456", "iPhone"); !errors.Is(err, errSecretUnavailable) {
		t.Fatalf("expected errSecretUnavailable from pair, got %v", err)
	}
	if _, err := c.patchMobileCloudConfig(func(cfg *mobileCloudConfig) bool {
		cfg.DisplayName = "ShouldNotWrite"
		return true
	}); !errors.Is(err, errSecretUnavailable) {
		t.Fatalf("expected errSecretUnavailable from patchMobileCloudConfig, got %v", err)
	}
	if err := c.enterDemoMode(); !errors.Is(err, errSecretUnavailable) {
		t.Fatalf("expected errSecretUnavailable from enterDemoMode, got %v", err)
	}
	if setCalls.Load() != 0 {
		t.Fatalf("expected zero secretSet calls while storage unavailable, got %d", setCalls.Load())
	}

	// 3. Once the device unlocks, statusPayload immediately recovers paired=true
	// without restarting the process and preserves the original controller identity.
	locked.Store(false)
	payload, err := c.statusPayload()
	if err != nil {
		t.Fatalf("expected statusPayload recovery after unlock, got err=%v", err)
	}
	if paired, _ := payload["paired"].(bool); !paired {
		t.Fatalf("expected paired=true after unlock, got %+v", payload)
	}
	if gotDev, _ := payload["deviceId"].(string); gotDev != ctrlID {
		t.Fatalf("expected original deviceId %q, got %q", ctrlID, gotDev)
	}
	if id, err := c.loadOrCreateMobileIdentity(); err != nil || id.ID != ctrlID || !bytes.Equal(id.PrivateKey, ctrlPriv) {
		t.Fatalf("expected original identity after unlock, got id=%q err=%v", id.ID, err)
	}

	// 4. Clearing the cache after native reset drops the cached positive entry
	// so statusPayload cleanly reports paired=false on definite NOT_FOUND.
	mu.Lock()
	clear(backing)
	mu.Unlock()
	c.clearSecretCache()

	afterReset, err := c.statusPayload()
	if err != nil {
		t.Fatalf("expected clean unpaired status after reset, got err=%v", err)
	}
	if paired, _ := afterReset["paired"].(bool); paired {
		t.Fatalf("expected paired=false after reset, got %+v", afterReset)
	}
}
