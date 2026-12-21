package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cloudclient"
	"lever/internal/model"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func startTestRelayTLS(t *testing.T, r *relay.Relay) (endpoint string, tlsPin string, closeFn func()) {
	t.Helper()
	getCert, pin, err := relay.SelfSignedTLS(filepath.Join(t.TempDir(), "relay-tls.key"))
	if err != nil {
		t.Fatalf("relay.SelfSignedTLS: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	tlsLn := tls.NewListener(ln, &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: getCert,
	})
	httpSrv := &http.Server{Handler: r.Handler()}
	go func() { _ = httpSrv.Serve(tlsLn) }()
	return "https://" + ln.Addr().String(), pin, func() { _ = httpSrv.Close() }
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func readPeerOverview(t *testing.T, h *Host, st p.ClientState, targetHostID string) ([]byte, error) {
	t.Helper()
	resp, err := h.lanClient.OpenPeer(t.Context(), st, targetHostID, http.MethodGet, "/peer/v1/overview", nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return body, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	return body, nil
}

func TestStandaloneRelayPairingFallbackAndEncryptedDropbox(t *testing.T) {
	ctx := t.Context()

	// 1. Start a real standalone zero-knowledge lever-relay with SPKI-pinned TLS + on-disk Dropbox.
	dropboxDir := filepath.Join(t.TempDir(), "dropbox")
	relaySecret := "standalone-e2ee-test-secret-0123456789"
	relaySrv, err := relay.New(relay.Config{
		Mode:       relay.ModeStandalone,
		Secret:     relaySecret,
		DropboxDir: dropboxDir,
	})
	if err != nil {
		t.Fatalf("relay.New: %v", err)
	}
	if err := relaySrv.Start(ctx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relaySrv.Shutdown(context.Background())
	relayEndpoint, relayPin, closeRelay := startTestRelayTLS(t, relaySrv)
	defer closeRelay()

	// 2. Start two real Lever Hosts (Host A = target workstation, Host B = remote workstation).
	appA, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer appA.Close()
	hostA := Start(appA, nil)
	defer hostA.Close()

	// Seed an agent, chat, and session on Host A so /peer/v1/overview returns real data and
	// encrypted dropbox read marks update sessions.activity.readSequence.
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES('agent-a',?)", store.JSON(model.Agent{ID: "agent-a", Name: "Agent A"})); err != nil {
		t.Fatal(err)
	}
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES('chat-dropbox-test','agent-a',?)", store.JSON(model.Chat{ID: "chat-dropbox-test", AgentID: "agent-a", Title: "Relay Secret Chat"})); err != nil {
		t.Fatal(err)
	}
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-dropbox-test','chat-dropbox-test','main',?,?)", `{"id":"sess-dropbox-test","chatId":"chat-dropbox-test"}`, `{"unreadSequence":100,"readSequence":0}`); err != nil {
		t.Fatal(err)
	}

	appB, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer appB.Close()
	hostB := Start(appB, nil)
	defer hostB.Close()

	// 3. Configure standalone relay on Host A and Host B via Manage("relay_save").
	relayCfg := &RelayConfig{
		Enabled:  true,
		Endpoint: relayEndpoint,
		Secret:   relaySecret,
		TLSPin:   relayPin,
	}
	if _, err := hostA.Manage(ctx, Management{Action: "relay_save", Relay: relayCfg}); err != nil {
		t.Fatalf("hostA relay_save: %v", err)
	}
	if _, err := hostB.Manage(ctx, Management{Action: "relay_save", Relay: relayCfg}); err != nil {
		t.Fatalf("hostB relay_save: %v", err)
	}

	waitUntil(t, 5*time.Second, "Host A online on standalone relay", func() bool {
		return hostA.relayCloud.RelayStatus(ctx).Online
	})
	waitUntil(t, 5*time.Second, "Host B online on standalone relay", func() bool {
		return hostB.relayCloud.RelayStatus(ctx).Online
	})

	// 4. Issue one-time pairing ticket on Host A and pair Host B -> Host A strictly over Blind Relay.
	_, _, hostAPub, err := hostA.relayCloud.hostIdentity(ctx)
	if err != nil {
		t.Fatalf("hostA identity: %v", err)
	}
	rawTicket, err := hostA.Manage(ctx, Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatalf("hostA lan_ticket: %v", err)
	}
	ticketRes, ok := rawTicket.(LANTicketResult)
	if !ok || ticketRes.Code == "" {
		t.Fatalf("empty pairing code from lan_ticket: %#v", rawTicket)
	}
	pairCode := ticketRes.Code

	rawReceipt, err := hostB.Manage(ctx, Management{
		Action: "relay_pair",
		Cloud: &CloudManageInput{
			TargetDeviceID: appA.Store.DeviceID,
			TargetHostPub:  hostAPub,
			Code:           pairCode,
			DeviceName:     "Host A",
		},
	})
	if err != nil {
		t.Fatalf("hostB relay_pair: %v", err)
	}
	receipt, ok := rawReceipt.(p.DirectPairReceipt)
	if !ok || receipt.Grant == "" {
		t.Fatalf("unexpected relay_pair receipt: %#v", rawReceipt)
	}

	// 5. Disable direct LAN on Host B and overwrite saved address to an unreachable RFC5737 LAN IP,
	// proving Host B automatically falls back from dead LAN -> Blind Relay E2EE TLS 1.3!
	hostB.lanClient.SetLANAvailable(false)
	_, hostBPriv, _, err := hostB.relayCloud.hostIdentity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientState := p.ClientState{
		Direct:      true,
		LANAddr:     "192.0.2.99:4779",
		LANAddrs:    []string{"192.0.2.99:4779"},
		DirectGrant: receipt.Grant,
		Key:         hostBPriv,
		Membership:  receipt.Membership,
	}
	devInfo, err := hostB.lanClient.HostInfo(ctx, clientState, appA.Store.DeviceID)
	if err != nil {
		t.Fatalf("HostInfo over standalone Blind Relay failed: %v", err)
	}
	if devInfo.ID != appA.Store.DeviceID || !devInfo.Online {
		t.Fatalf("unexpected HostInfo: %+v", devInfo)
	}
	overviewBytes, err := readPeerOverview(t, hostB, clientState, appA.Store.DeviceID)
	if err != nil {
		t.Fatalf("OpenPeer /peer/v1/overview over Blind Relay failed: %v", err)
	}
	if !bytes.Contains(overviewBytes, []byte("Relay Secret Chat")) {
		t.Fatalf("expected Host A chat in E2EE overview response, got: %s", string(overviewBytes))
	}

	// 6. Enqueue an E2EE encrypted cursor update into Relay Dropbox from Host B -> Host A.
	// Verify Host A automatically receives dropbox_notify, decrypts with ECDH+AES-256-GCM,
	// applies the read mark to SQLite, and deletes the dropbox ciphertext.
	err = hostB.relayCloud.EnqueueDropbox(ctx, appA.Store.DeviceID, hostAPub, DropboxEnvelope{
		Kind: "cursor",
		ReadMarks: []p.ReadMark{{
			SessionID: "sess-dropbox-test",
			Sequence:  77,
		}},
	})
	if err != nil {
		t.Fatalf("EnqueueDropbox: %v", err)
	}

	// Verify no plaintext leaked onto the Relay filesystem.
	_ = filepath.WalkDir(dropboxDir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || strings.HasSuffix(path, ".meta.json") {
			return nil
		}
		if raw, rerr := os.ReadFile(path); rerr == nil {
			if bytes.Contains(raw, []byte("sess-dropbox-test")) {
				t.Errorf("relay dropbox ciphertext leaked plaintext session ID in %s", path)
			}
		}
		return nil
	})

	// Wait for Host A to drain dropbox and advance sessions.activity.readSequence to 77.
	waitUntil(t, 5*time.Second, "Host A to decrypt and apply encrypted dropbox read mark", func() bool {
		var seq int64
		qerr := appA.Store.DB.QueryRowContext(ctx,
			"SELECT COALESCE(json_extract(activity,'$.readSequence'),0) FROM sessions WHERE id='sess-dropbox-test'",
		).Scan(&seq)
		return qerr == nil && seq == 77
	})

	// 7. Verify encrypted mailbox replay routes through servePeer -> works with /api prefix.
	var replayedPath atomic.Value
	hostA.works = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replayedPath.Store(r.Method + " " + r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"issue-dropbox-1"}`))
	})
	if err := hostB.relayCloud.EnqueueDropbox(ctx, appA.Store.DeviceID, hostAPub, DropboxEnvelope{
		Kind:   "mailbox",
		Method: http.MethodPost,
		Path:   "/tasks/issues",
		Body:   json.RawMessage(`{"title":"Offline cloud note"}`),
	}); err != nil {
		t.Fatalf("EnqueueDropbox mailbox: %v", err)
	}
	waitUntil(t, 5*time.Second, "Host A to decrypt and replay mailbox via /api/tasks/issues", func() bool {
		v, _ := replayedPath.Load().(string)
		return v == "POST /api/tasks/issues"
	})

	// 8. Disconnect Host A and verify RouteNodeWithOptions Dropbox contract:
	// - Stateful mailbox write WITHOUT X-Lever-Allow-Dropbox: 1 MUST fail (never synthetic 202).
	// - Stateful mailbox write WITH X-Lever-Allow-Dropbox: 1 returns 202 + X-Lever-Dropbox-Queued: 1,
	//   and a second PUT /tasks/organization atomically replaces the first blob via ReplaceKey.
	// - Monotonic cursor POST /sessions/read STILL returns 202 without opt-in header.
	hostA.Close()
	time.Sleep(150 * time.Millisecond)

	routeNodeReq := func(method, routePath, body string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/nodes/"+appA.Store.DeviceID+routePath, strings.NewReader(body))
		req.SetPathValue("node", appA.Store.DeviceID)
		req.SetPathValue("route", strings.TrimPrefix(routePath, "/"))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		hostB.RouteNodeWithOptions(rec, req, p.PeerProxyOptions{})
		return rec
	}

	unopted := routeNodeReq(http.MethodPut, "/tasks/organization", `{"pinnedProjectIds":["proj-1"]}`, nil)
	if unopted.Code == http.StatusOK || unopted.Code == http.StatusAccepted || unopted.Header().Get(p.HeaderDropboxQueued) == "1" {
		t.Fatalf("unopted mailbox write must not queue into dropbox: status=%d headers=%v body=%q", unopted.Code, unopted.Header(), unopted.Body.String())
	}

	opted1 := routeNodeReq(http.MethodPut, "/tasks/organization", `{"pinnedProjectIds":["proj-1"]}`, map[string]string{
		p.HeaderAllowDropbox: "1",
		p.HeaderDropboxID:    "org-mut-1",
	})
	if opted1.Code != http.StatusAccepted || opted1.Header().Get(p.HeaderDropboxQueued) != "1" {
		t.Fatalf("expected 202 + X-Lever-Dropbox-Queued on opted-in mailbox write, got %d headers=%v body=%q", opted1.Code, opted1.Header(), opted1.Body.String())
	}
	opted2 := routeNodeReq(http.MethodPut, "/tasks/organization", `{"pinnedProjectIds":["proj-1","proj-2"]}`, map[string]string{
		p.HeaderAllowDropbox: "1",
		p.HeaderDropboxID:    "org-mut-2",
	})
	if opted2.Code != http.StatusAccepted || opted2.Header().Get(p.HeaderDropboxQueued) != "1" {
		t.Fatalf("expected 202 on 2nd opted-in mailbox write, got %d body=%q", opted2.Code, opted2.Body.String())
	}

	// Verify only 1 replaced organization blob exists in relay dropbox for Host A.
	listReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, relayEndpoint+"/relay/v1/dropbox", nil)
	listReq.Header.Set("Authorization", "Bearer "+relaySecret)
	listReq.Header.Set("X-Lever-Device-ID", appA.Store.DeviceID)
	listResp, err := p.PinnedClient(relayPin).Do(listReq)
	if err != nil {
		t.Fatalf("list dropbox after replace: %v", err)
	}
	var listed struct {
		Items []relay.DropboxItem `json:"items"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listed)
	listResp.Body.Close()
	if len(listed.Items) != 1 || listed.Items[0].ReplaceKey == "" {
		t.Fatalf("expected 1 replaced org dropbox item with non-empty ReplaceKey, got %+v", listed.Items)
	}

	cursorRec := routeNodeReq(http.MethodPost, "/sessions/read", `{"items":[{"sessionId":"sess-offline","sequence":99}]}`, nil)
	if cursorRec.Code != http.StatusAccepted || cursorRec.Header().Get(p.HeaderDropboxQueued) != "1" {
		t.Fatalf("expected cursor POST /sessions/read to auto-queue with 202, got %d body=%q", cursorRec.Code, cursorRec.Body.String())
	}
}

