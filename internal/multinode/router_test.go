package multinode

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/lanclient"
	p "lever/internal/remoteproto"
)

func TestAccountsUpdateDirectAddr(t *testing.T) {
	a := Accounts{
		ClientState: p.ClientState{
			Direct:  true,
			LANAddr: "192.0.2.10:5000",
			Membership: p.Membership{
				Hub: p.Identity{ID: "host-a"},
			},
		},
		Peers: []p.ClientState{
			{
				Direct:  true,
				LANAddr: "192.0.2.20:5001",
				Membership: p.Membership{
					Hub: p.Identity{ID: "host-b"},
				},
			},
		},
	}

	if a.UpdateDirectAddr("host-a", "192.0.2.10:5000") {
		t.Fatal("unchanged primary address must return false")
	}
	if !a.UpdateDirectAddr("host-a", "198.51.100.10:5000") || a.LANAddr != "198.51.100.10:5000" {
		t.Fatalf("primary LANAddr not updated: %+v", a.ClientState)
	}
	if !a.UpdateDirectAddr("host-b", "198.51.100.20:5001") || a.Peers[0].LANAddr != "198.51.100.20:5001" {
		t.Fatalf("peer LANAddr not updated: %+v", a.Peers[0])
	}
	if a.UpdateDirectAddr("missing", "203.0.113.30:5002") {
		t.Fatal("unknown host must return false")
	}
}

func TestMobileDirectoryRefreshRecoversFromStaleSavedAddr(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()

	// Start blackhole listener as stale LANAddr from previous Wi-Fi.
	staleListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer staleListener.Close()
	go func() {
		for {
			c, err := staleListener.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()

	// Start real TLS 1.3 Host on new LAN address.
	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, _ := x509.CreateCertificate(rand.Reader, &leaf, &leaf, hostPub, hostPriv)
	tlsListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			SpaceID:  hostID,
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
				Features:              []string{p.FeaturePeer},
				AccessLevel:           p.AccessWorkspace,
				Online:                true,
			},
		})
	})}
	go srv.Serve(tls.NewListener(tlsListener, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer srv.Close()

	hostIdent := p.Identity{ID: hostID, PublicKey: hostPub}
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       hostIdent,
		Policy:     1,
		Expires:    time.Now().Unix() - 1,
	}, hostPriv)
	accounts := Accounts{
		ClientState: p.ClientState{
			Direct:      true,
			LANAddr:     staleListener.Addr().String(),
			DirectGrant: grant,
			Key:         ctrlPriv,
			Membership: p.Membership{
				Hub:      hostIdent,
				SpaceID:  hostID,
				UserID:   "local",
				DeviceID: ctrlID,
				Role:     p.Controller,
			},
		},
	}
	lan := &lanclient.Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return []string{tlsListener.Addr().String()}, nil
		},
	}
	var dir MobileDirectory
	devices := dir.Refresh(t.Context(), accounts, lan, nil)
	if len(devices) != 1 || !devices[0].Online || devices[0].Name != "MacBook" {
		t.Fatalf("expected direct peer online via discovered addr, got %+v", devices)
	}
	if dir.HasOfflineDirect() {
		t.Fatal("expected HasOfflineDirect() == false when peer is online")
	}
	if dir.HasOfflineNode() {
		t.Fatal("expected HasOfflineNode() == false when peer is online")
	}
}

