package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestLoginStatusDecoupledFromPeriodicPolling(t *testing.T) {
	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	h := Start(a, nil)
	defer h.Close()

	var calls atomic.Int32
	var state atomic.Bool
	h.loginCheck = func(string) bool {
		calls.Add(1)
		return state.Load()
	}

	if _, _, err := h.ensureDirectScope(ctx, false); err != nil {
		t.Fatal(err)
	}

	// Internal loops (pollNodes / manage) must not probe OS login status.
	if _, err := h.bindings(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("bindings(false) called loginCheck %d times, want 0", got)
	}

	// Periodic status and local_info polls share the cached login value.
	for i := 0; i < 4; i++ {
		if _, err := h.Manage(ctx, Management{Action: "local_info"}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.Manage(ctx, Management{Action: "status"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("periodic local_info/status called loginCheck %d times, want 1", got)
	}

	// On-demand login_status refreshes the OS state and updates the cache.
	state.Store(true)
	raw, err := h.Manage(ctx, Management{Action: "login_status"})
	if err != nil {
		t.Fatal(err)
	}
	res, _ := raw.(map[string]any)
	if enabled, _ := res["login"].(bool); !enabled {
		t.Fatalf("login_status = %+v, want login=true", res)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("after login_status expected 2 loginCheck calls, got %d", got)
	}

	rawInfo, err := h.Manage(ctx, Management{Action: "local_info"})
	if err != nil {
		t.Fatal(err)
	}
	info, _ := rawInfo.(map[string]any)
	if enabled, _ := info["login"].(bool); !enabled {
		t.Fatalf("cached local_info after refresh = %+v, want login=true", info)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("local_info after login_status should stay cached (2 calls), got %d", got)
	}
}

func TestIdleRefreshNodesSkipsHubPollWithoutHubController(t *testing.T) {
	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	h := Start(a, nil)
	defer h.Close()

	hasHub, ok := h.refreshNodes(ctx)
	if !ok || hasHub {
		t.Fatalf("refreshNodes() = (hasHub=%v, ok=%v), want (false, true)", hasHub, ok)
	}
}

func TestOfflineNodeProbeExponentialBackoffAndImmediateReconnect(t *testing.T) {
	origInit, origMax, origOnline, origCooldown := nodeOfflineBackoffInitial, nodeOfflineBackoffMax, nodeOnlineProbeInterval, sshFailureCooldown
	nodeOfflineBackoffInitial = 40 * time.Millisecond
	nodeOfflineBackoffMax = 400 * time.Millisecond
	nodeOnlineProbeInterval = 25 * time.Millisecond
	sshFailureCooldown = 5 * time.Millisecond
	t.Cleanup(func() {
		nodeOfflineBackoffInitial = origInit
		nodeOfflineBackoffMax = origMax
		nodeOnlineProbeInterval = origOnline
		sshFailureCooldown = origCooldown
	})

	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	h := Start(a, nil)
	defer h.Close()

	var mu sync.Mutex
	var dialTimes []time.Time
	dialed := make(chan struct{}, 32)
	h.SetSSHDialFunc(func(context.Context, string, string) (*sshTunnel, error) {
		mu.Lock()
		dialTimes = append(dialTimes, time.Now())
		mu.Unlock()
		select {
		case dialed <- struct{}{}:
		default:
		}
		return nil, errors.New("connection refused")
	})

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var localKey []byte
	if err := a.Store.DB.QueryRowContext(ctx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&localKey); err != nil {
		t.Fatal(err)
	}
	localPub := ed25519.PrivateKey(localKey).Public().(ed25519.PublicKey)
	const nodeID = "offline-ssh-node"
	peerID := p.Identity{ID: nodeID, PublicKey: pub}
	m := p.Membership{
		Hub:       peerID,
		SpaceID:   nodeID,
		SpaceKind: "personal",
		UserID:    "local",
		DeviceID:  a.Store.DeviceID,
		Role:      p.Workstation,
	}
	grant := p.IssueGrant(p.Grant{
		HubID:      nodeID,
		SpaceID:    nodeID,
		UserID:     "local",
		Controller: p.Identity{ID: a.Store.DeviceID, PublicKey: localPub},
		Host:       peerID,
		Policy:     1,
		Expires:    time.Now().Add(time.Hour).Unix(),
	}, priv)
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_peers(node_id,name,platform,address,membership,grant) VALUES(?,?,?,?,?,?)`,
			nodeID, "Offline Box", "linux", p.SSHAddrPrefix+"offline-box", store.JSON(m), grant); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO remote_ssh_peers(node_id,ssh_host,remote_bin) VALUES(?,?,?)`,
			nodeID, "offline-box", "~/.local/bin/lever")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h.reload()

	// Wait for 4 consecutive failed probes: waits should grow 40ms -> 80ms -> 160ms.
	deadline := time.After(2 * time.Second)
	for i := 0; i < 4; i++ {
		select {
		case <-dialed:
		case <-deadline:
			t.Fatalf("timed out waiting for probe %d", i+1)
		}
	}

	mu.Lock()
	gap1 := dialTimes[1].Sub(dialTimes[0])
	gap3 := dialTimes[3].Sub(dialTimes[2])
	beforeReconnect := len(dialTimes)
	mu.Unlock()

	if gap3 <= gap1 {
		t.Fatalf("expected exponential backoff (gap3 > gap1), got gap1=%v gap3=%v", gap1, gap3)
	}

	// While sleeping in the ~320ms backoff window, ssh_reconnect must wake immediately.
	reconnectAt := time.Now()
	if _, err := h.Manage(ctx, Management{Action: "ssh_reconnect", ID: nodeID}); err != nil {
		t.Fatalf("ssh_reconnect: %v", err)
	}
	select {
	case <-dialed:
	case <-time.After(150 * time.Millisecond):
		t.Fatalf("ssh_reconnect did not wake backed-off node promptly (elapsed=%v)", time.Since(reconnectAt))
	}
	mu.Lock()
	afterReconnect := len(dialTimes)
	mu.Unlock()
	if afterReconnect <= beforeReconnect {
		t.Fatalf("expected a new dial after ssh_reconnect")
	}
}

func TestHubDirectoryPollHysteresisPreservesOnlineOnSingleTimeout(t *testing.T) {
	origTimeout, origMaxFails := nodeHubDirectoryTimeout, nodeHubDirectoryMaxFails
	nodeHubDirectoryTimeout = 80 * time.Millisecond
	nodeHubDirectoryMaxFails = 2
	t.Cleanup(func() {
		nodeHubDirectoryTimeout = origTimeout
		nodeHubDirectoryMaxFails = origMaxFails
	})

	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	hubPub, _, _ := ed25519.GenerateKey(rand.Reader)
	peerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	const hubID = "hub-dir-test"
	const spaceID = "space-dir-test"
	const peerID = "peer-macbook"

	var mode atomic.Int32 // 0=online, 1=timeout, 2=explicit offline
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/spaces/"+spaceID+"/devices" {
			http.NotFound(w, r)
			return
		}
		switch mode.Load() {
		case 1:
			<-r.Context().Done()
			return
		case 0, 2:
			online := mode.Load() == 0
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":        peerID,
					"publicKey": peerPub,
					"spaceId":   spaceID,
					"name":      "MacBook",
					"role":      p.Workstation,
					"platform":  "darwin",
					"online":    online,
					"node": p.NodeDescriptor{
						NodeID:                peerID,
						PublicKey:             peerPub,
						Name:                  "MacBook",
						Platform:              "darwin",
						ProtocolVersion:       p.Version,
						MinCompatibleProtocol: p.Version,
						Features:              []string{p.FeaturePeer},
						AccessLevel:           p.AccessAdmin,
						Online:                online,
					},
				},
			})
		}
	}))
	defer hubSrv.Close()

	m := p.Membership{
		Hub:       p.Identity{ID: hubID, PublicKey: hubPub},
		SpaceID:   spaceID,
		SpaceKind: "personal",
		UserID:    "user-1",
		DeviceID:  a.Store.DeviceID,
		Role:      p.Workstation,
		Token:     "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,lan,policy,expose_all,allow_delegation) VALUES(?,?,?,?,?,0,1,1,1)`,
			hubID, spaceID, hubSrv.URL, store.JSON(m), p.NewID())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	h := &Host{
		App:               a,
		ctx:               ctx,
		nodes:             map[string]*connectedNode{},
		nodesChanged:      make(chan struct{}, 1),
		hubDirectories:    map[model.SharedScope][]p.Device{},
		hubDirectoryFails: map[model.SharedScope]int{},
	}
	scope := model.SharedScope{HubID: hubID, SpaceID: spaceID}
	readOnline := func() bool {
		h.nodesMu.RLock()
		defer h.nodesMu.RUnlock()
		devs := h.hubDirectories[scope]
		if len(devs) != 1 {
			t.Fatalf("expected 1 device in hubDirectories, got %d", len(devs))
		}
		return devs[0].Online
	}
	t.Cleanup(func() {
		h.nodesMu.Lock()
		for _, n := range h.nodes {
			n.cancel()
		}
		h.nodesMu.Unlock()
		h.wg.Wait()
	})

	// 1. Initial successful poll sees MacBook online.
	mode.Store(0)
	if hasHub, ok := h.refreshNodes(ctx); !hasHub || !ok {
		t.Fatalf("refreshNodes() = (%v, %v), want (true, true)", hasHub, ok)
	}
	if !readOnline() {
		t.Fatal("expected peer online after initial poll")
	}

	// 2. Single transient timeout preserves previous online state.
	mode.Store(1)
	h.refreshNodes(ctx)
	if !readOnline() {
		t.Fatal("expected single directory timeout to preserve previous online=true state")
	}

	// 3. Recovery resets consecutive failure counter.
	mode.Store(0)
	h.refreshNodes(ctx)
	if !readOnline() {
		t.Fatal("expected peer online after recovery")
	}

	// 4. Two consecutive timeouts mark peer offline.
	mode.Store(1)
	h.refreshNodes(ctx)
	if !readOnline() {
		t.Fatal("expected 1st consecutive timeout after recovery to preserve online=true")
	}
	h.refreshNodes(ctx)
	if readOnline() {
		t.Fatal("expected 2nd consecutive timeout to mark peer offline")
	}

	// 5. Explicit Hub response with online=false takes effect immediately.
	mode.Store(0)
	h.refreshNodes(ctx)
	if !readOnline() {
		t.Fatal("expected peer back online")
	}
	mode.Store(2)
	h.refreshNodes(ctx)
	if readOnline() {
		t.Fatal("expected explicit Hub online=false to take effect immediately")
	}
}
