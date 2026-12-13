package remote

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/app"
	"lever/internal/lanclient"
	"lever/internal/model"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestLANPrivateSelectionAndSharedReceipt(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := &Host{App: &app.App{Store: s}}
	ctx := t.Context()
	hp, hk, _ := ed25519.GenerateKey(rand.Reader)
	cp, ck, _ := ed25519.GenerateKey(rand.Reader)
	m := p.Membership{Hub: p.Identity{ID: p.NewID(), PublicKey: hp}, DeviceID: s.DeviceID, SpaceID: p.NewID(), SpaceKind: "personal", UserID: p.NewID(), Role: p.Workstation, Token: p.Token()}
	g := p.Grant{HubID: m.Hub.ID, SpaceID: m.SpaceID, Controller: p.Identity{ID: p.NewID(), PublicKey: cp}, Host: p.Identity{ID: s.DeviceID, PublicKey: hp}, UserID: m.UserID, Policy: 7, Expires: time.Now().Add(4 * time.Minute).Unix()}
	scope := model.SharedScope{HubID: m.Hub.ID, SpaceID: m.SpaceID}
	privateID, sharedID := p.NewID(), p.NewID()
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO remote_memberships(hub,space,origin,credential,epoch,policy,lan,expose_all) VALUES(?,?,?,?,?,7,1,1)", m.Hub.ID, m.SpaceID, "http://127.0.0.1", store.JSON(m), p.NewID()); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,'chat',0,0)", m.Hub.ID, m.SpaceID); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('test-agent',?)", store.JSON(model.Agent{ID: "test-agent", Name: "A"})); err != nil {
			return err
		}
		for _, c := range []model.Chat{{ID: privateID, Title: "offline-only"}, {ID: sharedID, Title: "shared", SharedScope: &scope}} {
			c.AgentID = "test-agent"
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", c.ID, c.AgentID, store.JSON(c)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	token := p.IssueGrant(g, hk)
	call := func(method, path string, body []byte, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		p.Sign(r, token, ck, body)
		w := httptest.NewRecorder()
		h.ServeLAN(w, r)
		if w.Code != status {
			t.Fatalf("%s %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	if b := call("GET", "/peer/v1/overview", nil, 200); !bytes.Contains(b, []byte(sharedID)) {
		t.Fatalf("peer overview missing shared chat: %s", b)
	}
	// Legacy non-/peer/v1 resource endpoints are removed and must return 404.
	call("POST", "/commands", []byte(`{}`), 404)
	call("GET", "/composer-meta", nil, 404)
	call("POST", "/read", []byte(`{}`), 404)
	call("POST", "/attachments", []byte(`{}`), 404)
	if _, err = s.DB.Exec("UPDATE remote_memberships SET policy=8"); err != nil {
		t.Fatal(err)
	}
	call("GET", "/peer/v1/overview", nil, 403)
	g.Policy = 8
	g.Expires = time.Now().Add(-24 * time.Hour).Unix()
	token = p.IssueGrant(g, hk)
	call("GET", "/peer/v1/overview", nil, 403)
	if _, err = s.DB.Exec("INSERT INTO remote_trusted_controllers VALUES(?,?,?,?,?)", m.Hub.ID, m.SpaceID, g.Controller.ID, []byte(cp), "phone"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec("UPDATE remote_access SET confirm=0 WHERE hub=? AND space=?", m.Hub.ID, m.SpaceID); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/peer/v1/overview", nil)
	p.Sign(r, token, ck, nil)
	for _, want := range []int{200, 403} {
		w := httptest.NewRecorder()
		h.ServeLAN(w, r)
		if w.Code != want {
			t.Fatal("replayed proof", w.Code, want)
		}
	}
	if _, err = s.DB.Exec("DELETE FROM remote_trusted_controllers"); err != nil {
		t.Fatal(err)
	}
	call("GET", "/peer/v1/overview", nil, 403)
}

func TestDirectLANPairingWithoutHub(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := &Host{App: &app.App{Store: s}, configChanged: make(chan struct{}, 1), lanTickets: map[string]int64{}}
	defer func() { _, _ = h.syncLAN(false) }()
	ctx := t.Context()

	// Create an existing local Agent and an existing local (non-shared) desktop Chat before pairing.
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('agent-local',?)", store.JSON(model.Agent{ID: "agent-local", Name: "Local Coder"})); err != nil {
			return err
		}
		chat := model.Chat{ID: "chat-local", AgentID: "agent-local", Title: "MacBook 本地历史对话"}
		_, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Issue a direct LAN pairing ticket with ZERO Hub configured.
	rawTicket, err := h.Manage(ctx, Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	ticket := rawTicket.(LANTicketResult)
	if ticket.Link == "" || ticket.LAN == "" || ticket.Code == "" {
		t.Fatalf("incomplete direct LAN ticket: %+v", ticket)
	}

	// 2. Parse the QR link and pair directly over TLS 1.3 without any Hub.
	params, isDirect, err := p.ParseDirectPairLink(ticket.Link)
	if err != nil || !isDirect {
		t.Fatalf("ParseDirectPairLink failed: isDirect=%v err=%v", isDirect, err)
	}
	phonePub, phoneKey, _ := ed25519.GenerateKey(rand.Reader)
	phoneID := p.NewID()
	phone := p.PairInput{
		Identity: p.Identity{ID: phoneID, PublicKey: phonePub},
		Name:     "iPhone 16",
		Platform: "ios",
		Role:     p.Controller,
	}
	st, receipt, err := p.PairDirect(ctx, params, phone, phoneKey)
	if err != nil {
		t.Fatalf("PairDirect failed: %v", err)
	}
	if !st.IsDirect() || receipt.Grant == "" || receipt.Host.ID != s.DeviceID {
		t.Fatalf("unexpected direct pairing result: st=%+v receipt=%+v", st, receipt)
	}

	// 3. Reusing the one-time code must be rejected.
	_, _, err = p.PairDirect(ctx, params, phone, phoneKey)
	var failure *p.HTTPError
	if !errors.As(err, &failure) || failure.Status != http.StatusForbidden {
		t.Fatalf("expected a forbidden response for the reused ticket, got %v", err)
	}
	if !strings.Contains(err.Error(), "局域网配对") || strings.Contains(err.Error(), "Hub") {
		t.Fatalf("expected a LAN pairing error for the reused ticket, got %v", err)
	}

	// 4. Read host info and peer_v1 overview (auto-exposed agents and local desktop chats) directly over LAN.
	grants := map[string]string{
		st.Membership.Hub.ID + "/" + st.Membership.SpaceID + "/" + st.Membership.DeviceID + "/" + s.DeviceID: receipt.Grant,
	}
	client := &lanclient.Client{
		LoadGrant: func(key string) string { return grants[key] },
	}
	hostDev, err := client.HostInfo(ctx, st, s.DeviceID)
	if err != nil || !hostDev.Online || hostDev.ID != s.DeviceID {
		t.Fatalf("HostInfo failed: %+v err=%v", hostDev, err)
	}
	resp, err := client.OpenPeer(ctx, st, s.DeviceID, "GET", "/peer/v1/overview", nil, nil)
	if err != nil {
		t.Fatalf("direct peer overview failed: err=%v", err)
	}
	overRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(overRaw, []byte("agent-local")) || !bytes.Contains(overRaw, []byte("chat-local")) {
		t.Fatalf("direct peer overview missing auto-exposed agent/chat: status=%d body=%s", resp.StatusCode, overRaw)
	}

	// Re-pairing the same phone with a fresh ticket succeeds idempotently.
	ticket, err = h.IssueLANTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	params, _, err = p.ParseDirectPairLink(ticket.Link)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = p.PairDirect(ctx, params, phone, phoneKey); err != nil {
		t.Fatal(err)
	}

	// Temporarily disabling LAN must reject without flagging the pairing as revoked.
	if _, err := s.DB.Exec("UPDATE remote_memberships SET lan=0 WHERE hub=? AND space=?", ticket.Scope.HubID, ticket.Scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	if _, err := client.HostInfo(ctx, st, s.DeviceID); !errors.As(err, &failure) || failure.Status != http.StatusForbidden || failure.Revoked {
		t.Fatalf("expected non-revoked 403 when LAN disabled, got %v", err)
	}
	if _, err := s.DB.Exec("UPDATE remote_memberships SET lan=1 WHERE hub=? AND space=?", ticket.Scope.HubID, ticket.Scope.SpaceID); err != nil {
		t.Fatal(err)
	}

	// Revoking trust on the Host immediately revokes direct LAN access with an authoritative revoked marker.
	if _, err := h.Manage(ctx, Management{Action: "untrust", Scope: ticket.Scope, ControllerID: phoneID}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.HostInfo(ctx, st, s.DeviceID); !errors.As(err, &failure) || failure.Status != http.StatusForbidden || !failure.Revoked {
		t.Fatalf("expected revoked 403 after untrust, got %v", err)
	}
}

func TestDirectLANReadStateBidirectionalSync(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := &app.App{Store: s}
	h := &Host{App: a}
	ctx := t.Context()
	defer h.syncLAN(false)

	err = s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('agent-sync',?)", store.JSON(model.Agent{ID: "agent-sync", Name: "代码搭档"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES('chat-sync','agent-sync',?)", store.JSON(model.Chat{ID: "chat-sync", AgentID: "agent-sync", Title: "主对话"})); err != nil {
			return err
		}
		mainActivity := store.JSON(model.Conversation{ID: "sess-main", ChatID: "chat-sync", AgentID: "agent-sync", Kind: "main", Title: "主对话", Preview: "桌面已读的回复", MessageAt: "2026-11-26T10:00:00Z", UnreadSequence: 42})
		topicActivity := store.JSON(model.Conversation{ID: "sess-topic", ChatID: "chat-sync", AgentID: "agent-sync", Kind: "topic", Title: "修复导出冲突", Preview: "等待审批命令", MessageAt: "2026-11-26T10:01:00Z", UnreadSequence: 55})
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-main','chat-sync','main',?,?)",
			store.JSON(model.Session{ID: "sess-main", ChatID: "chat-sync", AgentID: "agent-sync", Kind: "main"}), mainActivity); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-topic','chat-sync','topic',?,?)",
			store.JSON(model.Session{ID: "sess-topic", ChatID: "chat-sync", AgentID: "agent-sync", Kind: "topic", Title: "修复导出冲突"}), topicActivity); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES('run-t1','sess-topic','chat-sync','agent-sync','cmd-1','h1','waiting_user',?)",
			store.JSON(model.Run{ID: "run-t1", SessionID: "sess-topic", ChatID: "chat-sync", AgentID: "agent-sync", Status: "waiting_user", Input: "跑 race 测试"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO requests(id,run_id,chat_id,status,data) VALUES('req-1','run-t1','chat-sync','pending',?)",
			store.JSON(model.Request{ID: "req-1", RunID: "run-t1", ChatID: "chat-sync", SessionID: "sess-topic", Status: "pending", Kind: "approval", Title: "go test -race"})); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Desktop reads main session -> persisted in Host SQLite.
	if err := a.MarkSessionsRead(ctx, []model.ReadMark{{SessionID: "sess-main", Sequence: 42}}); err != nil {
		t.Fatal(err)
	}

	ticket, err := h.IssueLANTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	params, _, err := p.ParseDirectPairLink(ticket.Link)
	if err != nil {
		t.Fatal(err)
	}
	phonePub, phoneKey, _ := ed25519.GenerateKey(rand.Reader)
	st, receipt, err := p.PairDirect(ctx, params, p.PairInput{
		Identity: p.Identity{ID: p.NewID(), PublicKey: phonePub},
		Name:     "iPhone",
		Platform: "ios",
		Role:     p.Controller,
	}, phoneKey)
	if err != nil {
		t.Fatal(err)
	}
	grants := map[string]string{
		st.Membership.Hub.ID + "/" + st.Membership.SpaceID + "/" + st.Membership.DeviceID + "/" + s.DeviceID: receipt.Grant,
	}
	client := &lanclient.Client{LoadGrant: func(key string) string { return grants[key] }}

	// 1. Mobile fetches peer_v1 overview?progress=1: main session must already be read (42==42), topic must carry enriched active progress.
	overResp, err := client.OpenPeer(ctx, st, s.DeviceID, "GET", "/peer/v1/overview?progress=1", nil, nil)
	if err != nil || overResp.StatusCode != 200 {
		t.Fatalf("peer overview failed: err=%v resp=%v", err, overResp)
	}
	overRaw, _ := io.ReadAll(overResp.Body)
	overResp.Body.Close()
	var over p.NodeOverview
	if err := json.Unmarshal(overRaw, &over); err != nil {
		t.Fatal(err)
	}
	byID := map[string]model.Conversation{}
	for _, c := range over.Conversations {
		byID[c.ID] = c
	}
	if byID["sess-main"].ReadSequence != 42 || byID["sess-main"].Preview != "桌面已读的回复" {
		t.Fatalf("desktop read state did not propagate to mobile: %+v", byID["sess-main"])
	}
	topicRec := byID["sess-topic"]
	if topicRec.ReadSequence != 0 || over.ActiveRuns == nil || len(*over.ActiveRuns) != 1 || (*over.ActiveRuns)[0].PendingCount != 1 || (*over.ActiveRuns)[0].Status != "waiting_user" {
		t.Fatalf("unexpected enriched topic projection: topic=%+v activeRuns=%+v", topicRec, over.ActiveRuns)
	}

	// 2. Mobile marks topic read via /peer/v1/sessions/read (sending oversized cursor) -> Host clamps to unreadSequence (55) and syncs back to desktop.
	body, _ := json.Marshal(p.ReadSync{Items: []p.ReadMark{{SessionID: "sess-topic", Sequence: 999999}}})
	readResp, err := client.OpenPeer(ctx, st, s.DeviceID, "POST", "/peer/v1/sessions/read", body, nil)
	if err != nil {
		t.Fatalf("mobile LAN read sync failed: err=%v", err)
	}
	readResp.Body.Close()
	if readResp.StatusCode != 200 {
		t.Fatalf("mobile LAN read sync status: %d", readResp.StatusCode)
	}
	var syncedSeq int64
	if err := s.DB.QueryRow("SELECT coalesce(json_extract(activity,'$.readSequence'),0) FROM sessions WHERE id='sess-topic'").Scan(&syncedSeq); err != nil {
		t.Fatal(err)
	}
	if syncedSeq != 55 {
		t.Fatalf("expected Host readSequence clamped to 55, got %d", syncedSeq)
	}
}

func TestSyncLANRefreshesStaleIPAndDeadBonjour(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := &Host{App: &app.App{Store: s}, configChanged: make(chan struct{}, 1), lanTickets: map[string]int64{}}
	defer func() { _, _ = h.syncLAN(false) }()

	addr1, err := h.syncLAN(true)
	if err != nil {
		t.Skipf("no non-loopback LAN IP available in test environment: %v", err)
	}
	if addr1 == "" {
		t.Fatal("expected initial LAN address")
	}

	// Simulate the host having started on a previous subnet and its Bonjour handle closing.
	h.lanMu.Lock()
	if h.lan.mdns != nil {
		_ = h.lan.mdns.Close()
	}
	h.lan.ips = []string{"192.0.2.1"}
	h.lan.addr = "192.0.2.1:" + strconv.Itoa(h.lan.port)
	h.mu.Lock()
	h.lanAddr = h.lan.addr
	h.mu.Unlock()
	origHTTP := h.lan.http
	h.lanMu.Unlock()

	addr2, err := h.syncLAN(true)
	if err != nil {
		t.Fatalf("syncLAN refresh failed: %v", err)
	}
	if addr2 != addr1 {
		t.Fatalf("expected refreshed addr %q, got %q", addr1, addr2)
	}
	h.lanMu.Lock()
	sameHTTP := h.lan.http == origHTTP
	hasMDNS := h.lan.mdns != nil
	h.lanMu.Unlock()
	if !sameHTTP {
		t.Fatal("refreshLANLocked should preserve the existing TCP/TLS listener")
	}
	if !hasMDNS {
		t.Fatal("expected Bonjour advertisement to be re-registered")
	}
}

func TestLANListenerUsesPreferredOrPersistedPort(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := &Host{App: &app.App{Store: s}, configChanged: make(chan struct{}, 1), lanTickets: map[string]int64{}}

	// Occupy DefaultLANPort if free so we deterministically exercise persisted fallback port reuse.
	blocker, blockErr := net.Listen("tcp", ":"+strconv.Itoa(p.DefaultLANPort))
	if blockErr == nil {
		defer blocker.Close()
	}

	addr1, err := h.syncLAN(true)
	if err != nil {
		t.Skipf("no non-loopback LAN IP available in test environment: %v", err)
	}
	_, port1, err := net.SplitHostPort(addr1)
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", addr1, err)
	}
	var persisted string
	if err := s.DB.QueryRow("SELECT value FROM settings WHERE key=?", lanListenPortSetting).Scan(&persisted); err != nil {
		t.Fatalf("expected persisted lan_listen_port setting: %v", err)
	}
	if persisted != port1 {
		t.Fatalf("persisted port = %q, want %q", persisted, port1)
	}

	// Stop and restart on the same store: should rebind the exact same persisted port.
	_, _ = h.syncLAN(false)
	addr2, err := h.syncLAN(true)
	if err != nil {
		t.Fatalf("second syncLAN failed: %v", err)
	}
	defer func() { _, _ = h.syncLAN(false) }()
	_, port2, _ := net.SplitHostPort(addr2)
	if port2 != port1 {
		t.Fatalf("restarted LAN port = %q, want persisted %q", port2, port1)
	}

	// Descriptor includes LANAddrs only when m.lan=1.
	scope, _, err := h.ensureDirectScope(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := h.descriptor(t.Context(), p.Membership{Hub: p.Identity{ID: scope.HubID}, SpaceID: scope.SpaceID, Role: p.Workstation})
	if err != nil {
		t.Fatal(err)
	}
	if len(desc.LANAddrs) == 0 || desc.LANAddrs[0] != addr2 {
		t.Fatalf("descriptor.LANAddrs = %v, want first %q", desc.LANAddrs, addr2)
	}
	if _, err := s.DB.Exec("UPDATE remote_memberships SET lan=0 WHERE hub=? AND space=?", scope.HubID, scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	descOff, err := h.descriptor(t.Context(), p.Membership{Hub: p.Identity{ID: scope.HubID}, SpaceID: scope.SpaceID, Role: p.Workstation})
	if err != nil {
		t.Fatal(err)
	}
	if len(descOff.LANAddrs) != 0 {
		t.Fatalf("descriptor.LANAddrs should be empty when lan=0, got %v", descOff.LANAddrs)
	}
}

func TestDirectLANCentrifugeRealtimeTokenAuth(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := &Host{
		App:           &app.App{Store: s},
		ctx:           t.Context(),
		configChanged: make(chan struct{}, 1),
		lanTickets:    map[string]int64{},
		listenAddr:    "127.0.0.1:0",
	}
	defer func() {
		_, _ = h.syncLAN(false)
		h.closePeerRealtime()
	}()
	ctx := t.Context()

	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('agent-lan',?)", store.JSON(model.Agent{ID: "agent-lan", Name: "LAN Coder"})); err != nil {
			return err
		}
		chat := model.Chat{ID: "chat-lan", AgentID: "agent-lan", Title: "Direct LAN Chat"}
		_, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	ticket, err := h.IssueLANTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	params, isDirect, err := p.ParseDirectPairLink(ticket.Link)
	if err != nil || !isDirect {
		t.Fatalf("ParseDirectPairLink: isDirect=%v err=%v", isDirect, err)
	}
	phonePub, phoneKey, _ := ed25519.GenerateKey(rand.Reader)
	phone := p.PairInput{
		Identity: p.Identity{ID: p.NewID(), PublicKey: phonePub},
		Name:     "iPhone Test",
		Platform: "ios",
		Role:     p.Controller,
	}
	st, receipt, err := p.PairDirect(ctx, params, phone, phoneKey)
	if err != nil {
		t.Fatalf("PairDirect: %v", err)
	}
	st.DirectGrant = receipt.Grant

	lan := &lanclient.Client{}
	target, err := lan.DirectRealtimeTarget(ctx, st, s.DeviceID)
	if err != nil {
		t.Fatalf("DirectRealtimeTarget: %v", err)
	}

	// 1. Connect real centrifuge-go client with per-connect Ed25519 LANToken.
	var firstToken string
	client := cgo.NewJsonClient(target.URL, cgo.Config{
		TLSConfig:         target.TLSConfig,
		NetDialContext:    target.DialContext,
		MinReconnectDelay: 50 * time.Millisecond,
		MaxReconnectDelay: 200 * time.Millisecond,
		GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
			tok, err := realtime.SignLANToken(target.Grant, st.Key)
			if err == nil && firstToken == "" {
				firstToken = tok
			}
			return tok, err
		},
	})
	defer client.Close()

	disconnected := make(chan cgo.DisconnectedEvent, 4)
	client.OnDisconnected(func(e cgo.DisconnectedEvent) {
		select {
		case disconnected <- e:
		default:
		}
	})
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}

	chatSub, err := client.NewSubscription(realtime.NodeChatChannel(s.DeviceID, "chat-lan"))
	if err != nil {
		t.Fatal(err)
	}
	subReady := make(chan struct{}, 1)
	chatPubs := make(chan model.Event, 8)
	chatSub.OnSubscribed(func(_ cgo.SubscribedEvent) {
		select {
		case subReady <- struct{}{}:
		default:
		}
	})
	chatSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			chatPubs <- ev
		}
	})
	if err := chatSub.Subscribe(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-subReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for LAN centrifuge chat subscription")
	}

	// 2. Verify SQLite committed event streams through Host Centrifuge to LAN client.
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES('sess-lan','chat-lan','main',?)", store.JSON(model.Session{ID: "sess-lan", ChatID: "chat-lan", AgentID: "agent-lan", Kind: "main"})); err != nil {
			return err
		}
		run := model.Run{ID: "run-lan-1", AgentID: "agent-lan", ChatID: "chat-lan", SessionID: "sess-lan", Status: "running"}
		if err := store.InsertRun(tx, &run, "cmd-lan-1", "hash-lan-1"); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "run", ChatID: "chat-lan", RunID: "run-lan-1"})
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-chatPubs:
		if ev.Type != "run" || ev.RunID != "run-lan-1" || ev.NodeID != s.DeviceID {
			t.Fatalf("unexpected LAN chat event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for LAN chat publication")
	}

	// 3. Replaying the exact same single-use LANToken nonce must be rejected.
	if firstToken == "" {
		t.Fatal("expected firstToken to be recorded")
	}
	if _, err := h.authenticateLANRealtimeToken(ctx, firstToken); err == nil {
		t.Fatal("expected replayed LANToken nonce to be rejected")
	}

	// 4. Untrusting the controller disconnects the active Centrifuge client and blocks new tokens.
	if _, err := s.DB.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?", s.DeviceID, s.DeviceID, st.Membership.DeviceID); err != nil {
		t.Fatal(err)
	}
	h.disconnectPeerRealtime(s.DeviceID, s.DeviceID, st.Membership.DeviceID)
	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("expected active LAN realtime client to disconnect on untrust")
	}
	freshToken, err := realtime.SignLANToken(target.Grant, st.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.authenticateLANRealtimeToken(ctx, freshToken); err == nil {
		t.Fatal("expected revoked controller LANToken to be rejected")
	}
}

