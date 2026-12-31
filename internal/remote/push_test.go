package remote

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sideshow/apns2"
	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/pushclient"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestDirectLANPushAndLiveActivity(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	var deliveries []struct {
		pushType string
		body     []byte
	}
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		deliveries = append(deliveries, struct {
			pushType string
			body     []byte
		}{pushType: r.Header.Get("apns-push-type"), body: b})
	}))
	defer apns.Close()

	h := &Host{App: a, ctx: t.Context(), pushWake: make(chan struct{}, 1)}
	h.SetPushProviders(&pushclient.Providers{
		Topic: "app.lever.mobile",
		Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()},
	})

	id := a.Store.DeviceID
	scope := model.SharedScope{HubID: id, SpaceID: id}
	ctrlID := "ios-phone-1"
	cred := p.Membership{
		Hub:       p.Identity{ID: id},
		SpaceID:   id,
		SpaceKind: "personal",
		UserID:    "local",
		DeviceID:  id,
		Role:      p.Workstation,
	}
	agent := model.Agent{ID: "agent-1", Name: "Coder"}
	chat := model.Chat{ID: "chat-1", AgentID: "agent-1", Title: "Fix Live Activity"}
	sess := model.Session{ID: "sess-1", ChatID: "chat-1", AgentID: "agent-1", Kind: "main"}
	err = a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES(?,?,?, ?,1,1,1,'e1')`,
			id, id, "", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)`, id, id, p.AccessChat); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES(?,?,?,?,'iPhone')`,
			id, id, ctrlID, []byte("01234567890123456789012345678901")); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES(?,?)`, agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)`, chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)`, sess.ID, sess.ChatID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	actor := peerActor{scope: scope, user: "local", device: ctrlID}
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var rbody io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rbody = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, rbody)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.servePeer(rec, req, actor)
		return rec
	}

	// 1. Check GET /peer/v1/push reports available=true.
	rec := call("GET", "/peer/v1/push", nil)
	if rec.Code != 200 {
		t.Fatalf("GET push: %d %s", rec.Code, rec.Body.String())
	}
	var settings p.PushSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &settings); err != nil || !settings.Available || settings.Enabled {
		t.Fatalf("unexpected settings: %+v, err=%v", settings, err)
	}

	// 2. Register Push-to-Start WITHOUT enabling regular Alert Push (decoupled).
	rec = call("PUT", "/peer/v1/push/live-activity-start", p.LiveActivityStartRegistration{Token: strings.Repeat("de", 32)})
	if rec.Code != 200 {
		t.Fatalf("PUT live-activity-start: %d %s", rec.Code, rec.Body.String())
	}

	// Insert an active running run -> should trigger direct Push-to-Start with space="direct:<deviceId>".
	nowISO := time.Now().UTC().Format(time.RFC3339Nano)
	run := model.Run{ID: "run-1", SessionID: sess.ID, ChatID: chat.ID, AgentID: agent.ID, Status: "running", CreatedAt: nowISO, StartedAt: nowISO}
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)`,
			run.ID, run.SessionID, run.ChatID, run.AgentID, "cmd-1", "h1", run.Status, store.JSON(run))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.reconcileDirectLiveActivities(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent, err := h.deliverDirectLiveActivity(t.Context())
	if err != nil || !sent || len(deliveries) != 1 {
		t.Fatalf("expected direct Push-to-Start delivery, sent=%v err=%v len=%d", sent, err, len(deliveries))
	}
	var startDoc struct {
		Aps struct {
			Event      string         `json:"event"`
			StaleDate  int64          `json:"stale-date"`
			Attributes map[string]any `json:"attributes"`
		} `json:"aps"`
	}
	if err := json.Unmarshal(deliveries[0].body, &startDoc); err != nil {
		t.Fatal(err)
	}
	if startDoc.Aps.Event != "start" || startDoc.Aps.StaleDate <= 0 || startDoc.Aps.Attributes["space"] != "direct:"+id {
		t.Fatalf("unexpected direct start payload: %+v", startDoc.Aps)
	}

	// 3. Register activity push token with matching baseline -> no redundant push.
	deliveries = nil
	rec = call("PUT", "/peer/v1/push/live-activity", p.LiveActivityRegistration{
		ActivityID: "act-1",
		Token:      strings.Repeat("bc", 32),
		State:      &p.LiveActivityBaseline{Phase: "running", RunningCount: 1},
	})
	if rec.Code != 200 {
		t.Fatalf("PUT live-activity: %d %s", rec.Code, rec.Body.String())
	}
	if sent, err := h.deliverDirectLiveActivity(t.Context()); err != nil || sent {
		t.Fatalf("expected no redundant push after matching baseline: sent=%v err=%v", sent, err)
	}

	// 4. Enable encrypted Alert Push and send a test notification.
	sealKey := make([]byte, 32)
	_, _ = rand.Read(sealKey)
	rec = call("PUT", "/peer/v1/push", p.PushRegistration{Token: strings.Repeat("aa", 32), Key: sealKey})
	if rec.Code != 200 {
		t.Fatalf("PUT push: %d %s", rec.Code, rec.Body.String())
	}
	rec = call("POST", "/peer/v1/push/test", nil)
	if rec.Code != 200 || len(deliveries) != 1 || deliveries[0].pushType != "alert" {
		t.Fatalf("POST push/test failed: code=%d deliveries=%d", rec.Code, len(deliveries))
	}
	var alertDoc struct {
		Lever string `json:"lever"`
	}
	if err := json.Unmarshal(deliveries[0].body, &alertDoc); err != nil {
		t.Fatal(err)
	}
	opened, err := p.OpenPush(alertDoc.Lever, sealKey)
	if err != nil || opened.Kind != "test" || opened.DeviceID != id {
		t.Fatalf("failed to decrypt direct test push: %+v err=%v", opened, err)
	}

	// 5. Complete run-1 -> both encrypted result Alert Push AND two-phase Live Activity update fire!
	deliveries = nil
	seenReqs := map[string]bool{}
	seenRuns := map[string]int64{}
	run.Status = "completed"
	run.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE runs SET status=?,data=? WHERE id=?`, run.Status, store.JSON(run), run.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.scanDirectPushEvents(t.Context(), seenReqs, seenRuns); err != nil {
		t.Fatal(err)
	}
	if err := h.reconcileDirectLiveActivities(t.Context()); err != nil {
		t.Fatal(err)
	}
	if sent, err := h.deliverDirectPushNext(t.Context()); err != nil || !sent {
		t.Fatalf("expected direct alert push on run completion: sent=%v err=%v", sent, err)
	}
	if sent, err := h.deliverDirectLiveActivity(t.Context()); err != nil || !sent {
		t.Fatalf("expected direct live activity finishing update: sent=%v err=%v", sent, err)
	}
	if len(deliveries) != 2 {
		t.Fatalf("expected 2 deliveries (alert + liveactivity), got %d", len(deliveries))
	}
	var resultAlert struct {
		Lever string `json:"lever"`
	}
	_ = json.Unmarshal(deliveries[0].body, &resultAlert)
	openedResult, err := p.OpenPush(resultAlert.Lever, sealKey)
	if err != nil || openedResult.Kind != "result" || openedResult.AgentName != "Coder" || openedResult.SessionID != "" || openedResult.SessionTitle != "" {
		t.Fatalf("unexpected direct result push (main chat must omit chat title): %+v err=%v", openedResult, err)
	}
	var finishDoc struct {
		Aps struct {
			Event string         `json:"event"`
			Alert map[string]any `json:"alert"`
			State struct {
				Phase          string `json:"phase"`
				CompletedCount int    `json:"completedCount"`
			} `json:"content-state"`
		} `json:"aps"`
	}
	_ = json.Unmarshal(deliveries[1].body, &finishDoc)
	if finishDoc.Aps.Event != "update" || finishDoc.Aps.State.Phase != "completed" || finishDoc.Aps.State.CompletedCount != 1 || finishDoc.Aps.Alert != nil {
		t.Fatalf("unexpected direct finishing update (regular push active -> no duplicate alert): %+v", finishDoc.Aps)
	}

	// Fast-forward dismiss_at -> Phase 2 silent end!
	deliveries = nil
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE remote_live_activities SET dismiss_at=unixepoch()-1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if sent, err := h.deliverDirectLiveActivity(t.Context()); err != nil || !sent || len(deliveries) != 1 {
		t.Fatalf("expected silent end after hold expiry: sent=%v err=%v len=%d", sent, err, len(deliveries))
	}
	var endDoc struct {
		Aps struct {
			Event string `json:"event"`
		} `json:"aps"`
	}
	_ = json.Unmarshal(deliveries[0].body, &endDoc)
	if endDoc.Aps.Event != "end" {
		t.Fatalf("expected end event, got %+v", endDoc.Aps)
	}
}

