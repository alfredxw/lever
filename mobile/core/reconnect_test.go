package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/multinode"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
)

func startTestDirectHost(t *testing.T, hostID, name string, priv ed25519.PrivateKey) (string, func()) {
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
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	l, err := net.Listen("tcp", "127.0.0.1:0")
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
	go srv.Serve(tls.NewListener(l, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}))
	return l.Addr().String(), func() { _ = srv.Close() }
}

func TestNativeDirectPeerReconnectEndpoints(t *testing.T) {
	c := newCore()
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()

	oldAddr := "192.0.2.10:4779"
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    time.Now().Unix() - 1,
	}, hostPriv)

	acc := multinode.Accounts{
		ClientState: p.ClientState{
			Direct:       true,
			LANAddr:      oldAddr,
			LANAddrs:     []string{oldAddr},
			DirectGrant:  grant,
			HostName:     "Old Mac",
			HostPlatform: "darwin",
			Key:          ctrlPriv,
			Membership: p.Membership{
				Hub:      p.Identity{ID: hostID, PublicKey: hostPub},
				SpaceID:  hostID,
				UserID:   "local",
				DeviceID: ctrlID,
				Role:     p.Controller,
			},
		},
	}
	rawAcc, _ := json.Marshal(acc)
	if err := c.secretSet(accountKey, rawAcc); err != nil {
		t.Fatal(err)
	}

	// GET /native/direct-peers lists remembered addresses.
	listRaw, _, err := c.request(0, "GET", "/native/direct-peers", "")
	if err != nil {
		t.Fatalf("GET /native/direct-peers failed: %v", err)
	}
	var peers []directPeerSummary
	if err := json.Unmarshal(listRaw, &peers); err != nil || len(peers) != 1 || peers[0].LANAddr != oldAddr {
		t.Fatalf("unexpected direct peers list: %s (err=%v)", listRaw, err)
	}

	liveAddr, closeLive := startTestDirectHost(t, hostID, "MacBook Pro", hostPriv)
	defer closeLive()

	// Wrong-device address link must fail with mismatch message.
	wrongLink := p.DirectAddrLink(liveAddr, p.NewID(), "Other Mac")
	if _, _, err := c.request(0, "POST", "/native/direct-peers/"+hostID+"/reconnect", `{"address":`+mustJSON(wrongLink)+`}`); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("expected mismatch error for foreign device QR, got %v", err)
	}

	// Reconnecting by direct IP:Port updates LANAddr while preserving oldAddr in LRU history.
	recRaw, _, err := c.request(0, "POST", "/native/direct-peers/"+hostID+"/reconnect", `{"address":`+mustJSON(liveAddr)+`}`)
	if err != nil {
		t.Fatalf("POST reconnect failed: %v", err)
	}
	var rec struct {
		NodeID   string   `json:"nodeId"`
		LANAddr  string   `json:"lanAddr"`
		LANAddrs []string `json:"lanAddrs"`
		Device   p.Device `json:"device"`
	}
	if err := json.Unmarshal(recRaw, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.NodeID != hostID || rec.LANAddr != liveAddr || rec.Device.Name != "MacBook Pro" {
		t.Fatalf("unexpected reconnect response: %+v", rec)
	}
	if len(rec.LANAddrs) != 2 || rec.LANAddrs[0] != liveAddr || rec.LANAddrs[1] != oldAddr {
		t.Fatalf("expected LRU history [%q, %q], got %v", liveAddr, oldAddr, rec.LANAddrs)
	}

	// Reconnecting via leverdevice://addr link also works cleanly.
	addrLink := p.DirectAddrLink(liveAddr, hostID, "MacBook Pro")
	if _, _, err := c.request(0, "POST", "/native/direct-peers/reconnect-link", `{"link":`+mustJSON(addrLink)+`}`); err != nil {
		t.Fatalf("POST reconnect-link failed: %v", err)
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestReconcileRealtimeRoutesDualPairedFailover(t *testing.T) {
	c := newCore()
	hostID := "node-dual"
	_, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, lanPriv, _ := ed25519.GenerateKey(rand.Reader)

	mr := newMobileRealtime(c, p.ClientState{
		Origin:     "https://hub.invalid",
		Key:        hubPriv,
		Membership: p.Membership{SpaceID: "space-1", DeviceID: "phone-1", Token: strings.Repeat("a", 43)},
	})
	dr := newDirectPeerRealtime(c, p.ClientState{
		Direct:     true,
		Key:        lanPriv,
		Membership: p.Membership{Hub: p.Identity{ID: hostID}, SpaceID: hostID, DeviceID: "phone-1"},
	}, hostID)
	c.mu.Lock()
	c.hubRealtime = mr
	c.directRTs = map[string]*directPeerRealtime{hostID: dr}
	c.lastHubDevices = []p.Device{{Identity: p.Identity{ID: hostID}, Role: p.Workstation}}
	c.mu.Unlock()

	// 1. Off-LAN (directPeerRealtime disconnected): both overview and active chat route via Hub.
	c.watchChat(hostID, "chat-1", "", false)
	if mr.chatKey != hostID+"\x00chat-1" {
		t.Fatalf("expected active chat on Hub when LAN disconnected, got %q", mr.chatKey)
	}
	if dr.chatID != "" || dr.overviewActive {
		t.Fatalf("expected direct peer inactive off-LAN, got chatID=%q overviewActive=%v", dr.chatID, dr.overviewActive)
	}
	if len(mr.nodeSubs[hostID]) == 0 {
		t.Fatal("expected Hub overview subscription active off-LAN")
	}

	// 2. Back on Wi-Fi (directPeerRealtime connected): active chat and overview move exclusively to LAN.
	dr.connected.Store(true)
	c.reconcileRealtimeRoutes()
	if dr.chatID != "chat-1" || !dr.overviewActive {
		t.Fatalf("expected direct peer active on LAN, got chatID=%q overviewActive=%v", dr.chatID, dr.overviewActive)
	}
	if mr.chatKey != "" || len(mr.nodeSubs[hostID]) != 0 {
		t.Fatalf("expected Hub subscription dropped on LAN to avoid duplicates, got chatKey=%q nodeSubs=%d", mr.chatKey, len(mr.nodeSubs[hostID]))
	}

	// 3. Drop Wi-Fi back to cellular: active chat immediately fails back to Hub.
	dr.connected.Store(false)
	c.reconcileRealtimeRoutes()
	if mr.chatKey != hostID+"\x00chat-1" || len(mr.nodeSubs[hostID]) == 0 {
		t.Fatalf("expected immediate failover back to Hub, got chatKey=%q nodeSubs=%d", mr.chatKey, len(mr.nodeSubs[hostID]))
	}
	if dr.chatID != "" || dr.overviewActive {
		t.Fatalf("expected direct peer deactivated after failover, got chatID=%q overviewActive=%v", dr.chatID, dr.overviewActive)
	}
}

func TestColdStartHubPeerGETAndLocalePushSync(t *testing.T) {
	c := newCore()
	hostID := p.NewID()
	directOnlyID := p.NewID()
	hubPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	spaceID := "space-cold"

	var overviewHits atomic.Int32
	var pushPatchHits atomic.Int32
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/spaces/"+spaceID+"/nodes/"+hostID+"/overview":
			overviewHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"agents":[],"chats":[],"sessions":[]}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/spaces/"+spaceID+"/push":
			pushPatchHits.Add(1)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubSrv.Close()

	acc := multinode.Accounts{
		ClientState: p.ClientState{
			Origin: hubSrv.URL,
			Key:    ctrlPriv,
			Membership: p.Membership{
				Hub:      p.Identity{ID: "hub-cold", PublicKey: hubPub},
				SpaceID:  spaceID,
				UserID:   "user-1",
				DeviceID: ctrlID,
				Role:     p.Controller,
				Token:    strings.Repeat("b", 43),
			},
		},
		Peers: []p.ClientState{
			{
				Direct: true,
				Key:    ctrlPriv,
				Membership: p.Membership{
					Hub:      p.Identity{ID: directOnlyID},
					SpaceID:  directOnlyID,
					UserID:   "local",
					DeviceID: ctrlID,
					Role:     p.Controller,
				},
			},
		},
	}
	rawAcc, _ := json.Marshal(acc)
	if err := c.secretSet(accountKey, rawAcc); err != nil {
		t.Fatal(err)
	}

	// 1. Cold-start /native/locale initialization (prev == "") must not spam PATCH /push.
	if _, _, err := c.request(0, "POST", "/native/locale", `{"locale":"zh-Hans"}`); err != nil {
		t.Fatalf("cold-start /native/locale failed: %v", err)
	}
	time.Sleep(40 * time.Millisecond)
	if pushPatchHits.Load() != 0 {
		t.Fatalf("expected 0 PATCH /push calls on cold-start locale init, got %d", pushPatchHits.Load())
	}

	// Runtime locale change must sync push locale to Hub.
	if _, _, err := c.request(0, "POST", "/native/locale", `{"locale":"en-US"}`); err != nil {
		t.Fatalf("runtime /native/locale failed: %v", err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for pushPatchHits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if pushPatchHits.Load() != 1 {
		t.Fatalf("expected 1 PATCH /push call on runtime locale change, got %d", pushPatchHits.Load())
	}

	// 2. Cold-start GET /nodes/{hubHost}/overview before /devices succeeds directly via Hub in 1 RTT.
	raw, _, err := c.request(0, "GET", "/api/spaces/"+spaceID+"/nodes/"+hostID+"/overview?progress=1", "")
	if err != nil {
		t.Fatalf("expected cold-start Hub peer GET to succeed before /devices, got %v", err)
	}
	if overviewHits.Load() != 1 || !strings.Contains(string(raw), `"agents"`) {
		t.Fatalf("unexpected cold-start overview response: hits=%d raw=%s", overviewHits.Load(), raw)
	}

	// 3. Cold-start 404 from Hub maps to "unknown device" so iOS won't wipe cache prematurely.
	_, _, err = c.request(0, "GET", "/api/spaces/"+spaceID+"/nodes/missing-node/overview", "")
	var he *p.HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusNotFound || he.Message != "unknown device" {
		t.Fatalf("expected 404 unknown device for cold-start missing node, got %v", err)
	}

	// 4. Cold-start direct-only peer does not hit Hub.
	_, _, err = c.request(0, "GET", "/api/spaces/"+spaceID+"/nodes/"+directOnlyID+"/overview", "")
	if !errors.As(err, &he) || he.Status != http.StatusNotFound || he.Message != "unknown device" {
		t.Fatalf("expected 404 unknown device for unrefreshed direct-only peer, got %v", err)
	}

	// 5. Cold-start writes never bypass MobileDirectory.
	_, _, err = c.request(0, "POST", "/api/spaces/"+spaceID+"/nodes/"+hostID+"/messages", `{}`)
	if !errors.As(err, &he) || he.Status != http.StatusNotFound || he.Message != "unknown device" {
		t.Fatalf("expected cold-start POST to require refreshed directory, got %v", err)
	}
}

func TestHubOnlyPeerUpgradesRealtimeToLANAndFailsBackToHub(t *testing.T) {
	c := newCore()
	hostID := p.NewID()
	hubID := p.NewID()
	spaceID := p.NewID()
	ctrlID := p.NewID()

	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hubPub, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)

	broker, err := realtime.New(realtime.Config{
		CheckOrigin: func(*http.Request) bool { return true },
		AuthenticateToken: func(_ context.Context, rawToken string) (string, error) {
			tok, err := realtime.ParseLANToken(rawToken)
			if err != nil {
				return "", err
			}
			g, err := p.ParseGrant(tok.Grant)
			if err != nil || !g.Authentic(p.Identity{ID: hubID, PublicKey: hubPub}, hostID, spaceID) {
				return "", errors.New("invalid hub LAN grant")
			}
			if !tok.Verify(g.Grant.Controller.PublicKey, time.Now()) {
				return "", errors.New("invalid token signature")
			}
			return g.Grant.Controller.ID, nil
		},
		Authorize: func(_ context.Context, _, channel string) bool {
			return strings.HasPrefix(channel, "node:"+hostID+":")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = broker.Close(ctx)
		cancel()
	}()

	var lanOnline atomic.Bool
	lanOnline.Store(true)
	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, _ := x509.CreateCertificate(rand.Reader, &leaf, &leaf, hostPub, hostPriv)
	tlsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lanAddr := tlsLn.Addr().String()
	lanSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !lanOnline.Load() {
			http.Error(w, "lan disabled", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/peer/v1/realtime" {
			if r.URL.Query().Get("hub") != hubID || r.URL.Query().Get("space") != spaceID {
				http.Error(w, "wrong scope", http.StatusBadRequest)
				return
			}
			broker.ServeClient(w, r, "")
			return
		}
		if r.URL.Path == "/host" {
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: p.Identity{ID: hostID, PublicKey: hostPub},
				SpaceID:  spaceID,
				Name:     "Windows Workstation",
				Platform: "windows",
				Role:     p.Workstation,
				Online:   true,
				Node: &p.NodeDescriptor{
					NodeID:                hostID,
					PublicKey:             hostPub,
					Name:                  "Windows Workstation",
					Platform:              "windows",
					ProtocolVersion:       p.Version,
					MinCompatibleProtocol: p.Version,
					Features:              []string{p.FeaturePeer, p.FeatureHealth},
					AccessLevel:           p.AccessWorkspace,
					Online:                true,
				},
			})
			return
		}
		http.NotFound(w, r)
	})}
	go lanSrv.Serve(tls.NewListener(tlsLn, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer lanSrv.Close()

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/spaces/" + spaceID + "/devices":
			grant := p.IssueGrant(p.Grant{
				HubID:      hubID,
				SpaceID:    spaceID,
				UserID:     "u1",
				Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
				Host:       p.Identity{ID: hostID, PublicKey: hostPub},
				Policy:     1,
				Expires:    time.Now().Add(4 * time.Minute).Unix(),
			}, hubPriv)
			var addrs []string
			if lanOnline.Load() {
				addrs = []string{lanAddr}
			}
			entry := struct {
				p.Device
				LANProof string `json:"lanProof"`
			}{
				Device: p.Device{
					Identity: p.Identity{ID: hostID, PublicKey: hostPub},
					SpaceID:  spaceID,
					Name:     "Windows Workstation",
					Platform: "windows",
					Role:     p.Workstation,
					Online:   true,
					Node: &p.NodeDescriptor{
						NodeID:                hostID,
						PublicKey:             hostPub,
						Name:                  "Windows Workstation",
						Platform:              "windows",
						ProtocolVersion:       p.Version,
						MinCompatibleProtocol: p.Version,
						Features:              []string{p.FeaturePeer, p.FeatureHealth},
						AccessLevel:           p.AccessWorkspace,
						Online:                true,
						LANAddrs:              addrs,
					},
				},
				LANProof: grant,
			}
			_ = json.NewEncoder(w).Encode([]any{entry})
		case "/api/spaces/" + spaceID + "/nodes/" + hostID + "/health":
			_, _ = w.Write([]byte("true"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubSrv.Close()

	// Hub-only pairing (NO direct peer entry in Accounts.Peers).
	acc := multinode.Accounts{
		ClientState: p.ClientState{
			Origin: hubSrv.URL,
			Key:    ctrlPriv,
			Membership: p.Membership{
				Hub:      p.Identity{ID: hubID, PublicKey: hubPub},
				SpaceID:  spaceID,
				UserID:   "u1",
				DeviceID: ctrlID,
				Role:     p.Controller,
				Token:    strings.Repeat("c", 43),
			},
		},
	}
	rawAcc, _ := json.Marshal(acc)
	if err := c.secretSet(accountKey, rawAcc); err != nil {
		t.Fatal(err)
	}
	c.lan.DiscoverAddrs = func(_ context.Context, _ string) ([]string, error) {
		return nil, errors.New("mdns disabled")
	}

	if err := c.watch(true, 1); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.watch(false, 2) }()
	c.watchChat(hostID, "chat-lan-1", "", false)

	// 1. GET /devices probes LAN via Hub-provided LANAddrs + LANProof and returns route="lan".
	rawDevs, _, err := c.request(0, "GET", "/api/spaces/"+spaceID+"/devices", "")
	if err != nil {
		t.Fatalf("GET /devices failed: %v", err)
	}
	var devs []p.Device
	if err := json.Unmarshal(rawDevs, &devs); err != nil || len(devs) != 1 || devs[0].Route != "lan" || devs[0].RTT <= 0 {
		t.Fatalf("expected Hub-only device to resolve via LAN with RTT, got %s (err=%v)", rawDevs, err)
	}

	// 2. Hub-scoped directPeerRealtime automatically connects over LAN and takes over chat + overview.
	deadline := time.Now().Add(4 * time.Second)
	for {
		c.mu.Lock()
		dr := c.directRTs[hostID]
		mr := c.hubRealtime
		c.mu.Unlock()
		if dr != nil && dr.hubScoped && dr.IsConnected() {
			dr.mu.Lock()
			drChat, drOverview := dr.chatID, dr.overviewActive
			dr.mu.Unlock()
			mr.mu.Lock()
			mrChat := mr.chatKey
			mrSubs := len(mr.nodeSubs[hostID])
			mr.mu.Unlock()
			if drChat == "chat-lan-1" && drOverview && mrChat == "" && mrSubs == 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for Hub-only peer to upgrade realtime WebSocket to LAN")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 3. LAN goes away -> next /devices falls back to Hub, tearing down Hub-scoped LAN realtime and restoring Hub subs.
	lanOnline.Store(false)
	rawDevs, _, err = c.request(0, "GET", "/api/spaces/"+spaceID+"/devices", "")
	if err != nil {
		t.Fatalf("second GET /devices failed: %v", err)
	}
	devs = nil
	if err := json.Unmarshal(rawDevs, &devs); err != nil || len(devs) != 1 || devs[0].Route != "hub" {
		t.Fatalf("expected fallback to route=hub, got %s (err=%v)", rawDevs, err)
	}
	c.mu.Lock()
	drAfter := c.directRTs[hostID]
	mr := c.hubRealtime
	c.mu.Unlock()
	if drAfter != nil {
		t.Fatalf("expected Hub-scoped LAN realtime to be torn down on Hub fallback")
	}
	mr.mu.Lock()
	mrChat := mr.chatKey
	mrSubs := len(mr.nodeSubs[hostID])
	mr.mu.Unlock()
	if mrChat != hostID+"\x00chat-lan-1" || mrSubs == 0 {
		t.Fatalf("expected Hub realtime to resume chat & overview subscriptions, got chatKey=%q nodeSubs=%d", mrChat, mrSubs)
	}
}

func TestHubDirectoryTimeoutFallsBackToCachedLANAndReconcilesRealtime(t *testing.T) {
	c := newCore()
	c.hubDirectoryTimeout = 150 * time.Millisecond

	hostID := p.NewID()
	hubID := p.NewID()
	spaceID := p.NewID()
	ctrlID := p.NewID()

	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hubPub, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)

	broker, err := realtime.New(realtime.Config{
		CheckOrigin: func(*http.Request) bool { return true },
		AuthenticateToken: func(_ context.Context, rawToken string) (string, error) {
			tok, err := realtime.ParseLANToken(rawToken)
			if err != nil {
				return "", err
			}
			g, err := p.ParseGrant(tok.Grant)
			if err != nil || !g.Authentic(p.Identity{ID: hubID, PublicKey: hubPub}, hostID, spaceID) {
				return "", errors.New("invalid grant")
			}
			if !tok.Verify(g.Grant.Controller.PublicKey, time.Now()) {
				return "", errors.New("invalid sig")
			}
			return g.Grant.Controller.ID, nil
		},
		Authorize: func(_ context.Context, _, channel string) bool {
			return strings.HasPrefix(channel, "node:"+hostID+":")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = broker.Close(ctx)
		cancel()
	}()

	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, _ := x509.CreateCertificate(rand.Reader, &leaf, &leaf, hostPub, hostPriv)
	tlsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lanAddr := tlsLn.Addr().String()
	lanSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/realtime" {
			broker.ServeClient(w, r, "")
			return
		}
		if r.URL.Path == "/host" {
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: p.Identity{ID: hostID, PublicKey: hostPub},
				SpaceID:  spaceID,
				Name:     "Office Mac",
				Platform: "darwin",
				Role:     p.Workstation,
				Online:   true,
				Node: &p.NodeDescriptor{
					NodeID:                hostID,
					PublicKey:             hostPub,
					Name:                  "Office Mac",
					Platform:              "darwin",
					ProtocolVersion:       p.Version,
					MinCompatibleProtocol: p.Version,
					Features:              []string{p.FeaturePeer, p.FeatureHealth},
					AccessLevel:           p.AccessWorkspace,
					Online:                true,
				},
			})
			return
		}
		http.NotFound(w, r)
	})}
	go lanSrv.Serve(tls.NewListener(tlsLn, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer lanSrv.Close()

	var stallHub atomic.Bool
	testDone := make(chan struct{})
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if stallHub.Load() {
			select {
			case <-r.Context().Done():
			case <-testDone:
			}
			return
		}
		switch r.URL.Path {
		case "/api/spaces/" + spaceID + "/devices":
			grant := p.IssueGrant(p.Grant{
				HubID:      hubID,
				SpaceID:    spaceID,
				UserID:     "u1",
				Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
				Host:       p.Identity{ID: hostID, PublicKey: hostPub},
				Policy:     1,
				Expires:    time.Now().Add(4 * time.Minute).Unix(),
			}, hubPriv)
			entry := struct {
				p.Device
				LANProof string `json:"lanProof"`
			}{
				Device: p.Device{
					Identity: p.Identity{ID: hostID, PublicKey: hostPub},
					SpaceID:  spaceID,
					Name:     "Office Mac",
					Platform: "darwin",
					Role:     p.Workstation,
					Online:   true,
					Node: &p.NodeDescriptor{
						NodeID:                hostID,
						PublicKey:             hostPub,
						Name:                  "Office Mac",
						Platform:              "darwin",
						ProtocolVersion:       p.Version,
						MinCompatibleProtocol: p.Version,
						Features:              []string{p.FeaturePeer, p.FeatureHealth},
						AccessLevel:           p.AccessWorkspace,
						Online:                true,
						LANAddrs:              []string{lanAddr},
					},
				},
				LANProof: grant,
			}
			_ = json.NewEncoder(w).Encode([]any{entry})
		case "/api/spaces/" + spaceID + "/nodes/" + hostID + "/health":
			_, _ = w.Write([]byte("true"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer func() {
		select {
		case <-testDone:
		default:
			close(testDone)
		}
		hubSrv.CloseClientConnections()
		hubSrv.Close()
	}()

	acc := multinode.Accounts{
		ClientState: p.ClientState{
			Origin: hubSrv.URL,
			Key:    ctrlPriv,
			Membership: p.Membership{
				Hub:      p.Identity{ID: hubID, PublicKey: hubPub},
				SpaceID:  spaceID,
				UserID:   "u1",
				DeviceID: ctrlID,
				Role:     p.Controller,
				Token:    strings.Repeat("d", 43),
			},
		},
	}
	rawAcc, _ := json.Marshal(acc)
	if err := c.secretSet(accountKey, rawAcc); err != nil {
		t.Fatal(err)
	}
	c.lan.DiscoverAddrs = func(_ context.Context, _ string) ([]string, error) {
		return nil, errors.New("mdns blocked")
	}

	// 1. Initial GET /devices seeds lastHubDevices, LANProof, and LANAddrs.
	if _, _, err := c.request(0, "GET", "/api/spaces/"+spaceID+"/devices", ""); err != nil {
		t.Fatalf("initial GET /devices failed: %v", err)
	}

	// Simulate starting watch while Hub is stalling (e.g. foreground resume during Hub outage).
	stallHub.Store(true)
	if err := c.watch(true, 1); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.watch(false, 2) }()
	defer func() {
		select {
		case <-testDone:
		default:
			close(testDone)
		}
		hubSrv.CloseClientConnections()
	}()

	// 2. Second GET /devices must time out Hub quickly (bounded by hubDirectoryTimeout),
	// fall back to cachedHub + LAN probe, and reconcile Hub-scoped LAN realtime.
	start := time.Now()
	rawDevs, source, err := c.request(0, "GET", "/api/spaces/"+spaceID+"/devices", "")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("fallback GET /devices failed: %v", err)
	}
	if source != "cache" {
		t.Fatalf("expected source=cache on Hub fallback, got %q", source)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Hub /devices fallback took too long (%v)", elapsed)
	}
	var devs []p.Device
	if err := json.Unmarshal(rawDevs, &devs); err != nil || len(devs) != 1 || !devs[0].Online || devs[0].Route != "lan" {
		t.Fatalf("expected online lan route from cachedHub fallback, got %s (err=%v)", rawDevs, err)
	}

	deadline := time.Now().Add(4 * time.Second)
	for {
		c.mu.Lock()
		dr := c.directRTs[hostID]
		c.mu.Unlock()
		if dr != nil && dr.hubScoped && dr.IsConnected() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected Hub-scoped LAN realtime to be reconciled after cachedHub LAN fallback")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestPushProbeErrorsAndTokenRegistrationEOF(t *testing.T) {
	c := newCore()
	hubPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	spaceID := "space-push-eof"

	var (
		mode     atomic.Int32 // 0=drop all, 1=available:false, 2=drop first PUT then 200, 3=503
		putCalls atomic.Int32
	)
	dropConn := func(w http.ResponseWriter) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("httptest server does not support hijacking")
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Fatalf("hijack failed: %v", err)
		}
		_ = conn.Close()
	}
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/spaces/"+spaceID+"/push" {
			http.NotFound(w, r)
			return
		}
		switch mode.Load() {
		case 0:
			dropConn(w)
		case 1:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"available":false,"enabled":false}`))
		case 2:
			if r.Method == http.MethodPut && putCalls.Add(1) == 1 {
				dropConn(w)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"available":true,"enabled":true}`))
		case 3:
			http.Error(w, "push not configured", http.StatusServiceUnavailable)
		}
	}))
	defer hubSrv.Close()

	acc := multinode.Accounts{
		ClientState: p.ClientState{
			Origin: hubSrv.URL,
			Key:    ctrlPriv,
			Membership: p.Membership{
				Hub:      p.Identity{ID: "hub-push", PublicKey: hubPub},
				SpaceID:  spaceID,
				UserID:   "user-1",
				DeviceID: ctrlID,
				Role:     p.Controller,
				Token:    strings.Repeat("c", 43),
			},
		},
	}
	rawAcc, _ := json.Marshal(acc)
	if err := c.secretSet(accountKey, rawAcc); err != nil {
		t.Fatal(err)
	}

	// 1. When Hub drops all connections, GET /native/push and /native/push/targets
	// must return errors instead of clobbering UI state with available:false.
	mode.Store(0)
	if _, _, err := c.request(0, http.MethodGet, "/native/push/targets", ""); err == nil {
		t.Fatal("expected GET /native/push/targets to return error when Hub is unreachable")
	}
	if _, _, err := c.request(0, http.MethodGet, "/native/push", ""); err == nil {
		t.Fatal("expected GET /native/push to return error when Hub is unreachable")
	}

	// 2. When Hub explicitly reports available:false with HTTP 200, probes succeed.
	mode.Store(1)
	rawTargets, _, err := c.request(0, http.MethodGet, "/native/push/targets", "")
	if err != nil {
		t.Fatalf("expected GET /native/push/targets 200 to succeed, got %v", err)
	}
	if strings.Contains(string(rawTargets), `"hub":true`) {
		t.Fatalf("expected hub:false when Hub reports unavailable, got %s", rawTargets)
	}
	rawSettings, _, err := c.request(0, http.MethodGet, "/native/push", "")
	if err != nil {
		t.Fatalf("expected GET /native/push 200 to succeed, got %v", err)
	}
	var gotSettings p.PushSettings
	if err := json.Unmarshal(rawSettings, &gotSettings); err != nil || gotSettings.Available {
		t.Fatalf("expected available:false settings, got %s (err=%v)", rawSettings, err)
	}

	// 3. Initial registration failure must not mark push token as enabled locally,
	// while still persisting the 32-byte seal key.
	mode.Store(3)
	if err := c.registerPushToken(strings.Repeat("ab", 32), "production"); err == nil {
		t.Fatal("expected registerPushToken to fail on 503")
	}
	pref := c.pushPreference()
	if pref.Token != "" {
		t.Fatalf("expected local token to remain empty after failed registration, got %q", pref.Token)
	}
	if len(pref.Key) != 32 || pref.DeviceID != ctrlID {
		t.Fatalf("expected 32-byte seal key prepared for device %q, got len=%d dev=%q", ctrlID, len(pref.Key), pref.DeviceID)
	}

	// 4. First PUT hitting EOF retries automatically on a fresh connection and saves token.
	mode.Store(2)
	tokenHex := strings.Repeat("cd", 32)
	if err := c.registerPushToken(tokenHex, "production"); err != nil {
		t.Fatalf("expected registerPushToken to recover from initial EOF, got %v", err)
	}
	if putCalls.Load() != 2 {
		t.Fatalf("expected 2 PUT attempts (initial EOF + retry), got %d", putCalls.Load())
	}
	pref = c.pushPreference()
	if pref.Token != tokenHex {
		t.Fatalf("expected persisted token %q after successful registration, got %q", tokenHex, pref.Token)
	}
}