func TestLANRealtimeEnforcesScopeSanitizationAndInvalidation(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := &Host{
		App:           &app.App{Store: s},
		ctx:           t.Context(),
		configChanged: make(chan struct{}, 1),
		lanTickets:    map[string]int64{},
		listenAddr:    "127.0.0.1:0",
	}
	defer func() {
		_, _ = h.syncLAN(false)
		h.closePeerRealtime()
	}()
	ctx := t.Context()

	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('agent-vis',?)", store.JSON(model.Agent{ID: "agent-vis", Name: "Visible"})); err != nil {
			return err
		}
		vis := model.Chat{ID: "chat-vis", AgentID: "agent-vis", Title: "Visible Chat"}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", vis.ID, vis.AgentID, store.JSON(vis)); err != nil {
			return err
		}
		priv := model.Chat{ID: "chat-local", AgentID: "agent-vis", Title: "Secret Local", LocalOnly: true}
		_, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", priv.ID, priv.AgentID, store.JSON(priv))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	ticket, err := h.IssueLANTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("UPDATE remote_access SET level='chat' WHERE hub=? AND space=?", s.DeviceID, s.DeviceID); err != nil {
		t.Fatal(err)
	}
	params, _, err := p.ParseDirectPairLink(ticket.Link)
	if err != nil {
		t.Fatal(err)
	}
	phonePub, phoneKey, _ := ed25519.GenerateKey(rand.Reader)
	st, receipt, err := p.PairDirect(ctx, params, p.PairInput{
		Identity: p.Identity{ID: p.NewID(), PublicKey: phonePub},
		Name:     "ChatOnlyPhone",
		Platform: "ios",
		Role:     p.Controller,
	}, phoneKey)
	if err != nil {
		t.Fatal(err)
	}
	st.DirectGrant = receipt.Grant

	lan := &lanclient.Client{}
	target, err := lan.DirectRealtimeTarget(ctx, st, s.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(target.URL, "hub=") || !strings.Contains(target.URL, "space=") {
		t.Fatalf("expected scope query params in LAN realtime URL, got %q", target.URL)
	}

	client := cgo.NewJsonClient(target.URL, cgo.Config{
		TLSConfig:         target.TLSConfig,
		NetDialContext:    target.DialContext,
		MinReconnectDelay: 50 * time.Millisecond,
		MaxReconnectDelay: 150 * time.Millisecond,
		GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
			return realtime.SignLANToken(target.Grant, st.Key)
		},
	})
	defer client.Close()
	invalidated := make(chan struct{}, 4)
	client.OnConnecting(func(e cgo.ConnectingEvent) {
		if e.Code == realtime.DisconnectInvalidated.Code {
			select {
			case invalidated <- struct{}{}:
			default:
			}
		}
	})
	_ = client.Connect()

	// AccessChat must be denied :works.
	worksErr := make(chan cgo.SubscriptionErrorEvent, 1)
	worksSub, _ := client.NewSubscription(realtime.NodeWorksChannel(s.DeviceID))
	worksSub.OnError(func(e cgo.SubscriptionErrorEvent) {
		select {
		case worksErr <- e:
		default:
		}
	})
	_ = worksSub.Subscribe()
	select {
	case <-worksErr:
	case <-time.After(3 * time.Second):
		t.Fatal("expected AccessChat subscription to :works to be rejected")
	}

	// Subscribe to :overview and visible :chat.
	ready := make(chan struct{}, 2)
	overviewPubs := make(chan model.Event, 8)
	chatPubs := make(chan model.Event, 8)
	ovSub, _ := client.NewSubscription(realtime.NodeOverviewChannel(s.DeviceID))
	ovSub.OnSubscribed(func(_ cgo.SubscribedEvent) { ready <- struct{}{} })
	ovSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			overviewPubs <- ev
		}
	})
	chSub, _ := client.NewSubscription(realtime.NodeChatChannel(s.DeviceID, "chat-vis"))
	chSub.OnSubscribed(func(_ cgo.SubscribedEvent) { ready <- struct{}{} })
	chSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			chatPubs <- ev
		}
	})
	_ = ovSub.Subscribe()
	_ = chSub.Subscribe()
	for range 2 {
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for LAN subscriptions")
		}
	}

	// Emit localOnly chat run, admin script-decision, work-items, and a visible run with sensitive fields.
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		for _, pair := range [][2]string{{"sess-local", "chat-local"}, {"sess-vis", "chat-vis"}} {
			if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,'main',?)",
				pair[0], pair[1], store.JSON(model.Session{ID: pair[0], ChatID: pair[1], AgentID: "agent-vis", Kind: "main"})); err != nil {
				return err
			}
		}
		privRun := model.Run{ID: "run-priv", AgentID: "agent-vis", ChatID: "chat-local", SessionID: "sess-local", Status: "running", Input: "top secret"}
		if err := store.InsertRun(tx, &privRun, "cmd-priv", "hash-priv"); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "run", ChatID: "chat-local", RunID: "run-priv"}); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "script-decision"}); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "work-items"}); err != nil {
			return err
		}
		visRun := model.Run{
			ID:             "run-vis",
			AgentID:        "agent-vis",
			ChatID:         "chat-vis",
			SessionID:      "sess-vis",
			Status:         "running",
			ChannelPrompt:  "secret prompt",
			ChannelContext: "secret ctx",
			ScopePaths:     []string{"/private/repo"},
		}
		if err := store.InsertRun(tx, &visRun, "cmd-vis", "hash-vis"); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "run", ChatID: "chat-vis", RunID: "run-vis"})
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case ev := <-chatPubs:
		if ev.Run == nil || ev.Run.ID != "run-vis" {
			t.Fatalf("unexpected visible chat event: %+v", ev)
		}
		if ev.Run.ChannelPrompt != "" || ev.Run.ChannelContext != "" || len(ev.Run.ScopePaths) != 0 {
			t.Fatalf("expected peerRun to sanitize run fields, got %+v", ev.Run)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for visible chat event")
	}

	select {
	case ev := <-overviewPubs:
		if ev.ChatID != "chat-vis" || ev.RunID != "run-vis" {
			t.Fatalf("leaked non-visible or chat-less event onto :overview: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for visible overview signal")
	}

	// Scope invalidation disconnects active client with DisconnectInvalidated (3014).
	h.invalidatePeerRealtimeScope(model.SharedScope{HubID: s.DeviceID, SpaceID: s.DeviceID}, false)
	select {
	case <-invalidated:
	case <-time.After(3 * time.Second):
		t.Fatal("expected active LAN client to receive DisconnectInvalidated (3014)")
	}
}

