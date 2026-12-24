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
	"errors"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"sync"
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
	devices := dir.Refresh(t.Context(), accounts, lan)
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
	directNode := New(Target{
		Info: p.Device{
			Identity: p.Identity{ID: "direct-node"},
			Role:     p.Workstation,
			Online:   false,
		},
		LAN: &p.ClientState{Direct: true, DirectGrant: "grant-1"},
	}, &lanclient.Client{})
	dir.nodes = map[string]*Node{"direct-node": directNode}

	if !dir.HasOfflineDirect() {
		t.Fatal("offline direct node must report HasOfflineDirect() == true")
	}
	if !dir.HasOfflineNode() {
		t.Fatal("offline direct node must report HasOfflineNode() == true")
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

func TestNodeOpenReprobesOfflineRouteViaLANCoalesced(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()

	var hostProbes atomic.Int32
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
	lanSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/host" {
			hostProbes.Add(1)
			time.Sleep(40 * time.Millisecond)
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
			return
		}
		if r.URL.Path == "/peer/v1/overview" {
			_, _ = io.WriteString(w, `{"ok":true}`)
			return
		}
		http.NotFound(w, r)
	})}
	go lanSrv.Serve(tls.NewListener(tlsLn, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer lanSrv.Close()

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
	directState := p.ClientState{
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
		DiscoverAddrs: func(_ context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns blocked")
		},
	}
	n := New(Target{
		Info: p.Device{Identity: hostIdent, SpaceID: hostID, Role: p.Workstation},
		LAN:  &directState,
	}, lan)
	var routeChangedCalls atomic.Int32
	n.onRouteChanged = func() { routeChangedCalls.Add(1) }

	// Status starts with Route == "". 4 concurrent Open() calls must coalesce into
	// 1 on-demand probe and all succeed over LAN instead of returning HTTP 503.
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := n.Open(t.Context(), http.MethodGet, "/overview", nil, nil)
			if err != nil {
				errs[idx] = err
				return
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if string(body) != `{"ok":true}` {
				errs[idx] = errors.New("unexpected body: " + string(body))
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Open[%d] failed: %v", i, err)
		}
	}
	if hostProbes.Load() != 1 {
		t.Fatalf("expected 1 coalesced /host probe, got %d", hostProbes.Load())
	}
	if st := n.Status(); !st.Online || st.Route != "lan" {
		t.Fatalf("expected recovered lan route, got %+v", st)
	}
	if routeChangedCalls.Load() == 0 {
		t.Fatal("expected onRouteChanged callback after on-demand route recovery")
	}

	// Verify MobileDirectory.Request routes both /api/nodes/<host2>/... and
	// /api/spaces/<host2>/nodes/<host2>/... even when primary space differs.
	var dir MobileDirectory
	dir.nodes = map[string]*Node{hostID: n}
	for _, reqPath := range []string{
		"/api/nodes/" + hostID + "/overview",
		"/api/spaces/" + hostID + "/nodes/" + hostID + "/overview",
	} {
		raw, _, matched, err := dir.Request(t.Context(), "/api/spaces/other-primary", http.MethodGet, reqPath, "")
		if !matched || err != nil || string(raw) != `{"ok":true}` {
			t.Fatalf("Request(%s) = (raw=%q matched=%v err=%v)", reqPath, string(raw), matched, err)
		}
	}
}

func TestRelayProbeGraceAndRevocation(t *testing.T) {
	host := p.NewID()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ctrl, _, _ := ed25519.GenerateKey(rand.Reader)
	id := p.Identity{ID: host, PublicKey: pub}
	controller := p.Identity{ID: p.NewID(), PublicKey: ctrl}
	st := p.ClientState{
		Direct: true, LANAddr: p.RelayAddrPrefix + host,
		Membership:  p.Membership{Hub: id, SpaceID: host, DeviceID: controller.ID},
		DirectGrant: p.IssueGrant(p.Grant{HubID: host, SpaceID: host, UserID: "local", Controller: controller, Host: id, Policy: 1, Expires: time.Now().Add(time.Hour).Unix()}, priv),
	}
	lan := &lanclient.Client{DialCustom: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("unexpected dial") }}
	lan.SetLANAvailable(false)
	if _, err := lan.DirectRealtimeTarget(t.Context(), st, host); err != nil {
		t.Fatal(err)
	}
	target := Target{Info: p.Device{Identity: id}, LAN: &st}
	n := New(target, lan)
	online := p.Device{Identity: id, Node: &p.NodeDescriptor{NodeID: host, PublicKey: pub, ProtocolVersion: p.Version, MinCompatibleProtocol: p.Version, Features: []string{p.FeaturePeer}}}
	success := func() { n.recordProbe(target, online, nil, time.Second) }
	timeout := func() { n.recordProbe(target, p.Device{}, context.DeadlineExceeded, 10*time.Second) }
	success()
	timeout()
	if s := n.Status(); s.Route != "relay" || !s.Online {
		t.Fatalf("first timeout lost route: %+v", s)
	}
	timeout()
	if n.Status().Route != "" {
		t.Fatal("consecutive timeouts kept route")
	}
	success()
	n.lastSeen = time.Now().Add(-time.Minute)
	timeout()
	if n.Status().Route != "" {
		t.Fatal("stale route survived timeout")
	}
	online.Node.RequireApproval = true
	success()
	timeout()
	if n.Status().Route != "" {
		t.Fatal("approval-gated route survived timeout")
	}
	online.Node.RequireApproval = false
	success()
	n.recordProbe(target, p.Device{}, &p.HTTPError{Status: 403, Revoked: true}, time.Second)
	if s := n.Status(); !s.Denied || !s.Revoked || s.Route != "" || s.Online {
		t.Fatalf("revocation ignored: %+v", s)
	}
}

