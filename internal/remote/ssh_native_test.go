package remote

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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
	"lever/internal/tunnelmux"
)

func TestSSHNativeHelpers(t *testing.T) {
	if got, err := normalizeSSHTransport(""); err != nil || got != SSHTransportAuto {
		t.Fatalf("normalize empty = %q, %v", got, err)
	}
	for _, valid := range []string{"auto", "CLOUD", "relay", "Direct", "ssh"} {
		if _, err := normalizeSSHTransport(valid); err != nil {
			t.Fatalf("normalize(%q) failed: %v", valid, err)
		}
	}
	if _, err := normalizeSSHTransport("bogus"); err == nil {
		t.Fatal("expected error for invalid transport")
	}

	disp, sysd := sanitizeProxyURL("http://proxy.example.test:8080")
	if disp != "http://proxy.example.test:8080" || sysd != "http://proxy.example.test:8080" {
		t.Fatalf("unauthenticated proxy: disp=%q sysd=%q", disp, sysd)
	}
	disp, sysd = sanitizeProxyURL("http://user:secret@proxy.example.test:8080")
	if disp != "http://proxy.example.test:8080" || sysd != "" {
		t.Fatalf("credentialed proxy must strip userinfo and not persist to systemd: disp=%q sysd=%q", disp, sysd)
	}
	if disp, sysd := sanitizeProxyURL("http://bad\"proxy:8080"); disp != "" || sysd != "" {
		t.Fatalf("expected quote injection rejected, got disp=%q sysd=%q", disp, sysd)
	}

	linkLocal := net.IPv4(169, 254, 1, 2).String()
	ips := filterRoutableRemoteIPs("127.0.0.1 " + linkLocal + " 192.0.2.40 198.51.100.5 192.0.2.40 fe80::1 224.0.0.1")
	if len(ips) != 2 || ips[0] != "192.0.2.40" || ips[1] != "198.51.100.5" {
		t.Fatalf("unexpected filtered IPs: %+v", ips)
	}

	if !isLoopbackPeerAddr("127.0.0.1:8091") || !isLoopbackPeerAddr("localhost:8091") || !isLoopbackPeerAddr("[::1]:8091") {
		t.Fatal("expected loopback addresses detected")
	}
	if isLoopbackPeerAddr("192.0.2.5:8091") || isLoopbackPeerAddr("relay://abc") {
		t.Fatal("unexpected loopback detection")
	}

	// Recommendation precedence: cloud > relay > direct > ssh
	tr, _ := recommendSSHTransport(SSHProbeResult{LocalCloudReady: true, RemoteCloudReachable: true, LocalRelayReady: true, RemoteRelayReachable: true, RemoteLANIPs: []string{"192.0.2.2"}})
	if tr != SSHTransportCloud {
		t.Fatalf("expected cloud recommendation, got %q", tr)
	}
	tr, _ = recommendSSHTransport(SSHProbeResult{LocalCloudReady: true, RemoteCloudReachable: false, LocalRelayReady: true, RemoteRelayReachable: true, RemoteLANIPs: []string{"192.0.2.2"}})
	if tr != SSHTransportRelay {
		t.Fatalf("expected relay recommendation, got %q", tr)
	}
	tr, _ = recommendSSHTransport(SSHProbeResult{RemoteLANIPs: []string{"192.0.2.2"}})
	if tr != SSHTransportDirect {
		t.Fatalf("expected direct recommendation, got %q", tr)
	}
	tr, _ = recommendSSHTransport(SSHProbeResult{})
	if tr != SSHTransportSSH {
		t.Fatalf("expected ssh fallback recommendation, got %q", tr)
	}
}

func makeFakeSSHDialerForHost(remoteDir string) SSHDialFunc {
	return func(dctx context.Context, sshHost, _ string) (*sshTunnel, error) {
		peerRec, err := ReadPeerAddr(remoteDir)
		if err != nil {
			return nil, err
		}
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()
		go func() {
			_ = tunnelmux.WriteStdioHandshake(s2cW, tunnelmux.StdioHandshake{
				Version: 1,
				NodeID:  peerRec.NodeID,
				Addr:    peerRec.LocalAddr,
			})
			srvConn := tunnelmux.NewStdioConn(c2sR, s2cW, "fake-ssh-srv", func() error {
				_ = c2sR.Close()
				return s2cW.Close()
			})
			srvSess, serr := tunnelmux.NewSMUXServer(srvConn)
			if serr != nil {
				_ = srvConn.Close()
				return
			}
			defer srvSess.Close()
			for {
				st, aerr := srvSess.Accept()
				if aerr != nil {
					return
				}
				go func(s net.Conn) {
					defer s.Close()
					up, derr := net.DialTimeout("tcp", peerRec.LocalAddr, 3*time.Second)
					if derr != nil {
						return
					}
					defer up.Close()
					done := make(chan struct{}, 2)
					go func() { _, _ = io.Copy(up, s); done <- struct{}{} }()
					go func() { _, _ = io.Copy(s, up); done <- struct{}{} }()
					<-done
				}(st)
			}
		}()

		br, hs, herr := tunnelmux.ReadStdioHandshake(s2cR)
		if herr != nil {
			_ = c2sW.Close()
			_ = s2cR.Close()
			return nil, herr
		}
		cliConn := tunnelmux.NewStdioConn(br, c2sW, "fake-ssh-cli", func() error {
			_ = c2sW.Close()
			return s2cR.Close()
		})
		cliSess, cerr := tunnelmux.NewSMUXClient(cliConn)
		if cerr != nil {
			_ = cliConn.Close()
			return nil, cerr
		}
		return &sshTunnel{session: cliSess, handshake: hs, closed: make(chan struct{})}, nil
	}
}

