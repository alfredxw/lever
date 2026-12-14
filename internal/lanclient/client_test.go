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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	p "lever/internal/remoteproto"
)

func startFakeLANHost(t *testing.T, hostID string, priv ed25519.PrivateKey, handler http.Handler) (string, func()) {
	t.Helper()
	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	now := time.Now()
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, priv.Public(), priv)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go srv.Serve(tls.NewListener(l, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}))
	return l.Addr().String(), func() { _ = srv.Close() }
}

// startBlackholeListener accepts TCP connections and stalls TLS indefinitely
// (simulating a blackholed IP from a previous Wi-Fi subnet).
func startBlackholeListener(t *testing.T) (string, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		conns []net.Conn
		done  = make(chan struct{})
	)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()
	return l.Addr().String(), func() {
		close(done)
		_ = l.Close()
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
	}
}

func makeDirectState(t *testing.T, hostID string, hostPriv ed25519.PrivateKey, savedAddr string) p.ClientState {
	t.Helper()
	hostPub := hostPriv.Public().(ed25519.PublicKey)
	ctrlPub, ctrlPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ctrlID := p.NewID()
	hostIdent := p.Identity{ID: hostID, PublicKey: hostPub}
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       hostIdent,
		Policy:     1,
		Expires:    time.Now().Unix() - 1,
	}, hostPriv)
	return p.ClientState{
		Direct:      true,
		LANAddr:     savedAddr,
		DirectGrant: grant,
		Key:         ctrlPriv,
		Membership: p.Membership{
			Hub:      hostIdent,
			SpaceID:  hostID,
			UserID:   "local",
			DeviceID: ctrlID,
			Role:     p.Controller,
		},
	}
}

func TestDirectBlackholedSavedAddrDoesNotStarveDiscovery(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	staleAddr, closeStale := startBlackholeListener(t)
	defer closeStale()

	liveAddr, closeLive := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/host" {
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: p.Identity{ID: hostID, PublicKey: hostPub},
				Online:   true,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer closeLive()

	st := makeDirectState(t, hostID, hostPriv, staleAddr)
	var resolvedAddr string
	var resolvedCount atomic.Int32
	client := &Client{
		DiscoverAddrs: func(ctx context.Context, host string) ([]string, error) {
			if host != hostID {
				return nil, errors.New("unexpected host")
			}
			// Simulate realistic 40ms Bonjour resolve + multi-IP list where the first IP is also blackholed.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(40 * time.Millisecond):
			}
			return []string{staleAddr, liveAddr}, nil
		},
		OnAddressResolved: func(_ p.ClientState, host, addr string) {
			if host == hostID {
				resolvedAddr = addr
				resolvedCount.Add(1)
			}
		},
	}

	// Even with a tight 1000ms probe budget (shorter than lanDialTimeout),
	// concurrent discovery must beat the blackholed saved LANAddr.
	ctx, cancel := context.WithTimeout(t.Context(), 1000*time.Millisecond)
	defer cancel()
	start := time.Now()
	dev, err := client.HostInfo(ctx, st, hostID)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("HostInfo failed despite live Bonjour address: %v (took %v)", err, elapsed)
	}
	if !dev.Online || dev.ID != hostID {
		t.Fatalf("unexpected device: %+v", dev)
	}
	if elapsed > 600*time.Millisecond {
		t.Fatalf("HostInfo took too long (%v); stale address blocked discovery", elapsed)
	}
	if resolvedAddr != liveAddr || resolvedCount.Load() != 1 {
		t.Fatalf("OnAddressResolved = (%q, %d), want (%q, 1)", resolvedAddr, resolvedCount.Load(), liveAddr)
	}

	// Simulate another network switch: NetworkChanged clears cached route and reconnects to a new address.
	newAddr, closeNew := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Online:   true,
			Name:     "switched",
		})
	}))
	defer closeNew()
	closeLive()

	client.DiscoverAddrs = func(_ context.Context, _ string) ([]string, error) {
		return []string{newAddr}, nil
	}
	client.NetworkChanged()

	ctx2, cancel2 := context.WithTimeout(t.Context(), 1000*time.Millisecond)
	defer cancel2()
	dev, err = client.HostInfo(ctx2, st, hostID)
	if err != nil || dev.Name != "switched" {
		t.Fatalf("HostInfo after NetworkChanged failed: dev=%+v err=%v", dev, err)
	}
	if resolvedAddr != newAddr {
		t.Fatalf("expected resolvedAddr updated to %q, got %q", newAddr, resolvedAddr)
	}
}

