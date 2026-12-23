package remote

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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
		t.Fatalf("relay.DialConnect(web-e2ee): %v", err)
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

	clientTranscript := buildWebE2EEClientTranscript(hostID, hello)
	fullTranscript := buildWebE2EEFullTranscript(clientTranscript, sh.SpaceID, sh.HostEphemeralPub, sh.ServerNonce)
	srvSig, err := base64.RawURLEncoding.DecodeString(sh.Signature)
	if err != nil || !ed25519.Verify(hostPub, fullTranscript, srvSig) {
		conn.Close()
		t.Fatalf("invalid Host Ed25519 full-transcript signature in ServerHello")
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
	shared, err := clientEphPriv.ECDH(hostEphPub)
	if err != nil {
		conn.Close()
		t.Fatalf("ECDH: %v", err)
	}
	c2sKey, s2cKey, err := deriveWebE2EEKeys(shared, fullTranscript)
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

func dialTestWebE2EEPair(
	t *testing.T,
	endpoint, tlsPin, secret, clientDevID, hostID string,
	hostPub ed25519.PublicKey,
	clientPriv ed25519.PrivateKey,
	name, code string,
	corruptSig bool,
) (*webE2EETestConn, webE2EEServerHello, webE2EEServerAuth) {
	t.Helper()
	ephPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	hello := webE2EEClientHello{
		Version:            webE2EEProtocolVersion,
		ClientEphemeralPub: base64.RawURLEncoding.EncodeToString(ephPriv.PublicKey().Bytes()),
		ClientNonce:        base64.RawURLEncoding.EncodeToString(nonce),
		AuthMode:           "pair_e2ee",
	}
	helloBytes, _ := json.Marshal(hello)
	if code != "" && bytes.Contains(helloBytes, []byte(code)) {
		t.Fatalf("plaintext ClientHello leaked pairing code: %s", string(helloBytes))
	}

	conn, err := relay.DialConnect(t.Context(), relay.DialOptions{
		Endpoint:     endpoint,
		Ticket:       secret,
		DeviceID:     clientDevID,
		TargetHostID: hostID,
		Protocol:     relay.ProtocolWebE2EE,
		TLSConfig:    p.PinnedTLSConfig(tlsPin),
	})
	if err != nil {
		t.Fatalf("relay.DialConnect(web-e2ee pair_e2ee): %v", err)
	}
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
		return nil, sh, webE2EEServerAuth{}
	}

	clientTranscript := buildWebE2EEClientTranscript(hostID, hello)
	fullTranscript := buildWebE2EEFullTranscript(clientTranscript, sh.SpaceID, sh.HostEphemeralPub, sh.ServerNonce)
	srvSig, err := base64.RawURLEncoding.DecodeString(sh.Signature)
	if err != nil || !ed25519.Verify(hostPub, fullTranscript, srvSig) {
		conn.Close()
		t.Fatalf("invalid Host Ed25519 full-transcript signature in ServerHello")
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
	shared, err := ephPriv.ECDH(hostEphPub)
	if err != nil {
		conn.Close()
		t.Fatalf("ECDH: %v", err)
	}
	c2sKey, s2cKey, err := deriveWebE2EEKeys(shared, fullTranscript)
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

	clientPub := clientPriv.Public().(ed25519.PublicKey)
	ca := webE2EEClientAuth{
		DeviceID:  clientDevID,
		Name:      name,
		PublicKey: base64.RawURLEncoding.EncodeToString(clientPub),
		Code:      code,
	}
	sig := ed25519.Sign(clientPriv, buildWebE2EEClientAuthTranscript(fullTranscript, ca))
	if corruptSig {
		sig[0] ^= 0xff
	}
	ca.Signature = base64.RawURLEncoding.EncodeToString(sig)
	caRaw, _ := json.Marshal(ca)
	if err := writeWebE2EEFrame(conn, sealWebE2EEPayload(c2s, 1, caRaw)); err != nil {
		conn.Close()
		t.Fatalf("write encrypted ClientAuth: %v", err)
	}

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	saEnc, err := readWebE2EEFrame(conn)
	if err != nil {
		conn.Close()
		t.Fatalf("read encrypted ServerAuth: %v", err)
	}
	saPlain, err := openWebE2EEPayload(s2c, 1, saEnc)
	if err != nil {
		conn.Close()
		t.Fatalf("decrypt ServerAuth: %v", err)
	}
	var sa webE2EEServerAuth
	if err := json.Unmarshal(saPlain, &sa); err != nil {
		conn.Close()
		t.Fatalf("unmarshal ServerAuth: %v", err)
	}
	if !sa.OK {
		conn.Close()
		return nil, sh, sa
	}
	return &webE2EETestConn{conn: conn, c2s: c2s, s2c: s2c, c2sSeq: 1, s2cSeq: 1}, sh, sa
}

func (c *webE2EETestConn) send(t *testing.T, f webE2EEMuxFrame) {
	t.Helper()
	raw := encodeWebE2EEMuxFrame(f)
	c.c2sSeq++
	sealed := sealWebE2EEPayload(c.c2s, c.c2sSeq, raw)
	if err := writeWebE2EEFrame(c.conn, sealed); err != nil {
		t.Fatalf("send web-e2ee frame: %v", err)
	}
}

func (c *webE2EETestConn) recv(t *testing.T) webE2EEMuxFrame {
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
	out, err := decodeWebE2EEMuxFrame(plain)
	if err != nil {
		t.Fatalf("decode mux frame: %v", err)
	}
	return out
}

func (c *webE2EETestConn) request(t *testing.T, streamID uint32, method, path string, headers map[string]string, body []byte) (webE2EEResHead, []byte, int) {
	t.Helper()
	headRaw, _ := json.Marshal(webE2EEReqHead{Method: method, Path: path, Headers: headers})
	flags := byte(0)
	if len(body) == 0 {
		flags = webE2EEFlagFIN
	}
	c.send(t, webE2EEMuxFrame{typ: webE2EEFrameReqHead, flags: flags, streamID: streamID, payload: headRaw})
	for off := 0; off < len(body); off += webE2EEChunkBytes {
		end := min(off+webE2EEChunkBytes, len(body))
		cf := byte(0)
		if end == len(body) {
			cf = webE2EEFlagFIN
		}
		c.send(t, webE2EEMuxFrame{typ: webE2EEFrameReqBody, flags: cf, streamID: streamID, payload: body[off:end]})
	}

	var resHead webE2EEResHead
	var out bytes.Buffer
	gotHead := false
	chunks := 0
	for {
		f := c.recv(t)
		if f.streamID != streamID {
			continue
		}
		switch f.typ {
		case webE2EEFrameResHead:
			if err := json.Unmarshal(f.payload, &resHead); err != nil {
				t.Fatalf("unmarshal ResHead: %v", err)
			}
			gotHead = true
			if f.flags&webE2EEFlagFIN != 0 {
				return resHead, out.Bytes(), chunks
			}
		case webE2EEFrameResBody:
			if !gotHead {
				t.Fatalf("received ResBody before ResHead")
			}
			chunks++
			out.Write(f.payload)
			if f.flags&webE2EEFlagFIN != 0 {
				return resHead, out.Bytes(), chunks
			}
		case webE2EEFrameStreamRst:
			t.Fatalf("unexpected stream reset on stream %d: %s", streamID, string(f.payload))
		}
	}
}

func TestWebE2EEv2PairGrantCloudStreamingAndCentrifugeWS(t *testing.T) {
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

	// Create a >150 KiB attachment to verify multi-chunk binary HTTP streaming (no Base64).
	largePayload := bytes.Repeat([]byte("LEVER-STREAM-CHUNK-0123456789ABCDEF"), 5000) // ~175 KiB
	largeAtt, err := appA.Upload(ctx, "chat-web", "large.bin", bytes.NewReader(largePayload))
	if err != nil {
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

	// --- Case 1: 2-phase encrypted authMode == "pair_e2ee" + streaming GET /host + PING/PONG + Centrifuge over Virtual WS ---
	rawTicket, err := hostA.Manage(ctx, Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatalf("lan_ticket: %v", err)
	}
	ticket := rawTicket.(LANTicketResult)

	browserPub, browserPriv, _ := ed25519.GenerateKey(rand.Reader)
	browserDevID := "browser-device-001"

	// Legacy plaintext authMode == "pair" MUST be rejected without consuming the pairing code.
	legacyEph, _ := ecdh.P256().GenerateKey(rand.Reader)
	legacyNonce := make([]byte, 32)
	_, _ = rand.Read(legacyNonce)
	legacyHello := webE2EEClientHello{
		Version:            webE2EEProtocolVersion,
		ClientEphemeralPub: base64.RawURLEncoding.EncodeToString(legacyEph.PublicKey().Bytes()),
		ClientNonce:        base64.RawURLEncoding.EncodeToString(legacyNonce),
		AuthMode:           "pair",
		DeviceID:           browserDevID,
		Name:               "Legacy Chrome",
		PublicKey:          base64.RawURLEncoding.EncodeToString(browserPub),
		Code:               ticket.Code,
	}
	legacyHello.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(browserPriv, buildWebE2EEClientTranscript(hostID, legacyHello)))
	_, shLegacy := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, browserDevID, hostID, hostPub, legacyHello, legacyEph)
	if shLegacy.OK || shLegacy.Status != http.StatusForbidden {
		t.Fatalf("expected 403 rejecting plaintext pair handshake, got %+v", shLegacy)
	}

	// Encrypted pair_e2ee with wrong signature must fail with encrypted 401 without consuming the ticket.
	_, shBadSig, saBadSig := dialTestWebE2EEPair(t, relayEndpoint, relayPin, relaySecret, browserDevID, hostID, hostPub, browserPriv, "Stranger Chrome", ticket.Code, true)
	if !shBadSig.OK || saBadSig.OK || saBadSig.Status != http.StatusUnauthorized {
		t.Fatalf("expected encrypted 401 on invalid ClientAuth signature, got sh=%+v sa=%+v", shBadSig, saBadSig)
	}

	// Encrypted pair_e2ee with wrong pairing code must fail with encrypted 403.
	_, shBadCode, saBadCode := dialTestWebE2EEPair(t, relayEndpoint, relayPin, relaySecret, browserDevID, hostID, hostPub, browserPriv, "Stranger Chrome", "000000", false)
	if !shBadCode.OK || saBadCode.OK || saBadCode.Status != http.StatusForbidden {
		t.Fatalf("expected encrypted 403 on wrong pairing code, got sh=%+v sa=%+v", shBadCode, saBadCode)
	}

	// Re-issue ticket and complete valid 2-phase encrypted pair_e2ee handshake.
	rawTicket, err = hostA.Manage(ctx, Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatalf("lan_ticket 2: %v", err)
	}
	ticket = rawTicket.(LANTicketResult)
	tc1, sh1, sa1 := dialTestWebE2EEPair(t, relayEndpoint, relayPin, relaySecret, browserDevID, hostID, hostPub, browserPriv, "Stranger Chrome", ticket.Code, false)
	if !sh1.OK || !sa1.OK || tc1 == nil {
		t.Fatalf("expected pair_e2ee handshake OK, got sh=%+v sa=%+v", sh1, sa1)
	}
	defer tc1.conn.Close()

	// Control-lane PING/PONG echo
	tc1.send(t, webE2EEMuxFrame{typ: webE2EEFramePing, payload: []byte("ping-42")})
	pong := tc1.recv(t)
	if pong.typ != webE2EEFramePong || string(pong.payload) != "ping-42" {
		t.Fatalf("expected pong echo, got %+v", pong)
	}

	// Fetch encrypted GET /host to get NodeDescriptor + issued DirectGrant.
	res1, _, _ := tc1.request(t, 1, "GET", "/host", nil, nil)
	if res1.Status != http.StatusOK {
		t.Fatalf("GET /host failed: %+v", res1)
	}
	grants := res1.Headers["x-lever-grant"]
	if len(grants) == 0 || grants[0] == "" {
		t.Fatalf("expected x-lever-grant header on newly paired /host response, got %+v", res1.Headers)
	}
	issuedGrant := grants[0]

	// Multi-chunk binary HTTP response (>64 KiB, raw bytes without Base64; binary stays uncompressed even with Accept-Encoding: gzip).
	attHead, attBody, attChunks := tc1.request(t, 3, "GET", "/peer/v1/attachments/"+largeAtt.ID, map[string]string{"accept-encoding": "gzip"}, nil)
	if attHead.Status != http.StatusOK {
		t.Fatalf("GET large attachment status=%d body=%s", attHead.Status, string(attBody))
	}
	if len(attHead.Headers["content-encoding"]) > 0 {
		t.Fatalf("binary attachment should not be gzipped, got headers=%+v", attHead.Headers)
	}
	if attChunks < 3 || !bytes.Equal(attBody, largePayload) {
		t.Fatalf("expected >=3 streamed chunks matching %d bytes, got chunks=%d len=%d", len(largePayload), attChunks, len(attBody))
	}

	// Compressible JSON API response >= 2 KiB with Accept-Encoding: gzip must be gzipped on wire.
	longReply := strings.Repeat("Streaming Lever conversation history over zero-knowledge blind relay. ", 160)
	longRun := model.Run{
		ID:        "run-gzip",
		ChatID:    "chat-web",
		SessionID: "sess-web",
		AgentID:   "agent-web",
		Status:    "completed",
		Input:     "Summarize history",
		Items: []model.Item{
			{ID: "msg-1", Kind: "message", Text: longReply},
		},
	}
	if _, err := appA.Store.DB.ExecContext(ctx, "INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)",
		longRun.ID, longRun.SessionID, longRun.ChatID, longRun.AgentID, "cmd-gzip", "h-gzip", longRun.Status, store.JSON(longRun)); err != nil {
		t.Fatal(err)
	}
	gzHead, gzWireBody, _ := tc1.request(t, 4, "GET", "/peer/v1/chats/chat-web?limit=20&before=0&steps=lazy", map[string]string{"accept-encoding": "gzip"}, nil)
	if gzHead.Status != http.StatusOK {
		t.Fatalf("GET gzipped chat history status=%d", gzHead.Status)
	}
	if len(gzHead.Headers["content-encoding"]) == 0 || gzHead.Headers["content-encoding"][0] != "gzip" {
		t.Fatalf("expected content-encoding=gzip for large application/json, got %+v", gzHead.Headers)
	}
	gzr, err := gzip.NewReader(bytes.NewReader(gzWireBody))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	gunzipped, err := io.ReadAll(gzr)
	_ = gzr.Close()
	if err != nil || !strings.Contains(string(gunzipped), "Streaming Lever conversation history") {
		t.Fatalf("gunzipped payload mismatch (err=%v len=%d)", err, len(gunzipped))
	}
	if len(gzWireBody) >= len(gunzipped)/4 {
		t.Fatalf("expected >4x gzip compression ratio: raw=%d wire=%d", len(gunzipped), len(gzWireBody))
	}

	// Open Centrifuge realtime over Virtual WebSocket (/peer/v1/realtime)
	wsOpenRaw, _ := json.Marshal(webE2EEWSOpen{Path: "/peer/v1/realtime"})
	tc1.send(t, webE2EEMuxFrame{typ: webE2EEFrameWSOpen, streamID: 5, payload: wsOpenRaw})
	openOK := tc1.recv(t)
	if openOK.typ != webE2EEFrameWSOpenOK || openOK.streamID != 5 {
		t.Fatalf("expected WS_OPEN_OK on stream 5, got %+v (%s)", openOK, string(openOK.payload))
	}

	// Send Centrifuge JSON connect + subscribe to node:<hostID>:overview
	overviewCh := "node:" + hostID + ":overview"
	tc1.send(t, webE2EEMuxFrame{typ: webE2EEFrameWSFrame, flags: webE2EEFlagWSText, streamID: 5, payload: []byte(`{"connect":{},"id":1}`)})
	connReply := tc1.recv(t)
	if connReply.typ != webE2EEFrameWSFrame || !strings.Contains(string(connReply.payload), `"connect"`) {
		t.Fatalf("expected centrifuge connect reply, got %+v (%s)", connReply, string(connReply.payload))
	}
	subCmd, _ := json.Marshal(map[string]any{
		"id":        2,
		"subscribe": map[string]any{"channel": overviewCh, "recover": true, "positioned": true},
	})
	tc1.send(t, webE2EEMuxFrame{typ: webE2EEFrameWSFrame, flags: webE2EEFlagWSText, streamID: 5, payload: subCmd})
	subReply := tc1.recv(t)
	if subReply.typ != webE2EEFrameWSFrame || !strings.Contains(string(subReply.payload), `"subscribe"`) {
		t.Fatalf("expected centrifuge subscribe reply, got %+v (%s)", subReply, string(subReply.payload))
	}

	// Rename chat over chunked PUT /peer/v1/chats/chat-web/title and observe Centrifuge push over Virtual WS!
	putHeadRaw, _ := json.Marshal(webE2EEReqHead{
		Method:  "PUT",
		Path:    "/peer/v1/chats/chat-web/title",
		Headers: map[string]string{"content-type": "application/json"},
	})
	tc1.send(t, webE2EEMuxFrame{typ: webE2EEFrameReqHead, streamID: 7, payload: putHeadRaw})
	tc1.send(t, webE2EEMuxFrame{typ: webE2EEFrameReqBody, flags: webE2EEFlagFIN, streamID: 7, payload: []byte(`{"title":"Renamed Over E2EE v2"}`)})

	var gotRenameRes, gotCentrifugePub bool
	for !(gotRenameRes && gotCentrifugePub) {
		m := tc1.recv(t)
		switch {
		case m.streamID == 7 && m.typ == webE2EEFrameResHead:
			var rh webE2EEResHead
			_ = json.Unmarshal(m.payload, &rh)
			if rh.Status != http.StatusOK {
				t.Fatalf("PUT rename status=%d", rh.Status)
			}
			if m.flags&webE2EEFlagFIN != 0 {
				gotRenameRes = true
			}
		case m.streamID == 7 && m.typ == webE2EEFrameResBody && m.flags&webE2EEFlagFIN != 0:
			gotRenameRes = true
		case m.streamID == 5 && m.typ == webE2EEFrameWSFrame && strings.Contains(string(m.payload), overviewCh) && strings.Contains(string(m.payload), `"push"`):
			gotCentrifugePub = true
		}
	}

	// --- Case 2: authMode == "grant" (iOS NSE pure-Swift prefetch / Browser reconnect) ---
	ephPriv2, _ := ecdh.P256().GenerateKey(rand.Reader)
	ephPub2B64 := base64.RawURLEncoding.EncodeToString(ephPriv2.PublicKey().Bytes())
	nonce2 := make([]byte, 32)
	_, _ = rand.Read(nonce2)
	nonce2B64 := base64.RawURLEncoding.EncodeToString(nonce2)
	grantHello := webE2EEClientHello{
		Version:            webE2EEProtocolVersion,
		ClientEphemeralPub: ephPub2B64,
		ClientNonce:        nonce2B64,
		AuthMode:           "grant",
		Grant:              issuedGrant,
	}
	grantHello.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(browserPriv, buildWebE2EEClientTranscript(hostID, grantHello)))

	tc2, sh2 := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, browserDevID, hostID, hostPub, grantHello, ephPriv2)
	if !sh2.OK || tc2 == nil {
		t.Fatalf("expected grant handshake OK, got %+v", sh2)
	}
	defer tc2.conn.Close()

	chatHead, chatBody, _ := tc2.request(t, 42, "GET", "/peer/v1/chats/chat-web?limit=6&before=0&steps=lazy", nil, nil)
	if chatHead.Status != http.StatusOK || !strings.Contains(string(chatBody), "Renamed Over E2EE v2") {
		t.Fatalf("unexpected chat response status=%d body=%s", chatHead.Status, string(chatBody))
	}

	// Revoking controller must send explicit terminal GOAWAY(4401) to tc1.
	hostA.disconnectPeerRealtime(hostID, hostID, browserDevID)
	gotGoAway := false
	for range 8 {
		f := tc1.recv(t)
		if f.typ == webE2EEFrameGoAway {
			var ga webE2EEGoAway
			if err := json.Unmarshal(f.payload, &ga); err == nil && ga.Code == webE2EEGoAwayRevoked {
				gotGoAway = true
				break
			}
		}
	}
	if !gotGoAway {
		t.Fatalf("expected GOAWAY(%d) on controller revocation", webE2EEGoAwayRevoked)
	}

	// --- Case 3: authMode == "cloud_ephemeral" (deferred SQLite persistence on first AEAD frame) ---
	ephBrowserPub, ephBrowserPriv, _ := ed25519.GenerateKey(rand.Reader)
	ephBrowserID := "cloud-web-ephemeral-001"
	accountID := "acc-test-e2ee"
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
	cloudHello := webE2EEClientHello{
		Version:            webE2EEProtocolVersion,
		ClientEphemeralPub: ephPub3B64,
		ClientNonce:        nonce3B64,
		AuthMode:           "cloud_ephemeral",
		AccountID:          accountID,
		DeviceID:           ephBrowserID,
		Name:               "Temporary Safari",
		PublicKey:          base64.RawURLEncoding.EncodeToString(ephBrowserPub),
		Timestamp:          ts,
	}
	cloudHello.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(ephBrowserPriv, buildWebE2EEClientTranscript(hostID, cloudHello)))

	tc3, sh3 := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, ephBrowserID, hostID, hostPub, cloudHello, ephPriv3)
	if !sh3.OK || tc3 == nil {
		t.Fatalf("expected cloud_ephemeral handshake OK, got %+v", sh3)
	}
	defer tc3.conn.Close()

	// Controller must NOT be persisted in SQLite until the first AEAD-authenticated frame arrives.
	var persistedBefore bool
	if err := appA.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE controller=?)", ephBrowserID).Scan(&persistedBefore); err != nil {
		t.Fatal(err)
	}
	if persistedBefore {
		t.Fatalf("cloud_ephemeral controller should not be persisted before first authenticated frame")
	}

	ovHead, ovBody, _ := tc3.request(t, 9, "GET", "/peer/v1/overview?progress=1", nil, nil)
	if ovHead.Status != http.StatusOK || !strings.Contains(string(ovBody), "Web Agent") {
		t.Fatalf("GET /peer/v1/overview failed: status=%d body=%s", ovHead.Status, string(ovBody))
	}
	var persistedAfter bool
	if err := appA.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE controller=?)", ephBrowserID).Scan(&persistedAfter); err != nil {
		t.Fatal(err)
	}
	if !persistedAfter {
		t.Fatalf("expected cloud_ephemeral controller to be persisted after first authenticated frame")
	}
	testWebDesktopAccess(t, tc3, hostA, ephBrowserID)

	// --- Case 4: Invalid signature must be rejected ---
	badHello := cloudHello
	badHello.Signature = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	_, shBad := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, ephBrowserID, hostID, hostPub, badHello, ephPriv3)
	if shBad.OK || shBad.Status != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %+v", shBad)
	}

	// --- Case 5: Controller expiration mid-session enforces expires_at in peerPolicy and sends GOAWAY(4401) ---
	expectGoAwayRevoked := func(label string, tc *webE2EETestConn) {
		t.Helper()
		for range 8 {
			f := tc.recv(t)
			if f.typ == webE2EEFrameGoAway {
				var ga webE2EEGoAway
				if err := json.Unmarshal(f.payload, &ga); err == nil && ga.Code == webE2EEGoAwayRevoked {
					return
				}
			}
		}
		t.Fatalf("%s: expected GOAWAY(%d) after controller expiry", label, webE2EEGoAwayRevoked)
	}

	// Open ephemeral sessions with valid future expiry, then expire and test HTTP, WS_OPEN, and PING enforcement.
	openEphemeral := func(devID string) *webE2EETestConn {
		t.Helper()
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		futureExp := time.Now().UTC().Add(time.Hour)
		hostA.relayCloud.mu.Lock()
		hostA.relayCloud.verifiedDevices[devID] = cloudclient.Device{
			ID:             devID,
			Name:           "Expiring Browser",
			Platform:       "web_ephemeral",
			Role:           "controller",
			PublicKey:      pub,
			EndorsementExp: &futureExp,
		}
		hostA.relayCloud.mu.Unlock()
		eph, _ := ecdh.P256().GenerateKey(rand.Reader)
		nc := make([]byte, 32)
		_, _ = rand.Read(nc)
		h := webE2EEClientHello{
			Version:            webE2EEProtocolVersion,
			ClientEphemeralPub: base64.RawURLEncoding.EncodeToString(eph.PublicKey().Bytes()),
			ClientNonce:        base64.RawURLEncoding.EncodeToString(nc),
			AuthMode:           "cloud_ephemeral",
			AccountID:          accountID,
			DeviceID:           devID,
			Name:               "Expiring Browser",
			PublicKey:          base64.RawURLEncoding.EncodeToString(pub),
			Timestamp:          time.Now().UTC().Unix(),
		}
		h.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, buildWebE2EEClientTranscript(hostID, h)))
		tc, sh := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, devID, hostID, hostPub, h, eph)
		if !sh.OK || tc == nil {
			t.Fatalf("open %s failed: %+v", devID, sh)
		}
		// Trigger initial persistence via /peer/v1/health.
		rh, _, _ := tc.request(t, 1, "GET", "/peer/v1/health", nil, nil)
		if rh.Status != http.StatusOK {
			t.Fatalf("initial /peer/v1/health status=%d", rh.Status)
		}
		return tc
	}

	tcHTTP := openEphemeral("cloud-web-exp-http")
	defer tcHTTP.conn.Close()
	if _, err := appA.Store.DB.ExecContext(ctx, "UPDATE remote_trusted_controllers SET expires_at=? WHERE controller=?", time.Now().Unix()-10, "cloud-web-exp-http"); err != nil {
		t.Fatal(err)
	}
	headRaw, _ := json.Marshal(webE2EEReqHead{Method: "GET", Path: "/peer/v1/health"})
	tcHTTP.send(t, webE2EEMuxFrame{typ: webE2EEFrameReqHead, flags: webE2EEFlagFIN, streamID: 99, payload: headRaw})
	expectGoAwayRevoked("expired HTTP stream", tcHTTP)

	tcWS := openEphemeral("cloud-web-exp-ws")
	defer tcWS.conn.Close()
	if _, err := appA.Store.DB.ExecContext(ctx, "UPDATE remote_trusted_controllers SET expires_at=? WHERE controller=?", time.Now().Unix()-5, "cloud-web-exp-ws"); err != nil {
		t.Fatal(err)
	}
	wsOpenExpired, _ := json.Marshal(webE2EEWSOpen{Path: "/peer/v1/realtime"})
	tcWS.send(t, webE2EEMuxFrame{typ: webE2EEFrameWSOpen, streamID: 2, payload: wsOpenExpired})
	expectGoAwayRevoked("expired WS_OPEN", tcWS)

	tcPing := openEphemeral("cloud-web-exp-ping")
	defer tcPing.conn.Close()
	if _, err := appA.Store.DB.ExecContext(ctx, "UPDATE remote_trusted_controllers SET expires_at=? WHERE controller=?", time.Now().Unix()-5, "cloud-web-exp-ping"); err != nil {
		t.Fatal(err)
	}
	tcPing.send(t, webE2EEMuxFrame{typ: webE2EEFramePing, payload: []byte("check-exp")})
	expectGoAwayRevoked("expired PING", tcPing)

	// --- Case 6: Idle/receive-only WS stream with short expires_at terminates deterministically via timer ---
	{
		devID := "cloud-web-exp-idle-timer"
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		shortExp := time.Now().UTC().Add(1200 * time.Millisecond)
		longUTF8Name := strings.Repeat("浏览器", 40) // 120 runes, 360 bytes
		hostA.relayCloud.mu.Lock()
		hostA.relayCloud.verifiedDevices[devID] = cloudclient.Device{
			ID:             devID,
			Name:           longUTF8Name,
			Platform:       "web_ephemeral",
			Role:           "controller",
			PublicKey:      pub,
			EndorsementExp: &shortExp,
		}
		hostA.relayCloud.mu.Unlock()
		eph, _ := ecdh.P256().GenerateKey(rand.Reader)
		nc := make([]byte, 32)
		_, _ = rand.Read(nc)
		h := webE2EEClientHello{
			Version:            webE2EEProtocolVersion,
			ClientEphemeralPub: base64.RawURLEncoding.EncodeToString(eph.PublicKey().Bytes()),
			ClientNonce:        base64.RawURLEncoding.EncodeToString(nc),
			AuthMode:           "cloud_ephemeral",
			AccountID:          accountID,
			DeviceID:           devID,
			Name:               longUTF8Name,
			PublicKey:          base64.RawURLEncoding.EncodeToString(pub),
			Timestamp:          time.Now().UTC().Unix(),
		}
		h.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, buildWebE2EEClientTranscript(hostID, h)))
		tcIdle, shIdle := dialTestWebE2EE(t, relayEndpoint, relayPin, relaySecret, devID, hostID, hostPub, h, eph)
		if !shIdle.OK || tcIdle == nil {
			t.Fatalf("open idle expiring session failed: %+v", shIdle)
		}
		defer tcIdle.conn.Close()

		// Open realtime WS stream (persisting controller), then stay completely idle/receive-only.
		wsOpenRaw, _ := json.Marshal(webE2EEWSOpen{Path: "/peer/v1/realtime"})
		tcIdle.send(t, webE2EEMuxFrame{typ: webE2EEFrameWSOpen, streamID: 11, payload: wsOpenRaw})
		openOK := tcIdle.recv(t)
		if openOK.typ != webE2EEFrameWSOpenOK {
			t.Fatalf("expected WS_OPEN_OK for idle expiry test, got %+v", openOK)
		}

		// Verify stored UTF-8 device name was truncated cleanly by runes (80 runes, valid UTF-8).
		var savedName string
		if err := appA.Store.DB.QueryRowContext(ctx, "SELECT name FROM remote_trusted_controllers WHERE controller=?", devID).Scan(&savedName); err != nil {
			t.Fatal(err)
		}
		if !utf8.ValidString(savedName) || len([]rune(savedName)) != 80 {
			t.Fatalf("expected valid 80-rune UTF-8 truncated name, got valid=%v runes=%d bytes=%d", utf8.ValidString(savedName), len([]rune(savedName)), len(savedName))
		}

		// Without sending any further frames, the expiry timer must fire GOAWAY(4401).
		expectGoAwayRevoked("idle receive-only WS stream timer", tcIdle)
	}
}