func TestHasOfflineNodeAndEncodePeerAttachmentUpload(t *testing.T) {
	var dir MobileDirectory
	hubNode := New(Target{
		Info: p.Device{
			Identity: p.Identity{ID: "hub-node"},
			Role:     p.Workstation,
			Online:   false,
		},
		Hub: &p.ClientState{Origin: "https://hub.example"},
	}, &lanclient.Client{})
	dir.nodes = map[string]*Node{"hub-node": hubNode}

	if dir.HasOfflineDirect() {
		t.Fatal("Hub-only node must not report HasOfflineDirect() == true")
	}
	if !dir.HasOfflineNode() {
		t.Fatal("offline Hub node must report HasOfflineNode() == true")
	}

	if !isPeerAttachmentUploadRoute(http.MethodPost, "chats/c1/attachments") ||
		!isPeerAttachmentUploadRoute(http.MethodPost, "agents/a1/attachments") ||
		isPeerAttachmentUploadRoute(http.MethodGet, "chats/c1/attachments") ||
		isPeerAttachmentUploadRoute(http.MethodPost, "chats/c1/messages") {
		t.Fatal("unexpected isPeerAttachmentUploadRoute match result")
	}

	rawImg := []byte("hello-image-bytes")
	body, _ := json.Marshal(map[string]string{
		"name": `..\..\weird/dir/photo.jpg`,
		"data": base64.StdEncoding.EncodeToString(rawImg),
	})
	mp, headers, err := encodePeerAttachmentUpload(string(body))
	if err != nil {
		t.Fatal(err)
	}
	mediaType, params, err := mime.ParseMediaType(headers.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" {
		t.Fatalf("unexpected content-type: %q (%v)", headers.Get("Content-Type"), err)
	}
	mr := multipart.NewReader(bytes.NewReader(mp), params["boundary"])
	part, err := mr.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(part)
	if part.FormName() != "file" || part.FileName() != "photo.jpg" || !bytes.Equal(got, rawImg) {
		t.Fatalf("unexpected multipart upload: form=%q file=%q data=%q", part.FormName(), part.FileName(), got)
	}
	if _, _, err := encodePeerAttachmentUpload(`{"name":"a.png","data":"***not-base64***"}`); err == nil {
		t.Fatal("expected error for invalid base64 payload")
	}
}

func makeHubProbeTarget(t *testing.T, hostID string, hostPub ed25519.PublicKey, hubOrigin string, dualLAN *p.ClientState) Target {
	t.Helper()
	_, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	hubPub, _, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	spaceID := "space-probe"
	hubState := p.ClientState{
		Origin: hubOrigin,
		Key:    ctrlPriv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: "hub-1", PublicKey: hubPub},
			SpaceID:  spaceID,
			UserID:   "user-1",
			DeviceID: ctrlID,
			Role:     p.Controller,
			Token:    "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
		},
	}
	return Target{
		Info: p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			SpaceID:  spaceID,
			Name:     "Studio Mac",
			Platform: "darwin",
			Role:     p.Workstation,
			Online:   true,
			Node: &p.NodeDescriptor{
				NodeID:                hostID,
				PublicKey:             hostPub,
				Name:                  "Studio Mac",
				Platform:              "darwin",
				ProtocolVersion:       p.Version,
				MinCompatibleProtocol: p.Version,
				Features:              []string{p.FeaturePeer, p.FeatureHealth},
				AccessLevel:           p.AccessWorkspace,
				Online:                true,
			},
		},
		Hub: &hubState,
		LAN: dualLAN,
	}
}

func TestNodeProbeFastHubFailoverWhenLANStalls(t *testing.T) {
	hostID := p.NewID()
	hostPub, _, _ := ed25519.GenerateKey(rand.Reader)

	var healthCalls atomic.Int32
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/spaces/space-probe/nodes/"+hostID+"/health" {
			healthCalls.Add(1)
			_, _ = w.Write([]byte("true"))
			return
		}
		http.NotFound(w, r)
	}))
	defer hubSrv.Close()

	var lanCanceled atomic.Bool
	lan := &lanclient.Client{
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			<-ctx.Done()
			lanCanceled.Store(true)
			return nil, ctx.Err()
		},
	}
	n := New(makeHubProbeTarget(t, hostID, hostPub, hubSrv.URL, nil), lan)
	n.hubLANFastBudget = 120 * time.Millisecond

	start := time.Now()
	n.Probe(t.Context())
	elapsed := time.Since(start)

	st := n.Status()
	if !st.Online || st.Route != "hub" {
		t.Fatalf("expected online hub route, got %+v", st)
	}
	if healthCalls.Load() != 1 {
		t.Fatalf("expected 1 Hub /health call, got %d", healthCalls.Load())
	}
	if elapsed > 450*time.Millisecond {
		t.Fatalf("expected fast Hub failover (<450ms), took %v", elapsed)
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for !lanCanceled.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !lanCanceled.Load() {
		t.Fatal("expected stalling LAN probe to be canceled once fast budget expired")
	}
}

