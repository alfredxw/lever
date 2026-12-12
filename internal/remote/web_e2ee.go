package remote

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

const (
	webE2EEMaxFrameBytes     = 24 << 20
	webE2EEHandshakeTimeout  = 10 * time.Second
	webE2EEIdleReadTimeout   = 120 * time.Second
	webE2EEMaxInflightReqs   = 16
	webE2EESaltDomain        = "lever-web-e2ee-salt-v1\n"
	webE2EEInfoC2S           = "lever-web-e2ee-c2s-v1"
	webE2EEInfoS2C           = "lever-web-e2ee-s2c-v1"
	webE2EEGrantSignDomain   = "lever-web-e2ee-grant-v1"
	webE2EECloudSignDomain   = "lever-web-e2ee-cloud-v1"
	webE2EEPairSignDomain    = "lever-web-e2ee-pair-v1"
	webE2EEServerSignDomain  = "lever-web-e2ee-srv-v1"
)

type webE2EEClientHello struct {
	Version            int    `json:"v"`
	ClientEphemeralPub string `json:"clientEphemeralPub"` // 65-byte uncompressed P-256 point, base64url
	ClientNonce        string `json:"clientNonce"`        // 32-byte random nonce, base64url
	AuthMode           string `json:"authMode"`           // "grant" | "cloud_ephemeral" | "pair"
	Grant              string `json:"grant,omitempty"`
	AccountID          string `json:"accountId,omitempty"`
	DeviceID           string `json:"deviceId,omitempty"`
	Name               string `json:"name,omitempty"`
	PublicKey          string `json:"publicKey,omitempty"` // 32-byte Ed25519 pubkey, base64url
	Code               string `json:"code,omitempty"`
	Timestamp          int64  `json:"timestamp,omitempty"`
	Signature          string `json:"signature"` // 64-byte Ed25519 signature, base64url
}

// webE2EEServerHello carries only cryptographic handshake material in plaintext;
// all host metadata (hostname, LAN hints, NodeDescriptor, grants) stays inside
// the AES-256-GCM encrypted channel so the blind relay learns nothing.
type webE2EEServerHello struct {
	OK               bool   `json:"ok"`
	Status           int    `json:"status,omitempty"`
	Error            string `json:"error,omitempty"`
	HostID           string `json:"hostId,omitempty"`
	SpaceID          string `json:"spaceId,omitempty"`
	HostEphemeralPub string `json:"hostEphemeralPub,omitempty"`
	ServerNonce      string `json:"serverNonce,omitempty"`
	Signature        string `json:"signature,omitempty"`
}

type webE2EEInbound struct {
	Type    string            `json:"type"` // "req" | "sub" | "unsub" | "ping"
	ID      uint64            `json:"id,omitempty"`
	Method  string            `json:"method,omitempty"`
	Path    string            `json:"path,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"bodyB64,omitempty"`
	Body    string            `json:"body,omitempty"`
	Channel string            `json:"channel,omitempty"`
	TS      int64             `json:"ts,omitempty"`
}

type webE2EEOutbound struct {
	Type    string            `json:"type"` // "res" | "pub" | "sub_ok" | "sub_err" | "pong"
	ID      uint64            `json:"id,omitempty"`
	Status  int               `json:"status,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"bodyB64,omitempty"`
	Channel string            `json:"channel,omitempty"`
	Data    any               `json:"data,omitempty"`
	Error   string            `json:"error,omitempty"`
	TS      int64             `json:"ts,omitempty"`
}

func webE2EEGrantSignMessage(hostID, clientEphPub, clientNonce string) []byte {
	return []byte(webE2EEGrantSignDomain + "\n" + hostID + "\n" + clientEphPub + "\n" + clientNonce)
}

func webE2EECloudSignMessage(accountID, hostID, deviceID, clientEphPub, clientNonce string, timestamp int64) []byte {
	return []byte(webE2EECloudSignDomain + "\n" + accountID + "\n" + hostID + "\n" + deviceID + "\n" + clientEphPub + "\n" + clientNonce + "\n" + strconv.FormatInt(timestamp, 10))
}