func TestProbeFailureClearsCanControl(t *testing.T) {
	host := p.NewID()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ctrl, _, _ := ed25519.GenerateKey(rand.Reader)
	id := p.Identity{ID: host, PublicKey: pub}
	controller := p.Identity{ID: p.NewID(), PublicKey: ctrl}
	st := p.ClientState{
		Direct: true, LANAddr: "127.0.0.1:4779",
		Membership:  p.Membership{Hub: id, SpaceID: host, DeviceID: controller.ID},
		DirectGrant: p.IssueGrant(p.Grant{HubID: host, SpaceID: host, UserID: "local", Controller: controller, Host: id, Policy: 1, Expires: time.Now().Add(time.Hour).Unix()}, priv),
	}
	lan := &lanclient.Client{}
	target := Target{Info: p.Device{Identity: id}, LAN: &st}
	n := New(target, lan)
	online := p.Device{
		Identity: id,
		Node: &p.NodeDescriptor{
			NodeID:                host,
			PublicKey:             pub,
			CanControl:            true,
			ProtocolVersion:       p.Version,
			MinCompatibleProtocol: p.Version,
			Features:              []string{p.FeaturePeer},
		},
	}
	n.recordProbe(target, online, nil, 10*time.Millisecond)
	if s := n.Status(); s.Route == "" || !s.CanControl {
		t.Fatalf("expected online CanControl=true, got %+v", s)
	}
	n.recordProbe(target, p.Device{}, errors.New("dial tcp: connection refused"), 10*time.Millisecond)
	if s := n.Status(); s.Route != "" || s.CanControl {
		t.Fatalf("expected CanControl=false when Route is cleared after probe failure, got %+v", s)
	}
}