func TestNodeProbeLANWinsFastAndCancelsSlowHubHealth(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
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
	tlsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lanSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			SpaceID:  hostID,
			Name:     "Studio Mac",
			Platform: "darwin",
			Role:     p.Workstation,
			Online:   true,
			Node: &p.NodeDescriptor{
				NodeID:                hostID,
				PublicKey:             hostPub,
				Name:                  "Studio Mac",
				Platform:              "darwin",
				ProtocolVersion:       p.Version,
				MinCompatibleProtocol: p.Version,
				Features:              []string{p.FeaturePeer},
				AccessLevel:           p.AccessWorkspace,
				Online:                true,
			},
		})
	})}
	go lanSrv.Serve(tls.NewListener(tlsLn, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer lanSrv.Close()

	var hubCanceled atomic.Bool
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			hubCanceled.Store(true)
		case <-time.After(600 * time.Millisecond):
			_, _ = w.Write([]byte("true"))
		}
	}))
	defer hubSrv.Close()

	hostIdent := p.Identity{ID: hostID, PublicKey: hostPub}
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       hostIdent,
		Policy:     1,
		Expires:    time.Now().Unix() - 1,
	}, hostPriv)
	dualLAN := p.ClientState{
		Direct:      true,
		LANAddr:     tlsLn.Addr().String(),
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

	lan := &lanclient.Client{
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	n := New(makeHubProbeTarget(t, hostID, hostPub, hubSrv.URL, &dualLAN), lan)
	n.hubLANFastBudget = 200 * time.Millisecond

	start := time.Now()
	n.Probe(t.Context())
	elapsed := time.Since(start)

	st := n.Status()
	if !st.Online || st.Route != "lan" {
		t.Fatalf("expected online lan route, got %+v", st)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("expected LAN to win immediately without waiting on slow Hub /health, took %v", elapsed)
	}
	deadline := time.Now().Add(250 * time.Millisecond)
	for !hubCanceled.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !hubCanceled.Load() {
		t.Fatal("expected slow Hub /health to be canceled after LAN won")
	}
}

func TestNodeProbeHubOnlineSkipsRelayFallbackOnDualPairedHost(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/spaces/space-probe/nodes/"+hostID+"/health" {
			_, _ = w.Write([]byte("true"))
			return
		}
		http.NotFound(w, r)
	}))
	defer hubSrv.Close()

	hostIdent := p.Identity{ID: hostID, PublicKey: hostPub}
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       hostIdent,
		Policy:     1,
		Expires:    time.Now().Unix() - 1,
	}, hostPriv)
	dualLAN := p.ClientState{
		Direct:      true,
		LANAddr:     "192.0.2.99:4779",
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

	var relayDialed atomic.Int32
	lan := &lanclient.Client{
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		CanDialRelay: func(string) bool { return true },
		DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
			relayDialed.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	n := New(makeHubProbeTarget(t, hostID, hostPub, hubSrv.URL, &dualLAN), lan)
	n.hubLANFastBudget = 100 * time.Millisecond

	n.Probe(t.Context())
	st := n.Status()
	if !st.Online || st.Route != "hub" {
		t.Fatalf("expected hub route, got %+v", st)
	}
	if relayDialed.Load() != 0 {
		t.Fatalf("expected Blind Relay to be skipped when Hub is online, got %d calls", relayDialed.Load())
	}
}

func TestNodeProbeHubFailureAllowsLANRescueBeyondFastBudget(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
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
	tlsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lanSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			SpaceID:  hostID,
			Name:     "Studio Mac",
			Platform: "darwin",
			Role:     p.Workstation,
			Online:   true,
			Node: &p.NodeDescriptor{
				NodeID:                hostID,
				PublicKey:             hostPub,
				Name:                  "Studio Mac",
				Platform:              "darwin",
				ProtocolVersion:       p.Version,
				MinCompatibleProtocol: p.Version,
				Features:              []string{p.FeaturePeer},
				AccessLevel:           p.AccessWorkspace,
				Online:                true,
			},
		})
	})}
	go lanSrv.Serve(tls.NewListener(tlsLn, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer lanSrv.Close()

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	defer hubSrv.Close()

	hostIdent := p.Identity{ID: hostID, PublicKey: hostPub}
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       hostIdent,
		Policy:     1,
		Expires:    time.Now().Unix() - 1,
	}, hostPriv)
	dualLAN := p.ClientState{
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

	lan := &lanclient.Client{
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(160 * time.Millisecond):
				return []string{tlsLn.Addr().String()}, nil
			}
		},
	}
	n := New(makeHubProbeTarget(t, hostID, hostPub, hubSrv.URL, &dualLAN), lan)
	n.hubLANFastBudget = 50 * time.Millisecond

	n.Probe(t.Context())
	st := n.Status()
	if !st.Online || st.Route != "lan" {
		t.Fatalf("expected LAN rescue when Hub /health fails, got %+v", st)
	}
}