func TestClassifyLANInterfaceNameWindowsAndVirtual(t *testing.T) {
	cases := []struct {
		name         string
		wantVirtual  bool
		wantPhysical bool
	}{
		{name: "WLAN", wantVirtual: false, wantPhysical: true},
		{name: "Wi-Fi", wantVirtual: false, wantPhysical: true},
		{name: "以太网", wantVirtual: false, wantPhysical: true},
		{name: "Ethernet", wantVirtual: false, wantPhysical: true},
		{name: "en0", wantVirtual: false, wantPhysical: true},
		{name: "vEthernet (Default Switch)", wantVirtual: true, wantPhysical: false},
		{name: "vEthernet (WSL)", wantVirtual: true, wantPhysical: false},
		{name: "VMware Network Adapter VMnet8", wantVirtual: true, wantPhysical: false},
		{name: "VirtualBox Host-Only Network", wantVirtual: true, wantPhysical: false},
		{name: "utun3", wantVirtual: true, wantPhysical: false},
		{name: "docker0", wantVirtual: true, wantPhysical: false},
	}
	for _, tc := range cases {
		gotVirtual, gotPhysical := classifyLANInterfaceName(tc.name)
		if gotVirtual != tc.wantVirtual || gotPhysical != tc.wantPhysical {
			t.Errorf("classifyLANInterfaceName(%q) = (virtual=%v, physical=%v), want (virtual=%v, physical=%v)",
				tc.name, gotVirtual, gotPhysical, tc.wantVirtual, tc.wantPhysical)
		}
	}
}