func TestMobileRequestJSONRetriesOnMismatched304OrRotatedGrant(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
	hostIdent := p.Identity{ID: hostID, PublicKey: hostPub}

	makeGrant := func(policy int64) string {
		return p.IssueGrant(p.Grant{
			HubID:      hostID,
			SpaceID:    hostID,
			UserID:     "local",
			Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
			Host:       hostIdent,
			Policy:     policy,
			Expires:    time.Now().Add(time.Hour).Unix(),
		}, hostPriv)
	}

	var (
		mode     atomic.Int32 // 0=normal 200, 1=mismatched 304 on If-None-Match, 2=rotate grant then 304
		nRef     *Node
		grant2   = makeGrant(2)
		stBase   p.ClientState
		requests atomic.Int32
	)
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
				Identity: hostIdent,
				Node: &p.NodeDescriptor{
					NodeID: hostID, PublicKey: hostPub, ProtocolVersion: p.Version,
					MinCompatibleProtocol: p.Version, Features: []string{p.FeaturePeer}, Online: true,
				},
			})
			return
		}
		if r.URL.Path == "/peer/v1/overview" {
			requests.Add(1)
			inm := r.Header.Get("If-None-Match")
			switch mode.Load() {
			case 1:
				if inm != "" {
					w.Header().Set("ETag", `W/"wrong-tag"`)
					w.WriteHeader(http.StatusNotModified)
					return
				}
				w.Header().Set("ETag", `W/"fresh-1"`)
				_, _ = w.Write([]byte(`{"v":1}`))
				return
			case 2:
				if inm != "" {
					rotated := stBase
					rotated.DirectGrant = grant2
					nRef.Update(Target{Info: p.Device{Identity: hostIdent}, LAN: &rotated})
					w.Header().Set("ETag", inm)
					w.WriteHeader(http.StatusNotModified)
					return
				}
				w.Header().Set("ETag", `W/"fresh-2"`)
				_, _ = w.Write([]byte(`{"v":2}`))
				return
			default:
				w.Header().Set("ETag", `W/"tag-0"`)
				_, _ = w.Write([]byte(`{"v":0}`))
				return
			}
		}
		http.NotFound(w, r)
	})}
	go srv.Serve(tls.NewListener(ln, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer srv.Close()

	stBase = p.ClientState{
		Direct: true, LANAddr: p.RelayAddrPrefix + hostID, Key: ctrlPriv,
		DirectGrant: makeGrant(1),
		Membership:  p.Membership{Hub: hostIdent, SpaceID: hostID, UserID: "local", DeviceID: ctrlID, Role: p.Controller},
	}
	lan := &lanclient.Client{
		DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
		},
	}
	lan.SetLANAvailable(false)

	var dir MobileDirectory
	dir.Refresh(t.Context(), Accounts{ClientState: stBase}, lan)
	nRef = dir.node(hostID)

	// Seed snapshot cache with tag-0.
	raw, _, _, err := dir.Request(t.Context(), "", http.MethodGet, "/api/nodes/"+hostID+"/overview", "")
	if err != nil || string(raw) != `{"v":0}` {
		t.Fatalf("seed overview: raw=%s err=%v", raw, err)
	}

	// Case 1: 304 with mismatched ETag retries once without If-None-Match and succeeds with {"v":1}.
	requests.Store(0)
	mode.Store(1)
	raw, _, _, err = dir.Request(t.Context(), "", http.MethodGet, "/api/nodes/"+hostID+"/overview", "")
	if err != nil || string(raw) != `{"v":1}` || requests.Load() != 2 {
		t.Fatalf("mismatched 304 retry: raw=%s err=%v requests=%d", raw, err, requests.Load())
	}

	// Case 2: 304 after DirectGrant rotated retries once without If-None-Match and succeeds with {"v":2}.
	requests.Store(0)
	mode.Store(2)
	raw, _, _, err = dir.Request(t.Context(), "", http.MethodGet, "/api/nodes/"+hostID+"/overview", "")
	if err != nil || string(raw) != `{"v":2}` || requests.Load() != 2 {
		t.Fatalf("rotated grant 304 retry: raw=%s err=%v requests=%d", raw, err, requests.Load())
	}
}

