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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/multinode"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
)

func startTestDirectHost(t *testing.T, hostID, name string, priv ed25519.PrivateKey) (string, func()) {
	return startTestPeer(t, hostID, name, priv, http.NotFoundHandler())
}

func startTestPeer(t *testing.T, hostID, name string, priv ed25519.PrivateKey, peer http.Handler) (string, func()) {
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
				Node:     &p.NodeDescriptor{NodeID: hostID, PublicKey: pub, ProtocolVersion: p.Version, MinCompatibleProtocol: p.Version, Features: []string{p.FeaturePeer}},
			})
			return
		}
		peer.ServeHTTP(w, r)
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

func TestDirectPeerRealtimeReconcileAndChatRouting(t *testing.T) {
	c := newCore()
	hostA := "node-a"
	hostB := "node-b"
	_, lanPriv, _ := ed25519.GenerateKey(rand.Reader)

	drA := newDirectPeerRealtime(c, p.ClientState{
		Direct:     true,
		Key:        lanPriv,
		Membership: p.Membership{Hub: p.Identity{ID: hostA}, SpaceID: hostA, DeviceID: "phone-1"},
	}, hostA)
	drB := newDirectPeerRealtime(c, p.ClientState{
		Direct:     true,
		Key:        lanPriv,
		Membership: p.Membership{Hub: p.Identity{ID: hostB}, SpaceID: hostB, DeviceID: "phone-1"},
	}, hostB)
	c.mu.Lock()
	c.directRTs = map[string]*directPeerRealtime{hostA: drA, hostB: drB}
	c.mu.Unlock()

	c.watchChat(hostA, "chat-1", "", false)
	if !drA.overviewActive || !drB.overviewActive {
		t.Fatalf("expected overview active on both peers, got A=%v B=%v", drA.overviewActive, drB.overviewActive)
	}
	if drA.chatID != "chat-1" || drB.chatID != "" {
		t.Fatalf("expected chat routed only to hostA, got A=%q B=%q", drA.chatID, drB.chatID)
	}

	c.watchChat(hostB, "chat-2", "", false)
	if drA.chatID != "" || drB.chatID != "chat-2" {
		t.Fatalf("expected chat switched exclusively to hostB, got A=%q B=%q", drA.chatID, drB.chatID)
	}

	c.stopChatWatchStream()
	if drA.chatID != "" || drB.chatID != "" {
		t.Fatalf("expected chat cleared on both peers, got A=%q B=%q", drA.chatID, drB.chatID)
	}
}

func TestLegacyHubPairLinkRejected(t *testing.T) {
	if isValidPairLink("leverdevice://pair?hub=https://hub.example.com&code=ABCDEF") {
		t.Fatal("expected legacy lever-hub pair link to be rejected")
	}
	if !isValidPairLink("leverdevice://pair?demo=1") {
		t.Fatal("expected demo pair link to remain valid")
	}
}

func TestCloudPushLifecycleWithZeroSyncedHosts(t *testing.T) {
	c := newCore()
	var (
		upsertCalls atomic.Int32
		deleteCalls atomic.Int32
	)
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/push/config":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"available":true,"ios":true,"android":true}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/push/endpoint":
			upsertCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/push/endpoint":
			deleteCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/push/live-activity-start":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cloudSrv.Close()

	if err := c.saveMobileCloudConfig(mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: cloudSrv.URL,
		AccountID:       "acc-1",
		AccessToken:     "tok-access",
		Registered:      true,
		Endorsed:        true,
	}); err != nil {
		t.Fatal(err)
	}

	rawTargets, _, err := c.request(0, http.MethodGet, "/native/push/targets", "")
	if err != nil {
		t.Fatalf("GET /native/push/targets failed with 0 hosts: %v", err)
	}
	if !strings.Contains(string(rawTargets), `"cloud":true`) || strings.Contains(string(rawTargets), `"hub"`) {
		t.Fatalf("unexpected targets payload: %s", rawTargets)
	}

	rawSettings, _, err := c.request(0, http.MethodGet, "/native/push", "")
	if err != nil {
		t.Fatalf("GET /native/push failed with 0 hosts: %v", err)
	}
	var gotSettings p.PushSettings
	if err := json.Unmarshal(rawSettings, &gotSettings); err != nil || !gotSettings.Available {
		t.Fatalf("expected available=true push settings from Cloud, got %s (err=%v)", rawSettings, err)
	}

	tokenHex := strings.Repeat("ab", 32)
	if err := c.registerPushToken(tokenHex, "production"); err != nil {
		t.Fatalf("registerPushToken with 0 hosts failed: %v", err)
	}
	if upsertCalls.Load() != 1 || c.pushPreference().Token != tokenHex {
		t.Fatalf("expected 1 Cloud push upsert and saved token, got calls=%d tok=%q", upsertCalls.Load(), c.pushPreference().Token)
	}

	if err := c.disablePush(); err != nil {
		t.Fatalf("disablePush with 0 hosts failed: %v", err)
	}
	if deleteCalls.Load() != 1 || c.pushPreference().Token != "" {
		t.Fatalf("expected 1 Cloud push delete and cleared token, got calls=%d tok=%q", deleteCalls.Load(), c.pushPreference().Token)
	}
}