func webE2EEPairSignMessage(hostID, deviceID, clientEphPub, clientNonce, code string) []byte {
	return []byte(webE2EEPairSignDomain + "\n" + hostID + "\n" + deviceID + "\n" + clientEphPub + "\n" + clientNonce + "\n" + code)
}

func webE2EEServerSignMessage(hostID, clientEphPub, clientNonce, hostEphPub, serverNonce string) []byte {
	return []byte(webE2EEServerSignDomain + "\n" + hostID + "\n" + clientEphPub + "\n" + clientNonce + "\n" + hostEphPub + "\n" + serverNonce)
}

func deriveWebE2EEKeys(sharedSecret, clientNonce, serverNonce []byte) (c2sKey, s2cKey []byte, err error) {
	h := sha256.New()
	_, _ = h.Write([]byte(webE2EESaltDomain))
	_, _ = h.Write(clientNonce)
	_, _ = h.Write(serverNonce)
	salt := h.Sum(nil)

	c2sKey, err = hkdf.Key(sha256.New, sharedSecret, salt, webE2EEInfoC2S, 32)
	if err != nil {
		return nil, nil, err
	}
	s2cKey, err = hkdf.Key(sha256.New, sharedSecret, salt, webE2EEInfoS2C, 32)
	if err != nil {
		return nil, nil, err
	}
	return c2sKey, s2cKey, nil
}