// --- Mock Lever Cloud Control Plane for Full-Stack Cloud E2EE Integration Test ---

type mockCloudControlPlane struct {
	mu           sync.Mutex
	signPub      ed25519.PublicKey
	signPriv     ed25519.PrivateKey
	kid          string
	accountID    string
	email        string
	otpCode      string
	accessToken  string
	refreshToken string
	relayNode    cloudclient.RelayNode
	relaySecret  string
	devices      map[string]cloudclient.Device
	policyVer    int64
	disconnects  []string
	usageReports int
	blindPushes  []p.PushEnvelope
	liveRuns     []map[string]int
}

func newMockCloudControlPlane(t *testing.T, relayID, relaySecret string) (*mockCloudControlPlane, *httptest.Server) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cp := &mockCloudControlPlane{
		signPub:      pub,
		signPriv:     priv,
		kid:          "k-test-1",
		accountID:    "acc-cloud-e2e",
		otpCode:      "123456",
		accessToken:  "at-cloud-e2e",
		refreshToken: "rt-cloud-e2e",
		relaySecret:  relaySecret,
		devices:      map[string]cloudclient.Device{},
		policyVer:    1,
		relayNode: cloudclient.RelayNode{
			ID:        relayID,
			Region:    "local",
			Tier:      "free",
			Healthy:   true,
			UpdatedAt: time.Now().UTC(),
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(cp.serveHTTP))
	t.Cleanup(srv.Close)
	return cp, srv
}

