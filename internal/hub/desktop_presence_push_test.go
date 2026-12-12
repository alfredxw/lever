package hub

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/pushclient"
	p "lever/internal/remoteproto"
)

func TestDesktopActiveSilencesPushAndClearedSync(t *testing.T) {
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

	var sentCount atomic.Int32
	fcm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentCount.Add(1)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"name":"ok"}`))
	}))
	defer fcm.Close()
	h.push = &pushclient.Providers{Android: fcm.Client(), FCMURL: fcm.URL, Firebase: &p.FirebaseClient{ProjectID: "test"}}

	api := httptest.NewServer(h.Handler(nil))
	defer api.Close()

	makeDevice := func(role p.Role, platform string) p.ClientState {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		m := p.Membership{Hub: h.identity, SpaceID: space, UserID: user, Role: role, DeviceID: p.NewID(), Token: p.Token()}
		_, err := h.db.Exec("INSERT INTO devices(space_id,id,user_id,name,platform,role,pub,token,generation) VALUES(?,?,?,'fixture',?,?,?,?,1)", space, m.DeviceID, user, platform, role, []byte(pub), p.Digest([]byte(m.Token)))
		if err != nil {
			t.Fatal(err)
		}
		return p.ClientState{Membership: m, Key: priv, Origin: api.URL}
	}

	phone := makeDevice(p.Controller, "android")
	host := makeDevice(p.Executor, "darwin")
	sub := p.PushRegistration{Token: p.Token(), Key: make([]byte, 32)}
	rand.Read(sub.Key)
	var settings p.PushSettings
	if err := phone.Do(t.Context(), "PUT", phone.SpacePath()+"/push", sub, &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.Enabled || !settings.SilenceWhenDesktopActive {
		t.Fatalf("expected push enabled and silenceWhenDesktopActive=true by default, got %+v", settings)
	}

	a := principal{device: host.Membership.DeviceID, user: user, space: space, token: p.Digest([]byte(host.Membership.Token))}
	chatID := p.NewID()
	topicID := p.NewID()
	queueRun := func(runID string) {
		t.Helper()
		if err := h.ingestPushNotices(t.Context(), a, []p.PushNoticeEvent{{
			EventID:      "run:" + runID + ":completed",
			Kind:         "result",
			SubKind:      "completed",
			ChatID:       chatID,
			SessionID:    topicID,
			RunID:        runID,
			SessionTitle: "c1",
		}}); err != nil {
			t.Fatal(err)
		}
	}

	// Mark Desktop active on Host -> push should be silenced
	if _, err := h.db.Exec("UPDATE devices SET desktop_active_until=? WHERE space_id=? AND id=?", time.Now().Add(time.Minute).Unix(), space, host.Membership.DeviceID); err != nil {
		t.Fatal(err)
	}
	queueRun(p.NewID())
	if more, err := h.deliverNext(t.Context()); err != nil || !more {
		t.Fatalf("deliverNext silenced: more=%v err=%v", more, err)
	}
	if got := sentCount.Load(); got != 0 {
		t.Fatalf("expected 0 pushes while desktop active, got %d", got)
	}

	// Simulate screen lock (desktop_active_until = 0) -> push should resume
	if _, err := h.db.Exec("UPDATE devices SET desktop_active_until=0 WHERE space_id=? AND id=?", space, host.Membership.DeviceID); err != nil {
		t.Fatal(err)
	}
	queueRun(p.NewID())
	if more, err := h.deliverNext(t.Context()); err != nil || !more {
		t.Fatalf("deliverNext locked: more=%v err=%v", more, err)
	}
	if got := sentCount.Load(); got != 1 {
		t.Fatalf("expected 1 push after screen lock, got %d", got)
	}

	// Disable silenceWhenDesktopActive via PATCH -> push fires even while Desktop is active
	off := false
	if err := phone.Do(t.Context(), "PATCH", phone.SpacePath()+"/push", p.PushPreferences{SilenceWhenDesktopActive: &off}, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.SilenceWhenDesktopActive {
		t.Fatalf("expected silenceWhenDesktopActive=false after PATCH, got %+v", settings)
	}
	if _, err := h.db.Exec("UPDATE devices SET desktop_active_until=? WHERE space_id=? AND id=?", time.Now().Add(time.Minute).Unix(), space, host.Membership.DeviceID); err != nil {
		t.Fatal(err)
	}
	queueRun(p.NewID())
	if more, err := h.deliverNext(t.Context()); err != nil || !more {
		t.Fatalf("deliverNext unsilenced: more=%v err=%v", more, err)
	}
	if got := sentCount.Load(); got != 2 {
		t.Fatalf("expected 2 pushes when silence disabled, got %d", got)
	}

	// Cleared sync round-trip (clear then restore)
	if err := phone.Do(t.Context(), "POST", phone.SpacePath()+"/cleared", p.ClearSync{
		DeviceID: host.Membership.DeviceID,
		Items:    []p.ClearMark{{SessionID: topicID, Sequence: 7}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	var cleared map[string]map[string]int64
	if err := phone.Do(t.Context(), "GET", phone.SpacePath()+"/cleared", nil, &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared[host.Membership.DeviceID][topicID] != 7 {
		t.Fatalf("unexpected cleared cursors: %+v", cleared)
	}
	if err := phone.Do(t.Context(), "POST", phone.SpacePath()+"/cleared", p.ClearSync{
		DeviceID: host.Membership.DeviceID,
		Items:    []p.ClearMark{{SessionID: topicID, Sequence: 0}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	cleared = nil
	if err := phone.Do(t.Context(), "GET", phone.SpacePath()+"/cleared", nil, &cleared); err != nil {
		t.Fatal(err)
	}
	if _, still := cleared[host.Membership.DeviceID][topicID]; still {
		t.Fatalf("expected restored topic to be removed from cleared cursors, got %+v", cleared)
	}
}

func TestPushEventFiltersEnrichedSealAndTestEndpoint(t *testing.T) {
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

	var lastPayload []byte
	var sentCount atomic.Int32
	fcm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentCount.Add(1)
		var body struct {
			Message struct {
				Notification map[string]string `json:"notification"`
				Data         map[string]string `json:"data"`
			} `json:"message"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		lastPayload = raw
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"name":"ok"}`))
	}))
	defer fcm.Close()
	h.push = &pushclient.Providers{Android: fcm.Client(), FCMURL: fcm.URL, Firebase: &p.FirebaseClient{ProjectID: "test"}}

	api := httptest.NewServer(h.Handler(nil))
	defer api.Close()

	makeDevice := func(role p.Role, platform, name string) p.ClientState {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		m := p.Membership{Hub: h.identity, SpaceID: space, UserID: user, Role: role, DeviceID: p.NewID(), Token: p.Token()}
		_, err := h.db.Exec("INSERT INTO devices(space_id,id,user_id,name,platform,role,pub,token,generation) VALUES(?,?,?,?,?,?,?,?,1)", space, m.DeviceID, user, name, platform, role, []byte(pub), p.Digest([]byte(m.Token)))
		if err != nil {
			t.Fatal(err)
		}
		return p.ClientState{Membership: m, Key: priv, Origin: api.URL}
	}

	phone := makeDevice(p.Controller, "android", "iPhone")
	host := makeDevice(p.Executor, "darwin", "MacBook Pro")
	sealKey := make([]byte, 32)
	rand.Read(sealKey)
	var settings p.PushSettings
	if err := phone.Do(t.Context(), "PUT", phone.SpacePath()+"/push", p.PushRegistration{Token: p.Token(), Key: sealKey}, &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.NotifyRequests || !settings.NotifyResults || !settings.NotifyFailures || settings.LiveActivityMode != "always" || settings.LiveActivitySilence {
		t.Fatalf("unexpected default push settings: %+v", settings)
	}

	// Only enable completed results; disable requests and failures.
	off := false
	mode := "attention"
	if err := phone.Do(t.Context(), "PATCH", phone.SpacePath()+"/push", p.PushPreferences{
		NotifyRequests:   &off,
		NotifyFailures:   &off,
		LiveActivityMode: &mode,
	}, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.NotifyRequests || !settings.NotifyResults || settings.NotifyFailures || settings.LiveActivityMode != "attention" {
		t.Fatalf("unexpected updated push settings: %+v", settings)
	}

	a := principal{device: host.Membership.DeviceID, user: user, space: space, token: p.Digest([]byte(host.Membership.Token))}
	agentID, chatID, topicID := p.NewID(), p.NewID(), p.NewID()
	reqID, failRunID := p.NewID(), p.NewID()
	// Pending request & failure should be filtered out by user preference.
	if err := h.ingestPushNotices(t.Context(), a, []p.PushNoticeEvent{
		{
			EventID:      "req:" + reqID,
			Kind:         "request",
			SubKind:      "approval",
			ChatID:       chatID,
			SessionID:    topicID,
			RequestID:    reqID,
			AgentID:      agentID,
			AgentName:    "Claude Architect",
			SessionTitle: "优化通知体验",
		},
		{
			EventID:      "run:" + failRunID + ":failed",
			Kind:         "failure",
			SubKind:      "failed",
			ChatID:       chatID,
			SessionID:    topicID,
			RunID:        failRunID,
			AgentID:      agentID,
			AgentName:    "Claude Architect",
			SessionTitle: "优化通知体验",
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
	if sentCount.Load() != 0 {
		t.Fatalf("expected 0 pushes when requests/failures disabled, got %d", sentCount.Load())
	}

	// Completed run should deliver with enriched sealed metadata and generic plaintext.
	doneRunID := p.NewID()
	if err := h.ingestPushNotices(t.Context(), a, []p.PushNoticeEvent{{
		EventID:      "run:" + doneRunID + ":completed",
		Kind:         "result",
		SubKind:      "completed",
		ChatID:       chatID,
		SessionID:    topicID,
		RunID:        doneRunID,
		AgentID:      agentID,
		AgentName:    "Claude Architect",
		SessionTitle: "优化通知体验",
	}}); err != nil {
		t.Fatal(err)
	}
	if more, err := h.deliverNext(t.Context()); err != nil || !more {
		t.Fatalf("deliverNext result: more=%v err=%v", more, err)
	}
	if sentCount.Load() != 1 {
		t.Fatalf("expected 1 push for completed result, got %d", sentCount.Load())
	}
	var parsed struct {
		Message struct {
			Notification map[string]string `json:"notification"`
			Data         map[string]string `json:"data"`
		} `json:"message"`
	}
	if err := json.Unmarshal(lastPayload, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Message.Notification["title"] != "Lever" || parsed.Message.Notification["body"] != "New run result" {
		t.Fatalf("unexpected generic plaintext alert: %+v", parsed.Message.Notification)
	}
	opened, err := p.OpenPush(parsed.Message.Data["lever"], sealKey)
	if err != nil {
		t.Fatal(err)
	}
	if opened.AgentName != "Claude Architect" || opened.SessionTitle != "优化通知体验" || opened.DeviceName != "MacBook Pro" || opened.Summary == "" {
		t.Fatalf("expected enriched sealed metadata, got %+v", opened)
	}

	// Updating push locale to zh-CN switches test push payload to Chinese.
	zhLocale := "zh-CN"
	if err := phone.Do(t.Context(), "PATCH", phone.SpacePath()+"/push", p.PushPreferences{Locale: &zhLocale}, &settings); err != nil {
		t.Fatalf("patch push locale: %v", err)
	}

	// Test push endpoint delivers immediately.
	var ok bool
	if err := phone.Do(t.Context(), "POST", phone.SpacePath()+"/push/test", nil, &ok); err != nil || !ok {
		t.Fatalf("test push endpoint failed: ok=%v err=%v", ok, err)
	}
	if sentCount.Load() != 2 {
		t.Fatalf("expected 2 total pushes after test push, got %d", sentCount.Load())
	}
	var testParsed struct {
		Message struct {
			Notification map[string]string `json:"notification"`
			Data         map[string]string `json:"data"`
		} `json:"message"`
	}
	if err := json.Unmarshal(lastPayload, &testParsed); err != nil {
		t.Fatal(err)
	}
	if testParsed.Message.Notification["body"] != "Lever 推送通道连接正常" {
		t.Fatalf("expected zh-CN generic test alert, got %+v", testParsed.Message.Notification)
	}
}