func makeWebE2EEAEAD(key []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func readWebE2EEFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > webE2EEMaxFrameBytes {
		return nil, fmt.Errorf("invalid web-e2ee frame length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeWebE2EEFrame(w io.Writer, payload []byte) error {
	if len(payload) == 0 || len(payload) > webE2EEMaxFrameBytes {
		return fmt.Errorf("invalid outbound web-e2ee frame length %d", len(payload))
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func sealWebE2EEPayload(aead cipher.AEAD, seq uint64, plaintext []byte) []byte {
	var aad [8]byte
	binary.BigEndian.PutUint64(aad[:], seq)
	var nonce [12]byte
	copy(nonce[4:], aad[:])
	out := make([]byte, 8, 8+len(plaintext)+aead.Overhead())
	copy(out[:8], aad[:])
	return aead.Seal(out, nonce[:], plaintext, aad[:])
}

func openWebE2EEPayload(aead cipher.AEAD, expectedSeq uint64, frame []byte) ([]byte, error) {
	if len(frame) < 8+aead.Overhead() {
		return nil, errors.New("encrypted frame too short")
	}
	seq := binary.BigEndian.Uint64(frame[:8])
	if seq != expectedSeq {
		return nil, fmt.Errorf("unexpected web-e2ee sequence %d (want %d)", seq, expectedSeq)
	}
	var nonce [12]byte
	copy(nonce[4:], frame[:8])
	return aead.Open(nil, nonce[:], frame[8:], frame[:8])
}

type webE2EESession struct {
	host       *Host
	conn       io.ReadWriteCloser
	cancel     context.CancelFunc
	actor      peerActor
	membership p.Membership
	issuedGrant string

	writeMu sync.Mutex
	s2c     cipher.AEAD
	s2cSeq  uint64
	closed  bool

	subMu    sync.RWMutex
	channels map[string]struct{}
}

func (s *webE2EESession) sendJSON(msg webE2EEOutbound) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed {
		return io.ErrClosedPipe
	}
	s.s2cSeq++
	frame := sealWebE2EEPayload(s.s2c, s.s2cSeq, raw)
	return writeWebE2EEFrame(s.conn, frame)
}

func (s *webE2EESession) publish(channel string, ev model.Event) {
	s.subMu.RLock()
	_, ok := s.channels[channel]
	s.subMu.RUnlock()
	if !ok {
		return
	}
	_ = s.sendJSON(webE2EEOutbound{
		Type:    "pub",
		Channel: channel,
		Data:    ev,
	})
}

func (s *webE2EESession) hasSubscriptions() bool {
	s.subMu.RLock()
	n := len(s.channels)
	s.subMu.RUnlock()
	return n > 0
}

func (s *webE2EESession) close() {
	s.writeMu.Lock()
	s.closed = true
	s.writeMu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	_ = s.conn.Close()
}

func (h *Host) registerWebE2EESession(s *webE2EESession) {
	h.webE2EEMu.Lock()
	if h.webE2EESessions == nil {
		h.webE2EESessions = make(map[*webE2EESession]struct{})
	}
	h.webE2EESessions[s] = struct{}{}
	h.webE2EEMu.Unlock()
}

func (h *Host) unregisterWebE2EESession(s *webE2EESession) {
	h.webE2EEMu.Lock()
	delete(h.webE2EESessions, s)
	h.webE2EEMu.Unlock()
}

func (h *Host) hasWebE2EESubscribers() bool {
	h.webE2EEMu.Lock()
	defer h.webE2EEMu.Unlock()
	for s := range h.webE2EESessions {
		if s.hasSubscriptions() {
			return true
		}
	}
	return false
}

func (h *Host) activeWebE2EESubscriberScopes() map[model.SharedScope][]*webE2EESession {
	h.webE2EEMu.Lock()
	defer h.webE2EEMu.Unlock()
	if len(h.webE2EESessions) == 0 {
		return nil
	}
	var out map[model.SharedScope][]*webE2EESession
	for s := range h.webE2EESessions {
		if !s.hasSubscriptions() {
			continue
		}
		if out == nil {
			out = make(map[model.SharedScope][]*webE2EESession)
		}
		out[s.actor.scope] = append(out[s.actor.scope], s)
	}
	return out
}

func (h *Host) closeWebE2EESessions(scope model.SharedScope, controllerID string) {
	h.webE2EEMu.Lock()
	var victims []*webE2EESession
	for s := range h.webE2EESessions {
		if scope.HubID != "" && s.actor.scope.HubID != scope.HubID {
			continue
		}
		if scope.SpaceID != "" && s.actor.scope.SpaceID != scope.SpaceID {
			continue
		}
		if controllerID != "" && s.actor.device != controllerID {
			continue
		}
		victims = append(victims, s)
	}
	h.webE2EEMu.Unlock()
	for _, s := range victims {
		s.close()
	}
}

func (h *Host) handleWebE2EEStream(parentCtx context.Context, inc *relay.IncomingStream) {
	if inc == nil || inc.Conn == nil {
		return
	}
	conn := inc.Conn
	defer conn.Close()

	sendHandshakeErr := func(status int, msg string) {
		raw, _ := json.Marshal(webE2EEServerHello{OK: false, Status: status, Error: msg})
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		_ = writeWebE2EEFrame(conn, raw)
	}

	_ = conn.SetDeadline(time.Now().Add(webE2EEHandshakeTimeout))
	helloBytes, err := readWebE2EEFrame(conn)
	if err != nil {
		return
	}
	var ch webE2EEClientHello
	if err := json.Unmarshal(helloBytes, &ch); err != nil || ch.Version != 1 {
		sendHandshakeErr(http.StatusBadRequest, "invalid web-e2ee handshake")
		return
	}

	clientEphRaw, err := base64.RawURLEncoding.DecodeString(ch.ClientEphemeralPub)
	if err != nil || len(clientEphRaw) != 65 {
		sendHandshakeErr(http.StatusBadRequest, "invalid client ephemeral public key")
		return
	}
	clientEphPub, err := ecdh.P256().NewPublicKey(clientEphRaw)
	if err != nil {
		sendHandshakeErr(http.StatusBadRequest, "invalid P-256 public key")
		return
	}
	clientNonceRaw, err := base64.RawURLEncoding.DecodeString(ch.ClientNonce)
	if err != nil || len(clientNonceRaw) != 32 {
		sendHandshakeErr(http.StatusBadRequest, "invalid client nonce")
		return
	}
	sigRaw, err := base64.RawURLEncoding.DecodeString(ch.Signature)
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		sendHandshakeErr(http.StatusUnauthorized, "invalid client signature")
		return
	}

	var hostKeyBytes []byte
	if err := h.App.Store.DB.QueryRowContext(parentCtx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&hostKeyBytes); err != nil || len(hostKeyBytes) != ed25519.PrivateKeySize {
		sendHandshakeErr(http.StatusInternalServerError, "host identity unavailable")
		return
	}
	hostPriv := ed25519.PrivateKey(hostKeyBytes)
	hostPub := hostPriv.Public().(ed25519.PublicKey)
	hostID := h.App.Store.DeviceID

	actor, membership, issuedGrant, status, authErr := h.authenticateWebE2EE(parentCtx, ch, sigRaw, hostPriv, hostPub)
	if authErr != nil {
		sendHandshakeErr(status, authErr.Error())
		return
	}

	// Generate Host ephemeral P-256 keypair and nonce, then sign transcript with Host Ed25519 key.
	hostEphPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "key generation failed")
		return
	}
	serverNonceRaw := make([]byte, 32)
	if _, err := rand.Read(serverNonceRaw); err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "entropy unavailable")
		return
	}
	hostEphB64 := base64.RawURLEncoding.EncodeToString(hostEphPriv.PublicKey().Bytes())
	serverNonceB64 := base64.RawURLEncoding.EncodeToString(serverNonceRaw)
	srvSig := ed25519.Sign(hostPriv, webE2EEServerSignMessage(hostID, ch.ClientEphemeralPub, ch.ClientNonce, hostEphB64, serverNonceB64))

	shared, err := hostEphPriv.ECDH(clientEphPub)
	if err != nil {
		sendHandshakeErr(http.StatusBadRequest, "ECDH key agreement failed")
		return
	}
	c2sKey, s2cKey, err := deriveWebE2EEKeys(shared, clientNonceRaw, serverNonceRaw)
	if err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "key derivation failed")
		return
	}
	c2sAEAD, err := makeWebE2EEAEAD(c2sKey)
	if err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "cipher init failed")
		return
	}
	s2cAEAD, err := makeWebE2EEAEAD(s2cKey)
	if err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "cipher init failed")
		return
	}

	shRaw, err := json.Marshal(webE2EEServerHello{
		OK:               true,
		HostID:           hostID,
		SpaceID:          actor.scope.SpaceID,
		HostEphemeralPub: hostEphB64,
		ServerNonce:      serverNonceB64,
		Signature:        base64.RawURLEncoding.EncodeToString(srvSig),
	})
	if err != nil {
		return
	}
	if err := writeWebE2EEFrame(conn, shRaw); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})

	sessCtx, sessCancel := context.WithCancel(parentCtx)
	defer sessCancel()

	sess := &webE2EESession{
		host:        h,
		conn:        conn,
		cancel:      sessCancel,
		actor:       actor,
		membership:  membership,
		issuedGrant: issuedGrant,
		s2c:         s2cAEAD,
		channels:    make(map[string]struct{}),
	}
	h.registerWebE2EESession(sess)
	defer func() {
		h.unregisterWebE2EESession(sess)
		sess.close()
	}()

	// Close conn if parent context terminates.
	go func() {
		<-sessCtx.Done()
		_ = conn.Close()
	}()

	var c2sSeq uint64
	reqSem := make(chan struct{}, webE2EEMaxInflightReqs)
	var reqWG sync.WaitGroup
	defer reqWG.Wait()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(webE2EEIdleReadTimeout))
		encFrame, err := readWebE2EEFrame(conn)
		if err != nil {
			return
		}
		c2sSeq++
		plain, err := openWebE2EEPayload(c2sAEAD, c2sSeq, encFrame)
		if err != nil {
			return
		}
		var msg webE2EEInbound
		if err := json.Unmarshal(plain, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "ping":
			if err := sess.sendJSON(webE2EEOutbound{Type: "pong", TS: msg.TS}); err != nil {
				return
			}
		case "sub":
			channel := strings.TrimSpace(msg.Channel)
			if channel == "" || !h.authorizePeerChannel(sessCtx, sess.actor.scope, sess.actor.device, channel) {
				_ = sess.sendJSON(webE2EEOutbound{Type: "sub_err", Channel: channel, Error: "channel unauthorized"})
				continue
			}
			h.ensurePeerRealtimeWatcher()
			sess.subMu.Lock()
			sess.channels[channel] = struct{}{}
			sess.subMu.Unlock()
			_ = sess.sendJSON(webE2EEOutbound{Type: "sub_ok", Channel: channel})
		case "unsub":
			channel := strings.TrimSpace(msg.Channel)
			sess.subMu.Lock()
			delete(sess.channels, channel)
			sess.subMu.Unlock()
		case "req":
			reqSem <- struct{}{}
			reqWG.Add(1)
			go func(in webE2EEInbound) {
				defer reqWG.Done()
				defer func() { <-reqSem }()
				resp := sess.dispatchRequest(sessCtx, in)
				_ = sess.sendJSON(resp)
			}(msg)
		}
	}
}