func (cp *mockCloudControlPlane) signJWT(claims map[string]any) string {
	hdrBytes, _ := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT", "kid": cp.kid})
	payBytes, _ := json.Marshal(claims)
	signing := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(payBytes)
	sig := ed25519.Sign(cp.signPriv, []byte(signing))
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (cp *mockCloudControlPlane) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/.well-known/lever-control.json":
		pubB64 := base64.RawURLEncoding.EncodeToString(cp.signPub)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":           "lever-cloud",
			"signingKeyId":     cp.kid,
			"ed25519PublicKey": pubB64,
			"jwks": map[string]any{
				"keys": []map[string]string{{
					"kty": "OKP",
					"crv": "Ed25519",
					"alg": "EdDSA",
					"use": "sig",
					"kid": cp.kid,
					"x":   pubB64,
				}},
			},
		})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/email/start":
		var in struct {
			Email string `json:"email"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		cp.mu.Lock()
		cp.email = in.Email
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"challengeId": "ch-1", "expiresIn": 300})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/email/verify":
		var in struct {
			Email string `json:"email"`
			Code  string `json:"code"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Code != cp.otpCode {
			http.Error(w, `{"error":"invalid code"}`, http.StatusUnauthorized)
			return
		}
		now := time.Now().UTC()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"account": cloudclient.Account{
				ID:            cp.accountID,
				Email:         in.Email,
				Status:        "active",
				PolicyVersion: cp.policyVer,
				CreatedAt:     now,
			},
			"session": cloudclient.SessionTokens{
				SessionID:        "sess-1",
				AccessToken:      cp.accessToken,
				RefreshToken:     cp.refreshToken,
				AccessExpiresAt:  now.Add(time.Hour),
				RefreshExpiresAt: now.Add(24 * time.Hour),
			},
			"entitlements": cloudclient.Entitlements{
				AccountID:         cp.accountID,
				Plan:              "free",
				Status:            "active",
				MaxOnlineHosts:    5,
				MaxDevices:        10,
				MonthlyRelayBytes: 10 << 30,
			},
		})

	case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
		cp.mu.Lock()
		pv := cp.policyVer
		email := cp.email
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"account": cloudclient.Account{ID: cp.accountID, Email: email, Status: "active", PolicyVersion: pv},
			"entitlements": cloudclient.Entitlements{
				AccountID:         cp.accountID,
				Plan:              "free",
				Status:            "active",
				MaxOnlineHosts:    5,
				MaxDevices:        10,
				MonthlyRelayBytes: 10 << 30,
			},
		})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/devices":
		var in struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Platform  string `json:"platform"`
			Role      string `json:"role"`
			PublicKey []byte `json:"publicKey"`
			Timestamp int64  `json:"timestamp"`
			Proof     []byte `json:"proof"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		msg := cloudclient.DeviceRegisterMessage(cp.accountID, in.ID, ed25519.PublicKey(in.PublicKey), in.Role, in.Timestamp)
		if !ed25519.Verify(ed25519.PublicKey(in.PublicKey), msg, in.Proof) {
			http.Error(w, `{"error":"invalid device register proof"}`, http.StatusUnauthorized)
			return
		}
		cp.mu.Lock()
		isRoot := len(cp.devices) == 0
		dev := cloudclient.Device{
			ID:        in.ID,
			AccountID: cp.accountID,
			Name:      in.Name,
			Platform:  in.Platform,
			Role:      in.Role,
			PublicKey: append([]byte(nil), in.PublicKey...),
			IsRoot:    isRoot,
			Online:    true,
			CreatedAt: time.Now().UTC(),
		}
		cp.devices[in.ID] = dev
		cp.mu.Unlock()
		resp := map[string]any{
			"device":   dev,
			"endorsed": isRoot,
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(resp)

	case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
		cp.mu.Lock()
		list := make([]cloudclient.Device, 0, len(cp.devices))
		for _, d := range cp.devices {
			list = append(list, d)
		}
		pv := cp.policyVer
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": list, "policyVersion": pv})

	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/devices/") && strings.HasSuffix(r.URL.Path, "/endorse"):
		targetID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/devices/"), "/endorse")
		var in struct {
			EndorserDeviceID string `json:"endorserDeviceId"`
			Signature        []byte `json:"signature"`
			ExpiresAt        int64  `json:"expiresAt"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		cp.mu.Lock()
		target, ok := cp.devices[targetID]
		endorser, okEnd := cp.devices[in.EndorserDeviceID]
		if !ok || !okEnd {
			cp.mu.Unlock()
			http.Error(w, `{"error":"device not found"}`, http.StatusNotFound)
			return
		}
		msg := cloudclient.EndorsementMessage(cp.accountID, target.ID, ed25519.PublicKey(target.PublicKey), target.Role, in.ExpiresAt)
		if !ed25519.Verify(ed25519.PublicKey(endorser.PublicKey), msg, in.Signature) {
			cp.mu.Unlock()
			http.Error(w, `{"error":"invalid endorsement signature"}`, http.StatusBadRequest)
			return
		}
		target.EndorsedBy = endorser.ID
		target.EndorsementSig = append([]byte(nil), in.Signature...)
		if in.ExpiresAt > 0 {
			exp := time.Unix(in.ExpiresAt, 0).UTC()
			target.EndorsementExp = &exp
		}
		cp.devices[targetID] = target
		cp.policyVer++
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"device": target})

	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/devices/") && strings.HasSuffix(r.URL.Path, "/presence"):
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})

	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/devices/"):
		targetID := strings.TrimPrefix(r.URL.Path, "/v1/devices/")
		var in struct {
			Name     *string `json:"name,omitempty"`
			Draining *bool   `json:"draining,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		cp.mu.Lock()
		dev, ok := cp.devices[targetID]
		if !ok {
			cp.mu.Unlock()
			http.Error(w, `{"error":"device not found"}`, http.StatusNotFound)
			return
		}
		if in.Name != nil {
			dev.Name = strings.TrimSpace(*in.Name)
		}
		if in.Draining != nil {
			dev.Draining = *in.Draining
			cp.policyVer++
		}
		cp.devices[targetID] = dev
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"device": dev})

	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/devices/"):
		targetID := strings.TrimPrefix(r.URL.Path, "/v1/devices/")
		cp.mu.Lock()
		if dev, ok := cp.devices[targetID]; ok {
			now := time.Now().UTC()
			dev.RevokedAt = &now
			cp.devices[targetID] = dev
		}
		cp.policyVer++
		cp.disconnects = append(cp.disconnects, targetID)
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/relay/host-ticket":
		var in struct {
			DeviceID string `json:"deviceId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		now := time.Now().UTC()
		exp := now.Add(5 * time.Minute)
		cp.mu.Lock()
		node := cp.relayNode
		cp.mu.Unlock()
		tok, _ := relay.MintTicket(cp.signPriv, cp.kid, relay.TicketClaims{
			Issuer:    "lever-cloud",
			Subject:   in.DeviceID,
			Action:    "host",
			AccountID: cp.accountID,
			RelayID:   node.ID,
			Plan:      "free",
			IssuedAt:  now.Unix(),
			ExpiresAt: exp.Unix(),
			JWTID:     p.NewID(),
		})
		_ = json.NewEncoder(w).Encode(cloudclient.HostTicket{
			Ticket:    tok,
			ExpiresAt: exp,
			Relay:     node,
		})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/relay/connect-ticket":
		var in struct {
			ClientDeviceID string `json:"clientDeviceId"`
			TargetHostID   string `json:"targetHostId"`
			Protocol       string `json:"protocol"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		now := time.Now().UTC()
		exp := now.Add(2 * time.Minute)
		cp.mu.Lock()
		node := cp.relayNode
		cp.mu.Unlock()
		tok, _ := relay.MintTicket(cp.signPriv, cp.kid, relay.TicketClaims{
			Issuer:       "lever-cloud",
			Subject:      in.ClientDeviceID,
			Action:       "connect",
			AccountID:    cp.accountID,
			TargetHostID: in.TargetHostID,
			RelayID:      node.ID,
			Protocol:     in.Protocol,
			Plan:         "free",
			MaxBytes:     10 << 20,
			IssuedAt:     now.Unix(),
			ExpiresAt:    exp.Unix(),
			JWTID:        p.NewID(),
		})
		_ = json.NewEncoder(w).Encode(cloudclient.ConnectTicket{
			Ticket:    tok,
			ExpiresAt: exp,
			Relay:     node,
		})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/relay/usage":
		cp.mu.Lock()
		cp.usageReports++
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/push/deliver":
		var in struct {
			TargetDeviceID string         `json:"targetDeviceId"`
			Envelope       p.PushEnvelope `json:"envelope"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		cp.mu.Lock()
		cp.blindPushes = append(cp.blindPushes, in.Envelope)
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"delivered": true})

	case r.Method == http.MethodPut && r.URL.Path == "/v1/push/live-runs":
		var in struct {
			RunningCount   int `json:"runningCount"`
			WaitingCount   int `json:"waitingCount"`
			CompletedCount int `json:"completedCount"`
			FailedCount    int `json:"failedCount"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		cp.mu.Lock()
		cp.liveRuns = append(cp.liveRuns, map[string]int{
			"running":   in.RunningCount,
			"waiting":   in.WaitingCount,
			"completed": in.CompletedCount,
			"failed":    in.FailedCount,
		})
		cp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "dispatched": 1})

	default:
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
	}
}

func TestCloudControlPlaneEndorsementAndZeroCodeHandshake(t *testing.T) {
	ctx := t.Context()

	// 1. Start mock Lever Cloud control plane (Ed25519 JWKS + OTP + Devices + Endorsements + Tickets).
	const relayID = "relay-cloud-test-1"
	const relayInternalSecret = "relay-internal-secret-test"
	cp, cpSrv := newMockCloudControlPlane(t, relayID, relayInternalSecret)

	// 2. Start a real lever-relay in ModeCloud verifying EdDSA JWTs against the live control-plane JWKS!
	relaySrv, err := relay.New(relay.Config{
		Mode:               relay.ModeCloud,
		RelayID:            relayID,
		Region:             "local",
		ControlPlaneOrigin: cpSrv.URL,
		InternalToken:      relayInternalSecret,
		DropboxDir:         filepath.Join(t.TempDir(), "cloud-dropbox"),
	})
	if err != nil {
		t.Fatalf("relay.New(ModeCloud): %v", err)
	}
	if err := relaySrv.Start(ctx); err != nil {
		t.Fatalf("relay.Start(ModeCloud): %v", err)
	}
	defer relaySrv.Shutdown(context.Background())
	relayEndpoint, relayPin, closeRelay := startTestRelayTLS(t, relaySrv)
	defer closeRelay()
	cp.mu.Lock()
	cp.relayNode.Endpoint = relayEndpoint
	cp.mu.Unlock()

	// 3. Start Root Host A and Secondary Host B.
	appA, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer appA.Close()
	hostA := Start(appA, nil)
	defer hostA.Close()

	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES('agent-root',?)", store.JSON(model.Agent{ID: "agent-root", Name: "Root Agent"})); err != nil {
		t.Fatal(err)
	}
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES('chat-cloud-e2ee','agent-root',?)", store.JSON(model.Chat{ID: "chat-cloud-e2ee", AgentID: "agent-root", Title: "Cloud Zero-Code E2EE Chat"})); err != nil {
		t.Fatal(err)
	}

	appB, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer appB.Close()
	hostB := Start(appB, nil)
	defer hostB.Close()

	// 4. Sign in Host A via Email OTP -> auto-registered as Root device (no offline recoveryKey needed).
	if _, err := hostA.Manage(ctx, Management{
		Action: "cloud_email_start",
		Cloud:  &CloudManageInput{Email: "alice@example.com", ControlPlaneURL: cpSrv.URL},
	}); err != nil {
		t.Fatalf("hostA cloud_email_start: %v", err)
	}
	resA, err := hostA.Manage(ctx, Management{
		Action: "cloud_email_verify",
		Cloud: &CloudManageInput{
			Email:           "alice@example.com",
			Code:            "123456",
			ControlPlaneURL: cpSrv.URL,
			DeviceName:      "Alice MacBook Root",
			Role:            "workstation",
			RelayTLSPin:     relayPin,
		},
	})
	if err != nil {
		t.Fatalf("hostA cloud_email_verify: %v", err)
	}
	mapA, _ := resA.(map[string]any)
	if rk, ok := mapA["recoveryKey"]; ok && rk != "" {
		t.Fatalf("expected no recoveryKey on root device init, got %#v", rk)
	}

	// Wait for Root Host A to establish its Cloud Blind Relay tunnel.
	waitUntil(t, 6*time.Second, "Root Host A online on Cloud Relay", func() bool {
		return hostA.relayCloud.CloudStatus(ctx).Online
	})

	// 5. Sign in Host B -> registered as unendorsed secondary workstation.
	if _, err := hostB.Manage(ctx, Management{
		Action: "cloud_email_start",
		Cloud:  &CloudManageInput{Email: "alice@example.com", ControlPlaneURL: cpSrv.URL},
	}); err != nil {
		t.Fatalf("hostB cloud_email_start: %v", err)
	}
	if _, err := hostB.Manage(ctx, Management{
		Action: "cloud_email_verify",
		Cloud: &CloudManageInput{
			Email:           "alice@example.com",
			Code:            "123456",
			ControlPlaneURL: cpSrv.URL,
			DeviceName:      "Alice Linux Workstation",
			Role:            "workstation",
			RelayTLSPin:     relayPin,
		},
	}); err != nil {
		t.Fatalf("hostB cloud_email_verify: %v", err)
	}
	stB := hostB.relayCloud.CloudStatus(ctx)
	if stB.IsRoot || stB.Endorsed {
		t.Fatalf("expected secondary device Host B to start unendorsed, got isRoot=%v endorsed=%v", stB.IsRoot, stB.Endorsed)
	}

	// 6. Endorse Host B from Root Host A!
	if _, err := hostA.Manage(ctx, Management{
		Action: "cloud_endorse",
		Cloud:  &CloudManageInput{TargetDeviceID: appB.Store.DeviceID},
	}); err != nil {
		t.Fatalf("hostA cloud_endorse: %v", err)
	}

	// 7. Sync Host B -> verifies endorsement chain locally, runs zero-code POST /cloud-handshake
	// over Cloud Blind Relay to Host A, and saves Host A into remote_peers!
	if _, err := hostB.Manage(ctx, Management{Action: "cloud_sync"}); err != nil {
		t.Fatalf("hostB cloud_sync: %v", err)
	}
	waitUntil(t, 6*time.Second, "Host B zero-code cloud handshake to persist Host A in remote_peers", func() bool {
		var grant string
		return appB.Store.DB.QueryRowContext(ctx, "SELECT grant FROM remote_peers WHERE node_id=?", appA.Store.DeviceID).Scan(&grant) == nil && grant != ""
	})

	// 8. Verify Host B reads Host A's /peer/v1/overview E2EE over Cloud Blind Relay with LAN disabled!
	hostB.lanClient.SetLANAvailable(false)
	var rawMembership, grant, addr string
	if err := appB.Store.DB.QueryRowContext(ctx, "SELECT membership,grant,address FROM remote_peers WHERE node_id=?", appA.Store.DeviceID).Scan(&rawMembership, &grant, &addr); err != nil {
		t.Fatalf("load remote_peers: %v", err)
	}
	var membership p.Membership
	if err := json.Unmarshal([]byte(rawMembership), &membership); err != nil {
		t.Fatal(err)
	}
	_, hostBPriv, _, err := hostB.relayCloud.hostIdentity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := p.ClientState{
		Direct:      true,
		LANAddr:     addr,
		DirectGrant: grant,
		Key:         hostBPriv,
		Membership:  membership,
	}
	overviewBytes, err := readPeerOverview(t, hostB, st, appA.Store.DeviceID)
	if err != nil {
		t.Fatalf("OpenPeer over Cloud Blind Relay failed: %v", err)
	}
	if !bytes.Contains(overviewBytes, []byte("Cloud Zero-Code E2EE Chat")) {
		t.Fatalf("expected Host A cloud chat in E2EE overview, got: %s", string(overviewBytes))
	}

	// 8b. Verify pure Cloud Host (no local push.json) accepts Android non-hex FCM push registration
	// and sends a real end-to-end encrypted blind push through Lever Cloud on POST /peer/v1/push/test!
	sealKey := bytes.Repeat([]byte{0x42}, 32)
	pushRegBody, _ := json.Marshal(p.PushRegistration{
		Token:    "fcm_token:APA91bNonHexAndroidFCMToken1234567890",
		Key:      sealKey,
		Platform: "android",
		Locale:   "zh-CN",
	})
	putPushResp, err := hostB.lanClient.OpenPeer(ctx, st, appA.Store.DeviceID, http.MethodPut, "/peer/v1/push", pushRegBody, nil)
	if err != nil {
		t.Fatalf("PUT /peer/v1/push over Cloud Relay failed: %v", err)
	}
	putPushRaw, _ := io.ReadAll(putPushResp.Body)
	putPushResp.Body.Close()
	if putPushResp.StatusCode != http.StatusOK || !bytes.Contains(putPushRaw, []byte(`"available":true`)) {
		t.Fatalf("expected Cloud Host to accept Android FCM push registration, got %d: %s", putPushResp.StatusCode, string(putPushRaw))
	}
	testPushResp, err := hostB.lanClient.OpenPeer(ctx, st, appA.Store.DeviceID, http.MethodPost, "/peer/v1/push/test", nil, nil)
	if err != nil {
		t.Fatalf("POST /peer/v1/push/test over Cloud Relay failed: %v", err)
	}
	testPushRaw, _ := io.ReadAll(testPushResp.Body)
	testPushResp.Body.Close()
	if testPushResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from Cloud testPush, got %d: %s", testPushResp.StatusCode, string(testPushRaw))
	}
	cp.mu.Lock()
	pushedCount := len(cp.blindPushes)
	var lastEnv p.PushEnvelope
	if pushedCount > 0 {
		lastEnv = cp.blindPushes[pushedCount-1]
	}
	cp.mu.Unlock()
	if pushedCount == 0 {
		t.Fatalf("expected mock Lever Cloud /v1/push/deliver to receive sealed blind push envelope")
	}
	openedNotice, err := p.OpenPush(lastEnv.Payload, sealKey)
	if err != nil || openedNotice.Kind != "test" {
		t.Fatalf("failed to decrypt Cloud blind push envelope: notice=%+v err=%v", openedNotice, err)
	}

	// 8b2. Verify Cloud Host accepts platform="web" push registration (zero-knowledge browser Web Push)
	// and cloud_update_device enforces draining + renamed Host name dynamically over E2EE!
	webPushRegBody, _ := json.Marshal(p.PushRegistration{
		Token:    "web:" + appB.Store.DeviceID,
		Key:      sealKey,
		Platform: "web",
		Locale:   "zh-CN",
	})
	putWebPushResp, err := hostB.lanClient.OpenPeer(ctx, st, appA.Store.DeviceID, http.MethodPut, "/peer/v1/push", webPushRegBody, nil)
	if err != nil {
		t.Fatalf("PUT /peer/v1/push (web) failed: %v", err)
	}
	putWebPushRaw, _ := io.ReadAll(putWebPushResp.Body)
	putWebPushResp.Body.Close()
	if putWebPushResp.StatusCode != http.StatusOK {
		t.Fatalf("expected Cloud Host to accept web push registration, got %d: %s", putWebPushResp.StatusCode, string(putWebPushRaw))
	}

	drainingOn := true
	if _, err := hostA.Manage(ctx, Management{
		Action: "cloud_update_device",
		Cloud: &CloudManageInput{
			TargetDeviceID: appA.Store.DeviceID,
			DeviceName:     "Studio Host Renamed",
			Draining:       &drainingOn,
		},
	}); err != nil {
		t.Fatalf("cloud_update_device rename+drain failed: %v", err)
	}
	infoRaw, err := readPeerOverview(t, hostB, st, appA.Store.DeviceID)
	if err != nil {
		t.Fatalf("GET /peer/v1/overview after drain failed: %v", err)
	}
	if !bytes.Contains(infoRaw, []byte(`"Studio Host Renamed"`)) || !bytes.Contains(infoRaw, []byte(`"draining":true`)) {
		t.Fatalf("expected renamed + draining node descriptor in overview, got: %s", string(infoRaw))
	}
	msgResp, err := hostB.lanClient.OpenPeer(ctx, st, appA.Store.DeviceID, http.MethodPost, "/peer/v1/messages", []byte(`{"chatId":"chat-cloud-e2ee","text":"hi"}`), nil)
	if err != nil {
		t.Fatalf("POST /peer/v1/messages while draining failed: %v", err)
	}
	msgResp.Body.Close()
	if msgResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when host is draining, got %d", msgResp.StatusCode)
	}
	drainingOff := false
	if _, err := hostA.Manage(ctx, Management{
		Action: "cloud_update_device",
		Cloud: &CloudManageInput{
			TargetDeviceID: appA.Store.DeviceID,
			Draining:       &drainingOff,
		},
	}); err != nil {
		t.Fatalf("cloud_update_device clear drain failed: %v", err)
	}

	// 8c. Verify event-driven Cloud Live Activity reports active runs in <2s (not 15s polling!).
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES('sess-la-e2e','chat-cloud-e2ee','main',?)", `{"id":"sess-la-e2e","chatId":"chat-cloud-e2ee"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES('run-la-1','sess-la-e2e','chat-cloud-e2ee','agent-root','cmd-la-1','h1','running',?)", `{"id":"run-la-1","status":"running","startedAt":"2026-12-12T00:00:00Z"}`); err != nil {
		t.Fatal(err)
	}
	// Trigger store subscription notification just like real app.Store.Write does.
	_ = appA.Store.Write(ctx, func(_ *sql.Tx) error { return nil })
	waitUntil(t, 2500*time.Millisecond, "event-driven Cloud Live Activity report (<2.5s)", func() bool {
		cp.mu.Lock()
		defer cp.mu.Unlock()
		for _, lr := range cp.liveRuns {
			if lr["running"] >= 1 {
				return true
			}
		}
		return false
	})

	// 9. Revoke Host B from Host A -> verify immediate revocation rejects subsequent E2EE requests!
	if _, err := hostA.Manage(ctx, Management{
		Action: "cloud_revoke_device",
		Cloud:  &CloudManageInput{TargetDeviceID: appB.Store.DeviceID},
	}); err != nil {
		t.Fatalf("hostA cloud_revoke_device: %v", err)
	}
	if _, err := readPeerOverview(t, hostB, st, appA.Store.DeviceID); err == nil {
		t.Fatalf("expected revoked device Host B to be rejected by Host A")
	}
}