func mobileRelayState() (p.ClientState, ed25519.PrivateKey) {
	host := p.NewID()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	id := p.Identity{ID: host, PublicKey: pub}
	ctrl := p.Identity{ID: p.NewID(), PublicKey: ctrlPub}
	st := p.ClientState{
		Direct: true, LANAddr: p.RelayAddrPrefix + host, Key: ctrlPriv,
		Membership:  p.Membership{Hub: id, SpaceID: host, DeviceID: ctrl.ID, UserID: "local", Role: p.Controller},
		DirectGrant: p.IssueGrant(p.Grant{HubID: host, SpaceID: host, UserID: "local", Controller: ctrl, Host: id, Policy: 1, Expires: time.Now().Add(time.Hour).Unix()}, priv),
	}
	return st, priv
}

func TestForegroundPreservesWarmRelayUntilManualReconnect(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	host := st.Membership.Hub.ID
	addr, stop := startTestDirectHost(t, host, "Mac", priv)
	defer stop()
	var dials atomic.Int32
	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		dials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	probe := func(want int32) {
		t.Helper()
		if _, err := c.lan.ProbeHost(t.Context(), st, host); err != nil {
			t.Fatal(err)
		}
		if got := dials.Load(); got != want {
			t.Fatalf("expected %d dials, got %d", want, got)
		}
	}
	probe(1)
	c.prepareReconnect(false)
	probe(1)
	c.prepareReconnect(true)
	probe(2)
}

func TestColdStartOpensPairedChatBeforeDeviceList(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	host := st.Membership.Hub.ID
	addr, stop := startTestPeer(t, host, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/peer/v1/chats/active" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"chat":"active"}`))
	}))
	defer stop()
	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	accounts := multinode.Accounts{ClientState: st}
	raw, err := json.Marshal(accounts)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}
	path := accounts.SpacePath() + "/nodes/" + host + "/chats/active?before=0"
	got, _, err := c.request(0, http.MethodGet, path, "")
	if err != nil || string(got) != `{"chat":"active"}` {
		t.Fatalf("opening paired chat without /devices: body %s, err %v", got, err)
	}
}

