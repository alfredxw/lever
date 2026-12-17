package lanclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	p "lever/internal/remoteproto"
)

// startHTTP2PinnedTestHost starts a TLS 1.3 HTTP/2 host server (matching the
// real Host LAN listener's NextProtos: []string{"h2", "http/1.1"}).
func startHTTP2PinnedTestHost(t *testing.T, priv ed25519.PrivateKey, handler http.Handler) (string, func()) {
	t.Helper()
	cert := pinnedTestCertificate(t, priv)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() {
		_ = srv.Serve(tls.NewListener(ln, &tls.Config{
			MinVersion:   tls.VersionTLS13,
			NextProtos:   []string{"h2", "http/1.1"},
			Certificates: []tls.Certificate{cert},
		}))
	}()
	return ln.Addr().String(), func() { _ = srv.Close() }
}

// blackholeTCPProxy forwards TCP bytes transparently until blackhole() is
// called, after which existing (and optionally new) connections silently drop
// all traffic with NO TCP FIN/RST—reproducing Wi-Fi/NAT half-open sockets.
type blackholeTCPProxy struct {
	ln            net.Listener
	target        string
	blackholeUpTo atomic.Int32
	blackholeNew  atomic.Bool
	accepted      atomic.Int32
	mu            sync.Mutex
	conns         []net.Conn
	stopCh        chan struct{}
	stopOnce      sync.Once
}

func startBlackholeTCPProxy(t *testing.T, target string) *blackholeTCPProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	px := &blackholeTCPProxy{
		ln:     ln,
		target: target,
		stopCh: make(chan struct{}),
	}
	go px.acceptLoop()
	t.Cleanup(px.Close)
	return px
}

func (px *blackholeTCPProxy) Addr() string { return px.ln.Addr().String() }

func (px *blackholeTCPProxy) BlackholeAll() {
	px.blackholeNew.Store(true)
	px.blackholeUpTo.Store(1 << 30)
}

func (px *blackholeTCPProxy) BlackholeExistingOnly() {
	px.blackholeUpTo.Store(px.accepted.Load())
}