func TestDirectFallsBackToSavedAddrWhenDiscoveryFails(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	liveAddr, closeLive := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Online:   true,
		})
	}))
	defer closeLive()

	st := makeDirectState(t, hostID, hostPriv, liveAddr)
	var discoveryCancelled atomic.Bool
	client := &Client{
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			// Simulate mDNS blocked on corporate Wi-Fi (hangs until canceled).
			<-ctx.Done()
			discoveryCancelled.Store(true)
			return nil, ctx.Err()
		},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 1000*time.Millisecond)
	defer cancel()
	start := time.Now()
	dev, err := client.HostInfo(ctx, st, hostID)
	elapsed := time.Since(start)
	if err != nil || !dev.Online {
		t.Fatalf("HostInfo failed when mDNS blocked: dev=%+v err=%v", dev, err)
	}
	if elapsed > 400*time.Millisecond {
		t.Fatalf("saved LANAddr should win immediately when reachable, took %v", elapsed)
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for !discoveryCancelled.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !discoveryCancelled.Load() {
		t.Fatal("expected losing Bonjour discovery to be canceled once saved LANAddr won")
	}
}

func TestOpenPeerEvictsDeadCachedRouteAndRetriesGETOnly(t *testing.T) {
	hostID := p.NewID()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	oldAddr, closeOld := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "old")
	}))
	newAddr, closeNew := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "new")
	}))
	defer closeNew()

	st := makeDirectState(t, hostID, hostPriv, oldAddr)
	var current atomic.Value
	current.Store(oldAddr)
	client := &Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return []string{current.Load().(string)}, nil
		},
	}

	// Prime cache with oldAddr.
	resp, err := client.OpenPeer(t.Context(), st, hostID, http.MethodGet, "/peer/v1/overview", nil, nil)
	if err != nil {
		t.Fatalf("initial OpenPeer failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "old" {
		t.Fatalf("body = %q, want old", body)
	}

	// Kill old listener and advertise newAddr.
	closeOld()
	current.Store(newAddr)

	// GET should evict dead cached route, rediscover newAddr, and succeed.
	resp, err = client.OpenPeer(t.Context(), st, hostID, http.MethodGet, "/peer/v1/overview", nil, nil)
	if err != nil {
		t.Fatalf("OpenPeer GET failed to recover after host moved: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "new" {
		t.Fatalf("body = %q, want new", body)
	}

	// Kill newAddr and verify POST does NOT silently retry even though it evicts the stale route.
	closeNew()
	var postDiscoveries atomic.Int32
	client.DiscoverAddrs = func(_ context.Context, _ string) ([]string, error) {
		postDiscoveries.Add(1)
		return nil, errors.New("offline")
	}
	if _, err := client.OpenPeer(t.Context(), st, hostID, http.MethodPost, "/peer/v1/messages", []byte("{}"), nil); err == nil {
		t.Fatal("expected POST OpenPeer to fail when host died")
	}
	if postDiscoveries.Load() != 0 {
		t.Fatalf("POST OpenPeer must not rediscover and replay after transport failure; got %d discoveries", postDiscoveries.Load())
	}
}

func TestOpenPeerPoolsNonStreamingConnections(t *testing.T) {
	hostID := p.NewID()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	var seen sync.Map
	addr, closeHost := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.RemoteAddr, true)
		_, _ = io.WriteString(w, "ok")
	}))
	defer closeHost()

	st := makeDirectState(t, hostID, hostPriv, addr)
	client := &Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return []string{addr}, nil
		},
	}

	for range 4 {
		resp, err := client.OpenPeer(t.Context(), st, hostID, http.MethodGet, "/peer/v1/tasks/snapshot", nil, nil)
		if err != nil {
			t.Fatalf("OpenPeer failed: %v", err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}

	remoteAddrs := 0
	seen.Range(func(_, _ any) bool {
		remoteAddrs++
		return true
	})
	if remoteAddrs != 1 {
		t.Fatalf("expected pooled OpenPeer requests to reuse 1 TCP connection, got %d", remoteAddrs)
	}
}

func TestDirectRacesMultipleSavedAddrsWhenMDNSBlocked(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	officeBlackhole, closeBlackhole := startBlackholeListener(t)
	defer closeBlackhole()

	homeAddr, closeHome := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Online:   true,
			Name:     "home-mac",
		})
	}))
	defer closeHome()

	st := makeDirectState(t, hostID, hostPriv, officeBlackhole)
	st.LANAddrs = []string{officeBlackhole, homeAddr}

	var resolved string
	client := &Client{
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		OnAddressResolved: func(_ p.ClientState, host, addr string) {
			if host == hostID {
				resolved = addr
			}
		},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 1000*time.Millisecond)
	defer cancel()
	start := time.Now()
	dev, err := client.HostInfo(ctx, st, hostID)
	elapsed := time.Since(start)
	if err != nil || !dev.Online || dev.Name != "home-mac" {
		t.Fatalf("HostInfo failed: dev=%+v err=%v", dev, err)
	}
	if elapsed > 400*time.Millisecond {
		t.Fatalf("secondary saved addr took too long (%v)", elapsed)
	}
	if resolved != homeAddr {
		t.Fatalf("OnAddressResolved = %q, want %q", resolved, homeAddr)
	}
}

