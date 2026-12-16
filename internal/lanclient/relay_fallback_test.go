package lanclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	p "lever/internal/remoteproto"
)

func pinnedTestCertificate(t *testing.T, priv ed25519.PrivateKey) tls.Certificate {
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
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}

func startPinnedTestHost(t *testing.T, hostID, name string, priv ed25519.PrivateKey) (string, func()) {
	t.Helper()
	pub := priv.Public().(ed25519.PublicKey)
	cert := pinnedTestCertificate(t, priv)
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
			Certificates: []tls.Certificate{cert},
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

func TestRelayProbeSharedAcrossSlowHandshakeAndCallerCancellation(t *testing.T) {
	t.Parallel()
	host := p.NewID()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	st := makeDirectState(t, host, priv, p.RelayAddrPrefix+host)
	var requests, dials atomic.Int32
	addr, stop := startFakeLANHost(t, host, priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_ = json.NewEncoder(w).Encode(p.Device{Identity: st.Membership.Hub})
	}))
	defer stop()
	started := make(chan struct{})
	c := &Client{DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
		if dials.Add(1) == 1 {
			close(started)
			// Remote setup exceeds the old 3.5s LAN budget.
			time.Sleep(4 * time.Second)
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}}
	c.SetLANAvailable(false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.ProbeHost(ctx, st, host); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("probe did not dial: %v", err)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("cancelled probe: %v", err)
	}
	if dev, err := c.ProbeHost(t.Context(), st, host); err != nil || dev.ID != host {
		t.Fatalf("shared probe: %v, %v", dev, err)
	}
	if dials.Load() != 1 || requests.Load() != 1 {
		t.Fatalf("dials=%d requests=%d", dials.Load(), requests.Load())
	}
}

func TestRelayProbeNetworkChangeAndTimeout(t *testing.T) {
	host := p.NewID()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	st := makeDirectState(t, host, priv, p.RelayAddrPrefix+host)
	started := make(chan struct{})
	var requests atomic.Int32
	addr, stop := startFakeLANHost(t, host, priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			close(started)
			<-r.Context().Done()
		case 2:
			<-r.Context().Done()
		default:
			_ = json.NewEncoder(w).Encode(p.Device{Identity: st.Membership.Hub})
		}
	}))
	defer stop()
	c := &Client{DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}}
	c.SetLANAvailable(false)
	done := make(chan error, 1)
	go func() { _, err := c.ProbeHost(t.Context(), st, host); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("probe did not reach host: %v", err)
	}
	c.NetworkChanged()
	if err := <-done; err != context.Canceled {
		t.Fatalf("old network probe: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	if _, err := c.HostInfo(ctx, st, host); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
	if c.ActiveRouteAddress(st, host) != st.LANAddr || len(c.transports) != 1 {
		t.Fatal("caller deadline discarded shared route or pool")
	}
	if dev, err := c.ProbeHost(t.Context(), st, host); err != nil || dev.ID != host {
		t.Fatalf("fresh probe: %v, %v", dev, err)
	}
}

func TestRelayColdBurstMultiplexesRequests(t *testing.T) {
	host := p.NewID()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	st := makeDirectState(t, host, priv, p.RelayAddrPrefix+host)
	const burst = 8
	var dials, reads atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("expected HTTP/2, got %s", r.Proto)
		}
		reads.Add(1)
		_, _ = io.WriteString(w, "ok")
	}))
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pinnedTestCertificate(t, priv)}}
	srv.StartTLS()
	defer srv.Close()
	c := &Client{DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
		dials.Add(1)
		time.Sleep(180 * time.Millisecond)
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}
	c.SetLANAvailable(false)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range burst {
		wg.Go(func() {
			resp, err := c.OpenPeer(ctx, st, host, http.MethodGet, "/peer/v1/overview", nil, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			if data, err := io.ReadAll(resp.Body); err != nil || string(data) != "ok" {
				t.Errorf("bad response: %q (%v)", data, err)
			}
		})
	}
	wg.Wait()
	t.Logf("reads=%d relay dials=%d", reads.Load(), dials.Load())
	if reads.Load() != burst || dials.Load() > 2 {
		t.Fatal("cold start did not share relay transports")
	}
}

func TestRelayRecoversReadAfterBrokenConnection(t *testing.T) {
	host := p.NewID()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	st := makeDirectState(t, host, priv, p.RelayAddrPrefix+host)
	addr, stop := startFakeLANHost(t, host, priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer stop()
	for _, tc := range []struct {
		method    string
		failure   error
		wantDials int32
	}{
		{http.MethodGet, io.ErrUnexpectedEOF, 2},
		{http.MethodPost, io.ErrUnexpectedEOF, 1},
		{http.MethodGet, errors.New("access denied"), 1},
	} {
		var dials atomic.Int32
		c := &Client{DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if dials.Add(1) == 1 {
				return nil, tc.failure
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}}
		c.SetLANAvailable(false)
		if _, err := c.DirectRealtimeTarget(t.Context(), st, host); err != nil {
			t.Fatal(err)
		}
		resp, err := c.OpenPeer(t.Context(), st, host, tc.method, "/peer/v1/overview", nil, nil)
		if resp != nil {
			resp.Body.Close()
		}
		if dials.Load() != tc.wantDials || (err == nil) != (tc.wantDials == 2) {
			t.Errorf("%s %v: dials=%d err=%v", tc.method, tc.failure, dials.Load(), err)
		}
	}
}
