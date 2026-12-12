package hub

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sideshow/apns2"
	"lever/internal/pushclient"
	p "lever/internal/remoteproto"
)

func TestMobileArchiveAndPush(t *testing.T) {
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
	var posted []byte
	status := 503
	fcm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posted, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		if status == 404 {
			_, _ = io.WriteString(w, `{"error":{"details":[{"errorCode":"UNREGISTERED"}]}}`)
		}
	}))
	defer fcm.Close()
	h.push = &pushclient.Providers{Android: fcm.Client(), FCMURL: fcm.URL, Firebase: &p.FirebaseClient{ProjectID: "test"}}
	api := httptest.NewServer(h.Handler(nil))
	defer api.Close()
	device := func(role p.Role, platform string) p.ClientState {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		m := p.Membership{Hub: h.identity, SpaceID: space, UserID: user, Role: role, DeviceID: p.NewID(), Token: p.Token()}
		_, err := h.db.Exec("INSERT INTO devices(space_id,id,user_id,name,platform,role,pub,token,generation) VALUES(?,?,?,'fixture',?,?,?,?,1)", space, m.DeviceID, user, platform, role, []byte(pub), p.Digest([]byte(m.Token)))
		if err != nil {
			t.Fatal(err)
		}
		return p.ClientState{Membership: m, Key: priv, Origin: api.URL}
	}
	phone, host := device(p.Controller, "android"), device(p.Executor, "linux")
	pushPath := phone.SpacePath() + "/push"
	sub := p.PushRegistration{Token: p.Token(), Key: make([]byte, 32)}
	rand.Read(sub.Key)
	if err := host.Do(t.Context(), "PUT", pushPath, sub, nil); err == nil {
		t.Fatal("executor registered for phone alerts")
	}
	if err := phone.Do(t.Context(), "PUT", pushPath, sub, nil); err != nil {
		t.Fatal(err)
	}
	a := principal{device: host.Membership.DeviceID, user: user, space: space, token: p.Digest([]byte(host.Membership.Token))}
	chatID := p.NewID()
	topicID := p.NewID()
	runID := p.NewID()
	reqID := p.NewID()
	if err := write(h.db, func(tx *sql.Tx) error {
		if err := recordLiveRun(tx, space, a.device, p.Record{Kind: "run", ID: runID, ChatID: chatID, SessionID: topicID, Status: "running"}); err != nil {
			return err
		}
		return syncUserLiveActivities(tx, space, user)
	}); err != nil {
		t.Fatal(err)
	}
	t.Run("live activity token progress and privacy", func(t *testing.T) {
		testLiveActivityDelivery(t, h, device(p.Controller, "ios"), a, p.Record{Kind: "run", ID: runID, ChatID: chatID, SessionID: topicID, Status: "running"})
	})
	if err := h.ingestPushNotices(t.Context(), a, []p.PushNoticeEvent{{
		EventID:      "req:" + reqID,
		Kind:         "request",
		SubKind:      "approval",
		ChatID:       chatID,
		SessionID:    topicID,
		RunID:        runID,
		RequestID:    reqID,
		SessionTitle: "private fixture title",
	}}); err != nil {
		t.Fatal(err)
	}
	next := func(want bool) {
		t.Helper()
		more, err := h.deliverNext(t.Context())
		if err != nil || more != want {
			t.Fatal(more, err)
		}
	}
	next(true) // provider failure is durably deferred
	next(false)
	if _, err := h.db.Exec("UPDATE push_outbox SET due=0"); err != nil {
		t.Fatal(err)
	}
	status = 200
	next(true)
	next(false)
	var msg struct {
		Message struct {
			Token        string
			Data         struct{ Lever string }
			Notification map[string]string
		}
	}
	if err := json.Unmarshal(posted, &msg); err != nil {
		t.Fatal(err)
	}
	n, err := p.OpenPush(msg.Message.Data.Lever, sub.Key)
	if err != nil || n.ChatID != chatID || n.SessionID != topicID || n.RequestID != reqID || n.RunID != runID || n.HubID != h.identity.ID || n.SpaceID != space || msg.Message.Token != sub.Token || msg.Message.Notification["body"] == "" {
		t.Fatal(n, err)
	}
	for _, s := range []string{reqID, "private fixture title", chatID} {
		if bytes.Contains(posted, []byte(s)) {
			t.Fatal("private routing or content in push")
		}
	}
	if _, err := p.OpenPush(msg.Message.Data.Lever, make([]byte, 32)); err == nil {
		t.Fatal("different phone opened alert")
	}
	t.Run("direct push notice and revoked host suppression", func(t *testing.T) {
		nativeRunID, nativeChatID := p.NewID(), p.NewID()
		enqueue := func(eventID string) {
			t.Helper()
			if err := h.ingestPushNotices(t.Context(), a, []p.PushNoticeEvent{{
				EventID: eventID,
				Kind:    "result",
				SubKind: "completed",
				ChatID:  nativeChatID,
				RunID:   nativeRunID,
			}}); err != nil {
				t.Fatal(err)
			}
		}
		enqueue("run:" + nativeRunID + ":1")
		posted = nil
		if more, err := h.deliverNext(t.Context()); err != nil || !more {
			t.Fatal(more, err)
		}
		if err := json.Unmarshal(posted, &msg); err != nil {
			t.Fatal(err)
		}
		notice, err := p.OpenPush(msg.Message.Data.Lever, sub.Key)
		if err != nil || notice.RunID != nativeRunID || notice.ChatID != nativeChatID {
			t.Fatal(notice, err)
		}
		enqueue("run:" + nativeRunID + ":2")
		if _, err := h.db.Exec("UPDATE devices SET revoked=1 WHERE space_id=? AND id=?", space, a.device); err != nil {
			t.Fatal(err)
		}
		posted = nil
		if more, err := h.deliverNext(t.Context()); err != nil || !more {
			t.Fatal(more, err)
		}
		if len(posted) != 0 {
			t.Fatal("delivered after Host was revoked")
		}
		if _, err := h.db.Exec("UPDATE devices SET revoked=0 WHERE space_id=? AND id=?", space, a.device); err != nil {
			t.Fatal(err)
		}
	})
	if err := h.ingestPushNotices(t.Context(), a, []p.PushNoticeEvent{{
		EventID:   "run:" + runID + ":completed",
		Kind:      "result",
		SubKind:   "completed",
		ChatID:    chatID,
		SessionID: topicID,
		RunID:     runID,
	}}); err != nil {
		t.Fatal(err)
	}
	status = 404
	next(true)
	next(false)
	var settings p.PushSettings
	if err := phone.Do(t.Context(), "GET", pushPath, nil, &settings); err != nil || settings.Enabled {
		t.Fatal(settings, err)
	}
	if err := phone.Do(t.Context(), "PUT", pushPath, sub, nil); err != nil {
		t.Fatal(err)
	}
	reinstalled := device(p.Controller, "android")
	if err := reinstalled.Do(t.Context(), "PUT", pushPath, sub, nil); err != nil {
		t.Fatal("phone could not re-register after reinstall", err)
	}
	if err := phone.Do(t.Context(), "GET", pushPath, nil, &settings); err != nil || settings.Enabled {
		t.Fatal("old pairing retained the transferred token", err)
	}
}