func TestHubModeUsesRememberedHostAddrsWithoutMDNS(t *testing.T) {
	hubID := p.NewID()
	hubPub, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	spaceID := p.NewID()

	blackholeAddr, closeBlackhole := startBlackholeListener(t)
	defer closeBlackhole()
	liveAddr, closeLive := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Online:   true,
			Name:     "corp-mac",
		})
	}))
	defer closeLive()

	st := p.ClientState{
		Origin: "https://hub.example.test",
		Key:    ctrlPriv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: hubID, PublicKey: hubPub},
			SpaceID:  spaceID,
			UserID:   "u1",
			DeviceID: ctrlID,
			Role:     p.Controller,
		},
	}
	grant := p.IssueGrant(p.Grant{
		HubID:      hubID,
		SpaceID:    spaceID,
		UserID:     "u1",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    time.Now().Add(4 * time.Minute).Unix(),
	}, hubPriv)

	client := &Client{
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns blocked")
		},
	}
	client.RememberHost(st, hostID, grant)
	client.RememberHostAddrs(st, hostID, []string{blackholeAddr, liveAddr})

	ctx, cancel := context.WithTimeout(t.Context(), 1000*time.Millisecond)
	defer cancel()
	dev, err := client.HostInfo(ctx, st, hostID)
	if err != nil || !dev.Online || dev.Name != "corp-mac" {
		t.Fatalf("Hub-mode LAN direct via RememberHostAddrs failed: dev=%+v err=%v", dev, err)
	}
}

func TestVerifyAndPinDirectAddrChecksIdentityAndPinsRoute(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)

	var wrongHostReceivedHTTP atomic.Bool
	wrongAddr, closeWrong := startFakeLANHost(t, p.NewID(), otherPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrongHostReceivedHTTP.Store(true)
		http.NotFound(w, r)
	}))
	defer closeWrong()

	rightAddr, closeRight := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Online:   true,
			Name:     "my-mac",
			Platform: "darwin",
		})
	}))
	defer closeRight()

	st := makeDirectState(t, hostID, hostPriv, "192.0.2.99:4779")
	client := &Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns blocked")
		},
	}

	// Wrong device at entered IP must be rejected at TLS handshake before any HTTP request is sent.
	if _, _, err := client.VerifyAndPinDirectAddr(t.Context(), st, hostID, []string{wrongAddr}); err == nil {
		t.Fatal("expected VerifyAndPinDirectAddr to reject mismatched host identity")
	}
	if wrongHostReceivedHTTP.Load() {
		t.Fatal("credentials/HTTP request must never be sent to mismatched TLS peer")
	}

	// Racing wrong/dead port + live port succeeds and pins rightAddr immediately.
	verified, dev, err := client.VerifyAndPinDirectAddr(t.Context(), st, hostID, []string{"127.0.0.1:1", rightAddr})
	if err != nil || verified != rightAddr || dev.Name != "my-mac" {
		t.Fatalf("VerifyAndPinDirectAddr failed: addr=%q dev=%+v err=%v", verified, dev, err)
	}

	// Subsequent HostInfo reuses the pinned route directly without needing discovery.
	dev2, err := client.HostInfo(t.Context(), st, hostID)
	if err != nil || !dev2.Online || dev2.Name != "my-mac" {
		t.Fatalf("HostInfo after VerifyAndPinDirectAddr failed: dev=%+v err=%v", dev2, err)
	}
}