func TestPairStoreDefaultsLANForFirstPersonalHub(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()

	// Unpaired store must still report LAN=false so UI never shows LAN enabled prematurely.
	if p0 := readLocalPolicy(ctx, s.DB); p0.LAN {
		t.Fatalf("expected unpaired readLocalPolicy.LAN=false, got true")
	}

	makeHub := func(spaceKind string) (*httptest.Server, string) {
		hubID := p.NewID()
		hubPub, _, _ := ed25519.GenerateKey(rand.Reader)
		spaceID := p.NewID()
		userID := p.NewID()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/pair" {
				http.NotFound(w, r)
				return
			}
			var in p.PairInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			_ = json.NewEncoder(w).Encode(p.Membership{
				Hub:       p.Identity{ID: hubID, PublicKey: hubPub},
				SpaceID:   spaceID,
				SpaceKind: spaceKind,
				UserID:    userID,
				DeviceID:  in.ID,
				Role:      in.Role,
				Token:     p.Token(),
			})
		}))
		t.Cleanup(srv.Close)
		return srv, spaceID
	}

	// 1. First personal workstation Hub pairing enables LAN by default.
	hub1, _ := makeHub("personal")
	scope1, err := PairStore(ctx, s, PairConfig{Hub: hub1.URL, Code: "code-1", Role: p.Workstation})
	if err != nil {
		t.Fatal(err)
	}
	var lan1 bool
	if err := s.DB.QueryRow("SELECT lan FROM remote_memberships WHERE hub=? AND space=?", scope1.HubID, scope1.SpaceID).Scan(&lan1); err != nil || !lan1 {
		t.Fatalf("expected first personal Hub pairing to enable lan=1, got lan=%v err=%v", lan1, err)
	}

	// 2. Non-personal (team/shared) Hub space keeps lan=0 by default.
	teamHub, _ := makeHub("team")
	teamScope, err := PairStore(ctx, s, PairConfig{Hub: teamHub.URL, Code: "code-team", Role: p.Workstation})
	if err != nil {
		t.Fatal(err)
	}
	var lanTeam bool
	if err := s.DB.QueryRow("SELECT lan FROM remote_memberships WHERE hub=? AND space=?", teamScope.HubID, teamScope.SpaceID).Scan(&lanTeam); err != nil || lanTeam {
		t.Fatalf("expected team Hub pairing to keep lan=0, got lan=%v err=%v", lanTeam, err)
	}

	// 3. Explicitly disabling LAN on existing personal Hub is respected by a subsequent personal Hub pairing.
	if _, err := s.DB.Exec("UPDATE remote_memberships SET lan=0 WHERE hub=? AND space=?", scope1.HubID, scope1.SpaceID); err != nil {
		t.Fatal(err)
	}
	hub2, _ := makeHub("personal")
	scope2, err := PairStore(ctx, s, PairConfig{Hub: hub2.URL, Code: "code-2", Role: p.Workstation})
	if err != nil {
		t.Fatal(err)
	}
	var lan2 bool
	if err := s.DB.QueryRow("SELECT lan FROM remote_memberships WHERE hub=? AND space=?", scope2.HubID, scope2.SpaceID).Scan(&lan2); err != nil || lan2 {
		t.Fatalf("expected explicit lan=0 preference to be preserved on second personal Hub, got lan=%v err=%v", lan2, err)
	}
}