func BenchmarkWebE2EEHotPath64K(b *testing.B) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	aead, err := makeWebE2EEAEAD(key)
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("A"), webE2EEChunkBytes)
	frame := webE2EEMuxFrame{typ: webE2EEFrameResBody, streamID: 1, payload: payload}
	var plainBuf, wireBuf []byte

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(i + 1)
		wireBuf = wireBuf[:0]
		plainBuf, wireBuf, err = appendSealedWireFrame(aead, seq, frame, plainBuf, wireBuf)
		if err != nil {
			b.Fatal(err)
		}
		plain, err := openWebE2EEPayloadInPlace(aead, seq, wireBuf[4:])
		if err != nil {
			b.Fatal(err)
		}
		if len(plain) != webE2EEMuxHeaderBytes+len(payload) {
			b.Fatalf("unexpected plain len %d", len(plain))
		}
	}
}

func TestWebE2EEWSClosePreservesFIFOAfterBufferedWSFrames(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	aead, err := makeWebE2EEAEAD(key)
	if err != nil {
		t.Fatal(err)
	}
	sess := newWebE2EESession(t.Context(), nil, nil, peerActor{}, p.Membership{}, "", nil, aead)
	defer sess.cancel()

	// Enqueue two trailing WSFrames followed immediately by WSClose on the same stream.
	// WSClose must share the data lane so it never overtakes buffered WSFrames.
	if err := sess.enqueueData(t.Context(), webE2EEMuxFrame{
		typ:      webE2EEFrameWSFrame,
		flags:    webE2EEFlagWSText,
		streamID: 7,
		payload:  []byte("frame-1"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := sess.enqueueData(t.Context(), webE2EEMuxFrame{
		typ:      webE2EEFrameWSFrame,
		flags:    webE2EEFlagWSText,
		streamID: 7,
		payload:  []byte("frame-2"),
	}); err != nil {
		t.Fatal(err)
	}
	sess.sendWSClose(7, 1000, "normal")

	batch, terminal := sess.popOutboundBatch(nil, webE2EEWriteBatchBytes)
	if terminal {
		t.Fatal("unexpected terminal flag on WSClose batch")
	}
	if len(batch) != 3 {
		t.Fatalf("expected 3 frames in FIFO order, got %d", len(batch))
	}
	if batch[0].typ != webE2EEFrameWSFrame || string(batch[0].payload) != "frame-1" {
		t.Fatalf("batch[0] = (%x, %q), want WSFrame frame-1", batch[0].typ, batch[0].payload)
	}
	if batch[1].typ != webE2EEFrameWSFrame || string(batch[1].payload) != "frame-2" {
		t.Fatalf("batch[1] = (%x, %q), want WSFrame frame-2", batch[1].typ, batch[1].payload)
	}
	if batch[2].typ != webE2EEFrameWSClose {
		t.Fatalf("batch[2].typ = %x, want WSClose (%x) strictly after trailing WSFrames", batch[2].typ, webE2EEFrameWSClose)
	}
}