func TestDirectRealtimeTargetRenewsExpiringHubGrant(t *testing.T) {
	hubID := p.NewID()
	hubPub, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	spaceID := p.NewID()

	liveAddr, closeLive := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Online:   true,
		})
	}))
	defer closeLive()

	var renewCalls atomic.Int32
	freshExp := time.Now().Add(4 * time.Minute).Unix()
	freshGrant := p.IssueGrant(p.Grant{
		HubID:      hubID,
		SpaceID:    spaceID,
		UserID:     "u1",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    freshExp,
	}, hubPriv)

	var hubOnline atomic.Bool
	hubOnline.Store(true)
	hubLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hubSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hubOnline.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/api/spaces/"+spaceID+"/devices/"+hostID+"/lan" {
			renewCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"grant": freshGrant})
			return
		}
		http.NotFound(w, r)
	})}
	go hubSrv.Serve(hubLn)
	defer hubSrv.Close()

	st := p.ClientState{
		Origin: "http://" + hubLn.Addr().String(),
		Key:    ctrlPriv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: hubID, PublicKey: hubPub},
			SpaceID:  spaceID,
			UserID:   "u1",
			DeviceID: ctrlID,
			Role:     p.Controller,
			Token:    "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
		},
	}

	// Seed an almost-expired Hub grant (expires in 5s <= 30s renewal threshold).
	expiringGrant := p.IssueGrant(p.Grant{
		HubID:      hubID,
		SpaceID:    spaceID,
		UserID:     "u1",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    time.Now().Add(5 * time.Second).Unix(),
	}, hubPriv)

	client := &Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns blocked")
		},
	}
	client.RememberHost(st, hostID, expiringGrant)
	client.RememberHostAddrs(st, hostID, []string{liveAddr})

	target, err := client.DirectRealtimeTarget(t.Context(), st, hostID)
	if err != nil {
		t.Fatalf("DirectRealtimeTarget failed: %v", err)
	}
	if renewCalls.Load() != 1 || target.Grant != freshGrant || target.GrantExpires != freshExp {
		t.Fatalf("expected proactive grant renewal (calls=%d exp=%d want=%d)", renewCalls.Load(), target.GrantExpires, freshExp)
	}

	// If Hub goes down while grant is expiring, keep cached grant rather than failing LAN realtime.
	hubOnline.Store(false)
	key := routeKey(st, hostID)
	client.mu.Lock()
	r := client.routes[key]
	r.grant.Grant.Expires = time.Now().Add(5 * time.Second).Unix()
	client.routes[key] = r
	client.mu.Unlock()

	fallbackTarget, err := client.DirectRealtimeTarget(t.Context(), st, hostID)
	if err != nil || fallbackTarget.Grant != freshGrant {
		t.Fatalf("expected graceful fallback to cached grant when Hub offline, got target=%+v err=%v", fallbackTarget, err)
	}
}

