package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cloudclient"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestDropboxAntiReplayScopeConfinementAndCursorPolicy(t *testing.T) {
	ctx := t.Context()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := Start(a, nil)
	defer h.Close()

	scope, _, err := h.ensureDirectScope(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	senderPub, _, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	senderID := "dev-direct-trusted"
	otherScopeDevID := "dev-other-scope-only"

	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('ag1',?)", store.JSON(model.Agent{ID: "ag1", Name: "A1"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES('chat1','ag1',?)", store.JSON(model.Chat{ID: "chat1", AgentID: "ag1"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess1','chat1','main',?,?)", `{"id":"sess1","chatId":"chat1"}`, `{"chatId":"chat1","sessionId":"sess1","unreadSequence":100}`); err != nil {
			return err
		}
		if err := saveLANController(tx, scope, p.Identity{ID: senderID, PublicKey: senderPub}, "Phone", false); err != nil {
			return err
		}
		// Controller trusted ONLY in a different hub/space must NEVER be returned by lookupSenderPublicKey.
		if _, err := tx.Exec("INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES('other-hub','other-space','','{}',0,1,1,1)"); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES('other-hub','other-space',?,?,?)", otherScopeDevID, []byte(otherPub), "Other"); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE remote_access SET level=? WHERE hub=? AND space=?", p.AccessWorkspace, scope.HubID, scope.SpaceID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 1. lookupSenderPublicKey enforces direct scope confinement.
	if _, ok := h.relayCloud.lookupSenderPublicKey(ctx, otherScopeDevID); ok {
		t.Fatal("lookupSenderPublicKey leaked controller from unrelated hub/space")
	}
	if _, ok := h.relayCloud.lookupSenderPublicKey(ctx, senderID); !ok {
		t.Fatal("lookupSenderPublicKey failed to find direct scope controller")
	}

	// 2. Stale, future, and zero timestamps are rejected.
	now := time.Now().UTC().Unix()
	var mailboxCalls atomic.Int32
	h.works = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mailboxCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	for _, badTS := range []int64{0, now - int64((9 * 24 * time.Hour).Seconds()), now + int64((30 * time.Minute).Seconds())} {
		env := DropboxEnvelope{
			MessageID: "msg-bad-ts",
			Kind:      "mailbox",
			Method:    http.MethodPost,
			Path:      "/tasks/issues",
			Body:      json.RawMessage(`{"title":"stale"}`),
			Timestamp: badTS,
		}
		if !h.relayCloud.applyDropboxEnvelope(ctx, dropboxDedupID(senderID, env, []byte("ct")), senderID, env) {
			t.Fatalf("expected invalid timestamp %d to be dropped cleanly", badTS)
		}
	}
	if mailboxCalls.Load() != 0 {
		t.Fatalf("expected 0 mailbox executions for out-of-window timestamps, got %d", mailboxCalls.Load())
	}

	// 3. Mailbox deduplication uses authenticated MessageID scoped by sender & kind (NOT relay item.ID) and falls back to sha256(ciphertext).
	envMail := DropboxEnvelope{
		MessageID: "uuid-mail-1",
		Kind:      "mailbox",
		Method:    http.MethodPost,
		Path:      "/tasks/issues",
		Body:      json.RawMessage(`{"title":"once"}`),
		Timestamp: now,
	}
	h.relayCloud.applyDropboxEnvelope(ctx, dropboxDedupID(senderID, envMail, []byte("ct-1")), senderID, envMail)
	// Replay with different ciphertext/item.ID but same authenticated MessageID must be ignored.
	h.relayCloud.applyDropboxEnvelope(ctx, dropboxDedupID(senderID, envMail, []byte("ct-2")), senderID, envMail)
	if mailboxCalls.Load() != 1 {
		t.Fatalf("expected MessageID deduplication to run mailbox exactly once, got %d", mailboxCalls.Load())
	}

	// Cursor and mailbox namespaces + sender IDs are separated; long MessageIDs (>128 chars) are SHA-256 bounded.
	longID := strings.Repeat("x", 200)
	longMailKey := dropboxDedupID(senderID, DropboxEnvelope{Kind: "mailbox", MessageID: longID}, nil)
	longCurKey := dropboxDedupID(senderID, DropboxEnvelope{Kind: "cursor", MessageID: longID}, nil)
	otherSenderKey := dropboxDedupID("other-sender", DropboxEnvelope{Kind: "mailbox", MessageID: longID}, nil)
	if !strings.HasPrefix(longMailKey, "dropbox:"+senderID+":") || len(strings.TrimPrefix(longMailKey, "dropbox:"+senderID+":")) != 64 {
		t.Fatalf("unexpected bounded mailbox dedup key: %q", longMailKey)
	}
	if !strings.HasPrefix(longCurKey, "dropbox-cursor:"+senderID+":") || longCurKey == longMailKey || otherSenderKey == longMailKey {
		t.Fatalf("expected distinct cursor/mailbox/sender dedup keys: mail=%q cur=%q other=%q", longMailKey, longCurKey, otherSenderKey)
	}

	legacyMail := DropboxEnvelope{
		Kind:      "mailbox",
		Method:    http.MethodPost,
		Path:      "/tasks/issues",
		Body:      json.RawMessage(`{"title":"legacy"}`),
		Timestamp: now,
	}
	legacyCipher := []byte("legacy-opaque-ciphertext-bytes")
	h.relayCloud.applyDropboxEnvelope(ctx, dropboxDedupID(senderID, legacyMail, legacyCipher), senderID, legacyMail)
	h.relayCloud.applyDropboxEnvelope(ctx, dropboxDedupID(senderID, legacyMail, legacyCipher), senderID, legacyMail)
	if mailboxCalls.Load() != 2 {
		t.Fatalf("expected ciphertext sha256 fallback dedup to run legacy mailbox once, got %d", mailboxCalls.Load())
	}

	// 4. Cursor envelopes check peerPolicy (AccessNone / missing remote_access must not apply) AND deduplicate in remote_mailbox.
	if _, err := a.Store.DB.ExecContext(ctx, "DELETE FROM remote_access WHERE hub=? AND space=?", scope.HubID, scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	blockedCursor := DropboxEnvelope{
		MessageID: "uuid-cursor-blocked",
		Kind:      "cursor",
		ReadMarks: []p.ReadMark{{SessionID: "sess1", Sequence: 50}},
		Timestamp: now,
	}
	if !h.relayCloud.applyDropboxEnvelope(ctx, dropboxDedupID(senderID, blockedCursor, []byte("c-blk")), senderID, blockedCursor) {
		t.Fatal("missing grant should be a permanent rejection")
	}
	var readSeq int64
	_ = a.Store.DB.QueryRowContext(ctx, "SELECT COALESCE(json_extract(activity,'$.readSequence'),0) FROM sessions WHERE id='sess1'").Scan(&readSeq)
	if readSeq != 0 {
		t.Fatalf("cursor envelope bypassed AccessNone peerPolicy: readSequence=%d", readSeq)
	}

	// Restore AccessChat and verify cursor applies once and records dedup entry in remote_mailbox.
	if _, err := a.Store.DB.ExecContext(ctx, "INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)", scope.HubID, scope.SpaceID, p.AccessChat); err != nil {
		t.Fatal(err)
	}
	validCursor := DropboxEnvelope{
		MessageID: "uuid-cursor-ok",
		Kind:      "cursor",
		ReadMarks: []p.ReadMark{{SessionID: "sess1", Sequence: 55}},
		Timestamp: now,
	}
	dedupKey := dropboxDedupID(senderID, validCursor, []byte("c-ok"))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, key := range []string{"", dedupKey} {
		if h.relayCloud.applyDropboxEnvelope(cancelled, key, senderID, validCursor) {
			t.Fatal("cancelled lookup acknowledged an unapplied cursor")
		}
	}
	if !h.relayCloud.applyDropboxEnvelope(ctx, dedupKey, senderID, validCursor) {
		t.Fatal("cursor was not acknowledged after recovery")
	}
	_ = a.Store.DB.QueryRowContext(ctx, "SELECT COALESCE(json_extract(activity,'$.readSequence'),0) FROM sessions WHERE id='sess1'").Scan(&readSeq)
	if readSeq != 55 {
		t.Fatalf("expected valid cursor readSequence=55, got %d", readSeq)
	}
	var storedDedup string
	if err := a.Store.DB.QueryRowContext(ctx, "SELECT result FROM remote_mailbox WHERE hub=? AND space=? AND id=?", scope.HubID, scope.SpaceID, dedupKey).Scan(&storedDedup); err != nil {
		t.Fatalf("expected cursor dedup entry recorded in remote_mailbox: %v", err)
	}
	// Replaying the same MessageID must be ignored (readSequence stays 55, not 80).
	replayCursor := validCursor
	replayCursor.ReadMarks = []p.ReadMark{{SessionID: "sess1", Sequence: 80}}
	h.relayCloud.applyDropboxEnvelope(ctx, dropboxDedupID(senderID, replayCursor, []byte("c-replay")), senderID, replayCursor)
	_ = a.Store.DB.QueryRowContext(ctx, "SELECT COALESCE(json_extract(activity,'$.readSequence'),0) FROM sessions WHERE id='sess1'").Scan(&readSeq)
	if readSeq != 55 {
		t.Fatalf("replayed cursor with same MessageID was not deduplicated: readSequence=%d", readSeq)
	}

	t.Run("retry rolled back offline batch", func(t *testing.T) {
		env := DropboxEnvelope{MessageID: "retry-sync", Kind: "cursor", Timestamp: now,
			SyncMutations: []model.SyncMutation{{ID: 8, Kind: "clear", SessionID: "sess1", Sequence: 100, MarkRead: true}}}
		key := dropboxDedupID(senderID, env, nil)
		if _, err := a.Store.DB.ExecContext(ctx, `CREATE TRIGGER fail_receipt BEFORE INSERT ON sync_mutation_results
BEGIN SELECT RAISE(ABORT, 'simulated storage error'); END`); err != nil {
			t.Fatal(err)
		}
		if h.relayCloud.applyDropboxEnvelope(ctx, key, senderID, env) {
			t.Fatal("rolled back mutation was acknowledged")
		}
		if _, err := a.Store.DB.ExecContext(ctx, "DROP TRIGGER fail_receipt"); err != nil {
			t.Fatal(err)
		}
		if !h.relayCloud.applyDropboxEnvelope(ctx, key, senderID, env) {
			t.Fatal("retry was not acknowledged")
		}
		got, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess1'")
		if err != nil || got.ClearedSequence != 100 || got.ReadSequence != 100 {
			t.Fatalf("retry did not commit: %+v %v", got, err)
		}
	})
}

func TestCloudControlPlaneURLValidationInRemote(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := Start(a, nil)
	defer h.Close()

	badURLs := []string{
		"http://evil.example.com",
		"https://api.lever.wang/evil",
		"https://api.lever.wang?foo=bar",
		"https://api.lever.wang#frag",
		"https://user:pass@api.example.com",
	}
	for _, u := range badURLs {
		if _, err := h.relayCloud.AuthProvidersCached(t.Context(), u); err == nil {
			t.Fatalf("AuthProvidersCached unexpectedly accepted %q", u)
		}
		if _, err := h.relayCloud.cloudClientFor(t.Context(), CloudConfig{ControlPlaneURL: u}); err == nil {
			t.Fatalf("cloudClientFor unexpectedly accepted %q", u)
		}
	}
}

func TestPeerReadOnlyEnforcementAcrossAdminAndWorksRoutes(t *testing.T) {
	ctx := t.Context()
	h, actor, _ := setupPeerTestHost(t, p.AccessAdmin)
	worksMux := http.NewServeMux()
	worksMux.HandleFunc("GET /api/tasks/automation-snapshot", func(w http.ResponseWriter, r *http.Request) {
		snap, err := h.App.AutomationSnapshot(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for i := range snap.Automations {
			snap.Automations[i].EventURL = "https://local.test/hook/" + snap.Automations[i].ID
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)
	})
	worksMux.HandleFunc("GET /api/tasks/automations", func(w http.ResponseWriter, r *http.Request) {
		plans, err := h.App.Automations(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for i := range plans {
			plans[i].EventURL = "https://local.test/hook/" + plans[i].ID
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(plans)
	})
	worksMux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	h.works = worksMux

	plan, err := h.App.SaveAutomation(ctx, "", model.AutomationInput{
		Name:        "RO Plan",
		Prompt:      "ping",
		Trigger:     model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: "agent-a"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Enable read_only=1 on the peer grant.
	if _, err := h.App.Store.DB.ExecContext(ctx, "UPDATE remote_access SET read_only=1 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}

	// Read-only GET endpoints must continue working.
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/settings/delegation", nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/settings/permissions", nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/settings/change-actions", nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/settings/text-generation", nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/settings/terminal", nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/agent-a/memory", nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/automations/"+plan.ID+"/memory", nil, http.StatusOK)

	// All host-mutating settings, admin, MCP, LAN, and automation endpoints MUST return 403.
	mutations := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPut, "/peer/v1/settings/delegation", map[string]any{"enabled": true}},
		{http.MethodPut, "/peer/v1/settings/permissions", map[string]any{"defaultMode": "auto"}},
		{http.MethodPut, "/peer/v1/settings/change-actions", map[string]any{"actions": []any{}}},
		{http.MethodPut, "/peer/v1/settings/text-generation", map[string]any{}},
		{http.MethodPut, "/peer/v1/settings/terminal", map[string]any{"shell": ""}},
		{http.MethodPut, "/peer/v1/agents/agent-a/memory", map[string]any{"content": "- x"}},
		{http.MethodPost, "/peer/v1/agents/agent-a/memory/suggestions/s1", map[string]any{"action": "dismiss"}},
		{http.MethodPost, "/peer/v1/agents/agent-a/memory/ignored/remove", map[string]any{"text": "x"}},
		{http.MethodPost, "/peer/v1/agents/agent-a/memory/auto-update", map[string]any{"action": "dismiss"}},
		{http.MethodPost, "/peer/v1/projects", map[string]any{"name": "P", "roots": []map[string]any{{"path": t.TempDir()}}}},
		{http.MethodPost, "/peer/v1/agents", map[string]any{"name": "New"}},
		{http.MethodPut, "/peer/v1/agents/agent-a", map[string]any{"name": "Edit"}},
		{http.MethodPatch, "/peer/v1/agents/agent-a", map[string]any{"name": "Edit"}},
		{http.MethodPatch, "/peer/v1/mcp-servers/demo/enabled", map[string]any{"enabled": false}},
		{http.MethodPatch, "/peer/v1/mcp-servers/demo/scope", map[string]any{"agentScope": "all"}},
		{http.MethodPatch, "/peer/v1/mcp-servers/demo/tool-loading", map[string]any{"toolLoading": "on_demand"}},
		{http.MethodPatch, "/peer/v1/mcp-servers/demo/disabled-tools", map[string]any{"disabledTools": []string{}}},
		{http.MethodPost, "/peer/v1/mcp-servers/demo/reconnect", map[string]any{}},
		{http.MethodDelete, "/peer/v1/mcp-servers/demo/oauth", nil},
		{http.MethodPost, "/peer/v1/admin/lan-ticket", nil},
		{http.MethodPost, "/peer/v1/admin/lan-disable", nil},
		{http.MethodPut, "/peer/v1/tasks/automations/" + plan.ID + "/memory", map[string]any{"content": "- denied"}},
		{http.MethodPost, "/peer/v1/tasks/automations", map[string]any{"name": "x"}},
		{http.MethodPatch, "/peer/v1/tasks/automations/" + plan.ID, map[string]any{"enabled": false}},
		{http.MethodDelete, "/peer/v1/tasks/automations/" + plan.ID, nil},
		{http.MethodPost, "/peer/v1/tasks/automations/" + plan.ID + "/run", map[string]any{"commandId": "c1"}},
	}
	for _, m := range mutations {
		callPeer(t, h, actor, m.method, m.path, m.body, http.StatusForbidden)
	}
}

func TestPeerAutomationExposedAgentIsolation(t *testing.T) {
	ctx := t.Context()
	h, actor, _ := setupPeerTestHost(t, p.AccessAdmin)
	worksMux := http.NewServeMux()
	worksMux.HandleFunc("GET /api/tasks/automation-snapshot", func(w http.ResponseWriter, r *http.Request) {
		snap, err := h.App.AutomationSnapshot(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for i := range snap.Automations {
			snap.Automations[i].EventURL = "https://local.test/hook/" + snap.Automations[i].ID
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)
	})
	worksMux.HandleFunc("GET /api/tasks/automations", func(w http.ResponseWriter, r *http.Request) {
		plans, err := h.App.Automations(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for i := range plans {
			plans[i].EventURL = "https://local.test/hook/" + plans[i].ID
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(plans)
	})
	worksMux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	h.works = worksMux

	// setupPeerTestHost already sets expose_all=0 with agent-a exposed and agent-hidden unexposed.
	// Add a localOnly agent (agent-local) and even list it in hub_exposed_agents to prove localOnly stays blocked.
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('agent-local',?)", store.JSON(model.Agent{ID: "agent-local", Name: "LocalOnly", LocalOnly: true})); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT OR IGNORE INTO hub_exposed_agents(hub,space,agent_id) VALUES(?,?,?)", actor.scope.HubID, actor.scope.SpaceID, "agent-local")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	makePlan := func(name, agentID string) model.Automation {
		t.Helper()
		plan, err := h.App.SaveAutomation(ctx, "", model.AutomationInput{
			Name:        name,
			Prompt:      "check",
			Trigger:     model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
			Destination: model.AutomationDestination{Mode: "topic", AgentID: agentID},
		})
		if err != nil {
			t.Fatalf("SaveAutomation(%s): %v", name, err)
		}
		return plan
	}
	exposedPlan := makePlan("Exposed Plan", "agent-a")
	hiddenPlan := makePlan("Hidden Plan", "agent-hidden")
	localPlan := makePlan("LocalOnly Plan", "agent-local")
	// Multi-target automation where ONE target is exposed and another is unexposed MUST be filtered/rejected.
	mixedPlan, err := h.App.SaveAutomation(ctx, "", model.AutomationInput{
		Name:    "Mixed Plan",
		Prompt:  "check",
		Trigger: model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
		Targets: []model.AutomationTarget{
			{ID: "t1", AgentID: "agent-a"},
			{ID: "t2", AgentID: "agent-hidden"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed automation_runs for each plan.
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		nowStr := time.Now().UTC().Format(time.RFC3339)
		for _, item := range []struct {
			id, planID, agentID string
		}{
			{"ar-exposed", exposedPlan.ID, "agent-a"},
			{"ar-hidden", hiddenPlan.ID, "agent-hidden"},
			{"ar-local", localPlan.ID, "agent-local"},
			{"ar-mixed", mixedPlan.ID, "agent-a"},
		} {
			if _, err := tx.Exec(
				"INSERT INTO automation_runs(id,automation_id,name,agent_id,trigger,status,created_at) VALUES(?,?,?,?,'manual','completed',?)",
				item.id, item.planID, item.id, item.agentID, nowStr,
			); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 1. GET /tasks/automations returns ONLY exposedPlan.
	var list []model.Automation
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/automations", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != exposedPlan.ID {
		t.Fatalf("GET /tasks/automations leaked unauthorized plans: %+v", list)
	}

	// 2. GET /tasks/automation-snapshot filters both automations and runs.
	var snap model.AutomationSnapshot
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/automation-snapshot", nil, http.StatusOK), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Automations) != 1 || snap.Automations[0].ID != exposedPlan.ID {
		t.Fatalf("automation-snapshot leaked automations: %+v", snap.Automations)
	}
	if len(snap.Runs) != 1 || snap.Runs[0].ID != "ar-exposed" {
		t.Fatalf("automation-snapshot leaked runs: %+v", snap.Runs)
	}

	// 3. GET /tasks/automation-runs returns ONLY ar-exposed.
	var runs []model.AutomationRun
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/automation-runs", nil, http.StatusOK), &runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != "ar-exposed" {
		t.Fatalf("GET /tasks/automation-runs leaked runs: %+v", runs)
	}

	// 4. Exposed automation history, memory, patch, delete, run succeed.
	var hist []model.AutomationRun
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/automations/"+exposedPlan.ID+"/history", nil, http.StatusOK), &hist); err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].ID != "ar-exposed" {
		t.Fatalf("exposed automation history unexpected: %+v", hist)
	}
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/automations/"+exposedPlan.ID+"/memory", nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/tasks/automations/"+exposedPlan.ID+"/memory", map[string]any{"content": "- ok"}, http.StatusOK)
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/automations/"+exposedPlan.ID, map[string]any{"enabled": false}, http.StatusOK)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automations/"+exposedPlan.ID+"/run", map[string]any{"commandId": "cmd-ok"}, http.StatusOK)

	// 5. Hidden, localOnly, and mixed automations are rejected on history, memory, patch, delete, run!
	for _, blocked := range []model.Automation{hiddenPlan, localPlan, mixedPlan} {
		callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/automations/"+blocked.ID+"/history", nil, http.StatusNotFound)
		callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/automations/"+blocked.ID+"/memory", nil, http.StatusNotFound)
		callPeer(t, h, actor, http.MethodPut, "/peer/v1/tasks/automations/"+blocked.ID+"/memory", map[string]any{"content": "- bad"}, http.StatusNotFound)
		callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/automations/"+blocked.ID, map[string]any{"enabled": false}, http.StatusNotFound)
		callPeer(t, h, actor, http.MethodDelete, "/peer/v1/tasks/automations/"+blocked.ID, nil, http.StatusNotFound)
		callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automations/"+blocked.ID+"/run", map[string]any{"commandId": "cmd-bad"}, http.StatusNotFound)
	}

	// 6. automation-runs mutations (PATCH, /read, /batch) enforce exposed-agent isolation.
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/automation-runs/ar-exposed", map[string]any{"done": true}, http.StatusOK)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automation-runs/ar-exposed/read", map[string]any{"runId": "r1", "sequence": 1}, http.StatusOK)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automation-runs/batch", model.AutomationRunBatchUpdate{IDs: []string{"ar-exposed"}, Done: true}, http.StatusOK)

	for _, blockedRunID := range []string{"ar-hidden", "ar-local", "ar-mixed"} {
		callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/automation-runs/"+blockedRunID, map[string]any{"done": true}, http.StatusNotFound)
		callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automation-runs/"+blockedRunID+"/read", map[string]any{"runId": "r1", "sequence": 1}, http.StatusNotFound)
		callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automation-runs/batch", model.AutomationRunBatchUpdate{IDs: []string{"ar-exposed", blockedRunID}, Done: true}, http.StatusNotFound)
	}

	// 7. Automation with exposed agentId but unexposed target.ChatID must be rejected on create/update.
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR IGNORE INTO chats(id,agent_id,data) VALUES('chat-hidden','agent-hidden',?)", store.JSON(model.Chat{ID: "chat-hidden", AgentID: "agent-hidden"})); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT OR IGNORE INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-hidden','chat-hidden','main',?,?)", `{"id":"sess-hidden","chatId":"chat-hidden"}`, `{}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automations", model.AutomationInput{
		Name:    "Cross-chat target",
		Prompt:  "check",
		Trigger: model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
		Targets: []model.AutomationTarget{
			{ID: "t1", AgentID: "agent-a", ChatID: "chat-hidden"},
		},
	}, http.StatusNotFound)

	// 8. read_only blocks PATCH and batch on automation-runs while allowing /read.
	if _, err := h.App.Store.DB.ExecContext(ctx, "UPDATE remote_access SET read_only=1 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/automation-runs/ar-exposed", map[string]any{"done": false}, http.StatusForbidden)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automation-runs/batch", model.AutomationRunBatchUpdate{IDs: []string{"ar-exposed"}, Done: false}, http.StatusForbidden)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/automation-runs/ar-exposed/read", map[string]any{"runId": "r1", "sequence": 2}, http.StatusOK)
}

func TestPeerPRAlertsIDORStrictDecodeAndReadOnly(t *testing.T) {
	ctx := t.Context()
	h, actor, _ := setupPeerTestHost(t, p.AccessWorkspace)

	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, item := range []struct {
			chatID, sessID, agentID string
		}{
			{"chat-a", "sess-a", "agent-a"},
			{"chat-hidden", "sess-hidden", "agent-hidden"},
		} {
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", item.chatID, item.agentID, store.JSON(model.Chat{ID: item.chatID, AgentID: item.agentID})); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,'main',?,?)", item.sessID, item.chatID, store.JSON(model.Session{ID: item.sessID, ChatID: item.chatID, Kind: "main"}), `{}`); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	seedAlert := func(id, sessID, chatID, agentID string) {
		t.Helper()
		al := model.PRWatchAlert{
			ID:        id,
			SessionID: sessID,
			ChatID:    chatID,
			AgentID:   agentID,
			Provider:  "github",
			Host:      "github.com",
			Repo:      "org/repo",
			PRNumber:  42,
			HeadSHA:   "deadbeef",
			Kind:      "ci_failure",
			DedupeKey: "dedupe-" + id,
			Title:     "CI failed " + id,
			Status:    "open",
			CreatedAt: nowStr,
			UpdatedAt: nowStr,
		}
		if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(
				`INSERT INTO pr_watch_alerts(id, session_id, chat_id, agent_id, dedupe_key, kind, head_sha, status, data, created_at, updated_at)
				 VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
				al.ID, al.SessionID, al.ChatID, al.AgentID, al.DedupeKey, al.Kind, al.HeadSHA, al.Status, store.JSON(al), al.CreatedAt, al.UpdatedAt,
			)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedAlert("al-exposed", "sess-a", "chat-a", "agent-a")
	seedAlert("al-hidden", "sess-hidden", "chat-hidden", "agent-hidden")

	// 1. GET /peer/v1/pr/alerts returns ONLY alerts belonging to exposed sessions.
	var alerts []model.PRWatchAlert
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/pr/alerts", nil, http.StatusOK), &alerts); err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].ID != "al-exposed" {
		t.Fatalf("GET /peer/v1/pr/alerts leaked unauthorized alerts: %+v", alerts)
	}

	// 2. POST /peer/v1/pr/alerts/{id}/dismiss rejects unexposed session's alert with 404 (no IDOR)
	// and succeeds for exposed session's alert.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/pr/alerts/al-hidden/dismiss", nil, http.StatusNotFound)
	var hiddenStatus string
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT status FROM pr_watch_alerts WHERE id='al-hidden'").Scan(&hiddenStatus); err != nil {
		t.Fatal(err)
	}
	if hiddenStatus != "open" {
		t.Fatalf("unexposed alert was dismissed via IDOR: status=%q", hiddenStatus)
	}
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/pr/alerts/al-exposed/dismiss", nil, http.StatusOK)

	// 3. POST /peer/v1/sessions/{id}/pr/watch and /pr/send-fix reject malformed/unknown JSON with 400.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/sessions/sess-a/pr/watch", map[string]any{"unknownField": 1}, http.StatusBadRequest)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/sessions/sess-a/pr/send-fix", map[string]any{"unknownField": 1}, http.StatusBadRequest)

	// 4. read_only forbids GET /peer/v1/sessions/{id}/pr?refresh=1 while allowing non-refresh inspect.
	if _, err := h.App.Store.DB.ExecContext(ctx, "UPDATE remote_access SET read_only=1 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/sessions/sess-a/pr", nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/sessions/sess-a/pr?refresh=1", nil, http.StatusForbidden)
}

func TestDropboxReplaceSlotAlwaysBlindedAndCreateNotCoalesced(t *testing.T) {
	ctx := t.Context()
	if slot := p.MailboxReplaceSlot(http.MethodPost, "/tasks/notes", []byte(`{"id":"11111111-1111-1111-1111-111111111111"}`)); slot != "" {
		t.Fatalf("POST /tasks/notes must return empty replace slot to avoid reordering create after PUT, got %q", slot)
	}

	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := Start(a, nil)
	defer h.Close()

	var uploadedHeader atomic.Value
	relaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/relay/v1/dropbox/target-host-1" {
			http.NotFound(w, r)
			return
		}
		uploadedHeader.Store(r.Header.Get(p.HeaderDropboxReplaceKey))
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer relaySrv.Close()

	if err := h.relayCloud.saveRelayConfig(ctx, RelayConfig{
		Enabled:  true,
		Endpoint: relaySrv.URL,
		Secret:   "test-secret-0123456789",
	}); err != nil {
		t.Fatal(err)
	}

	_, localPriv, _, err := h.relayCloud.hostIdentity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	targetPub, _, _ := ed25519.GenerateKey(rand.Reader)
	rawSlot := "note-put:secret-note-uuid-123"
	wantBlinded, err := cloudclient.DeriveDropboxReplaceKey(localPriv, targetPub, rawSlot)
	if err != nil || wantBlinded == "" {
		t.Fatalf("DeriveDropboxReplaceKey: %q err=%v", wantBlinded, err)
	}

	if err := h.relayCloud.enqueueDropboxWithReplaceKey(ctx, "target-host-1", targetPub, DropboxEnvelope{
		Kind:   "mailbox",
		Method: http.MethodPut,
		Path:   "/tasks/notes/11111111-1111-1111-1111-111111111111",
		Body:   json.RawMessage(`{"content":"hi"}`),
	}, rawSlot); err != nil {
		t.Fatalf("enqueueDropboxWithReplaceKey: %v", err)
	}
	seenHeader, _ := uploadedHeader.Load().(string)
	if seenHeader != wantBlinded || strings.Contains(seenHeader, "secret-note") {
		t.Fatalf("expected blinded replace key %q, got %q", wantBlinded, seenHeader)
	}
}

func TestPeerWorksAllowlistFailClosed(t *testing.T) {
	h, actor, _ := setupPeerTestHost(t, p.AccessAdmin)
	h.works = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	blocked := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/peer/v1/tasks/unknown-route"},
		{http.MethodPost, "/peer/v1/tasks/snapshot"},
		{http.MethodPut, "/peer/v1/tasks/notes-directory"},
		{http.MethodPost, "/peer/v1/tasks/issues/iss-1/extra/segment"},
		{http.MethodDelete, "/peer/v1/tasks/notes/n1"},
		{http.MethodPost, "/peer/v1/settings/task-reminders"},
		{http.MethodDelete, "/peer/v1/settings/task-dispatch"},
	}
	for _, tc := range blocked {
		callPeer(t, h, actor, tc.method, tc.path, nil, http.StatusForbidden)
	}
}

func TestPeerWorksReadOnlyPreservesBoardAndBlocksHostSideEffects(t *testing.T) {
	ctx := t.Context()
	h, actor, _ := setupPeerTestHost(t, p.AccessWorkspace)

	var lastDispatchBody atomic.Value
	var lastBatchDispatchBody atomic.Value
	worksMux := http.NewServeMux()
	worksMux.HandleFunc("POST /api/tasks/issues", func(w http.ResponseWriter, r *http.Request) {
		var in model.IssueCreate
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		created, err := h.App.CreateIssue(r.Context(), in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(created)
	})
	worksMux.HandleFunc("PATCH /api/tasks/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in model.IssueUpdate
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		updated, err := h.App.UpdateIssue(r.Context(), r.PathValue("id"), in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(updated)
	})
	worksMux.HandleFunc("DELETE /api/tasks/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := h.App.DeleteIssue(r.Context(), r.PathValue("id")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	worksMux.HandleFunc("POST /api/tasks/issues/batch", func(w http.ResponseWriter, r *http.Request) {
		var in model.IssueBatchUpdate
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := h.App.BatchUpdateIssues(r.Context(), in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(res)
	})
	worksMux.HandleFunc("POST /api/tasks/issues/{id}/dispatch", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		lastDispatchBody.Store(string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	worksMux.HandleFunc("POST /api/tasks/issues/batch-dispatch", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		lastBatchDispatchBody.Store(string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"dispatched":1,"skipped":0,"results":[]}`))
	})
	h.works = worksMux

	// Seed a manual issue, a note-backed issue with a real Markdown file, and an automation issue.
	manualIssue, err := h.App.CreateIssue(ctx, model.IssueCreate{
		Title:           "Manual task",
		AssigneeAgentID: "agent-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	note, err := h.App.CreateTaskNote(ctx, model.TaskNote{
		ID:       "22222222-2222-4222-8222-222222222222",
		Title:    "Host Note",
		Markdown: "# Host Note\n- [ ] Note disk task <!-- lever:task=11111111-1111-4111-8111-111111111111 -->\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	const noteTaskID = "11111111-1111-4111-8111-111111111111"
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO issues(id,source_kind,note_id,note_task_id,title,status,accepted,assignee_agent_id,created_at,updated_at)
			VALUES(?,'note',?,?,'Note disk task','todo',1,'agent-a','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
			noteTaskID, note.ID, noteTaskID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	noteIssue, err := h.App.Issue(ctx, noteTaskID)
	if err != nil {
		t.Fatal(err)
	}

	autoPlan, err := h.App.SaveAutomation(ctx, "", model.AutomationInput{
		Name:        "Exposed Auto",
		Prompt:      "ping",
		Trigger:     model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: "agent-a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('chat-ro','agent-a',?)`, store.JSON(model.Chat{ID: "chat-ro", AgentID: "agent-a"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-ro','chat-ro','topic',?,?)`, store.JSON(model.Session{ID: "sess-ro", ChatID: "chat-ro", AgentID: "agent-a", Kind: "topic"}), `{}`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES('run-ro','sess-ro','chat-ro','agent-a','cmd-run-ro','h-ro','completed',?)`,
			store.JSON(model.Run{ID: "run-ro", SessionID: "sess-ro", ChatID: "chat-ro", AgentID: "agent-a", Status: "completed"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO automation_runs(id,automation_id,name,agent_id,trigger,status,run_id,work_item,done,created_at)
			VALUES('ar-ro',?,'Exposed Auto','agent-a','manual','completed','run-ro',1,0,'2026-01-01T00:00:00Z')`, autoPlan.ID); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO issues(id,source_kind,automation_id,title,status,accepted,assignee_agent_id,created_at,updated_at)
			VALUES('ar-ro','automation',?,'Exposed Auto','todo',1,'agent-a','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, autoPlan.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Enable read_only=1 on the peer grant.
	if _, err := h.App.Store.DB.ExecContext(ctx, "UPDATE remote_access SET read_only=1 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}

	// 1. Pure board operations MUST still work under read_only=1 (zero UX regression).
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues", model.IssueCreate{
		Title:           "Created while read-only",
		AssigneeAgentID: "agent-a",
	}, http.StatusOK)
	doneTrue := true
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/"+manualIssue.ID, model.IssueUpdate{
		Done: &doneTrue,
	}, http.StatusOK)
	noteMemo := "board annotation only"
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/"+noteIssue.ID, model.IssueUpdate{
		LocalNote: &noteMemo,
	}, http.StatusOK)

	// 2. Note-backed completion mutations (which write host Markdown files) MUST be blocked.
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/"+noteIssue.ID, model.IssueUpdate{
		Done: &doneTrue,
	}, http.StatusForbidden)
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/"+noteIssue.ID, model.IssueUpdate{
		Action: "return_to_todo",
	}, http.StatusForbidden)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/batch", model.IssueBatchUpdate{
		IDs:    []string{noteIssue.ID},
		Action: "done",
	}, http.StatusForbidden)
	reloadedNote, err := h.App.TaskNote(ctx, note.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reloadedNote.Markdown, "- [ ] Note disk task") {
		t.Fatalf("host note file was unexpectedly modified under read_only=1: %q", reloadedNote.Markdown)
	}

	// 3. Automation-backed issue state mutations & delete MUST be blocked under read_only=1.
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/ar-ro", model.IssueUpdate{
		Done: &doneTrue,
	}, http.StatusForbidden)
	callPeer(t, h, actor, http.MethodDelete, "/peer/v1/tasks/issues/ar-ro", nil, http.StatusForbidden)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/batch", model.IssueBatchUpdate{
		IDs:    []string{"ar-ro"},
		Action: "done",
	}, http.StatusForbidden)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/batch", model.IssueBatchUpdate{
		IDs:    []string{"ar-ro"},
		Action: "delete",
	}, http.StatusForbidden)
	var autoDone int
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT done FROM automation_runs WHERE id='ar-ro'").Scan(&autoDone); err != nil {
		t.Fatal(err)
	}
	if autoDone != 0 {
		t.Fatalf("automation_runs.done was unexpectedly mutated under read_only=1")
	}

	// 4. Dispatch with createWorktree=true MUST be rejected under read_only=1;
	// regular dispatch & batch-dispatch succeed but force readOnly=true server-side.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/"+manualIssue.ID+"/dispatch", model.IssueDispatchInput{
		CommandID:      "cmd-wt",
		AgentID:        "agent-a",
		CreateWorktree: true,
		ReadOnly:       false,
	}, http.StatusForbidden)

	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/"+manualIssue.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: "cmd-ro",
		AgentID:   "agent-a",
		ReadOnly:  false,
	}, http.StatusOK)
	var forwarded model.IssueDispatchInput
	if raw, _ := lastDispatchBody.Load().(string); json.Unmarshal([]byte(raw), &forwarded) != nil || !forwarded.ReadOnly || forwarded.CreateWorktree {
		t.Fatalf("expected server-forced readOnly=true, createWorktree=false, got %q", raw)
	}

	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/batch-dispatch", model.IssueBatchDispatchInput{
		CommandID: "cmd-batch-ro",
		ReadOnly:  false,
		Items:     []model.IssueBatchDispatchItem{{TaskID: manualIssue.ID, AgentID: "agent-a"}},
	}, http.StatusOK)
	var forwardedBatch model.IssueBatchDispatchInput
	if raw, _ := lastBatchDispatchBody.Load().(string); json.Unmarshal([]byte(raw), &forwardedBatch) != nil || !forwardedBatch.ReadOnly {
		t.Fatalf("expected server-forced batch readOnly=true, got %q", raw)
	}
}

func TestPeerWorksExposedAgentAndLocalOnlyIsolation(t *testing.T) {
	ctx := t.Context()
	h, actor, _ := setupPeerTestHost(t, p.AccessAdmin)
	worksMux := http.NewServeMux()
	worksMux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	h.works = worksMux

	// Create hidden (not exposed) and localOnly agents alongside exposed agent-a.
	hiddenRoot := filepath.Join(t.TempDir(), "secret-hidden-repo")
	localRoot := filepath.Join(t.TempDir(), "secret-local-repo")
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR REPLACE INTO agents(id,data) VALUES('agent-hidden',?)", store.JSON(model.Agent{
			ID:      "agent-hidden",
			Name:    "Secret Hidden Agent",
			Profile: model.Profile{Provider: "codex", Description: "Hidden private description", Scope: model.Scope{Roots: []model.Root{{ID: "r1", Path: hiddenRoot}}}},
		})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR REPLACE INTO agents(id,data) VALUES('agent-local',?)", store.JSON(model.Agent{
			ID:        "agent-local",
			Name:      "LocalOnly Private Agent",
			LocalOnly: true,
			Profile:   model.Profile{Provider: "codex", Description: "LocalOnly private description", Scope: model.Scope{Roots: []model.Root{{ID: "r2", Path: localRoot}}}},
		})); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE remote_memberships SET expose_all=0 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO hub_exposed_agents(hub,space,agent_id) VALUES(?,?,'agent-a')", actor.scope.HubID, actor.scope.SpaceID); err != nil {
			return err
		}
		// Expose agent-local in hub_exposed_agents too — localOnly must still hide it.
		_, err := tx.Exec("INSERT OR IGNORE INTO hub_exposed_agents(hub,space,agent_id) VALUES(?,?,'agent-local')", actor.scope.HubID, actor.scope.SpaceID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Seed issues across exposed, unassigned, hidden, localOnly, and hidden automation.
	exposedIssue, err := h.App.CreateIssue(ctx, model.IssueCreate{Title: "Exposed task", AssigneeAgentID: "agent-a"})
	if err != nil {
		t.Fatal(err)
	}
	unassignedIssue, err := h.App.CreateIssue(ctx, model.IssueCreate{Title: "Unassigned task"})
	if err != nil {
		t.Fatal(err)
	}
	hiddenIssue, err := h.App.CreateIssue(ctx, model.IssueCreate{Title: "Hidden task", AssigneeAgentID: "agent-hidden"})
	if err != nil {
		t.Fatal(err)
	}
	localIssue, err := h.App.CreateIssue(ctx, model.IssueCreate{Title: "LocalOnly task", AssigneeAgentID: "agent-local"})
	if err != nil {
		t.Fatal(err)
	}
	hiddenAuto, err := h.App.SaveAutomation(ctx, "", model.AutomationInput{
		Name:        "Hidden Auto",
		Prompt:      "secret",
		Trigger:     model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: "agent-hidden"},
	})
	if err != nil {
		t.Fatal(err)
	}
	exposedAuto, err := h.App.SaveAutomation(ctx, "", model.AutomationInput{
		Name:        "Exposed Auto",
		Prompt:      "public",
		Trigger:     model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: "agent-a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	note, err := h.App.CreateTaskNote(ctx, model.TaskNote{ID: "33333333-3333-4333-8333-333333333333", Title: "Shared Note", Markdown: "# Shared Note\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.App.SaveNoteHandover(ctx, note.ID, model.NoteHandover{AgentID: "agent-hidden", OneClick: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, r := range []struct{ chatID, sessID, runID, agentID string }{
			{"chat-exp", "sess-exp", "run-exp", "agent-a"},
			{"chat-hid", "sess-hid", "run-hid", "agent-hidden"},
		} {
			if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)`, r.chatID, r.agentID, store.JSON(model.Chat{ID: r.chatID, AgentID: r.agentID})); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,'topic',?,?)`, r.sessID, r.chatID, store.JSON(model.Session{ID: r.sessID, ChatID: r.chatID, AgentID: r.agentID, Kind: "topic"}), `{}`); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,'completed',?)`,
				r.runID, r.sessID, r.chatID, r.agentID, "cmd-"+r.runID, "h-"+r.runID, store.JSON(model.Run{ID: r.runID, SessionID: r.sessID, ChatID: r.chatID, AgentID: r.agentID, Status: "completed"})); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO automation_runs(id,automation_id,name,agent_id,trigger,status,run_id,work_item,done,created_at)
			VALUES('ar-exp',?,'Exposed Auto','agent-a','manual','completed','run-exp',1,0,'2026-01-01T00:00:00Z'),
			      ('ar-hid',?,'Hidden Auto','agent-hidden','manual','completed','run-hid',1,0,'2026-01-01T00:00:00Z')`,
			exposedAuto.ID, hiddenAuto.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO issues(id,source_kind,automation_id,title,status,accepted,assignee_agent_id,created_at,updated_at)
			VALUES('ar-exp','automation',?,'Exposed Auto','todo',1,'agent-a','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'),
			      ('ar-hid','automation',?,'Hidden Auto','todo',1,'agent-hidden','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
			exposedAuto.ID, hiddenAuto.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO task_sources(id,plugin_id,contribution_id,target_id,name,default_agent_id)
			VALUES('src-hid','lever.lark-todos','lark-todos','priv-target','Private Source','agent-hidden')`); err != nil {
			return err
		}
		// Seed a live triage snapshot owned by agent-hidden — snapshot, triage/latest, and DELETE must hide/block it.
		triageMeta := store.JSON(map[string]any{
			"runId":       "run-tri-hid",
			"chatId":      "chat-tri-hid",
			"sessionId":   "sess-tri-hid",
			"agentId":     "agent-hidden",
			"taskIds":     []string{exposedIssue.ID, hiddenIssue.ID},
			"createdAt":   time.Now().UTC().Format(time.RFC3339),
			"createdAtMs": time.Now().UnixMilli(),
		})
		if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES('task_triage_snapshot',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, triageMeta); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('chat-tri-hid','agent-hidden',?)`, store.JSON(model.Chat{ID: "chat-tri-hid", AgentID: "agent-hidden"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-tri-hid','chat-tri-hid','topic',?,?)`, store.JSON(model.Session{ID: "sess-tri-hid", ChatID: "chat-tri-hid", AgentID: "agent-hidden", Kind: "topic"}), `{}`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES('run-tri-hid','sess-tri-hid','chat-tri-hid','agent-hidden','cmd-tri-hid','h-tri-hid','completed',?)`,
			store.JSON(model.Run{ID: "run-tri-hid", SessionID: "sess-tri-hid", ChatID: "chat-tri-hid", AgentID: "agent-hidden", Status: "completed"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 1. GET /tasks/snapshot filters hidden/localOnly issues, scrubs source defaultAgentId, hides hidden triage snapshot.
	var snap model.WorksSnapshot
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/snapshot", nil, http.StatusOK), &snap); err != nil {
		t.Fatal(err)
	}
	gotIDs := map[string]bool{}
	for _, iss := range snap.Issues {
		gotIDs[iss.ID] = true
	}
	for _, want := range []string{exposedIssue.ID, unassignedIssue.ID, "ar-exp"} {
		if !gotIDs[want] {
			t.Fatalf("GET /tasks/snapshot missing expected visible issue %s: got %v", want, gotIDs)
		}
	}
	for _, hidden := range []string{hiddenIssue.ID, localIssue.ID, "ar-hid"} {
		if gotIDs[hidden] {
			t.Fatalf("GET /tasks/snapshot leaked unauthorized issue %s", hidden)
		}
	}
	if snap.TriageSnapshot != nil {
		t.Fatalf("GET /tasks/snapshot leaked hidden-agent TriageSnapshot: %+v", snap.TriageSnapshot)
	}
	if rawLatest := strings.TrimSpace(string(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/triage/latest", nil, http.StatusOK))); rawLatest != "null" {
		t.Fatalf("GET /tasks/triage/latest leaked hidden-agent TriageSnapshot: %s", rawLatest)
	}
	for _, src := range snap.Sources {
		if src.DefaultAgentID == "agent-hidden" {
			t.Fatalf("GET /tasks/snapshot leaked hidden DefaultAgentID in source: %+v", src)
		}
	}

	// 2. GET /tasks/issues, /tasks/issues/{id}, /tasks/board/references, /tasks/locate/{id}, /tasks/sources, /tasks/notes/{id}/handover.
	var list []model.Issue
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/issues", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	for _, iss := range list {
		if iss.ID == hiddenIssue.ID || iss.ID == localIssue.ID || iss.ID == "ar-hid" {
			t.Fatalf("GET /tasks/issues leaked unauthorized issue %s", iss.ID)
		}
	}
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/issues/"+exposedIssue.ID, nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/issues/"+unassignedIssue.ID, nil, http.StatusOK)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/issues/"+hiddenIssue.ID, nil, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/issues/"+localIssue.ID, nil, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/issues/ar-hid", nil, http.StatusNotFound)

	var refs []model.Reference
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/board/references", nil, http.StatusOK), &refs); err != nil {
		t.Fatal(err)
	}
	for _, ref := range refs {
		if ref.ID == hiddenIssue.ID || ref.ID == localIssue.ID || ref.ID == "ar-hid" {
			t.Fatalf("GET /tasks/board/references leaked unauthorized item: %+v", ref)
		}
	}
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/locate/"+hiddenIssue.ID, nil, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/locate/ar-hid", nil, http.StatusNotFound)

	var sources []model.TaskSource
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/sources", nil, http.StatusOK), &sources); err != nil {
		t.Fatal(err)
	}
	for _, src := range sources {
		if src.DefaultAgentID == "agent-hidden" {
			t.Fatalf("GET /tasks/sources leaked hidden DefaultAgentID: %+v", src)
		}
	}
	var handover model.NoteHandover
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/tasks/notes/"+note.ID+"/handover", nil, http.StatusOK), &handover); err != nil {
		t.Fatal(err)
	}
	if handover.AgentID != "" {
		t.Fatalf("GET /tasks/notes/{id}/handover leaked hidden agent: %+v", handover)
	}

	// 3. All cross-agent write/delete/dispatch/handover/triage mutations MUST fail closed with 404.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues", model.IssueCreate{
		Title:           "Cross assign",
		AssigneeAgentID: "agent-hidden",
	}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues", model.IssueCreate{
		Title:           "Cross local assign",
		AssigneeAgentID: "agent-local",
	}, http.StatusNotFound)
	hiddenAssignee := "agent-hidden"
	dupHidden := hiddenIssue.ID
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/"+hiddenIssue.ID, model.IssueUpdate{LocalNote: &hiddenAssignee}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/"+localIssue.ID, model.IssueUpdate{LocalNote: &hiddenAssignee}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/ar-hid", model.IssueUpdate{LocalNote: &hiddenAssignee}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/"+exposedIssue.ID, model.IssueUpdate{AssigneeAgentID: &hiddenAssignee}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/tasks/issues/"+exposedIssue.ID, model.IssueUpdate{DuplicateOfIssueID: &dupHidden}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodDelete, "/peer/v1/tasks/issues/"+hiddenIssue.ID, nil, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/"+hiddenIssue.ID+"/remind-snooze", map[string]any{"minutes": 15}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/batch", model.IssueBatchUpdate{
		IDs:    []string{exposedIssue.ID, hiddenIssue.ID},
		Action: "archive",
	}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/batch", model.IssueBatchUpdate{
		IDs:             []string{exposedIssue.ID},
		Action:          "assign",
		AssigneeAgentID: "agent-hidden",
	}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/"+hiddenIssue.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: "cmd-dis-hid",
		AgentID:   "agent-a",
	}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/issues/batch-dispatch", model.IssueBatchDispatchInput{
		CommandID: "cmd-bdis-hid",
		Items:     []model.IssueBatchDispatchItem{{TaskID: hiddenIssue.ID, AgentID: "agent-a"}},
	}, http.StatusNotFound)
	// Cannot overwrite existing hidden-agent handover or bind handover to hidden agent.
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/tasks/notes/"+note.ID+"/handover", model.NoteHandover{
		AgentID: "agent-a",
	}, http.StatusNotFound)
	note2, err := h.App.CreateTaskNote(ctx, model.TaskNote{ID: "44444444-4444-4444-8444-444444444444", Title: "Fresh Note", Markdown: "# Fresh\n"})
	if err != nil {
		t.Fatal(err)
	}
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/tasks/notes/"+note2.ID+"/handover", model.NoteHandover{
		AgentID: "agent-hidden",
	}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/tasks/notes/"+note2.ID+"/handover", model.NoteHandover{
		AgentID: "agent-a",
	}, http.StatusOK)
	// Cannot clear a triage snapshot owned by a hidden agent.
	callPeer(t, h, actor, http.MethodDelete, "/peer/v1/tasks/triage/latest", nil, http.StatusNotFound)
	// Cannot run triage including a hidden issue.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/triage", model.TaskTriageInput{
		CommandID: "cmd-tri-bad",
		AgentID:   "agent-a",
		Tasks:     []model.TaskTriageTarget{{ID: hiddenIssue.ID, Record: model.TaskRecordWorkItem}},
	}, http.StatusNotFound)

	// 4. POST /tasks/triage for an exposed task MUST omit hidden/localOnly agents and their workspace roots from prompt.
	var triageSnap model.TaskTriageSnapshot
	rawTriage := callPeer(t, h, actor, http.MethodPost, "/peer/v1/tasks/triage", model.TaskTriageInput{
		CommandID: "cmd-tri-ok",
		AgentID:   "agent-a",
		Tasks:     []model.TaskTriageTarget{{ID: exposedIssue.ID, Record: model.TaskRecordWorkItem}},
	}, http.StatusOK)
	if err := json.Unmarshal(rawTriage, &triageSnap); err != nil {
		t.Fatal(err)
	}
	var runRaw string
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT data FROM runs WHERE id=?", triageSnap.RunID).Scan(&runRaw); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"agent-hidden", "Secret Hidden Agent", "secret-hidden-repo", "agent-local", "LocalOnly Private Agent", "secret-local-repo"} {
		if strings.Contains(runRaw, secret) {
			t.Fatalf("POST /tasks/triage leaked %q into agent prompt", secret)
		}
	}
	if !strings.Contains(runRaw, "agent-a") {
		t.Fatalf("POST /tasks/triage prompt missing exposed agent-a")
	}
}