func TestPushRelayDeliversOpaqueAPNsAlert(t *testing.T) {
	var received []byte
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		if r.Header.Get("apns-push-type") != "alert" || r.Header.Get("apns-topic") != "app.lever.mobile" {
			t.Error("missing APNs alert headers")
		}
	}))
	defer apns.Close()
	key := p.Token()
	publisher := &Hub{push: &pushclient.Providers{RelayKey: key, Topic: "app.lever.mobile", Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()}}}
	relay := httptest.NewServer(publisher.Handler(nil))
	defer relay.Close()
	tenant := &pushclient.Providers{Relay: &pushclient.RelayConfig{Origin: relay.URL, Key: key, IOS: true}}
	n := p.PushNotice{Kind: "request", DeviceID: p.NewID(), ChatID: p.NewID(), RequestID: p.NewID()}
	envelope, err := p.SealPush(n, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.SendNotice(t.Context(), "ios", strings.Repeat("ab", 32), "", envelope); err != nil {
		t.Fatal(err)
	}
	var packet struct {
		Lever string
		Aps   struct{ Alert map[string]string }
	}
	if err := json.Unmarshal(received, &packet); err != nil || packet.Lever != envelope.Payload || packet.Aps.Alert["body"] == "" {
		t.Fatal(packet, err)
	}
	tenant.Relay.Key = p.Token()
	if _, err := tenant.SendNotice(t.Context(), "ios", strings.Repeat("ab", 32), "", envelope); err == nil {
		t.Fatal("unauthenticated relay delivery")
	}
}

