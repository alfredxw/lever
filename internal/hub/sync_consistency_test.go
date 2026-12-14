package hub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/model"
	"lever/internal/pushclient"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

func TestDevicesOnlineRequiresTunnelForPeerNodes(t *testing.T) {
	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.Setup("owner", "a fixture password"); err != nil {
		t.Fatal(err)
	}
	var space, user string
	if err := h.db.QueryRow("SELECT space_id,user_id FROM memberships").Scan(&space, &user); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(h.Handler(nil))
	defer api.Close()

	addDevice := func(role p.Role, node *p.NodeDescriptor) p.ClientState {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		m := p.Membership{Hub: h.identity, SpaceID: space, UserID: user, Role: role, DeviceID: p.NewID(), Token: p.Token()}
		nodeJSON := ""
		if node != nil {
			n := *node
			n.NodeID = m.DeviceID
			raw, _ := json.Marshal(n)
			nodeJSON = string(raw)
		}
		if _, err := h.db.Exec(
			"INSERT INTO devices(space_id,id,user_id,name,platform,role,pub,token,generation,node) VALUES(?,?,?,'fixture','darwin',?,?,?,?,?)",
			space, m.DeviceID, user, role, []byte(pub), p.Digest([]byte(m.Token)), 1, nodeJSON,
		); err != nil {
			t.Fatal(err)
		}
		return p.ClientState{Membership: m, Key: priv, Origin: api.URL}
	}

	phone := addDevice(p.Controller, nil)
	host := addDevice(p.Executor, &p.NodeDescriptor{
		ProtocolVersion:       1,
		MinCompatibleProtocol: 1,
		Features:              []string{p.FeaturePeer},
	})
	k := deviceKey{space: space, device: host.Membership.DeviceID}

	// Without an active unified tunnel session, online must be false (no split-brain).
	h.mu.Lock()
	h.links[k] = &link{}
	h.mu.Unlock()
	t.Cleanup(func() {
		h.mu.Lock()
		delete(h.links, k)
		h.mu.Unlock()
	})

	fetchHostOnline := func() bool {
		t.Helper()
		var list []p.Device
		if err := phone.Do(t.Context(), "GET", phone.SpacePath()+"/devices", nil, &list); err != nil {
			t.Fatal(err)
		}
		for _, d := range list {
			if d.ID == host.Membership.DeviceID {
				return d.Online
			}
		}
		t.Fatalf("host device %s missing from /devices", host.Membership.DeviceID)
		return false
	}

	if fetchHostOnline() {
		t.Fatal("expected host without active unified tunnel session to report online=false")
	}

	// Attach a unified SMUX tunnel session and verify watchNodes wakes immediately and online flips to true.
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	clientSess, err := tunnelmux.NewSMUXClient(c1)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSess.Close()
	serverSess, err := tunnelmux.NewSMUXServer(c2)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSess.Close()

	nodeWatch := h.watchNodes()
	h.mu.Lock()
	h.links[k].session = clientSess
	h.mu.Unlock()
	h.notifyNodes()

	select {
	case <-nodeWatch:
	case <-time.After(time.Second):
		t.Fatal("expected watchNodes() channel to wake immediately on tunnel attach")
	}

	if !fetchHostOnline() {
		t.Fatal("expected host with active unified tunnel session to report online=true")
	}
	if !h.online(k) || !h.tunnelOnline(k) {
		t.Fatal("expected h.online and h.tunnelOnline to agree on unified session")
	}
}