func TestNodeProbeUpgradesInitialHubToLANImmediatelyAndHoldsDegradedCooldown(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hubPub, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	spaceID := "space-upgrade"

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
	var lanEnabled atomic.Bool
	lanSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !lanEnabled.Load() {
			http.Error(w, "lan off", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(p.Device{
			Identity: p.Identity{ID: hostID, PublicKey: hostPub},
			SpaceID:  spaceID,
			Name:     "Windows PC",
			Platform: "windows",
			Role:     p.Workstation,
			Online:   true,
			Node: &p.NodeDescriptor{
				NodeID:                hostID,
				PublicKey:             hostPub,
				Name:                  "Windows PC",
				Platform:              "windows",
				ProtocolVersion:       p.Version,
				MinCompatibleProtocol: p.Version,
				Features:              []string{p.FeaturePeer, p.FeatureHealth},
				AccessLevel:           p.AccessWorkspace,
				Online:                true,
			},
		})
	})}
	go lanSrv.Serve(tls.NewListener(tlsLn, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer lanSrv.Close()

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/spaces/"+spaceID+"/nodes/"+hostID+"/health" {
			_, _ = w.Write([]byte("true"))
			return
		}
		http.NotFound(w, r)
	}))
	defer hubSrv.Close()

	hubState := p.ClientState{
		Origin: hubSrv.URL,
		Key:    ctrlPriv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: "hub-upgrade", PublicKey: hubPub},
			SpaceID:  spaceID,
			UserID:   "u1",
			DeviceID: ctrlID,
			Role:     p.Controller,
			Token:    "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
		},
	}
	grant := p.IssueGrant(p.Grant{
		HubID:      hubState.Membership.Hub.ID,
		SpaceID:    spaceID,
		UserID:     "u1",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     1,
		Expires:    time.Now().Add(4 * time.Minute).Unix(),
	}, hubPriv)

	lan := &lanclient.Client{
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return []string{tlsLn.Addr().String()}, nil
		},
	}
	lan.RememberHost(hubState, hostID, grant)
	lan.RememberHostAddrs(hubState, hostID, []string{tlsLn.Addr().String()})

	accounts := Accounts{ClientState: hubState}
	dev := p.Device{
		Identity: p.Identity{ID: hostID, PublicKey: hostPub},
		SpaceID:  spaceID,
		Name:     "Windows PC",
		Platform: "windows",
		Role:     p.Workstation,
		Online:   true,
		Node: &p.NodeDescriptor{
			NodeID:                hostID,
			PublicKey:             hostPub,
			Name:                  "Windows PC",
			Platform:              "windows",
			ProtocolVersion:       p.Version,
			MinCompatibleProtocol: p.Version,
			Features:              []string{p.FeaturePeer, p.FeatureHealth},
			AccessLevel:           p.AccessWorkspace,
			Online:                true,
		},
	}

	var dir MobileDirectory
	// 1. Initial probe with LAN disabled lands cleanly on Hub.
	devs := dir.Refresh(t.Context(), accounts, lan, []p.Device{dev})
	if len(devs) != 1 || devs[0].Route != "hub" || devs[0].RTT <= 0 {
		t.Fatalf("expected initial hub route with RTT, got %+v", devs)
	}

	// 2. Host enables LAN: because LAN never degraded, the very first refresh upgrades to LAN immediately.
	lanEnabled.Store(true)
	devs = dir.Refresh(t.Context(), accounts, lan, []p.Device{dev})
	if len(devs) != 1 || devs[0].Route != "lan" || devs[0].RTT <= 0 {
		t.Fatalf("expected immediate 1-probe upgrade from initial hub to lan, got %+v", devs)
	}

	// 3. Active LAN drops -> falls back to Hub and marks lanDegraded=true.
	lanEnabled.Store(false)
	devs = dir.Refresh(t.Context(), accounts, lan, []p.Device{dev})
	if len(devs) != 1 || devs[0].Route != "hub" {
		t.Fatalf("expected fallback to hub after LAN drop, got %+v", devs)
	}

	// 4. LAN immediately recovers within cooldown -> hysteresis holds Hub to prevent flapping.
	lanEnabled.Store(true)
	devs = dir.Refresh(t.Context(), accounts, lan, []p.Device{dev})
	if len(devs) != 1 || devs[0].Route != "hub" {
		t.Fatalf("expected degraded cooldown to hold hub briefly, got %+v", devs)
	}

	// 5. Explicit network change / manual sync resets hysteresis -> upgrades to LAN immediately.
	dir.ResetRouteHysteresis()
	devs = dir.Refresh(t.Context(), accounts, lan, []p.Device{dev})
	if len(devs) != 1 || devs[0].Route != "lan" {
		t.Fatalf("expected immediate upgrade to lan after ResetRouteHysteresis, got %+v", devs)
	}
}