func TestDirectLANDualAPNsEnvFallbackAndLearning(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	devTok := strings.Repeat("5a", 32)
	var prodHits, devHits int
	prodAPNs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prodHits++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"reason":"BadDeviceToken"}`))
	}))
	defer prodAPNs.Close()
	devAPNs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		devHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer devAPNs.Close()

	h := &Host{App: a, ctx: t.Context(), pushWake: make(chan struct{}, 1)}
	h.SetPushProviders(&pushclient.Providers{
		Topic:    "app.lever.mobile",
		Apple:    &apns2.Client{Host: prodAPNs.URL, HTTPClient: prodAPNs.Client()},
		AppleDev: &apns2.Client{Host: devAPNs.URL, HTTPClient: devAPNs.Client()},
	})

	id := a.Store.DeviceID
	ctrlID := "ios-dev-phone"
	cred := p.Membership{Hub: p.Identity{ID: id}, SpaceID: id, SpaceKind: "personal", UserID: "local", DeviceID: id, Role: p.Workstation}
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES(?,?,?,?,1,1,1,'e1')`,
			id, id, "", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)`, id, id, p.AccessChat); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES(?,?,?,?,'iPhone')`,
			id, id, ctrlID, []byte("01234567890123456789012345678901"))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	actor := peerActor{scope: model.SharedScope{HubID: id, SpaceID: id}, user: "local", device: ctrlID}
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var rbody io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rbody = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, rbody)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.servePeer(rec, req, actor)
		return rec
	}

	sealKey := make([]byte, 32)
	_, _ = rand.Read(sealKey)
	if rec := call("PUT", "/peer/v1/push", p.PushRegistration{Token: devTok, Key: sealKey}); rec.Code != 200 {
		t.Fatalf("PUT push: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("POST", "/peer/v1/push/test", nil); rec.Code != 200 {
		t.Fatalf("first test push failed: %d %s", rec.Code, rec.Body.String())
	}
	if prodHits != 1 || devHits != 1 {
		t.Fatalf("expected prod fallback to dev, got prod=%d dev=%d", prodHits, devHits)
	}
	prodHits, devHits = 0, 0
	if rec := call("POST", "/peer/v1/push/test", nil); rec.Code != 200 {
		t.Fatalf("second test push failed: %d %s", rec.Code, rec.Body.String())
	}
	if prodHits != 0 || devHits != 1 {
		t.Fatalf("expected learned direct dev hit, got prod=%d dev=%d", prodHits, devHits)
	}
}