func TestRecordProbeFeedsLANHintsAndUpgradesOffRelay(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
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
	liveLANAddr := ln.Addr().String()
	var relayDials atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/host" {
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: hostIdent,
				Node: &p.NodeDescriptor{
					NodeID:                hostID,
					PublicKey:             hostPub,
					ProtocolVersion:       p.Version,
					MinCompatibleProtocol: p.Version,
					Features:              []string{p.FeaturePeer},
					LANAddrs:              []string{liveLANAddr},
					Online:                true,
				},
			})
			return
		}
		http.NotFound(w, r)
	})}
	go srv.Serve(tls.NewListener(ln, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer srv.Close()

	// Start with no saved LAN address and mDNS disabled (empty discovery), forcing
	// initial connection over Relay. The Relay /host response advertises liveLANAddr.
	st := p.ClientState{
		Direct:      true,
		LANAddr:     "",
		Key:         ctrlPriv,
		DirectGrant: grant,
		Membership:  p.Membership{Hub: hostIdent, SpaceID: hostID, UserID: "local", DeviceID: ctrlID, Role: p.Controller},
	}
	lan := &lanclient.Client{
		LANFastFallbackTimeout:  80 * time.Millisecond,
		RelayLANReprobeInterval: time.Hour, // Must NOT rely on timer expiry; hint update resets it immediately.
		DiscoverAddrs: func(ctx context.Context, _ string) ([]string, error) {
			return nil, errors.New("mdns blocked")
		},
		CanDialRelay: func(string) bool { return true },
		DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
			relayDials.Add(1)
			return (&net.Dialer{}).DialContext(ctx, "tcp", liveLANAddr)
		},
	}

	node := New(Target{Info: p.Device{Identity: hostIdent}, LAN: &st}, lan)
	node.Probe(t.Context())
	if s := node.Status(); s.Route != "relay" {
		t.Fatalf("expected initial route=relay when mDNS is blocked, got %+v", s)
	}
	if !node.ConsumeHintUpgrade() {
		t.Fatal("expected ConsumeHintUpgrade=true after learning fresh LANAddrs over Relay")
	}

	// Second probe immediately upgrades to direct LAN using remembered LANAddrs (zero new relay dials).
	beforeRelayDials := relayDials.Load()
	node.Probe(t.Context())
	if s := node.Status(); s.Route != "lan" {
		t.Fatalf("expected immediate upgrade to route=lan via remembered LANAddrs, got %+v", s)
	}
	if relayDials.Load() != beforeRelayDials {
		t.Fatalf("expected no additional relay dial after LAN upgrade, before=%d after=%d", beforeRelayDials, relayDials.Load())
	}
	if node.ConsumeHintUpgrade() {
		t.Fatal("expected ConsumeHintUpgrade=false once hints are unchanged")
	}
}

func TestMobileDirectoryRevalidatesETagOnLANAndWorksSnapshots(t *testing.T) {
	hostID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlID := p.NewID()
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
	var got304 atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/host":
			_ = json.NewEncoder(w).Encode(p.Device{
				Identity: hostIdent,
				Node: &p.NodeDescriptor{
					NodeID: hostID, PublicKey: hostPub, ProtocolVersion: p.Version,
					MinCompatibleProtocol: p.Version, Features: []string{p.FeaturePeer, p.FeatureWorks}, Online: true,
				},
			})
		case "/peer/v1/tasks/snapshot":
			if r.Header.Get(p.HeaderRevalidate) != "1" {
				t.Errorf("expected %s=1 on LAN route", p.HeaderRevalidate)
			}
			const tag = `W/"works-v1"`
			w.Header().Set("ETag", tag)
			if r.Header.Get("If-None-Match") == tag {
				got304.Add(1)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"t1"}]}`))
		default:
			http.NotFound(w, r)
		}
	})}
	go srv.Serve(tls.NewListener(ln, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	defer srv.Close()

	st := p.ClientState{
		Direct: true, LANAddr: ln.Addr().String(), Key: ctrlPriv,
		DirectGrant: grant,
		Membership:  p.Membership{Hub: hostIdent, SpaceID: hostID, UserID: "local", DeviceID: ctrlID, Role: p.Controller},
	}
	lan := &lanclient.Client{}
	var dir MobileDirectory
	dir.Refresh(t.Context(), Accounts{ClientState: st}, lan)
	if n := dir.node(hostID); n == nil || n.Status().Route != "lan" {
		t.Fatalf("expected direct LAN route, got %+v", n)
	}

	raw1, _, _, err := dir.Request(t.Context(), "", http.MethodGet, "/api/nodes/"+hostID+"/tasks/snapshot", "")
	if err != nil || string(raw1) != `{"items":[{"id":"t1"}]}` {
		t.Fatalf("first works snapshot failed: raw=%s err=%v", raw1, err)
	}
	raw2, _, _, err := dir.Request(t.Context(), "", http.MethodGet, "/api/nodes/"+hostID+"/tasks/snapshot", "")
	if err != nil || string(raw2) != `{"items":[{"id":"t1"}]}` || got304.Load() != 1 {
		t.Fatalf("expected 304 revalidation on LAN works snapshot, raw=%s err=%v got304=%d", raw2, err, got304.Load())
	}
}