// A cold client knows its paired IDs before the full directory is available.
// A stalled second route must not block the first authenticated overview.
func TestColdOverviewDuringDirectoryProbe(t *testing.T) {
	c := newCore()
	fast, key := mobileRelayState()
	slow, _ := mobileRelayState()
	id := fast.Membership.Hub.ID
	addr, stop := startTestPeer(t, id, "Mac", key, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/peer/v1/overview" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(p.NodeOverview{Node: p.NodeDescriptor{
			NodeID: id, Name: "Mac", Online: true, ReadOnlyFS: true,
			ProtocolVersion: p.Version, MinCompatibleProtocol: p.Version,
			Features: []string{p.FeaturePeer}, AccessLevel: p.AccessChat,
		}})
	}))
	defer stop()
	accounts := multinode.Accounts{ClientState: fast, Peers: []p.ClientState{slow}}
	data, err := json.Marshal(accounts)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.secretSet(accountKey, data); err != nil {
		t.Fatal(err)
	}
	status, err := c.statusPayload()
	if err != nil {
		t.Fatal(err)
	}
	ids, _ := status["directPeerIds"].([]string)
	if len(ids) != 2 || ids[0] != id || ids[1] != slow.Membership.Hub.ID {
		t.Fatalf("unexpected paired IDs before discovery: %v", ids)
	}
	c.lan.SetLANAvailable(false)
	blocked := make(chan struct{}, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	c.lan.DialCustom = func(ctx context.Context, host, _ string) (net.Conn, error) {
		if host == id {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}
		select {
		case blocked <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return nil, errors.New("offline")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	directory := make(chan error, 1)
	go func() {
		_, _, err := c.request(1, http.MethodGet, accounts.SpacePath()+"/devices", "")
		directory <- err
	}()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("offline peer not probed")
	}
	start := time.Now()
	raw, _, err := c.request(2, http.MethodGet, accounts.SpacePath()+"/nodes/"+id+"/overview?progress=1", "")
	var ov p.NodeOverview
	if err != nil || json.Unmarshal(raw, &ov) != nil || ov.Node.NodeID != id ||
		!ov.Node.Supports(p.FeaturePeer) || ov.Node.AccessLevel != p.AccessChat || !ov.Node.ReadOnlyFS {
		t.Fatalf("bad early overview: %s %v", raw, err)
	}
	select {
	case err := <-directory:
		t.Fatalf("directory finished before release: %v", err)
	default:
	}
	t.Logf("healthy overview while sibling blocked: %v", time.Since(start))
	unblock()
	if err := <-directory; err != nil {
		t.Fatal(err)
	}
}

func TestColdStartWritesMediaAndOffline503BeforeDeviceList(t *testing.T) {
	// 1. Online paired host: POST /messages and FetchBinary (media) work on cold
	// start before GET /devices has ever populated MobileDirectory.
	c := newCore()
	st, priv := mobileRelayState()
	host := st.Membership.Hub.ID
	addr, stop := startTestPeer(t, host, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/peer/v1/messages":
			_, _ = w.Write([]byte(`{"id":"cmd-1","status":"accepted"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/peer/v1/attachments/att-1":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("PNGDATA"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer stop()
	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	accounts := multinode.Accounts{ClientState: st}
	raw, err := json.Marshal(accounts)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}
	msgPath := accounts.SpacePath() + "/nodes/" + host + "/messages"
	got, _, err := c.request(0, http.MethodPost, msgPath, `{"text":"hi"}`)
	if err != nil || string(got) != `{"id":"cmd-1","status":"accepted"}` {
		t.Fatalf("cold-start POST /messages without /devices: body %s, err %v", got, err)
	}
	// Fresh core with empty directory for cold-start media fetch.
	cMedia := newCore()
	cMedia.lan.SetLANAvailable(false)
	cMedia.lan.DialCustom = c.lan.DialCustom
	if err := cMedia.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}
	bin, mime, err := cMedia.media(0, "/api/nodes/"+host+"/attachments/att-1")
	if err != nil || string(bin) != "PNGDATA" || mime != "image/png" {
		t.Fatalf("cold-start media without /devices: data=%q mime=%q err=%v", bin, mime, err)
	}

	// 2. Offline paired host: cold-start POST must return 503 (never local 404 "unknown device"),
	// while an actually unpaired host ID still returns 404 "unknown device".
	cOffline := newCore()
	cOffline.lan.SetLANAvailable(false)
	cOffline.lan.DialCustom = func(_ context.Context, _, _ string) (net.Conn, error) {
		return nil, errors.New("host offline")
	}
	if err := cOffline.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}
	_, _, err = cOffline.request(0, http.MethodPost, msgPath, `{"text":"offline"}`)
	var he *p.HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusServiceUnavailable {
		t.Fatalf("cold-start POST to offline paired host: got err=%v, want 503", err)
	}
	_, _, err = cOffline.request(0, http.MethodPost, accounts.SpacePath()+"/nodes/unpaired-id/messages", `{"text":"nope"}`)
	he = nil
	if !errors.As(err, &he) || he.Status != http.StatusNotFound {
		t.Fatalf("POST to unpaired host: got err=%v, want 404", err)
	}
}

func TestRelaySnapshotRecoversTruncatedResponse(t *testing.T) {
	for _, recoverable := range []bool{true, false} {
		c := newCore()
		st, priv := mobileRelayState()
		host := st.Membership.Hub.ID
		var attempts atomic.Int32
		addr, stop := startTestPeer(t, host, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 || !recoverable {
				w.Header().Set("Content-Length", "1000")
				_, _ = w.Write([]byte(`{"partial":`))
				return
			}
			_, _ = w.Write([]byte(`{"fresh":true}`))
		}))
		c.lan.SetLANAvailable(false)
		c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}
		c.directory.Refresh(t.Context(), multinode.Accounts{ClientState: st}, &c.lan)
		got, _, _, err := c.directory.Request(t.Context(), "", http.MethodGet, "/api/nodes/"+host+"/chats/active?before=0", "")
		stop()
		if attempts.Load() != 2 || (recoverable && (err != nil || string(got) != `{"fresh":true}`)) || (!recoverable && (err == nil || got != nil)) {
			t.Errorf("recoverable=%t attempts=%d body=%s err=%v", recoverable, attempts.Load(), got, err)
		}
	}
}

func TestMobileSnapshotNetworkTransition(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	host := st.Membership.Hub.ID
	started := make(chan struct{})
	var attempts atomic.Int32
	addr, stop := startTestPeer(t, host, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			close(started)
			select {
			case <-r.Context().Done():
				return
			case <-time.After(2 * time.Second):
				_, _ = w.Write([]byte(`{"old":true}`))
				return
			}
		}
		_, _ = w.Write([]byte(`{"fresh":true}`))
	}))
	defer stop()
	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	accounts := multinode.Accounts{ClientState: st}
	c.directory.Refresh(t.Context(), accounts, &c.lan)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		raw, _, _, err := c.directory.Request(ctx, "", http.MethodGet, "/api/nodes/"+host+"/overview?progress=1", "")
		if err != nil {
			done <- err.Error()
			return
		}
		done <- string(raw)
	}()
	select {
	case <-started:
	case result := <-done:
		t.Fatalf("did not read: %s", result)
	}
	start := time.Now()
	c.networkChanged()
	got := <-done
	t.Logf("after path change: %v, %s", time.Since(start), got)
	if got != `{"fresh":true}` || attempts.Load() != 2 {
		t.Fatal("did not recover on new path")
	}
}

func startTestRealtimePeer(t *testing.T, hostID string, hostPriv ed25519.PrivateKey, failWS *atomic.Bool, wsAttempts *atomic.Int32) (string, *realtime.Broker, func()) {
	t.Helper()
	broker, err := realtime.New(realtime.Config{
		CheckOrigin: func(*http.Request) bool { return true },
		AuthenticateToken: func(_ context.Context, raw string) (string, error) {
			if _, err := realtime.ParseLANToken(raw); err != nil {
				return "", err
			}
			return "ctrl-1", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	addr, stopHTTP := startTestPeer(t, hostID, "Mac", hostPriv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/peer/v1/realtime" {
			http.NotFound(w, r)
			return
		}
		if wsAttempts != nil {
			wsAttempts.Add(1)
		}
		if failWS != nil && failWS.Load() {
			http.Error(w, "lan ws down", http.StatusBadGateway)
			return
		}
		broker.ServeClient(w, r, "")
	}))
	return addr, broker, func() {
		stopHTTP()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = broker.Close(ctx)
		cancel()
	}
}

func TestDirectPeerRealtimeLANFailoverToRelayOnTwoErrors(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	hostID := st.Membership.Hub.ID

	var lanFailWS atomic.Bool
	lanFailWS.Store(true)
	var lanWSAttempts atomic.Int32
	lanAddr, _, stopLAN := startTestRealtimePeer(t, hostID, priv, &lanFailWS, &lanWSAttempts)
	var stopOnce sync.Once
	killLAN := func() { stopOnce.Do(stopLAN) }
	defer killLAN()

	relayAddr, _, stopRelay := startTestRealtimePeer(t, hostID, priv, nil, nil)
	defer stopRelay()

	st.LANAddr = lanAddr
	st.LANAddrs = []string{lanAddr}
	c.lan.SetLANAvailable(true)
	c.lan.CanDialRelay = func(string) bool { return true }
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", relayAddr)
	}

	// Simulate LAN becoming unreachable right after initial probe succeeds
	// (no OS NetworkChanged callback): after lanRealtimeMaxErrors (2) failed WS
	// attempts, directPeerRealtime must cycle, re-probe, and fail over to Relay.
	go func() {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if lanWSAttempts.Load() >= 1 {
				killLAN()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	dr := newDirectPeerRealtime(c, st, hostID)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer dr.Close()
	dr.Start(ctx)

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if dr.IsConnected() && dr.IsViaRelay() {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !dr.IsConnected() || !dr.IsViaRelay() {
		t.Fatalf("expected failover to relay after %d LAN errors, got connected=%v viaRelay=%v lanAttempts=%d",
			lanRealtimeMaxErrors, dr.IsConnected(), dr.IsViaRelay(), lanWSAttempts.Load())
	}
	if got := lanWSAttempts.Load(); got > lanRealtimeMaxErrors {
		t.Fatalf("expected LAN failover within %d WS attempts, got %d", lanRealtimeMaxErrors, got)
	}
}

func TestDirectPeerRealtimeResumeReconcilesAfterSubscribe(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	hostID := st.Membership.Hub.ID

	addr, _, stopPeer := startTestRealtimePeer(t, hostID, priv, nil, nil)
	defer stopPeer()

	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	raw, err := json.Marshal(multinode.Accounts{ClientState: st})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}

	type emittedEvent struct {
		kind    string
		payload string
	}
	var (
		evMu   sync.Mutex
		events []emittedEvent
	)
	c.cbMu.Lock()
	c.eventHook = func(kind, payload string) {
		evMu.Lock()
		events = append(events, emittedEvent{kind: kind, payload: payload})
		evMu.Unlock()
	}
	c.cbMu.Unlock()

	// Cold start: watch(true) should NOT emit spurious resume sync events.
	if err := c.watch(true, 1); err != nil {
		t.Fatal(err)
	}
	waitConnected := func() {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			c.mu.Lock()
			dr := c.directRTs[hostID]
			c.mu.Unlock()
			if dr != nil && dr.IsConnected() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("timed out waiting for directPeerRealtime to connect")
	}
	waitConnected()
	time.Sleep(150 * time.Millisecond)

	evMu.Lock()
	for _, ev := range events {
		if ev.kind == "node_event" && strings.Contains(ev.payload, `"type":"sync"`) {
			evMu.Unlock()
			t.Fatalf("unexpected sync event on cold start: %+v", ev)
		}
	}
	events = nil
	evMu.Unlock()

	// Background -> foreground resume: watch(false) then watch(true) with an
	// active chat must emit targeted node sync and chat reset once subscribed.
	if err := c.watch(false, 2); err != nil {
		t.Fatal(err)
	}
	if err := c.watch(true, 3); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.watch(false, 4) }()
	c.watchChat(hostID, "chat-active", "", false)
	waitConnected()

	deadline := time.Now().Add(4 * time.Second)
	var sawSync, sawChatReset bool
	for time.Now().Before(deadline) && (!sawSync || !sawChatReset) {
		evMu.Lock()
		for _, ev := range events {
			if ev.kind == "node_event" && strings.Contains(ev.payload, `"type":"sync"`) && strings.Contains(ev.payload, hostID) {
				sawSync = true
			}
			if ev.kind == "chat_event" && strings.Contains(ev.payload, `"chat-active"`) && strings.Contains(ev.payload, `"reset"`) {
				sawChatReset = true
			}
		}
		evMu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	if !sawSync || !sawChatReset {
		evMu.Lock()
		defer evMu.Unlock()
		t.Fatalf("expected post-resume sync & chat reset, got sawSync=%v sawChatReset=%v events=%+v", sawSync, sawChatReset, events)
	}
}

func TestDirectPeerRealtimeReconnectRefreshesAfterSubscribed(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	hostID := st.Membership.Hub.ID

	var subCount atomic.Int32
	broker, err := realtime.New(realtime.Config{
		CheckOrigin: func(*http.Request) bool { return true },
		AuthenticateToken: func(_ context.Context, raw string) (string, error) {
			if _, err := realtime.ParseLANToken(raw); err != nil {
				return "", err
			}
			return "ctrl-1", nil
		},
		Authorize: func(_ context.Context, _, channel string) bool {
			if channel == realtime.NodeOverviewChannel(hostID) {
				// Delay subscribe ack briefly so a premature emit in OnConnected would arrive before subCount increments.
				time.Sleep(80 * time.Millisecond)
				subCount.Add(1)
			}
			// A Works recovery gap independently emits refresh. Exclude that
			// subscription so only the overview ack can satisfy this assertion.
			return channel != realtime.NodeWorksChannel(hostID)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	addr, stopPeer := startTestPeer(t, hostID, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/peer/v1/realtime" {
			http.NotFound(w, r)
			return
		}
		broker.ServeClient(w, r, "")
	}))
	defer func() {
		stopPeer()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = broker.Close(ctx)
		cancel()
	}()

	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}

	var (
		mu                   sync.Mutex
		refreshSubCountSeen  int32 = -1
		chatResetSeen        bool
	)
	c.cbMu.Lock()
	c.eventHook = func(kind, payload string) {
		mu.Lock()
		defer mu.Unlock()
		if kind == "refresh" && refreshSubCountSeen < 0 {
			refreshSubCountSeen = subCount.Load()
		}
		if kind == "chat_event" && strings.Contains(payload, `"chat-1"`) && strings.Contains(payload, `"reset"`) {
			chatResetSeen = true
		}
	}
	c.cbMu.Unlock()

	dr := newDirectPeerRealtime(c, st, hostID)
	dr.chatID = "chat-1"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer dr.Close()
	dr.Start(ctx)

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && subCount.Load() < 1 {
		time.Sleep(20 * time.Millisecond)
	}
	if subCount.Load() < 1 {
		t.Fatal("timed out waiting for initial overview subscribe")
	}

	// Reset recorded events and simulate server-initiated policy invalidation (3014)
	// with a recovery gap. Reconnect must emit refresh/reset AFTER the 2nd Subscribe ack.
	mu.Lock()
	refreshSubCountSeen = -1
	chatResetSeen = false
	mu.Unlock()

	broker.MarkRecoveryGapPrefix("node:" + hostID + ":")
	_ = broker.DisconnectAll(realtime.DisconnectInvalidated)

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		gotSub := refreshSubCountSeen
		gotReset := chatResetSeen
		mu.Unlock()
		if gotSub >= 2 && gotReset {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("expected refresh after 2nd subscribe (subCount>=2) and chat reset, got refreshSubCountSeen=%d subCount=%d chatReset=%v",
		refreshSubCountSeen, subCount.Load(), chatResetSeen)
}

func TestWatchGenZeroCannotBypassNewerStop(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	hostID := st.Membership.Hub.ID
	addr, _, stopPeer := startTestRealtimePeer(t, hostID, priv, nil, nil)
	defer stopPeer()

	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	raw, err := json.Marshal(multinode.Accounts{ClientState: st})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}

	// Start with gen=0 (legacy/unversioned), stop with gen=2, then attempt stale gen=0 start.
	if err := c.watch(true, 0); err != nil {
		t.Fatal(err)
	}
	if err := c.watch(false, 2); err != nil {
		t.Fatal(err)
	}
	if err := c.watch(true, 0); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	active := c.stopWatch != nil
	c.mu.Unlock()
	if active {
		t.Fatal("watch(true, 0) bypassed newer watch(false, 2)")
	}
}

func TestMobileDropboxPinnedCursorAndLeaseRefreshOn401(t *testing.T) {
	c := newCore()
	targetID := p.NewID()
	targetPub, _, _ := ed25519.GenerateKey(rand.Reader)

	var mintCalls atomic.Int32
	var uploadCalls atomic.Int32
	var gotKind atomic.Value
	var relaySrv *httptest.Server
	relaySrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploadCalls.Add(1)
		gotKind.Store(r.Header.Get("X-Lever-Dropbox-Kind"))
		if r.Header.Get("Authorization") == "Bearer stale-mobile-ticket" {
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh-mobile-ticket" {
			http.Error(w, "bad token", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer relaySrv.Close()

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/relay/connect-ticket" {
			n := mintCalls.Add(1)
			tok := "stale-mobile-ticket"
			if n >= 2 {
				tok = "fresh-mobile-ticket"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ticket":    tok,
				"reusable":  true,
				"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				"relay":     map[string]any{"id": "r1", "endpoint": relaySrv.URL},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer cloudSrv.Close()

	if err := c.saveMobileCloudConfig(mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: cloudSrv.URL,
		AccountID:       "acc-1",
		AccessToken:     "tok-1",
		Registered:      true,
		Endorsed:        true,
	}); err != nil {
		t.Fatal(err)
	}

	ok := c.tryEnqueueMobileDropboxForRequest(
		t.Context(),
		targetID,
		targetPub,
		http.MethodPost,
		"/sessions/pinned",
		[]byte(`{"items":[{"sessionId":"sess-1","pinnedAt":1735000000}]}`),
		false,
		"pin-msg-1",
		"",
	)
	if !ok {
		t.Fatal("expected /sessions/pinned to be accepted for mobile offline dropbox and recover on 401")
	}
	if mintCalls.Load() != 2 || uploadCalls.Load() != 2 || gotKind.Load() != "cursor" {
		t.Fatalf("expected 2 mints (initial stale + 401 refresh), 2 uploads, kind=cursor; got mint=%d upload=%d kind=%v",
			mintCalls.Load(), uploadCalls.Load(), gotKind.Load())
	}
}

func TestDirectPeerRealtimeWatchChatNoSpuriousResetWhenConnected(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	hostID := st.Membership.Hub.ID

	var subCount atomic.Int32
	broker, err := realtime.New(realtime.Config{
		CheckOrigin: func(*http.Request) bool { return true },
		AuthenticateToken: func(_ context.Context, raw string) (string, error) {
			if _, err := realtime.ParseLANToken(raw); err != nil {
				return "", err
			}
			return "ctrl-1", nil
		},
		Authorize: func(_ context.Context, _, channel string) bool {
			if channel == realtime.NodeChatChannel(hostID, "chat-switch") {
				subCount.Add(1)
			}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	addr, stopPeer := startTestPeer(t, hostID, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/peer/v1/realtime" {
			http.NotFound(w, r)
			return
		}
		broker.ServeClient(w, r, "")
	}))
	defer func() {
		stopPeer()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = broker.Close(ctx)
		cancel()
	}()

	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}

	var chatResetCount atomic.Int32
	c.cbMu.Lock()
	c.eventHook = func(kind, payload string) {
		if kind == "chat_event" && strings.Contains(payload, `"type":"reset"`) {
			chatResetCount.Add(1)
		}
	}
	c.cbMu.Unlock()

	raw, err := json.Marshal(multinode.Accounts{ClientState: st})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}
	if err := c.watch(true, 1); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.watch(false, 2) }()

	// Wait for the overview realtime connection to establish.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		dr := c.directRTs[hostID]
		c.mu.Unlock()
		if dr != nil && dr.IsConnected() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	c.mu.Lock()
	dr := c.directRTs[hostID]
	c.mu.Unlock()
	if dr == nil || !dr.IsConnected() {
		t.Fatal("realtime peer failed to connect")
	}

	// Switching to a chat while already connected with active overview must NOT
	// emit a synthetic chat_event reset (which previously forced a 2nd full GET /chats/{id}).
	c.watchChat(hostID, "chat-switch", "", false)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && subCount.Load() < 1 {
		time.Sleep(20 * time.Millisecond)
	}
	if subCount.Load() < 1 {
		t.Fatal("expected chat-switch subscription")
	}
	time.Sleep(100 * time.Millisecond)
	if got := chatResetCount.Load(); got != 0 {
		t.Fatalf("expected 0 synthetic chat resets on normal connected chat switch, got %d", got)
	}
}

func TestSecretGetCachesPositiveHitsWithoutNegativeCachePoisoning(t *testing.T) {
	c := newCore()
	var calls atomic.Int32
	store := map[string][]byte{}
	transientErr := false
	c.secretGetHook = func(key string) ([]byte, error) {
		calls.Add(1)
		if transientErr {
			return nil, errSecretUnavailable
		}
		v, ok := store[key]
		if !ok {
			return nil, errSecretNotFound
		}
		return v, nil
	}
	c.secretSetHook = func(key string, val []byte) error {
		store[key] = append([]byte(nil), val...)
		return nil
	}
	c.secretDelHook = func(key string) error {
		delete(store, key)
		return nil
	}

	// Definite misses are delegated to the native store without Go-side negative caching.
	if _, err := c.secretGet("missing.key"); !errors.Is(err, errSecretNotFound) {
		t.Fatalf("expected errSecretNotFound, got %v", err)
	}
	if _, err := c.secretGet("missing.key"); !errors.Is(err, errSecretNotFound) {
		t.Fatalf("expected errSecretNotFound on second read, got %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected missing reads to bypass Go negative cache (2 calls), got %d", calls.Load())
	}

	// Writing the key populates positive cache so subsequent reads avoid extra calls.
	if err := c.secretSet("missing.key", []byte("present")); err != nil {
		t.Fatal(err)
	}
	got, err := c.secretGet("missing.key")
	if err != nil || string(got) != "present" {
		t.Fatalf("expected present after secretSet, got %q err=%v", string(got), err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected secretSet to populate positive cache without extra get call, got %d", calls.Load())
	}

	// Deleting evicts positive cache; transient errors afterward are never cached.
	if err := c.secretDelete("missing.key"); err != nil {
		t.Fatal(err)
	}
	transientErr = true
	if _, err := c.secretGet("missing.key"); !errors.Is(err, errSecretUnavailable) {
		t.Fatalf("expected errSecretUnavailable while locked, got %v", err)
	}
	transientErr = false
	store["missing.key"] = []byte("restored")
	got, err = c.secretGet("missing.key")
	if err != nil || string(got) != "restored" {
		t.Fatalf("expected restored value after unlock, got %q err=%v", string(got), err)
	}
}

// stallingTestConn wraps a real net.Conn and, once blackhole is enabled, blocks
// all Read and Write calls until Close() or an expired deadline interrupts them
// (simulating a NAT-dropped/blackholed cellular or Wi-Fi socket).
type stallingTestConn struct {
	net.Conn
	blackhole *atomic.Bool

	mu           sync.Mutex
	closed       bool
	readDeadline time.Time
	writeDead    time.Time
	wakeCh       chan struct{}
}

func newStallingTestConn(inner net.Conn, blackhole *atomic.Bool) *stallingTestConn {
	return &stallingTestConn{
		Conn:      inner,
		blackhole: blackhole,
		wakeCh:    make(chan struct{}),
	}
}

func (s *stallingTestConn) signalLocked() {
	close(s.wakeCh)
	s.wakeCh = make(chan struct{})
}

func (s *stallingTestConn) waitBlackhole(isRead bool) error {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return net.ErrClosed
		}
		var dl time.Time
		if isRead {
			dl = s.readDeadline
		} else {
			dl = s.writeDead
		}
		wake := s.wakeCh
		s.mu.Unlock()

		if !s.blackhole.Load() {
			return nil
		}
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				return context.DeadlineExceeded
			}
			timer := time.NewTimer(rem)
			select {
			case <-wake:
				timer.Stop()
			case <-timer.C:
				return context.DeadlineExceeded
			}
			continue
		}
		<-wake
	}
}

func (s *stallingTestConn) Read(p []byte) (int, error) {
	if s.blackhole.Load() {
		if err := s.waitBlackhole(true); err != nil {
			return 0, err
		}
	}
	n, err := s.Conn.Read(p)
	if err == nil && s.blackhole.Load() {
		if werr := s.waitBlackhole(true); werr != nil {
			return 0, werr
		}
	}
	return n, err
}

func (s *stallingTestConn) Write(p []byte) (int, error) {
	if s.blackhole.Load() {
		if err := s.waitBlackhole(false); err != nil {
			return 0, err
		}
	}
	return s.Conn.Write(p)
}

func (s *stallingTestConn) SetDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.writeDead = t
	s.signalLocked()
	s.mu.Unlock()
	return s.Conn.SetDeadline(t)
}

func (s *stallingTestConn) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.signalLocked()
	s.mu.Unlock()
	return s.Conn.SetReadDeadline(t)
}

func (s *stallingTestConn) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDead = t
	s.signalLocked()
	s.mu.Unlock()
	return s.Conn.SetWriteDeadline(t)
}

func (s *stallingTestConn) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.signalLocked()
	}
	s.mu.Unlock()
	return s.Conn.Close()
}

func TestWatchFalseAndReconnectUnblockUnderBlackholedSocketAndSuppressStaleEvents(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	hostID := st.Membership.Hub.ID

	broker, err := realtime.New(realtime.Config{
		CheckOrigin: func(*http.Request) bool { return true },
		AuthenticateToken: func(_ context.Context, raw string) (string, error) {
			if _, err := realtime.ParseLANToken(raw); err != nil {
				return "", err
			}
			return "ctrl-1", nil
		},
		Authorize: func(_ context.Context, _, _ string) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	addr, stopPeer := startTestPeer(t, hostID, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/peer/v1/realtime" {
			http.NotFound(w, r)
			return
		}
		broker.ServeClient(w, r, "")
	}))
	defer func() {
		stopPeer()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = broker.Close(ctx)
		cancel()
	}()

	// Each phase assigns a fresh blackhole flag to newly dialed sockets so
	// blackholing an established socket never blocks subsequent ProbeHost or
	// reconnect dials in the next phase.
	var (
		phaseMu     sync.Mutex
		phaseBH     = new(atomic.Bool)
		phaseConns  []*stallingTestConn
		dialCount   atomic.Int32
	)
	newPhase := func() *atomic.Bool {
		bh := new(atomic.Bool)
		phaseMu.Lock()
		phaseBH = bh
		phaseConns = nil
		phaseMu.Unlock()
		return bh
	}
	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		rawConn, derr := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if derr != nil {
			return nil, derr
		}
		dialCount.Add(1)
		phaseMu.Lock()
		bh := phaseBH
		sc := newStallingTestConn(rawConn, bh)
		phaseConns = append(phaseConns, sc)
		phaseMu.Unlock()
		return sc, nil
	}

	var (
		recordStale atomic.Bool
		staleEvents atomic.Int32
	)
	c.cbMu.Lock()
	c.eventHook = func(kind, _ string) {
		if recordStale.Load() {
			staleEvents.Add(1)
		}
	}
	c.cbMu.Unlock()

	raw, err := json.Marshal(multinode.Accounts{ClientState: st})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}
	bh1 := newPhase()
	if err := c.watch(true, 1); err != nil {
		t.Fatal(err)
	}

	waitConnected := func() *directPeerRealtime {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			c.mu.Lock()
			dr := c.directRTs[hostID]
			c.mu.Unlock()
			if dr != nil && dr.IsConnected() {
				return dr
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("realtime peer failed to connect")
		return nil
	}

	dr1 := waitConnected()
	phaseMu.Lock()
	conns1 := append([]*stallingTestConn(nil), phaseConns...)
	phaseMu.Unlock()
	if len(conns1) == 0 {
		t.Fatal("expected at least one dialed socket in phase 1")
	}
	// Last socket in phase 1 is the Centrifuge WebSocket (after initial /host probe).
	wsConn1 := conns1[len(conns1)-1]

	// Evict phase-1 HTTP probe socket before blackholing phase 1 so tls.closeNotify
	// on the idle probe socket does not add a 5s shutdown delay in the test.
	c.lan.ResetIdle()

	// 1. Blackhole phase-1 sockets, kick off an in-flight Subscribe write (acquiring
	//    centrifuge-go's t.mu with WriteTimeout=12s), then call watch(false).
	bh1.Store(true)
	go dr1.WatchChat("chat-blackhole")
	time.Sleep(40 * time.Millisecond)

	start := time.Now()
	if err := c.watch(false, 2); err != nil {
		t.Fatalf("watch(false): %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("watch(false) blocked for %v under blackholed socket (expected non-blocking detach)", elapsed)
	}

	// Detached directPeerRealtime must suppress all late callbacks immediately.
	recordStale.Store(true)
	_, _ = broker.Publish(realtime.NodeOverviewChannel(hostID), map[string]any{"type": "run"})
	dr1.onOverviewSubscribed(cgo.SubscribedEvent{WasRecovering: true, Recovered: false})
	dr1.onChatSubscribed("chat-blackhole", cgo.SubscribedEvent{WasRecovering: true, Recovered: false})
	time.Sleep(80 * time.Millisecond)
	if got := staleEvents.Load(); got != 0 {
		t.Fatalf("expected 0 stale events emitted by detached realtime peer, got %d", got)
	}
	recordStale.Store(false)

	// Confirm the stalled WS socket was actively closed by async teardown (no leaked goroutine).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		wsConn1.mu.Lock()
		closed := wsConn1.closed
		wsConn1.mu.Unlock()
		if closed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	wsConn1.mu.Lock()
	wasClosed := wsConn1.closed
	wsConn1.mu.Unlock()
	if !wasClosed {
		t.Fatal("expected async realtime teardown to abort and close the stalled WebSocket")
	}

	// 2. Resume watch(true), blackhole the new socket, and verify dr.Reconnect()
	//    (used for Relay -> LAN upgrades) preempts detachClient and recovers quickly.
	bh2 := newPhase()
	if err := c.watch(true, 3); err != nil {
		t.Fatalf("watch(true) resume: %v", err)
	}
	defer func() { _ = c.watch(false, 4) }()

	dr2 := waitConnected()
	dialsBeforeReconnect := dialCount.Load()
	// Prepare phase 3 (non-blackholed) and evict idle phase-2 HTTP probe socket
	// before blackholing phase 2's active WebSocket.
	_ = newPhase()
	c.lan.ResetIdle()
	bh2.Store(true)
	go dr2.WatchChat("chat-upgrade")
	time.Sleep(40 * time.Millisecond)

	start = time.Now()
	dr2.Reconnect()
	// Reconnect must tear down the blackholed socket via tracker.abort() and
	// re-establish a live connection well under centrifuge-go's 12s WriteTimeout.
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if dialCount.Load() > dialsBeforeReconnect && dr2.IsConnected() {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if dialCount.Load() <= dialsBeforeReconnect || !dr2.IsConnected() {
		t.Fatalf("dr.Reconnect() failed to preempt blackholed socket and reconnect within %v (dials=%d->%d connected=%v)", time.Since(start), dialsBeforeReconnect, dialCount.Load(), dr2.IsConnected())
	}
}

// A response lost after the Host accepted a write must not become a successful
// acknowledgement. Only the outbox can retry the same operation ID.
func TestMobileSyncMutationWeakLinkLostReceipt(t *testing.T) {
	c := newCore()
	st, priv := mobileRelayState()
	host := st.Membership.Hub.ID
	var attempts atomic.Int32
	addr, stop := startTestPeer(t, host, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/peer/v1/sync/mutations" {
			http.NotFound(w, r)
			return
		}
		var in struct{ Mutations []struct{ ID int64 } }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Mutations) != 1 || in.Mutations[0].ID != 7 {
			http.Error(w, "unexpected batch", http.StatusBadRequest)
			return
		}
		// A route change may interrupt reads, never a batch awaiting its receipt.
		c.directory.NetworkChanged()
		time.Sleep(400 * time.Millisecond)
		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Length", "200")
			_, _ = w.Write([]byte(`{"lastMutationId":7,`))
			return
		}
		_, _ = w.Write([]byte(`{"lastMutationId":7,"results":[{"id":7,"status":"applied"}]}`))
	}))
	defer stop()
	c.lan.SetLANAvailable(false)
	c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	raw, err := json.Marshal(multinode.Accounts{ClientState: st})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.secretSet(accountKey, raw); err != nil {
		t.Fatal(err)
	}
	path := "/api/nodes/" + host + "/sync/mutations"
	body := `{"mutations":[{"id":7,"kind":"clear","sessionId":"topic","sequence":12,"markRead":true}]}`
	start := time.Now()
	if got, source, err := c.request(0, http.MethodPost, path, body); err == nil || attempts.Load() != 1 {
		t.Fatalf("truncated receipt: attempts=%d got=%s source=%s err=%v", attempts.Load(), got, source, err)
	}
	t.Logf("lost response surfaced after %v", time.Since(start))
	start = time.Now()
	got, source, err := c.request(0, http.MethodPost, path, body)
	if err != nil || attempts.Load() != 2 || source == "dropbox" || !strings.Contains(string(got), `"lastMutationId":7`) {
		t.Fatalf("retry: attempts=%d got=%s source=%s err=%v", attempts.Load(), got, source, err)
	}
	t.Logf("retry acknowledged after %v", time.Since(start))
}
