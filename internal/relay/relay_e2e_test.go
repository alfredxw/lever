package relay_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

// makeSelfSignedLeaf creates an ephemeral ECDSA leaf cert used to prove genuine
// end-to-end mTLS inside the Relay's blind stream (Relay never sees these keys).
func makeSelfSignedLeaf(t *testing.T, cn string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:     []string{cn},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tpl, &tpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, pool
}

func TestCloudEndToEndBlindMTLS_WSAndQUIC(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Mock lever-cloud Control Plane (JWKS + key rotation + /v1/relay/usage).
	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	pub2, priv2, _ := ed25519.GenerateKey(rand.Reader)

	var mu sync.Mutex
	activeKid := "k1"
	activePub := pub1
	var failNextUsage atomic.Bool
	var reportedIn, reportedOut int64
	var lastHealthy bool
	var lastRelayID string

	var cpServer *httptest.Server
	cpServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/lever-control.json":
			mu.Lock()
			kid, pub := activeKid, activePub
			mu.Unlock()
			pubB64 := base64.RawURLEncoding.EncodeToString(pub)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":           cpServer.URL,
				"signingKeyId":     kid,
				"ed25519PublicKey": pubB64,
				"jwks": map[string]any{
					"keys": []map[string]any{{
						"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "kid": kid, "x": pubB64,
					}},
				},
			})
		case "/v1/relay/usage":
			if r.Header.Get("Authorization") != "Bearer internal-tok-1" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if failNextUsage.Swap(false) {
				http.Error(w, "temporary outage", http.StatusServiceUnavailable)
				return
			}
			var in struct {
				RelayNode *struct {
					ID      string `json:"id"`
					Healthy bool   `json:"healthy"`
				} `json:"relayNode"`
				Usage []struct {
					AccountID string `json:"accountId"`
					BytesIn   int64  `json:"bytesIn"`
					BytesOut  int64  `json:"bytesOut"`
				} `json:"usage"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			if in.RelayNode != nil {
				lastRelayID = in.RelayNode.ID
				lastHealthy = in.RelayNode.Healthy
			}
			for _, u := range in.Usage {
				reportedIn += u.BytesIn
				reportedOut += u.BytesOut
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpServer.Close()

	// 2. Start Cloud-mode Relay over HTTPS (self-signed SPKI-pinned) + UDP QUIC.
	getCert, tlsPin, err := relay.SelfSignedTLS(filepath.Join(t.TempDir(), "relay-tls.key"))
	if err != nil {
		t.Fatal(err)
	}
	rl, err := relay.New(relay.Config{
		Mode:               relay.ModeCloud,
		RelayID:            "tokyo-1",
		Region:             "asia-northeast1",
		PublicEndpoint:     "https://127.0.0.1",
		Tier:               "standard",
		ControlPlaneOrigin: cpServer.URL,
		InternalToken:      "internal-tok-1",
		ReportInterval:     time.Hour, // Driven explicitly in test
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		shutCtx, sc := context.WithTimeout(context.Background(), 3*time.Second)
		defer sc()
		rl.Shutdown(shutCtx)
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn := tls.NewListener(ln, &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: getCert,
		NextProtos:     []string{"http/1.1"},
	})
	httpSrv := &http.Server{Handler: rl.Handler()}
	go httpSrv.Serve(tlsLn)
	defer httpSrv.Close()
	relayBaseURL := "https://" + ln.Addr().String()

	// Bind UDP QUIC listener on an ephemeral loopback port.
	quicTLS := &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: getCert}
	udpConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	quicPort := udpConn.LocalAddr().(*net.UDPAddr).Port
	_ = udpConn.Close()
	go func() {
		_ = rl.ServeQUIC(ctx, fmt.Sprintf("127.0.0.1:%d", quicPort), quicTLS)
	}()
	// Wait briefly for QUIC listener to bind.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := p.PinnedClient(tlsPin).Get(relayBaseURL + "/relay/v1/health")
		if err == nil {
			var h struct{ QUICPort int }
			_ = json.NewDecoder(resp.Body).Decode(&h)
			resp.Body.Close()
			if h.QUICPort == quicPort {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}

	accountID := uuid.NewString()
	hostID := uuid.NewString()
	clientID := uuid.NewString()

	mint := func(priv ed25519.PrivateKey, kid, action, sub, tgt, rid string, maxBytes int64) string {
		t.Helper()
		now := time.Now().UTC()
		tok, err := relay.MintTicket(priv, kid, relay.TicketClaims{
			Issuer:       cpServer.URL,
			Subject:      sub,
			Action:       action,
			AccountID:    accountID,
			TargetHostID: tgt,
			RelayID:      rid,
			Protocol:     relay.ProtocolMTLS,
			Plan:         "pro",
			MaxBytes:     maxBytes,
			IssuedAt:     now.Unix(),
			ExpiresAt:    now.Add(5 * time.Minute).Unix(),
			JWTID:        uuid.NewString(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	// Host and Client hold their own private mTLS certs (unknown to Relay).
	hostCert, hostPool := makeSelfSignedLeaf(t, "lever-host.local")
	clientCert, clientPool := makeSelfSignedLeaf(t, "lever-client.local")

	serveHostEcho := func(hc *relay.HostConn) {
		go func() {
			for {
				inc, err := hc.AcceptStream()
				if err != nil {
					return
				}
				go func(inc relay.IncomingStream) {
					defer inc.Conn.Close()
					if inc.Preamble.Protocol != relay.ProtocolMTLS || inc.Preamble.ClientDeviceID != clientID {
						return
					}
					tlsSrv := tls.Server(inc.Conn, &tls.Config{
						MinVersion:   tls.VersionTLS13,
						Certificates: []tls.Certificate{hostCert},
						ClientAuth:   tls.RequireAndVerifyClientCert,
						ClientCAs:    clientPool,
					})
					if err := tlsSrv.Handshake(); err != nil {
						return
					}
					defer tlsSrv.Close()
					_, _ = io.Copy(tlsSrv, tlsSrv)
				}(inc)
			}
		}()
	}

	verifyBlindMTLS := func(rawConn net.Conn, msg string) {
		t.Helper()
		defer rawConn.Close()
		tlsCli := tls.Client(rawConn, &tls.Config{
			MinVersion:   tls.VersionTLS13,
			ServerName:   "lever-host.local",
			Certificates: []tls.Certificate{clientCert},
			RootCAs:      hostPool,
		})
		if err := tlsCli.Handshake(); err != nil {
			t.Fatalf("end-to-end mTLS handshake over blind relay failed: %v", err)
		}
		if _, err := tlsCli.Write([]byte(msg)); err != nil {
			t.Fatalf("write over E2EE stream: %v", err)
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(tlsCli, got); err != nil {
			t.Fatalf("read over E2EE stream: %v", err)
		}
		if string(got) != msg {
			t.Fatalf("echo mismatch: got %q want %q", got, msg)
		}
	}

	// 3. Exercise blind mTLS over WebSocket (QUICPort: 0).
	hostTok := mint(priv1, "k1", relay.ActionHost, hostID, "", "tokyo-1", 0)
	hcWS, err := relay.DialHost(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		Ticket:    hostTok,
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("DialHost WS: %v", err)
	}
	if hcWS.Transport != "ws" || hcWS.Hello.HostID != hostID {
		t.Fatalf("unexpected WS host hello: %+v", hcWS)
	}
	go hcWS.RunControlLoop(ctx, nil)
	serveHostEcho(hcWS)

	connTok1 := mint(priv1, "k1", relay.ActionConnect, clientID, hostID, "tokyo-1", 0)
	cWS, err := relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		Ticket:    connTok1,
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("DialConnect WS: %v", err)
	}
	verifyBlindMTLS(cWS, "hello-zero-knowledge-ws-payload")

	// 4. Single-use connect ticket replay must be rejected.
	if _, err := relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		Ticket:    connTok1,
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	}); err == nil {
		t.Fatal("expected replayed connect ticket to be rejected")
	}

	// 5. Wrong relayId ticket must be rejected.
	wrongRelayTok := mint(priv1, "k1", relay.ActionConnect, clientID, hostID, "us-west-1", 0)
	if _, err := relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		Ticket:    wrongRelayTok,
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	}); err == nil {
		t.Fatal("expected wrong relayId ticket to be rejected")
	}

	// 6. Rotate Control Plane key from k1 -> k2 and switch Host & Client to QUIC!
	mu.Lock()
	activeKid = "k2"
	activePub = pub2
	mu.Unlock()

	hostTok2 := mint(priv2, "k2", relay.ActionHost, hostID, "", "tokyo-1", 0)
	hcQUIC, err := relay.DialHost(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		QUICPort:  quicPort,
		Ticket:    hostTok2,
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("DialHost QUIC after JWKS rotation: %v", err)
	}
	if hcQUIC.Transport != "quic" {
		t.Fatalf("expected QUIC transport, got %q", hcQUIC.Transport)
	}
	revokedCh := make(chan relay.ControlFrame, 1)
	go hcQUIC.RunControlLoop(ctx, func(f relay.ControlFrame) {
		if f.Type == "revoke" {
			revokedCh <- f
		}
	})
	serveHostEcho(hcQUIC)

	connTok2 := mint(priv2, "k2", relay.ActionConnect, clientID, hostID, "tokyo-1", 0)
	cQUIC, err := relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		QUICPort:  quicPort,
		Ticket:    connTok2,
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("DialConnect QUIC: %v", err)
	}
	verifyBlindMTLS(cQUIC, "hello-zero-knowledge-quic-payload")

	// 7. MaxBytes quota enforcement cuts stream when budget is exceeded.
	tinyTok := mint(priv2, "k2", relay.ActionConnect, clientID, hostID, "tokyo-1", 64)
	cTiny, err := relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		Ticket:    tinyTok,
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("DialConnect tiny quota: %v", err)
	}
	_, _ = cTiny.Write(bytes.Repeat([]byte("A"), 512))
	_ = cTiny.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 512)
	if _, err := io.ReadFull(cTiny, buf); err == nil {
		t.Fatal("expected stream to terminate when MaxBytes quota exceeded")
	}
	_ = cTiny.Close()

	// 8. Forced disconnect immediately severs active client bridge and notifies host.
	longTok := mint(priv2, "k2", relay.ActionConnect, clientID, hostID, "tokyo-1", 0)
	cLong, err := relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		Ticket:    longTok,
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("DialConnect long bridge: %v", err)
	}
	defer cLong.Close()

	discReq, _ := http.NewRequest(http.MethodPost, relayBaseURL+"/relay/v1/internal/disconnect",
		strings.NewReader(fmt.Sprintf(`{"accountId":%q,"deviceId":%q,"reason":"device_revoked"}`, accountID, hostID)))
	discReq.Header.Set("Authorization", "Bearer internal-tok-1")
	discReq.Header.Set("Content-Type", "application/json")
	discResp, err := p.PinnedClient(tlsPin).Do(discReq)
	if err != nil || discResp.StatusCode != 200 {
		t.Fatalf("internal disconnect failed: err=%v resp=%v", err, discResp)
	}
	discResp.Body.Close()

	select {
	case f := <-revokedCh:
		if f.Reason != "device_revoked" {
			t.Fatalf("unexpected revoke reason: %+v", f)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("host did not receive revoke control frame on forced disconnect")
	}

	// 9. Usage reporting retries cleanly: transient 503 preserves byte deltas for next flush.
	failNextUsage.Store(true)
	if err := rl.ReportUsage(ctx, true); err == nil {
		t.Fatal("expected first ReportUsage to fail on simulated 503")
	}
	if err := rl.ReportUsage(ctx, true); err != nil {
		t.Fatalf("second ReportUsage should succeed: %v", err)
	}
	mu.Lock()
	gotIn, gotOut, gotID, gotHealthy := reportedIn, reportedOut, lastRelayID, lastHealthy
	mu.Unlock()
	if gotID != "tokyo-1" || !gotHealthy || gotIn == 0 || gotOut == 0 {
		t.Fatalf("unexpected usage report: id=%q healthy=%v in=%d out=%d", gotID, gotHealthy, gotIn, gotOut)
	}
}

func TestStandaloneModeAndEncryptedDropbox(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dir := t.TempDir()
	secret, created, err := relay.LoadOrCreateSecret(filepath.Join(dir, "relay.secret"))
	if err != nil || !created || len(secret) < 32 {
		t.Fatalf("LoadOrCreateSecret: created=%v err=%v", created, err)
	}
	secret2, created2, err := relay.LoadOrCreateSecret(filepath.Join(dir, "relay.secret"))
	if err != nil || created2 || secret2 != secret {
		t.Fatalf("LoadOrCreateSecret second call should reuse secret")
	}

	rl, err := relay.New(relay.Config{
		Mode:       relay.ModeStandalone,
		Secret:     secret,
		DropboxDir: filepath.Join(dir, "dropbox"),
		DropboxTTL: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = rl.Start(ctx)
	defer rl.Shutdown(context.Background())

	srv := httptest.NewServer(rl.Handler())
	defer srv.Close()

	hostID := "macbook-pro"
	phoneID := "iphone-16"

	// Wrong secret rejected.
	if _, err := relay.DialHost(ctx, relay.DialOptions{
		Endpoint: srv.URL,
		Ticket:   "wrong-secret",
		DeviceID: hostID,
	}); !errors.As(err, new(relay.AuthError)) {
		t.Fatalf("expected AuthError on wrong secret, got %v", err)
	}

	// Host connects to standalone relay.
	hc, err := relay.DialHost(ctx, relay.DialOptions{
		Endpoint: srv.URL,
		Ticket:   secret,
		DeviceID: hostID,
	})
	if err != nil {
		t.Fatalf("DialHost standalone: %v", err)
	}
	defer hc.Close()
	if !hc.Hello.DropboxEnabled {
		t.Fatal("expected DropboxEnabled=true in standalone hello")
	}

	notifyCh := make(chan relay.ControlFrame, 2)
	devicesCh := make(chan relay.ControlFrame, 2)
	go hc.RunControlLoop(ctx, func(f relay.ControlFrame) {
		if f.Type == "dropbox_notify" {
			notifyCh <- f
		}
		if f.Type == "devices_changed" {
			devicesCh <- f
		}
	})

	// Internal notify-devices pushes devices_changed control frame immediately to online hosts.
	notifyDevicesReq, _ := http.NewRequest(
		http.MethodPost,
		srv.URL+"/relay/v1/internal/notify-devices",
		bytes.NewBufferString(`{"accountId":"standalone","excludeDeviceId":"`+phoneID+`","reason":"device_registered"}`),
	)
	notifyDevicesReq.Header.Set("Authorization", "Bearer "+secret)
	notifyDevicesResp, err := http.DefaultClient.Do(notifyDevicesReq)
	if err != nil || notifyDevicesResp.StatusCode != http.StatusOK {
		t.Fatalf("notify-devices failed: err=%v resp=%v", err, notifyDevicesResp)
	}
	notifyDevicesResp.Body.Close()
	select {
	case f := <-devicesCh:
		if f.Reason != "device_registered" {
			t.Fatalf("expected reason=device_registered, got %+v", f)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("host did not receive devices_changed control frame")
	}

	// Standalone /relay/v1/hosts lists connected host.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/relay/v1/hosts", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("list hosts: err=%v resp=%v", err, resp)
	}
	var listRes struct {
		Hosts []struct{ HostID string } `json:"hosts"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	resp.Body.Close()
	if len(listRes.Hosts) != 1 || listRes.Hosts[0].HostID != hostID {
		t.Fatalf("unexpected standalone host list: %+v", listRes.Hosts)
	}

	// Client uploads opaque encrypted ciphertext to dropbox (raw binary).
	opaqueCiphertext := []byte("AES256GCM-OPAQUE-CIPHERTEXT-0123456789")
	putReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/relay/v1/dropbox/"+hostID, bytes.NewReader(opaqueCiphertext))
	putReq.Header.Set("Authorization", "Bearer "+secret)
	putReq.Header.Set("X-Lever-Device-ID", phoneID)
	putReq.Header.Set("X-Lever-Dropbox-Kind", "mailbox")
	putReq.Header.Set("Content-Type", "application/octet-stream")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusCreated {
		t.Fatalf("dropbox put failed: err=%v resp=%v", err, putResp)
	}
	var putOut struct {
		Item relay.DropboxItem `json:"item"`
	}
	_ = json.NewDecoder(putResp.Body).Decode(&putOut)
	putResp.Body.Close()
	if putOut.Item.ID == "" || putOut.Item.SenderDeviceID != phoneID || putOut.Item.Kind != "mailbox" {
		t.Fatalf("unexpected dropbox put response: %+v", putOut.Item)
	}

	// Online host receives instant dropbox_notify control frame.
	select {
	case f := <-notifyCh:
		if f.PendingDropbox != 1 {
			t.Fatalf("expected PendingDropbox=1, got %+v", f)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("host did not receive dropbox_notify frame")
	}

	// Host lists, downloads exact opaque ciphertext, and deletes item.
	getListReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/relay/v1/dropbox", nil)
	getListReq.Header.Set("Authorization", "Bearer "+secret)
	getListReq.Header.Set("X-Lever-Device-ID", hostID)
	getListResp, err := http.DefaultClient.Do(getListReq)
	if err != nil || getListResp.StatusCode != 200 {
		t.Fatalf("dropbox list failed: %v", err)
	}
	var dlList struct {
		Items []relay.DropboxItem `json:"items"`
	}
	_ = json.NewDecoder(getListResp.Body).Decode(&dlList)
	getListResp.Body.Close()
	if len(dlList.Items) != 1 || dlList.Items[0].ID != putOut.Item.ID {
		t.Fatalf("unexpected dropbox list: %+v", dlList.Items)
	}

	getBlobReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/relay/v1/dropbox/"+putOut.Item.ID, nil)
	getBlobReq.Header.Set("Authorization", "Bearer "+secret)
	getBlobReq.Header.Set("X-Lever-Device-ID", hostID)
	getBlobResp, err := http.DefaultClient.Do(getBlobReq)
	if err != nil || getBlobResp.StatusCode != 200 {
		t.Fatalf("dropbox get failed: %v", err)
	}
	gotBlob, _ := io.ReadAll(getBlobResp.Body)
	getBlobResp.Body.Close()
	if !bytes.Equal(gotBlob, opaqueCiphertext) {
		t.Fatalf("dropbox ciphertext mismatch: got %q want %q", gotBlob, opaqueCiphertext)
	}

	delReq, _ := http.NewRequest(http.MethodDelete, srv.URL+"/relay/v1/dropbox/"+putOut.Item.ID, nil)
	delReq.Header.Set("Authorization", "Bearer "+secret)
	delReq.Header.Set("X-Lever-Device-ID", hostID)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != 200 {
		t.Fatalf("dropbox delete failed: %v", err)
	}
	delResp.Body.Close()
}

func TestDialConnectWS_SurvivesDialCtxCancelAndReusesHTTPPool(t *testing.T) {
	relay.ResetTransportHints()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const secret = "ws-ctx-lifecycle-secret-0123456789"
	rl, err := relay.New(relay.Config{Mode: relay.ModeStandalone, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rl.Shutdown(context.Background())

	srv := httptest.NewServer(rl.Handler())
	defer srv.Close()

	hostID := uuid.NewString()
	clientID := uuid.NewString()
	hc, err := relay.DialHost(ctx, relay.DialOptions{
		Endpoint: srv.URL,
		Ticket:   secret,
		DeviceID: hostID,
	})
	if err != nil {
		t.Fatalf("DialHost: %v", err)
	}
	defer hc.Close()
	go hc.RunControlLoop(ctx, nil)

	// Serve a plain HTTP/1.1 Keep-Alive server directly over accepted relay streams.
	ln := &chanListener{conns: make(chan net.Conn, 16), closed: make(chan struct{})}
	go func() {
		defer ln.Close()
		for {
			raw, err := hc.AcceptRawStream()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				inc, err := relay.ReadIncomingStream(c)
				if err != nil {
					return
				}
				select {
				case ln.conns <- inc.Conn:
				case <-ln.closed:
					_ = inc.Conn.Close()
				}
			}(raw)
		}
	}()
	var reqCount atomic.Int32
	httpSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		fmt.Fprintf(w, "ok-%d", n)
	})}
	go func() { _ = httpSrv.Serve(ln) }()
	defer httpSrv.Close()

	// 1. Cancelling the dial ctx right after DialConnect (as gorilla/websocket's
	// HandshakeTimeout defer cancel() does) must NOT kill the returned net.Conn.
	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
	rawConn, err := relay.DialConnect(dialCtx, relay.DialOptions{
		Endpoint:     srv.URL,
		Ticket:       secret,
		DeviceID:     clientID,
		TargetHostID: hostID,
	})
	dialCancel()
	if err != nil {
		t.Fatalf("DialConnect WS: %v", err)
	}
	if _, err := io.WriteString(rawConn, "GET /ping HTTP/1.1\r\nHost: relay.local\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("write after dialCancel failed: %v", err)
	}
	respBytes, err := io.ReadAll(rawConn)
	_ = rawConn.Close()
	if err != nil || !bytes.Contains(respBytes, []byte("ok-1")) {
		t.Fatalf("read after dialCancel failed: err=%v body=%q", err, string(respBytes))
	}

	// 2. Pooled http.Transport reusing the Relay WS connection across requests
	// whose per-request contexts are cancelled immediately after each response.
	var dialCount atomic.Int32
	tr := &http.Transport{
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
		DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
			dialCount.Add(1)
			return relay.DialConnect(dCtx, relay.DialOptions{
				Endpoint:     srv.URL,
				Ticket:       secret,
				DeviceID:     clientID,
				TargetHostID: hostID,
			})
		},
	}
	defer tr.CloseIdleConnections()
	httpCli := &http.Client{Transport: tr}

	for i := 2; i <= 3; i++ {
		rCtx, rCancel := context.WithTimeout(ctx, 3*time.Second)
		req, _ := http.NewRequestWithContext(rCtx, http.MethodGet, "http://relay-peer.invalid/check", nil)
		resp, err := httpCli.Do(req)
		if err != nil {
			rCancel()
			t.Fatalf("pooled request #%d failed: %v", i, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		rCancel()
		want := fmt.Sprintf("ok-%d", i)
		if string(body) != want {
			t.Fatalf("pooled request #%d body=%q want %q", i, string(body), want)
		}
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected HTTP Keep-Alive pool to reuse 1 Relay WS connection, got %d dials", got)
	}
}

type chanListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (l *chanListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}

func TestDialConnect_UDPBlackholeFastFallbackAndOfflineTicketPreserved(t *testing.T) {
	relay.ResetTransportHints()
	defer relay.ResetTransportHints()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	getCert, tlsPin, err := relay.SelfSignedTLS(filepath.Join(t.TempDir(), "relay-tls.key"))
	if err != nil {
		t.Fatal(err)
	}
	rl, err := relay.New(relay.Config{
		Mode:        relay.ModeCloud,
		RelayID:     "test-1",
		SigningKeys: map[string]ed25519.PublicKey{"k1": pub},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rl.Shutdown(context.Background())

	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: rl.Handler()}
	go func() {
		_ = httpSrv.Serve(tls.NewListener(tcpLn, &tls.Config{
			MinVersion:     tls.VersionTLS12,
			GetCertificate: getCert,
		}))
	}()
	defer httpSrv.Close()
	relayBaseURL := "https://" + tcpLn.Addr().String()

	// Real QUIC listener on an ephemeral UDP port.
	quicReady := make(chan int, 1)
	go func() {
		_ = rl.ServeQUIC(ctx, "127.0.0.1:0", &tls.Config{
			MinVersion:     tls.VersionTLS13,
			GetCertificate: getCert,
		})
	}()
	go func() {
		for {
			resp, err := p.PinnedClient(tlsPin).Get(relayBaseURL + "/relay/v1/health")
			if err == nil {
				var h struct {
					QUICPort int `json:"quicPort"`
				}
				_ = json.NewDecoder(resp.Body).Decode(&h)
				resp.Body.Close()
				if h.QUICPort > 0 {
					quicReady <- h.QUICPort
					return
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()
	realQUICPort := <-quicReady

	// Blackhole UDP socket (receives packets and never responds, simulating UDP-blocked Wi-Fi).
	blackholeUDP, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer blackholeUDP.Close()
	blackholePort := blackholeUDP.LocalAddr().(*net.UDPAddr).Port

	accountID := "acc-" + uuid.NewString()
	hostID := uuid.NewString()
	clientID := uuid.NewString()
	mint := func(action, sub, target string) string {
		tok, err := relay.MintTicket(priv, "k1", relay.TicketClaims{
			Issuer:       "https://cloud.test",
			Subject:      sub,
			AccountID:    accountID,
			Action:       action,
			TargetHostID: target,
			Protocol:     relay.ProtocolMTLS,
			RelayID:      "test-1",
			JWTID:        uuid.NewString(),
			IssuedAt:     time.Now().UTC().Unix(),
			ExpiresAt:    time.Now().UTC().Add(5 * time.Minute).Unix(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	// 1. Offline host over QUIC must return ConnectError(503) and NOT consume single-use jti.
	offlineTok := mint(relay.ActionConnect, clientID, hostID)
	_, err = relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:     relayBaseURL,
		QUICPort:     realQUICPort,
		Ticket:       offlineTok,
		TargetHostID: hostID,
		TLSConfig:    p.PinnedTLSConfig(tlsPin),
	})
	var connErr relay.ConnectError
	if !errors.As(err, &connErr) || connErr.Status != http.StatusServiceUnavailable {
		t.Fatalf("expected ConnectError(503) for offline host, got %T: %v", err, err)
	}

	// Bring host online and verify the unspent ticket still succeeds!
	hc, err := relay.DialHost(ctx, relay.DialOptions{
		Endpoint:  relayBaseURL,
		QUICPort:  realQUICPort,
		Ticket:    mint(relay.ActionHost, hostID, ""),
		TLSConfig: p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("DialHost: %v", err)
	}
	defer hc.Close()
	go hc.RunControlLoop(ctx, nil)
	go func() {
		for {
			inc, err := hc.AcceptStream()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(inc.Conn)
		}
	}()

	c1, err := relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:     relayBaseURL,
		QUICPort:     realQUICPort,
		Ticket:       offlineTok,
		TargetHostID: hostID,
		TLSConfig:    p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("expected unspent ticket after 503 to succeed once host is online, got: %v", err)
	}
	_ = c1.Close()

	// Replaying the now-spent ticket must fail with AuthError(401).
	_, err = relay.DialConnect(ctx, relay.DialOptions{
		Endpoint:     relayBaseURL,
		QUICPort:     realQUICPort,
		Ticket:       offlineTok,
		TargetHostID: hostID,
		TLSConfig:    p.PinnedTLSConfig(tlsPin),
	})
	var authErr relay.AuthError
	if !errors.As(err, &authErr) || authErr.Status != http.StatusUnauthorized {
		t.Fatalf("expected AuthError(401) on replayed spent ticket, got %T: %v", err, err)
	}

	// 2. UDP blackhole with 3.5s probe budget must fail over to WS in <1.5s,
	// and subsequent dial on the same network hits negative cache (<300ms).
	probeCtx1, probeCancel1 := context.WithTimeout(ctx, 3500*time.Millisecond)
	start1 := time.Now()
	cFB1, err := relay.DialConnect(probeCtx1, relay.DialOptions{
		Endpoint:     relayBaseURL,
		QUICPort:     blackholePort,
		Ticket:       mint(relay.ActionConnect, clientID, hostID),
		TargetHostID: hostID,
		TLSConfig:    p.PinnedTLSConfig(tlsPin),
	})
	elapsed1 := time.Since(start1)
	probeCancel1()
	if err != nil {
		t.Fatalf("UDP blackhole 1st dial failed (budget exceeded?): %v (took %v)", err, elapsed1)
	}
	_ = cFB1.Close()
	if elapsed1 > 1500*time.Millisecond {
		t.Fatalf("expected fast QUIC->WS failover (<1.5s), took %v", elapsed1)
	}

	probeCtx2, probeCancel2 := context.WithTimeout(ctx, 3500*time.Millisecond)
	start2 := time.Now()
	cFB2, err := relay.DialConnect(probeCtx2, relay.DialOptions{
		Endpoint:     relayBaseURL,
		QUICPort:     blackholePort,
		Ticket:       mint(relay.ActionConnect, clientID, hostID),
		TargetHostID: hostID,
		TLSConfig:    p.PinnedTLSConfig(tlsPin),
	})
	elapsed2 := time.Since(start2)
	probeCancel2()
	if err != nil {
		t.Fatalf("UDP blackhole 2nd dial failed: %v", err)
	}
	_ = cFB2.Close()
	if elapsed2 > 350*time.Millisecond {
		t.Fatalf("expected 2nd dial to skip QUIC via negative cache (<350ms), took %v", elapsed2)
	}
}