func TestHubCentrifugeFanOutAndDeviceTokenAuth(t *testing.T) {
	h, api, phone, key, _ := setupHubParityFixture(t)

	// Verify DeviceToken signing and single-use replay rejection.
	tok, err := realtime.SignDeviceToken(phone.Membership.Token, phone.Membership.SpaceID, phone.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.authenticateRealtimeToken(t.Context(), tok); err != nil {
		t.Fatalf("first DeviceToken auth failed: %v", err)
	}
	if _, err := h.authenticateRealtimeToken(t.Context(), tok); err == nil {
		t.Fatal("expected replayed DeviceToken nonce to be rejected")
	}

	// Mount a mock Host over the unified SMUX tunnel emitting one persisted run event
	// and one ephemeral run-progress event on /peer/v1/events.
	streamReady := make(chan struct{})
	tunnel, closeTunnel := mountTunnelOwner(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/peer/v1/events" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		<-streamReady
		_, _ = io.WriteString(w, "id: 7\ndata: {\"type\":\"run\",\"sequence\":7,\"epoch\":\"ep-1\",\"chatId\":\"chat-fan\",\"runId\":\"r-fan\"}\n\n")
		_, _ = io.WriteString(w, "event: run-progress\ndata: {\"type\":\"run-progress\",\"chatId\":\"chat-fan\",\"runId\":\"r-fan\",\"progress\":{\"id\":\"p1\",\"kind\":\"text\",\"rev\":3,\"text\":\"hello centrifuge\"}}\n\n")
		if fl != nil {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer closeTunnel()

	wsURL := "ws" + strings.TrimPrefix(api.URL, "http") + phone.SpacePath() + "/realtime"
	client := cgo.NewJsonClient(wsURL, cgo.Config{
		GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
			return realtime.SignDeviceToken(phone.Membership.Token, phone.Membership.SpaceID, phone.Key)
		},
	})
	defer client.Close()
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}

	chatSub, err := client.NewSubscription(realtime.NodeChatChannel(key.device, "chat-fan"))
	if err != nil {
		t.Fatal(err)
	}
	liveSub, err := client.NewSubscription(realtime.NodeLiveChannel(key.device, "chat-fan"))
	if err != nil {
		t.Fatal(err)
	}
	chatCh := make(chan model.Event, 4)
	liveCh := make(chan model.Event, 4)
	chatSubReady := make(chan struct{}, 1)
	liveSubReady := make(chan struct{}, 1)
	chatSub.OnSubscribed(func(_ cgo.SubscribedEvent) { chatSubReady <- struct{}{} })
	liveSub.OnSubscribed(func(_ cgo.SubscribedEvent) { liveSubReady <- struct{}{} })
	chatSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			chatCh <- ev
		}
	})
	liveSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			liveCh <- ev
		}
	})
	_ = chatSub.Subscribe()
	_ = liveSub.Subscribe()

	for i := 0; i < 2; i++ {
		select {
		case <-chatSubReady:
		case <-liveSubReady:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for Centrifuge subscriptions")
		}
	}

	bridgeCtx, bridgeCancel := context.WithCancel(t.Context())
	defer bridgeCancel()
	var ownerUser string
	_ = h.db.QueryRow("SELECT user_id FROM devices WHERE space_id=? AND id=?", key.space, key.device).Scan(&ownerUser)
	go h.bridgeNodeRealtime(bridgeCtx, key, ownerUser, &link{}, tunnel)
	close(streamReady)

	select {
	case ev := <-chatCh:
		if ev.Type != "run" || ev.RunID != "r-fan" || ev.NodeID != key.device {
			t.Fatalf("unexpected fanned-out chat event: %+v", ev)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for Hub Centrifuge chat event")
	}
	select {
	case ev := <-liveCh:
		if ev.Type != "run-progress" || ev.Progress == nil || ev.Progress.Rev != 3 || ev.Progress.Text != "hello centrifuge" {
			t.Fatalf("unexpected fanned-out live event: %+v", ev)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for Hub Centrifuge live progress event")
	}

	// Simulate tunnel drop and reconnect: Hub must resume from saved (after=7, epoch=ep-1)
	// rather than jumping to after=latest.
	bridgeCancel()
	closeTunnel()

	gotQueryCh := make(chan string, 1)
	tunnel2, closeTunnel2 := mountTunnelOwner(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/peer/v1/events" {
			http.NotFound(w, r)
			return
		}
		select {
		case gotQueryCh <- r.URL.RawQuery:
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "id: 8\ndata: {\"type\":\"run\",\"sequence\":8,\"epoch\":\"ep-1\",\"chatId\":\"chat-fan\",\"runId\":\"r-fan-2\"}\n\n")
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer closeTunnel2()

	bridgeCtx2, bridgeCancel2 := context.WithCancel(t.Context())
	defer bridgeCancel2()
	go h.bridgeNodeRealtime(bridgeCtx2, key, ownerUser, &link{}, tunnel2)

	select {
	case q := <-gotQueryCh:
		if !strings.Contains(q, "after=7") || !strings.Contains(q, "epoch=ep-1") {
			t.Fatalf("expected Hub bridge to resume with after=7&epoch=ep-1, got %q", q)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for Hub bridge reconnect request")
	}
	select {
	case ev := <-chatCh:
		if ev.Sequence != 8 || ev.RunID != "r-fan-2" {
			t.Fatalf("unexpected resumed chat event: %+v", ev)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for resumed seq=8 chat event")
	}
}

func TestHubOfflineNodeReturns503WithoutHotCache(t *testing.T) {
	_, _, phone, key, _ := setupHubParityFixture(t)

	for _, target := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, phone.SpacePath() + "/nodes/" + key.device + "/overview", nil},
		{http.MethodGet, phone.SpacePath() + "/nodes/" + key.device + "/chats/chat-off", nil},
		{http.MethodPost, phone.SpacePath() + "/nodes/" + key.device + "/messages", map[string]string{"commandId": "cmd-offline"}},
	} {
		err := phone.Do(t.Context(), target.method, target.path, target.body, nil)
		var he *p.HTTPError
		if !errors.As(err, &he) || he.Status != http.StatusServiceUnavailable {
			t.Fatalf("%s %s offline = %v, want 503", target.method, target.path, err)
		}
	}
}

func TestHubDirectPushNoticesSubKindsAndGuardrailDelivery(t *testing.T) {
	h, _, phone, key, _ := setupHubParityFixture(t)
	var user string
	if err := h.db.QueryRow("SELECT user_id FROM devices WHERE space_id=? AND id=?", key.space, key.device).Scan(&user); err != nil {
		t.Fatal(err)
	}
	var delivered []p.PushNotice
	sealKey := make([]byte, 32)
	_, _ = rand.Read(sealKey)
	fcm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Message struct {
				Data struct{ Lever string } `json:"data"`
			} `json:"message"`
		}
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			if n, err := p.OpenPush(body.Message.Data.Lever, sealKey); err == nil {
				delivered = append(delivered, n)
			}
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"name":"ok"}`))
	}))
	defer fcm.Close()
	h.push = &pushclient.Providers{Android: fcm.Client(), FCMURL: fcm.URL, Firebase: &p.FirebaseClient{ProjectID: "test"}}

	// Flip phone platform to android so FCM provider accepts it.
	if _, err := h.db.Exec("UPDATE devices SET platform='android' WHERE space_id=? AND id=?", key.space, phone.Membership.DeviceID); err != nil {
		t.Fatal(err)
	}
	if err := phone.Do(t.Context(), "PUT", phone.SpacePath()+"/push", p.PushRegistration{
		Token:  p.Token(),
		Key:    sealKey,
		Locale: "zh-CN",
	}, nil); err != nil {
		t.Fatal(err)
	}

	hostPrincipal := principal{space: key.space, device: key.device, user: user, role: p.Workstation}
	if err := h.ingestPushNotices(t.Context(), hostPrincipal, []p.PushNoticeEvent{
		{
			EventID:      "run:r-loop:paused",
			Kind:         "failure",
			SubKind:      "guardrail_loop_paused",
			ChatID:       "chat-1",
			RunID:        "r-loop",
			AgentName:    "Coder",
			SessionTitle: "Debug Loop",
		},
		{
			EventID:      "notice:n-watch-1",
			Kind:         "result",
			SubKind:      "script_notice",
			ChatID:       "chat-1",
			SessionID:    "topic-1",
			Title:        "CI Passed · all green",
			AgentName:    "Coder",
			SessionTitle: "Release",
		},
	}); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := h.deliverNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	if len(delivered) != 2 {
		t.Fatalf("expected 2 delivered push notices, got %d (%+v)", len(delivered), delivered)
	}
	if delivered[0].Kind != "failure" || !strings.Contains(delivered[0].Summary, "自动暂停") {
		t.Fatalf("unexpected guardrail pause notice: %+v", delivered[0])
	}
	if delivered[1].Kind != "result" || delivered[1].SubKind != "script_notice" || delivered[1].NoticeID != "n-watch-1" || delivered[1].Summary != "CI Passed · all green" || delivered[1].SessionID != "topic-1" {
		t.Fatalf("unexpected script notice: %+v", delivered[1])
	}

	// Disabling notifyResults ("Completed Runs") must NOT mute explicit script_notice alerts.
	delivered = nil
	off := false
	var updatedSettings p.PushSettings
	if err := phone.Do(t.Context(), "PATCH", phone.SpacePath()+"/push", p.PushPreferences{NotifyResults: &off}, &updatedSettings); err != nil {
		t.Fatal(err)
	}
	if updatedSettings.NotifyResults || updatedSettings.NotifyAlerts == nil || !*updatedSettings.NotifyAlerts {
		t.Fatalf("expected notifyResults=false and notifyAlerts=true, got %+v", updatedSettings)
	}
	if err := h.ingestPushNotices(t.Context(), hostPrincipal, []p.PushNoticeEvent{
		{
			EventID:      "run:r-plain-done:completed",
			Kind:         "result",
			SubKind:      "completed",
			ChatID:       "chat-1",
			RunID:        "r-plain-done",
			AgentName:    "Coder",
			SessionTitle: "Release",
		},
		{
			EventID:      "notice:n-watch-2",
			Kind:         "result",
			SubKind:      "script_notice",
			ChatID:       "chat-1",
			SessionID:    "topic-1",
			RunID:        "r-watch-2",
			Title:        "Oncall alert · please review draft",
			AgentName:    "Coder",
			SessionTitle: "Release",
		},
	}); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := h.deliverNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	if len(delivered) != 1 || delivered[0].SubKind != "script_notice" || delivered[0].NoticeID != "n-watch-2" {
		t.Fatalf("expected only script_notice delivered when notifyResults=false, got %+v", delivered)
	}

	// Disabling notifyAlerts suppresses info script_notice alerts.
	delivered = nil
	if err := phone.Do(t.Context(), "PATCH", phone.SpacePath()+"/push", p.PushPreferences{NotifyAlerts: &off}, &updatedSettings); err != nil {
		t.Fatal(err)
	}
	if updatedSettings.NotifyAlerts == nil || *updatedSettings.NotifyAlerts {
		t.Fatalf("expected notifyAlerts=false after PATCH, got %+v", updatedSettings)
	}
	if err := h.ingestPushNotices(t.Context(), hostPrincipal, []p.PushNoticeEvent{
		{
			EventID:   "notice:n-watch-3",
			Kind:      "result",
			SubKind:   "script_notice",
			ChatID:    "chat-1",
			SessionID: "topic-1",
			Title:     "Muted info notice",
		},
	}); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := h.deliverNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	if len(delivered) != 0 {
		t.Fatalf("expected no delivery when notifyAlerts=false, got %+v", delivered)
	}
}

func TestHubClearedCursorBidirectionalSync(t *testing.T) {
	h, api, phone, key, _ := setupHubParityFixture(t)

	// 1. While Host is offline, Mobile clears s1 and restores s2.
	if err := phone.Do(t.Context(), "POST", phone.SpacePath()+"/cleared", p.ClearSync{
		DeviceID: key.device,
		Items: []p.ClearMark{
			{SessionID: "s1", Sequence: 10},
			{SessionID: "s2", Sequence: 0},
		},
	}, nil); err != nil {
		t.Fatal(err)
	}

	// GET /cleared must expose s1=10 and omit s2 (restore tombstone sequence=0).
	var hubCleared map[string]map[string]int64
	if err := phone.Do(t.Context(), "GET", phone.SpacePath()+"/cleared", nil, &hubCleared); err != nil {
		t.Fatal(err)
	}
	if hubCleared[key.device]["s1"] != 10 {
		t.Fatalf("expected s1=10 in GET /cleared, got %+v", hubCleared)
	}
	if _, hasS2 := hubCleared[key.device]["s2"]; hasS2 {
		t.Fatalf("restore tombstone s2 must not appear in GET /cleared, got %+v", hubCleared)
	}

	// Offline GET /overview returns 503 cleanly (clients use their local cache).
	if err := phone.Do(t.Context(), "GET", phone.SpacePath()+"/nodes/"+key.device+"/overview", nil, nil); err == nil {
		t.Fatal("expected offline GET /overview to fail with 503")
	}

	// 2. Host connects: Hub replays BOTH pending clear (s1=10) and pending restore (s2=0), followed by cleared_sync_done.
	var user string
	if err := h.db.QueryRow("SELECT user_id FROM devices WHERE space_id=? AND id=?", key.space, key.device).Scan(&user); err != nil {
		t.Fatal(err)
	}
	hostPrincipal := principal{space: key.space, device: key.device, user: user, role: p.Workstation}
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	l := &link{ctrl: tunnelmux.NewControlConn(c1)}
	hostCtrl := tunnelmux.NewControlConn(c2)

	doneSync := make(chan struct{})
	go func() {
		defer close(doneSync)
		h.syncClearedCursorsToHost(t.Context(), hostPrincipal, l)
	}()

	var replayed []p.ClearMark
	var watermark int64
	for {
		var f p.Frame
		if err := hostCtrl.ReadFrame(&f); err != nil {
			t.Fatal(err)
		}
		if f.Type == "mark_cleared" {
			replayed = append(replayed, f.ClearMarks...)
			continue
		}
		if f.Type == "cleared_sync_done" {
			watermark = f.Version
			break
		}
		t.Fatalf("unexpected sync frame: %+v", f)
	}
	<-doneSync
	replayedMap := map[string]int64{}
	for _, m := range replayed {
		replayedMap[m.SessionID] = m.Sequence
	}
	if len(replayedMap) != 2 || replayedMap["s1"] != 10 || replayedMap["s2"] != 0 {
		t.Fatalf("expected s1=10 and s2=0 replayed to Host, got %+v", replayedMap)
	}

	// 3. Concurrently while Host prepares its Full snapshot, Mobile clears s3 -> gets pending > watermark.
	if err := phone.Do(t.Context(), "POST", phone.SpacePath()+"/cleared", p.ClearSync{
		DeviceID: key.device,
		Items:    []p.ClearMark{{SessionID: "s3", Sequence: 22}},
	}, nil); err != nil {
		t.Fatal(err)
	}

	// Host sends Full snapshot (s1=10, s4=8 cleared locally on Desktop while offline; s2 restored; s3 not yet processed).
	if err := h.applyHostClearedState(t.Context(), hostPrincipal, p.Frame{
		Type: "cleared_state",
		Full: true,
		Base: watermark,
		ClearMarks: []p.ClearMark{
			{SessionID: "s1", Sequence: 10},
			{SessionID: "s4", Sequence: 8},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify: s1=10 (pending=0), s4=8 (pending=0), s2 deleted, s3=22 (still pending > watermark!).
	hubCleared = nil
	if err := phone.Do(t.Context(), "GET", phone.SpacePath()+"/cleared", nil, &hubCleared); err != nil {
		t.Fatal(err)
	}
	if hubCleared[key.device]["s1"] != 10 || hubCleared[key.device]["s4"] != 8 || hubCleared[key.device]["s3"] != 22 {
		t.Fatalf("unexpected hub cleared after Host full sync: %+v", hubCleared)
	}
	if _, hasS2 := hubCleared[key.device]["s2"]; hasS2 {
		t.Fatalf("expected s2 deleted after Host full sync, got %+v", hubCleared)
	}

	// Reconnecting again must NOT replay s1 or s4 (already confirmed pending=0), only s3!
	doneSync2 := make(chan struct{})
	go func() {
		defer close(doneSync2)
		h.syncClearedCursorsToHost(t.Context(), hostPrincipal, l)
	}()
	var replayed2 []p.ClearMark
	for {
		var f p.Frame
		if err := hostCtrl.ReadFrame(&f); err != nil {
			t.Fatal(err)
		}
		if f.Type == "mark_cleared" {
			replayed2 = append(replayed2, f.ClearMarks...)
			continue
		}
		if f.Type == "cleared_sync_done" {
			break
		}
	}
	<-doneSync2
	if len(replayed2) != 1 || replayed2[0].SessionID != "s3" || replayed2[0].Sequence != 22 {
		t.Fatalf("expected only pending s3=22 replayed on second connect, got %+v", replayed2)
	}

	// 4. Desktop restores s1 locally (incremental cleared_state with Sequence=0) -> Hub deletes s1, no zombie re-clear!
	if err := h.applyHostClearedState(t.Context(), hostPrincipal, p.Frame{
		Type:       "cleared_state",
		ClearMarks: []p.ClearMark{{SessionID: "s1", Sequence: 0}},
	}); err != nil {
		t.Fatal(err)
	}
	hubCleared = nil
	if err := phone.Do(t.Context(), "GET", phone.SpacePath()+"/cleared", nil, &hubCleared); err != nil {
		t.Fatal(err)
	}
	if _, still := hubCleared[key.device]["s1"]; still {
		t.Fatalf("expected Desktop restore to remove s1 from Hub cleared_cursors, got %+v", hubCleared)
	}
	_ = api
}

func TestHubBridgeLargeSSELineAndOverflowReset(t *testing.T) {
	h, api, phone, key, _ := setupHubParityFixture(t)
	var ownerUser string
	if err := h.db.QueryRow("SELECT user_id FROM devices WHERE space_id=? AND id=?", key.space, key.device).Scan(&ownerUser); err != nil {
		t.Fatal(err)
	}

	wsOrigin := "ws" + strings.TrimPrefix(api.URL, "http")
	client := cgo.NewJsonClient(wsOrigin+phone.SpacePath()+"/realtime", cgo.Config{
		MinReconnectDelay: 50 * time.Millisecond,
		MaxReconnectDelay: 100 * time.Millisecond,
		GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
			return realtime.SignDeviceToken(phone.Membership.Token, phone.Membership.SpaceID, phone.Key)
		},
	})
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	ovCh := make(chan model.Event, 8)
	subReady := make(chan struct{}, 1)
	ovSub, err := client.NewSubscription(realtime.NodeOverviewChannel(key.device))
	if err != nil {
		t.Fatal(err)
	}
	ovSub.OnSubscribed(func(_ cgo.SubscribedEvent) { subReady <- struct{}{} })
	ovSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			ovCh <- ev
		}
	})
	_ = ovSub.Subscribe()
	select {
	case <-subReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for overview subscription")
	}

	// 1. Verify a >4 MiB run SSE event (which broke the old bufio.NewScanner) is delivered intact.
	bigPayload := strings.Repeat("x", 4500*1024)
	tunnel1, close1 := mountTunnelOwner(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		ev := model.Event{Type: "run", Sequence: 11, Epoch: "ep-big", ChatID: "chat-big", RunID: "r-big", Run: &model.Run{ID: "r-big", ChatID: "chat-big", Status: "completed", Input: bigPayload}}
		raw, _ := json.Marshal(ev)
		_, _ = io.WriteString(w, "id: 11\ndata: "+string(raw)+"\n\n")
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer close1()

	ctx1, cancel1 := context.WithCancel(t.Context())
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		h.bridgeNodeRealtime(ctx1, key, ownerUser, &link{}, tunnel1)
	}()
	select {
	case ev := <-ovCh:
		if ev.Sequence != 11 || ev.RunID != "r-big" {
			t.Fatalf("unexpected large SSE event: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		cancel1()
		close1()
		<-done1
		t.Fatal("timed out waiting for >4MiB SSE event")
	}
	cancel1()
	close1()
	<-done1

	// 2. Verify a line exceeding maxBridgeSSELineBytes emits reset and clears cursor
	// without advancing to the dropped record's id.
	prevLimit := maxBridgeSSELineBytes
	maxBridgeSSELineBytes = 4096

	tunnel2, close2 := mountTunnelOwner(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "id: 99\ndata: {\"type\":\"chats\",\"preview\":\""+strings.Repeat("y", 8192)+"\"}\n\n")
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))

	ctx2, cancel2 := context.WithCancel(t.Context())
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		h.bridgeNodeRealtime(ctx2, key, ownerUser, &link{}, tunnel2)
	}()
	defer func() {
		cancel2()
		close2()
		<-done2
		maxBridgeSSELineBytes = prevLimit
	}()

	deadline := time.After(4 * time.Second)
	for {
		select {
		case ev := <-ovCh:
			if ev.Type == "reset" {
				if cur := h.loadNodeCursor(key); cur.Sequence != 0 {
					t.Fatalf("expected overflow reset to clear node cursor, got %+v", cur)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for overflow reset event")
		}
	}
}