func (h *Host) authenticateWebE2EE(
	ctx context.Context,
	ch webE2EEClientHello,
	sig []byte,
	hostPriv ed25519.PrivateKey,
	hostPub ed25519.PublicKey,
) (peerActor, p.Membership, string, int, error) {
	hostID := h.App.Store.DeviceID
	now := time.Now()

	switch ch.AuthMode {
	case "grant":
		grant, err := p.ParseGrant(ch.Grant)
		if err != nil {
			return peerActor{}, p.Membership{}, "", http.StatusForbidden, errors.New("invalid grant")
		}
		g := grant.Grant
		var policy int64
		var raw string
		if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT credential,policy FROM remote_memberships WHERE hub=? AND space=? AND lan=1", g.HubID, g.SpaceID).Scan(&raw, &policy); err != nil {
			return peerActor{}, p.Membership{}, "", http.StatusForbidden, errors.New("remote direct scope unavailable")
		}
		var m p.Membership
		if json.Unmarshal([]byte(raw), &m) != nil || !m.Role.Executes() || policy <= 0 || policy != g.Policy || !grant.Authentic(m.Hub, hostID, m.SpaceID) {
			return peerActor{}, p.Membership{}, "", http.StatusForbidden, errors.New("invalid grant authorization")
		}
		if !ed25519.Verify(g.Controller.PublicKey, webE2EEGrantSignMessage(hostID, ch.ClientEphemeralPub, ch.ClientNonce), sig) {
			return peerActor{}, p.Membership{}, "", http.StatusUnauthorized, errors.New("invalid controller signature")
		}
		if g.Expires <= now.Unix() {
			var trusted bool
			if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=? AND pub=?)", g.HubID, g.SpaceID, g.Controller.ID, g.Controller.PublicKey).Scan(&trusted); err != nil || !trusted || m.UserID != g.UserID {
				return peerActor{}, p.Membership{}, "", http.StatusForbidden, errors.New("controller trust revoked")
			}
		}
		actor := peerActor{
			scope:    model.SharedScope{HubID: g.HubID, SpaceID: g.SpaceID},
			user:     g.UserID,
			device:   g.Controller.ID,
			draining: g.Draining,
			lan:      &g,
		}
		if pp, err := h.peerPolicy(ctx, actor); err != nil || !pp.level.Allows(p.AccessChat) {
			return peerActor{}, p.Membership{}, "", http.StatusForbidden, errors.New("peer access denied")
		}
		return actor, m, "", http.StatusOK, nil

	case "cloud_ephemeral":
		if h.relayCloud == nil {
			return peerActor{}, p.Membership{}, "", http.StatusServiceUnavailable, errors.New("cloud relay unavailable")
		}
		pubRaw, err := base64.RawURLEncoding.DecodeString(ch.PublicKey)
		if err != nil || len(pubRaw) != ed25519.PublicKeySize || ch.AccountID == "" || ch.DeviceID == "" {
			return peerActor{}, p.Membership{}, "", http.StatusBadRequest, errors.New("invalid cloud identity")
		}
		if ch.Timestamp < now.Unix()-300 || ch.Timestamp > now.Unix()+300 {
			return peerActor{}, p.Membership{}, "", http.StatusUnauthorized, errors.New("handshake clock skew too large")
		}
		clientPub := ed25519.PublicKey(pubRaw)
		if !ed25519.Verify(clientPub, webE2EECloudSignMessage(ch.AccountID, hostID, ch.DeviceID, ch.ClientEphemeralPub, ch.ClientNonce, ch.Timestamp), sig) {
			return peerActor{}, p.Membership{}, "", http.StatusUnauthorized, errors.New("invalid cloud signature")
		}
		dev, ok := h.relayCloud.isVerifiedCloudDevice(ctx, ch.AccountID, ch.DeviceID, clientPub)
		if !ok {
			return peerActor{}, p.Membership{}, "", http.StatusForbidden, errors.New("browser session is not cryptographically endorsed")
		}
		scope, _, err := h.ensureDirectScope(ctx, true)
		if err != nil {
			return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("failed to prepare direct scope")
		}
		name := strings.TrimSpace(ch.Name)
		if name == "" {
			name = dev.Name
		}
		if name == "" {
			name = "Web Browser"
		}
		if len(name) > 80 {
			name = name[:80]
		}
		var policy int64
		var rawCred string
		if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			if err := tx.QueryRow("SELECT credential,policy FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&rawCred, &policy); err != nil {
				return err
			}
			return saveLANController(tx, scope, p.Identity{ID: ch.DeviceID, PublicKey: clientPub}, name, false)
		}); err != nil {
			return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("failed to trust cloud web controller")
		}
		var m p.Membership
		if err := json.Unmarshal([]byte(rawCred), &m); err != nil {
			return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("invalid host membership")
		}
		grantObj := p.Grant{
			HubID:      scope.HubID,
			SpaceID:    scope.SpaceID,
			UserID:     m.UserID,
			Controller: p.Identity{ID: ch.DeviceID, PublicKey: clientPub},
			Host:       p.Identity{ID: hostID, PublicKey: hostPub},
			Policy:     policy,
			Expires:    now.Unix() - 1,
		}
		signedGrant := p.IssueGrant(grantObj, hostPriv)
		actor := peerActor{
			scope:  scope,
			user:   m.UserID,
			device: ch.DeviceID,
			lan:    &grantObj,
		}
		return actor, m, signedGrant, http.StatusOK, nil

	case "pair":
		pubRaw, err := base64.RawURLEncoding.DecodeString(ch.PublicKey)
		if err != nil || len(pubRaw) != ed25519.PublicKeySize || ch.DeviceID == "" || ch.DeviceID == hostID || ch.Code == "" {
			return peerActor{}, p.Membership{}, "", http.StatusBadRequest, errors.New("invalid pairing handshake")
		}
		clientPub := ed25519.PublicKey(pubRaw)
		if !ed25519.Verify(clientPub, webE2EEPairSignMessage(hostID, ch.DeviceID, ch.ClientEphemeralPub, ch.ClientNonce, ch.Code), sig) {
			return peerActor{}, p.Membership{}, "", http.StatusUnauthorized, errors.New("invalid pairing signature")
		}
		if !h.consumeLANTicket(ch.Code) {
			return peerActor{}, p.Membership{}, "", http.StatusForbidden, errors.New("配对码无效或已过期，请在电脑端重新生成")
		}
		scope, _, err := h.ensureDirectScope(ctx, true)
		if err != nil {
			return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("failed to prepare direct scope")
		}
		name := strings.TrimSpace(ch.Name)
		if name == "" {
			name = "Web Browser"
		}
		if len(name) > 80 {
			name = name[:80]
		}
		var policy int64
		var rawCred string
		if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			if err := tx.QueryRow("SELECT credential,policy FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&rawCred, &policy); err != nil {
				return err
			}
			return saveLANController(tx, scope, p.Identity{ID: ch.DeviceID, PublicKey: clientPub}, name, false)
		}); err != nil {
			return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("failed to save paired controller")
		}
		var m p.Membership
		if err := json.Unmarshal([]byte(rawCred), &m); err != nil {
			return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("invalid host membership")
		}
		h.reload()
		grantObj := p.Grant{
			HubID:      scope.HubID,
			SpaceID:    scope.SpaceID,
			UserID:     m.UserID,
			Controller: p.Identity{ID: ch.DeviceID, PublicKey: clientPub},
			Host:       p.Identity{ID: hostID, PublicKey: hostPub},
			Policy:     policy,
			Expires:    now.Unix() - 1,
		}
		signedGrant := p.IssueGrant(grantObj, hostPriv)
		actor := peerActor{
			scope:  scope,
			user:   m.UserID,
			device: ch.DeviceID,
			lan:    &grantObj,
		}
		return actor, m, signedGrant, http.StatusOK, nil

	default:
		return peerActor{}, p.Membership{}, "", http.StatusBadRequest, errors.New("unsupported web-e2ee authMode")
	}
}