func TestHubReadCursorsSyncAndMerge(t *testing.T) {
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
	makeDevice := func(role p.Role, platform string) p.ClientState {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		m := p.Membership{Hub: h.identity, SpaceID: space, UserID: user, Role: role, DeviceID: p.NewID(), Token: p.Token()}
		if _, err := h.db.Exec("INSERT INTO devices(space_id,id,user_id,name,platform,role,pub,token,generation) VALUES(?,?,?,'fixture',?,?,?,?,1)", space, m.DeviceID, user, platform, role, []byte(pub), p.Digest([]byte(m.Token))); err != nil {
			t.Fatal(err)
		}
		return p.ClientState{Membership: m, Key: priv, Origin: api.URL}
	}
	phone, host := makeDevice(p.Controller, "ios"), makeDevice(p.Workstation, "darwin")

	// Phone marks s1 read up to 80, then sends a stale 30 (must remain monotonic 80).
	if err := phone.Do(t.Context(), "POST", phone.SpacePath()+"/read", p.ReadSync{
		DeviceID: host.Membership.DeviceID,
		Items:    []p.ReadMark{{SessionID: "s1", Sequence: 80}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := phone.Do(t.Context(), "POST", phone.SpacePath()+"/read", p.ReadSync{
		DeviceID: host.Membership.DeviceID,
		Items:    []p.ReadMark{{SessionID: "s1", Sequence: 30}},
	}, nil); err != nil {
		t.Fatal(err)
	}

	var cursors map[string]map[string]int64
	if err := phone.Do(t.Context(), "GET", phone.SpacePath()+"/read", nil, &cursors); err != nil {
		t.Fatal(err)
	}
	if cursors[host.Membership.DeviceID]["s1"] != 80 {
		t.Fatalf("expected Hub read cursor 80, got %+v", cursors)
	}
}

func testLiveActivityDelivery(t *testing.T, h *Hub, phone p.ClientState, owner principal, run p.Record) {
	var posted []byte
	var priority string
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("apns-topic") != "app.lever.mobile.push-type.liveactivity" || r.Header.Get("apns-push-type") != "liveactivity" {
			t.Error("incorrect ActivityKit topic or push type")
		}
		priority = r.Header.Get("apns-priority")
		posted, _ = io.ReadAll(r.Body)
	}))
	defer apns.Close()
	key := p.Token()
	publisher := &Hub{push: &pushclient.Providers{RelayKey: key, Topic: "app.lever.mobile", Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()}}}
	relay := httptest.NewServer(publisher.Handler(nil))
	defer relay.Close()
	original := h.push
	defer func() { h.push = original }()
	h.push = &pushclient.Providers{Relay: &pushclient.RelayConfig{Origin: relay.URL, Key: key, IOS: true}}
	defer phone.Do(t.Context(), "DELETE", phone.SpacePath()+"/push/live-activity", map[string]string{}, nil)
	defer phone.Do(t.Context(), "DELETE", phone.SpacePath()+"/push/live-activity-start", nil, nil)

	// Verify Push-to-Start works WITHOUT registering regular Alert Push (decoupled).
	startPath := phone.SpacePath() + "/push/live-activity-start"
	if err := phone.Do(t.Context(), "PUT", startPath, map[string]string{"token": strings.Repeat("de", 32)}, nil); err != nil {
		t.Fatal(err)
	}
	var lastTS int64
	deliverFull := func(want bool, event string) (map[string]json.RawMessage, int64, int64, map[string]any) {
		t.Helper()
		posted = nil
		priority = ""
		more, err := h.deliverLiveActivity(t.Context())
		if err != nil || more != want {
			t.Fatalf("delivery %v, %v", more, err)
		}
		if event == "" {
			if len(posted) > 0 {
				t.Fatal("unexpected APNs delivery", string(posted))
			}
			return nil, 0, 0, nil
		}
		if priority != "10" {
			t.Fatalf("expected high priority APNs live activity (10), got %q", priority)
		}
		var data struct {
			Aps struct {
				Event          string                     `json:"event"`
				Timestamp      int64                      `json:"timestamp"`
				StaleDate      int64                      `json:"stale-date"`
				AttributesType string                     `json:"attributes-type"`
				Attributes     map[string]any             `json:"attributes"`
				Alert          map[string]any             `json:"alert"`
				State          map[string]json.RawMessage `json:"content-state"`
			} `json:"aps"`
		}
		if json.Unmarshal(posted, &data) != nil || data.Aps.Event != event || data.Aps.State["phase"] == nil || data.Aps.State["runningCount"] == nil || data.Aps.State["waitingCount"] == nil || data.Aps.State["completedCount"] == nil || data.Aps.State["failedCount"] == nil {
			t.Fatal("invalid ActivityKit payload", string(posted))
		}
		if event == "start" {
			if data.Aps.AttributesType != "LeverActivityAttributes" || data.Aps.Attributes["space"] != "hub" {
				t.Fatalf("unexpected start attributes: %+v", data.Aps)
			}
		}
		if event != "end" && data.Aps.StaleDate <= 0 {
			t.Fatalf("expected stale-date on %s payload: %s", event, string(posted))
		}
		for _, secret := range []string{run.ID, run.SessionID, run.ChatID, "private fixture", "secret command"} {
			if bytes.Contains(posted, []byte(secret)) {
				t.Fatal("private data in ActivityKit payload", secret)
			}
		}
		return data.Aps.State, data.Aps.Timestamp, data.Aps.StaleDate, data.Aps.Alert
	}
	deliver := func(want bool, event string) map[string]json.RawMessage {
		t.Helper()
		st, ts, _, _ := deliverFull(want, event)
		if ts > 0 {
			lastTS = ts
		}
		return st
	}
	deliver(true, "start")
	// One Push-to-Start per active wave: no spam while waiting for activity token.
	deliver(false, "")

	path := phone.SpacePath() + "/push/live-activity"
	// Baseline state matches current runningCount=1 -> zero redundant initial APNs overwrite!
	inWithBase := p.LiveActivityRegistration{
		ActivityID: "fixture",
		Token:      strings.Repeat("bc", 32),
		State:      &p.LiveActivityBaseline{Phase: "running", RunningCount: 1},
	}
	if err := phone.Do(t.Context(), "PUT", path, inWithBase, nil); err != nil {
		t.Fatal(err)
	}
	deliver(false, "")

	queue := func(r p.Record) {
		t.Helper()
		if err := write(h.db, func(tx *sql.Tx) error { return queueLiveActivity(tx, owner.space, owner.device, "", r) }); err != nil {
			t.Fatal(err)
		}
	}
	// Same running state should not trigger duplicate APNs delivery.
	queue(run)
	deliver(false, "")

	// Second concurrent run enters running -> runningCount=2.
	run2 := p.Record{Kind: "run", ID: p.NewID(), ChatID: run.ChatID, SessionID: run.SessionID, Status: "running"}
	queue(run2)
	state, ts1, _, _ := deliverFull(true, "update")
	if string(state["runningCount"]) != "2" || string(state["waitingCount"]) != "0" {
		t.Fatalf("expected runningCount=2 waitingCount=0, got %+v", state)
	}
	lastTS = ts1

	// Desktop active does NOT block Live Activity by default (liveActivitySilence=false).
	if _, err := h.db.Exec("UPDATE devices SET desktop_active_until=unixepoch()+60 WHERE id=?", owner.device); err != nil {
		t.Fatal(err)
	}
	run.Status = "waiting_user"
	queue(run)
	state, ts2, _, alert := deliverFull(true, "update")
	if string(state["phase"]) != `"waitingUser"` || string(state["waitingCount"]) != "1" || string(state["runningCount"]) != "1" {
		t.Fatalf("expected waitingUser with 1 waiting + 1 running, got %+v", state)
	}
	if ts2 <= lastTS {
		t.Fatalf("expected strictly monotonic APNs timestamp: prev=%d next=%d", lastTS, ts2)
	}
	// Because regular Alert Push is not enabled, Live Activity waitingUser includes alert!
	if alert == nil {
		t.Fatalf("expected alert on waitingUser when regular push is off")
	}
	lastTS = ts2

	// Opting into liveActivitySilence=true defers Live Activity updates while Desktop is active.
	on := true
	if err := phone.Do(t.Context(), "PATCH", phone.SpacePath()+"/push", p.PushPreferences{LiveActivitySilence: &on}, nil); err != nil {
		t.Fatal(err)
	}
	run2.Status = "completed"
	queue(run2)
	deliver(true, "")
	if _, err := h.db.Exec("UPDATE devices SET desktop_active_until=0 WHERE id=?", owner.device); err != nil {
		t.Fatal(err)
	}
	run.Status = "completed"
	queue(run)
	// Two-Phase Completion Phase 1: sends event:"update" with completedCount=2 and alert (since regular push is off)!
	state, ts3, _, endAlert := deliverFull(true, "update")
	if string(state["phase"]) != `"completed"` || string(state["completedCount"]) != "2" {
		t.Fatalf("expected completedCount=2 on finishing update, got %+v", state)
	}
	if ts3 <= lastTS {
		t.Fatalf("expected strictly monotonic APNs timestamp on completion: prev=%d next=%d", lastTS, ts3)
	}
	if endAlert == nil || endAlert["sound"] != "default" {
		t.Fatalf("expected completion alert when regular push is off, got %+v", endAlert)
	}
	// Nothing sent until 90s hold expires.
	deliver(false, "")
	// Fast-forward dismiss_at -> Two-Phase Completion Phase 2: silent event:"end"!
	if _, err := h.db.Exec("UPDATE live_activities SET dismiss_at=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	state, ts4, _, silentEndAlert := deliverFull(true, "end")
	if string(state["phase"]) != `"completed"` || silentEndAlert != nil || ts4 <= ts3 {
		t.Fatalf("expected silent end with monotonic ts, got state=%+v alert=%+v ts=%d", state, silentEndAlert, ts4)
	}
	deliver(false, "")

	// Turning off Live Activity mode deletes active registration.
	if err := phone.Do(t.Context(), "PUT", path, map[string]string{"activityId": "fixture-2", "token": strings.Repeat("be", 32)}, nil); err != nil {
		t.Fatal(err)
	}
	offMode := "off"
	if err := phone.Do(t.Context(), "PATCH", phone.SpacePath()+"/push", p.PushPreferences{LiveActivityMode: &offMode}, nil); err != nil {
		t.Fatal(err)
	}
	deliver(false, "")
}

