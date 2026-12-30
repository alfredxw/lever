package main

import (
	"bytes"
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
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lever/internal/cloudclient"
	"lever/internal/multinode"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

type testRelayListener struct {
	hc *relay.HostConn
}

func (l *testRelayListener) Accept() (net.Conn, error) {
	inc, err := l.hc.AcceptStream()
	if err != nil {
		return nil, err
	}
	return inc.Conn, nil
}
func (l *testRelayListener) Close() error   { return l.hc.Close() }
func (l *testRelayListener) Addr() net.Addr { return testRelayAddr("relay") }

type testRelayAddr string

func (a testRelayAddr) Network() string { return "relay" }
func (a testRelayAddr) String() string  { return string(a) }

func TestMobileCoreStandaloneRelayFallbackAndDropbox(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// 1. Start a real standalone lever-relay with SPKI-pinned TLS + on-disk Dropbox.
	dropboxDir := filepath.Join(t.TempDir(), "dropbox")
	const secret = "mobile-e2ee-relay-secret-0123456789"
	r, err := relay.New(relay.Config{
		Mode:       relay.ModeStandalone,
		Secret:     secret,
		DropboxDir: dropboxDir,
	})
	if err != nil {
		t.Fatalf("relay.New: %v", err)
	}
	if err := r.Start(ctx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer r.Shutdown(context.Background())

	getCert, pin, err := relay.SelfSignedTLS(filepath.Join(t.TempDir(), "relay.key"))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn := tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: getCert})
	httpSrv := &http.Server{Handler: r.Handler()}
	go func() { _ = httpSrv.Serve(tlsLn) }()
	defer httpSrv.Close()
	relayEndpoint := "https://" + ln.Addr().String()

	// 2. Connect a simulated Lever Host over the Blind Relay serving Ed25519 TLS 1.3.
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hc, err := relay.DialHost(ctx, relay.DialOptions{
		Endpoint:  relayEndpoint,
		Ticket:    secret,
		DeviceID:  hostID,
		TLSConfig: p.PinnedTLSConfig(pin),
	})
	if err != nil {
		t.Fatalf("relay.DialHost: %v", err)
	}
	defer hc.Close()
	go func() { _ = hc.RunControlLoop(ctx, nil) }()

	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	now := time.Now()
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, hostPub, hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	hostSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/host":
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: p.Identity{ID: hostID, PublicKey: hostPub},
				Name:     "Relay MacBook",
				Platform: "darwin",
				Role:     p.Workstation,
				Online:   true,
			})
		case "/peer/v1/overview":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"chats":[{"id":"c-mob","title":"Mobile Relay E2EE"}]}`))
		default:
			http.NotFound(w, req)
		}
	})}
	hostTLSLn := tls.NewListener(&testRelayListener{hc: hc}, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	})
	go func() { _ = hostSrv.Serve(hostTLSLn) }()
	defer hostSrv.Close()

	// 3. Configure Mobile Go Core with a paired peer whose LAN address is dead (192.0.2.99),
	// plus standalone relay settings via /native/relay/config.
	c := newCore()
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
	acc := multinode.Accounts{
		ClientState: p.ClientState{
			Direct:       true,
			LANAddr:      "192.0.2.99:4779",
			LANAddrs:     []string{"192.0.2.99:4779"},
			DirectGrant:  grant,
			HostName:     "Relay MacBook",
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

	cfgBody, _ := json.Marshal(map[string]any{
		"enabled":  true,
		"endpoint": relayEndpoint,
		"secret":   secret,
		"tlsPin":   pin,
	})
	if _, _, err := c.request(0, http.MethodPut, "/native/relay/config", string(cfgBody)); err != nil {
		t.Fatalf("PUT /native/relay/config failed: %v", err)
	}
	getCfgRaw, _, err := c.request(0, http.MethodGet, "/native/relay/config", "")
	if err != nil {
		t.Fatalf("GET /native/relay/config failed: %v", err)
	}
	if !strings.Contains(string(getCfgRaw), `"enabled":true`) || !strings.Contains(string(getCfgRaw), `"hasSecret":true`) {
		t.Fatalf("unexpected relay config response: %s", string(getCfgRaw))
	}

	// 4. Disable LAN and verify Mobile Core falls back transparently to Blind Relay E2EE!
	c.lan.SetLANAvailable(false)
	devInfo, err := c.lan.HostInfo(ctx, acc.ClientState, hostID)
	if err != nil {
		t.Fatalf("mobile lanclient HostInfo over Blind Relay failed: %v", err)
	}
	if devInfo.ID != hostID || devInfo.Name != "Relay MacBook" {
		t.Fatalf("unexpected HostInfo: %+v", devInfo)
	}
	resp, err := c.lan.OpenPeer(ctx, acc.ClientState, hostID, http.MethodGet, "/peer/v1/overview", nil, nil)
	if err != nil {
		t.Fatalf("mobile lanclient OpenPeer over Blind Relay failed: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Contains(bodyBytes, []byte("Mobile Relay E2EE")) {
		t.Fatalf("expected Mobile Relay E2EE payload, got: %s", string(bodyBytes))
	}

	// 5. Upload an E2EE encrypted dropbox item from Mobile Core -> Host and verify Host can decrypt it!
	dropboxReqBody, _ := json.Marshal(map[string]any{
		"targetHostPub": []byte(hostPub),
		"kind":          "cursor",
		"payload":       json.RawMessage(`{"kind":"cursor","readMarks":[{"sessionId":"s-mob","sequence":9}]}`),
	})
	if _, _, err := c.request(0, http.MethodPost, "/native/relay/dropbox/"+hostID, string(dropboxReqBody)); err != nil {
		t.Fatalf("POST /native/relay/dropbox failed: %v", err)
	}

	// Pull from Relay as Host and decrypt using Host's Ed25519 private key + Controller's public key!
	httpCli := p.PinnedClient(pin)
	listReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, relayEndpoint+"/relay/v1/dropbox", nil)
	listReq.Header.Set("Authorization", "Bearer "+secret)
	listReq.Header.Set("X-Lever-Device-ID", hostID)
	listResp, err := httpCli.Do(listReq)
	if err != nil {
		t.Fatalf("list dropbox: %v", err)
	}
	var listed struct {
		Items []relay.DropboxItem `json:"items"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listed)
	listResp.Body.Close()
	if len(listed.Items) != 1 {
		t.Fatalf("expected 1 dropbox item, got %d", len(listed.Items))
	}

	getReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, relayEndpoint+"/relay/v1/dropbox/"+listed.Items[0].ID, nil)
	getReq.Header.Set("Authorization", "Bearer "+secret)
	getReq.Header.Set("X-Lever-Device-ID", hostID)
	getResp, err := httpCli.Do(getReq)
	if err != nil {
		t.Fatalf("get dropbox item: %v", err)
	}
	ciphertext, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if bytes.Contains(ciphertext, []byte("s-mob")) {
		t.Fatalf("mobile dropbox ciphertext leaked plaintext")
	}

	aad := []byte(ctrlID + "->" + hostID + ":cursor")
	plain, err := cloudclient.OpenDropboxPayload(hostPriv, ctrlPub, aad, ciphertext)
	if err != nil {
		t.Fatalf("Host failed to decrypt mobile dropbox payload: %v", err)
	}
	if !bytes.Contains(plain, []byte(`"s-mob"`)) {
		t.Fatalf("unexpected decrypted dropbox payload: %s", string(plain))
	}

	// 6. Disconnect Host so it is offline, then send a normal POST {space}/read request through Mobile Core:
	// Mobile Core must automatically seal and queue it into the Relay encrypted dropbox!
	_ = hostSrv.Close()
	_ = hc.Close()
	time.Sleep(100 * time.Millisecond)

	readBody, _ := json.Marshal(map[string]any{
		"deviceId": hostID,
		"items":    []p.ReadMark{{SessionID: "s-offline-auto", Sequence: 19}},
	})
	autoRes, autoSrc, err := c.request(0, http.MethodPost, acc.SpacePath()+"/read", string(readBody))
	if err != nil {
		t.Fatalf("expected automatic offline dropbox fallback on POST /read, got err=%v", err)
	}
	if autoSrc != "dropbox" || !strings.Contains(string(autoRes), `"via":"dropbox"`) {
		t.Fatalf("expected dropbox source and queued response, got src=%q raw=%s", autoSrc, string(autoRes))
	}

	// Mobile sends sync mutations through the normal node route. A relay
	// acceptance must not masquerade as a Host acknowledgement.
	const offlineBatch = `{"mutations":[{"id":9,"kind":"clear","sessionId":"s-offline-auto","sequence":19,"markRead":true}]}`
	queued, source, err := c.request(0, http.MethodPost, "/api/nodes/"+hostID+"/sync/mutations", offlineBatch)
	if err != nil || source != "dropbox" || !bytes.Contains(queued, []byte(`"queued":true`)) || bytes.Contains(queued, []byte("lastMutationId")) {
		t.Fatalf("expected an unconfirmed offline mutation, got source=%q raw=%s err=%v", source, queued, err)
	}

	// 7. Plain stateful mailbox writes MUST NOT silently return synthetic 200 {"queued":true,"via":"dropbox"}.
	if raw, src, err := c.request(0, http.MethodPut, "/api/nodes/"+hostID+"/tasks/organization", `{"pinnedProjectIds":["p1"]}`); err == nil || src == "dropbox" {
		t.Fatalf("expected unopted PUT /tasks/organization to fail when host offline, got raw=%s src=%q err=%v", string(raw), src, err)
	}

	// 8. Explicit /native/offline-request with allowDropbox=true returns source="dropbox",
	// populates msgId, and replaces earlier un-drained blobs for the same note via ReplaceKey.
	noteID := "44444444-4444-4444-8444-444444444444"
	sendOfflineNote := func(dropboxID, markdown string) {
		t.Helper()
		noteBody, _ := json.Marshal(map[string]any{
			"id":         noteID,
			"title":      "Subway Note",
			"version":    "v0",
			"markdown":   markdown,
			"mutationId": dropboxID,
		})
		reqPayload, _ := json.Marshal(map[string]any{
			"method":       http.MethodPut,
			"path":         "/api/nodes/" + hostID + "/tasks/notes/" + noteID,
			"body":         string(noteBody),
			"allowDropbox": true,
			"dropboxId":    dropboxID,
		})
		raw, src, err := c.request(0, http.MethodPost, "/native/offline-request", string(reqPayload))
		if err != nil {
			t.Fatalf("offline-request %s failed: %v", dropboxID, err)
		}
		if src != "dropbox" || !strings.Contains(string(raw), `"via":"dropbox"`) {
			t.Fatalf("expected dropbox source and payload for %s, got src=%q raw=%s", dropboxID, src, string(raw))
		}
	}
	sendOfflineNote("mob-mut-1", "first offline draft")
	sendOfflineNote("mob-mut-2", "final offline draft")

	listReq2, _ := http.NewRequestWithContext(ctx, http.MethodGet, relayEndpoint+"/relay/v1/dropbox", nil)
	listReq2.Header.Set("Authorization", "Bearer "+secret)
	listReq2.Header.Set("X-Lever-Device-ID", hostID)
	listResp2, err := httpCli.Do(listReq2)
	if err != nil {
		t.Fatalf("list dropbox after mobile offline-request: %v", err)
	}
	var listed2 struct {
		Items []relay.DropboxItem `json:"items"`
	}
	_ = json.NewDecoder(listResp2.Body).Decode(&listed2)
	listResp2.Body.Close()

	var mailboxItems []relay.DropboxItem
	for _, it := range listed2.Items {
		if it.Kind == "mailbox" {
			mailboxItems = append(mailboxItems, it)
		}
	}
	if len(mailboxItems) != 1 || mailboxItems[0].ReplaceKey == "" {
		t.Fatalf("expected 1 replaced mailbox item with ReplaceKey, got %+v", mailboxItems)
	}
	getReq2, _ := http.NewRequestWithContext(ctx, http.MethodGet, relayEndpoint+"/relay/v1/dropbox/"+mailboxItems[0].ID, nil)
	getReq2.Header.Set("Authorization", "Bearer "+secret)
	getReq2.Header.Set("X-Lever-Device-ID", hostID)
	getResp2, err := httpCli.Do(getReq2)
	if err != nil {
		t.Fatalf("get replaced mailbox blob: %v", err)
	}
	ct2, _ := io.ReadAll(getResp2.Body)
	getResp2.Body.Close()
	plain2, err := cloudclient.OpenDropboxPayload(hostPriv, ctrlPub, []byte(ctrlID+"->"+hostID+":mailbox"), ct2)
	if err != nil {
		t.Fatalf("decrypt replaced mailbox blob: %v", err)
	}
	var env2 struct {
		MessageID string          `json:"msgId"`
		Method    string          `json:"method"`
		Path      string          `json:"path"`
		Body      json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(plain2, &env2); err != nil {
		t.Fatalf("unmarshal mailbox envelope: %v", err)
	}
	if env2.MessageID != "mob-mut-2" || !strings.Contains(string(env2.Body), "final offline draft") {
		t.Fatalf("expected latest replaced draft with msgId=mob-mut-2, got %+v body=%s", env2, string(env2.Body))
	}

	// 9. Offline DELETE /tasks/issues/{id} with empty body ("") must marshal and enqueue cleanly.
	issueID := "55555555-5555-4555-8555-555555555555"
	deleteReqPayload, _ := json.Marshal(map[string]any{
		"method":       http.MethodDelete,
		"path":         "/api/nodes/" + hostID + "/tasks/issues/" + issueID,
		"body":         "",
		"allowDropbox": true,
		"dropboxId":    "mob-del-issue-1",
	})
	delRaw, delSrc, err := c.request(0, http.MethodPost, "/native/offline-request", string(deleteReqPayload))
	if err != nil {
		t.Fatalf("offline DELETE /tasks/issues/{id} failed: %v", err)
	}
	if delSrc != "dropbox" || !strings.Contains(string(delRaw), `"via":"dropbox"`) {
		t.Fatalf("expected dropbox source for empty-body DELETE, got src=%q raw=%s", delSrc, string(delRaw))
	}

	listReq3, _ := http.NewRequestWithContext(ctx, http.MethodGet, relayEndpoint+"/relay/v1/dropbox", nil)
	listReq3.Header.Set("Authorization", "Bearer "+secret)
	listReq3.Header.Set("X-Lever-Device-ID", hostID)
	listResp3, err := httpCli.Do(listReq3)
	if err != nil {
		t.Fatalf("list dropbox after empty-body DELETE: %v", err)
	}
	var listed3 struct {
		Items []relay.DropboxItem `json:"items"`
	}
	_ = json.NewDecoder(listResp3.Body).Decode(&listed3)
	listResp3.Body.Close()

	var foundDelete bool
	for _, it := range listed3.Items {
		if it.Kind != "mailbox" {
			continue
		}
		getReq3, _ := http.NewRequestWithContext(ctx, http.MethodGet, relayEndpoint+"/relay/v1/dropbox/"+it.ID, nil)
		getReq3.Header.Set("Authorization", "Bearer "+secret)
		getReq3.Header.Set("X-Lever-Device-ID", hostID)
		getResp3, err := httpCli.Do(getReq3)
		if err != nil {
			t.Fatalf("get mailbox blob %s: %v", it.ID, err)
		}
		ct3, _ := io.ReadAll(getResp3.Body)
		getResp3.Body.Close()
		plain3, err := cloudclient.OpenDropboxPayload(hostPriv, ctrlPub, []byte(ctrlID+"->"+hostID+":mailbox"), ct3)
		if err != nil {
			t.Fatalf("decrypt mailbox blob %s: %v", it.ID, err)
		}
		var env3 struct {
			MessageID string          `json:"msgId"`
			Method    string          `json:"method"`
			Path      string          `json:"path"`
			Body      json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(plain3, &env3); err != nil {
			t.Fatalf("unmarshal mailbox blob %s: %v", it.ID, err)
		}
		if env3.MessageID == "mob-del-issue-1" {
			if env3.Method != http.MethodDelete || env3.Path != "/tasks/issues/"+issueID || len(env3.Body) != 0 {
				t.Fatalf("unexpected decrypted DELETE envelope: %+v body=%q", env3, string(env3.Body))
			}
			foundDelete = true
		}
	}
	if !foundDelete {
		t.Fatalf("expected encrypted DELETE /tasks/issues/%s envelope in dropbox", issueID)
	}
}

func TestMobileCoreCloudEmailLoginAndLogout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		now := time.Now().UTC()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/email/start":
			_ = json.NewEncoder(w).Encode(map[string]any{"challengeId": "ch-mob", "expiresIn": 300})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/email/verify":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      cloudclient.Account{ID: "acc-mob", Email: "bob@example.com", Status: "active"},
				"session":      cloudclient.SessionTokens{SessionID: "s1", AccessToken: "at-mob", RefreshToken: "rt-mob", AccessExpiresAt: now.Add(time.Hour), RefreshExpiresAt: now.Add(24 * time.Hour)},
				"entitlements": cloudclient.Entitlements{AccountID: "acc-mob", Plan: "free", Status: "active"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/devices":
			var in struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Platform  string `json:"platform"`
				Role      string `json:"role"`
				PublicKey []byte `json:"publicKey"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device":   cloudclient.Device{ID: in.ID, AccountID: "acc-mob", Name: in.Name, Platform: in.Platform, Role: in.Role, PublicKey: in.PublicKey, IsRoot: true},
				"endorsed": true,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      cloudclient.Account{ID: "acc-mob", Email: "bob@example.com", Status: "active"},
				"entitlements": cloudclient.Entitlements{AccountID: "acc-mob", Plan: "free", Status: "active"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"devices": []cloudclient.Device{
					{ID: "peer-mac-1", AccountID: "acc-mob", Name: "MacBook", Platform: "darwin", Role: "workstation", PublicKey: bytes.Repeat([]byte{7}, 32)},
				},
				"policyVersion": 1,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/devices/peer-mac-1/endorse":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device": cloudclient.Device{ID: "peer-mac-1", AccountID: "acc-mob", Name: "MacBook", Platform: "darwin", Role: "workstation"},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/devices/peer-mac-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/account/reset-root":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device":   cloudclient.Device{ID: "recovered-mob", AccountID: "acc-mob", Name: "Bob iPhone", Platform: "ios", Role: "controller", PublicKey: bytes.Repeat([]byte{9}, 32), IsRoot: true},
				"endorsed": true,
			})
		case r.Method == http.MethodDelete && (r.URL.Path == "/v1/push/live-activity-start" || r.URL.Path == "/v1/push/live-activity"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/logout":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := newCore()
	startBody, _ := json.Marshal(map[string]any{"email": "bob@example.com", "controlPlaneUrl": srv.URL})
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/email/start", string(startBody)); err != nil {
		t.Fatalf("cloud email start: %v", err)
	}
	verifyBody, _ := json.Marshal(map[string]any{"email": "bob@example.com", "code": "654321", "controlPlaneUrl": srv.URL, "deviceName": "Bob iPhone"})
	verifyRaw, _, err := c.request(0, http.MethodPost, "/native/cloud/email/verify", string(verifyBody))
	if err != nil {
		t.Fatalf("cloud email verify: %v", err)
	}
	if !strings.Contains(string(verifyRaw), `"isRoot":true`) || strings.Contains(string(verifyRaw), "recoveryKey") {
		t.Fatalf("expected root registration without recoveryKey, got: %s", string(verifyRaw))
	}
	statusRaw, _, err := c.request(0, http.MethodGet, "/native/cloud/status", "")
	if err != nil {
		t.Fatalf("cloud status: %v", err)
	}
	if !strings.Contains(string(statusRaw), `"signedIn":true`) || !strings.Contains(string(statusRaw), `"isRoot":true`) {
		t.Fatalf("unexpected cloud status: %s", string(statusRaw))
	}
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/endorse", `{"targetDeviceId":"peer-mac-1"}`); err != nil {
		t.Fatalf("cloud endorse: %v", err)
	}
	if _, _, err := c.request(0, http.MethodDelete, "/native/cloud/devices/peer-mac-1", ""); err != nil {
		t.Fatalf("cloud revoke: %v", err)
	}
	recRaw, _, err := c.request(0, http.MethodPost, "/native/cloud/reset-root", `{}`)
	if err != nil || !strings.Contains(string(recRaw), `"isRoot":true`) || strings.Contains(string(recRaw), "recoveryKey") {
		t.Fatalf("cloud reset-root failed: raw=%s err=%v", string(recRaw), err)
	}
	if _, _, err := c.request(0, http.MethodDelete, "/native/cloud/push/live-activity-start", ""); err != nil {
		t.Fatalf("delete live-activity-start: %v", err)
	}
	if _, _, err := c.request(0, http.MethodDelete, "/native/cloud/push/live-activity", `{"activityId":"a1"}`); err != nil {
		t.Fatalf("delete live-activity: %v", err)
	}
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/logout", ""); err != nil {
		t.Fatalf("cloud logout: %v", err)
	}
	statusAfter, _, err := c.request(0, http.MethodGet, "/native/cloud/status", "")
	if err != nil {
		t.Fatalf("cloud status after logout: %v", err)
	}
	if !strings.Contains(string(statusAfter), `"signedIn":false`) {
		t.Fatalf("expected signedIn=false after logout, got: %s", string(statusAfter))
	}
}

func TestMobileDialRelayPeerPreservesCloudError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"cloud token revoked"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := newCore()
	if err := c.saveMobileCloudConfig(mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: srv.URL,
		AccountID:       "acc-1",
		AccessToken:     "expired-tok",
		Registered:      true,
		Endorsed:        true,
	}); err != nil {
		t.Fatal(err)
	}

	_, err := c.dialRelayPeer(t.Context(), "target-host-1", p.RelayAddrPrefix+"target-host-1")
	if err == nil {
		t.Fatal("expected dialRelayPeer to fail")
	}
	if !strings.Contains(err.Error(), "cloud token revoked") {
		t.Fatalf("expected real Cloud error to be preserved, got: %v", err)
	}
}

func TestMobileCoreCloudOAuthAndAppleNative(t *testing.T) {
	var lastChallenge string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		now := time.Now().UTC()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/providers":
			_ = json.NewEncoder(w).Encode(cloudclient.AuthProvidersResult{
				EmailOTP: true,
				OAuth: []cloudclient.AuthProviderInfo{
					{ID: "google", Name: "Google", WebFlow: true},
					{ID: "github", Name: "GitHub", WebFlow: true},
					{ID: "apple", Name: "Apple", WebFlow: true, NativeIOS: true},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/oauth/google/start":
			var in cloudclient.OAuthStartInput
			_ = json.NewDecoder(r.Body).Decode(&in)
			lastChallenge = in.CodeChallenge
			if in.HandoffMode != "redirect" || in.ReturnURL != "leverdevice://oauth-callback" || in.CodeChallenge == "" {
				http.Error(w, `{"error":"invalid mobile oauth start"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(cloudclient.OAuthStartResult{
				LoginID:     "mob-login-1",
				Provider:    "google",
				AuthURL:     "https://accounts.google.com/o/oauth2/v2/auth?state=mob1",
				HandoffMode: "redirect",
				ExpiresAt:   now.Add(5 * time.Minute),
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/oauth/exchange":
			var in struct {
				Code         string `json:"code"`
				CodeVerifier string `json:"codeVerifier"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Code != "ex-code-1" || in.CodeVerifier == "" || lastChallenge == "" {
				http.Error(w, `{"error":"invalid exchange"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(cloudclient.OAuthCompletionResult{
				Status:       "completed",
				Intent:       "login",
				Provider:     "google",
				Account:      &cloudclient.Account{ID: "acc-mob-oauth", Email: "alice@example.com", Status: "active"},
				Session:      &cloudclient.SessionTokens{SessionID: "s1", AccessToken: "at-mob-g", RefreshToken: "rt-mob-g", AccessExpiresAt: now.Add(time.Hour), RefreshExpiresAt: now.Add(24 * time.Hour)},
				Entitlements: &cloudclient.Entitlements{AccountID: "acc-mob-oauth", Plan: "free", Status: "active"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/oauth/apple/native":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			switch in["intent"] {
			case "link":
				if r.Header.Get("Authorization") != "Bearer at-mob-g" || r.Header.Get("X-Lever-Device-ID") == "" || r.Header.Get("X-Lever-Signature") == "" {
					http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
					return
				}
				if in["displayName"] != "" {
					http.Error(w, `{"error":"link must not send displayName"}`, http.StatusBadRequest)
					return
				}
				if in["idToken"] == "bad-server-login-resp" {
					_ = json.NewEncoder(w).Encode(cloudclient.AuthResult{
						Account: cloudclient.Account{ID: "acc-orphan", Email: "orphan@example.com", Status: "active"},
						Session: cloudclient.SessionTokens{SessionID: "s-bad", AccessToken: "at-orphan", RefreshToken: "rt-orphan"},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":       true,
					"intent":   "link",
					"provider": "apple",
					"email":    "ios-apple@example.com",
				})
			case "reauth":
				if r.Header.Get("Authorization") != "Bearer at-mob-g" || r.Header.Get("X-Lever-Signature") != "" {
					http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
					return
				}
				if in["displayName"] != "" {
					http.Error(w, `{"error":"reauth must not send displayName"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":               true,
					"intent":           "reauth",
					"provider":         "apple",
					"freshPrimaryAuth": true,
				})
			default:
				http.Error(w, `{"error":"unexpected apple native intent"}`, http.StatusBadRequest)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v1/devices":
			if r.Header.Get("Authorization") != "Bearer at-mob-g" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			var in struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Platform  string `json:"platform"`
				Role      string `json:"role"`
				PublicKey []byte `json:"publicKey"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device":   cloudclient.Device{ID: in.ID, AccountID: "acc-mob-oauth", Name: in.Name, Platform: in.Platform, Role: in.Role, PublicKey: in.PublicKey, IsRoot: true},
				"endorsed": true,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			if r.Header.Get("Authorization") != "Bearer at-mob-g" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      cloudclient.Account{ID: "acc-mob-oauth", Email: "alice@example.com", Status: "active"},
				"entitlements": cloudclient.Entitlements{AccountID: "acc-mob-oauth", Plan: "free", Status: "active"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			if r.Header.Get("Authorization") != "Bearer at-mob-g" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []cloudclient.Device{}, "policyVersion": 1})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/identities":
			if r.Header.Get("Authorization") != "Bearer at-mob-g" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"identities": []cloudclient.AuthIdentity{
					{Provider: "google", Email: "alice@example.com"},
					{Provider: "apple", Email: "ios-apple@example.com"},
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/auth/identities/apple":
			if r.Header.Get("Authorization") != "Bearer at-mob-g" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newCore()
	provRaw, _, err := c.request(0, http.MethodGet, "/native/cloud/providers?controlPlaneUrl="+srv.URL, "")
	if err != nil || !strings.Contains(string(provRaw), `"nativeIos":true`) {
		t.Fatalf("providers failed: raw=%s err=%v", string(provRaw), err)
	}

	startBody, _ := json.Marshal(map[string]any{"provider": "google", "controlPlaneUrl": srv.URL})
	startRaw, _, err := c.request(0, http.MethodPost, "/native/cloud/oauth/start", string(startBody))
	if err != nil || !strings.Contains(string(startRaw), "mob-login-1") {
		t.Fatalf("oauth start failed: raw=%s err=%v", string(startRaw), err)
	}

	// Simulate Android process restart clearing in-memory pendingOAuth map: keystore fallback must still succeed!
	c.oauthMu.Lock()
	c.pendingOAuth = nil
	c.oauthMu.Unlock()

	exRaw, _, err := c.request(0, http.MethodPost, "/native/cloud/oauth/exchange", `{"code":"ex-code-1","loginId":"mob-login-1","deviceName":"Pixel 9"}`)
	if err != nil || !strings.Contains(string(exRaw), `"isRoot":true`) || strings.Contains(string(exRaw), "recoveryKey") {
		t.Fatalf("oauth exchange failed: raw=%s err=%v", string(exRaw), err)
	}

	// Link Apple via native iOS route while signed in.
	linkRaw, _, err := c.request(0, http.MethodPost, "/native/cloud/oauth/apple/native", `{"idToken":"tok","authorizationCode":"ac","rawNonce":"rn","intent":"link"}`)
	if err != nil || !strings.Contains(string(linkRaw), `"intent":"link"`) || !strings.Contains(string(linkRaw), `"email":"ios-apple@example.com"`) {
		t.Fatalf("apple native link failed: raw=%s err=%v", string(linkRaw), err)
	}

	// Reauth Apple via native iOS route while signed in.
	reauthRaw, _, err := c.request(0, http.MethodPost, "/native/cloud/oauth/apple/native", `{"idToken":"tok","authorizationCode":"ac","rawNonce":"rn","intent":"reauth"}`)
	if err != nil || !strings.Contains(string(reauthRaw), `"intent":"reauth"`) || !strings.Contains(string(reauthRaw), `"freshPrimaryAuth":true`) {
		t.Fatalf("apple native reauth failed: raw=%s err=%v", string(reauthRaw), err)
	}

	// Unexpected login-shaped response during link must fail visibly and never poison tokens.
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/oauth/apple/native", `{"idToken":"bad-server-login-resp","authorizationCode":"ac","rawNonce":"rn","intent":"link"}`); err == nil {
		t.Fatal("expected error when server returns login payload for link intent")
	}

	// Status includes identities (authenticated as original at-mob-g), and unlink works.
	statusRaw, _, err := c.request(0, http.MethodGet, "/native/cloud/status", "")
	if err != nil || !strings.Contains(string(statusRaw), `"identities"`) {
		t.Fatalf("cloud status missing identities: raw=%s err=%v", string(statusRaw), err)
	}
	if cfg := c.loadMobileCloudConfig(); cfg.AccountID != "acc-mob-oauth" || cfg.Email != "alice@example.com" || cfg.AccessToken != "at-mob-g" {
		t.Fatalf("expected original account preserved after apple link/reauth, got %+v", cfg)
	}
	if _, _, err := c.request(0, http.MethodDelete, "/native/cloud/identities/apple", ""); err != nil {
		t.Fatalf("unlink apple failed: %v", err)
	}
}

func TestMobileCoreAppleNativeLoginAndAccountIDGuards(t *testing.T) {
	var (
		mu             sync.Mutex
		seenAppleBody  map[string]string
		meAccountID    = "acc-apple-1"
		meEmail        = "ada@example.com"
		meDisplayName  = "Ada Lovelace"
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		now := time.Now().UTC()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/oauth/apple/native":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if r.Header.Get("Authorization") != "" {
				http.Error(w, `{"error":"login must not send bearer"}`, http.StatusBadRequest)
				return
			}
			mu.Lock()
			seenAppleBody = in
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(cloudclient.OAuthCompletionResult{
				Account: &cloudclient.Account{
					ID:          "acc-apple-1",
					Email:       "ada@example.com",
					DisplayName: in["displayName"],
					Status:      "active",
				},
				Session: &cloudclient.SessionTokens{
					SessionID:        "s-apple-1",
					AccessToken:      "at-apple-1",
					RefreshToken:     "rt-apple-1",
					AccessExpiresAt:  now.Add(time.Hour),
					RefreshExpiresAt: now.Add(24 * time.Hour),
				},
				Entitlements: &cloudclient.Entitlements{AccountID: "acc-apple-1", Plan: "free", Status: "active"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/devices":
			var in struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Platform  string `json:"platform"`
				Role      string `json:"role"`
				PublicKey []byte `json:"publicKey"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device":   cloudclient.Device{ID: in.ID, AccountID: "acc-apple-1", Name: in.Name, Platform: in.Platform, Role: in.Role, PublicKey: in.PublicKey, IsRoot: true},
				"endorsed": true,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			mu.Lock()
			acc := cloudclient.Account{ID: meAccountID, Email: meEmail, DisplayName: meDisplayName, Status: "active"}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      acc,
				"entitlements": cloudclient.Entitlements{AccountID: acc.ID, Plan: "free", Status: "active"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []cloudclient.Device{}, "policyVersion": 1})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newCore()
	// 1. Native iOS Apple login preserves real displayName (not literal "login") and sends intent="login".
	loginBody, _ := json.Marshal(map[string]any{
		"idToken":           "apple-id-tok",
		"authorizationCode": "apple-auth-code",
		"rawNonce":          "apple-nonce",
		"displayName":       "Ada Lovelace",
		"deviceName":        "Ada iPhone",
		"controlPlaneUrl":   srv.URL,
		"intent":            "login",
	})
	raw, _, err := c.request(0, http.MethodPost, "/native/cloud/oauth/apple/native", string(loginBody))
	if err != nil {
		t.Fatalf("apple native login failed: %v", err)
	}
	if !strings.Contains(string(raw), `"displayName":"Ada Lovelace"`) {
		t.Fatalf("expected displayName preserved in login response, got %s", string(raw))
	}
	mu.Lock()
	gotIntent, gotDisplayName := seenAppleBody["intent"], seenAppleBody["displayName"]
	mu.Unlock()
	if gotIntent != "login" || gotDisplayName != "Ada Lovelace" {
		t.Fatalf("unexpected upstream payload: intent=%q displayName=%q", gotIntent, gotDisplayName)
	}
	cfg := c.loadMobileCloudConfig()
	if cfg.AccountID != "acc-apple-1" || cfg.DisplayName != "Ada Lovelace" || cfg.AccessToken != "at-apple-1" {
		t.Fatalf("unexpected persisted config after apple login: %+v", cfg)
	}

	// 2. OnTokensRefreshed must ignore tokens belonging to a different AccountID.
	cli, err := c.mobileCloudClient(cfg)
	if err != nil {
		t.Fatalf("mobileCloudClient: %v", err)
	}
	cli.OnTokensRefreshed(
		cloudclient.Account{ID: "acc-hijack", Email: "hijack@example.com", DisplayName: "link"},
		cloudclient.SessionTokens{AccessToken: "at-hijack", RefreshToken: "rt-hijack"},
	)
	afterRefresh := c.loadMobileCloudConfig()
	if afterRefresh.AccountID != "acc-apple-1" || afterRefresh.AccessToken != "at-apple-1" || afterRefresh.Email != "ada@example.com" || afterRefresh.DisplayName != "Ada Lovelace" {
		t.Fatalf("OnTokensRefreshed overwrote config with mismatched account: %+v", afterRefresh)
	}

	// 3. GET /native/cloud/status must ignore /v1/me profile for a mismatched AccountID.
	mu.Lock()
	meAccountID = "acc-hijack"
	meEmail = "hijack@example.com"
	meDisplayName = "link"
	mu.Unlock()
	statusRaw, _, err := c.request(0, http.MethodGet, "/native/cloud/status?scope=summary", "")
	if err != nil {
		t.Fatalf("cloud status failed: %v", err)
	}
	if !strings.Contains(string(statusRaw), "cloud session account mismatch") {
		t.Fatalf("expected account mismatch error in status response, got %s", string(statusRaw))
	}
	afterStatus := c.loadMobileCloudConfig()
	if afterStatus.Email != "ada@example.com" || afterStatus.DisplayName != "Ada Lovelace" {
		t.Fatalf("status /v1/me overwrote keychain with mismatched account profile: %+v", afterStatus)
	}
}

func TestMobileCloudInviteQRPairEndToEnd(t *testing.T) {
	var (
		mu         sync.Mutex
		invID      = "11111111-1111-4111-8111-111111111111"
		secHash    string
		status     = "pending"
		pollSecret = "invite-poll-sec"
		joiner     cloudclient.DeviceInviteJoiner
		rootPub    = bytes.Repeat([]byte{0xAA}, 32)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/device-invite":
			var in struct {
				ServerSecretHash string `json:"serverSecretHash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			secHash = in.ServerSecretHash
			status = "pending"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"inviteId":  invID,
				"expiresAt": time.Now().UTC().Add(5 * time.Minute),
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/device-invite/"+invID+"/claim":
			var in struct {
				ServerSecret string `json:"serverSecret"`
				DeviceID     string `json:"deviceId"`
				DeviceName   string `json:"deviceName"`
				Platform     string `json:"platform"`
				Role         string `json:"role"`
				PublicKey    []byte `json:"publicKey"`
				ClaimMAC     []byte `json:"claimMac"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if secHash == "" {
				http.Error(w, `{"error":"missing hash"}`, http.StatusBadRequest)
				return
			}
			joiner = cloudclient.DeviceInviteJoiner{
				DeviceID:   in.DeviceID,
				DeviceName: in.DeviceName,
				Platform:   in.Platform,
				Role:       in.Role,
				PublicKey:  in.PublicKey,
				ClaimMAC:   in.ClaimMAC,
			}
			status = "claimed"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"pollSecret": pollSecret,
				"expiresAt":  time.Now().UTC().Add(5 * time.Minute),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/device-invite/"+invID:
			var jp *cloudclient.DeviceInviteJoiner
			if status == "claimed" {
				cp := joiner
				jp = &cp
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"inviteId":  invID,
				"status":    status,
				"expiresAt": time.Now().UTC().Add(5 * time.Minute),
				"joiner":    jp,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/device-invite/"+invID+"/approve":
			status = "approved"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"device": cloudclient.Device{
					ID:        joiner.DeviceID,
					AccountID: "acc-inv",
					Name:      joiner.DeviceName,
					Platform:  joiner.Platform,
					Role:      joiner.Role,
					PublicKey: joiner.PublicKey,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/device-invite/"+invID+"/poll":
			if r.Header.Get("X-Lever-Poll-Secret") != pollSecret {
				http.Error(w, `{"error":"bad secret"}`, http.StatusUnauthorized)
				return
			}
			if status != "approved" {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": status})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "approved",
				"account": cloudclient.Account{ID: "acc-inv", Email: "inv@example.com", Status: "active"},
				"session": cloudclient.SessionTokens{
					SessionID:        "sess-inv",
					AccessToken:      "acc-tok-inv",
					RefreshToken:     "ref-tok-inv",
					AccessExpiresAt:  time.Now().UTC().Add(24 * time.Hour),
					RefreshExpiresAt: time.Now().UTC().Add(720 * time.Hour),
				},
				"entitlements": cloudclient.Entitlements{AccountID: "acc-inv", Plan: "pro", Status: "active"},
				"device": cloudclient.Device{
					ID:        joiner.DeviceID,
					AccountID: "acc-inv",
					Name:      joiner.DeviceName,
					Platform:  joiner.Platform,
					Role:      joiner.Role,
					PublicKey: joiner.PublicKey,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []cloudclient.Device{}, "policyVersion": 1})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      cloudclient.Account{ID: "acc-inv", Email: "inv@example.com", Status: "active"},
				"entitlements": cloudclient.Entitlements{AccountID: "acc-inv", Plan: "pro", Status: "active"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	inviter := newCore()
	if err := inviter.saveMobileCloudConfig(mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: srv.URL,
		Email:           "inv@example.com",
		AccountID:       "acc-inv",
		AccessToken:     "inviter-tok",
		RefreshToken:    "inviter-ref",
		Registered:      true,
		IsRoot:          true,
		Endorsed:        true,
		PinnedRootPub:   rootPub,
	}); err != nil {
		t.Fatalf("save inviter config: %v", err)
	}

	startRaw, _, err := inviter.request(0, http.MethodPost, "/native/cloud/invite/start", `{"deviceName":"Inviter iPhone"}`)
	if err != nil {
		t.Fatalf("invite start: %v", err)
	}
	var started struct {
		InviteID string `json:"inviteId"`
		QRLink   string `json:"qrLink"`
	}
	if err := json.Unmarshal(startRaw, &started); err != nil || !isValidPairLink(started.QRLink) {
		t.Fatalf("invalid invite start payload: %s err=%v", string(startRaw), err)
	}

	joinerCore := newCore()
	joinDone := make(chan error, 1)
	go func() {
		joinDone <- joinerCore.pair(started.QRLink, "New iPhone")
	}()

	// Inviter polls until it observes claim, verifies MAC, and approves.
	deadline := time.Now().Add(5 * time.Second)
	approved := false
	for time.Now().Before(deadline) {
		pollRaw, _, err := inviter.request(0, http.MethodPost, "/native/cloud/invite/poll", `{"inviteId":"`+started.InviteID+`"}`)
		if err != nil {
			t.Fatalf("invite poll: %v", err)
		}
		if strings.Contains(string(pollRaw), `"approved"`) {
			approved = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !approved {
		t.Fatal("inviter never approved claimed invite")
	}
	if err := <-joinDone; err != nil {
		t.Fatalf("joiner pair(cloud-invite) failed: %v", err)
	}
	jcfg := joinerCore.loadMobileCloudConfig()
	if !jcfg.Enabled || !jcfg.Endorsed || jcfg.Email != "inv@example.com" || !bytes.Equal(jcfg.PinnedRootPub, rootPub) {
		t.Fatalf("unexpected joiner cloud config: %+v", jcfg)
	}
}

func TestMobileCloudLogoutAndRevocationPurgeCloudPeersAndApprovePersistentWebQR(t *testing.T) {
	var (
		mu          sync.Mutex
		approvedExp []int64
		pushDeleted bool
	)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/approve"):
			var in struct {
				ExpiresAt int64 `json:"expiresAt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			approvedExp = append(approvedExp, in.ExpiresAt)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     true,
				"device": cloudclient.Device{ID: "web-dev-1", AccountID: "acc-clean", Platform: "web_ephemeral", Role: "controller"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []cloudclient.Device{}, "policyVersion": 1})
		case r.Method == http.MethodDelete && (r.URL.Path == "/v1/push/endpoint" || r.URL.Path == "/v1/push/live-activity-start"):
			pushDeleted = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/logout":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := newCore()
	id, err := c.loadOrCreateMobileIdentity()
	if err != nil {
		t.Fatalf("loadOrCreateMobileIdentity: %v", err)
	}
	if err := c.saveMobileCloudConfig(mobileCloudConfig{
		Enabled:          true,
		ControlPlaneURL:  srv.URL,
		Email:            "clean@example.com",
		AccountID:        "acc-clean",
		AccessToken:      "tok-clean",
		RefreshToken:     "ref-clean",
		AccessExpiresAt:  time.Now().Add(24 * time.Hour),
		RefreshExpiresAt: time.Now().Add(720 * time.Hour),
		Registered:       true,
		IsRoot:           true,
		Endorsed:         true,
	}); err != nil {
		t.Fatalf("saveMobileCloudConfig: %v", err)
	}

	// Verify /native/cloud/web-qr/approve supports both temporary (7d) and persistent (expiresAt=0).
	webPub, _, _ := ed25519.GenerateKey(rand.Reader)
	qrLink := "leverdevice://web-auth?cp=" + srv.URL + "&id=ch-1&dev=web-dev-1&pub=" + strings.TrimRight(strings.ReplaceAll(strings.ReplaceAll(string(mustBase64URL(webPub)), "+", "-"), "/", "_"), "=") + "&name=Chrome"
	tempBody, _ := json.Marshal(map[string]any{"qrLink": qrLink, "persistent": false})
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/web-qr/approve", string(tempBody)); err != nil {
		t.Fatalf("approve temp web QR: %v", err)
	}
	longBody, _ := json.Marshal(map[string]any{"qrLink": qrLink, "persistent": true})
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/web-qr/approve", string(longBody)); err != nil {
		t.Fatalf("approve persistent web QR: %v", err)
	}
	mu.Lock()
	exps := append([]int64(nil), approvedExp...)
	mu.Unlock()
	if len(exps) != 2 || exps[0] <= time.Now().Unix() || exps[1] != 0 {
		t.Fatalf("expected [>now, 0] for temp vs persistent mobile web QR approve, got %v", exps)
	}

	// Seed one Cloud-managed direct peer AND one independent manual LAN peer.
	cloudHostPub, _, _ := ed25519.GenerateKey(rand.Reader)
	lanHostPub, _, _ := ed25519.GenerateKey(rand.Reader)
	var acc multinode.Accounts
	_ = acc.UpsertDirectPeer(p.ClientState{
		Direct:         true,
		CloudAccountID: "acc-clean",
		Membership:     p.Membership{Hub: p.Identity{ID: "cloud-host-1", PublicKey: cloudHostPub}, SpaceID: "cloud-host-1", DeviceID: id.ID, Role: p.Controller},
		Key:            id.PrivateKey,
		DirectGrant:    "grant-cloud",
		LANAddr:        "192.0.2.50:7788",
		HostName:       "Cloud Mac",
	})
	_ = acc.UpsertDirectPeer(p.ClientState{
		Direct:       true,
		Membership:   p.Membership{Hub: p.Identity{ID: "manual-lan-1", PublicKey: lanHostPub}, SpaceID: "manual-lan-1", DeviceID: id.ID, Role: p.Controller},
		Key:          id.PrivateKey,
		DirectGrant:  "grant-lan",
		LANAddr:      "192.0.2.99:7788",
		HostName:     "Manual LAN Mac",
	})
	rawAcc, _ := json.Marshal(acc)
	_ = c.secretSet(accountKey, rawAcc)

	// Cloud logout MUST purge cloud-host-1, deregister push, and keep manual-lan-1 intact!
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/logout", ""); err != nil {
		t.Fatalf("cloud logout: %v", err)
	}
	mu.Lock()
	gotPushDeleted := pushDeleted
	mu.Unlock()
	if !gotPushDeleted {
		t.Fatal("expected cloud logout to deregister cloud push endpoints")
	}
	after, err := c.accounts()
	if err != nil {
		t.Fatalf("accounts after logout: %v", err)
	}
	if _, ok := after.DirectPeer("cloud-host-1"); ok {
		t.Fatal("SECURITY BUG: cloud-host-1 remained in accountKey after cloud logout")
	}
	if _, ok := after.DirectPeer("manual-lan-1"); !ok {
		t.Fatal("cloud logout unexpectedly removed independent manual LAN peer")
	}

	// If ONLY Cloud hosts existed, logout MUST yield paired=false and reset mobileIdentityKey.
	c2 := newCore()
	id2, _ := c2.loadOrCreateMobileIdentity()
	_ = c2.saveMobileCloudConfig(mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: srv.URL,
		AccountID:       "acc-clean",
		AccessToken:     "tok-clean",
	})
	var acc2 multinode.Accounts
	_ = acc2.UpsertDirectPeer(p.ClientState{
		Direct:         true,
		CloudAccountID: "acc-clean",
		Membership:     p.Membership{Hub: p.Identity{ID: "cloud-host-only", PublicKey: cloudHostPub}, SpaceID: "cloud-host-only", DeviceID: id2.ID, Role: p.Controller},
		Key:            id2.PrivateKey,
		DirectGrant:    "grant-cloud-only",
		LANAddr:        "192.0.2.51:7788",
		HostName:       "Cloud Only Mac",
	})
	rawAcc2, _ := json.Marshal(acc2)
	_ = c2.secretSet(accountKey, rawAcc2)
	if _, _, err := c2.request(0, http.MethodPost, "/native/cloud/logout", ""); err != nil {
		t.Fatalf("cloud-only logout: %v", err)
	}
	if _, err := c2.accounts(); err == nil {
		t.Fatal("SECURITY BUG: expected accountKey deleted when no non-Cloud peers remain")
	}
	id2After, _ := c2.loadOrCreateMobileIdentity()
	if id2After.ID == id2.ID {
		t.Fatal("expected fresh mobile device identity after full Cloud logout")
	}
}

func TestMobileCloudProfileEmailChangeReauthAndSessions(t *testing.T) {
	var reauthDone bool
	var curName = "Alice"
	var curEmail = "alice@example.com"
	var curAvatar = &cloudclient.AccountAvatar{Kind: "emoji", Color: "amber", Value: "⚡"}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": cloudclient.Account{
					ID:          "acc-prof",
					Email:       curEmail,
					DisplayName: curName,
					Avatar:      curAvatar,
				},
				"entitlements": cloudclient.Entitlements{AccountID: "acc-prof", Plan: "pro"},
				"session": cloudclient.MeSessionMeta{
					ID:               "sess-1",
					FreshPrimaryAuth: reauthDone,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []cloudclient.Device{}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/identities":
			_ = json.NewEncoder(w).Encode(map[string]any{"identities": []cloudclient.AuthIdentity{{Provider: "email", Email: curEmail}}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sessions": []cloudclient.SessionInfo{
					{ID: "sess-1", Current: true, DeviceName: "iPhone", DevicePlatform: "ios"},
					{ID: "sess-2", Current: false, DeviceName: "MacBook Pro", DevicePlatform: "darwin"},
				},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/me":
			curName = "Alice Lin"
			curAvatar = &cloudclient.AccountAvatar{Kind: "monogram", Color: "blue"}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": cloudclient.Account{
					ID:          "acc-prof",
					Email:       curEmail,
					DisplayName: curName,
					Avatar:      curAvatar,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/account/email/start":
			if !reauthDone {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "reauth_required", "error": "recent sign-in verification is required"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"challengeId": "ch-1", "expiresIn": 600})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/reauth/email/start":
			_ = json.NewEncoder(w).Encode(map[string]any{"challengeId": "rch-1", "email": curEmail, "expiresIn": 600})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/reauth/email/verify":
			reauthDone = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "freshPrimaryAuth": true})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/account/email/confirm":
			curEmail = "alice.new@example.com"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": cloudclient.Account{ID: "acc-prof", Email: curEmail, DisplayName: curName, Avatar: curAvatar},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/sessions/revoke-others":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "revoked": 1})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newCore()
	if err := c.saveMobileCloudConfig(mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: srv.URL,
		AccountID:       "acc-prof",
		Email:           "stale@example.com",
		AccessToken:     "tok-prof",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. /native/cloud/status syncs fresh displayName/avatar/email/sessions back to local config.
	rawStatus, _, err := c.request(0, http.MethodGet, "/native/cloud/status", "")
	if err != nil {
		t.Fatalf("GET /native/cloud/status: %v", err)
	}
	var status map[string]any
	if err := json.Unmarshal(rawStatus, &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status["displayName"] != "Alice" || status["email"] != "alice@example.com" {
		t.Fatalf("expected synced displayName/email, got %+v", status)
	}
	if cfg := c.loadMobileCloudConfig(); cfg.DisplayName != "Alice" || cfg.Email != "alice@example.com" || cfg.Avatar == nil || cfg.Avatar.Value != "⚡" {
		t.Fatalf("expected cached mobileCloudConfig updated, got %+v", cfg)
	}

	// 2. PATCH /native/cloud/profile updates profile & persists locally.
	if _, _, err := c.request(0, http.MethodPatch, "/native/cloud/profile", `{"displayName":"Alice Lin","avatarSet":true,"avatar":{"kind":"monogram","color":"blue"}}`); err != nil {
		t.Fatalf("PATCH /native/cloud/profile: %v", err)
	}
	if cfg := c.loadMobileCloudConfig(); cfg.DisplayName != "Alice Lin" || cfg.Avatar == nil || cfg.Avatar.Color != "blue" {
		t.Fatalf("expected updated cached profile, got %+v", cfg)
	}

	// 3. Email change enforces step-up reauth, then succeeds after reauth OTP.
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/email/change/start", `{"email":"alice.new@example.com"}`); err == nil || !strings.Contains(err.Error(), "recent sign-in verification") {
		t.Fatalf("expected reauth error before step-up, got %v", err)
	}
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/reauth/email/start", ""); err != nil {
		t.Fatalf("reauth start: %v", err)
	}
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/reauth/email/verify", `{"code":"123456"}`); err != nil {
		t.Fatalf("reauth verify: %v", err)
	}
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/email/change/start", `{"email":"alice.new@example.com"}`); err != nil {
		t.Fatalf("email change start after reauth: %v", err)
	}
	if _, _, err := c.request(0, http.MethodPost, "/native/cloud/email/change/confirm", `{"email":"alice.new@example.com","code":"654321"}`); err != nil {
		t.Fatalf("email change confirm: %v", err)
	}
	if cfg := c.loadMobileCloudConfig(); cfg.Email != "alice.new@example.com" {
		t.Fatalf("expected cached email updated, got %q", cfg.Email)
	}

	// 4. Revoke other sessions works cleanly.
	rawRev, _, err := c.request(0, http.MethodPost, "/native/cloud/sessions/revoke-others", "")
	if err != nil || !strings.Contains(string(rawRev), `"revoked":1`) {
		t.Fatalf("revoke-others: raw=%s err=%v", rawRev, err)
	}
}

func mustBase64URL(b []byte) []byte {
	const enc = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	out := make([]byte, 0, (len(b)*4+2)/3)
	for i := 0; i < len(b); i += 3 {
		var n uint32
		rem := len(b) - i
		n = uint32(b[i]) << 16
		if rem > 1 {
			n |= uint32(b[i+1]) << 8
		}
		if rem > 2 {
			n |= uint32(b[i+2])
		}
		out = append(out, enc[(n>>18)&63], enc[(n>>12)&63])
		if rem > 1 {
			out = append(out, enc[(n>>6)&63])
		}
		if rem > 2 {
			out = append(out, enc[n&63])
		}
	}
	return out
}

func TestRelayDialDiagnostic(t *testing.T) {
	const endpoint = "https://user:secret@relay.example.org:443/private?ticket=secret"
	for _, cloud := range []bool{true, false} {
		err := wrapMobileRelayDialError(context.DeadlineExceeded, cloud, endpoint)
		if !errors.Is(err, context.DeadlineExceeded) || err.Error() != "relay.example.org · Relay connection timed out" {
			t.Fatal(err)
		}
	}
	requestErr := &url.Error{Op: "Get", URL: endpoint, Err: io.EOF}
	if got := wrapMobileRelayDialError(requestErr, true, endpoint).Error(); got != "relay.example.org · EOF" {
		t.Fatal(got)
	}
	var auth relay.AuthError
	err := wrapMobileRelayDialError(relay.AuthError{Message: "expired"}, true, endpoint)
	if !errors.As(err, &auth) {
		t.Fatal("lost retryable auth error")
	}
}
