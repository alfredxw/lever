package remote

import (
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cloudclient"
	"lever/internal/model"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

type webE2EETestConn struct {
	conn interface {
		Read([]byte) (int, error)
		Write([]byte) (int, error)
		Close() error
		SetDeadline(time.Time) error
	}
	c2s    cipher.AEAD
	s2c    cipher.AEAD
	c2sSeq uint64
	s2cSeq uint64
}

func dialTestWebE2EE(
	t *testing.T,
	endpoint, tlsPin, secret, clientDevID, hostID string,
	hostPub ed25519.PublicKey,
	hello webE2EEClientHello,
	clientEphPriv *ecdh.PrivateKey,
	clientNonceRaw []byte,
) (*webE2EETestConn, webE2EEServerHello) {
	t.Helper()
	conn, err := relay.DialConnect(t.Context(), relay.DialOptions{
		Endpoint:     endpoint,
		Ticket:       secret,
		DeviceID:     clientDevID,
		TargetHostID: hostID,
		Protocol:     relay.ProtocolWebE2EE,
		TLSConfig:    p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("relay.DialConnect(web-e2ee-v1): %v", err)
	}
	helloBytes, _ := json.Marshal(hello)
	if err := writeWebE2EEFrame(conn, helloBytes); err != nil {
		conn.Close()
		t.Fatalf("write ClientHello: %v", err)
	}
	shBytes, err := readWebE2EEFrame(conn)
	if err != nil {
		conn.Close()
		t.Fatalf("read ServerHello: %v", err)
	}
	var sh webE2EEServerHello
	if err := json.Unmarshal(shBytes, &sh); err != nil {
		conn.Close()
		t.Fatalf("unmarshal ServerHello: %v", err)
	}
	if !sh.OK {
		conn.Close()
		return nil, sh
	}

	// Verify Host Ed25519 signature to prove zero MITM.
	srvSig, err := base64.RawURLEncoding.DecodeString(sh.Signature)
	if err != nil || !ed25519.Verify(hostPub, webE2EEServerSignMessage(hostID, hello.ClientEphemeralPub, hello.ClientNonce, sh.HostEphemeralPub, sh.ServerNonce), srvSig) {
		conn.Close()
		t.Fatalf("invalid Host Ed25519 signature in ServerHello")
	}

	hostEphRaw, err := base64.RawURLEncoding.DecodeString(sh.HostEphemeralPub)
	if err != nil {
		conn.Close()
		t.Fatalf("decode hostEphemeralPub: %v", err)
	}
	hostEphPub, err := ecdh.P256().NewPublicKey(hostEphRaw)
	if err != nil {
		conn.Close()
		t.Fatalf("parse P256 hostEphemeralPub: %v", err)
	}
	serverNonceRaw, err := base64.RawURLEncoding.DecodeString(sh.ServerNonce)
	if err != nil {
		conn.Close()
		t.Fatalf("decode serverNonce: %v", err)
	}
	shared, err := clientEphPriv.ECDH(hostEphPub)
	if err != nil {
		conn.Close()
		t.Fatalf("ECDH: %v", err)
	}
	c2sKey, s2cKey, err := deriveWebE2EEKeys(shared, clientNonceRaw, serverNonceRaw)
	if err != nil {
		conn.Close()
		t.Fatalf("deriveWebE2EEKeys: %v", err)
	}
	c2s, err := makeWebE2EEAEAD(c2sKey)
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	s2c, err := makeWebE2EEAEAD(s2cKey)
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	return &webE2EETestConn{conn: conn, c2s: c2s, s2c: s2c}, sh
}

func (c *webE2EETestConn) send(t *testing.T, msg webE2EEInbound) {
	t.Helper()
	raw, _ := json.Marshal(msg)
	c.c2sSeq++
	frame := sealWebE2EEPayload(c.c2s, c.c2sSeq, raw)
	if err := writeWebE2EEFrame(c.conn, frame); err != nil {
		t.Fatalf("send web-e2ee frame: %v", err)
	}
}

func (c *webE2EETestConn) recv(t *testing.T) webE2EEOutbound {
	t.Helper()
	_ = c.conn.SetDeadline(time.Now().Add(5 * time.Second))
	frame, err := readWebE2EEFrame(c.conn)
	if err != nil {
		t.Fatalf("recv web-e2ee frame: %v", err)
	}
	c.s2cSeq++
	plain, err := openWebE2EEPayload(c.s2c, c.s2cSeq, frame)
	if err != nil {
		t.Fatalf("open web-e2ee frame: %v", err)
	}
	var out webE2EEOutbound
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatalf("unmarshal outbound: %v", err)
	}
	return out
}

func TestWebE2EEPairGrantCloudAndRealtimeOverRelay(t *testing.T) {
	ctx := t.Context()

	relaySecret := "web-e2ee-test-secret-0123456789"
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

	appA, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer appA.Close()
	hostA := Start(appA, nil)
	defer hostA.Close()

	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES('agent-web',?)", store.JSON(model.Agent{ID: "agent-web", Name: "Web Agent"})); err != nil {
		t.Fatal(err)
	}
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES('chat-web','agent-web',?)", store.JSON(model.Chat{ID: "chat-web", AgentID: "agent-web", Title: "E2EE Secret Chat"})); err != nil {
		t.Fatal(err)
	}
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-web','chat-web','main',?,?)", `{"id":"sess-web","chatId":"chat-web"}`, `{}`); err != nil {
		t.Fatal(err)
	}

	if _, err := hostA.Manage(ctx, Management{Action: "relay_save", Relay: &RelayConfig{
		Enabled:  true,
		Endpoint: relayEndpoint,
		Secret:   relaySecret,
		TLSPin:   relayPin,
	}}); err != nil {
		t.Fatalf("relay_save: %v", err)
	}
	waitUntil(t, 5*time.Second, "hostA online on relay", func() bool {
		return hostA.relayCloud.RelayStatus(ctx).Online
	})

	hostID, _, hostPub, err := hostA.relayCloud.hostIdentity(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// --- Case 1: authMode == "pair" (standalone browser pairing with 1-time code) ---
	rawTicket, err := hostA.Manage(ctx, Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatalf("lan_ticket: %v", err)
	}
	ticket := rawTicket.(LANTicketResult)

	browserPub, browserPriv, _ := ed25519.GenerateKey(rand.Reader)
	browserDevID := "browser-device-001"
	ephPriv1, _ := ecdh.P256().GenerateKey(rand.Reader)
	ephPub1B64 := base64.RawURLEncoding.EncodeToString(ephPriv1.PublicKey().Bytes())
	nonce1 := make([]byte, 32)
	_, _ = rand.Read(nonce1)
	nonce1B64 := base64.RawURLEncoding.EncodeToString(nonce1)
	pairSig := ed25519.Sign(browserPriv, webE2EEPairSignMessage(hostID, browserDevID, ephPub1B64, nonce1B64, ticket.Code))

	tc1, sh1 := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, browserDevID, hostID, hostPub, webE2EEClientHello{
		Version:            1,
		ClientEphemeralPub: ephPub1B64,
		ClientNonce:        nonce1B64,
		AuthMode:           "pair",
		DeviceID:           browserDevID,
		Name:               "Stranger Chrome",
		PublicKey:          base64.RawURLEncoding.EncodeToString(browserPub),
		Code:               ticket.Code,
		Signature:          base64.RawURLEncoding.EncodeToString(pairSig),
	}, ephPriv1, nonce1)
	if !sh1.OK || tc1 == nil {
		t.Fatalf("expected pair handshake OK, got %+v", sh1)
	}
	defer tc1.conn.Close()

	// Fetch encrypted GET /host to get NodeDescriptor + issued DirectGrant.
	tc1.send(t, webE2EEInbound{Type: "req", ID: 1, Method: "GET", Path: "/host"})
	res1 := tc1.recv(t)
	if res1.Type != "res" || res1.ID != 1 || res1.Status != http.StatusOK {
		t.Fatalf("GET /host failed: %+v", res1)
	}
	issuedGrant := res1.Headers["x-lever-grant"]
	if issuedGrant == "" {
		t.Fatalf("expected x-lever-grant header on newly paired /host response")
	}

	// Subscribe to overview channel and verify encrypted realtime pub delivery.
	overviewCh := "node:" + hostID + ":overview"
	tc1.send(t, webE2EEInbound{Type: "sub", Channel: overviewCh})
	subAck := tc1.recv(t)
	if subAck.Type != "sub_ok" || subAck.Channel != overviewCh {
		t.Fatalf("expected sub_ok for %s, got %+v", overviewCh, subAck)
	}

	// Rename chat over encrypted PUT /peer/v1/chats/chat-web/title and verify encrypted realtime pub delivery!
	tc1.send(t, webE2EEInbound{
		Type:    "req",
		ID:      2,
		Method:  "PUT",
		Path:    "/peer/v1/chats/chat-web/title",
		Headers: map[string]string{"content-type": "application/json"},
		Body:    `{"title":"Renamed Over E2EE"}`,
	})
	var gotRenameRes, gotOverviewPub bool
	for !(gotRenameRes && gotOverviewPub) {
		m := tc1.recv(t)
		if m.Type == "res" && m.ID == 2 {
			if m.Status != http.StatusOK {
				t.Fatalf("PUT rename failed: %+v", m)
			}
			gotRenameRes = true
		} else if m.Type == "pub" && m.Channel == overviewCh {
			gotOverviewPub = true
		}
	}

	// --- Case 2: authMode == "grant" (iOS NSE pure-Swift prefetch / Browser reconnect) ---
	ephPriv2, _ := ecdh.P256().GenerateKey(rand.Reader)
	ephPub2B64 := base64.RawURLEncoding.EncodeToString(ephPriv2.PublicKey().Bytes())
	nonce2 := make([]byte, 32)
	_, _ = rand.Read(nonce2)
	nonce2B64 := base64.RawURLEncoding.EncodeToString(nonce2)
	grantSig := ed25519.Sign(browserPriv, webE2EEGrantSignMessage(hostID, ephPub2B64, nonce2B64))

	tc2, sh2 := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, browserDevID, hostID, hostPub, webE2EEClientHello{
		Version:            1,
		ClientEphemeralPub: ephPub2B64,
		ClientNonce:        nonce2B64,
		AuthMode:           "grant",
		Grant:              issuedGrant,
		Signature:          base64.RawURLEncoding.EncodeToString(grantSig),
	}, ephPriv2, nonce2)
	if !sh2.OK || tc2 == nil {
		t.Fatalf("expected grant handshake OK, got %+v", sh2)
	}
	defer tc2.conn.Close()

	tc2.send(t, webE2EEInbound{Type: "req", ID: 42, Method: "GET", Path: "/peer/v1/chats/chat-web?limit=6&before=0&steps=lazy"})
	chatRes := tc2.recv(t)
	if chatRes.Type != "res" || chatRes.ID != 42 || chatRes.Status != http.StatusOK {
		t.Fatalf("GET /peer/v1/chats/chat-web failed: %+v", chatRes)
	}
	chatBody, err := base64.StdEncoding.DecodeString(chatRes.BodyB64)
	if err != nil || !strings.Contains(string(chatBody), "Renamed Over E2EE") {
		t.Fatalf("unexpected chat body: %s (err=%v)", string(chatBody), err)
	}

	// --- Case 3: authMode == "cloud_ephemeral" (Cloud 7-day browser session) ---
	ephBrowserPub, ephBrowserPriv, _ := ed25519.GenerateKey(rand.Reader)
	ephBrowserID := "cloud-web-ephemeral-001"
	accountID := "acc-test-e2ee"
	// Inject verified cloud config + endorsed web_ephemeral device on Host A.
	if err := hostA.relayCloud.saveCloudConfig(ctx, CloudConfig{Enabled: true, AccountID: accountID, Registered: true, Endorsed: true}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "hostA online on relay after cloud config save", func() bool {
		return hostA.relayCloud.RelayStatus(ctx).Online
	})
	hostA.relayCloud.mu.Lock()
	hostA.relayCloud.verifiedDevices[ephBrowserID] = cloudclient.Device{
		ID:        ephBrowserID,
		Name:      "Temporary Safari",
		Platform:  "web_ephemeral",
		Role:      "controller",
		PublicKey: ephBrowserPub,
	}
	hostA.relayCloud.mu.Unlock()

	ephPriv3, _ := ecdh.P256().GenerateKey(rand.Reader)
	ephPub3B64 := base64.RawURLEncoding.EncodeToString(ephPriv3.PublicKey().Bytes())
	nonce3 := make([]byte, 32)
	_, _ = rand.Read(nonce3)
	nonce3B64 := base64.RawURLEncoding.EncodeToString(nonce3)
	ts := time.Now().UTC().Unix()
	cloudSig := ed25519.Sign(ephBrowserPriv, webE2EECloudSignMessage(accountID, hostID, ephBrowserID, ephPub3B64, nonce3B64, ts))

	tc3, sh3 := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, ephBrowserID, hostID, hostPub, webE2EEClientHello{
		Version:            1,
		ClientEphemeralPub: ephPub3B64,
		ClientNonce:        nonce3B64,
		AuthMode:           "cloud_ephemeral",
		AccountID:          accountID,
		DeviceID:           ephBrowserID,
		Name:               "Temporary Safari",
		PublicKey:          base64.RawURLEncoding.EncodeToString(ephBrowserPub),
		Timestamp:          ts,
		Signature:          base64.RawURLEncoding.EncodeToString(cloudSig),
	}, ephPriv3, nonce3)
	if !sh3.OK || tc3 == nil {
		t.Fatalf("expected cloud_ephemeral handshake OK, got %+v", sh3)
	}
	defer tc3.conn.Close()

	tc3.send(t, webE2EEInbound{Type: "req", ID: 9, Method: "GET", Path: "/peer/v1/overview?progress=1"})
	ovRes := tc3.recv(t)
	if ovRes.Type != "res" || ovRes.ID != 9 || ovRes.Status != http.StatusOK {
		t.Fatalf("GET /peer/v1/overview failed: %+v", ovRes)
	}
	ovBody, err := base64.StdEncoding.DecodeString(ovRes.BodyB64)
	if err != nil || !strings.Contains(string(ovBody), "Web Agent") {
		t.Fatalf("unexpected overview body: %s", string(ovBody))
	}

	// --- Case 4: Invalid signature must be rejected ---
	badSig := make([]byte, ed25519.SignatureSize)
	_, shBad := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, ephBrowserID, hostID, hostPub, webE2EEClientHello{
		Version:            1,
		ClientEphemeralPub: ephPub3B64,
		ClientNonce:        nonce3B64,
		AuthMode:           "cloud_ephemeral",
		AccountID:          accountID,
		DeviceID:           ephBrowserID,
		PublicKey:          base64.RawURLEncoding.EncodeToString(ephBrowserPub),
		Timestamp:          ts,
		Signature:          base64.RawURLEncoding.EncodeToString(badSig),
	}, ephPriv3, nonce3)
	if shBad.OK || shBad.Status != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %+v", shBad)
	}
}
