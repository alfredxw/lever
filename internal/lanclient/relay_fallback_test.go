package lanclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	p "lever/internal/remoteproto"
)

func startPinnedTestHost(t *testing.T, hostID, name string, priv ed25519.PrivateKey) (string, func()) {
	t.Helper()
	pub := priv.Public().(ed25519.PublicKey)
	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	now := time.Now()
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/host" {
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: p.Identity{ID: hostID, PublicKey: pub},
				Name:     name,
				Platform: "darwin",
				Role:     p.Workstation,
				Online:   true,
			})
			return
		}
		http.NotFound(w, r)
	})}
	go func() {
		_ = srv.Serve(tls.NewListener(ln, &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
		}))
	}()
	return ln.Addr().String(), func() { _ = srv.Close() }
}

func makeRelayDirectState(hostID string, hostPub ed25519.PublicKey, hostPriv ed25519.PrivateKey, lanAddr string) p.ClientState {
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    time.Now().Unix() - 1,
	}, hostPriv)
	return p.ClientState{
		Direct:      true,
		LANAddr:     lanAddr,
		DirectGrant: grant,
		Key:         ctrlPriv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: hostID, PublicKey: hostPub},
			SpaceID:  hostID,
			UserID:   "local",
			DeviceID: ctrlID,
			Role:     p.Controller,
		},
	}
}

// TestFastLANFallbackToRelayOnForeignWiFi verifies that when LAN is enabled (e.g.
// foreign coffee-shop Wi-Fi) and saved LAN IPs + mDNS stall, lanclient fails over
// to Blind Relay within LANFastFallbackTimeout instead of waiting several seconds.
func TestFastLANFallbackToRelayOnForeignWiFi(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	relayBackendAddr, closeHost := startPinnedTestHost(t, hostID, "Home Mac", hostPriv)
	defer closeHost()

	var relayDialed atomic.Int32
	c := &Client{
		LANFastFallbackTimeout: 150 * time.Millisecond,
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		CanDialRelay: func(h string) bool { return h == hostID },
		DialCustom: func(ctx context.Context, h, addr string) (net.Conn, error) {
			if addr != p.RelayAddrPrefix+hostID {
				t.Errorf("expected relay addr %q, got %q", p.RelayAddrPrefix+hostID, addr)
			}
			relayDialed.Add(1)
			return (&net.Dialer{}).DialContext(ctx, "tcp", relayBackendAddr)
		},
	}

	st := makeRelayDirectState(hostID, hostPub, hostPriv, "192.0.2.99:4779")
	start := time.Now()
	dev, err := c.HostInfo(t.Context(), st, hostID)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("HostInfo failed: %v", err)
	}
	if dev.Name != "Home Mac" || relayDialed.Load() == 0 {
		t.Fatalf("expected relay fallback to Home Mac, got dev=%+v relayDialed=%d", dev, relayDialed.Load())
	}
	if elapsed > 900*time.Millisecond {
		t.Fatalf("expected fast LAN->Relay failover (<900ms), took %v", elapsed)
	}
}

// TestRelayPairedPeerAutoUpgradesToLANWhenBackHome verifies that a peer initially
// saved with a relay:// address automatically upgrades to direct LAN when on the
// same Wi-Fi network without touching the Relay.
func TestRelayPairedPeerAutoUpgradesToLANWhenBackHome(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	lanAddr, closeHost := startPinnedTestHost(t, hostID, "Studio Mac", hostPriv)
	defer closeHost()

	var relayDialed atomic.Int32
	var resolvedAddr string
	c := &Client{
		LANFastFallbackTimeout: 400 * time.Millisecond,
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return []string{lanAddr}, nil
		},
		CanDialRelay: func(h string) bool { return h == hostID },
		DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
			relayDialed.Add(1)
			return nil, context.DeadlineExceeded
		},
		OnAddressResolved: func(_ p.ClientState, _, addr string) {
			resolvedAddr = addr
		},
	}

	st := makeRelayDirectState(hostID, hostPub, hostPriv, p.RelayAddrPrefix+hostID)
	dev, err := c.HostInfo(t.Context(), st, hostID)
	if err != nil {
		t.Fatalf("HostInfo failed: %v", err)
	}
	if dev.Name != "Studio Mac" {
		t.Fatalf("unexpected dev: %+v", dev)
	}
	if relayDialed.Load() != 0 {
		t.Fatalf("expected direct LAN upgrade without dialing Relay, but relayDialed=%d", relayDialed.Load())
	}
	if resolvedAddr != lanAddr {
		t.Fatalf("expected OnAddressResolved(%q), got %q", lanAddr, resolvedAddr)
	}
}

// TestCachedRelayRouteUpgradesBackToLAN verifies that once a peer falls back to
// relay:// on foreign Wi-Fi, returning to the same LAN upgrades the cached route
// back to direct LAN once RelayLANReprobeInterval elapses (without requiring a
// relay error or NetworkChanged).
func TestCachedRelayRouteUpgradesBackToLAN(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	lanAddr, closeHost := startPinnedTestHost(t, hostID, "Office Mac", hostPriv)
	defer closeHost()

	var lanReachable atomic.Bool
	var relayDialed atomic.Int32
	c := &Client{
		LANFastFallbackTimeout:  80 * time.Millisecond,
		RelayLANReprobeInterval: 60 * time.Millisecond,
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			if !lanReachable.Load() {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return []string{lanAddr}, nil
		},
		CanDialRelay: func(h string) bool { return h == hostID },
		DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
			relayDialed.Add(1)
			return (&net.Dialer{}).DialContext(ctx, "tcp", lanAddr)
		},
	}

	st := makeRelayDirectState(hostID, hostPub, hostPriv, "192.0.2.99:4779")
	if _, err := c.HostInfo(t.Context(), st, hostID); err != nil {
		t.Fatalf("initial relay HostInfo failed: %v", err)
	}
	if !p.IsRelayAddr(c.ActiveRouteAddress(st, hostID)) {
		t.Fatalf("expected relay route initially, got %q", c.ActiveRouteAddress(st, hostID))
	}

	// Simulate returning to the same Wi-Fi and waiting past the reprobe interval.
	lanReachable.Store(true)
	time.Sleep(80 * time.Millisecond)
	beforeRelay := relayDialed.Load()
	if _, err := c.HostInfo(t.Context(), st, hostID); err != nil {
		t.Fatalf("post-return HostInfo failed: %v", err)
	}
	if got := c.ActiveRouteAddress(st, hostID); got != lanAddr {
		t.Fatalf("expected route to upgrade to LAN %q, got %q", lanAddr, got)
	}
	if relayDialed.Load() != beforeRelay {
		t.Fatalf("expected upgraded HostInfo to bypass Relay, relayDialed went %d -> %d", beforeRelay, relayDialed.Load())
	}
}
