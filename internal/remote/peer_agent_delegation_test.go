package remote

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

var tinyValidPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x60, 0x60, 0x60, 0x60,
	0x00, 0x00, 0x00, 0x05, 0x00, 0x01, 0x87, 0xa1,
	0x4e, 0xdd, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45,
	0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

func TestPeerAgentCreateEditArchiveRestoreAndAvatar(t *testing.T) {
	wsHost, wsActor, _ := setupPeerTestHost(t, p.AccessWorkspace)
	callPeer(t, wsHost, wsActor, http.MethodPost, "/peer/v1/agents", map[string]any{"name": "Denied"}, http.StatusForbidden)

	h, actor, rootDir := setupPeerTestHost(t, p.AccessAdmin)
	subDir := filepath.Join(rootDir, "mobile-agent")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.addBrowseRoot(t.Context(), rootDir); err != nil {
		t.Fatal(err)
	}

	var roots []browseRoot
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/fs/browse", nil, http.StatusOK), &roots); err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0].Path == "" {
		t.Fatalf("expected 1 browse root with path, got %+v", roots)
	}

	// Upload custom PNG avatar via base64 JSON
	var uploadedAvatar model.Avatar
	rawAvatar := callPeer(t, h, actor, http.MethodPost, "/peer/v1/avatars", map[string]string{
		"data": base64.StdEncoding.EncodeToString(tinyValidPNG),
	}, http.StatusOK)
	if err := json.Unmarshal(rawAvatar, &uploadedAvatar); err != nil {
		t.Fatal(err)
	}
	if uploadedAvatar.Kind != "image" || len(uploadedAvatar.Value) != 64 {
		t.Fatalf("unexpected uploaded avatar: %+v", uploadedAvatar)
	}
	fetchedBytes := callPeer(t, h, actor, http.MethodGet, "/peer/v1/avatars/"+uploadedAvatar.Value, nil, http.StatusOK)
	if len(fetchedBytes) == 0 {
		t.Fatal("expected binary avatar payload")
	}

	// Reject unknown/flat top-level fields instead of silently ignoring them.
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/agents", map[string]any{
		"name":         "Legacy Flat",
		"instructions": "should fail strict decode",
	}, http.StatusBadRequest)

	// Reject directories outside configured remote_browse_roots.
	outsideDir := t.TempDir()
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/agents", map[string]any{
		"name": "Outside Root",
		"profile": map[string]any{
			"provider":      "codex",
			"roots":         []map[string]any{{"id": "root", "path": outsideDir}},
			"primaryRootId": "root",
		},
	}, http.StatusForbidden)

	// Create full nested Agent profile with selected delegation rule & custom avatar
	var created model.Agent
	createResp := callPeer(t, h, actor, http.MethodPost, "/peer/v1/agents", map[string]any{
		"name":   "Mobile Architect",
		"avatar": uploadedAvatar,
		"profile": map[string]any{
			"description":           "iOS created agent",
			"instructions":          "Follow strict monochrome design.",
			"provider":              "codex",
			"model":                 "gpt-5.4",
			"backgroundTopicModel":  map[string]string{"provider": "codex", "model": "gpt-background"},
			"subagentModel":         map[string]string{"provider": "codex", "model": "gpt-5.4"},
			"effort":                "high",
			"speed":                 "fast",
			"permission":            "auto",
			"roots":                 []map[string]any{{"id": "root", "path": filepath.Join(roots[0].Path, "mobile-agent")}},
			"primaryRootId":         "root",
			"mcpServers":            []string{"srv-1"},
			"delegationPolicy":      "selected",
			"delegations":           []map[string]any{{"agentId": "agent-b", "confirm": true}},
			"acceptDelegations":     true,
			"allowRemoteDelegation": false,
			"maxDelegationDepth":    2,
			"delegationWaitMode":    "auto",
		},
	}, http.StatusOK)
	if err := json.Unmarshal(createResp, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.UpdatedAt == "" {
		t.Fatalf("missing id/updatedAt on created agent: %+v", created)
	}
	if created.Profile.Instructions != "Follow strict monochrome design." ||
		created.Profile.DelegationPolicy != model.DelegationPolicySelected ||
		len(created.Profile.Delegations) != 1 ||
		!created.Profile.Delegations[0].Confirm ||
		created.Profile.MaxDelegationDepth != 2 ||
		created.Profile.DelegationWaitMode != model.DelegationWaitModeAuto {
		t.Fatalf("created profile fields mismatch: %+v", created.Profile)
	}

	// Seed server-side WorktreeSetup (sanitized out of peer responses) and confirm PUT preserves it when roots stay unchanged.
	if err := h.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		var stored model.Agent
		if err := json.Unmarshal([]byte(func() string {
			var raw string
			_ = tx.QueryRow("SELECT data FROM agents WHERE id=?", created.ID).Scan(&raw)
			return raw
		}()), &stored); err != nil {
			return err
		}
		stored.Profile.WorktreeSetup = map[string]string{"/repo/.git": "pnpm install"}
		_, err := tx.Exec("UPDATE agents SET data=? WHERE id=?", store.JSON(stored), created.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	updatedPayload := created
	updatedPayload.Profile.Instructions = "Updated via full PUT"
	updatedPayload.Profile.WorktreeSetup = map[string]string{"/repo/.git": "malicious"}
	var afterPut model.Agent
	putResp := callPeer(t, h, actor, http.MethodPut, "/peer/v1/agents/"+created.ID, updatedPayload, http.StatusOK)
	if err := json.Unmarshal(putResp, &afterPut); err != nil {
		t.Fatal(err)
	}
	if afterPut.Profile.Instructions != "Updated via full PUT" || afterPut.Profile.WorktreeSetup != nil {
		t.Fatalf("unexpected PUT response: %+v", afterPut.Profile)
	}
	storedAfterPut, err := store.Get[model.Agent](t.Context(), h.App.Store.DB, "SELECT data FROM agents WHERE id=?", created.ID)
	if err != nil || storedAfterPut.Profile.WorktreeSetup["/repo/.git"] != "pnpm install" {
		t.Fatalf("expected WorktreeSetup preserved and tamper-proof across PUT, got %+v (%v)", storedAfterPut.Profile.WorktreeSetup, err)
	}

	// Verify 409 conflict on stale updatedAt
	callPeer(t, h, actor, http.MethodPatch, "/peer/v1/agents/"+created.ID, map[string]any{
		"updatedAt": "2000-01-01T00:00:00Z",
		"name":      "Stale Write",
	}, http.StatusConflict)

	// Partial PATCH preserves omitted nested profile fields (mcpServers, instructions).
	var patched model.Agent
	patchResp := callPeer(t, h, actor, http.MethodPatch, "/peer/v1/agents/"+created.ID, map[string]any{
		"updatedAt": afterPut.UpdatedAt,
		"profile":   map[string]any{"description": "Patched summary"},
	}, http.StatusOK)
	if err := json.Unmarshal(patchResp, &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Profile.SubagentModel == nil || patched.Profile.SubagentModel.Model != "gpt-5.4" ||
		patched.Profile.BackgroundTopicModel == nil || patched.Profile.BackgroundTopicModel.Model != "gpt-background" ||
		patched.Profile.Description != "Patched summary" ||
		patched.Profile.Instructions != "Updated via full PUT" ||
		len(patched.Profile.MCPServers) != 1 || patched.Profile.MCPServers[0] != "srv-1" {
		t.Fatalf("PATCH lost omitted profile fields: %+v", patched.Profile)
	}

	// Changing roots via PATCH clears WorktreeSetup.
	var reRooted model.Agent
	reRootResp := callPeer(t, h, actor, http.MethodPatch, "/peer/v1/agents/"+created.ID, map[string]any{
		"updatedAt": patched.UpdatedAt,
		"profile": map[string]any{
			"backgroundTopicModel": nil,
			"subagentModel":        nil,
			"roots":                []map[string]any{{"id": "root", "path": roots[0].Path}},
			"primaryRootId":        "root",
		},
	}, http.StatusOK)
	if err := json.Unmarshal(reRootResp, &reRooted); err != nil {
		t.Fatal(err)
	}
	if reRooted.Profile.BackgroundTopicModel != nil || reRooted.Profile.SubagentModel != nil || reRooted.Profile.Model != "gpt-5.4" {
		t.Fatalf("PATCH did not reset the subagent model independently: %+v", reRooted.Profile)
	}
	storedAfterRoot, err := store.Get[model.Agent](t.Context(), h.App.Store.DB, "SELECT data FROM agents WHERE id=?", created.ID)
	if err != nil || storedAfterRoot.Profile.WorktreeSetup != nil {
		t.Fatalf("expected WorktreeSetup cleared when roots change, got %+v (%v)", storedAfterRoot.Profile.WorktreeSetup, err)
	}

	// Archive agent via PATCH
	var archived model.Agent
	archResp := callPeer(t, h, actor, http.MethodPatch, "/peer/v1/agents/"+created.ID, map[string]any{
		"updatedAt": reRooted.UpdatedAt,
		"archived":  true,
	}, http.StatusOK)
	if err := json.Unmarshal(archResp, &archived); err != nil {
		t.Fatal(err)
	}
	if !archived.Archived {
		t.Fatalf("expected archived=true, got %+v", archived)
	}

	var archivedList []model.Agent
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/archived", nil, http.StatusOK), &archivedList); err != nil {
		t.Fatal(err)
	}
	if len(archivedList) != 1 || archivedList[0].ID != created.ID {
		t.Fatalf("expected archived agent in /agents/archived, got %+v", archivedList)
	}

	// Restore archived agent via PATCH /peer/v1/agents/{id}
	var restored model.Agent
	resResp := callPeer(t, h, actor, http.MethodPatch, "/peer/v1/agents/"+created.ID, map[string]any{
		"updatedAt": archived.UpdatedAt,
		"archived":  false,
	}, http.StatusOK)
	if err := json.Unmarshal(resResp, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Archived || restored.Profile.Instructions != "Updated via full PUT" {
		t.Fatalf("expected restored agent with preserved profile, got %+v", restored)
	}
}

func TestPeerChatDelegationsAndChildRequestForwarding(t *testing.T) {
	h, actor, rootDir := setupPeerTestHost(t, p.AccessAdmin)
	a := h.App

	// Save global delegation settings via peer admin endpoint
	var savedSettings model.DelegationSettings
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodPut, "/peer/v1/settings/delegation", map[string]any{
		"defaultPolicy": "all",
		"visibility":    "running",
		"chatMode":      "bySender",
		"waitMode":      "auto",
		"maxDepth":      2,
		"maxConcurrent": 6,
	}, http.StatusOK), &savedSettings); err != nil {
		t.Fatal(err)
	}
	if savedSettings.DefaultPolicy != model.DelegationPolicyAll || savedSettings.Visibility != model.DelegationVisibilityRunningOnly || savedSettings.WaitMode != model.DelegationWaitModeAuto {
		t.Fatalf("unexpected saved delegation settings: %+v", savedSettings)
	}

	err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		parentChat := model.Chat{ID: "chat-parent", AgentID: "agent-a", Title: "Parent Task", Source: "user", CreatedAt: "2026-04-19T10:00:00Z", UpdatedAt: "2026-04-19T10:00:00Z"}
		parentSess := model.Session{ID: "sess-parent", ChatID: "chat-parent", AgentID: "agent-a", Kind: "main", Scope: model.Scope{PrimaryRootID: "root-1", Roots: []model.Root{{ID: "root-1", Path: rootDir}}}, CreatedAt: "2026-04-19T10:00:00Z"}
		parentRun := model.Run{ID: "run-parent", SessionID: "sess-parent", ChatID: "chat-parent", AgentID: "agent-a", Sequence: 1, Input: "Delegate to Beta", Status: "running", CreatedAt: "2026-04-19T10:00:00Z"}

		childChat := model.Chat{ID: "chat-child", AgentID: "agent-b", Title: "Delegated Task", Source: "delegation", DelegationSender: &model.DelegationSender{AgentID: "agent-a", AgentName: "Alpha"}, CreatedAt: "2026-04-19T10:01:00Z", UpdatedAt: "2026-04-19T10:01:00Z"}
		childSess := model.Session{ID: "sess-child", ChatID: "chat-child", AgentID: "agent-b", Kind: "topic", Title: "Audit API", ParentRunID: "run-parent", Scope: model.Scope{PrimaryRootID: "root-1", Roots: []model.Root{{ID: "root-1", Path: rootDir}}}, CreatedAt: "2026-04-19T10:01:00Z"}
		childRun := model.Run{ID: "run-child", SessionID: "sess-child", ChatID: "chat-child", AgentID: "agent-b", Sequence: 1, Input: "Audit endpoints", Status: "waiting_user", LocalDelegation: true, Quiet: true, CreatedAt: "2026-04-19T10:01:00Z"}
		childReq := model.Request{ID: "req-child-1", RunID: "run-child", ChatID: "chat-child", SessionID: "sess-child", Kind: "approval", Title: "Run go test", Detail: "go test ./...", Status: "pending"}

		del := model.Delegation{
			ID:              "del-1",
			ParentSessionID: "sess-parent",
			ParentRunID:     "run-parent",
			AgentID:         "agent-b",
			SessionID:       "sess-child",
			ChatID:          "chat-child",
			RunID:           "run-child",
			RunIDs:          []string{"run-child"},
			Turn:            1,
		}

		for _, c := range []model.Chat{parentChat, childChat} {
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", c.ID, c.AgentID, store.JSON(c)); err != nil {
				return err
			}
		}
		for _, s := range []model.Session{parentSess, childSess} {
			act := model.Conversation{ID: s.ID, ChatID: s.ChatID, AgentID: s.AgentID, Kind: s.Kind, Title: s.Title}
			if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)", s.ID, s.ChatID, s.Kind, store.JSON(s), store.JSON(act)); err != nil {
				return err
			}
		}
		for _, r := range []model.Run{parentRun, childRun} {
			if _, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)",
				r.ID, r.SessionID, r.ChatID, r.AgentID, "cmd-"+r.ID, "h-"+r.ID, r.Status, store.JSON(r)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("INSERT INTO requests(id,run_id,chat_id,status,data) VALUES(?,?,?,?,?)",
			childReq.ID, childReq.RunID, childReq.ChatID, childReq.Status, store.JSON(childReq)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES(?,?,?,?,?)",
			del.ID, del.ParentRunID, "rk-1", "ih-1", store.JSON(del)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,created_at) VALUES(?,?,?,?,?,?,?,?,?)",
			"dr-1", del.ID, del.ParentSessionID, del.ParentRunID, del.RunID, "rk-1", "ih-1", 1, "2026-04-19T10:01:00Z")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	var parentView struct {
		Requests    []model.Request        `json:"requests"`
		Delegations *model.ChatDelegations `json:"delegations"`
	}
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/chats/chat-parent", nil, http.StatusOK), &parentView); err != nil {
		t.Fatal(err)
	}
	if parentView.Delegations == nil || len(parentView.Delegations.Outgoing["run-parent"]) != 1 {
		t.Fatalf("expected outgoing delegation on parent chat, got %+v", parentView.Delegations)
	}
	outRun := parentView.Delegations.Outgoing["run-parent"][0]
	if outRun.AgentName != "Beta" || outRun.DelegationID != "del-1" {
		t.Fatalf("expected resolved child agentName Beta, got %+v", outRun)
	}
	if len(parentView.Requests) != 1 || parentView.Requests[0].ID != "req-child-1" {
		t.Fatalf("expected forwarded pending child request req-child-1, got %+v", parentView.Requests)
	}

	var childView struct {
		Delegations *model.ChatDelegations `json:"delegations"`
	}
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/chats/chat-child", nil, http.StatusOK), &childView); err != nil {
		t.Fatal(err)
	}
	if childView.Delegations == nil || childView.Delegations.Sources["sess-child"].AgentName != "Alpha" {
		t.Fatalf("expected delegation source back-reference to Alpha on sess-child, got %+v", childView.Delegations)
	}
}