func TestHubDevicesEOFRetryAndOfflineRequestRecovery(t *testing.T) {
	c := newCore()
	c.hubDirectoryTimeout = 150 * time.Millisecond
	c.lan.SetLANAvailable(false)

	hostID := p.NewID()
	hubID := p.NewID()
	spaceID := p.NewID()
	ctrlID := p.NewID()
	hostPub, _, _ := ed25519.GenerateKey(rand.Reader)
	hubPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)

	var (
		devCalls   atomic.Int32
		stallDevs  atomic.Bool
		healthHits atomic.Int32
	)
	testDone := make(chan struct{})
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/spaces/" + spaceID + "/devices":
			call := devCalls.Add(1)
			if call == 1 {
				// Simulate a stale pooled connection returning EOF on foreground resume.
				hj, ok := w.(http.Hijacker)
				if !ok {
					t.Error("httptest server does not support hijacking")
					return
				}
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
				}
				return
			}
			if stallDevs.Load() {
				select {
				case <-r.Context().Done():
				case <-testDone:
				}
				return
			}
			entry := struct {
				p.Device
			}{
				Device: p.Device{
					Identity: p.Identity{ID: hostID, PublicKey: hostPub},
					SpaceID:  spaceID,
					Name:     "MacBook",
					Platform: "darwin",
					Role:     p.Workstation,
					Online:   true,
					Node: &p.NodeDescriptor{
						NodeID:                hostID,
						PublicKey:             hostPub,
						Name:                  "MacBook",
						Platform:              "darwin",
						ProtocolVersion:       p.Version,
						MinCompatibleProtocol: p.Version,
						Features:              []string{p.FeaturePeer, p.FeatureHealth},
						AccessLevel:           p.AccessWorkspace,
						Online:                true,
					},
				},
			}
			_ = json.NewEncoder(w).Encode([]any{entry})
		case "/api/spaces/" + spaceID + "/nodes/" + hostID + "/health":
			healthHits.Add(1)
			_, _ = w.Write([]byte("true"))
		case "/api/spaces/" + spaceID + "/nodes/" + hostID + "/overview":
			_, _ = w.Write([]byte(`{"agents":[],"chats":[],"sessions":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer func() {
		close(testDone)
		hubSrv.CloseClientConnections()
		hubSrv.Close()
	}()

	acc := multinode.Accounts{
		ClientState: p.ClientState{
			Origin: hubSrv.URL,
			Key:    ctrlPriv,
			Membership: p.Membership{
				Hub:      p.Identity{ID: hubID, PublicKey: hubPub},
				SpaceID:  spaceID,
				UserID:   "u1",
				DeviceID: ctrlID,
				Role:     p.Controller,
				Token:    strings.Repeat("e", 43),
			},
		},
	}
	rawAcc, _ := json.Marshal(acc)
	if err := c.secretSet(accountKey, rawAcc); err != nil {
		t.Fatal(err)
	}

	// 1. First GET /devices hits EOF on stale connection, retries automatically, and succeeds.
	rawDevs, source, err := c.request(0, "GET", "/api/spaces/"+spaceID+"/devices", "")
	if err != nil {
		t.Fatalf("GET /devices should recover from transient EOF: %v", err)
	}
	if source != "" {
		t.Fatalf("expected live source after EOF retry, got %q", source)
	}
	if devCalls.Load() != 2 {
		t.Fatalf("expected 2 /devices calls (EOF + retry), got %d", devCalls.Load())
	}
	var devs []p.Device
	if err := json.Unmarshal(rawDevs, &devs); err != nil || len(devs) != 1 || !devs[0].Online || devs[0].Route != "hub" {
		t.Fatalf("expected online hub device, got %s (err=%v)", rawDevs, err)
	}

	// 2. Next GET /devices times out off-LAN, clearing the active route.
	stallDevs.Store(true)
	rawDevs, source, err = c.request(0, "GET", "/api/spaces/"+spaceID+"/devices", "")
	if err != nil || source != "cache" {
		t.Fatalf("expected cached fallback on /devices timeout, got source=%q err=%v", source, err)
	}
	devs = nil
	if err := json.Unmarshal(rawDevs, &devs); err != nil || len(devs) != 1 || devs[0].Route != "" {
		t.Fatalf("expected cleared route after off-LAN timeout, got %s (err=%v)", rawDevs, err)
	}
	if got := c.directory.Route(hostID); got != "" {
		t.Fatalf("expected empty directory route after off-LAN timeout, got %q", got)
	}

	// 3. Even before another GET /devices runs, a live node request must reprobe Hub /health
	// and succeed immediately instead of returning HTTP 503 target device is offline.
	stallDevs.Store(false)
	beforeHealth := healthHits.Load()
	rawOverview, _, err := c.request(0, "GET", "/api/spaces/"+spaceID+"/nodes/"+hostID+"/overview", "")
	if err != nil {
		t.Fatalf("expected node GET to recover immediately via Hub /health, got %v", err)
	}
	if !strings.Contains(string(rawOverview), `"agents"`) {
		t.Fatalf("unexpected overview response: %s", rawOverview)
	}
	if healthHits.Load() <= beforeHealth {
		t.Fatal("expected on-demand /health probe to recover offline Hub route")
	}
	if got := c.directory.Route(hostID); got != "hub" {
		t.Fatalf("expected recovered route=hub, got %q", got)
	}
}
