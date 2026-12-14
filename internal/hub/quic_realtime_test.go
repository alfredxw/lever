package hub

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/model"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

func TestQUICTunnelAuthPathPinAndRevocation(t *testing.T) {
	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.Setup("owner", "very-strong-password-123"); err != nil {
		t.Fatal(err)
	}
	getCert, _, err := h.SelfSignedTLS()
	if err != nil {
		t.Fatal(err)
	}
	var space, user string
	if err := h.db.QueryRow("SELECT space_id,user_id FROM memberships").Scan(&space, &user); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	m := p.Membership{Hub: h.identity, SpaceID: space, UserID: user, Role: p.Executor, DeviceID: p.NewID(), Token: p.Token()}
	if _, err := h.db.Exec(
		"INSERT INTO devices(space_id,id,user_id,name,platform,role,pub,token,generation) VALUES(?,?,?,'quic-host','darwin',?,?,?,1)",
		space, m.DeviceID, user, p.Executor, []byte(pub), p.Digest([]byte(m.Token)),
	); err != nil {
		t.Fatal(err)
	}

	quicCtx, quicCancel := context.WithCancel(t.Context())
	defer quicCancel()
	go func() {
		_ = h.ServeQUIC(quicCtx, "127.0.0.1:0", &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: getCert})
	}()

	var port int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if port = h.QUICPort(); port > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if port == 0 {
		t.Fatal("QUIC listener did not advertise port")
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	st := p.ClientState{Membership: m, Key: priv, Origin: "https://" + addr}

	handshake := func(path string) (p.QUICAuthReply, tunnelmux.Session) {
		t.Helper()
		conn, err := tunnelmux.DialQUIC(t.Context(), addr, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
		if err != nil {
			t.Fatalf("DialQUIC: %v", err)
		}
		sess := tunnelmux.NewQUICSession(conn)
		stream, err := sess.OpenStream(t.Context())
		if err != nil {
			_ = sess.Close()
			t.Fatalf("OpenStream: %v", err)
		}
		req, err := st.Request(t.Context(), http.MethodGet, path, nil)
		if err != nil {
			_ = sess.Close()
			t.Fatalf("Request: %v", err)
		}
		ctrl := tunnelmux.NewControlConn(stream)
		if err := ctrl.WriteFrame(p.QUICAuthHandshake{Path: path, Headers: req.Header}); err != nil {
			_ = sess.Close()
			t.Fatalf("WriteFrame: %v", err)
		}
		_ = ctrl.SetReadDeadline(time.Now().Add(3 * time.Second))
		var reply p.QUICAuthReply
		if err := ctrl.ReadFrame(&reply); err != nil {
			_ = sess.Close()
			t.Fatalf("ReadFrame: %v", err)
		}
		return reply, sess
	}

	// 1. Valid signed /ws/tunnel handshake must succeed (no nil r.Body panic).
	reply, sess := handshake("/ws/tunnel")
	if !reply.OK {
		_ = sess.Close()
		t.Fatalf("expected QUIC auth OK, got %+v", reply)
	}
	_ = sess.Close()

	// 2. Signed header for another route must be rejected (hs.Path pinned to /ws/tunnel).
	reply, sess = handshake("/api/me")
	_ = sess.Close()
	if reply.OK || reply.Status != http.StatusForbidden {
		t.Fatalf("expected 403 for non-tunnel path, got %+v", reply)
	}

	// 3. Revoked device must receive 401 with Revoked=true.
	if _, err := h.db.Exec("UPDATE devices SET revoked=1,token=NULL WHERE space_id=? AND id=?", space, m.DeviceID); err != nil {
		t.Fatal(err)
	}
	reply, sess = handshake("/ws/tunnel")
	_ = sess.Close()
	if reply.OK || reply.Status != http.StatusUnauthorized || !reply.Revoked {
		t.Fatalf("expected revoked 401 reply, got %+v", reply)
	}
}

func TestHubRealtimeRevocationAndSessionLogoutDisconnect(t *testing.T) {
	_, api, phone, _, _ := setupHubParityFixture(t)
	wsOrigin := "ws" + strings.TrimPrefix(api.URL, "http")

	// 1. Connect controller device over Centrifuge with DeviceToken.
	devConnected := make(chan struct{}, 1)
	devDisconnected := make(chan cgo.DisconnectedEvent, 4)
	devClient := cgo.NewJsonClient(wsOrigin+phone.SpacePath()+"/realtime", cgo.Config{
		MinReconnectDelay: 50 * time.Millisecond,
		MaxReconnectDelay: 100 * time.Millisecond,
		GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
			return realtime.SignDeviceToken(phone.Membership.Token, phone.Membership.SpaceID, phone.Key)
		},
	})
	defer devClient.Close()
	devClient.OnConnected(func(_ cgo.ConnectedEvent) {
		select {
		case devConnected <- struct{}{}:
		default:
		}
	})
	devClient.OnDisconnected(func(e cgo.DisconnectedEvent) {
		select {
		case devDisconnected <- e:
		default:
		}
	})
	if err := devClient.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-devConnected:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for device Centrifuge connect")
	}

	// 2. Log in a browser session and connect to un-scoped /api/realtime.
	loginBody := []byte(`{"name":"owner","password":"a strong parity password"}`)
	loginResp, err := http.Post(api.URL+"/api/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK || len(loginResp.Cookies()) == 0 {
		t.Fatalf("browser login failed: status=%d cookies=%d", loginResp.StatusCode, len(loginResp.Cookies()))
	}
	cookie := loginResp.Cookies()[0]

	browserConnected := make(chan struct{}, 1)
	browserDisconnected := make(chan cgo.DisconnectedEvent, 4)
	browserClient := cgo.NewJsonClient(wsOrigin+"/api/realtime", cgo.Config{
		Header:            http.Header{"Cookie": {cookie.String()}},
		MinReconnectDelay: 50 * time.Millisecond,
		MaxReconnectDelay: 100 * time.Millisecond,
	})
	defer browserClient.Close()
	browserClient.OnConnected(func(_ cgo.ConnectedEvent) {
		select {
		case browserConnected <- struct{}{}:
		default:
		}
	})
	browserClient.OnDisconnected(func(e cgo.DisconnectedEvent) {
		select {
		case browserDisconnected <- e:
		default:
		}
	})
	if err := browserClient.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-browserConnected:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for browser Centrifuge connect")
	}

	// 3. Revoke the controller device and expect immediate terminal disconnect (3503).
	if err := phone.Do(t.Context(), http.MethodDelete, phone.SpacePath()+"/devices/"+phone.Membership.DeviceID, nil, nil); err != nil {
		t.Fatalf("revoke device: %v", err)
	}
	select {
	case ev := <-devDisconnected:
		if ev.Code != realtime.DisconnectRevoked.Code {
			t.Fatalf("expected device disconnect code %d, got %d (%s)", realtime.DisconnectRevoked.Code, ev.Code, ev.Reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected revoked device Centrifuge client to disconnect immediately")
	}

	// 4. Logout browser session and expect immediate terminal disconnect (3503).
	logoutReq, _ := http.NewRequest(http.MethodPost, api.URL+"/api/logout", nil)
	logoutReq.AddCookie(cookie)
	logoutResp, err := http.DefaultClient.Do(logoutReq)
	if err != nil {
		t.Fatal(err)
	}
	logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("logout failed: status=%d", logoutResp.StatusCode)
	}
	select {
	case ev := <-browserDisconnected:
		if ev.Code != realtime.DisconnectRevoked.Code {
			t.Fatalf("expected browser disconnect code %d, got %d (%s)", realtime.DisconnectRevoked.Code, ev.Code, ev.Reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected logged-out browser Centrifuge client to disconnect immediately")
	}
}

func TestHubRealtimeWorksScopeAccessLevelAndRequireApproval(t *testing.T) {
	h, api, phone, key, _ := setupHubParityFixture(t)
	var ownerUser string
	if err := h.db.QueryRow("SELECT user_id FROM devices WHERE space_id=? AND id=?", key.space, key.device).Scan(&ownerUser); err != nil {
		t.Fatal(err)
	}

	updateNode := func(level p.AccessLevel, requireApproval bool) {
		t.Helper()
		raw, _ := json.Marshal(p.NodeDescriptor{
			NodeID:                key.device,
			ProtocolVersion:       p.Version,
			MinCompatibleProtocol: p.Version,
			Features:              []string{p.FeaturePeer},
			AccessLevel:           level,
			RequireApproval:       requireApproval,
		})
		if _, err := h.db.Exec("UPDATE devices SET node=? WHERE space_id=? AND id=?", string(raw), key.space, key.device); err != nil {
			t.Fatal(err)
		}
	}

	var approved atomic.Bool
	gotQuery := make(chan string, 1)
	tunnel, closeTunnel := mountTunnelOwner(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/peer/v1/health":
			if r.Header.Get("X-Lever-Actor-Node") == phone.Membership.DeviceID && approved.Load() {
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "true")
				return
			}
			http.Error(w, "target device has not granted access", http.StatusForbidden)
		case "/peer/v1/events":
			select {
			case gotQuery <- r.URL.RawQuery:
			default:
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "id: 11\ndata: {\"type\":\"work-items\",\"sequence\":11,\"epoch\":\"ep-w\"}\n\n")
			_, _ = io.WriteString(w, "id: 12\ndata: {\"type\":\"script-decision\",\"sequence\":12,\"epoch\":\"ep-w\"}\n\n")
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer closeTunnel()

	h.mu.Lock()
	h.links[key] = &link{session: tunnel}
	h.mu.Unlock()
	t.Cleanup(func() {
		h.mu.Lock()
		delete(h.links, key)
		h.mu.Unlock()
	})

	devUID := hubRealtimeDeviceUserID(phone.Membership.SpaceID, ownerUser, phone.Membership.DeviceID)
	browserUID := hubRealtimeSessionUserID("", ownerUser, "sess-1")
	if _, err := h.db.Exec("INSERT INTO sessions(id,user_id,token,agent,expires) VALUES('sess-1',?,'tok','test',?)", ownerUser, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}

	// AccessChat allows overview but rejects works.
	updateNode(p.AccessChat, false)
	if !h.authorizeRealtime(t.Context(), devUID, realtime.NodeOverviewChannel(key.device)) {
		t.Fatal("expected AccessChat to allow overview")
	}
	if h.authorizeRealtime(t.Context(), devUID, realtime.NodeWorksChannel(key.device)) {
		t.Fatal("expected AccessChat to deny works")
	}

	// RequireApproval rejects unapproved device and browser session, allows approved device, and disables recovery history.
	updateNode(p.AccessWorkspace, true)
	if h.allowRealtimeRecovery(t.Context(), realtime.NodeOverviewChannel(key.device)) {
		t.Fatal("expected RequireApproval node to disable recovery history")
	}
	if h.authorizeRealtime(t.Context(), devUID, realtime.NodeOverviewChannel(key.device)) {
		t.Fatal("expected unapproved device to be denied when RequireApproval=true")
	}
	if h.authorizeRealtime(t.Context(), browserUID, realtime.NodeOverviewChannel(key.device)) {
		t.Fatal("expected browser session without controller ID to be denied when RequireApproval=true")
	}
	approved.Store(true)
	if !h.authorizeRealtime(t.Context(), devUID, realtime.NodeWorksChannel(key.device)) {
		t.Fatal("expected approved device to be allowed on works")
	}

	// Connect approved client and verify scope=all delivers work-items ONLY on :works (not :overview),
	// and script-decision is dropped from both.
	wsOrigin := "ws" + strings.TrimPrefix(api.URL, "http")
	client := cgo.NewJsonClient(wsOrigin+phone.SpacePath()+"/realtime", cgo.Config{
		MinReconnectDelay: 50 * time.Millisecond,
		MaxReconnectDelay: 100 * time.Millisecond,
		GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
			return realtime.SignDeviceToken(phone.Membership.Token, phone.Membership.SpaceID, phone.Key)
		},
	})
	defer client.Close()
	invalidated := make(chan uint32, 4)
	client.OnConnecting(func(e cgo.ConnectingEvent) {
		if e.Code == realtime.DisconnectInvalidated.Code {
			select {
			case invalidated <- e.Code:
			default:
			}
		}
	})
	_ = client.Connect()

	overviewCh := make(chan model.Event, 4)
	worksCh := make(chan model.Event, 4)
	ready := make(chan struct{}, 2)
	ovSub, _ := client.NewSubscription(realtime.NodeOverviewChannel(key.device))
	ovSub.OnSubscribed(func(_ cgo.SubscribedEvent) { ready <- struct{}{} })
	ovSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			overviewCh <- ev
		}
	})
	wkSub, _ := client.NewSubscription(realtime.NodeWorksChannel(key.device))
	wkSub.OnSubscribed(func(_ cgo.SubscribedEvent) { ready <- struct{}{} })
	wkSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			worksCh <- ev
		}
	})
	_ = ovSub.Subscribe()
	_ = wkSub.Subscribe()
	for range 2 {
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for overview/works subscriptions")
		}
	}

	bridgeCtx, bridgeCancel := context.WithCancel(t.Context())
	defer bridgeCancel()
	go h.bridgeNodeRealtime(bridgeCtx, key, ownerUser, &link{}, tunnel)

	select {
	case q := <-gotQuery:
		if !strings.Contains(q, "scope=all") {
			t.Fatalf("expected bridgeNodeRealtime query to contain scope=all, got %q", q)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for upstream /peer/v1/events request")
	}

	select {
	case ev := <-worksCh:
		if ev.Type != "work-items" {
			t.Fatalf("expected work-items on :works, got %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for work-items on :works")
	}

	select {
	case leaked := <-overviewCh:
		t.Fatalf("unexpected chat-less event leaked onto :overview: %+v", leaked)
	case <-time.After(150 * time.Millisecond):
	}

	// Policy invalidation clears approval cache and disconnects client with 3014.
	approved.Store(false)
	h.invalidateNodeRealtime(key.space, key.device, ownerUser, phone.Membership.DeviceID)
	select {
	case code := <-invalidated:
		if code != realtime.DisconnectInvalidated.Code {
			t.Fatalf("expected 3014 invalidate code, got %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected DisconnectInvalidated (3014) after policy invalidation")
	}
	if h.authorizeRealtime(t.Context(), devUID, realtime.NodeOverviewChannel(key.device)) {
		t.Fatal("expected approval cache to be cleared after invalidateNodeRealtime")
	}

	// Non-personal (team) spaces and unknown channel suffixes must never be authorized on node:* channels.
	if h.authorizeRealtime(t.Context(), devUID, "node:"+key.device+":unknown") {
		t.Fatal("expected unknown node channel suffix to be denied")
	}
	if _, err := h.db.Exec("UPDATE spaces SET kind='team' WHERE id=?", key.space); err != nil {
		t.Fatal(err)
	}
	if h.authorizeRealtime(t.Context(), devUID, realtime.NodeOverviewChannel(key.device)) {
		t.Fatal("expected team-space node:* subscription to be denied")
	}
}

func TestHubServeLinkEvictsSilentHostOnReadTimeout(t *testing.T) {
	origPulse, origRead := hubPulseInterval, hubLinkReadTimeout
	hubPulseInterval = 50 * time.Millisecond
	hubLinkReadTimeout = 180 * time.Millisecond
	t.Cleanup(func() {
		hubPulseInterval = origPulse
		hubLinkReadTimeout = origRead
	})

	h, _, _, key, _ := setupHubParityFixture(t)
	var ownerUser, tokenDigest string
	if err := h.db.QueryRow("SELECT user_id,token FROM devices WHERE space_id=? AND id=?", key.space, key.device).Scan(&ownerUser, &tokenDigest); err != nil {
		t.Fatal(err)
	}

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	hubSess, err := tunnelmux.NewSMUXClient(c1)
	if err != nil {
		t.Fatal(err)
	}
	defer hubSess.Close()
	hostSess, err := tunnelmux.NewSMUXServer(c2)
	if err != nil {
		t.Fatal(err)
	}
	defer hostSess.Close()

	hostAcceptErr := make(chan error, 1)
	go func() {
		st, err := hostSess.Accept()
		if err != nil {
			hostAcceptErr <- err
			return
		}
		defer st.Close()
		ctrl := tunnelmux.NewControlConn(st)
		// Drain incoming hello + pings without ever replying pong (simulating a
		// silently blackholed Host whose TCP socket has not yet RST).
		for {
			var f p.Frame
			if err := ctrl.ReadFrame(&f); err != nil {
				hostAcceptErr <- nil
				return
			}
		}
	}()

	ctrlStream, err := hubSess.OpenStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.serveLink(t.Context(), principal{
			user:   ownerUser,
			device: key.device,
			space:  key.space,
			token:  tokenDigest,
			role:   p.Executor,
		}, hubSess, tunnelmux.NewControlConn(ctrlStream))
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("expected serveLink to evict silent host promptly on hubLinkReadTimeout")
	}
	if h.online(key) {
		t.Fatal("expected silent host to be removed from h.links after read timeout")
	}
}