func TestPeerPermissionSettingsComposerMetaAndRunPermission(t *testing.T) {
	wsHost, wsActor, _ := setupPeerTestHost(t, p.AccessWorkspace)
	callPeer(t, wsHost, wsActor, http.MethodPut, "/peer/v1/settings/permissions", map[string]any{
		"defaultMode": "yolo",
	}, http.StatusForbidden)
	var wsSettings model.PermissionSettings
	if err := json.Unmarshal(callPeer(t, wsHost, wsActor, http.MethodGet, "/peer/v1/settings/permissions", nil, http.StatusOK), &wsSettings); err != nil {
		t.Fatal(err)
	}
	if wsSettings.DefaultMode != model.DefaultPermissionAuto {
		t.Fatalf("expected default permission mode auto, got %+v", wsSettings)
	}

	h, actor, rootDir := setupPeerTestHost(t, p.AccessAdmin)
	var saved model.PermissionSettings
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodPut, "/peer/v1/settings/permissions", map[string]any{
		"defaultMode": "yolo",
	}, http.StatusOK), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.DefaultMode != model.DefaultPermissionYOLO {
		t.Fatalf("expected saved permission mode yolo, got %+v", saved)
	}

	var overview p.NodeOverview
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/overview", nil, http.StatusOK), &overview); err != nil {
		t.Fatal(err)
	}
	if overview.PermissionSettings == nil || overview.PermissionSettings.DefaultMode != model.DefaultPermissionYOLO {
		t.Fatalf("expected overview permissionSettings=yolo, got %+v", overview.PermissionSettings)
	}

	var meta p.ComposerMeta
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK), &meta); err != nil {
		t.Fatal(err)
	}
	if len(meta.Providers) == 0 {
		t.Fatalf("expected providers in composer meta")
	}
	codex := meta.Providers[0]
	if codex.DefaultPermission != "full_access" {
		t.Fatalf("expected codex defaultPermission=full_access under yolo, got %+v", codex)
	}
	if len(codex.Permissions) == 0 || codex.PolicyPermissions["auto"] != "auto_review" {
		t.Fatalf("expected normalized codex permissions and policyPermissions, got %+v", codex)
	}

	// Switch back to auto and confirm composer meta updates defaultPermission accordingly.
	callPeer(t, h, actor, http.MethodPut, "/peer/v1/settings/permissions", map[string]any{
		"defaultMode": "auto",
	}, http.StatusOK)
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Providers[0].DefaultPermission != "auto_review" {
		t.Fatalf("expected codex defaultPermission=auto_review under auto, got %+v", meta.Providers[0])
	}

	// Verify POST /peer/v1/runs/{id}/permission dispatches to App.SetRunPermission.
	if err := h.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		chat := model.Chat{ID: "chat-perm", AgentID: "agent-a", Title: "Perm", Source: "user", CreatedAt: "2026-04-19T10:00:00Z", UpdatedAt: "2026-04-19T10:00:00Z"}
		sess := model.Session{ID: "sess-perm", ChatID: "chat-perm", AgentID: "agent-a", Kind: "main", Scope: model.Scope{PrimaryRootID: "root-1", Roots: []model.Root{{ID: "root-1", Path: rootDir}}}, CreatedAt: "2026-04-19T10:00:00Z"}
		run := model.Run{ID: "run-perm", SessionID: "sess-perm", ChatID: "chat-perm", AgentID: "agent-a", Sequence: 1, Input: "Hi", Status: "completed", CreatedAt: "2026-04-19T10:00:00Z"}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, sess.ChatID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)",
			run.ID, run.SessionID, run.ChatID, run.AgentID, "cmd-perm", "h-perm", run.Status, store.JSON(run))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/runs/run-perm/permission", map[string]any{
		"commandId":  "11111111-1111-4111-8111-111111111111",
		"permission": "",
	}, http.StatusBadRequest)
	callPeer(t, h, actor, http.MethodPost, "/peer/v1/runs/run-perm/permission", map[string]any{
		"commandId":  "22222222-2222-4222-8222-222222222222",
		"permission": "full_access",
	}, http.StatusConflict)

	// Uncached generic ACP providers must not advertise policyPermissions until discovered;
	// cached mode-less ACP providers advertise ask/auto/full_access with empty IDs.
	customCfg := model.Provider{ID: "custom-acp", Name: "Custom ACP", Type: "acp", Command: "custom-acp", Enabled: true}
	dshCfg := model.Provider{ID: "dsh", Name: "DeepSeek Harness", Type: "acp", PluginID: "lever.dsh", Command: "dsh", Args: []string{"--profile", "acp"}, Enabled: true}
	if err := h.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO plugins(id,data) VALUES(?,?)`, "lever.dsh", store.JSON(model.Plugin{ID: "lever.dsh", Installed: true, Enabled: true})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO providers(id,data) VALUES(?,?)`, customCfg.ID, store.JSON(customCfg)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO providers(id,data) VALUES(?,?)`, dshCfg.ID, store.JSON(dshCfg))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK), &meta); err != nil {
		t.Fatal(err)
	}
	findProvider := func(id string) *p.ProviderCatalog {
		for i := range meta.Providers {
			if meta.Providers[i].ID == id {
				return &meta.Providers[i]
			}
		}
		return nil
	}
	if custom := findProvider("custom-acp"); custom == nil || len(custom.PolicyPermissions) != 0 {
		t.Fatalf("expected uncached custom-acp to omit policyPermissions, got %+v", custom)
	}
	// Built-in dsh exposes synthesized presets before discovery so mobile/hub pickers stay consistent.
	if dsh := findProvider("dsh"); dsh == nil ||
		dsh.PolicyPermissions["ask"] != "workspace-write" ||
		dsh.PolicyPermissions["auto"] != "workspace-write" ||
		dsh.PolicyPermissions["full_access"] != "danger-full-access" ||
		dsh.PolicyPermissions["read_only"] != "read-only" {
		t.Fatalf("expected uncached dsh to expose synthesized presets, got %+v", dsh)
	}
	if err := h.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		cat := model.Catalog{Provider: "custom-acp", Models: []model.ModelInfo{{ID: "m1", Name: "M1", Default: true}}, Permissions: []model.PermissionInfo{}}
		_, err := tx.Exec(`INSERT INTO provider_catalogs(provider_id,config_dir,cwd,data,updated_at) VALUES(?,?,?,?,?)`, "custom-acp", "", rootDir, store.JSON(cat), 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK), &meta); err != nil {
		t.Fatal(err)
	}
	custom := findProvider("custom-acp")
	if custom == nil {
		t.Fatalf("expected custom-acp in composer meta")
	}
	for _, policy := range []string{"ask", "auto", "full_access"} {
		val, ok := custom.PolicyPermissions[policy]
		if !ok || val != "" {
			t.Fatalf("cached custom-acp PolicyPermissions[%q] = (%q, %t), want (\"\", true)", policy, val, ok)
		}
		res, ok := custom.PolicyResolutions[policy]
		if !ok || res.Status != string(model.PermissionResolutionRuntimeManaged) || res.Permission != "" {
			t.Fatalf("cached custom-acp PolicyResolutions[%q] = (%+v, %t), want runtime_managed", policy, res, ok)
		}
	}
	if _, ok := custom.PolicyPermissions["read_only"]; ok {
		t.Fatalf("cached mode-less custom-acp must not advertise read_only: %+v", custom.PolicyPermissions)
	}
	if res := custom.PolicyResolutions["read_only"]; res.Status != string(model.PermissionResolutionUnsupported) {
		t.Fatalf("cached mode-less custom-acp read_only resolution = %+v, want unsupported", res)
	}
}