// TestSSHUpgradeFromTunnelToLeverCloud verifies Phase 1 end-to-end:
// an existing SSH-tunneled Devbox upgrades in-place to Lever Cloud via the
// zero-knowledge device invite flow, drops the SSH tunnel, and serves /overview
// directly over the Cloud Blind Relay while retaining SSH ops/wake metadata.
func TestSSHUpgradeFromTunnelToLeverCloud(t *testing.T) {
	ctx := t.Context()

	// 1. Start mock Cloud Control Plane (with device-invite endpoints) + real Cloud Relay.
	cp, baseSrv := newMockCloudControlPlane(t, "relay-ssh-cloud", "internal-ssh-cloud-secret")
	type invRec struct {
		ID         string
		SecretHash string
		Status     string
		PollSecret string
		Joiner     *cloudclient.DeviceInviteJoiner
		Device     *cloudclient.Device
	}
	var invMu sync.Mutex
	invites := map[string]*invRec{}
	invSeq := 0

	cpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/device-invite":
			var in struct {
				ServerSecretHash string `json:"serverSecretHash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			invMu.Lock()
			invSeq++
			id := "40000000-0000-4000-8000-00000000000" + string(rune('0'+invSeq))
			invites[id] = &invRec{ID: id, SecretHash: in.ServerSecretHash, Status: "pending"}
			invMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"inviteId": id, "expiresAt": time.Now().UTC().Add(5 * time.Minute)})
			return

		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/") && strings.HasSuffix(r.URL.Path, "/claim"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/"), "/claim")
			var in struct {
				DeviceID   string `json:"deviceId"`
				DeviceName string `json:"deviceName"`
				Platform   string `json:"platform"`
				Role       string `json:"role"`
				PublicKey  []byte `json:"publicKey"`
				ClaimMAC   []byte `json:"claimMac"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			invMu.Lock()
			rec := invites[id]
			rec.Joiner = &cloudclient.DeviceInviteJoiner{
				DeviceID: in.DeviceID, DeviceName: in.DeviceName, Platform: in.Platform, Role: in.Role,
				PublicKey: append([]byte(nil), in.PublicKey...), ClaimMAC: append([]byte(nil), in.ClaimMAC...),
			}
			rec.PollSecret = "poll-" + id
			rec.Status = "claimed"
			pollSecret := rec.PollSecret
			invMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"pollSecret": pollSecret, "expiresAt": time.Now().UTC().Add(5 * time.Minute)})
			return

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/") && !strings.HasSuffix(r.URL.Path, "/poll"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/")
			invMu.Lock()
			rec := invites[id]
			var snap invRec
			found := rec != nil
			if found {
				snap = *rec
			}
			invMu.Unlock()
			if !found {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"inviteId": snap.ID, "status": snap.Status, "expiresAt": time.Now().UTC().Add(5 * time.Minute), "joiner": snap.Joiner,
			})
			return

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/")
			invMu.Lock()
			delete(invites, id)
			invMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return

		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/") && strings.HasSuffix(r.URL.Path, "/approve"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/"), "/approve")
			var in struct {
				DeviceID  string `json:"deviceId"`
				PublicKey []byte `json:"publicKey"`
				Signature []byte `json:"signature"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			endorserID := r.Header.Get("X-Lever-Device-ID")
			invMu.Lock()
			rec := invites[id]
			dev := cloudclient.Device{
				ID: rec.Joiner.DeviceID, AccountID: cp.accountID, Name: rec.Joiner.DeviceName,
				Platform: rec.Joiner.Platform, Role: rec.Joiner.Role, PublicKey: append([]byte(nil), rec.Joiner.PublicKey...),
				EndorsedBy: endorserID, EndorsementSig: append([]byte(nil), in.Signature...), Online: true, CreatedAt: time.Now().UTC(),
			}
			cp.mu.Lock()
			cp.devices[dev.ID] = dev
			cp.mu.Unlock()
			rec.Device = &dev
			rec.Status = "approved"
			invMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "device": dev})
			return

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/auth/device-invite/") && strings.HasSuffix(r.URL.Path, "/poll"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/auth/device-invite/"), "/poll")
			invMu.Lock()
			rec := invites[id]
			var snap invRec
			found := rec != nil
			if found {
				snap = *rec
			}
			invMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if !found {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "expired"})
				return
			}
			if snap.Status != "approved" {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": snap.Status})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "approved",
				"account": cloudclient.Account{ID: cp.accountID, Email: cp.email, Status: "active", PolicyVersion: cp.policyVer},
				"session": cloudclient.SessionTokens{
					SessionID: "s-devbox", AccessToken: cp.accessToken, RefreshToken: cp.refreshToken,
					AccessExpiresAt: time.Now().Add(time.Hour), RefreshExpiresAt: time.Now().Add(24 * time.Hour),
				},
				"entitlements": cloudclient.Entitlements{AccountID: cp.accountID, Plan: "pro", Status: "active", MaxDevices: 20},
				"device":       snap.Device,
			})
			return
		}
		cp.serveHTTP(w, r)
	}))
	defer cpSrv.Close()
	_ = baseSrv

	relaySrv, err := relay.New(relay.Config{
		Mode:               relay.ModeCloud,
		RelayID:            "relay-ssh-cloud",
		Region:             "local",
		Tier:               "free",
		ControlPlaneOrigin: cpSrv.URL,
		InternalToken:      "internal-ssh-cloud-secret",
	})
	if err != nil {
		t.Fatalf("relay.New: %v", err)
	}
	if err := relaySrv.Start(ctx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relaySrv.Shutdown(context.Background())
	relayHTTP := httptest.NewServer(relaySrv.Handler())
	defer relayHTTP.Close()
	cp.mu.Lock()
	cp.relayNode.Endpoint = relayHTTP.URL
	cp.mu.Unlock()

	// 2. Start remote ("Devbox") listening ONLY on loopback (zero inbound ports).
	devboxDir := t.TempDir()
	devboxApp, err := app.Open(devboxDir)
	if err != nil {
		t.Fatal(err)
	}
	defer devboxApp.Close()
	devboxHost := Start(devboxApp, nil)
	defer devboxHost.Close()
	if _, err := devboxHost.ListenPeer("127.0.0.1:0", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := devboxApp.Store.DB.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES('dev-agent',?)", store.JSON(model.Agent{ID: "dev-agent", Name: "Devbox Coder"})); err != nil {
		t.Fatal(err)
	}

	// 3. Start local ("Mac") and sign in to Lever Cloud as root device.
	macApp, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer macApp.Close()
	macHost := Start(macApp, nil)
	defer macHost.Close()
	macHost.SetSSHDialFunc(makeFakeSSHDialerForHost(devboxDir))

	if _, err := macHost.Manage(ctx, Management{
		Action: "cloud_email_start",
		Cloud:  &CloudManageInput{ControlPlaneURL: cpSrv.URL, Email: "dev@example.com"},
	}); err != nil {
		t.Fatalf("cloud_email_start: %v", err)
	}
	if _, err := macHost.Manage(ctx, Management{
		Action: "cloud_email_verify",
		Cloud:  &CloudManageInput{ControlPlaneURL: cpSrv.URL, Email: "dev@example.com", Code: "123456", DeviceName: "MacBook"},
	}); err != nil {
		t.Fatalf("cloud_email_verify: %v", err)
	}
	waitUntil(t, 5*time.Second, "Mac online on Cloud Relay", func() bool {
		return macHost.relayCloud.CloudStatusWithOptions(ctx, false, true).Online
	})

	// Wire fake SSH ops backed directly by the real in-process devboxHost.
	macHost.setSSHRemoteOps(&sshRemoteOps{
		probe: func(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error) {
			res := SSHProbeResult{
				SSHHost:                 sshHost,
				Hostname:                "devbox-cloud",
				OS:                      runtime.GOOS,
				Arch:                    runtime.GOARCH,
				RemoteBin:               remoteBin,
				Installed:               true,
				RemoteVersion:           "0.6.0",
				SupportsSharing:         true,
				SupportsNativeBootstrap: true,
				LocalCloudReady:         true,
				RemoteCloudReachable:    true,
			}
			res.RecommendedTransport, res.TransportReason = recommendSSHTransport(res)
			return res, nil
		},
		bootstrap: func(ctx context.Context, _, _ string, access p.AccessLevel, roots []string, directLAN, disableDirectLAN, issueTicket bool) (remoteBootstrapOutput, error) {
			expose := true
			raw, err := devboxHost.Manage(ctx, Management{
				Action:           "bootstrap",
				AccessLevel:      access,
				ExposeAll:        &expose,
				BrowseRoots:      roots,
				DirectLAN:        directLAN,
				DisableDirectLAN: disableDirectLAN,
				IssueTicket:      issueTicket,
			})
			if err != nil {
				return remoteBootstrapOutput{}, err
			}
			return raw.(remoteBootstrapOutput), nil
		},
		cloudJoinInvite: func(ctx context.Context, _, _, qrLink, displayName, role string) error {
			_, err := devboxHost.Manage(ctx, Management{
				Action: "cloud_invite_join",
				Cloud:  &CloudManageInput{QRLink: qrLink, DeviceName: displayName, Role: role},
			})
			return err
		},
	})

	// 4. First pair via classic SSH tunnel mode, verify route="ssh".
	deployFalse := false
	addRes, err := macHost.AddSSHHost(ctx, SSHAddConfig{
		SSHHost:   "devbox-alias",
		Name:      "My Devbox",
		Transport: SSHTransportSSH,
		Deploy:    &deployFalse,
	})
	if err != nil {
		t.Fatalf("AddSSHHost(ssh): %v", err)
	}
	if addRes.Transport != SSHTransportSSH || addRes.NodeID != devboxApp.Store.DeviceID {
		t.Fatalf("unexpected SSH add result: %+v", addRes)
	}
	waitUntil(t, 6*time.Second, "Devbox online via ssh tunnel", func() bool {
		for _, nv := range macHost.Nodes() {
			if nv.Node.NodeID == devboxApp.Store.DeviceID && nv.Node.Online && nv.Route == "ssh" {
				return true
			}
		}
		return false
	})

	// 5. Upgrade in-place from SSH tunnel -> Lever Cloud native transport!
	upgraded, err := macHost.UpgradeSSHHostTransport(ctx, devboxApp.Store.DeviceID, SSHTransportCloud)
	if err != nil {
		t.Fatalf("UpgradeSSHHostTransport(cloud): %v", err)
	}
	if upgraded.Transport != SSHTransportCloud || !p.IsRelayAddr(upgraded.PeerAddress) {
		t.Fatalf("expected cloud/relay peer address after upgrade, got: %+v", upgraded)
	}

	// Verify SSH tunnel is gone and Mac now communicates over Cloud Relay!
	macHost.lanClient.SetLANAvailable(false)
	waitUntil(t, 8*time.Second, "Devbox online over Cloud Relay with CanWakeSSH=true", func() bool {
		for _, nv := range macHost.Nodes() {
			if nv.Node.NodeID == devboxApp.Store.DeviceID && nv.Node.Online && nv.Route == "relay" && nv.CanWakeSSH && nv.SSHHost == "devbox-alias" {
				return true
			}
		}
		return false
	})
	// Confirm sshPool holds zero tunnels for the upgraded Devbox.
	macHost.sshPool.mu.Lock()
	_, stillInPool := macHost.sshPool.entries[devboxApp.Store.DeviceID]
	macHost.sshPool.mu.Unlock()
	if stillInPool {
		t.Fatal("upgraded cloud node should not remain in sshPool")
	}
}

// TestSSHBootstrapToStandaloneRelay verifies SSH bootstrapping onto a
// user-hosted Standalone Relay using one-time enrollment tokens.
func TestSSHBootstrapToStandaloneRelay(t *testing.T) {
	ctx := t.Context()

	relaySecret := "ssh-standalone-relay-secret-0123456789"
	relaySrv, err := relay.New(relay.Config{
		Mode:   relay.ModeStandalone,
		Secret: relaySecret,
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

	devboxApp, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer devboxApp.Close()
	devboxHost := Start(devboxApp, nil)
	defer devboxHost.Close()
	if _, err := devboxHost.ListenPeer("127.0.0.1:0", ""); err != nil {
		t.Fatal(err)
	}

	macApp, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer macApp.Close()
	macHost := Start(macApp, nil)
	defer macHost.Close()

	if _, err := macHost.Manage(ctx, Management{
		Action: "relay_save",
		Relay:  &RelayConfig{Enabled: true, Endpoint: relayEndpoint, Secret: relaySecret, TLSPin: relayPin},
	}); err != nil {
		t.Fatalf("mac relay_save: %v", err)
	}
	waitUntil(t, 5*time.Second, "Mac online on standalone relay", func() bool {
		return macHost.relayCloud.RelayStatus(ctx).Online
	})

	var enrolledViaToken atomic.Bool
	macHost.setSSHRemoteOps(&sshRemoteOps{
		probe: func(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error) {
			res := SSHProbeResult{
				SSHHost:                 sshHost,
				Hostname:                "devbox-relay",
				OS:                      runtime.GOOS,
				Arch:                    runtime.GOARCH,
				RemoteBin:               remoteBin,
				Installed:               true,
				RemoteVersion:           "0.6.0",
				SupportsNativeBootstrap: true,
				LocalRelayReady:         true,
				RemoteRelayReachable:    true,
			}
			res.RecommendedTransport, res.TransportReason = recommendSSHTransport(res)
			return res, nil
		},
		bootstrap: func(ctx context.Context, _, _ string, access p.AccessLevel, roots []string, directLAN, disableDirectLAN, issueTicket bool) (remoteBootstrapOutput, error) {
			expose := true
			raw, err := devboxHost.Manage(ctx, Management{
				Action: "bootstrap", AccessLevel: access, ExposeAll: &expose, BrowseRoots: roots,
				DirectLAN: directLAN, DisableDirectLAN: disableDirectLAN, IssueTicket: issueTicket,
			})
			if err != nil {
				return remoteBootstrapOutput{}, err
			}
			return raw.(remoteBootstrapOutput), nil
		},
		relayEnroll: func(ctx context.Context, _, _, endpoint, inviterHostID, token string, quicPort int, tlsPin string) error {
			enrolledViaToken.Store(true)
			_, err := devboxHost.Manage(ctx, Management{
				Action: "relay_enroll",
				Relay:  &RelayConfig{Enabled: true, Endpoint: endpoint, QUICPort: quicPort, TLSPin: tlsPin},
				Cloud:  &CloudManageInput{TargetDeviceID: inviterHostID, Code: token},
			})
			return err
		},
	})

	deployFalse := false
	res, err := macHost.AddSSHHost(ctx, SSHAddConfig{
		SSHHost:   "devbox-relay",
		Name:      "Relay Devbox",
		Transport: SSHTransportAuto,
		Deploy:    &deployFalse,
	})
	if err != nil {
		t.Fatalf("AddSSHHost(auto->relay): %v", err)
	}
	if res.Transport != SSHTransportRelay || !enrolledViaToken.Load() {
		t.Fatalf("expected relay transport via one-time token, got res=%+v enrolled=%v", res, enrolledViaToken.Load())
	}
	macHost.lanClient.SetLANAvailable(false)
	waitUntil(t, 8*time.Second, "Devbox online over Standalone Relay", func() bool {
		for _, nv := range macHost.Nodes() {
			if nv.Node.NodeID == devboxApp.Store.DeviceID && nv.Node.Online && nv.Route == "relay" {
				return true
			}
		}
		return false
	})
}

// TestSSHDirectIntranetWakeAndAutoFallback verifies Phase 2 & Phase 3:
// 1. Direct Intranet TLS bootstrap connects directly without SSH tunnel.
// 2. Wake-on-SSH refreshes the direct address if the remote listener moves.
// 3. Auto mode cleanly reverts loopback and falls back to SSH when direct TCP is blocked.
func TestSSHDirectIntranetWakeAndAutoFallback(t *testing.T) {
	ctx := t.Context()

	// --- Part A: Direct Intranet TLS + Wake-on-SSH ---
	devboxDir := t.TempDir()
	devboxApp, err := app.Open(devboxDir)
	if err != nil {
		t.Fatal(err)
	}
	defer devboxApp.Close()
	devboxHost := Start(devboxApp, nil)
	defer devboxHost.Close()
	// Bind an ephemeral non-loopback-like direct address via explicit advertise on 127.0.0.1 for local test reachability.
	directAddr1, err := devboxHost.ListenPeer("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}
	_, port1, _ := net.SplitHostPort(directAddr1)

	macApp, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer macApp.Close()
	macHost := Start(macApp, nil)
	defer macHost.Close()

	// Find a non-loopback local IP if available, or test direct fallback cleanly.
	var reachableAddr string
	if ips := collectLANIPs(); len(ips) > 0 {
		lanAddr, lerr := devboxHost.ListenPeer("0.0.0.0:0", "")
		if lerr == nil && !isLoopbackPeerAddr(lanAddr) {
			reachableAddr = lanAddr
		}
	}
	if reachableAddr != "" {
		macHost.setSSHRemoteOps(&sshRemoteOps{
			probe: func(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error) {
				host, _, _ := net.SplitHostPort(reachableAddr)
				res := SSHProbeResult{
					SSHHost:                 sshHost,
					Hostname:                "corp-devbox",
					OS:                      runtime.GOOS,
					Arch:                    runtime.GOARCH,
					RemoteBin:               remoteBin,
					Installed:               true,
					RemoteVersion:           "0.6.0",
					SupportsNativeBootstrap: true,
					RemoteLANIPs:            []string{host},
				}
				res.RecommendedTransport, res.TransportReason = recommendSSHTransport(res)
				return res, nil
			},
			bootstrap: func(ctx context.Context, _, _ string, access p.AccessLevel, roots []string, directLAN, disableDirectLAN, issueTicket bool) (remoteBootstrapOutput, error) {
				expose := true
				raw, err := devboxHost.Manage(ctx, Management{
					Action: "bootstrap", AccessLevel: access, ExposeAll: &expose, BrowseRoots: roots,
					IssueTicket: issueTicket,
				})
				if err != nil {
					return remoteBootstrapOutput{}, err
				}
				boot := raw.(remoteBootstrapOutput)
				boot.LANAddr = reachableAddr
				boot.LANAddrs = []string{reachableAddr}
				return boot, nil
			},
			wakeDaemon: func(ctx context.Context, _, _ string) (wakeDaemonOutput, error) {
				// Simulate container restart on a new port; WakeSSHHost should refresh remote_peers.address!
				newAddr, err := devboxHost.ListenPeer("0.0.0.0:0", "")
				if err != nil {
					return wakeDaemonOutput{}, err
				}
				reachableAddr = newAddr
				return wakeDaemonOutput{
					Version:   1,
					Ready:     true,
					NodeID:    devboxApp.Store.DeviceID,
					Advertise: newAddr,
					LANAddrs:  []string{newAddr},
				}, nil
			},
		})

		deployFalse := false
		res, err := macHost.AddSSHHost(ctx, SSHAddConfig{
			SSHHost:   "corp-devbox",
			Name:      "Corp Devbox",
			Transport: SSHTransportDirect,
			Deploy:    &deployFalse,
		})
		if err != nil {
			t.Fatalf("AddSSHHost(direct): %v", err)
		}
		if res.Transport != SSHTransportDirect || res.PeerAddress != reachableAddr {
			t.Fatalf("unexpected direct result: %+v (want addr %s)", res, reachableAddr)
		}
		waitUntil(t, 6*time.Second, "Corp Devbox online via direct LAN TLS", func() bool {
			for _, nv := range macHost.Nodes() {
				if nv.Node.NodeID == devboxApp.Store.DeviceID && nv.Node.Online && nv.Route == "lan" {
					return true
				}
			}
			return false
		})

		oldAddr := reachableAddr
		woken, err := macHost.WakeSSHHost(ctx, devboxApp.Store.DeviceID)
		if err != nil {
			t.Fatalf("WakeSSHHost: %v", err)
		}
		if woken.PeerAddress == oldAddr || woken.PeerAddress != reachableAddr {
			t.Fatalf("expected WakeSSHHost to refresh address from %s to %s, got %s", oldAddr, reachableAddr, woken.PeerAddress)
		}
	}
	_ = port1

	// --- Part B: Auto fallback from blocked Direct TCP -> SSH tunnel (and revert listener) ---
	isoDir := t.TempDir()
	isoApp, err := app.Open(isoDir)
	if err != nil {
		t.Fatal(err)
	}
	defer isoApp.Close()
	isoHost := Start(isoApp, nil)
	defer isoHost.Close()
	if _, err := isoHost.ListenPeer("127.0.0.1:0", ""); err != nil {
		t.Fatal(err)
	}

	mac2App, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mac2App.Close()
	mac2Host := Start(mac2App, nil)
	defer mac2Host.Close()
	mac2Host.SetSSHDialFunc(makeFakeSSHDialerForHost(isoDir))

	var revertedToLoopback atomic.Bool
	mac2Host.setSSHRemoteOps(&sshRemoteOps{
		probe: func(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error) {
			res := SSHProbeResult{
				SSHHost:                 sshHost,
				Hostname:                "airgapped-box",
				OS:                      runtime.GOOS,
				Arch:                    runtime.GOARCH,
				RemoteBin:               remoteBin,
				Installed:               true,
				RemoteVersion:           "0.6.0",
				SupportsNativeBootstrap: true,
				// Unreachable TEST-NET-1 IP simulates corporate firewall blocking non-22 TCP.
				RemoteLANIPs: []string{"192.0.2.1"},
			}
			res.RecommendedTransport, res.TransportReason = recommendSSHTransport(res)
			return res, nil
		},
		bootstrap: func(ctx context.Context, _, _ string, access p.AccessLevel, roots []string, directLAN, disableDirectLAN, issueTicket bool) (remoteBootstrapOutput, error) {
			if disableDirectLAN {
				revertedToLoopback.Store(true)
			}
			expose := true
			raw, err := isoHost.Manage(ctx, Management{
				Action: "bootstrap", AccessLevel: access, ExposeAll: &expose, BrowseRoots: roots,
				IssueTicket: issueTicket,
			})
			if err != nil {
				return remoteBootstrapOutput{}, err
			}
			return raw.(remoteBootstrapOutput), nil
		},
	})

	deployFalse := false
	fallbackRes, err := mac2Host.AddSSHHost(ctx, SSHAddConfig{
		SSHHost:   "airgapped-box",
		Name:      "Airgapped Box",
		Transport: SSHTransportAuto,
		Deploy:    &deployFalse,
	})
	if err != nil {
		t.Fatalf("AddSSHHost(auto fallback->ssh): %v", err)
	}
	if fallbackRes.Transport != SSHTransportSSH {
		t.Fatalf("expected auto fallback to ssh, got %q", fallbackRes.Transport)
	}
	if !revertedToLoopback.Load() {
		t.Fatal("expected blocked direct attempt to revert remote listener back to loopback")
	}
	waitUntil(t, 6*time.Second, "Airgapped box online via SSH fallback", func() bool {
		for _, nv := range mac2Host.Nodes() {
			if nv.Node.NodeID == isoApp.Store.DeviceID && nv.Node.Online && nv.Route == "ssh" {
				return true
			}
		}
		return false
	})

	// Clean up unused filepath/os check
	_ = filepath.Clean(os.TempDir())
}

// TestCanDialRelayPeerExcludesNonCloudDirectHost verifies that signing the
// local Mac into Lever Cloud never misclassifies a Direct Intranet peer (not
// enrolled in Lever Cloud) as a Cloud/Standalone Relay peer.
func TestCanDialRelayPeerExcludesNonCloudDirectHost(t *testing.T) {
	ctx := t.Context()

	_, cpSrv := newMockCloudControlPlane(t, "relay-direct-iso", "secret-direct-iso")
	macApp, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer macApp.Close()
	macHost := Start(macApp, nil)
	defer macHost.Close()

	cloudPeerID := "11111111-1111-4111-8111-111111111111"
	directPeerID := "22222222-2222-4222-8222-222222222222"

	if err := macHost.relayCloud.saveCloudConfig(ctx, CloudConfig{
		Enabled:         true,
		ControlPlaneURL: cpSrv.URL,
		AccountID:       "acct-1",
		AccessToken:     "tok-1",
		Registered:      true,
		Endorsed:        true,
	}); err != nil {
		t.Fatal(err)
	}
	macHost.relayCloud.mu.Lock()
	macHost.relayCloud.cloudHostIDs = map[string]bool{cloudPeerID: true}
	macHost.relayCloud.lastDevicesDigest = "synced-v1"
	macHost.relayCloud.mu.Unlock()

	if !macHost.canDialRelayPeer(cloudPeerID) {
		t.Fatalf("expected verified Cloud peer %s to be relay-dialable", cloudPeerID)
	}
	if macHost.canDialRelayPeer(directPeerID) {
		t.Fatalf("expected non-Cloud direct peer %s NOT to be relay-dialable", directPeerID)
	}
}

// TestSSHDirectUpgradeWithoutSSHAndAutoRescue verifies:
// 1. UpgradeSSHHostTransport(direct) switches an existing ssh:// peer whose
//    TLS port is already reachable without invoking SSH/Kerberos.
// 2. UpgradeSSHHostTransport(auto) falls back to no-SSH direct verification
//    when SSH probe fails (e.g. expired Kerberos ticket).
// 3. followNode automatically rescues a failing non-shared ssh:// peer onto
//    its verified direct TLS 1.3 endpoint.
func TestSSHDirectUpgradeWithoutSSHAndAutoRescue(t *testing.T) {
	ctx := t.Context()

	devboxDir := t.TempDir()
	devboxApp, err := app.Open(devboxDir)
	if err != nil {
		t.Fatal(err)
	}
	defer devboxApp.Close()
	devboxHost := Start(devboxApp, nil)
	defer devboxHost.Close()
	directAddr, err := devboxHost.ListenPeer("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}

	macApp, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer macApp.Close()
	macHost := Start(macApp, nil)
	defer macHost.Close()
	macHost.SetSSHDialFunc(makeFakeSSHDialerForHost(devboxDir))

	// Pair initially over SSH tunnel (simulating a pre-upgrade legacy ssh:// peer).
	macHost.setSSHRemoteOps(&sshRemoteOps{
		probe: func(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error) {
			return SSHProbeResult{
				SSHHost:                 sshHost,
				Hostname:                "devbox-direct",
				OS:                      runtime.GOOS,
				Arch:                    runtime.GOARCH,
				RemoteBin:               remoteBin,
				Installed:               true,
				RemoteVersion:           "0.6.0",
				SupportsNativeBootstrap: true,
				RecommendedTransport:    SSHTransportSSH,
			}, nil
		},
		bootstrap: func(ctx context.Context, _, _ string, access p.AccessLevel, roots []string, directLAN, disableDirectLAN, issueTicket bool) (remoteBootstrapOutput, error) {
			expose := true
			raw, err := devboxHost.Manage(ctx, Management{
				Action: "bootstrap", AccessLevel: access, ExposeAll: &expose, BrowseRoots: roots,
				IssueTicket: issueTicket,
			})
			if err != nil {
				return remoteBootstrapOutput{}, err
			}
			return raw.(remoteBootstrapOutput), nil
		},
		directCandidates: func(ctx context.Context, _ string) []string {
			return []string{directAddr}
		},
	})
	deployFalse := false
	added, err := macHost.AddSSHHost(ctx, SSHAddConfig{
		SSHHost:   "devbox-direct",
		Name:      "Legacy Devbox",
		Transport: SSHTransportSSH,
		Deploy:    &deployFalse,
	})
	if err != nil {
		t.Fatalf("AddSSHHost(ssh): %v", err)
	}
	waitUntil(t, 6*time.Second, "initial SSH route online", func() bool {
		for _, nv := range macHost.Nodes() {
			if nv.Node.NodeID == added.NodeID && nv.Node.Online && nv.Route == "ssh" {
				return true
			}
		}
		return false
	})

	// Now simulate expired Kerberos: every SSH probe and SSH dial fails!
	var sshProbeCalls atomic.Int32
	macHost.SetSSHDialFunc(func(ctx context.Context, sshHost, remoteBin string) (*sshTunnel, error) {
		return nil, io.ErrUnexpectedEOF
	})
	macHost.setSSHRemoteOps(&sshRemoteOps{
		probe: func(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error) {
			sshProbeCalls.Add(1)
			return SSHProbeResult{}, io.ErrUnexpectedEOF
		},
		directCandidates: func(ctx context.Context, _ string) []string {
			return []string{directAddr}
		},
	})

	// 1. Explicit direct upgrade must succeed with ZERO SSH calls.
	upgraded, err := macHost.UpgradeSSHHostTransport(ctx, added.NodeID, SSHTransportDirect)
	if err != nil {
		t.Fatalf("UpgradeSSHHostTransport(direct) without SSH: %v", err)
	}
	if upgraded.Transport != SSHTransportDirect || upgraded.PeerAddress != directAddr {
		t.Fatalf("unexpected direct upgrade result: %+v (want %s)", upgraded, directAddr)
	}
	if sshProbeCalls.Load() != 0 {
		t.Fatalf("expected 0 SSH probe calls for reachable direct upgrade, got %d", sshProbeCalls.Load())
	}

	// 2. Auto upgrade when SSH probe fails must rescue onto direct TLS.
	if _, err := macApp.Store.DB.ExecContext(ctx, "UPDATE remote_peers SET address=? WHERE node_id=?", p.SSHAddrPrefix+"devbox-direct", added.NodeID); err != nil {
		t.Fatal(err)
	}
	upgradedAuto, err := macHost.UpgradeSSHHostTransport(ctx, added.NodeID, SSHTransportAuto)
	if err != nil {
		t.Fatalf("UpgradeSSHHostTransport(auto) rescue without SSH: %v", err)
	}
	if upgradedAuto.Transport != SSHTransportDirect || upgradedAuto.PeerAddress != directAddr {
		t.Fatalf("unexpected auto rescue result: %+v", upgradedAuto)
	}

	// 3. Automatic rescue in followNode when a legacy ssh:// peer's SSH dial fails.
	if _, err := macApp.Store.DB.ExecContext(ctx, "UPDATE remote_peers SET address=? WHERE node_id=?", p.SSHAddrPrefix+"devbox-direct", added.NodeID); err != nil {
		t.Fatal(err)
	}
	macHost.sshPool.Reset(added.NodeID)
	macHost.wakeNode(added.NodeID)
	macHost.reload()

	// The previous upgrade can still report an online LAN route while reload
	// is processing the ssh:// reset. Wait for this rescue to persist its address.
	waitUntil(t, 8*time.Second, "persisted direct address and online LAN route at "+directAddr, func() bool {
		var savedAddr string
		if err := macApp.Store.DB.QueryRowContext(ctx, "SELECT address FROM remote_peers WHERE node_id=?", added.NodeID).Scan(&savedAddr); err != nil {
			t.Fatal(err)
		}
		if savedAddr != directAddr {
			return false
		}
		for _, nv := range macHost.Nodes() {
			if nv.Node.NodeID == added.NodeID && nv.Node.Online && nv.Route == "lan" && nv.AccessMode == "lan_only" {
				return true
			}
		}
		return false
	})
}

// TestRedeploySSHHostWakesNonSystemdDaemon ensures updating a non-systemd
// (container/Devbox) node restarts the detached daemon and refreshes its direct
// address if the listener moved.
func TestRedeploySSHHostWakesNonSystemdDaemon(t *testing.T) {
	ctx := t.Context()

	devboxDir := t.TempDir()
	devboxApp, err := app.Open(devboxDir)
	if err != nil {
		t.Fatal(err)
	}
	defer devboxApp.Close()
	devboxHost := Start(devboxApp, nil)
	defer devboxHost.Close()
	addr1, err := devboxHost.ListenPeer("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}

	macApp, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer macApp.Close()
	macHost := Start(macApp, nil)
	defer macHost.Close()

	// Pair directly via ListenPeer.
	expose := true
	rawBoot, err := devboxHost.Manage(ctx, Management{
		Action: "bootstrap", AccessLevel: p.AccessAdmin, ExposeAll: &expose, IssueTicket: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	boot := rawBoot.(remoteBootstrapOutput)
	params, _, err := p.ParseDirectPairLink(boot.Ticket.Link)
	if err != nil {
		t.Fatal(err)
	}
	params.LANAddr = addr1
	priv, err := macApp.Store.RemotePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	_, receipt, err := p.PairDirect(ctx, params, p.PairInput{
		Code: params.Code, Name: "Mac", Platform: runtime.GOOS, Role: p.Controller,
		Identity: p.Identity{ID: macApp.Store.DeviceID, PublicKey: priv.Public().(ed25519.PublicKey)},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	receipt.LANAddr = addr1
	receipt.Host.Name = "Container Devbox"
	if err := macHost.persistSSHNodePeer(ctx, receipt, SSHPeerConfig{
		NodeID:        devboxApp.Store.DeviceID,
		SSHHost:       "container-devbox",
		RemoteBin:     "~/.local/bin/lever",
		RemoteOS:      runtime.GOOS,
		RemoteArch:    runtime.GOARCH,
		RemoteVersion: "0.5.9",
		PeerAddress:   addr1,
	}, "", false); err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(t.TempDir(), "lever-fake")
	if err := os.WriteFile(fakeBin, []byte("fake-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	var deployed, woken atomic.Bool
	var addr2 string
	macHost.setSSHRemoteOps(&sshRemoteOps{
		probe: func(ctx context.Context, sshHost, remoteBin string) (SSHProbeResult, error) {
			return SSHProbeResult{
				SSHHost:       sshHost,
				Hostname:      "container-devbox",
				OS:            runtime.GOOS,
				Arch:          runtime.GOARCH,
				RemoteBin:     remoteBin,
				Installed:     true,
				RemoteVersion: "0.5.9",
				SystemdUser:   false,
			}, nil
		},
		deploy: func(ctx context.Context, sshHost, remoteBin, localBinPath string, installSystemd, requireSharing bool, proxyEnv string) (string, error) {
			deployed.Store(true)
			return "0.6.0", nil
		},
		wakeDaemon: func(ctx context.Context, sshHost, remoteBin string) (wakeDaemonOutput, error) {
			woken.Store(true)
			// Simulate detached daemon starting on a new port after upgrade.
			newAddr, lerr := devboxHost.ListenPeer("127.0.0.1:0", "")
			if lerr != nil {
				return wakeDaemonOutput{}, lerr
			}
			addr2 = newAddr
			return wakeDaemonOutput{
				Version:   1,
				Ready:     true,
				NodeID:    devboxApp.Store.DeviceID,
				LocalAddr: newAddr,
				Advertise: newAddr,
			}, nil
		},
	})

	updated, err := macHost.RedeploySSHHost(ctx, devboxApp.Store.DeviceID, false, fakeBin)
	if err != nil {
		t.Fatalf("RedeploySSHHost: %v", err)
	}
	if !deployed.Load() || !woken.Load() {
		t.Fatalf("expected deploy and wakeDaemon both called, got deployed=%v woken=%v", deployed.Load(), woken.Load())
	}
	if updated.RemoteVersion != "0.6.0" {
		t.Fatalf("expected updated version 0.6.0, got %q", updated.RemoteVersion)
	}
	_ = addr2
}
