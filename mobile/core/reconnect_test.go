package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/multinode"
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
