package multinode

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
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/lanclient"
	p "lever/internal/remoteproto"
)

type testBlackholeProxy struct {
	ln        net.Listener
	target    string
	blackhole atomic.Bool
	mu        sync.Mutex
	conns     []net.Conn
	stopCh    chan struct{}
	stopOnce  sync.Once
}

func startTestBlackholeProxy(t *testing.T, target string) *testBlackholeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	px := &testBlackholeProxy{
		ln:     ln,
		target: target,
		stopCh: make(chan struct{}),
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			px.track(c)
			go px.handle(c)
		}
	}()
	t.Cleanup(px.Close)
	return px
}

func (px *testBlackholeProxy) track(c net.Conn) {
	px.mu.Lock()
	select {
	case <-px.stopCh:
		px.mu.Unlock()
		_ = c.Close()
	default:
		px.conns = append(px.conns, c)
		px.mu.Unlock()
	}
}

func (px *testBlackholeProxy) handle(client net.Conn) {
	if px.blackhole.Load() {
		<-px.stopCh
		return
	}
	srv, err := net.DialTimeout("tcp", px.target, 2*time.Second)
	if err != nil {
		_ = client.Close()
		return
	}
	px.track(srv)
	pipe := func(dst, src net.Conn) {
		buf := make([]byte, 32*1024)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				if px.blackhole.Load() {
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
	go pipe(srv, client)
	pipe(client, srv)
}

func (px *testBlackholeProxy) Close() {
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

func startTestHTTP2NodeHost(t *testing.T, hostID string, hostPub ed25519.PublicKey, hostPriv ed25519.PrivateKey, extra http.HandlerFunc) (string, p.ClientState) {
	t.Helper()
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, _ := x509.CreateCertificate(rand.Reader, &leaf, &leaf, hostPub, hostPriv)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/host" {
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: p.Identity{ID: hostID, PublicKey: hostPub},
				SpaceID:  hostID,
				Name:     "MacBook Pro",
				Platform: "darwin",
				Role:     p.Workstation,
				Online:   true,
				Node: &p.NodeDescriptor{
					NodeID:                hostID,
					PublicKey:             hostPub,
					Name:                  "MacBook Pro",
					Platform:              "darwin",
					ProtocolVersion:       p.Version,
					MinCompatibleProtocol: p.Version,
					Features:              []string{p.FeaturePeer},
					AccessLevel:           p.AccessWorkspace,
					Online:                true,
				},
			})
			return
		}
		if extra != nil {
			extra(w, r)
			return
		}
		http.NotFound(w, r)
	})}
	go srv.Serve(tls.NewListener(ln, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"h2", "http/1.1"},
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	t.Cleanup(func() { _ = srv.Close() })

	hostIdent := p.Identity{ID: hostID, PublicKey: hostPub}
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       hostIdent,
		Policy:     1,
		Expires:    time.Now().Add(time.Hour).Unix(),
	}, hostPriv)
	st := p.ClientState{
		Direct:      true,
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
	return ln.Addr().String(), st
}

