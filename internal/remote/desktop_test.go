package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"lever/internal/app"
	"lever/internal/device"
	"lever/internal/lanclient"
	"lever/internal/multinode"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestDesktopPolicy(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := &Host{App: &app.App{Store: s}, ctx: t.Context()}
	h.loadDesktopPolicy()
	if st := h.DesktopStatus(t.Context()); st.Mode != "off" || st.Busy || st.Online || st.System {
		t.Fatal(st)
	}
	for _, policy := range []DesktopPolicy{{}, {Mode: "off", AllowPrivacy: true}, {Mode: "view", AllowPrivacy: true}, {Mode: "view", System: true}, {Mode: "view", LockOnDisconnect: true}, {Mode: "off", LockOnDisconnect: true}, {Mode: "off", Audio: true}, {Mode: "admin"}} {
		if h.SetDesktopPolicy(t.Context(), policy) == nil {
			t.Fatal("unexpected policy", policy)
		}
	}
	policy := DesktopPolicy{Mode: "control", Audio: true, System: true, LockOnDisconnect: true, AllowPrivacy: true}
	if err := h.SetDesktopPolicy(t.Context(), policy); err != nil {
		t.Fatal(err)
	}
	h.loadDesktopPolicy()
	if h.desktop.policy != policy {
		t.Fatal("settings did not persist")
	}
	for _, port := range []int{macScreenSharingPort, 3389} {
		for _, admin := range []bool{false, true} {
			if h.App.AuthorizePortAccess(t.Context(), admin, port, app.PortAccessTunnel).Allowed {
				t.Fatalf("system login granted generic port access to %d (admin=%t)", port, admin)
			}
		}
	}
	// DesktopShell sits behind the loopback HTTP server's token middleware.
	for _, headers := range []http.Header{{}, {"Cookie": {"lever_session=renderer"}}, {"Authorization": {"Bearer test"}, "Origin": {"http://127.0.0.1"}}} {
		req := httptest.NewRequest("GET", "/api/remote-desktop/shell", nil)
		req.Header = headers
		res := httptest.NewRecorder()
		h.DesktopShell(res, req)
		if res.Code != 403 {
			t.Fatal("browser could register as desktop shell", res.Code)
		}
	}
	for _, actor := range []peerActor{{}, {lan: &p.Grant{Via: "other"}}, {lan: &p.Grant{}, draining: true}, {lan: &p.Grant{}}} {
		q := peerRequest{host: h, actor: actor, policy: peerPolicy{level: p.AccessAdmin}}
		if _, err := q.desktopController(t.Context()); err == nil {
			t.Fatal("unexpected controller", actor)
		}
	}
	req := httptest.NewRequest("GET", "/peer/v1/remote-desktop/system", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Origin", "https://untrusted.invalid")
	q := peerRequest{host: h}
	if _, err := q.desktopSystem(httptest.NewRecorder(), req); err != os.ErrPermission {
		t.Fatal("system login accepted a browser origin")
	}
}

// Simulate only the local capture process. Both the LAN and web tests use
// the same authenticated signaling and disconnect paths as real controllers.
type desktopTestShell struct {
	t    *testing.T
	ctx  context.Context
	host *Host
	ws   *websocket.Conn
}

func attachTestDesktop(t *testing.T, ctx context.Context, h *Host) desktopTestShell {
	t.Helper()
	service := httptest.NewServer(http.HandlerFunc(h.DesktopShell))
	t.Cleanup(service.Close)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(service.URL, "http"), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer test"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return desktopTestShell{t, ctx, h, ws}
}
func (s desktopTestShell) read(kind string) desktopMessage {
	t, ctx, ws := s.t, s.ctx, s.ws

	t.Helper()
	msgCtx, done := context.WithTimeout(ctx, 4*time.Second)
	defer done()
	var msg desktopMessage
	if err := wsjson.Read(msgCtx, ws, &msg); err != nil {
		t.Fatal(kind, err)
	}
	if msg.Type != kind {
		t.Fatalf("got %s, want %s", msg.Type, kind)
	}
	return msg
}

func (s desktopTestShell) setCaps(locked bool) {
	t, ctx, h, ws := s.t, s.ctx, s.host, s.ws

	t.Helper()
	if err := wsjson.Write(ctx, ws, desktopMessage{Type: "status", Caps: &desktopCapabilities{Capture: true, Input: true, Locked: locked, Screens: 2, VirtualDisplay: true, PrivacySupported: true}}); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(time.Second); ; {
		h.desktop.mu.Lock()
		shell := h.desktop.shell
		ready := shell != nil && shell.caps.Capture && shell.caps.Locked == locked
		h.desktop.mu.Unlock()
		if ready {
			return
		}
		if time.Now().After(until) {
			t.Fatal("no capabilities")
		}
		time.Sleep(time.Millisecond)
	}
}

func (s desktopTestShell) startAnswer() <-chan desktopMessage {
	ctx, ws := s.ctx, s.ws

	ch := make(chan desktopMessage, 1)
	go func() {
		var m desktopMessage
		if err := wsjson.Read(ctx, ws, &m); err == nil {
			_ = wsjson.Write(ctx, ws, desktopMessage{Type: "answer", ID: m.ID, SDP: "test-answer", Frames: m.Frames})
		}
		ch <- m
	}()
	return ch
}

// Reuse the encrypted browser/relay fixture after the ephemeral controller
// has completed its handshake. A valid login alone is not a desktop grant.
func testWebDesktopAccess(t *testing.T, web *webE2EETestConn, host *Host, controller string) {
	t.Helper()
	if err := host.SetDesktopPolicy(t.Context(), DesktopPolicy{Mode: "control", AllowPrivacy: true}); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		level    string
		readOnly bool
		want     int
		mode     string
	}{
		{"workspace", false, 403, ""},
		{"admin", true, 200, "view"},
		{"admin", false, 200, "control"},
	} {
		if _, err := host.App.Store.DB.Exec("UPDATE remote_access SET level=?,read_only=?", tc.level, tc.readOnly); err != nil {
			t.Fatal(err)
		}
		head, body, _ := web.request(t, uint32(51+i), "GET", "/peer/v1/remote-desktop", nil, nil)
		var status DesktopStatus
		if head.Status != tc.want || (tc.want == 200 && (json.Unmarshal(body, &status) != nil || status.Mode != tc.mode || status.AllowPrivacy == tc.readOnly)) {
			t.Fatalf("desktop access over Web E2EE: %s/%v returned %d %q", tc.level, tc.readOnly, head.Status, status.Mode)
		}
	}
	head, body, _ := web.request(t, 54, "GET", "/host", nil, nil)
	var dev p.Device
	if head.Status != 200 || json.Unmarshal(body, &dev) != nil || dev.Node == nil || dev.Node.Supports(p.FeatureDesktop) != (host.desktop.systemPort != 0) {
		t.Fatal("incorrect encrypted browser desktop capability", head.Status)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	shell := attachTestDesktop(t, ctx, host)
	if shell.read("policy").Policy.Mode != "control" {
		t.Fatal("missing desktop grant")
	}
	shell.setCaps(false)
	prepare := func(streamID uint32, want int) string {
		t.Helper()
		head, body, _ := web.request(t, streamID, "POST", "/peer/v1/remote-desktop/prepare", nil, []byte("{}"))
		var prep struct {
			ID      string
			Screens int
		}
		if head.Status != 200 || json.Unmarshal(body, &prep) != nil || prep.ID == "" || prep.Screens != want {
			t.Fatalf("prepare status %d, got %d screens, want %d", head.Status, prep.Screens, want)
		}
		return prep.ID
	}
	if _, err := host.App.Store.DB.Exec("UPDATE remote_access SET read_only=1"); err != nil {
		t.Fatal(err)
	}
	prepare(61, 2)
	if _, err := host.App.Store.DB.Exec("UPDATE remote_access SET read_only=0"); err != nil {
		t.Fatal(err)
	}
	if err := host.SetDesktopPolicy(ctx, DesktopPolicy{Mode: "control"}); err != nil {
		t.Fatal(err)
	}
	shell.read("configure")
	prepare(62, 2)
	if err := host.SetDesktopPolicy(ctx, DesktopPolicy{Mode: "control", AllowPrivacy: true}); err != nil {
		t.Fatal(err)
	}
	shell.read("configure")
	id := prepare(55, 3)
	offer, _ := json.Marshal(map[string]any{"id": id, "sdp": "v=0\r\n", "frames": true})
	answer := shell.startAnswer()
	head, body, _ = web.request(t, 56, "POST", "/peer/v1/remote-desktop/offer", nil, offer)
	var reply desktopMessage
	if head.Status != 200 || json.Unmarshal(body, &reply) != nil || reply.SDP != "test-answer" || reply.ID != (<-answer).ID {
		t.Fatal("encrypted desktop negotiation failed", head.Status)
	}
	if !reply.Frames {
		t.Fatal("did not negotiate picture fallback")
	}
	refresh := func(streamID uint32, expected int) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"id": reply.ID})
		head, _, _ := web.request(t, streamID, "POST", "/peer/v1/remote-desktop/ice", nil, body)
		if head.Status != expected {
			t.Fatalf("ICE refresh status %d, want %d", head.Status, expected)
		}
	}
	refresh(57, 403)
	open, _ := json.Marshal(webE2EEWSOpen{Path: "/peer/v1/remote-desktop/stream"})
	web.send(t, webE2EEMuxFrame{typ: webE2EEFrameWSOpen, streamID: 58, payload: open})
	if ok := web.recv(t); ok.typ != webE2EEFrameWSOpenOK || ok.streamID != 58 {
		t.Fatal("stream open rejected", ok)
	}
	send := func(data string) {
		web.send(t, webE2EEMuxFrame{typ: webE2EEFrameWSFrame, flags: webE2EEFlagWSText, streamID: 58, payload: []byte(data)})
	}
	send(`{"id":"` + reply.ID + `"}`)
	channel := shell.read("stream")
	if channel.ID != reply.ID || channel.Channel == "" {
		t.Fatal("missing stream binding")
	}
	local := httptest.NewServer(http.HandlerFunc(host.DesktopShell))
	defer local.Close()
	dial := func(key string, allowed bool) *websocket.Conn {
		t.Helper()
		ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(local.URL, "http"), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer test"}, "X-Lever-Desktop-Stream": {key}}})
		if allowed && err != nil {
			t.Fatal(err)
		}
		if !allowed && (err == nil || resp == nil || resp.StatusCode != 403) {
			t.Fatal("invalid local stream key accepted")
		}
		return ws
	}
	dial("wrong", false)
	media := dial(channel.Channel, true)
	defer media.CloseNow()
	dial(channel.Channel, false)
	refresh(59, 200)
	if shell.read("ice").ID != reply.ID {
		t.Fatal("ICE renewal was not bound to this session")
	}
	refresh(60, 403)
	send(`{"type":"frame"}`)
	if typ, data, err := media.Read(ctx); err != nil || typ != websocket.MessageText || string(data) != `{"type":"frame"}` {
		t.Fatal("frame request not forwarded", err)
	}
	frame := bytes.Repeat([]byte{0xff, 0xd8, 0, 0x20}, 64<<10)
	if err := media.Write(ctx, websocket.MessageBinary, frame); err != nil {
		t.Fatal(err)
	}
	if msg := web.recv(t); msg.streamID != 58 || msg.flags != webE2EEFlagWSBinary || !bytes.Equal(msg.payload, frame) {
		t.Fatal("binary frame corrupted")
	}
	if _, err := host.App.Store.DB.Exec("UPDATE remote_trusted_controllers SET expires_at=1 WHERE controller=?", controller); err != nil {
		t.Fatal(err)
	}
	if shell.read("stop").ID != reply.ID || host.DesktopStatus(ctx).Busy {
		t.Fatal("live desktop survived browser session expiry")
	}
	if _, _, err := media.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("picture stream outlived its lease", err)
	}
	if msg := web.recv(t); msg.typ != webE2EEFrameWSClose || msg.streamID != 58 {
		t.Fatal("stream not closed")
	}
	// Expired temporary browser controller must fail peerPolicy and terminate the E2EE session with GOAWAY(4401).
	headRaw, _ := json.Marshal(webE2EEReqHead{Method: "GET", Path: "/peer/v1/remote-desktop"})
	web.send(t, webE2EEMuxFrame{typ: webE2EEFrameReqHead, flags: webE2EEFlagFIN, streamID: 57, payload: headRaw})
	gotGoAway := false
	for range 8 {
		f := web.recv(t)
		if f.typ == webE2EEFrameGoAway {
			var ga webE2EEGoAway
			if json.Unmarshal(f.payload, &ga) == nil && ga.Code == webE2EEGoAwayRevoked {
				gotGoAway = true
				break
			}
		}
	}
	if !gotGoAway {
		t.Fatal("expired temporary browser session did not terminate with GOAWAY(4401)")
	}
}