func TestCloudHostTunnelSurvivesTokenRefreshAndPolicyBump(t *testing.T) {
	ctx := t.Context()

	cp, _ := newMockCloudControlPlane(t, "relay-survive-1", "internal-tok")
	var requireRotated atomic.Bool
	var refreshCount atomic.Int32
	var offlinePresence atomic.Int32
	cpMux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/refresh":
			refreshCount.Add(1)
			now := time.Now().UTC()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": cloudclient.Account{ID: cp.accountID, Email: "alice@example.com", Status: "active"},
				"session": cloudclient.SessionTokens{
					SessionID:        "sess-2",
					AccessToken:      "cloud-access-rotated",
					RefreshToken:     "cloud-refresh-rotated",
					AccessExpiresAt:  now.Add(time.Hour),
					RefreshExpiresAt: now.Add(24 * time.Hour),
				},
			})
			return
		case r.Method == http.MethodPost && r.URL.Path == "/v1/devices/presence":
			var in struct {
				Online bool `json:"online"`
			}
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &in)
			if !in.Online {
				offlinePresence.Add(1)
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			if requireRotated.Load() && r.Header.Get("Authorization") != "Bearer cloud-access-rotated" {
				http.Error(w, `{"error":"expired access token"}`, http.StatusUnauthorized)
				return
			}
		}
		cp.serveHTTP(w, r)
	})
	cpSrv := httptest.NewServer(cpMux)
	defer cpSrv.Close()

	relaySrv, err := relay.New(relay.Config{
		Mode:               relay.ModeCloud,
		RelayID:            "relay-survive-1",
		Region:             "ap-northeast-1",
		ControlPlaneOrigin: cpSrv.URL,
		SigningKeys:        map[string]ed25519.PublicKey{cp.kid: cp.signPub},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := relaySrv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer relaySrv.Shutdown(context.Background())

	var hostTunnelUpgrades atomic.Int32
	baseHandler := relaySrv.Handler()
	countingHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/relay/v1/host" {
			hostTunnelUpgrades.Add(1)
		}
		baseHandler.ServeHTTP(w, r)
	})
	getCert, relayPin, err := relay.SelfSignedTLS(filepath.Join(t.TempDir(), "relay-tls.key"))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: countingHandler}
	go func() {
		_ = httpSrv.Serve(tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: getCert}))
	}()
	defer httpSrv.Close()
	cp.relayNode.Endpoint = "https://" + ln.Addr().String()

	appA, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer appA.Close()
	hostA := Start(appA, nil)
	defer hostA.Close()

	if _, err := hostA.Manage(ctx, Management{
		Action: "cloud_email_verify",
		Cloud: &CloudManageInput{
			ControlPlaneURL: cpSrv.URL,
			Email:           "alice@example.com",
			Code:            cp.otpCode,
			DeviceName:      "Survive Mac",
			RelayTLSPin:     relayPin,
		},
	}); err != nil {
		t.Fatalf("cloud_email_verify: %v", err)
	}
	waitUntil(t, 5*time.Second, "Host A online on Cloud Relay", func() bool {
		return hostA.relayCloud.CloudStatus(ctx).Online
	})
	if got := hostTunnelUpgrades.Load(); got != 1 {
		t.Fatalf("expected 1 initial host tunnel upgrade, got %d", got)
	}

	// Simulate AccessToken expiry (401 -> /v1/auth/refresh) AND PolicyVersion bump.
	requireRotated.Store(true)
	cp.mu.Lock()
	cp.policyVer++
	cp.mu.Unlock()
	if _, err := hostA.relayCloud.SyncCloudDevices(ctx); err != nil {
		t.Fatalf("SyncCloudDevices across token refresh failed: %v", err)
	}
	if got := refreshCount.Load(); got != 1 {
		t.Fatalf("expected 1 token refresh, got %d", got)
	}

	// Give relayCloudManager.run() time to react if it wrongly woke/restarted.
	time.Sleep(150 * time.Millisecond)

	if got := hostTunnelUpgrades.Load(); got != 1 {
		t.Fatalf("token refresh / policyVersion bump must NOT restart Cloud Relay tunnel, got %d upgrades", got)
	}
	if got := offlinePresence.Load(); got != 0 {
		t.Fatalf("token refresh must NOT report Host offline, got %d offline presence reports", got)
	}
	saved := hostA.relayCloud.loadCloudConfig(ctx)
	if saved.AccessToken != "cloud-access-rotated" || saved.RefreshToken != "cloud-refresh-rotated" || saved.PolicyVersion != cp.policyVer {
		t.Fatalf("expected rotated tokens and policyVersion persisted quietly, got %+v", saved)
	}
}
