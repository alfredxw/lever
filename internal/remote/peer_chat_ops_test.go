package remote

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

func setupPeerTestHost(t *testing.T, level p.AccessLevel) (*Host, peerActor, string) {
	t.Helper()
	t.Setenv("LEVER_CODEX_PATH", filepath.Join(t.TempDir(), "missing-codex"))
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	rootDir, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scope := model.SharedScope{HubID: "hub-1", SpaceID: "space-1"}
	cred := p.Membership{
		Hub:       p.Identity{ID: scope.HubID},
		SpaceID:   scope.SpaceID,
		SpaceKind: "personal",
		UserID:    "user-1",
		DeviceID:  a.Store.DeviceID,
		Role:      p.Workstation,
	}
	err = a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES(?,?,?, ?,0,1,1,1)`,
			scope.HubID, scope.SpaceID, "", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)`,
			scope.HubID, scope.SpaceID, level); err != nil {
			return err
		}
		prov := model.Provider{ID: "codex", PluginID: "lever.codex", ContributionID: "codex", Type: "codex", Name: "Codex", Enabled: true}
		if _, err := tx.Exec("INSERT OR REPLACE INTO providers(id,data) VALUES(?,?)", prov.ID, store.JSON(prov)); err != nil {
			return err
		}
		cat := model.Catalog{
			Provider:          "codex",
			Models:            []model.ModelInfo{{ID: "gpt-5.4", Name: "GPT-5.4", Default: true}},
			DefaultPermission: "ask",
			Permissions:       []model.PermissionInfo{{ID: "ask", Name: "Ask"}},
			Capabilities:      model.ProviderCapabilities{Steering: true, MCP: true, Images: true, Files: true},
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO provider_catalogs(provider_id,config_dir,cwd,data) VALUES(?,?,?,?)`,
			"codex", "", rootDir, store.JSON(cat)); err != nil {
			return err
		}
		for _, spec := range []struct {
			id      string
			name    string
			exposed bool
		}{
			{"agent-a", "Alpha", true},
			{"agent-b", "Beta", true},
			{"agent-hidden", "Hidden", false},
		} {
			agent := model.Agent{
				ID:   spec.id,
				Name: spec.name,
				Profile: model.Profile{
					Provider:   "codex",
					Model:      "gpt-5.4",
					Permission: model.AgentPermissionAsk,
					Scope: model.Scope{
						PrimaryRootID: "root-1",
						Roots:         []model.Root{{ID: "root-1", Path: rootDir}},
					},
				},
			}
			if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
				return err
			}
			if spec.exposed {
				if _, err := tx.Exec("INSERT INTO hub_exposed_agents(hub,space,agent_id) VALUES(?,?,?)", scope.HubID, scope.SpaceID, agent.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Host{App: a}, peerActor{scope: scope, user: "user-1", device: "ctrl-1"}, rootDir
}

func callPeer(t *testing.T, h *Host, actor peerActor, method, path string, body any, wantStatus int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.servePeer(w, req, actor)
	if w.Code != wantStatus {
		t.Fatalf("%s %s: status %d (want %d): %s", method, path, w.Code, wantStatus, w.Body.String())
	}
	return w.Body.Bytes()
}

func TestPeerQueueAfterAndComparisons(t *testing.T) {
	h, actor, rootDir := setupPeerTestHost(t, p.AccessWorkspace)
	a := h.App

	// Seed a paused chat with an active upstream run and a queued run waiting on it,
	// plus a pending question request with a timeout.
	err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		scope := model.Scope{PrimaryRootID: "root-1", Roots: []model.Root{{ID: "root-1", Path: rootDir}}}
		sel := model.Selection{Provider: "codex", Model: "gpt-5.4", Permission: "ask"}
		chatA := model.Chat{ID: "chat-a", AgentID: "agent-a", Title: "Alpha Chat", Source: "user"}
		sessA := model.Session{ID: "sess-a", ChatID: "chat-a", AgentID: "agent-a", Kind: "main", Scope: scope, Selection: sel, QueuePaused: true}
		runActive := model.Run{
			ID: "run-active", SessionID: "sess-a", ChatID: "chat-a", AgentID: "agent-a",
			Sequence: 1, Input: "Build feature", Selection: sel, Status: "running", CanSteer: true,
			Items: []model.Item{{ID: "steer-1", Kind: "user", Status: "completed", Message: &model.Message{ID: "steer-1", Input: "Keep it concise"}}},
		}
		chatB := model.Chat{ID: "chat-b", AgentID: "agent-b", Title: "Beta Chat", Source: "user"}
		sessB := model.Session{ID: "sess-b", ChatID: "chat-b", AgentID: "agent-b", Kind: "topic", Title: "Beta Topic", Scope: scope, Selection: sel, QueuePaused: true}
		runQueued := model.Run{
			ID: "run-queued", SessionID: "sess-b", ChatID: "chat-b", AgentID: "agent-b",
			Sequence: 2, Input: "Review after alpha", Selection: sel, Status: "queued", Operation: "reply", Delivery: "queue",
			AfterRunIDs: []string{"run-active"},
		}
		reqQ := model.Request{
			ID: "req-1", RunID: "run-active", ChatID: "chat-a", SessionID: "sess-a",
			Kind: "question", Title: "Confirm", Status: "pending",
			ExpiresAt: time.Now().Add(2 * time.Minute).UTC().Format(time.RFC3339),
			Questions: []model.Question{{ID: "q1", Text: "Proceed?"}},
		}
		for _, c := range []model.Chat{chatA, chatB} {
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", c.ID, c.AgentID, store.JSON(c)); err != nil {
				return err
			}
		}
		for _, s := range []model.Session{sessA, sessB} {
			act := model.Conversation{ID: s.ID, ChatID: s.ChatID, AgentID: s.AgentID, Kind: s.Kind, Title: s.Title}
			if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)", s.ID, s.ChatID, s.Kind, store.JSON(s), store.JSON(act)); err != nil {
				return err
			}
		}
		for _, r := range []model.Run{runActive, runQueued} {
			if _, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)",
				r.ID, r.SessionID, r.ChatID, r.AgentID, "cmd-"+r.ID, "h-"+r.ID, r.Status, store.JSON(r)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("INSERT INTO run_dependencies(run_id,after_run_id) VALUES('run-queued','run-active')"); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO requests(id,run_id,chat_id,status,data) VALUES(?,?,?,?,?)", reqQ.ID, reqQ.RunID, reqQ.ChatID, reqQ.Status, store.JSON(reqQ))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Overview ?progress=1 returns full runs with waitingOn and scopePaths.
	var ov p.NodeOverview
	raw := callPeer(t, h, actor, http.MethodGet, "/peer/v1/overview?progress=1", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &ov); err != nil {
		t.Fatal(err)
	}
	runs := ov.RunList()
	if len(runs) != 2 {
		t.Fatalf("expected 2 overview runs, got %d", len(runs))
	}
	var foundQueued *model.Run
	for i := range runs {
		if runs[i].ID == "run-queued" {
			foundQueued = &runs[i]
		}
	}
	if foundQueued == nil || len(foundQueued.WaitingOn) != 1 || foundQueued.WaitingOn[0].RunID != "run-active" {
		t.Fatalf("expected waitingOn on overview queued run, got %+v", foundQueued)
	}
	if len(foundQueued.ScopePaths) != 1 || foundQueued.ScopePaths[0] != rootDir {
		t.Fatalf("expected scopePaths on overview run, got %+v", foundQueued.ScopePaths)
	}

	// 2. Chat endpoint returns queuedRuns with waitingOn and preserves steered user item message.
	var chatResp struct {
		model.ChatView
		QueuedRuns []model.Run `json:"queuedRuns"`
	}
	raw = callPeer(t, h, actor, http.MethodGet, "/peer/v1/chats/chat-a?steps=lazy", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &chatResp); err != nil {
		t.Fatal(err)
	}
	if len(chatResp.Runs) != 1 || len(chatResp.Runs[0].Items) != 1 || chatResp.Runs[0].Items[0].Message == nil || chatResp.Runs[0].Items[0].Message.Input != "Keep it concise" {
		t.Fatalf("expected steered user item message preserved, got %+v", chatResp.Runs)
	}

	// 3. Session runs endpoint returns session metadata (queuePaused) + queuedRuns with waitingOn.
	var sessResp struct {
		model.SessionRuns
		Session    *model.Session `json:"session"`
		QueuedRuns []model.Run    `json:"queuedRuns"`
	}
	raw = callPeer(t, h, actor, http.MethodGet, "/peer/v1/sessions/sess-b/runs?steps=lazy", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &sessResp); err != nil {
		t.Fatal(err)
	}
	if sessResp.Session == nil || !sessResp.Session.QueuePaused {
		t.Fatalf("expected session with queuePaused=true, got %+v", sessResp.Session)
	}
	if len(sessResp.QueuedRuns) != 1 || len(sessResp.QueuedRuns[0].WaitingOn) != 1 {
		t.Fatalf("expected 1 queued run with waitingOn, got %+v", sessResp.QueuedRuns)
	}

	// 4. Send message with afterRunIds via peer/v1/messages.
	var afterReceipt p.Receipt
	raw = callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId":   uuid.NewString(),
		"chatId":      "chat-b",
		"sessionId":   "sess-b",
		"operation":   "reply",
		"delivery":    "queue",
		"text":        "Follow up after active",
		"afterRunIds": []string{"run-active"},
	}, http.StatusOK)
	if err := json.Unmarshal(raw, &afterReceipt); err != nil {
		t.Fatal(err)
	}
	if afterReceipt.RunID == "" {
		t.Fatalf("expected runId in receipt, got %+v", afterReceipt)
	}

	// 5. Edit queued run via peer/v1/messages with editRunId.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId":   uuid.NewString(),
		"chatId":      "chat-b",
		"sessionId":   "sess-b",
		"operation":   "reply",
		"delivery":    "queue",
		"editRunId":   afterReceipt.RunID,
		"text":        "Edited follow up",
		"afterRunIds": []string{"run-active"},
	}, http.StatusOK)

	// 6. Remove queued run via peer/v1/runs/{id}/queue.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/runs/run-queued/queue", map[string]any{
		"commandId": uuid.NewString(),
		"action":    "remove",
	}, http.StatusOK)
	var removed model.Run
	removed, err = store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id='run-queued'")
	if err != nil || removed.Status != "cancelled" {
		t.Fatalf("expected run-queued to be cancelled, got %+v err=%v", removed, err)
	}

	// 7. Cancel question timeout via peer/v1/requests/{id}/cancel-timeout and emit a store event.
	seqBefore, err := a.Store.LatestEventSequence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/requests/req-1/cancel-timeout", map[string]any{
		"commandId": uuid.NewString(),
	}, http.StatusOK)
	reqAfter, err := store.Get[model.Request](t.Context(), a.Store.DB, "SELECT data FROM requests WHERE id='req-1'")
	if err != nil || reqAfter.ExpiresAt != "" {
		t.Fatalf("expected expiresAt cleared, got %+v err=%v", reqAfter, err)
	}
	seqAfter, err := a.Store.LatestEventSequence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if seqAfter <= seqBefore {
		t.Fatalf("expected event sequence to advance after cancel-timeout: before=%d after=%d", seqBefore, seqAfter)
	}

	// 8. Comparison rejects unexposed agent.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/comparisons", map[string]any{
		"commandId": uuid.NewString(),
		"chatId":    "chat-a",
		"agentIds":  []string{"agent-a", "agent-hidden"},
		"text":      "Should fail",
	}, http.StatusNotFound)

	// 9. Create & fetch comparison across exposed agents.
	var comp model.Comparison
	raw = callPeer(t, h, actor, http.MethodPost, "/peer/v1/comparisons", map[string]any{
		"commandId":   uuid.NewString(),
		"chatId":      "chat-a",
		"agentIds":    []string{"agent-a", "agent-b"},
		"sharedScope": true,
		"text":        "Compare both agents",
	}, http.StatusOK)
	if err := json.Unmarshal(raw, &comp); err != nil {
		t.Fatal(err)
	}
	if comp.ID == "" || len(comp.SessionIDs) != 2 {
		t.Fatalf("unexpected comparison: %+v", comp)
	}

	var compRes p.PeerComparison
	raw = callPeer(t, h, actor, http.MethodGet, "/peer/v1/comparisons/"+comp.ID+"?steps=lazy", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &compRes); err != nil {
		t.Fatal(err)
	}
	if len(compRes.Results) != 2 {
		t.Fatalf("expected 2 comparison results, got %d", len(compRes.Results))
	}

	// 10. Chat page includes the comparison entry.
	raw = callPeer(t, h, actor, http.MethodGet, "/peer/v1/chats/chat-a?steps=lazy", nil, http.StatusOK)
	chatResp = struct {
		model.ChatView
		QueuedRuns []model.Run `json:"queuedRuns"`
	}{}
	if err := json.Unmarshal(raw, &chatResp); err != nil {
		t.Fatal(err)
	}
	if len(chatResp.Comparisons) != 1 || chatResp.Comparisons[0].ID != comp.ID {
		t.Fatalf("expected comparison in chat page, got %+v", chatResp.Comparisons)
	}
}

func TestPeerClearedStarredAndPersonalScopeMarks(t *testing.T) {
	h, actor, rootDir := setupPeerTestHost(t, p.AccessChat)
	a := h.App

	err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		scope := model.Scope{PrimaryRootID: "root-1", Roots: []model.Root{{ID: "root-1", Path: rootDir}}}
		sel := model.Selection{Provider: "codex", Model: "gpt-5.4", Permission: "ask"}
		chat := model.Chat{ID: "chat-clear", AgentID: "agent-a", Title: "Personal Chat", Source: "user"}
		sess := model.Session{ID: "sess-clear", ChatID: "chat-clear", AgentID: "agent-a", Kind: "topic", Title: "Done Topic", Scope: scope, Selection: sel}
		act := model.Conversation{ID: sess.ID, ChatID: sess.ChatID, AgentID: sess.AgentID, Kind: sess.Kind, Title: sess.Title, UnreadSequence: 10}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)", sess.ID, sess.ChatID, sess.Kind, store.JSON(sess), store.JSON(act)); err != nil {
			return err
		}
		hiddenChat := model.Chat{ID: "chat-hidden", AgentID: "agent-hidden", Title: "Hidden Chat", Source: "user"}
		hiddenSess := model.Session{ID: "sess-hidden", ChatID: "chat-hidden", AgentID: "agent-hidden", Kind: "topic", Title: "Hidden", Scope: scope, Selection: sel}
		hiddenAct := model.Conversation{ID: hiddenSess.ID, ChatID: hiddenSess.ChatID, AgentID: hiddenSess.AgentID, Kind: hiddenSess.Kind, Title: hiddenSess.Title, UnreadSequence: 10}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", hiddenChat.ID, hiddenChat.AgentID, store.JSON(hiddenChat)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)", hiddenSess.ID, hiddenSess.ChatID, hiddenSess.Kind, store.JSON(hiddenSess), store.JSON(hiddenAct))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// A delayed Hub request must receive the rejection instead of a generic success.
	stale := callPeer(t, h, actor, http.MethodPost, "/peer/v1/sessions/cleared", map[string]any{
		"items": []model.ClearMark{{SessionID: "sess-clear", Sequence: 9}},
	}, http.StatusOK)
	var receipt model.ClearSessionsResult
	if err := json.Unmarshal(stale, &receipt); err != nil || len(receipt.Rejected) != 1 || receipt.Rejected[0].Reason != "new_activity" {
		t.Fatalf("stale clear receipt: %s (%v)", stale, err)
	}

	// 1. POST /peer/v1/sessions/cleared updates and restores personal peer sessions and rejects hidden sessions.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/sessions/cleared", map[string]any{
		"items": []model.ClearMark{{SessionID: "sess-clear", Sequence: 10}},
	}, http.StatusOK)
	const clearState = "SELECT coalesce(json_extract(activity,'$.clearedSequence'),0), coalesce(json_extract(activity,'$.clearedAt'),0) FROM sessions WHERE id='sess-clear'"
	var clearedSeq, clearedAt int64
	if err := a.Store.DB.QueryRow(clearState).Scan(&clearedSeq, &clearedAt); err != nil || clearedSeq != 10 || clearedAt <= 0 {
		t.Fatalf("after clear: sequence=%d clearedAt=%d (%v)", clearedSeq, clearedAt, err)
	}
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/sessions/cleared", map[string]any{
		"items": []model.ClearMark{{SessionID: "sess-clear", Sequence: 0}},
	}, http.StatusOK)
	if err := a.Store.DB.QueryRow(clearState).Scan(&clearedSeq, &clearedAt); err != nil || clearedSeq != 0 || clearedAt != 0 {
		t.Fatalf("after restore: sequence=%d clearedAt=%d (%v)", clearedSeq, clearedAt, err)
	}
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/sessions/cleared", map[string]any{
		"items": []model.ClearMark{{SessionID: "sess-hidden", Sequence: 10}},
	}, http.StatusNotFound)
	// Reject extra unknown field (e.g. legacy deviceId) via DisallowUnknownFields.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/sessions/cleared", map[string]any{
		"deviceId": "dev-1",
		"items":    []model.ClearMark{{SessionID: "sess-clear", Sequence: 10}},
	}, http.StatusBadRequest)

	// 2. PUT /peer/v1/settings/starred-models persists starred models over Peer API.
	raw := callPeer(t, h, actor, http.MethodPut, "/peer/v1/settings/starred-models", map[string][]string{
		"codex": {"gpt-5.4", "gpt-5.4", "o3"},
	}, http.StatusOK)
	var saved map[string][]string
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved["codex"]) != 2 || saved["codex"][0] != "gpt-5.4" || saved["codex"][1] != "o3" {
		t.Fatalf("unexpected starred models response: %+v", saved)
	}

	// 3. Hub WS frame fallback (controllerID == "") marks personal peer_chats read/cleared when confirm=0,
	// and blocks when confirm=1.
	if err := h.markScopeSessionsRead(t.Context(), actor.scope.HubID, actor.scope.SpaceID, "", []p.ReadMark{
		{SessionID: "sess-clear", Sequence: 10},
		{SessionID: "sess-hidden", Sequence: 10},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.markScopeSessionsCleared(t.Context(), actor.scope.HubID, actor.scope.SpaceID, "", []p.ClearMark{
		{SessionID: "sess-clear", Sequence: 10},
		{SessionID: "sess-hidden", Sequence: 10},
	}); err != nil {
		t.Fatal(err)
	}
	var readSeq, hiddenCleared int64
	if err := a.Store.DB.QueryRow("SELECT coalesce(json_extract(activity,'$.readSequence'),0), coalesce(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id='sess-clear'").Scan(&readSeq, &clearedSeq); err != nil || readSeq != 10 || clearedSeq != 10 {
		t.Fatalf("expected personal peer session read=10 cleared=10, got read=%d cleared=%d (%v)", readSeq, clearedSeq, err)
	}
	if err := a.Store.DB.QueryRow("SELECT coalesce(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id='sess-hidden'").Scan(&hiddenCleared); err != nil || hiddenCleared != 0 {
		t.Fatalf("hidden session must not be cleared, got %d (%v)", hiddenCleared, err)
	}

	if _, err := a.Store.DB.Exec("UPDATE remote_access SET confirm=1 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	if err := h.markScopeSessionsCleared(t.Context(), actor.scope.HubID, actor.scope.SpaceID, "", []p.ClearMark{
		{SessionID: "sess-clear", Sequence: 0},
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.DB.QueryRow("SELECT coalesce(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id='sess-clear'").Scan(&clearedSeq); err != nil || clearedSeq != 10 {
		t.Fatalf("untrusted controllerID=='' must not mutate confirm=1 space, got cleared=%d (%v)", clearedSeq, err)
	}

	// 4. Hub-issued LAN grant path (controllerID != "" on Hub membership origin != "") marks
	// personal peer_chats read/cleared and rejects hidden sessions.
	if _, err := a.Store.DB.Exec("UPDATE remote_access SET confirm=0 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	if err := h.markScopeSessionsCleared(t.Context(), actor.scope.HubID, actor.scope.SpaceID, actor.device, []p.ClearMark{
		{SessionID: "sess-clear", Sequence: 0},
		{SessionID: "sess-hidden", Sequence: 10},
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.DB.QueryRow("SELECT coalesce(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id='sess-clear'").Scan(&clearedSeq); err != nil || clearedSeq != 0 {
		t.Fatalf("expected Hub-LAN controller restore to set clearedSequence=0, got %d (%v)", clearedSeq, err)
	}
	if err := h.markScopeSessionsCleared(t.Context(), actor.scope.HubID, actor.scope.SpaceID, actor.device, []p.ClearMark{
		{SessionID: "sess-clear", Sequence: 12},
		{SessionID: "sess-hidden", Sequence: 12},
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.DB.QueryRow("SELECT coalesce(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id='sess-clear'").Scan(&clearedSeq); err != nil || clearedSeq != 12 {
		t.Fatalf("expected Hub-LAN controller clear to set clearedSequence=12, got %d (%v)", clearedSeq, err)
	}
	if err := a.Store.DB.QueryRow("SELECT coalesce(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id='sess-hidden'").Scan(&hiddenCleared); err != nil || hiddenCleared != 0 {
		t.Fatalf("hidden session must not be cleared via Hub-LAN controller, got %d (%v)", hiddenCleared, err)
	}

	// 5. MarkSessionsCleared emits scoped conversation-cleared events with chatId, sessionId, and clearedSequence
	// so /peer/v1/events streams them to connected peers without leaking hidden chats.
	beforeEvents, err := a.Store.LatestEventSequence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.MarkSessionsCleared(t.Context(), []model.ClearMark{
		{SessionID: "sess-clear", Sequence: 0},
		{SessionID: "sess-hidden", Sequence: 10},
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkSessionsCleared(t.Context(), []model.ClearMark{
		{SessionID: "sess-clear", Sequence: 15},
	}); err != nil {
		t.Fatal(err)
	}
	evCtx, evCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer evCancel()
	evReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/peer/v1/events?after=%d", beforeEvents), nil).WithContext(evCtx)
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		w := &pipeResponseWriter{header: http.Header{}, w: pw}
		h.servePeer(w, evReq, actor)
	}()
	var streamed []model.Event
	scanner := bufio.NewScanner(pr)
	for scanner.Scan() {
		line := scanner.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		var ev model.Event
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &ev) == nil && ev.Type == "conversation-cleared" {
			streamed = append(streamed, ev)
			if len(streamed) == 2 {
				evCancel()
				break
			}
		}
	}
	_ = pr.Close()
	if len(streamed) != 2 {
		t.Fatalf("expected 2 visible conversation-cleared events over /peer/v1/events, got %+v", streamed)
	}
	if streamed[0].ChatID != "chat-clear" || streamed[0].SessionID != "sess-clear" || streamed[0].ClearedSequence != 0 {
		t.Fatalf("unexpected restore event: %+v", streamed[0])
	}
	if streamed[1].ChatID != "chat-clear" || streamed[1].SessionID != "sess-clear" || streamed[1].ClearedSequence != 15 {
		t.Fatalf("unexpected clear event: %+v", streamed[1])
	}

	// 6. filterRunsAfter retains paused runs even when sequence <= afterSeq.
	runs := []model.Run{
		{ID: "r1", Sequence: 1, Status: "completed"},
		{ID: "r2", Sequence: 2, Status: "paused"},
		{ID: "r3", Sequence: 3, Status: "completed"},
	}
	filtered := filterRunsAfter(runs, 3)
	if len(filtered) != 1 || filtered[0].ID != "r2" {
		t.Fatalf("expected paused run r2 retained by filterRunsAfter, got %+v", filtered)
	}
}

func TestPeerMessageQuoteForwarding(t *testing.T) {
	h, actor, rootDir := setupPeerTestHost(t, p.AccessWorkspace)
	a := h.App

	err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		scope := model.Scope{PrimaryRootID: "root-1", Roots: []model.Root{{ID: "root-1", Path: rootDir}}}
		sel := model.Selection{Provider: "codex", Model: "gpt-5.4", Permission: "ask"}
		chats := []model.Chat{
			{ID: "chat-a", AgentID: "agent-a", Title: "Alpha Chat", Source: "user"},
			{ID: "chat-b", AgentID: "agent-b", Title: "Beta Chat", Source: "user"},
			{ID: "chat-hidden", AgentID: "agent-hidden", Title: "Secret Chat", Source: "user"},
		}
		for _, c := range chats {
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", c.ID, c.AgentID, store.JSON(c)); err != nil {
				return err
			}
		}
		sessions := []model.Session{
			{ID: "sess-a", ChatID: "chat-a", AgentID: "agent-a", Kind: "main", Scope: scope, Selection: sel},
			{ID: "sess-b", ChatID: "chat-b", AgentID: "agent-b", Kind: "main", Scope: scope, Selection: sel},
			{ID: "sess-hidden", ChatID: "chat-hidden", AgentID: "agent-hidden", Kind: "main", Scope: scope, Selection: sel},
		}
		for _, s := range sessions {
			if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", s.ID, s.ChatID, s.Kind, store.JSON(s)); err != nil {
				return err
			}
		}
		runs := []model.Run{
			{
				ID: "run-source", SessionID: "sess-a", ChatID: "chat-a", AgentID: "agent-a",
				Sequence: 1, Input: "Check deployment", Selection: sel, Status: "completed",
				Items: []model.Item{{ID: "item-1", Kind: "text", Status: "completed", Text: "Deployment passed all checks."}},
			},
			{
				ID: "run-secret", SessionID: "sess-hidden", ChatID: "chat-hidden", AgentID: "agent-hidden",
				Sequence: 2, Input: "Top secret", Selection: sel, Status: "completed",
				Items: []model.Item{{ID: "item-2", Kind: "text", Status: "completed", Text: "Private credentials."}},
			},
		}
		for _, r := range runs {
			if _, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)",
				r.ID, r.SessionID, r.ChatID, r.AgentID, "cmd-"+r.ID, "h-"+r.ID, r.Status, store.JSON(r)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Forward visible message into an existing chat as a new topic (empty note allowed when quote is present).
	var topicReceipt p.Receipt
	raw := callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId": uuid.NewString(),
		"chatId":    "chat-b",
		"operation": "topic",
		"text":      "",
		"quote": map[string]any{
			"runId":  "run-source",
			"role":   "assistant",
			"author": "spoofed",
			"text":   "spoofed",
		},
	}, http.StatusOK)
	if err := json.Unmarshal(raw, &topicReceipt); err != nil {
		t.Fatal(err)
	}
	if topicReceipt.ChatID != "chat-b" || topicReceipt.SessionID == "" || topicReceipt.SessionID == "sess-b" {
		t.Fatalf("expected new topic in chat-b, got %+v", topicReceipt)
	}
	topicRun, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", topicReceipt.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if topicRun.Quote == nil || topicRun.Quote.Author != "Alpha" || topicRun.Quote.Text != "Deployment passed all checks." {
		t.Fatalf("expected server-resolved quote, got %+v", topicRun.Quote)
	}
	topicSession, err := store.Get[model.Session](t.Context(), a.Store.DB, "SELECT data FROM sessions WHERE id=?", topicReceipt.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if topicSession.Kind != "topic" || topicSession.ChatID != "chat-b" {
		t.Fatalf("expected topic session in chat-b, got %+v", topicSession)
	}

	// 2. Forward visible message by agentId onto the target Agent's canonical main Chat (never spawns a duplicate Chat).
	var mainReceipt p.Receipt
	raw = callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId": uuid.NewString(),
		"agentId":   "agent-b",
		"operation": "main",
		"delivery":  "queue",
		"text":      "Please double check this rollout",
		"quote": map[string]any{
			"runId": "run-source",
			"role":  "assistant",
		},
	}, http.StatusOK)
	if err := json.Unmarshal(raw, &mainReceipt); err != nil {
		t.Fatal(err)
	}
	if mainReceipt.ChatID != "chat-b" || mainReceipt.SessionID != "sess-b" {
		t.Fatalf("expected canonical main chat-b/sess-b, got %+v", mainReceipt)
	}

	// 2b. Forward visible message by agentId as a new Topic also lands in canonical chat-b.
	var agentTopicReceipt p.Receipt
	raw = callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId": uuid.NewString(),
		"agentId":   "agent-b",
		"operation": "topic",
		"text":      "Spin off review",
		"quote": map[string]any{
			"runId": "run-source",
			"role":  "assistant",
		},
	}, http.StatusOK)
	if err := json.Unmarshal(raw, &agentTopicReceipt); err != nil {
		t.Fatal(err)
	}
	if agentTopicReceipt.ChatID != "chat-b" || agentTopicReceipt.SessionID == "" || agentTopicReceipt.SessionID == "sess-b" {
		t.Fatalf("expected new topic in canonical chat-b, got %+v", agentTopicReceipt)
	}

	// 3. Reject quoting a run from an unexposed agent/chat.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId": uuid.NewString(),
		"chatId":    "chat-b",
		"operation": "topic",
		"text":      "Leak attempt",
		"quote": map[string]any{
			"runId": "run-secret",
			"role":  "assistant",
		},
	}, http.StatusBadRequest)
}

func TestPeerRenameConversationAndReplaceRun(t *testing.T) {
	h, actor, rootDir := setupPeerTestHost(t, p.AccessChat)
	a := h.App

	err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		scope := model.Scope{PrimaryRootID: "root-1", Roots: []model.Root{{ID: "root-1", Path: rootDir}}}
		sel := model.Selection{Provider: "codex", Model: "gpt-5.4", Permission: "ask"}
		chats := []model.Chat{
			{ID: "chat-a", AgentID: "agent-a", Title: "Original Chat", Source: "user"},
			{ID: "chat-hidden", AgentID: "agent-hidden", Title: "Secret Chat", Source: "user"},
		}
		for _, c := range chats {
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", c.ID, c.AgentID, store.JSON(c)); err != nil {
				return err
			}
		}
		sessions := []model.Session{
			{ID: "sess-a", ChatID: "chat-a", AgentID: "agent-a", Kind: "main", Scope: scope, Selection: sel},
			{ID: "topic-a", ChatID: "chat-a", AgentID: "agent-a", Kind: "topic", Title: "Original Topic", Scope: scope, Selection: sel},
			{ID: "topic-hidden", ChatID: "chat-hidden", AgentID: "agent-hidden", Kind: "topic", Title: "Hidden Topic", Scope: scope, Selection: sel},
		}
		for _, s := range sessions {
			act := model.Conversation{ID: s.ID, ChatID: s.ChatID, AgentID: s.AgentID, Kind: s.Kind, Title: s.Title}
			if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)", s.ID, s.ChatID, s.Kind, store.JSON(s), store.JSON(act)); err != nil {
				return err
			}
		}
		runs := []model.Run{
			{
				ID: "run-orig", SessionID: "sess-a", ChatID: "chat-a", AgentID: "agent-a",
				Sequence: 1, Input: "Old prompt", Selection: sel, Status: "completed",
			},
			{
				ID: "run-hidden", SessionID: "topic-hidden", ChatID: "chat-hidden", AgentID: "agent-hidden",
				Sequence: 1, Input: "Secret prompt", Selection: sel, Status: "completed",
			},
		}
		for _, r := range runs {
			if _, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)",
				r.ID, r.SessionID, r.ChatID, r.AgentID, "cmd-"+r.ID, "h-"+r.ID, r.Status, store.JSON(r)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Rename visible chat title.
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/chats/chat-a/title", map[string]any{
		"title": "Renamed Chat",
	}, http.StatusOK)
	chatA, err := store.Get[model.Chat](t.Context(), a.Store.DB, "SELECT data FROM chats WHERE id='chat-a'")
	if err != nil || chatA.Title != "Renamed Chat" {
		t.Fatalf("expected Renamed Chat, got %+v err=%v", chatA, err)
	}

	// 2. Rename visible topic title.
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/chats/chat-a/title", map[string]any{
		"topicId": "topic-a",
		"title":   "Renamed Topic",
	}, http.StatusOK)
	topicA, err := store.Get[model.Session](t.Context(), a.Store.DB, "SELECT data FROM sessions WHERE id='topic-a'")
	if err != nil || topicA.Title != "Renamed Topic" {
		t.Fatalf("expected Renamed Topic, got %+v err=%v", topicA, err)
	}

	// 3. Reject renaming hidden chat or cross-chat hidden topic.
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/chats/chat-hidden/title", map[string]any{
		"title": "Nope",
	}, http.StatusNotFound)
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/chats/chat-a/title", map[string]any{
		"topicId": "topic-hidden",
		"title":   "Nope",
	}, http.StatusNotFound)

	// 4. Forward replaceRunId on /peer/v1/messages to supersede the original run.
	var receipt p.Receipt
	raw := callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId":    uuid.NewString(),
		"chatId":       "chat-a",
		"sessionId":    "sess-a",
		"operation":    "main",
		"replaceRunId": "run-orig",
		"text":         "Updated prompt",
	}, http.StatusOK)
	if err := json.Unmarshal(raw, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.RunID == "" || receipt.RunID == "run-orig" {
		t.Fatalf("expected replacement run id, got %+v", receipt)
	}
	origRun, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id='run-orig'")
	if err != nil || !origRun.Superseded {
		t.Fatalf("expected run-orig to be marked superseded, got %+v err=%v", origRun, err)
	}

	// 5. Reject replaceRunId targeting an unexposed run.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId":    uuid.NewString(),
		"chatId":       "chat-a",
		"sessionId":    "sess-a",
		"operation":    "main",
		"replaceRunId": "run-hidden",
		"text":         "Leak replace",
	}, http.StatusNotFound)

	// 6. Reject rename when readOnly is enabled.
	if _, err := a.Store.DB.ExecContext(t.Context(), "UPDATE remote_access SET read_only=1"); err != nil {
		t.Fatal(err)
	}
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/chats/chat-a/title", map[string]any{
		"title": "Blocked",
	}, http.StatusForbidden)
}

func TestUnifiedMainSessionParity(t *testing.T) {
	h, actor, rootDir := setupPeerTestHost(t, p.AccessChat)
	a := h.App

	err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		scope := model.Scope{PrimaryRootID: "root-1", Roots: []model.Root{{ID: "root-1", Path: rootDir}}}
		sel := model.Selection{Provider: "codex", Model: "gpt-5.4", Permission: "ask"}
		chat := model.Chat{ID: "chat-u", AgentID: "agent-a", Title: "Unified Chat Title", Source: "user"}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		mainSess := model.Session{ID: "sess-u", ChatID: "chat-u", AgentID: "agent-a", Kind: "main", Scope: scope, Selection: sel}
		act := model.Conversation{ID: mainSess.ID, ChatID: mainSess.ChatID, AgentID: mainSess.AgentID, Kind: "main", Title: chat.Title, UnreadSequence: 5}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)", mainSess.ID, mainSess.ChatID, mainSess.Kind, store.JSON(mainSess), store.JSON(act)); err != nil {
			return err
		}
		run := model.Run{
			ID: "run-u1", SessionID: mainSess.ID, ChatID: chat.ID, AgentID: "agent-a",
			Input: "First prompt", Selection: sel, Status: "completed", Operation: "main",
		}
		if err := store.InsertRun(tx, &run, "cmd-u1", "h-u1"); err != nil {
			return err
		}
		comp := model.Comparison{ID: "cmp-u1", ChatID: chat.ID, Sequence: run.Sequence + 1, Message: model.Message{Input: "Compare A vs B"}, SessionIDs: []string{mainSess.ID}}
		if _, err := tx.Exec("INSERT INTO comparisons(id,chat_id,position,command_id,input_hash,data) VALUES(?,?,?,?,?,?)",
			comp.ID, comp.ChatID, run.Sequence+1, "cmd-cmp-u1", "h-cmp-u1", store.JSON(comp)); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. SessionView and AgentTopicsPage backfill main session title from Chat and include Comparisons.
	sv, err := a.Store.SessionView(t.Context(), "sess-u")
	if err != nil || sv.Session.Title != "Unified Chat Title" {
		t.Fatalf("expected main session title fallback, got %+v err=%v", sv.Session, err)
	}
	page, err := a.Store.AgentTopicsPageWithOptions(t.Context(), "agent-a", 0, 20, store.PageOptions{IncludeMain: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].Title != "Unified Chat Title" {
		t.Fatalf("expected main session with title in agent topics, got %+v", page.Sessions)
	}
	if len(page.Comparisons) != 1 || page.Comparisons[0].ID != "cmp-u1" {
		t.Fatalf("expected comparison in agent topics when IncludeMain=true, got %+v", page.Comparisons)
	}

	// 2. Rename main session via its sessionId updates both chat and session titles.
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/chats/chat-u/title", map[string]any{
		"topicId": "sess-u",
		"title":   "Renamed Unified Main",
	}, http.StatusOK)
	chatU, err := store.Get[model.Chat](t.Context(), a.Store.DB, "SELECT data FROM chats WHERE id='chat-u'")
	if err != nil || chatU.Title != "Renamed Unified Main" {
		t.Fatalf("expected chat title synced, got %+v err=%v", chatU, err)
	}
	sessU, err := store.Get[model.Session](t.Context(), a.Store.DB, "SELECT data FROM sessions WHERE id='sess-u'")
	if err != nil || sessU.Title != "Renamed Unified Main" {
		t.Fatalf("expected main session title synced, got %+v err=%v", sessU, err)
	}

	// 3. Pinned main session is protected from MarkSessionsCleared until unpinned.
	if err := a.MarkSessionsPinned(t.Context(), []model.PinMark{{SessionID: "sess-u", PinnedAt: 1700000000}}); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkSessionsCleared(t.Context(), []model.ClearMark{{SessionID: "sess-u", Sequence: 10}}); err != nil {
		t.Fatal(err)
	}
	var clearedSeq int64
	if err := a.Store.DB.QueryRow("SELECT COALESCE(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id='sess-u'").Scan(&clearedSeq); err != nil {
		t.Fatal(err)
	}
	if clearedSeq != 0 {
		t.Fatalf("expected pinned main session to resist clearing, got clearedSequence=%d", clearedSeq)
	}
	if err := a.MarkSessionsPinned(t.Context(), []model.PinMark{{SessionID: "sess-u", PinnedAt: 0}}); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkSessionsCleared(t.Context(), []model.ClearMark{{SessionID: "sess-u", Sequence: 10}}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.DB.QueryRow("SELECT COALESCE(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id='sess-u'").Scan(&clearedSeq); err != nil {
		t.Fatal(err)
	}
	if clearedSeq != 10 {
		t.Fatalf("expected unpinned main session to clear, got clearedSequence=%d", clearedSeq)
	}

	// 4. POST /peer/v1/messages with operation='reply' targeting a main session succeeds.
	var receipt p.Receipt
	raw := callPeer(t, h, actor, http.MethodPost, "/peer/v1/messages", map[string]any{
		"commandId": uuid.NewString(),
		"chatId":    "chat-u",
		"sessionId": "sess-u",
		"operation": "reply",
		"text":      "Follow up via unified reply",
	}, http.StatusOK)
	if err := json.Unmarshal(raw, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.RunID == "" {
		t.Fatalf("expected run receipt for main reply, got %+v", receipt)
	}
	replyRun, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", receipt.RunID)
	if err != nil || replyRun.SessionID != "sess-u" || replyRun.Operation != "main" {
		t.Fatalf("expected main session run normalized to operation=main, got %+v err=%v", replyRun, err)
	}
}

type pipeResponseWriter struct {
	header http.Header
	w      io.Writer
	status int
}

func (p *pipeResponseWriter) Header() http.Header         { return p.header }
func (p *pipeResponseWriter) WriteHeader(code int)        { p.status = code }
func (p *pipeResponseWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeResponseWriter) Flush()                      {}