func (px *blackholeTCPProxy) Close() {
	px.stopOnce.Do(func() {
		close(px.stopCh)
		_ = px.ln.Close()
		px.mu.Lock()
		conns := px.conns
		px.conns = nil
		px.mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
}

func (px *blackholeTCPProxy) track(c net.Conn) {
	px.mu.Lock()
	select {
	case <-px.stopCh:
		px.mu.Unlock()
		_ = c.Close()
		return
	default:
		px.conns = append(px.conns, c)
		px.mu.Unlock()
	}
}

func (px *blackholeTCPProxy) acceptLoop() {
	for {
		client, err := px.ln.Accept()
		if err != nil {
			return
		}
		px.track(client)
		idx := px.accepted.Add(1)
		go px.handleConn(client, idx)
	}
}

func (px *blackholeTCPProxy) handleConn(client net.Conn, idx int32) {
	if px.blackholeNew.Load() {
		<-px.stopCh
		return
	}
	server, err := net.DialTimeout("tcp", px.target, 2*time.Second)
	if err != nil {
		_ = client.Close()
		return
	}
	px.track(server)

	pipe := func(dst, src net.Conn) {
		buf := make([]byte, 32*1024)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				if idx <= px.blackholeUpTo.Load() || px.blackholeNew.Load() {
					// Silently drop bytes and hold the socket open (no FIN/RST).
					<-px.stopCh
					return
				}
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go pipe(server, client)
	pipe(client, server)
}

func withShortLANClientTimeouts(t *testing.T) {
	t.Helper()
	oldLANHdr := lanResponseHeaderTimeout
	oldRelayHdr := relayResponseHeaderTimeout
	oldCachedLAN := cachedLANProbeTimeout
	oldCachedLANOnly := cachedLANOnlyProbeTimeout
	oldCachedRelay := cachedRelayProbeTimeout
	lanResponseHeaderTimeout = 200 * time.Millisecond
	relayResponseHeaderTimeout = 250 * time.Millisecond
	cachedLANProbeTimeout = 150 * time.Millisecond
	cachedLANOnlyProbeTimeout = 150 * time.Millisecond
	cachedRelayProbeTimeout = 180 * time.Millisecond
	t.Cleanup(func() {
		lanResponseHeaderTimeout = oldLANHdr
		relayResponseHeaderTimeout = oldRelayHdr
		cachedLANProbeTimeout = oldCachedLAN
		cachedLANOnlyProbeTimeout = oldCachedLANOnly
		cachedRelayProbeTimeout = oldCachedRelay
	})
}

func TestProbeHostEvictsBlackholedLANHTTP2AndFailsOverToRelay(t *testing.T) {
	withShortLANClientTimeouts(t)

	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	var h2Seen atomic.Bool
	hostAddr, stopHost := startHTTP2PinnedTestHost(t, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 2 {
			h2Seen.Store(true)
		}
		if r.URL.Path == "/host" {
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: p.Identity{ID: hostID, PublicKey: hostPub},
				Name:     "Studio Mac",
				Platform: "darwin",
				Role:     p.Workstation,
				Online:   true,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer stopHost()

	lanProxy := startBlackholeTCPProxy(t, hostAddr)
	var relayDials atomic.Int32
	c := &Client{
		LANFastFallbackTimeout: 100 * time.Millisecond,
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		CanDialRelay: func(h string) bool { return h == hostID },
		DialCustom: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if addr != p.RelayAddrPrefix+hostID {
				return nil, errors.New("unexpected custom addr: " + addr)
			}
			relayDials.Add(1)
			return (&net.Dialer{}).DialContext(ctx, "tcp", hostAddr)
		},
	}

	st := makeRelayDirectState(hostID, hostPub, hostPriv, lanProxy.Addr())
	// Warm the pooled HTTP/2 LAN connection.
	if dev, err := c.ProbeHost(t.Context(), st, hostID); err != nil || dev.Name != "Studio Mac" {
		t.Fatalf("initial LAN ProbeHost failed: dev=%+v err=%v", dev, err)
	}
	if !h2Seen.Load() {
		t.Fatal("expected LAN host probe to negotiate HTTP/2")
	}
	if got := c.ActiveRouteAddress(st, hostID); got != lanProxy.Addr() {
		t.Fatalf("expected active LAN route %q, got %q", lanProxy.Addr(), got)
	}

	// Silently blackhole the LAN path (no RST/FIN).
	lanProxy.BlackholeAll()

	start := time.Now()
	dev, err := c.ProbeHost(t.Context(), st, hostID)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ProbeHost on blackholed LAN failed instead of failing over to Relay: %v", err)
	}
	if dev.Name != "Studio Mac" {
		t.Fatalf("unexpected dev after failover: %+v", dev)
	}
	if relayDials.Load() == 0 {
		t.Fatal("expected failover to dial Blind Relay")
	}
	if got := c.ActiveRouteAddress(st, hostID); !p.IsRelayAddr(got) {
		t.Fatalf("expected active route to switch to relay://, got %q", got)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("expected fast blackholed LAN -> Relay failover (<1.5s), took %v", elapsed)
	}
}

func TestProbeHostLANOnlyEvictsBlackholedHTTP2AndRecoversOnFreshSocket(t *testing.T) {
	withShortLANClientTimeouts(t)

	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostAddr, stopHost := startHTTP2PinnedTestHost(t, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			Name:     "Office Mac",
			Platform: "darwin",
			Role:     p.Workstation,
			Online:   true,
		})
	}))
	defer stopHost()

	lanProxy := startBlackholeTCPProxy(t, hostAddr)
	c := &Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns unavailable")
		},
	}

	st := makeRelayDirectState(hostID, hostPub, hostPriv, lanProxy.Addr())
	if _, err := c.ProbeHost(t.Context(), st, hostID); err != nil {
		t.Fatalf("initial LAN-only ProbeHost failed: %v", err)
	}
	// Blackhole ONLY existing pooled TCP sockets while fresh TCP dials to the same IP still work
	// (reproducing mobile <30s suspend freezing the old socket on the same Wi-Fi).
	beforeAccepted := lanProxy.accepted.Load()
	lanProxy.BlackholeExistingOnly()

	start := time.Now()
	dev, err := c.ProbeHost(t.Context(), st, hostID)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("LAN-only ProbeHost failed to evict zombie HTTP/2 socket and redial: %v", err)
	}
	if dev.Name != "Office Mac" {
		t.Fatalf("unexpected device: %+v", dev)
	}
	if lanProxy.accepted.Load() <= beforeAccepted {
		t.Fatalf("expected fresh TCP connection after evicting zombie socket, before=%d after=%d", beforeAccepted, lanProxy.accepted.Load())
	}
	if elapsed < 100*time.Millisecond || elapsed > 1500*time.Millisecond {
		t.Fatalf("expected eviction after cachedLANOnlyProbeTimeout (~150ms) and fast recovery (<1.5s), took %v", elapsed)
	}
}