func TestLANHTTP2Multiplexing(t *testing.T) {
	ctx := t.Context()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	h := &Host{
		App:           &app.App{Store: s},
		ctx:           ctx,
		configChanged: make(chan struct{}, 1),
		lanTickets:    map[string]int64{},
		listenAddr:    "127.0.0.1:0",
	}
	t.Cleanup(func() {
		_, _ = h.syncLAN(false)
		h.closePeerRealtime()
	})

	ticket, err := h.IssueLANTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	params, _, err := p.ParseDirectPairLink(ticket.Link)
	if err != nil {
		t.Fatal(err)
	}
	clientPub, clientKey, _ := ed25519.GenerateKey(rand.Reader)
	st, receipt, err := p.PairDirect(ctx, params, p.PairInput{
		Identity: p.Identity{ID: p.NewID(), PublicKey: clientPub},
		Name:     "H2Client",
		Platform: "darwin",
		Role:     p.Controller,
	}, clientKey)
	if err != nil {
		t.Fatal(err)
	}
	st.DirectGrant = receipt.Grant

	lan := &lanclient.Client{}
	resp, err := lan.OpenPeer(ctx, st, s.DeviceID, http.MethodGet, "/peer/v1/health", nil, nil)
	if err != nil {
		t.Fatalf("OpenPeer health: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", resp.StatusCode)
	}
	if resp.ProtoMajor != 2 {
		t.Fatalf("expected HTTP/2 over LAN pooled transport, got %s", resp.Proto)
	}
}