// TestNodeOpenSyncsRouteOnBlackholedLANFailoverToRelay verifies that when a
// pooled LAN HTTP/2 connection silently blackholes, Node.Open("GET") fails over
// inside lanclient to Blind Relay in the same call, updates Status().Route to
// "relay", and notifies route listeners.
func TestNodeOpenSyncsRouteOnBlackholedLANFailoverToRelay(t *testing.T) {
	t.Parallel()
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostAddr, st := startTestHTTP2NodeHost(t, hostID, hostPub, hostPriv, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/overview" {
			_, _ = io.WriteString(w, `{"ok":true}`)
			return
		}
		http.NotFound(w, r)
	})
	lanProxy := startTestBlackholeProxy(t, hostAddr)
	st.LANAddr = lanProxy.ln.Addr().String()

	var relayDials atomic.Int32
	lan := &lanclient.Client{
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
	n := New(Target{Info: p.Device{Identity: p.Identity{ID: hostID, PublicKey: hostPub}, SpaceID: hostID, Role: p.Workstation}, LAN: &st}, lan)
	var routeChanges atomic.Int32
	n.onRouteChanged = func() { routeChanges.Add(1) }

	n.Probe(t.Context())
	if got := n.Status(); !got.Online || got.Route != "lan" {
		t.Fatalf("expected initial LAN route, got %+v", got)
	}

	lanProxy.blackhole.Store(true)

	reqCtx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	resp, err := n.Open(reqCtx, http.MethodGet, "/overview", nil, nil)
	if err != nil {
		t.Fatalf("Node.Open GET failed on blackholed LAN: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != `{"ok":true}` || relayDials.Load() == 0 {
		t.Fatalf("unexpected failover result: body=%q relayDials=%d", string(body), relayDials.Load())
	}
	if got := n.Status(); got.Route != "relay" {
		t.Fatalf("expected Node status route to sync to relay, got %+v", got)
	}
	if routeChanges.Load() == 0 {
		t.Fatal("expected onRouteChanged callback on seamless LAN -> Relay failover")
	}
}

// TestNodeOpenPOSTEvictsBlackholedLANSoCommandReconcileRecovers verifies that a
// blackholed POST fails via lanclient's ResponseHeaderTimeout (without double
// posting), clears Node's stale LAN route, and lets the immediate GET /commands
// receipt reconciliation recover via Blind Relay.
func TestNodeOpenPOSTEvictsBlackholedLANSoCommandReconcileRecovers(t *testing.T) {
	t.Parallel()
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	var posts atomic.Int32
	hostAddr, st := startTestHTTP2NodeHost(t, hostID, hostPub, hostPriv, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/peer/v1/chats/c1/messages":
			posts.Add(1)
			_, _ = io.WriteString(w, `{"id":"cmd-9"}`)
		case "/peer/v1/commands/cmd-9":
			_, _ = io.WriteString(w, `{"id":"cmd-9","status":"committed"}`)
		default:
			http.NotFound(w, r)
		}
	})
	lanProxy := startTestBlackholeProxy(t, hostAddr)
	st.LANAddr = lanProxy.ln.Addr().String()

	var relayDials atomic.Int32
	lan := &lanclient.Client{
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
	n := New(Target{Info: p.Device{Identity: p.Identity{ID: hostID, PublicKey: hostPub}, SpaceID: hostID, Role: p.Workstation}, LAN: &st}, lan)
	n.Probe(t.Context())
	if got := n.Status(); !got.Online || got.Route != "lan" {
		t.Fatalf("expected initial LAN route, got %+v", got)
	}

	lanProxy.blackhole.Store(true)

	postCtx, postCancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer postCancel()
	if resp, err := n.Open(postCtx, http.MethodPost, "/chats/c1/messages", []byte(`{"text":"hi"}`), nil); err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected blackholed POST to fail")
	}
	if posts.Load() != 0 {
		t.Fatalf("blackholed POST must not auto-retry, posts=%d", posts.Load())
	}
	if got := n.Status(); got.Route != "" {
		t.Fatalf("expected Node to clear dead LAN route after blackholed POST, got %+v", got)
	}

	recCtx, recCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer recCancel()
	resp, err := n.Open(recCtx, http.MethodGet, "/commands/cmd-9", nil, nil)
	if err != nil {
		t.Fatalf("immediate GET /commands reconcile failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != `{"id":"cmd-9","status":"committed"}` || relayDials.Load() == 0 {
		t.Fatalf("unexpected reconcile result: body=%q relayDials=%d", string(body), relayDials.Load())
	}
}

// TestNodeOpenPreservesRouteOnTightCallerTimeout ensures a tight caller budget
// (such as cross-node search's 2.5s timeout on a slow FTS query) does not tear
// down a healthy route when the transport itself has not timed out.
func TestNodeOpenPreservesRouteOnTightCallerTimeout(t *testing.T) {
	t.Parallel()
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostAddr, st := startTestHTTP2NodeHost(t, hostID, hostPub, hostPriv, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/search/messages" {
			select {
			case <-time.After(300 * time.Millisecond):
				_, _ = io.WriteString(w, `[]`)
			case <-r.Context().Done():
			}
			return
		}
		http.NotFound(w, r)
	})
	st.LANAddr = hostAddr
	lan := &lanclient.Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns unavailable")
		},
	}
	n := New(Target{Info: p.Device{Identity: p.Identity{ID: hostID, PublicKey: hostPub}, SpaceID: hostID, Role: p.Workstation}, LAN: &st}, lan)
	n.Probe(t.Context())
	if got := n.Status(); !got.Online || got.Route != "lan" {
		t.Fatalf("expected initial LAN route, got %+v", got)
	}

	tightCtx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	if resp, err := n.Open(tightCtx, http.MethodGet, "/search/messages?q=test", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if got := n.Status(); got.Route != "lan" || !got.Online {
		t.Fatalf("tight caller timeout must not tear down healthy LAN route: %+v", got)
	}
	if addr := lan.ActiveRouteAddress(st, hostID); addr != hostAddr {
		t.Fatalf("tight caller timeout must not evict lanclient route: got %q want %q", addr, hostAddr)
	}
}

