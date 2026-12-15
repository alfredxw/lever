package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/app"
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

func TestIdleRefreshNodesSucceedsWithoutPeers(t *testing.T) {
	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	h := Start(a, nil)
	defer h.Close()

	if !h.refreshNodes(ctx) {
		t.Fatalf("refreshNodes() = false, want true")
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