func (s *webE2EESession) dispatchRequest(ctx context.Context, in webE2EEInbound) webE2EEOutbound {
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodGet
	}
	reqPath := strings.TrimSpace(in.Path)
	if !strings.HasPrefix(reqPath, "/") {
		return webE2EEOutbound{Type: "res", ID: in.ID, Status: http.StatusBadRequest, BodyB64: base64.StdEncoding.EncodeToString([]byte("invalid path"))}
	}

	var bodyBytes []byte
	if in.BodyB64 != "" {
		var err error
		bodyBytes, err = base64.StdEncoding.DecodeString(in.BodyB64)
		if err != nil {
			return webE2EEOutbound{Type: "res", ID: in.ID, Status: http.StatusBadRequest, BodyB64: base64.StdEncoding.EncodeToString([]byte("invalid base64 body"))}
		}
	} else if in.Body != "" {
		bodyBytes = []byte(in.Body)
	}

	req, err := http.NewRequestWithContext(ctx, method, "https://web-e2ee.invalid"+reqPath, bytes.NewReader(bodyBytes))
	if err != nil {
		return webE2EEOutbound{Type: "res", ID: in.ID, Status: http.StatusBadRequest, BodyB64: base64.StdEncoding.EncodeToString([]byte("invalid request"))}
	}
	for k, v := range in.Headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "authorization" || lk == "host" || lk == "accept-encoding" {
			continue
		}
		req.Header.Set(k, v)
	}

	rec := httptest.NewRecorder()
	switch {
	case method == http.MethodGet && req.URL.Path == "/host":
		// Verify controller is still authorized before returning descriptor.
		if _, err := s.host.peerPolicy(ctx, s.actor); err != nil {
			http.Error(rec, "authorization revoked", http.StatusForbidden)
			break
		}
		node, err := s.host.descriptor(ctx, s.membership)
		if err != nil {
			http.Error(rec, "device unavailable", http.StatusInternalServerError)
			break
		}
		hostName, _ := os.Hostname()
		if hostName == "" {
			hostName = "Lever"
		}
		rec.Header().Set("Content-Type", "application/json")
		if s.issuedGrant != "" {
			rec.Header().Set("X-Lever-Grant", s.issuedGrant)
		}
		var hostIdent p.Identity
		if s.actor.lan != nil {
			hostIdent = s.actor.lan.Host
		}
		_ = json.NewEncoder(rec).Encode(p.Device{
			Node:          &node,
			Identity:      hostIdent,
			SpaceID:       s.actor.scope.SpaceID,
			Name:          hostName,
			Role:          s.membership.Role,
			Platform:      runtime.GOOS,
			Online:        true,
			DesktopActive: s.host.App.DesktopActive(),
		})

	case method == http.MethodPost && req.URL.Path == "/unpair":
		if _, err := s.host.peerPolicy(ctx, s.actor); err != nil {
			http.Error(rec, "authorization revoked", http.StatusForbidden)
			break
		}
		_ = s.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?", s.actor.scope.HubID, s.actor.scope.SpaceID, s.actor.device)
			return err
		})
		s.host.reload()
		rec.Header().Set("Content-Type", "application/json")
		_, _ = rec.WriteString("true")

	case strings.HasPrefix(req.URL.Path, "/peer/v1/"):
		s.host.servePeer(rec, req, s.actor)

	default:
		http.NotFound(rec, req)
	}

	res := rec.Result()
	defer res.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(res.Body, webE2EEMaxFrameBytes-1024))
	outHeaders := make(map[string]string, len(res.Header))
	for k, vals := range res.Header {
		if len(vals) > 0 {
			outHeaders[strings.ToLower(k)] = vals[0]
		}
	}
	return webE2EEOutbound{
		Type:    "res",
		ID:      in.ID,
		Status:  res.StatusCode,
		Headers: outHeaders,
		BodyB64: base64.StdEncoding.EncodeToString(respBody),
	}
}