func TestNodeProbeHubTransientTimeoutHoldsRouteUntilThreshold(t *testing.T) {
	hostID := p.NewID()
	hostPub, _, _ := ed25519.GenerateKey(rand.Reader)

	var mode atomic.Int32 // 0=ok, 1=stall(timeout), 2=http503
	var calls atomic.Int32
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/spaces/space-probe/nodes/"+hostID+"/health" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		switch mode.Load() {
		case 0:
			_, _ = w.Write([]byte("true"))
		case 1:
			<-r.Context().Done()
		case 2:
			http.Error(w, "target device is offline", http.StatusServiceUnavailable)
		}
	}))
	defer hubSrv.Close()

	lan := &lanclient.Client{}
	lan.SetLANAvailable(false)
	n := New(makeHubProbeTarget(t, hostID, hostPub, hubSrv.URL, nil), lan)
	n.hubHealthTimeout = 80 * time.Millisecond
	n.hubFailThreshold = 2

	// 1. Establish healthy Hub route.
	n.Probe(t.Context())
	if st := n.Status(); !st.Online || st.Route != "hub" {
		t.Fatalf("expected initial online hub route, got %+v", st)
	}

	// Force next probe to run /health.
	n.mu.Lock()
	n.lastPing = time.Now().Add(-time.Minute)
	n.mu.Unlock()

	// 2. Single transient /health timeout must hold the established Hub route.
	mode.Store(1)
	n.Probe(t.Context())
	if st := n.Status(); !st.Online || st.Route != "hub" {
		t.Fatalf("expected hub route to stay active after 1 transient timeout, got %+v", st)
	}

	// 3. Because lastPing was not refreshed, next probe re-checks /health and recovers cleanly.
	mode.Store(0)
	beforeRecoverCalls := calls.Load()
	n.Probe(t.Context())
	if calls.Load() <= beforeRecoverCalls {
		t.Fatal("expected probe after held transient timeout to re-check /health")
	}
	if st := n.Status(); !st.Online || st.Route != "hub" {
		t.Fatalf("expected recovered hub route, got %+v", st)
	}

	// 4. Two consecutive transient timeouts drop the route.
	n.mu.Lock()
	n.lastPing = time.Now().Add(-time.Minute)
	n.mu.Unlock()
	mode.Store(1)
	n.Probe(t.Context())
	if st := n.Status(); st.Route != "hub" {
		t.Fatalf("expected 1st consecutive timeout to hold hub route, got %+v", st)
	}
	n.Probe(t.Context())
	if st := n.Status(); st.Route != "" {
		t.Fatalf("expected 2nd consecutive timeout to clear hub route, got %+v", st)
	}

	// 5. Re-establish Hub route, then verify definitive HTTP 503 drops immediately on 1st failure.
	mode.Store(0)
	n.Probe(t.Context())
	if st := n.Status(); !st.Online || st.Route != "hub" {
		t.Fatalf("expected re-established hub route, got %+v", st)
	}
	n.mu.Lock()
	n.lastPing = time.Now().Add(-time.Minute)
	n.mu.Unlock()
	mode.Store(2)
	n.Probe(t.Context())
	if st := n.Status(); st.Route != "" {
		t.Fatalf("expected definitive HTTP 503 to clear hub route immediately, got %+v", st)
	}
}