func TestPushNoticesScriptNoticeAndCustomNotifiedSuppression(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	var delivered []p.PushNotice
	sealKey := make([]byte, 32)
	_, _ = rand.Read(sealKey)
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Lever string `json:"lever"`
		}
		if json.NewDecoder(r.Body).Decode(&body) == nil && body.Lever != "" {
			if n, err := p.OpenPush(body.Lever, sealKey); err == nil {
				delivered = append(delivered, n)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer apns.Close()

	h := &Host{App: a, ctx: t.Context(), pushWake: make(chan struct{}, 1)}
	h.SetPushProviders(&pushclient.Providers{
		Topic: "app.lever.mobile",
		Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()},
	})

	id := a.Store.DeviceID
	ctrlID := "ios-phone-watch"
	cred := p.Membership{Hub: p.Identity{ID: id}, SpaceID: id, SpaceKind: "personal", UserID: "local", DeviceID: id, Role: p.Workstation}
	nowISO := time.Now().UTC().Format(time.RFC3339Nano)
	var startSeq int64
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES(?,?,?,?,1,1,1,'e1')`,
			id, id, "", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)`, id, id, p.AccessChat); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES(?,?,?,?,'iPhone')`,
			id, id, ctrlID, []byte("01234567890123456789012345678901")); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_push_devices(hub,space,controller,platform,token,apns_env,locale,seal_key,silence_when_desktop_active,notify_requests,notify_results,notify_failures)
			VALUES(?,?,?,'ios',?,'production','zh-CN',?,0,1,1,1)`, id, id, ctrlID, strings.Repeat("ab", 32), sealKey); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES('agent-1',?)`, store.JSON(model.Agent{ID: "agent-1", Name: "Watcher"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('chat-1','agent-1',?)`, store.JSON(model.Chat{ID: "chat-1", AgentID: "agent-1", Title: "Deploy"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES('topic-1','chat-1','topic',?)`, store.JSON(model.Session{ID: "topic-1", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic", Title: "Release #42"})); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	startSeq, _ = a.Store.LatestEventSequence(t.Context())
	h.directNoticeSeq.Store(startSeq)

	// Emit a custom script-notification, a completed run with CustomNotified=true (suppressed),
	// and a failed run with CustomNotified=true (still delivered).
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if err := store.Event(tx, model.Event{
			Type:      "script-notification",
			ChatID:    "chat-1",
			SessionID: "topic-1",
			RunID:     "run-custom-ok",
			ScriptNotification: &model.ScriptNotification{
				ID:        "notice-42",
				Title:     "Approval gate",
				Body:      "Canary waiting",
				Severity:  "info",
				CreatedAt: nowISO,
			},
		}); err != nil {
			return err
		}
		okRun := model.Run{
			ID: "run-custom-ok", SessionID: "topic-1", ChatID: "chat-1", AgentID: "agent-1",
			Status: "completed", CustomNotified: true, CreatedAt: nowISO, FinishedAt: nowISO,
		}
		if err := store.InsertRun(tx, &okRun, "cmd-ok", "hash-ok"); err != nil {
			return err
		}
		failRun := model.Run{
			ID: "run-custom-fail", SessionID: "topic-1", ChatID: "chat-1", AgentID: "agent-1",
			Status: "failed", CustomNotified: true, CreatedAt: nowISO, FinishedAt: nowISO,
		}
		return store.InsertRun(tx, &failRun, "cmd-fail", "hash-fail")
	}); err != nil {
		t.Fatal(err)
	}

	// Direct LAN push should deliver script_notice (with SubKind+NoticeID) + failed, NOT run-custom-ok.
	if err := h.scanDirectPushEvents(t.Context(), map[string]bool{}, map[string]int64{}); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := h.deliverDirectPushNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	if len(delivered) != 2 {
		t.Fatalf("expected 2 direct APNs deliveries, got %d: %+v", len(delivered), delivered)
	}
	var gotScript, gotFail bool
	for _, n := range delivered {
		if n.SubKind == "script_notice" {
			gotScript = true
			if n.NoticeID != "notice-42" || n.Summary != "Approval gate · Canary waiting" || n.SessionID != "topic-1" {
				t.Fatalf("unexpected direct script_notice payload: %+v", n)
			}
		} else if n.Kind == "failure" && n.RunID == "run-custom-fail" {
			gotFail = true
		} else {
			t.Fatalf("unexpected extra direct push delivery: %+v", n)
		}
	}
	if !gotScript || !gotFail {
		t.Fatalf("expected both script_notice and failure deliveries, got %+v", delivered)
	}
}

func TestDirectPushScriptNoticeDecoupledFromNotifyResultsAndDistinctTags(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	var delivered []p.PushNotice
	var collapseIDs []string
	sealKey := make([]byte, 32)
	_, _ = rand.Read(sealKey)
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		collapseIDs = append(collapseIDs, r.Header.Get("apns-collapse-id"))
		var body struct {
			Lever string `json:"lever"`
		}
		if json.NewDecoder(r.Body).Decode(&body) == nil && body.Lever != "" {
			if n, err := p.OpenPush(body.Lever, sealKey); err == nil {
				delivered = append(delivered, n)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer apns.Close()

	h := &Host{App: a, ctx: t.Context(), pushWake: make(chan struct{}, 1)}
	h.SetPushProviders(&pushclient.Providers{
		Topic: "app.lever.mobile",
		Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()},
	})

	id := a.Store.DeviceID
	ctrlID := "ios-phone-alerts"
	cred := p.Membership{Hub: p.Identity{ID: id}, SpaceID: id, SpaceKind: "personal", UserID: "local", DeviceID: id, Role: p.Workstation}
	nowISO := time.Now().UTC().Format(time.RFC3339Nano)
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES(?,?,?,?,1,1,1,'e1')`,
			id, id, "", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)`, id, id, p.AccessChat); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES(?,?,?,?,'iPhone')`,
			id, id, ctrlID, []byte("01234567890123456789012345678901")); err != nil {
			return err
		}
		// notify_results=0, notify_alerts=1: completed runs suppressed, script notices delivered.
		if _, err := tx.Exec(`INSERT INTO remote_push_devices(hub,space,controller,platform,token,apns_env,locale,seal_key,silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures)
			VALUES(?,?,?,'ios',?,'production','zh-CN',?,0,1,1,0,1)`, id, id, ctrlID, strings.Repeat("cd", 32), sealKey); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES('agent-1',?)`, store.JSON(model.Agent{ID: "agent-1", Name: "Watcher"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('chat-1','agent-1',?)`, store.JSON(model.Chat{ID: "chat-1", AgentID: "agent-1", Title: "Oncall"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES('topic-1','chat-1','topic',?)`, store.JSON(model.Session{ID: "topic-1", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic", Title: "Patrol"})); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	startSeq, _ := a.Store.LatestEventSequence(t.Context())
	h.directNoticeSeq.Store(startSeq)

	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		for _, nid := range []string{"notice-a", "notice-b"} {
			if err := store.Event(tx, model.Event{
				Type:      "script-notification",
				ChatID:    "chat-1",
				SessionID: "topic-1",
				RunID:     "run-same",
				ScriptNotification: &model.ScriptNotification{
					ID:        nid,
					Title:     "Alert " + nid,
					Body:      "Details for " + nid,
					Severity:  "info",
					CreatedAt: nowISO,
				},
			}); err != nil {
				return err
			}
		}
		plainDone := model.Run{
			ID: "run-plain-done", SessionID: "topic-1", ChatID: "chat-1", AgentID: "agent-1",
			Status: "completed", CreatedAt: nowISO, FinishedAt: nowISO,
		}
		return store.InsertRun(tx, &plainDone, "cmd-plain", "hash-plain")
	}); err != nil {
		t.Fatal(err)
	}

	if err := h.scanDirectPushEvents(t.Context(), map[string]bool{}, map[string]int64{}); err != nil {
		t.Fatal(err)
	}
	// Simulate a temporary read failure after the key has moved out of SQLite.
	if err := a.Store.Secrets.Set(store.HostSecretNamespace, store.PushSealSecretKey(id, id, ctrlID), sealKey); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.DB.Exec("UPDATE remote_push_devices SET seal_key=?", []byte{}); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(a.Store.Dir, "secrets", store.HostSecretNamespace+".vault")
	if err := os.Rename(vault, vault+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(vault, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.deliverDirectPushNext(t.Context()); err == nil || !strings.Contains(err.Error(), "read notification key") {
		t.Fatalf("expected retryable key lookup error, got %v", err)
	}
	var queued, delayed int
	if err := a.Store.DB.QueryRow("SELECT count(*),sum(attempts=1 AND due>?) FROM remote_push_outbox", time.Now().Unix()).Scan(&queued, &delayed); err != nil || queued != 2 || delayed != 1 {
		t.Fatalf("queued=%d delayed=%d err=%v", queued, delayed, err)
	}
	if err := os.Remove(vault); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(vault+".saved", vault); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.DB.Exec("UPDATE remote_push_outbox SET due=0"); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := h.deliverDirectPushNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	if len(delivered) != 2 {
		t.Fatalf("expected 2 script_notice deliveries with notify_results=0, got %d (%+v)", len(delivered), delivered)
	}
	if len(collapseIDs) != 2 || collapseIDs[0] == "" || collapseIDs[1] == "" || collapseIDs[0] == collapseIDs[1] {
		t.Fatalf("expected distinct non-empty APNs collapse IDs for two notices in same run, got %+v", collapseIDs)
	}
}

func TestDirectPushSessionTitleMainVsTopicAndDeviceName(t *testing.T) {
	if got := normalizePushDeviceName("Work-MacBook-Pro.local"); got != "Work-MacBook-Pro" {
		t.Fatalf("expected .local stripped from hostname, got %q", got)
	}
	if got := normalizePushDeviceName(".local"); got != ".local" {
		t.Fatalf("expected bare .local preserved, got %q", got)
	}

	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	var delivered []p.PushNotice
	sealKey := make([]byte, 32)
	_, _ = rand.Read(sealKey)
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Lever string `json:"lever"`
		}
		if json.NewDecoder(r.Body).Decode(&body) == nil && body.Lever != "" {
			if n, err := p.OpenPush(body.Lever, sealKey); err == nil {
				delivered = append(delivered, n)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer apns.Close()

	h := &Host{App: a, ctx: t.Context(), pushWake: make(chan struct{}, 1)}
	h.relayCloud = newRelayCloudManager(h)
	h.relayCloud.cloudDeviceName = "Office Mac"
	h.SetPushProviders(&pushclient.Providers{
		Topic: "app.lever.mobile",
		Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()},
	})

	id := a.Store.DeviceID
	ctrlID := "ios-phone-titles"
	cred := p.Membership{Hub: p.Identity{ID: id}, SpaceID: id, SpaceKind: "personal", UserID: "local", DeviceID: id, Role: p.Workstation}
	nowISO := time.Now().UTC().Format(time.RFC3339Nano)
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES(?,?,?,?,1,1,1,'e1')`,
			id, id, "", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)`, id, id, p.AccessChat); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES(?,?,?,?,'iPhone')`,
			id, id, ctrlID, []byte("01234567890123456789012345678901")); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_push_devices(hub,space,controller,platform,token,apns_env,locale,seal_key,silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures)
			VALUES(?,?,?,'ios',?,'production','zh-CN',?,0,1,1,1,1)`, id, id, ctrlID, strings.Repeat("ef", 32), sealKey); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES('agent-1',?)`, store.JSON(model.Agent{ID: "agent-1", Name: "Coder"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('chat-1','agent-1',?)`, store.JSON(model.Chat{ID: "chat-1", AgentID: "agent-1", Title: "Legacy Stale Chat Title"})); err != nil {
			return err
		}
		// Main session with synced title matching chat.Title: must still omit SessionTitle.
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-main','chat-1','main',?,?)`,
			store.JSON(model.Session{ID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Kind: "main", Title: "Legacy Stale Chat Title"}),
			store.JSON(model.Conversation{ID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Kind: "main", Title: "Legacy Stale Chat Title"})); err != nil {
			return err
		}
		// Topic with explicit data.title.
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('topic-named','chat-1','topic',?,?)`,
			store.JSON(model.Session{ID: "topic-named", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic", Title: "Refactor Push"}),
			store.JSON(model.Conversation{ID: "topic-named", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic", Title: "Old Preview"})); err != nil {
			return err
		}
		// Newly started topic whose data.title is empty while activity.title already has prompt preview.
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('topic-activity','chat-1','topic',?,?)`,
			store.JSON(model.Session{ID: "topic-activity", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic"}),
			store.JSON(model.Conversation{ID: "topic-activity", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic", Title: "Check CI failure"})); err != nil {
			return err
		}
		// Completely untitled topic: must leave SessionTitle empty instead of leaking chat.Title.
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES('topic-empty','chat-1','topic',?)`,
			store.JSON(model.Session{ID: "topic-empty", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic"})); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	startSeq, _ := a.Store.LatestEventSequence(t.Context())
	h.directNoticeSeq.Store(startSeq)

	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		runs := []model.Run{
			{ID: "run-main", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Input: "帮我看一下 **iOS** 推送内容", Status: "completed", CreatedAt: nowISO, FinishedAt: nowISO},
			{ID: "run-main-steer", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Input: "initial prompt", Items: []model.Item{{ID: "u-1", Kind: "user", Message: &model.Message{ID: "u-1", Input: "改成用最新用户消息当副标题"}}}, Status: "completed", CreatedAt: nowISO, FinishedAt: nowISO},
			{ID: "run-main-receipt-one", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Input: "[Delegation receipt] Review these results...", DelegationReceipts: []model.DelegationReceipt{{Title: "Refactor Push", Status: "completed"}}, Status: "completed", CreatedAt: nowISO, FinishedAt: nowISO},
			{ID: "run-main-receipt-multi", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Input: "[Delegation receipt] Review these results...", DelegationReceipts: []model.DelegationReceipt{{Title: "Task A", Status: "completed"}, {Title: "Task B", Status: "completed"}}, Status: "completed", CreatedAt: nowISO, FinishedAt: nowISO},
			{ID: "run-named", SessionID: "topic-named", ChatID: "chat-1", AgentID: "agent-1", Status: "completed", CreatedAt: nowISO, FinishedAt: nowISO},
			{ID: "run-activity", SessionID: "topic-activity", ChatID: "chat-1", AgentID: "agent-1", Status: "completed", CreatedAt: nowISO, FinishedAt: nowISO},
			{ID: "run-empty", SessionID: "topic-empty", ChatID: "chat-1", AgentID: "agent-1", Status: "completed", CreatedAt: nowISO, FinishedAt: nowISO},
		}
		for _, r := range runs {
			rc := r
			if err := store.InsertRun(tx, &rc, "cmd-"+r.ID, "hash-"+r.ID); err != nil {
				return err
			}
		}
		// Script notification on topic-named whose title equals topic title should not duplicate it in Summary.
		return store.Event(tx, model.Event{
			Type:      "script-notification",
			ChatID:    "chat-1",
			SessionID: "topic-named",
			RunID:     "run-named",
			ScriptNotification: &model.ScriptNotification{
				ID:        "notice-dedup",
				Title:     "Refactor Push",
				Body:      "All checks passed",
				Severity:  "info",
				CreatedAt: nowISO,
			},
		})
	}); err != nil {
		t.Fatal(err)
	}

	if err := h.scanDirectPushEvents(t.Context(), map[string]bool{}, map[string]int64{}); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := h.deliverDirectPushNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}

	byKey := map[string]p.PushNotice{}
	for _, n := range delivered {
		if n.DeviceName != "Office Mac" {
			t.Fatalf("expected cloud device name 'Office Mac', got %+v", n)
		}
		if n.NoticeID != "" {
			byKey[n.NoticeID] = n
		} else {
			byKey[n.RunID] = n
		}
	}
	if got := byKey["run-main"]; got.SessionID != "" || got.SessionTitle != "帮我看一下 iOS 推送内容" {
		t.Fatalf("main chat push must use cleaned current user message (not legacy chat title): %+v", got)
	}
	if got := byKey["run-main-steer"]; got.SessionID != "" || got.SessionTitle != "改成用最新用户消息当副标题" {
		t.Fatalf("steered main chat push must use latest steered user message: %+v", got)
	}
	if got := byKey["run-main-receipt-one"]; got.SessionID != "" || got.SessionTitle != "Refactor Push" {
		t.Fatalf("single receipt main chat push must use receipt task title: %+v", got)
	}
	if got := byKey["run-main-receipt-multi"]; got.SessionID != "" || got.SessionTitle != "Task A 等 2 项" {
		t.Fatalf("multi receipt main chat push mismatch: %+v", got)
	}
	if got := byKey["run-named"]; got.SessionID != "topic-named" || got.SessionTitle != "Refactor Push" {
		t.Fatalf("named topic push mismatch: %+v", got)
	}
	if got := byKey["run-activity"]; got.SessionID != "topic-activity" || got.SessionTitle != "Check CI failure" {
		t.Fatalf("untitled topic with activity title mismatch: %+v", got)
	}
	if got := byKey["run-empty"]; got.SessionID != "topic-empty" || got.SessionTitle != "" {
		t.Fatalf("empty topic must not fall back to chat title: %+v", got)
	}
	if got := byKey["notice-dedup"]; got.SessionTitle != "Refactor Push" || got.Summary != "All checks passed" {
		t.Fatalf("expected duplicate topic title omitted from script_notice summary: %+v", got)
	}
}

func TestDirectPushSuppressesAutoWakeTopicDuplicatesAndAlreadyReadRuns(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	var delivered []p.PushNotice
	sealKey := make([]byte, 32)
	_, _ = rand.Read(sealKey)
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Lever string `json:"lever"`
		}
		if json.NewDecoder(r.Body).Decode(&body) == nil && body.Lever != "" {
			if n, err := p.OpenPush(body.Lever, sealKey); err == nil {
				delivered = append(delivered, n)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer apns.Close()

	h := &Host{App: a, ctx: t.Context(), pushWake: make(chan struct{}, 1)}
	h.SetPushProviders(&pushclient.Providers{
		Topic: "app.lever.mobile",
		Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()},
	})

	id := a.Store.DeviceID
	ctrlID := "ios-phone-dedup"
	cred := p.Membership{Hub: p.Identity{ID: id}, SpaceID: id, SpaceKind: "personal", UserID: "local", DeviceID: id, Role: p.Workstation}
	nowISO := time.Now().UTC().Format(time.RFC3339Nano)
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES(?,?,?,?,1,1,1,'e1')`,
			id, id, "", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)`, id, id, p.AccessChat); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES(?,?,?,?,'iPhone')`,
			id, id, ctrlID, []byte("01234567890123456789012345678901")); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_push_devices(hub,space,controller,platform,token,apns_env,locale,seal_key,silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures)
			VALUES(?,?,?,'ios',?,'production','zh-CN',?,0,1,1,1,1)`, id, id, ctrlID, strings.Repeat("99", 32), sealKey); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES('agent-1',?)`, store.JSON(model.Agent{ID: "agent-1", Name: "Coder"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('chat-1','agent-1',?)`, store.JSON(model.Chat{ID: "chat-1", AgentID: "agent-1", Title: "Main"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-main','chat-1','main',?,?)`,
			store.JSON(model.Session{ID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Kind: "main"}),
			store.JSON(model.Conversation{ID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Kind: "main", UnreadSequence: 20, ReadSequence: 10})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('topic-bg','chat-1','topic',?,?)`,
			store.JSON(model.Session{ID: "topic-bg", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic", Title: "BG Task"}),
			store.JSON(model.Conversation{ID: "topic-bg", ChatID: "chat-1", AgentID: "agent-1", Kind: "topic", Title: "BG Task", UnreadSequence: 5})); err != nil {
			return err
		}
		parentRun := model.Run{ID: "run-parent", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Status: "completed", CreatedAt: nowISO}
		if err := store.InsertRun(tx, &parentRun, "cmd-parent", "h-parent"); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES('del-1','run-parent','rk-1','ih-1',?)`,
			store.JSON(model.Delegation{ID: "del-1", ParentSessionID: "sess-main", ParentRunID: "run-parent", AgentID: "agent-1", ChatID: "chat-1", SessionID: "topic-bg", AutoWake: true})); err != nil {
			return err
		}

		// 1. Auto-wake background topic completed -> SUPPRESSED.
		bgDone := model.Run{ID: "run-bg-done", SessionID: "topic-bg", ChatID: "chat-1", AgentID: "agent-1", Status: "completed", AutoWakeReceipt: true, CreatedAt: nowISO, FinishedAt: nowISO}
		if err := store.InsertRun(tx, &bgDone, "cmd-bg-done", "h-bg-done"); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
			VALUES('dr-1','del-1','sess-main','run-parent','run-bg-done','rk-1','ih-1',1,1,0,'',?)`, nowISO); err != nil {
			return err
		}

		// 2. Auto-wake background topic failed -> SUPPRESSED (parent will receive receipt).
		bgFail := model.Run{ID: "run-bg-fail", SessionID: "topic-bg", ChatID: "chat-1", AgentID: "agent-1", Status: "failed", AutoWakeReceipt: true, CreatedAt: nowISO, FinishedAt: nowISO}
		if err := store.InsertRun(tx, &bgFail, "cmd-bg-fail", "h-bg-fail"); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
			VALUES('dr-2','del-1','sess-main','run-parent','run-bg-fail','rk-2','ih-2',2,1,0,'',?)`, nowISO); err != nil {
			return err
		}

		// 3. Auto-wake background topic paused by loop guardrail -> STILL DELIVERED.
		bgPaused := model.Run{ID: "run-bg-paused", SessionID: "topic-bg", ChatID: "chat-1", AgentID: "agent-1", Status: "paused", AutoWakeReceipt: true, Guardrail: &model.RunGuardrail{Kind: "loop", TriggeredAt: nowISO}, CreatedAt: nowISO}
		if err := store.InsertRun(tx, &bgPaused, "cmd-bg-paused", "h-bg-paused"); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
			VALUES('dr-3','del-1','sess-main','run-parent','run-bg-paused','rk-3','ih-3',3,1,0,'',?)`, nowISO); err != nil {
			return err
		}

		// 4. Pending approval request on auto-wake background topic -> STILL DELIVERED.
		req := model.Request{ID: "req-bg", RunID: "run-bg-paused", ChatID: "chat-1", SessionID: "topic-bg", Kind: "approval", Status: "pending", Title: "Run test"}
		if _, err := tx.Exec(`INSERT INTO requests(id,run_id,chat_id,status,data) VALUES(?,?,?,?,?)`, req.ID, req.RunID, req.ChatID, req.Status, store.JSON(req)); err != nil {
			return err
		}

		// 5. QuietFailure failed run -> SUPPRESSED.
		qfRun := model.Run{ID: "run-qf", SessionID: "topic-bg", ChatID: "chat-1", AgentID: "agent-1", Status: "failed", Quiet: true, QuietFailure: true, CreatedAt: nowISO, FinishedAt: nowISO}
		if err := store.InsertRun(tx, &qfRun, "cmd-qf", "h-qf"); err != nil {
			return err
		}

		// 6. Main chat receipt wake run ALREADY marked read (unreadSequence=10 <= readSequence=10) -> SUPPRESSED.
		alreadyReadWake := model.Run{ID: "run-wake-read", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Status: "completed", UnreadSequence: 10, DelegationReceipts: []model.DelegationReceipt{{Title: "BG Task", Status: "completed"}}, CreatedAt: nowISO, FinishedAt: nowISO}
		if err := store.InsertRun(tx, &alreadyReadWake, "cmd-wake-read", "h-wake-read"); err != nil {
			return err
		}

		// 7. Unread main chat receipt wake run (unreadSequence=20 > readSequence=10) -> DELIVERED.
		unreadWake := model.Run{ID: "run-wake-unread", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Status: "completed", UnreadSequence: 20, DelegationReceipts: []model.DelegationReceipt{{Title: "BG Task", Status: "completed"}}, CreatedAt: nowISO, FinishedAt: nowISO}
		if err := store.InsertRun(tx, &unreadWake, "cmd-wake-unread", "h-wake-unread"); err != nil {
			return err
		}

		// 8. Manual follow-up run in topic-bg (not in delegation_runs) -> DELIVERED.
		manualTopic := model.Run{ID: "run-topic-manual", SessionID: "topic-bg", ChatID: "chat-1", AgentID: "agent-1", Status: "completed", Input: "manual check", CreatedAt: nowISO, FinishedAt: nowISO}
		return store.InsertRun(tx, &manualTopic, "cmd-topic-manual", "h-topic-manual")
	}); err != nil {
		t.Fatal(err)
	}

	if err := h.scanDirectPushEvents(t.Context(), map[string]bool{}, map[string]int64{}); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := h.deliverDirectPushNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}

	gotIDs := map[string]p.PushNotice{}
	for _, n := range delivered {
		key := n.RunID
		if n.RequestID != "" {
			key = n.RequestID
		}
		gotIDs[key] = n
	}
	for _, suppressed := range []string{"run-bg-done", "run-bg-fail", "run-qf", "run-wake-read"} {
		if n, ok := gotIDs[suppressed]; ok {
			t.Fatalf("expected %s push to be suppressed, got %+v", suppressed, n)
		}
	}
	for _, expected := range []string{"run-bg-paused", "req-bg", "run-wake-unread", "run-topic-manual"} {
		if _, ok := gotIDs[expected]; !ok {
			t.Fatalf("expected %s push to be delivered, got keys %+v", expected, gotIDs)
		}
	}
	if n := gotIDs["run-wake-unread"]; n.SessionID != "" || n.SessionTitle != "BG Task" {
		t.Fatalf("expected main wake push to carry receipt title 'BG Task', got %+v", n)
	}
	if n := gotIDs["req-bg"]; n.SessionID != "topic-bg" || n.SessionTitle != "BG Task" {
		t.Fatalf("expected background topic approval push to carry topic title, got %+v", n)
	}
}