func TestOpenPeerRetriesSameAddrAfterPooledSocketReset(t *testing.T) {
	hostID := p.NewID()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)

	var reqCount atomic.Int32
	addr, closeHost := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		if n == 2 {
			// Simulate an OS-suspended / reset pooled TCP connection on the exact same IP.
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer closeHost()

	st := makeDirectState(t, hostID, hostPriv, addr)
	client := &Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns blocked")
		},
	}

	// 1. Prime cached route and pooled connection.
	resp, err := client.OpenPeer(t.Context(), st, hostID, http.MethodGet, "/peer/v1/overview", nil, nil)
	if err != nil {
		t.Fatalf("initial OpenPeer failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	// 2. Second GET hits EOF on the hijacked/closed socket on the exact same IP;
	// OpenPeer must evict the stale transport, re-verify the same IP, and retry once.
	resp, err = client.OpenPeer(t.Context(), st, hostID, http.MethodGet, "/peer/v1/overview", nil, nil)
	if err != nil {
		t.Fatalf("expected OpenPeer GET to recover on same IP after pooled socket reset, got %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok" || reqCount.Load() != 3 {
		t.Fatalf("expected transparent same-IP retry (body=%q reqs=%d)", string(body), reqCount.Load())
	}
}

func TestRecordMissProgressiveCooldownAndIgnoreCooldown(t *testing.T) {
	hubID := p.NewID()
	hubPub, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	spaceID := p.NewID()

	liveAddr, closeLive := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Online:   true,
			Name:     "rescued-mac",
		})
	}))
	defer closeLive()

	st := p.ClientState{
		Origin: "https://hub.example.test",
		Key:    ctrlPriv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: hubID, PublicKey: hubPub},
			SpaceID:  spaceID,
			UserID:   "u1",
			DeviceID: ctrlID,
			Role:     p.Controller,
		},
	}
	grant := p.IssueGrant(p.Grant{
		HubID:      hubID,
		SpaceID:    spaceID,
		UserID:     "u1",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    time.Now().Add(4 * time.Minute).Unix(),
	}, hubPriv)

	client := &Client{}
	client.RememberHost(st, hostID, grant)
	client.RememberHostAddrs(st, hostID, []string{liveAddr})
	key := routeKey(st, hostID)

	// Progressive cooldown: 15s -> 30s -> 60s.
	client.RecordMiss(st, hostID)
	d1 := time.Until(client.misses[key])
	if d1 < 12*time.Second || d1 > 16*time.Second {
		t.Fatalf("1st miss cooldown = %v, want ~15s", d1)
	}
	client.RecordMiss(st, hostID)
	d2 := time.Until(client.misses[key])
	if d2 < 27*time.Second || d2 > 31*time.Second {
		t.Fatalf("2nd miss cooldown = %v, want ~30s", d2)
	}
	client.RecordMiss(st, hostID)
	d3 := time.Until(client.misses[key])
	if d3 < 57*time.Second || d3 > 61*time.Second {
		t.Fatalf("3rd miss cooldown = %v, want ~60s", d3)
	}

	// Normal HostInfo respects cooldown.
	if _, err := client.HostInfo(t.Context(), st, hostID); !errors.Is(err, ErrDiscoveryCoolingDown) {
		t.Fatalf("expected ErrDiscoveryCoolingDown, got %v", err)
	}

	// WithIgnoreCooldown bypasses cooldown and resets miss counter on success.
	dev, err := client.HostInfo(WithIgnoreCooldown(t.Context()), st, hostID)
	if err != nil || dev.Name != "rescued-mac" {
		t.Fatalf("expected WithIgnoreCooldown to rescue via LAN, got dev=%+v err=%v", dev, err)
	}
	if client.missCounts[key] != 0 || !client.misses[key].IsZero() {
		t.Fatalf("expected miss state cleared on LAN success, got count=%d until=%v", client.missCounts[key], client.misses[key])
	}
}

func TestEnsureHubGrantBoundedWhenHubStalls(t *testing.T) {
	hubID := p.NewID()
	hubPub, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	spaceID := p.NewID()

	liveAddr, closeLive := startFakeLANHost(t, hostID, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Online:   true,
		})
	}))
	defer closeLive()

	hubLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hubSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Stall until client context cancels.
		<-r.Context().Done()
	})}
	go hubSrv.Serve(hubLn)
	defer hubSrv.Close()

	st := p.ClientState{
		Origin: "http://" + hubLn.Addr().String(),
		Key:    ctrlPriv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: hubID, PublicKey: hubPub},
			SpaceID:  spaceID,
			UserID:   "u1",
			DeviceID: ctrlID,
			Role:     p.Controller,
			Token:    "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
		},
	}
	validSoonExpiring := p.IssueGrant(p.Grant{
		HubID:      hubID,
		SpaceID:    spaceID,
		UserID:     "u1",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    time.Now().Add(10 * time.Second).Unix(),
	}, hubPriv)

	client := &Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns blocked")
		},
	}
	client.RememberHost(st, hostID, validSoonExpiring)
	client.RememberHostAddrs(st, hostID, []string{liveAddr})

	start := time.Now()
	target, err := client.DirectRealtimeTarget(t.Context(), st, hostID)
	elapsed := time.Since(start)
	if err != nil || target.Grant != validSoonExpiring {
		t.Fatalf("expected fallback to still-valid cached grant, got target=%+v err=%v", target, err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected bounded grant renewal timeout (<2s), took %v", elapsed)
	}
}
