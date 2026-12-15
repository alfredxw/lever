package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cloudclient"
	p "lever/internal/remoteproto"
)

func TestCloudDeclarativeRevocationExpiryAndLogoutCleanup(t *testing.T) {
	ctx := context.Background()

	a, err := app.Open(filepath.Join(t.TempDir(), "host.db"))
	if err != nil {
		t.Fatalf("app.Open: %v", err)
	}
	defer a.Close()

	h := Start(a, nil)
	defer h.Close()

	accountID := "20000000-0000-4000-8000-000000000001"
	hostID, hostPriv, hostPub, err := h.relayCloud.hostIdentity(ctx)
	if err != nil {
		t.Fatalf("hostIdentity: %v", err)
	}

	// Build a real endorsement tree: Host (root) -> Mid -> ChildPhone, plus
	// TempWeb (7d expiry) and LongWeb (persistent, expiresAt=0).
	midPub, midPriv, _ := ed25519.GenerateKey(rand.Reader)
	midID := "20000000-0000-4000-8000-000000000011"
	phonePub, _, _ := ed25519.GenerateKey(rand.Reader)
	phoneID := "20000000-0000-4000-8000-000000000012"
	tempWebPub, _, _ := ed25519.GenerateKey(rand.Reader)
	tempWebID := "20000000-0000-4000-8000-000000000013"
	longWebPub, _, _ := ed25519.GenerateKey(rand.Reader)
	longWebID := "20000000-0000-4000-8000-000000000014"
	manualLANPub, _, _ := ed25519.GenerateKey(rand.Reader)
	manualLANID := "20000000-0000-4000-8000-000000000099"

	tempExp := time.Now().UTC().Add(3 * 24 * time.Hour).Truncate(time.Second)
	midSig := ed25519.Sign(hostPriv, cloudclient.EndorsementMessage(accountID, midID, midPub, "workstation", 0))
	phoneSig := ed25519.Sign(midPriv, cloudclient.EndorsementMessage(accountID, phoneID, phonePub, "controller", 0))
	tempWebSig := ed25519.Sign(hostPriv, cloudclient.EndorsementMessage(accountID, tempWebID, tempWebPub, "controller", tempExp.Unix()))
	longWebSig := ed25519.Sign(hostPriv, cloudclient.EndorsementMessage(accountID, longWebID, longWebPub, "controller", 0))

	var (
		mu             sync.Mutex
		activeDevices  []cloudclient.Device
		approvedExpLog []int64
	)
	activeDevices = []cloudclient.Device{
		{ID: hostID, AccountID: accountID, Name: "Root Host", Platform: "darwin", Role: "workstation", PublicKey: hostPub, IsRoot: true},
		{ID: midID, AccountID: accountID, Name: "Mid Mac", Platform: "darwin", Role: "workstation", PublicKey: midPub, EndorsedBy: hostID, EndorsementSig: midSig},
		{ID: phoneID, AccountID: accountID, Name: "Child Phone", Platform: "ios", Role: "controller", PublicKey: phonePub, EndorsedBy: midID, EndorsementSig: phoneSig},
		{ID: tempWebID, AccountID: accountID, Name: "Temp Chrome", Platform: "web_ephemeral", Role: "controller", PublicKey: tempWebPub, EndorsedBy: hostID, EndorsementSig: tempWebSig, EndorsementExp: &tempExp},
		{ID: longWebID, AccountID: accountID, Name: "Personal Chrome", Platform: "web_ephemeral", Role: "controller", PublicKey: longWebPub, EndorsedBy: hostID, EndorsementSig: longWebSig},
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices":
			// Mirror real lever-cloud: ONLY active (revoked_at IS NULL) devices are returned!
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": activeDevices, "policyVersion": 2})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/logout":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodPost && len(r.URL.Path) > len("/v1/auth/web-qr/") && r.URL.Path[len(r.URL.Path)-len("/approve"):] == "/approve":
			var in struct {
				ExpiresAt int64 `json:"expiresAt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			approvedExpLog = append(approvedExpLog, in.ExpiresAt)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     true,
				"device": cloudclient.Device{ID: longWebID, AccountID: accountID, Platform: "web_ephemeral", Role: "controller"},
			})
		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Seed an independently paired manual LAN controller (cloud_account_id='').
	scope, _, err := h.ensureDirectScope(ctx, true)
	if err != nil {
		t.Fatalf("ensureDirectScope: %v", err)
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		return saveLANController(tx, scope, p.Identity{ID: manualLANID, PublicKey: manualLANPub}, "Manual LAN iPad", false)
	}); err != nil {
		t.Fatalf("seed manual LAN controller: %v", err)
	}

	if err := h.relayCloud.saveCloudConfig(ctx, CloudConfig{
		Enabled:          true,
		ControlPlaneURL:  srv.URL,
		Email:            "owner@example.com",
		AccountID:        accountID,
		AccessToken:      "tok-owner",
		RefreshToken:     "ref-owner",
		AccessExpiresAt:  time.Now().Add(24 * time.Hour),
		RefreshExpiresAt: time.Now().Add(720 * time.Hour),
		Registered:       true,
		IsRoot:           true,
		Endorsed:         true,
		PinnedRootPub:    hostPub,
	}); err != nil {
		t.Fatalf("saveCloudConfig: %v", err)
	}

	// 1. Initial sync populates all 4 Cloud controllers with cloud_account_id and expires_at.
	if _, err := h.relayCloud.SyncCloudDevices(ctx); err != nil {
		t.Fatalf("initial SyncCloudDevices: %v", err)
	}
	hasController := func(id string) (exists bool, acct string, exp int64) {
		err := a.Store.ReadDB().QueryRowContext(
			ctx,
			"SELECT cloud_account_id, expires_at FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?",
			scope.HubID, scope.SpaceID, id,
		).Scan(&acct, &exp)
		return err == nil, acct, exp
	}
	for _, id := range []string{midID, phoneID, tempWebID, longWebID} {
		ok, acct, _ := hasController(id)
		if !ok || acct != accountID {
			t.Fatalf("expected controller %s tagged with %s, got ok=%v acct=%q", id, accountID, ok, acct)
		}
	}
	if _, _, exp := hasController(tempWebID); exp != tempExp.Unix() {
		t.Fatalf("expected tempWeb expires_at=%d, got %d", tempExp.Unix(), exp)
	}
	if _, _, exp := hasController(longWebID); exp != 0 {
		t.Fatalf("expected longWeb expires_at=0, got %d", exp)
	}

	// 2. Remove Mid Mac from activeDevices (simulating real lever-cloud ListDevices omitting revoked_at IS NOT NULL).
	// Child Phone remains in activeDevices, but its endorser Mid Mac is gone -> cascade-unendorsed!
	// Temp Chrome's endorsementExp is moved to the past -> expired!
	pastExp := time.Now().UTC().Add(-1 * time.Hour).Truncate(time.Second)
	pastWebSig := ed25519.Sign(hostPriv, cloudclient.EndorsementMessage(accountID, tempWebID, tempWebPub, "controller", pastExp.Unix()))
	mu.Lock()
	activeDevices = []cloudclient.Device{
		{ID: hostID, AccountID: accountID, Name: "Root Host", Platform: "darwin", Role: "workstation", PublicKey: hostPub, IsRoot: true},
		{ID: phoneID, AccountID: accountID, Name: "Child Phone", Platform: "ios", Role: "controller", PublicKey: phonePub, EndorsedBy: midID, EndorsementSig: phoneSig},
		{ID: tempWebID, AccountID: accountID, Name: "Temp Chrome", Platform: "web_ephemeral", Role: "controller", PublicKey: tempWebPub, EndorsedBy: hostID, EndorsementSig: pastWebSig, EndorsementExp: &pastExp},
		{ID: longWebID, AccountID: accountID, Name: "Personal Chrome", Platform: "web_ephemeral", Role: "controller", PublicKey: longWebPub, EndorsedBy: hostID, EndorsementSig: longWebSig},
	}
	mu.Unlock()

	if _, err := h.relayCloud.SyncCloudDevices(ctx); err != nil {
		t.Fatalf("reconcile SyncCloudDevices: %v", err)
	}

	// Mid Mac (revoked), Child Phone (cascade-unendorsed), and Temp Chrome (expired) MUST all be purged!
	for _, purgedID := range []string{midID, phoneID, tempWebID} {
		if ok, _, _ := hasController(purgedID); ok {
			t.Fatalf("SECURITY BUG: expected %s to be purged by declarative Cloud reconciliation", purgedID)
		}
	}
	// Long-lived browser AND independent manual LAN iPad MUST remain!
	if ok, _, _ := hasController(longWebID); !ok {
		t.Fatal("expected long-lived browser to remain trusted")
	}
	if ok, acct, _ := hasController(manualLANID); !ok || acct != "" {
		t.Fatalf("expected manual LAN controller untouched, got ok=%v acct=%q", ok, acct)
	}

	// 3. Offline local expiry check: even without another sync, an expired row is rejected by lookupSenderPublicKey (Dropbox).
	expiredLocalID := "20000000-0000-4000-8000-000000000077"
	expiredLocalPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		return saveCloudController(tx, scope, p.Identity{ID: expiredLocalID, PublicKey: expiredLocalPub}, "Expired Local Browser", accountID, time.Now().UTC().Add(-60*time.Second).Unix())
	}); err != nil {
		t.Fatalf("seed expired local row: %v", err)
	}
	if _, ok := h.relayCloud.lookupSenderPublicKey(ctx, expiredLocalID); ok {
		t.Fatal("SECURITY BUG: lookupSenderPublicKey accepted expired temporary web controller")
	}

	// 4. QR Web approval supports both temporary (7d) and persistent (expiresAt=0).
	q := url.Values{}
	q.Set("cp", srv.URL)
	q.Set("id", "30000000-0000-4000-8000-000000000001")
	q.Set("dev", longWebID)
	q.Set("pub", base64.RawURLEncoding.EncodeToString(longWebPub))
	q.Set("name", "Browser")
	qrLink := "leverdevice://web-auth?" + q.Encode()

	if _, err := h.Manage(ctx, Management{
		Action: "cloud_approve_web_qr",
		Cloud:  &CloudManageInput{QRLink: qrLink, Persistent: false},
	}); err != nil {
		t.Fatalf("approve temp web QR: %v", err)
	}
	if _, err := h.Manage(ctx, Management{
		Action: "cloud_approve_web_qr",
		Cloud:  &CloudManageInput{QRLink: qrLink, Persistent: true},
	}); err != nil {
		t.Fatalf("approve persistent web QR: %v", err)
	}
	mu.Lock()
	exps := append([]int64(nil), approvedExpLog...)
	mu.Unlock()
	if len(exps) != 2 || exps[0] <= time.Now().Unix() || exps[1] != 0 {
		t.Fatalf("expected [>now, 0] for temp vs persistent web QR approval, got %v", exps)
	}

	// 5. cloud_logout purges remaining Cloud-managed controllers while preserving manual LAN iPad.
	if _, err := h.Manage(ctx, Management{Action: "cloud_logout"}); err != nil {
		t.Fatalf("cloud_logout: %v", err)
	}
	if ok, _, _ := hasController(longWebID); ok {
		t.Fatal("SECURITY BUG: cloud_logout left Cloud-managed controller in remote_trusted_controllers")
	}
	if ok, _, _ := hasController(manualLANID); !ok {
		t.Fatal("cloud_logout unexpectedly removed independent manual LAN controller")
	}
}
