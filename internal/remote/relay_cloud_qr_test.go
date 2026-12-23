package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cloudclient"
)

func TestCloudQRLoginInviteAndResetRoot(t *testing.T) {
	ctx := context.Background()

	type inviteRecord struct {
		ID         string
		SecretHash string
		Status     string
		PollSecret string
		Joiner     *cloudclient.DeviceInviteJoiner
		Device     *cloudclient.Device
	}
	type qrLoginRecord struct {
		ID         string
		DeviceID   string
		DeviceName string
		Platform   string
		Role       string
		PublicKey  []byte
		PollSecret string
		Status     string
		Device     *cloudclient.Device
	}

	var (
		mu        sync.Mutex
		accountID = "10000000-0000-4000-8000-000000000001"
		devices   = map[string]cloudclient.Device{}
		invites   = map[string]*inviteRecord{}
		qrLogins  = map[string]*qrLoginRecord{}
		tamperMAC bool
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/email/start":
			_ = json.NewEncoder(w).Encode(map[string]any{"challengeId": "c1", "expiresIn": 300})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/email/verify":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": cloudclient.Account{ID: accountID, Email: "qr@example.com", Status: "active"},
				"session": cloudclient.SessionTokens{
					SessionID: "s1", AccessToken: "tok-1", RefreshToken: "ref-1",
					AccessExpiresAt: time.Now().Add(24 * time.Hour), RefreshExpiresAt: time.Now().Add(720 * time.Hour),
				},
				"entitlements": cloudclient.Entitlements{AccountID: accountID, Plan: "pro", Status: "active", MaxDevices: 20},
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
			isRoot := len(devices) == 0
			dev := cloudclient.Device{
				ID: in.ID, AccountID: accountID, Name: in.Name, Platform: in.Platform, Role: in.Role,
				PublicKey: append([]byte(nil), in.PublicKey...), IsRoot: isRoot, Online: true, CreatedAt: time.Now().UTC(),
			}
			devices[in.ID] = dev
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"device": dev, "endorsed": isRoot})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/account/reset-root":
			var in struct {
				Confirm   bool   `json:"confirm"`
				ID        string `json:"id"`
				Name      string `json:"name"`
				Platform  string `json:"platform"`
				Role      string `json:"role"`
				PublicKey []byte `json:"publicKey"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if !in.Confirm {
				http.Error(w, `{"error":"confirm required"}`, http.StatusBadRequest)
				return
			}
			devices = map[string]cloudclient.Device{}
			dev := cloudclient.Device{
				ID: in.ID, AccountID: accountID, Name: in.Name, Platform: in.Platform, Role: in.Role,
				PublicKey: append([]byte(nil), in.PublicKey...), IsRoot: true, Online: true, CreatedAt: time.Now().UTC(),
			}
			devices[in.ID] = dev
			_ = json.NewEncoder(w).Encode(map[string]any{"device": dev, "endorsed": true})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			list := make([]cloudclient.Device, 0, len(devices))
			for _, d := range devices {
				list = append(list, d)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": list, "policyVersion": 1})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      cloudclient.Account{ID: accountID, Email: "qr@example.com", Status: "active"},
				"entitlements": cloudclient.Entitlements{AccountID: accountID, Plan: "pro", Status: "active"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/identities":
			_ = json.NewEncoder(w).Encode(map[string]any{"identities": []cloudclient.AuthIdentity{}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/device-invite":
			var in struct {
				ServerSecretHash string `json:"serverSecretHash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			id := "20000000-0000-4000-8000-000000000001"
			if _, exists := invites[id]; exists {
				id = "20000000-0000-4000-8000-000000000002"
			}
			invites[id] = &inviteRecord{ID: id, SecretHash: in.ServerSecretHash, Status: "pending"}
			_ = json.NewEncoder(w).Encode(map[string]any{"inviteId": id, "expiresAt": time.Now().UTC().Add(5 * time.Minute)})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/") && strings.HasSuffix(r.URL.Path, "/claim"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/"), "/claim")
			rec := invites[id]
			var in struct {
				DeviceID   string `json:"deviceId"`
				DeviceName string `json:"deviceName"`
				Platform   string `json:"platform"`
				Role       string `json:"role"`
				PublicKey  []byte `json:"publicKey"`
				ClaimMAC   []byte `json:"claimMac"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			mac := append([]byte(nil), in.ClaimMAC...)
			if tamperMAC && len(mac) > 0 {
				mac[0] ^= 0xff
			}
			rec.Joiner = &cloudclient.DeviceInviteJoiner{
				DeviceID: in.DeviceID, DeviceName: in.DeviceName, Platform: in.Platform, Role: in.Role,
				PublicKey: append([]byte(nil), in.PublicKey...), ClaimMAC: mac,
			}
			rec.PollSecret = "inv-poll-" + id
			rec.Status = "claimed"
			_ = json.NewEncoder(w).Encode(map[string]any{"pollSecret": rec.PollSecret, "expiresAt": time.Now().UTC().Add(5 * time.Minute)})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/") && !strings.HasSuffix(r.URL.Path, "/poll"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/")
			rec := invites[id]
			if rec == nil {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"inviteId": rec.ID, "status": rec.Status, "expiresAt": time.Now().UTC().Add(5 * time.Minute), "joiner": rec.Joiner,
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/")
			delete(invites, id)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/") && strings.HasSuffix(r.URL.Path, "/approve"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/"), "/approve")
			rec := invites[id]
			var in struct {
				DeviceID  string `json:"deviceId"`
				PublicKey []byte `json:"publicKey"`
				Signature []byte `json:"signature"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			endorserID := r.Header.Get("X-Lever-Device-ID")
			dev := cloudclient.Device{
				ID: rec.Joiner.DeviceID, AccountID: accountID, Name: rec.Joiner.DeviceName,
				Platform: rec.Joiner.Platform, Role: rec.Joiner.Role, PublicKey: rec.Joiner.PublicKey,
				EndorsedBy: endorserID, EndorsementSig: in.Signature, CreatedAt: time.Now().UTC(),
			}
			devices[dev.ID] = dev
			rec.Device = &dev
			rec.Status = "approved"
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "device": dev})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/") && strings.HasSuffix(r.URL.Path, "/poll"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/"), "/poll")
			rec := invites[id]
			if rec == nil {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "expired"})
				return
			}
			if rec.Status != "approved" {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": rec.Status})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "approved",
				"account": cloudclient.Account{ID: accountID, Email: "qr@example.com", Status: "active"},
				"session": cloudclient.SessionTokens{
					SessionID: "s-inv", AccessToken: "tok-inv", RefreshToken: "ref-inv",
					AccessExpiresAt: time.Now().Add(24 * time.Hour), RefreshExpiresAt: time.Now().Add(720 * time.Hour),
				},
				"entitlements": cloudclient.Entitlements{AccountID: accountID, Plan: "pro", Status: "active"},
				"device":       rec.Device,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/web-qr/start":
			var in struct {
				DeviceID   string `json:"deviceId"`
				DeviceName string `json:"deviceName"`
				Platform   string `json:"platform"`
				Role       string `json:"role"`
				PublicKey  []byte `json:"publicKey"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			cid := "30000000-0000-4000-8000-000000000001"
			rec := &qrLoginRecord{
				ID: cid, DeviceID: in.DeviceID, DeviceName: in.DeviceName, Platform: in.Platform, Role: in.Role,
				PublicKey: append([]byte(nil), in.PublicKey...), PollSecret: "qr-poll-1", Status: "pending",
			}
			qrLogins[cid] = rec
			q := url.Values{}
			q.Set("cp", srv.URL)
			q.Set("id", cid)
			q.Set("dev", in.DeviceID)
			q.Set("pub", base64.RawURLEncoding.EncodeToString(in.PublicKey))
			q.Set("name", in.DeviceName)
			if in.Platform != "" && in.Platform != "web_ephemeral" {
				q.Set("plat", in.Platform)
				q.Set("role", in.Role)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"challengeId": cid, "pollSecret": rec.PollSecret, "expiresAt": time.Now().UTC().Add(5 * time.Minute),
				"qrLink": "leverdevice://web-auth?" + q.Encode(),
			})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/auth/web-qr/") && strings.HasSuffix(r.URL.Path, "/approve"):
			cid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/auth/web-qr/"), "/approve")
			rec := qrLogins[cid]
			var in struct {
				EndorserDeviceID string `json:"endorserDeviceId"`
				Signature        []byte `json:"signature"`
				ExpiresAt        int64  `json:"expiresAt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			endorser := devices[in.EndorserDeviceID]
			msg := cloudclient.EndorsementMessage(accountID, rec.DeviceID, ed25519.PublicKey(rec.PublicKey), rec.Role, in.ExpiresAt)
			if !ed25519.Verify(ed25519.PublicKey(endorser.PublicKey), msg, in.Signature) {
				http.Error(w, `{"error":"invalid signature"}`, http.StatusBadRequest)
				return
			}
			dev := cloudclient.Device{
				ID: rec.DeviceID, AccountID: accountID, Name: rec.DeviceName, Platform: rec.Platform, Role: rec.Role,
				PublicKey: rec.PublicKey, EndorsedBy: in.EndorserDeviceID, EndorsementSig: in.Signature, CreatedAt: time.Now().UTC(),
			}
			devices[dev.ID] = dev
			rec.Device = &dev
			rec.Status = "approved"
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "device": dev})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/auth/web-qr/"):
			cid := strings.TrimPrefix(r.URL.Path, "/v1/auth/web-qr/")
			rec := qrLogins[cid]
			if rec.Status != "approved" {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": rec.Status})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "approved",
				"account": cloudclient.Account{ID: accountID, Email: "qr@example.com", Status: "active"},
				"session": cloudclient.SessionTokens{
					SessionID: "s-qr", AccessToken: "tok-qr", RefreshToken: "ref-qr",
					AccessExpiresAt: time.Now().Add(24 * time.Hour), RefreshExpiresAt: time.Now().Add(720 * time.Hour),
				},
				"entitlements": cloudclient.Entitlements{AccountID: accountID, Plan: "pro", Status: "active"},
				"device":       rec.Device,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	makeHost := func(name string) *Host {
		t.Helper()
		a, err := app.Open(filepath.Join(t.TempDir(), name))
		if err != nil {
			t.Fatalf("app.Open(%s): %v", name, err)
		}
		t.Cleanup(func() { _ = a.Close() })
		h := Start(a, nil)
		t.Cleanup(h.Close)
		return h
	}

	rootHost := makeHost("root")
	joinerHost := makeHost("joiner")
	qrHost := makeHost("qr-desktop")

	// 1. Root host signs in via OTP -> becomes root with pinned key.
	if _, err := rootHost.Manage(ctx, Management{
		Action: "cloud_email_verify",
		Cloud:  &CloudManageInput{Email: "qr@example.com", Code: "123456", ControlPlaneURL: srv.URL, DeviceName: "Root Mac"},
	}); err != nil {
		t.Fatalf("root sign in: %v", err)
	}
	rootCfg := rootHost.relayCloud.loadCloudConfig(ctx)
	if !rootCfg.IsRoot || !rootCfg.Endorsed || len(rootCfg.PinnedRootPub) != ed25519.PublicKeySize {
		t.Fatalf("unexpected root cfg: %+v", rootCfg)
	}

	// 2. Direction A: Root generates invite QR -> Joiner joins -> Root polls & verifies MAC -> Joiner endorsed + pins rootPub.
	invRes, err := rootHost.Manage(ctx, Management{Action: "cloud_invite_start"})
	if err != nil {
		t.Fatalf("cloud_invite_start: %v", err)
	}
	invMap := invRes.(map[string]any)
	inviteID := invMap["inviteId"].(string)
	inviteLink := invMap["qrLink"].(string)

	joinErrCh := make(chan error, 1)
	go func() {
		_, jerr := joinerHost.Manage(ctx, Management{
			Action: "cloud_invite_join",
			Cloud:  &CloudManageInput{QRLink: inviteLink, DeviceName: "Invited Mac"},
		})
		joinErrCh <- jerr
	}()

	approved := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		pRes, err := rootHost.Manage(ctx, Management{
			Action: "cloud_invite_poll",
			Cloud:  &CloudManageInput{InviteID: inviteID},
		})
		if err != nil {
			t.Fatalf("cloud_invite_poll: %v", err)
		}
		if pRes.(map[string]any)["status"] == "approved" {
			approved = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !approved {
		t.Fatal("root never approved invite")
	}
	if err := <-joinErrCh; err != nil {
		t.Fatalf("joiner cloud_invite_join: %v", err)
	}
	joinCfg := joinerHost.relayCloud.loadCloudConfig(ctx)
	if !joinCfg.Endorsed || !bytes.Equal(joinCfg.PinnedRootPub, rootCfg.PinnedRootPub) {
		t.Fatalf("joiner should be endorsed with pinned root pub: %+v", joinCfg)
	}

	// 3. Tampered MAC must be rejected by inviter (zero-knowledge server swap defense).
	mu.Lock()
	tamperMAC = true
	mu.Unlock()
	invRes2, err := rootHost.Manage(ctx, Management{Action: "cloud_invite_start"})
	if err != nil {
		t.Fatalf("cloud_invite_start #2: %v", err)
	}
	invMap2 := invRes2.(map[string]any)
	inviteID2 := invMap2["inviteId"].(string)
	inviteLink2 := invMap2["qrLink"].(string)
	tamperHost := makeHost("tamper")
	go func() {
		_, _ = tamperHost.Manage(ctx, Management{
			Action: "cloud_invite_join",
			Cloud:  &CloudManageInput{QRLink: inviteLink2, DeviceName: "Tamper Mac"},
		})
	}()
	sawMACReject := false
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		_, pollErr := rootHost.Manage(ctx, Management{
			Action: "cloud_invite_poll",
			Cloud:  &CloudManageInput{InviteID: inviteID2},
		})
		if pollErr != nil {
			sawMACReject = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !sawMACReject {
		t.Fatal("expected inviter to reject tampered claimMac")
	}
	mu.Lock()
	tamperMAC = false
	mu.Unlock()

	// 4. Direction B: New unauthenticated Desktop shows QR -> Root approves permanently -> Desktop logs in + endorsed.
	qrStartRes, err := qrHost.Manage(ctx, Management{
		Action: "cloud_qr_login_start",
		Cloud:  &CloudManageInput{ControlPlaneURL: srv.URL, DeviceName: "Studio Mac"},
	})
	if err != nil {
		t.Fatalf("cloud_qr_login_start: %v", err)
	}
	qrMap := qrStartRes.(map[string]any)
	approveRes, err := rootHost.Manage(ctx, Management{
		Action: "cloud_approve_web_qr",
		Cloud:  &CloudManageInput{QRLink: qrMap["qrLink"].(string)},
	})
	if err != nil {
		t.Fatalf("root approve native QR: %v", err)
	}
	if approveRes.(map[string]any)["isWebEphemeral"] != false {
		t.Fatalf("expected isWebEphemeral=false for native desktop QR, got %#v", approveRes)
	}
	pollRes, err := qrHost.Manage(ctx, Management{
		Action: "cloud_qr_login_poll",
		Cloud: &CloudManageInput{
			ChallengeID:     qrMap["challengeId"].(string),
			PollSecret:      qrMap["pollSecret"].(string),
			ControlPlaneURL: srv.URL,
		},
	})
	if err != nil || pollRes.(map[string]any)["status"] != "approved" {
		t.Fatalf("cloud_qr_login_poll: res=%#v err=%v", pollRes, err)
	}
	if st := qrHost.relayCloud.CloudStatus(ctx); !st.SignedIn || !st.Endorsed {
		t.Fatalf("qrHost should be signed in and endorsed: %+v", st)
	}

	// 5. Reset root trust without any offline recovery key.
	resetRes, err := qrHost.Manage(ctx, Management{
		Action: "cloud_reset_root",
		Cloud:  &CloudManageInput{DeviceName: "Studio Mac Root"},
	})
	if err != nil {
		t.Fatalf("cloud_reset_root: %v", err)
	}
	if resetRes.(map[string]any)["endorsed"] != true {
		t.Fatalf("unexpected reset_root response: %#v", resetRes)
	}
	if st := qrHost.relayCloud.CloudStatus(ctx); !st.IsRoot || !st.Endorsed {
		t.Fatalf("qrHost should now be root: %+v", st)
	}
}

func TestCloudQRLoginRejectsMultiRootUnpinnedChain(t *testing.T) {
	ctx := context.Background()
	accountID := "10000000-0000-4000-8000-000000000099"

	rootPub1, rootPriv1, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	rootPub2, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu       sync.Mutex
		devices  = map[string]cloudclient.Device{}
		approved *cloudclient.Device
	)
	devices["root-1"] = cloudclient.Device{
		ID: "root-1", AccountID: accountID, Name: "Legit Root", Platform: "darwin", Role: "workstation",
		PublicKey: rootPub1, IsRoot: true, Online: true, CreatedAt: time.Now().UTC(),
	}
	// Compromised control plane injects a second active isRoot device.
	devices["root-rogue"] = cloudclient.Device{
		ID: "root-rogue", AccountID: accountID, Name: "Rogue Root", Platform: "linux", Role: "workstation",
		PublicKey: rootPub2, IsRoot: true, Online: true, CreatedAt: time.Now().UTC(),
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/web-qr/start":
			var in struct {
				DeviceID   string `json:"deviceId"`
				DeviceName string `json:"deviceName"`
				Platform   string `json:"platform"`
				Role       string `json:"role"`
				PublicKey  []byte `json:"publicKey"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			sig := ed25519.Sign(rootPriv1, cloudclient.EndorsementMessage(accountID, in.DeviceID, ed25519.PublicKey(in.PublicKey), in.Role, 0))
			dev := cloudclient.Device{
				ID: in.DeviceID, AccountID: accountID, Name: in.DeviceName, Platform: in.Platform, Role: in.Role,
				PublicKey: append([]byte(nil), in.PublicKey...), EndorsedBy: "root-1", EndorsementSig: sig, CreatedAt: time.Now().UTC(),
			}
			devices[dev.ID] = dev
			approved = &dev
			q := url.Values{}
			q.Set("cp", srv.URL)
			q.Set("id", "chal-multi-root")
			q.Set("dev", in.DeviceID)
			q.Set("pub", base64.RawURLEncoding.EncodeToString(in.PublicKey))
			q.Set("name", in.DeviceName)
			q.Set("plat", in.Platform)
			q.Set("role", in.Role)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"challengeId": "chal-multi-root",
				"pollSecret":  "poll-secret-1",
				"expiresAt":   time.Now().UTC().Add(5 * time.Minute),
				"qrLink":      "leverdevice://web-auth?" + q.Encode(),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/web-qr/chal-multi-root":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "approved",
				"account": cloudclient.Account{ID: accountID, Email: "qr@example.com", Status: "active"},
				"session": cloudclient.SessionTokens{
					SessionID: "s-qr", AccessToken: "tok-qr", RefreshToken: "ref-qr",
					AccessExpiresAt: time.Now().Add(24 * time.Hour), RefreshExpiresAt: time.Now().Add(720 * time.Hour),
				},
				"entitlements": cloudclient.Entitlements{AccountID: accountID, Plan: "pro", Status: "active"},
				"device":       approved,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			list := make([]cloudclient.Device, 0, len(devices))
			for _, d := range devices {
				list = append(list, d)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": list, "policyVersion": 1})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, err := app.Open(filepath.Join(t.TempDir(), "qr-multiroot"))
	if err != nil {
		t.Fatalf("app.Open: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	h := Start(a, nil)
	t.Cleanup(h.Close)

	startRes, err := h.Manage(ctx, Management{
		Action: "cloud_qr_login_start",
		Cloud:  &CloudManageInput{ControlPlaneURL: srv.URL, DeviceName: "New Mac"},
	})
	if err != nil {
		t.Fatalf("cloud_qr_login_start: %v", err)
	}
	qrMap := startRes.(map[string]any)
	pollRes, err := h.Manage(ctx, Management{
		Action: "cloud_qr_login_poll",
		Cloud: &CloudManageInput{
			ChallengeID:     qrMap["challengeId"].(string),
			PollSecret:      qrMap["pollSecret"].(string),
			ControlPlaneURL: srv.URL,
		},
	})
	if err != nil || pollRes.(map[string]any)["status"] != "approved" {
		t.Fatalf("cloud_qr_login_poll: res=%#v err=%v", pollRes, err)
	}
	cfg := h.relayCloud.loadCloudConfig(ctx)
	if cfg.Endorsed {
		t.Fatalf("unpinned QR sign-in must NOT mark device endorsed when /v1/devices has multiple active isRoot anchors: %+v", cfg)
	}
	if len(cfg.PinnedRootPub) != 0 {
		t.Fatalf("unpinned QR sign-in must NOT pin a root key when multiple active isRoot anchors exist")
	}
}

func TestDesktopCloudAccountIDGuardsAndLoginIsolation(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      cloudclient.Account{ID: "acc-hijack", Email: "hijack@example.com", DisplayName: "Hijacked", Status: "active"},
				"entitlements": cloudclient.Entitlements{AccountID: "acc-hijack", Plan: "free", Status: "active"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []cloudclient.Device{}, "policyVersion": 1})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/oauth/poll":
			_ = json.NewEncoder(w).Encode(cloudclient.OAuthCompletionResult{
				Status:   "completed",
				Intent:   "link",
				Provider: "google",
				Account:  &cloudclient.Account{ID: "acc-hijack", Email: "hijack@example.com"},
				Session:  &cloudclient.SessionTokens{AccessToken: "at-hijack", RefreshToken: "rt-hijack"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, err := app.Open(filepath.Join(t.TempDir(), "desktop-account-guard"))
	if err != nil {
		t.Fatalf("app.Open: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	h := Start(a, nil)
	t.Cleanup(h.Close)

	initial := CloudConfig{
		Enabled:         true,
		ControlPlaneURL: srv.URL,
		AccountID:       "acc-A",
		Email:           "a@example.com",
		DisplayName:     "Alice",
		AccessToken:     "at-A",
		RefreshToken:    "rt-A",
		Registered:      true,
		IsRoot:          true,
		Endorsed:        true,
	}
	if err := h.relayCloud.saveCloudConfig(ctx, initial); err != nil {
		t.Fatalf("saveCloudConfig: %v", err)
	}

	cli, err := h.relayCloud.cloudClientFor(ctx, initial)
	if err != nil {
		t.Fatalf("cloudClientFor: %v", err)
	}

	// 1. OnTokensRefreshed must refuse to overwrite config with a mismatched AccountID.
	cli.OnTokensRefreshed(
		cloudclient.Account{ID: "acc-hijack", Email: "hijack@example.com", DisplayName: "Hijacked"},
		cloudclient.SessionTokens{AccessToken: "at-hijack", RefreshToken: "rt-hijack"},
	)
	afterRefresh := h.relayCloud.loadCloudConfig(ctx)
	if afterRefresh.AccountID != "acc-A" || afterRefresh.AccessToken != "at-A" || afterRefresh.Email != "a@example.com" || afterRefresh.DisplayName != "Alice" {
		t.Fatalf("OnTokensRefreshed overwrote config with mismatched account: %+v", afterRefresh)
	}

	// 2. CloudStatusWithOptions must reject /v1/me profile for a mismatched AccountID without clobbering stored profile.
	st := h.relayCloud.CloudStatusWithOptions(ctx, false, false)
	if !strings.Contains(st.Error, "cloud session account mismatch") {
		t.Fatalf("expected account mismatch error in status, got %+v", st)
	}
	afterStatus := h.relayCloud.loadCloudConfig(ctx)
	if afterStatus.Email != "a@example.com" || afterStatus.DisplayName != "Alice" {
		t.Fatalf("CloudStatus /v1/me overwrote stored config with mismatched account: %+v", afterStatus)
	}

	// 3. Unexpected login payload in OAuthPoll(intent=link) must be rejected and leave live client intact.
	if _, err := h.Manage(ctx, Management{
		Action: "cloud_oauth_poll",
		Cloud: &CloudManageInput{
			LoginID:         "login-bad",
			PollSecret:      "sec-bad",
			ControlPlaneURL: srv.URL,
		},
	}); err == nil {
		t.Fatal("expected error for unexpected account/session in link OAuth poll response")
	}
	afterPoll := h.relayCloud.loadCloudConfig(ctx)
	if afterPoll.AccountID != "acc-A" || afterPoll.AccessToken != "at-A" {
		t.Fatalf("expected Account A preserved after rejected OAuth poll, got %+v", afterPoll)
	}
}