func TestDesktopDirectPairingAndRevocation(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	h := &Host{App: &app.App{Store: s}, ctx: ctx, configChanged: make(chan struct{}, 1), lanTickets: map[string]int64{}}
	h.loadDesktopPolicy()
	// Keep the test isolated from the actual OS login service.
	login, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer login.Close()
	h.desktop.systemPort = login.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			conn, err := login.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	defer func() { _, _ = h.syncLAN(false) }()
	ticket, err := h.Manage(ctx, Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	info, ok, err := p.ParseDirectPairLink(ticket.(LANTicketResult).Link)
	if err != nil || !ok {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	phone := p.PairInput{Identity: p.Identity{ID: p.NewID(), PublicKey: pub}, Name: "Paired phone", Role: p.Controller, Platform: "ios"}
	state, receipt, err := p.PairDirect(ctx, info, phone, key)
	if err != nil {
		t.Fatal(err)
	}
	client := &lanclient.Client{LoadGrant: func(string) string { return receipt.Grant }}
	update := func(query string) {
		t.Helper()
		if _, err := s.DB.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	call := func(route string, body any, want int) desktopMessage {
		t.Helper()
		method := "GET"
		var raw []byte
		if body != nil {
			method = "POST"
			raw, _ = json.Marshal(body)
		}
		resp, err := client.OpenPeer(ctx, state, s.DeviceID, method, "/peer/v1/remote-desktop"+route, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d, %s", method, route, resp.StatusCode, want, data)
		}
		var result desktopMessage
		if want == 200 && route != "/close" {
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			if route == "" {
				var st DesktopStatus
				if err := json.Unmarshal(data, &st); err != nil {
					t.Fatal(err)
				}
				result.Policy = &st.DesktopPolicy
				if st.Device != "" {
					t.Fatal("leaked controller identity")
				}
			}
		}
		return result
	}
	update("UPDATE remote_access SET level='workspace'")
	call("", nil, 403)
	call("/prepare", struct{}{}, 403)
	update("UPDATE remote_access SET level='admin'")
	owner := p.Membership{Hub: state.Membership.Hub, SpaceID: state.Membership.SpaceID, Role: p.Workstation}
	for _, via := range []bool{false, true} {
		probe := ctx
		if via {
			probe = context.WithValue(ctx, ingressKey{}, sshIngressIdentity{})
		}
		desc, err := h.descriptor(probe, owner)
		if err != nil || desc.Supports(p.FeatureDesktop) == via {
			t.Fatalf("incorrect desktop capability (via=%v): %v", via, err)
		}
	}
	call("/prepare", struct{}{}, 403)
	shell := attachTestDesktop(t, ctx, h)
	if shell.read("policy").Policy.Mode != "off" {
		t.Fatal("must be off by default")
	}
	call("/prepare", struct{}{}, 403)
	if err := h.SetDesktopPolicy(ctx, DesktopPolicy{Mode: "control", System: true, AllowPrivacy: true}); err != nil {
		t.Fatal(err)
	}
	shell.read("configure")
	call("/prepare", struct{}{}, 403)
	shell.setCaps(true)
	call("/prepare", struct{}{}, 423)
	node := multinode.New(multinode.Target{Info: p.Device{Identity: state.Membership.Hub}, LAN: &state}, client)
	node.Probe(ctx)
	var forwards multinode.MobilePortForwarder
	defer forwards.CloseAll()
	if _, err := forwards.StartSystem(node, s.DeviceID, 22); err == nil {
		t.Fatal("arbitrary system target accepted")
	}
	testSystem := func() {
		t.Helper()
		fwd, err := forwards.StartSystem(node, s.DeviceID, macScreenSharingPort)
		if err != nil {
			t.Fatal(err)
		}
		if !fwd.System || !device.IsInternalPort(fwd.LocalPort) {
			t.Fatal("login listener must not be shareable")
		}
		forwards.CloseForBackground()
		if open := forwards.List(); len(open) != 1 || open[0].ID != fwd.ID {
			t.Fatal("handoff to an external client closed its tunnel")
		}
		second, err := forwards.StartSystem(node, s.DeviceID, macScreenSharingPort)
		if err != nil || fwd != second {
			t.Fatal("duplicate forward")
		}
		endpoint := device.LoopbackHostPort("127.0.0.1", fwd.LocalPort)
		conn, err := net.DialTimeout("tcp4", endpoint, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		msg := shell.read("system")
		if _, err := conn.Write([]byte("echo")); err != nil {
			t.Fatal(err)
		}
		if err := wsjson.Write(ctx, shell.ws, desktopMessage{Type: "answer", ID: msg.ID}); err != nil {
			t.Fatal(err)
		}
		var buf [4]byte
		if _, err := io.ReadFull(conn, buf[:]); err != nil || string(buf[:]) != "echo" {
			t.Fatalf("login did not reach the fixed service: %v", err)
		}
		h.StopDesktop()
		if shell.read("stop").ID != msg.ID {
			t.Fatal("wrong system session stopped")
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Read(buf[:]); err == nil || os.IsTimeout(err) {
			t.Fatalf("system session survived host stop: %v", err)
		}
		forwards.StopNode(s.DeviceID)
		if len(forwards.List()) != 0 {
			t.Fatal("login forward survived unpair")
		}
	}
	testSystem()
	offer := func(id string, want int) desktopMessage {
		t.Helper()
		return call("/offer", map[string]string{"id": id, "sdp": "v=0\r\n"}, want)
	}
	offer("invalid", 423)
	shell.setCaps(false)
	offer("invalid", 409)
	prepare := func() string { return call("/prepare", struct{}{}, 200).ID }
	connect := func(id, mode string) string {
		t.Helper()
		ch := shell.startAnswer()
		answer := offer(id, 200)
		msg := <-ch
		if msg.Type != "offer" || msg.Policy == nil || msg.Policy.Mode != mode || msg.Policy.AllowPrivacy != (mode == "control") || msg.Device != phone.Name || answer.SDP != "test-answer" || answer.ID != msg.ID || answer.ID == id {
			t.Fatalf("unexpected offer or answer: %+v, %+v", msg, answer)
		}
		return answer.ID
	}
	id, next := prepare(), prepare()
	active := connect(id, "control")
	call("/prepare", struct{}{}, 409)
	offer(next, 409)
	call("/close", map[string]string{"id": next}, 200)
	if !h.DesktopStatus(ctx).Busy {
		t.Fatal("stale close killed active session")
	}
	update("UPDATE remote_access SET read_only=1")
	if shell.read("stop").ID != active {
		t.Fatal("policy downgrade did not close desktop")
	}
	if st := call("", nil, 200); st.Policy.Mode != "view" || st.Policy.System || st.Policy.AllowPrivacy {
		t.Fatal("read-only controller can control host")
	}
	call("/system", nil, 403)
	response, err := client.OpenPeer(ctx, state, s.DeviceID, "GET", "/peer/v1/remote-desktop/system", nil, http.Header{
		"Upgrade":               {"websocket"},
		"Connection":            {"Upgrade"},
		"Sec-Websocket-Key":     {"dGhlIHNhbXBsZSBub25jZQ=="},
		"Sec-Websocket-Version": {"13"},
	})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden || h.DesktopStatus(ctx).Busy {
		t.Fatal("read-only controller opened a system tunnel", response.StatusCode)
	}
	offer(id, 409)
	active = connect(next, "view")
	call("/close", map[string]string{"id": active}, 200)
	if shell.read("disconnect").ID != active {
		t.Fatal("controller close not relayed")
	}
	active = connect(prepare(), "view")
	h.StopDesktop()
	if shell.read("stop").ID != active {
		t.Fatal("local stop not relayed")
	}
	active = connect(prepare(), "view")
	update("DELETE FROM remote_trusted_controllers")
	if shell.read("stop").ID != active {
		t.Fatal("unpairing did not close desktop")
	}
	call("", nil, 403)
}

func TestDesktopStreamBoundToExistingLease(t *testing.T) {
	h := &Host{}
	b := &h.desktop
	b.shell = &desktopShell{caps: desktopCapabilities{Capture: true}, send: make(chan desktopMessage, 4)}
	actor := peerActor{device: "phone", lan: &p.Grant{Controller: p.Identity{PublicKey: []byte("paired")}}}
	s := &desktopSession{ctx: t.Context(), id: "session", actor: actor, readOnly: true}
	q := &peerRequest{host: h, actor: s.actor, policy: peerPolicy{level: p.AccessAdmin, readOnly: true}}
	for _, reason := range []string{"missing", "system", "id", "device", "key", "scope", "policy", "lock", "capture"} {
		b.active = s
		s.frames = true
		b.shell.caps = desktopCapabilities{Capture: true}
		q.actor = s.actor
		q.policy.readOnly = true
		id := s.id
		switch reason {
		case "missing":
			b.active = nil
		case "system":
			s.frames = false
		case "id":
			id = "stale"
		case "device":
			q.actor.device = "other"
		case "key":
			q.actor.lan = &p.Grant{Controller: p.Identity{PublicKey: []byte("replacement")}}
		case "scope":
			q.actor.scope.SpaceID = "other"
		case "policy":
			q.policy.readOnly = false
		case "lock":
			b.shell.caps.Locked = true
		case "capture":
			b.shell.caps.Capture = false
		}
		if q.attachStream(id) != nil {
			t.Fatalf("accepted %s", reason)
		}
	}
	b.shell.caps.Capture = true
	first := q.attachStream(s.id)
	second := q.attachStream(s.id)
	if first == nil || second == nil || first.ctx.Err() == nil || second.ctx.Err() != nil {
		t.Fatal("stream replacement did not fence the old connection")
	}
	second.cancel()
}

func TestDesktopReturnFromSystemLogin(t *testing.T) {
	owner := peerActor{device: "phone", lan: &p.Grant{Controller: p.Identity{PublicKey: []byte("paired")}}}
	other := owner
	other.device = "tablet"
	h := &Host{}
	b := &h.desktop
	b.systemPort = macScreenSharingPort
	b.policy = DesktopPolicy{Mode: "control", System: true}
	b.active = &desktopSession{actor: owner, startedLocked: true, systemReady: true}
	b.shell = &desktopShell{caps: desktopCapabilities{Locked: true, Capture: true}}
	check := func(want bool) {
		t.Helper()
		if got := h.desktopStatus(t.Context(), &owner).ResumeDesktop; got != want {
			t.Fatalf("resume desktop = %t, want %t", got, want)
		}
		if h.DesktopStatus(t.Context()).ResumeDesktop || h.desktopStatus(t.Context(), &other).ResumeDesktop {
			t.Fatal("other device received handoff")
		}
	}
	check(false)
	b.shell.caps.Locked = false
	check(true)
	b.shell.caps.Capture = false
	check(false)
	b.shell.caps.Capture = true
	b.active.startedLocked = false
	check(false)
	b.active.startedLocked = true
	b.active.systemReady = false
	check(false)
	b.active.systemReady = true
	b.systemPort = 3389
	check(false)
}