func TestOpenPeerGETAndPOSTRecoverFromBlackholedLANHTTP2(t *testing.T) {
	withShortLANClientTimeouts(t)

	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	var postCount atomic.Int32
	hostAddr, stopHost := startHTTP2PinnedTestHost(t, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/host":
			_ = json.NewEncoder(w).Encode(p.Device{Identity: p.Identity{ID: hostID, PublicKey: hostPub}, Online: true})
		case "/peer/v1/overview":
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "/peer/v1/chats/c1/messages":
			postCount.Add(1)
			_, _ = io.WriteString(w, `{"id":"cmd-1"}`)
		case "/peer/v1/commands/cmd-1":
			_, _ = io.WriteString(w, `{"id":"cmd-1","status":"committed"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer stopHost()

	t.Run("GET_fails_over_to_relay_in_same_call", func(t *testing.T) {
		lanProxy := startBlackholeTCPProxy(t, hostAddr)
		var relayDials atomic.Int32
		c := &Client{
			LANFastFallbackTimeout: 100 * time.Millisecond,
			DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
			CanDialRelay: func(h string) bool { return h == hostID },
			DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
				relayDials.Add(1)
				return (&net.Dialer{}).DialContext(ctx, "tcp", hostAddr)
			},
		}
		st := makeRelayDirectState(hostID, hostPub, hostPriv, lanProxy.Addr())
		if _, err := c.HostInfo(t.Context(), st, hostID); err != nil {
			t.Fatalf("warm LAN: %v", err)
		}
		lanProxy.BlackholeAll()

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		resp, err := c.OpenPeer(ctx, st, hostID, http.MethodGet, "/peer/v1/overview", nil, nil)
		if err != nil {
			t.Fatalf("GET on blackholed LAN failed instead of failing over to Relay: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != `{"ok":true}` || relayDials.Load() == 0 {
			t.Fatalf("unexpected failover result: body=%q relayDials=%d", string(body), relayDials.Load())
		}
	})

	t.Run("POST_evicts_without_retrying_and_reconcile_GET_succeeds", func(t *testing.T) {
		postCount.Store(0)
		lanProxy := startBlackholeTCPProxy(t, hostAddr)
		var relayDials atomic.Int32
		c := &Client{
			LANFastFallbackTimeout: 100 * time.Millisecond,
			DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
			CanDialRelay: func(h string) bool { return h == hostID },
			DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
				relayDials.Add(1)
				return (&net.Dialer{}).DialContext(ctx, "tcp", hostAddr)
			},
		}
		st := makeRelayDirectState(hostID, hostPub, hostPriv, lanProxy.Addr())
		if _, err := c.HostInfo(t.Context(), st, hostID); err != nil {
			t.Fatalf("warm LAN: %v", err)
		}
		lanProxy.BlackholeAll()

		postCtx, postCancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer postCancel()
		if resp, err := c.OpenPeer(postCtx, st, hostID, http.MethodPost, "/peer/v1/chats/c1/messages", []byte(`{"text":"hi"}`), nil); err == nil {
			_ = resp.Body.Close()
			t.Fatal("expected blackholed POST to fail")
		}
		if postCount.Load() != 0 {
			t.Fatalf("blackholed POST must not auto-retry onto Relay, got postCount=%d", postCount.Load())
		}
		if got := c.ActiveRouteAddress(st, hostID); got != "" {
			t.Fatalf("expected blackholed POST to evict stale LAN route, still had %q", got)
		}

		// Receipt reconciliation immediately afterward must not touch the dead LAN socket.
		recCtx, recCancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer recCancel()
		resp, err := c.OpenPeer(recCtx, st, hostID, http.MethodGet, "/peer/v1/commands/cmd-1", nil, nil)
		if err != nil {
			t.Fatalf("receipt reconciliation GET failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != `{"id":"cmd-1","status":"committed"}` || relayDials.Load() == 0 {
			t.Fatalf("unexpected reconcile result: body=%q relayDials=%d", string(body), relayDials.Load())
		}
	})
}

func TestRelayReusedHTTP2TimeoutEvictsAndRecoversGETAndPOST(t *testing.T) {
	withShortLANClientTimeouts(t)

	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	var postCount atomic.Int32
	hostAddr, stopHost := startHTTP2PinnedTestHost(t, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/host":
			_ = json.NewEncoder(w).Encode(p.Device{Identity: p.Identity{ID: hostID, PublicKey: hostPub}, Name: "Relay Mac", Online: true})
		case "/peer/v1/overview":
			_, _ = io.WriteString(w, `{"relay":"ok"}`)
		case "/peer/v1/chats/c1/messages":
			postCount.Add(1)
			_, _ = io.WriteString(w, `{"id":"cmd-2"}`)
		case "/peer/v1/commands/cmd-2":
			_, _ = io.WriteString(w, `{"id":"cmd-2","status":"committed"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer stopHost()

	t.Run("ProbeHost_and_GET_evict_dead_reused_relay_conn", func(t *testing.T) {
		relayProxy := startBlackholeTCPProxy(t, hostAddr)
		var dials atomic.Int32
		c := &Client{
			DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
				dials.Add(1)
				return (&net.Dialer{}).DialContext(ctx, "tcp", relayProxy.Addr())
			},
		}
		c.SetLANAvailable(false)
		st := makeRelayDirectState(hostID, hostPub, hostPriv, p.RelayAddrPrefix+hostID)

		if _, err := c.ProbeHost(t.Context(), st, hostID); err != nil {
			t.Fatalf("warm Relay ProbeHost: %v", err)
		}
		if dials.Load() != 1 {
			t.Fatalf("expected 1 initial relay dial, got %d", dials.Load())
		}

		// Blackhole only the first pooled HTTP/2 Relay socket; fresh dials succeed.
		relayProxy.BlackholeExistingOnly()

		dev, err := c.ProbeHost(t.Context(), st, hostID)
		if err != nil || dev.Name != "Relay Mac" {
			t.Fatalf("ProbeHost did not evict dead Relay HTTP/2 conn and redial: dev=%+v err=%v", dev, err)
		}
		if dials.Load() != 2 {
			t.Fatalf("expected ProbeHost to redial fresh Relay conn, dials=%d", dials.Load())
		}
	})

	t.Run("OpenPeer_GET_retries_fresh_relay_and_POST_evicts_without_retrying", func(t *testing.T) {
		postCount.Store(0)
		relayProxy := startBlackholeTCPProxy(t, hostAddr)
		var dials atomic.Int32
		c := &Client{
			DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
				dials.Add(1)
				return (&net.Dialer{}).DialContext(ctx, "tcp", relayProxy.Addr())
			},
		}
		c.SetLANAvailable(false)
		st := makeRelayDirectState(hostID, hostPub, hostPriv, p.RelayAddrPrefix+hostID)

		if _, err := c.HostInfo(t.Context(), st, hostID); err != nil {
			t.Fatalf("warm Relay: %v", err)
		}
		relayProxy.BlackholeExistingOnly()

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		resp, err := c.OpenPeer(ctx, st, hostID, http.MethodGet, "/peer/v1/overview", nil, nil)
		if err != nil {
			t.Fatalf("GET on dead reused Relay HTTP/2 conn failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != `{"relay":"ok"}` || dials.Load() != 2 {
			t.Fatalf("unexpected Relay GET recovery: body=%q dials=%d", string(body), dials.Load())
		}

		// Now blackhole the newly dialed Relay connection via a fresh proxy to test POST.
		relayProxy2 := startBlackholeTCPProxy(t, hostAddr)
		var dials2 atomic.Int32
		c2 := &Client{
			DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
				dials2.Add(1)
				return (&net.Dialer{}).DialContext(ctx, "tcp", relayProxy2.Addr())
			},
		}
		c2.SetLANAvailable(false)
		if _, err := c2.HostInfo(t.Context(), st, hostID); err != nil {
			t.Fatalf("warm Relay 2: %v", err)
		}
		relayProxy2.BlackholeExistingOnly()

		postCtx, postCancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer postCancel()
		if resp, err := c2.OpenPeer(postCtx, st, hostID, http.MethodPost, "/peer/v1/chats/c1/messages", []byte(`{"text":"hi"}`), nil); err == nil {
			_ = resp.Body.Close()
			t.Fatal("expected blackholed Relay POST to fail")
		}
		if postCount.Load() != 0 {
			t.Fatalf("Relay POST must not auto-retry, postCount=%d", postCount.Load())
		}
		// Immediate receipt check must open a fresh Relay connection instead of hanging on the zombie one.
		recCtx, recCancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer recCancel()
		resp2, err := c2.OpenPeer(recCtx, st, hostID, http.MethodGet, "/peer/v1/commands/cmd-2", nil, nil)
		if err != nil {
			t.Fatalf("Relay receipt check failed after POST eviction: %v", err)
		}
		body2, _ := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		if string(body2) != `{"id":"cmd-2","status":"committed"}` || dials2.Load() != 2 {
			t.Fatalf("unexpected Relay receipt recovery: body=%q dials=%d", string(body2), dials2.Load())
		}
	})
}

func TestLANHTTP2KeepaliveClosesIdleBlackholedConnection(t *testing.T) {
	oldSend := lanHTTP2SendPingTimeout
	oldPing := lanHTTP2PingTimeout
	lanHTTP2SendPingTimeout = 80 * time.Millisecond
	lanHTTP2PingTimeout = 80 * time.Millisecond
	t.Cleanup(func() {
		lanHTTP2SendPingTimeout = oldSend
		lanHTTP2PingTimeout = oldPing
	})

	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostAddr, stopHost := startHTTP2PinnedTestHost(t, hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{Identity: p.Identity{ID: hostID, PublicKey: hostPub}, Name: "Ping Mac", Online: true})
	}))
	defer stopHost()

	lanProxy := startBlackholeTCPProxy(t, hostAddr)
	c := &Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns unavailable")
		},
	}
	st := makeRelayDirectState(hostID, hostPub, hostPriv, lanProxy.Addr())
	if _, err := c.HostInfo(t.Context(), st, hostID); err != nil {
		t.Fatalf("initial HostInfo: %v", err)
	}
	// Verify second HostInfo reuses the pooled HTTP/2 connection (no new TCP dial).
	beforeAccepted := lanProxy.accepted.Load()
	if _, err := c.HostInfo(t.Context(), st, hostID); err != nil {
		t.Fatalf("warm reuse HostInfo: %v", err)
	}
	if lanProxy.accepted.Load() != beforeAccepted {
		t.Fatalf("expected second HostInfo to reuse pooled HTTP/2 conn, before=%d after=%d", beforeAccepted, lanProxy.accepted.Load())
	}

	// Blackhole the idle pooled LAN HTTP/2 connection and let HTTP/2 PING detect it.
	lanProxy.BlackholeExistingOnly()
	time.Sleep(350 * time.Millisecond)

	// Because HTTP/2 healthCheck already closed the dead ClientConn, the next
	// HostInfo must transparently dial a fresh connection without hitting ResponseHeaderTimeout.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	dev, err := c.HostInfo(ctx, st, hostID)
	if err != nil || dev.Name != "Ping Mac" {
		t.Fatalf("HostInfo after idle HTTP/2 ping cleanup failed: dev=%+v err=%v", dev, err)
	}
	if lanProxy.accepted.Load() <= beforeAccepted {
		t.Fatalf("expected HTTP/2 keepalive to retire dead idle conn and redial, before=%d after=%d", beforeAccepted, lanProxy.accepted.Load())
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("expected immediate redial after idle HTTP/2 ping closed dead conn, took %v", time.Since(start))
	}
}