func TestHubDualAPNsEnvLearningAndRelay(t *testing.T) {
	devTok := strings.Repeat("1a", 32)
	prodTok := strings.Repeat("2b", 32)

	var prodHits, devHits int
	prodAPNs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prodHits++
		tok := strings.TrimPrefix(r.URL.Path, "/3/device/")
		if tok == prodTok {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"reason":"BadDeviceToken"}`))
	}))
	defer prodAPNs.Close()

	devAPNs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		devHits++
		tok := strings.TrimPrefix(r.URL.Path, "/3/device/")
		if tok == devTok {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"reason":"BadDeviceToken"}`))
	}))
	defer devAPNs.Close()

	key := p.Token()
	publisher := &Hub{push: &pushclient.Providers{
		RelayKey: key,
		Topic:    "app.lever.mobile",
		Apple:    &apns2.Client{Host: prodAPNs.URL, HTTPClient: prodAPNs.Client()},
		AppleDev: &apns2.Client{Host: devAPNs.URL, HTTPClient: devAPNs.Client()},
	}}
	relaySrv := httptest.NewServer(publisher.Handler(nil))
	defer relaySrv.Close()

	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.Setup("owner", "a fixture password"); err != nil {
		t.Fatal(err)
	}
	h.push = &pushclient.Providers{Relay: &pushclient.RelayConfig{Origin: relaySrv.URL, Key: key, IOS: true}}

	var space, user string
	if err := h.db.QueryRow("SELECT space_id,user_id FROM memberships").Scan(&space, &user); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(h.Handler(nil))
	defer api.Close()

	makePhone := func() p.ClientState {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		m := p.Membership{Hub: h.identity, SpaceID: space, UserID: user, Role: p.Controller, DeviceID: p.NewID(), Token: p.Token()}
		if _, err := h.db.Exec("INSERT INTO devices(space_id,id,user_id,name,platform,role,pub,token,generation) VALUES(?,?,?,'iPhone','ios','controller',?,?,1)",
			space, m.DeviceID, user, []byte(pub), p.Digest([]byte(m.Token))); err != nil {
			t.Fatal(err)
		}
		return p.ClientState{Membership: m, Key: priv, Origin: api.URL}
	}

	// 1. Legacy dev phone (omits environment): first test push probes prod, falls back to dev via Relay,
	//    and learns apns_env='development' so subsequent pushes hit dev directly.
	devPhone := makePhone()
	if err := devPhone.Do(t.Context(), "PUT", devPhone.SpacePath()+"/push", p.PushRegistration{
		Token: devTok,
		Key:   make([]byte, 32),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := devPhone.Do(t.Context(), "POST", devPhone.SpacePath()+"/push/test", nil, nil); err != nil {
		t.Fatalf("legacy dev test push failed: %v", err)
	}
	if prodHits != 1 || devHits != 1 {
		t.Fatalf("expected 1 prod + 1 dev hit on first push, got prod=%d dev=%d", prodHits, devHits)
	}
	var learnedEnv string
	if err := h.db.QueryRow("SELECT apns_env FROM push_devices WHERE space_id=? AND device_id=?", space, devPhone.Membership.DeviceID).Scan(&learnedEnv); err != nil {
		t.Fatal(err)
	}
	if learnedEnv != pushclient.APNsEnvDevelopment {
		t.Fatalf("expected learned apns_env=development, got %q", learnedEnv)
	}

	prodHits, devHits = 0, 0
	if err := devPhone.Do(t.Context(), "POST", devPhone.SpacePath()+"/push/test", nil, nil); err != nil {
		t.Fatalf("second dev test push failed: %v", err)
	}
	if prodHits != 0 || devHits != 1 {
		t.Fatalf("expected direct dev hit after learning, got prod=%d dev=%d", prodHits, devHits)
	}

	// 2. TestFlight phone explicitly reports environment="production": routes directly to prod.
	prodPhone := makePhone()
	prodHits, devHits = 0, 0
	if err := prodPhone.Do(t.Context(), "PUT", prodPhone.SpacePath()+"/push", p.PushRegistration{
		Token:       prodTok,
		Key:         make([]byte, 32),
		Environment: pushclient.APNsEnvProduction,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := prodPhone.Do(t.Context(), "POST", prodPhone.SpacePath()+"/push/test", nil, nil); err != nil {
		t.Fatalf("prod test push failed: %v", err)
	}
	if prodHits != 1 || devHits != 0 {
		t.Fatalf("expected direct prod hit, got prod=%d dev=%d", prodHits, devHits)
	}
}