// Simulate a silent LAN failure while the foreground refresh has both a
// snapshot GET and a directory probe or another GET in flight.
func TestMobileDirectoryConcurrentLANFailover(t *testing.T) {
	for _, name := range []string{"headers", "body", "other-get", "failed-write"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			id := p.NewID()
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			started := make(chan struct{})
			release := make(chan struct{})
			defer close(release)
			var calls, chatCalls atomic.Int32
			addr, st := startTestHTTP2NodeHost(t, id, pub, priv, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/peer/v1/commands/cmd-1" {
					_, _ = io.WriteString(w, `{"status":"committed"}`)
					return
				}
				if r.URL.Path == "/peer/v1/chats/active" || r.URL.Path == "/peer/v1/chats/active/messages" {
					if chatCalls.Add(1) == 1 {
						// Reset only this HTTP/2 stream, leaving the first GET stuck.
						panic(http.ErrAbortHandler)
					}
					_, _ = io.WriteString(w, `{"chat":true}`)
					return
				}
				if r.URL.Path != "/peer/v1/overview" {
					http.NotFound(w, r)
					return
				}
				if calls.Add(1) == 1 {
					if name != "headers" {
						_, _ = io.WriteString(w, `{"old":`)
						w.(http.Flusher).Flush()
					}
					if name == "headers" {
						close(started)
					}
					select {
					case <-release:
					case <-r.Context().Done():
					}
					return
				}
				_, _ = io.WriteString(w, `{"fresh":true}`)
			})
			proxy := startTestBlackholeProxy(t, addr)
			st.LANAddr = proxy.ln.Addr().String()
			lan := &lanclient.Client{
				LANFastFallbackTimeout: 100 * time.Millisecond,
				DiscoverAddrs:          func(ctx context.Context, _ string) ([]string, error) { <-ctx.Done(); return nil, ctx.Err() },
				CanDialRelay:           func(host string) bool { return host == id },
				DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
				},
			}
			other := &Node{}
			siblingRead, stopSibling := other.startMobileRead(t.Context())
			defer stopSibling()
			d := MobileDirectory{nodes: map[string]*Node{"sibling": other}}
			n := d.EnsureRegistered(Accounts{ClientState: st}, lan, id)
			n.Probe(t.Context())
			if n.Status().Route != "lan" {
				t.Fatalf("initial route=%s", n.Status().Route)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
			defer cancel()
			if name != "headers" {
				ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: sync.OnceFunc(func() { close(started) })})
			}
			done := make(chan string, 1)
			start := time.Now()
			go func() {
				raw, _, _, err := d.Request(ctx, "", http.MethodGet, "/api/nodes/"+id+"/overview?progress=1", "")
				if err != nil {
					done <- err.Error()
					return
				}
				done <- string(raw)
			}()
			select {
			case <-started:
			case res := <-done:
				t.Fatalf("request not started: %s", res)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			// The first GET is now outstanding on the cached HTTP/2 connection.
			switch name {
			case "other-get":
				lan.SetLANAvailable(false)
				raw, _, _, err := d.Request(ctx, "", http.MethodGet, "/api/nodes/"+id+"/chats/active", "")
				if err != nil || string(raw) != `{"chat":true}` || chatCalls.Load() != 2 {
					t.Fatalf("fallback GET body=%s calls=%d err=%v", raw, chatCalls.Load(), err)
				}
			case "failed-write":
				lan.SetLANAvailable(false)
				_, _, _, err := d.Request(ctx, "", http.MethodPost, "/api/nodes/"+id+"/chats/active/messages", `{"text":"hello"}`)
				if err == nil || chatCalls.Load() != 1 || n.Status().Route != "" {
					t.Fatalf("ambiguous write calls=%d route=%q err=%v", chatCalls.Load(), n.Status().Route, err)
				}
				receipt, _, _, err := d.Request(ctx, "", http.MethodGet, "/api/nodes/"+id+"/commands/cmd-1", "")
				if err != nil || string(receipt) != `{"status":"committed"}` || chatCalls.Load() != 1 {
					t.Fatalf("receipt=%s err=%v writes=%d", receipt, err, chatCalls.Load())
				}
			default:
				proxy.blackhole.Store(true)
				n.Probe(ctx)
			}
			if n.Status().Route != "relay" {
				t.Fatalf("no fallback to relay: %+v", n.Status())
			}
			ready := time.Since(start)
			select {
			case got := <-done:
				if got != `{"fresh":true}` || calls.Load() != 2 {
					t.Fatalf("unexpected response: %s, calls=%d", got, calls.Load())
				}
				t.Logf("relay ready in %v, read recovered in %v", ready, time.Since(start))
			case <-time.After(2 * time.Second):
				t.Fatal("still waiting for the obsolete connection")
			}
			if siblingRead.Err() != nil {
				t.Fatal("failover interrupted an unrelated host")
			}
			d.NetworkChanged()
			if siblingRead.Err() == nil {
				t.Fatal("network change did not interrupt the sibling")
			}
		})
	}
}
