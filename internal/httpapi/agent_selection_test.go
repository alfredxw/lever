package httpapi_test

import (
	"net/http"
	"net/url"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

func TestAgentProfileSavesFullAccessAfterRuntimeSwitch(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("antigravity")
	path := "/agents/" + agent.ID
	agent.Profile.Permission = "turbo"
	f.request("PUT", path, agent, http.StatusOK, &agent)
	if agent.Profile.Permission != model.AgentPermissionFullAccess {
		t.Fatalf("Antigravity profile stored %q, want a portable full_access policy", agent.Profile.Permission)
	}

	f.request("PUT", path+"/selection", model.Selection{
		Provider: "codex", Model: "gpt-6.2-sol", Effort: "max",
	}, http.StatusOK, &agent)
	if agent.Profile.Permission != "full_access" {
		t.Errorf("switched profile permission = %q, want full_access", agent.Profile.Permission)
	}

	// Older builds saved the new runtime while retaining the previous native ID.
	if _, err := f.a.Store.DB.Exec("UPDATE agents SET data=json_set(data,'$.profile.permission','turbo') WHERE id=?", agent.ID); err != nil {
		t.Fatal(err)
	}
	agent.Profile.Permission = "turbo"
	agent.Profile.Instructions = "Updated instructions"
	f.request("PUT", path, agent, http.StatusOK, &agent)
	if agent.Profile.Permission != "full_access" {
		t.Fatalf("saved profile permission = %q, want full_access", agent.Profile.Permission)
	}
	run := f.wait(f.send(f.chat(agent).ID, "main", "", "[wire] check full access").ID, "completed")
	if run.Selection.Provider != "codex" || run.Selection.Permission != "full_access" {
		t.Fatalf("new chat selection = %+v", run.Selection)
	}
}

func TestAgentSelectionPersistenceGlobalInheritanceAndPermissionPolicies(t *testing.T) {
	f := newFixture(t)

	// 1. Creating an Agent without provider/model/permission auto-picks an available runtime and leaves permission empty (inherit global).
	var first model.Agent
	f.request("POST", "/agents", model.Agent{
		Name: "Auto Default Agent",
		Profile: model.Profile{
			Scope:       model.Scope{Roots: []model.Root{{ID: "root", Path: f.root}}, PrimaryRootID: "root"},
			Skills:      []string{},
			Delegations: []model.DelegationRule{},
		},
	}, http.StatusOK, &first)
	if first.Profile.Provider == "" || first.Profile.Permission != "" {
		t.Fatalf("unexpected auto-initialized agent profile: %+v", first.Profile)
	}

	// 2. Updating the Agent's selection via PUT /agents/{id}/selection persists provider/model/effort/fast and updates global lastSelection without touching permission.
	first.Profile.Permission = "read_only"
	f.request("PUT", "/agents/"+first.ID, first, http.StatusOK, &first)

	var updated model.Agent
	f.request("PUT", "/agents/"+first.ID+"/selection", model.Selection{
		Provider:   "claude",
		Model:      "claude-opus-4-6",
		Effort:     "high",
		Fast:       true,
		Permission: "full_access", // Ignored by selection endpoint.
	}, http.StatusOK, &updated)
	if updated.Profile.Provider != "claude" || updated.Profile.Model != "claude-opus-4-6" ||
		updated.Profile.Effort != "high" || !updated.Profile.Fast || updated.Profile.Permission != "read_only" {
		t.Fatalf("selection update mismatch: %+v", updated.Profile)
	}

	var ov model.Overview
	f.request("GET", "/overview", nil, http.StatusOK, &ov)
	if ov.LastSelection == nil || ov.LastSelection.Provider != "claude" ||
		ov.LastSelection.Model != "claude-opus-4-6" || ov.LastSelection.Effort != "high" || !ov.LastSelection.Fast {
		t.Fatalf("overview lastSelection mismatch: %+v", ov.LastSelection)
	}

	// 3. A newly created Agent without provider/model inherits global lastSelection and empty permission.
	var second model.Agent
	f.request("POST", "/agents", model.Agent{
		Name: "Inherited Agent",
		Profile: model.Profile{
			Scope:       model.Scope{Roots: []model.Root{{ID: "root", Path: f.root}}, PrimaryRootID: "root"},
			Skills:      []string{},
			Delegations: []model.DelegationRule{},
		},
	}, http.StatusOK, &second)
	if second.Profile.Provider != "claude" || second.Profile.Model != "claude-opus-4-6" ||
		second.Profile.Effort != "high" || !second.Profile.Fast || second.Profile.Permission != "" {
		t.Fatalf("new agent did not inherit global lastSelection: %+v", second.Profile)
	}

	// 4. Issue dispatch without explicit selection uses the Agent's persisted latest selection + cross-provider permission policy (read_only -> plan on Claude).
	var item model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Check latest model"}, http.StatusOK, &item)
	var dispatchRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+item.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(),
		AgentID:   updated.ID,
	}, http.StatusOK, &dispatchRes)
	if dispatchRes.Run == nil {
		t.Fatalf("expected immediate dispatch run, got %+v", dispatchRes)
	}
	dispatched := f.wait(dispatchRes.Run.ID, "completed")
	if dispatched.Selection.Provider != "claude" || dispatched.Selection.Model != "claude-opus-4-6" ||
		dispatched.Selection.Effort != "high" || !dispatched.Selection.Fast || dispatched.Selection.Permission != "plan" {
		t.Fatalf("dispatched run did not use latest selection + mapped read_only permission: %+v", dispatched.Selection)
	}

	// 5. Locked automation stays pinned to its saved selection even after the Agent switches models later.
	locked := f.createAutomation(model.AutomationInput{
		Name:   "Locked plan",
		Prompt: "Audit daily",
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{IntervalMinutes: 60},
		},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: second.ID},
		Selection: &model.Selection{
			Provider:   "claude",
			Model:      "claude-opus-4-6",
			Effort:     "high",
			Fast:       true,
			Permission: "auto",
		},
	})
	var ultraSecond model.Agent
	f.request("PUT", "/agents/"+second.ID+"/selection", model.Selection{
		Provider: "codex",
		Model:    "gpt-6.2-sol",
		Effort:   "high",
		Speed:    model.SpeedUltrafast,
	}, http.StatusOK, &ultraSecond)
	if ultraSecond.Profile.Speed != model.SpeedUltrafast || ultraSecond.Profile.Fast {
		t.Fatalf("agent selection did not persist ultrafast speed: %+v", ultraSecond.Profile)
	}
	var resetSecond model.Agent
	f.request("PUT", "/agents/"+second.ID+"/selection", model.Selection{
		Provider: "codex",
		Model:    "gpt-5.4",
		Effort:   "low",
	}, http.StatusOK, &resetSecond)
	if resetSecond.Profile.Speed != model.SpeedStandard || resetSecond.Profile.Fast {
		t.Fatalf("agent selection did not reset speed to standard: %+v", resetSecond.Profile)
	}
	second = resetSecond
	f.request("POST", "/tasks/automations/"+locked.ID+"/run", map[string]string{"commandId": app.ID()}, http.StatusOK, nil)
	autoRun := f.wait(f.waitAutomationRuns(locked.ID, 1)[0].Execution.RunID, "completed")
	if autoRun.Selection.Provider != "claude" || autoRun.Selection.Model != "claude-opus-4-6" ||
		autoRun.Selection.Effort != "high" || !autoRun.Selection.Fast || autoRun.Selection.Permission != "auto" {
		t.Fatalf("locked automation drifted after agent selection change: %+v", autoRun.Selection)
	}

	// 6. Cross-provider permission policy resolution works across codex, claude, and pi.
	for _, tc := range []struct {
		policy   model.AgentPermissionPolicy
		provider string
		want     string
	}{
		{"read_only", "codex", "read_only"},
		{"read_only", "claude", "plan"},
		{"read_only", "pi", "ask"},
		{"ask", "codex", "ask"},
		{"ask", "claude", "ask"},
		{"ask", "pi", "ask"},
		{"auto", "codex", "auto_review"},
		{"auto", "claude", "auto"},
		{"auto", "pi", "accept_edits"},
		{"full_access", "codex", "full_access"},
		{"full_access", "claude", "full_access"},
		{"full_access", "pi", "full_access"},
	} {
		second.Profile.Permission = tc.policy
		f.request("PUT", "/agents/"+second.ID, second, http.StatusOK, &second)
		modelID := "m"
		if tc.provider == "pi" {
			modelID = ""
		}
		f.request("PUT", "/agents/"+second.ID+"/selection", model.Selection{Provider: tc.provider, Model: modelID}, http.StatusOK, &second)
		run := f.wait(f.send(f.chat(second).ID, "main", "", "check "+string(tc.policy)+" on "+tc.provider).ID, "completed")
		if run.Selection.Permission != tc.want {
			t.Fatalf("policy %q on %s resolved to %q, want %q", tc.policy, tc.provider, run.Selection.Permission, tc.want)
		}
	}
}

func TestLegacyAgentPermissionMigrationPreservesSessionModes(t *testing.T) {
	f := newFixture(t)
	config := f.acpProvider("permission-migration")
	custom := f.acpAgent(config)
	catalog := model.Catalog{Provider: config.ID, Permissions: []model.PermissionInfo{{ID: "mode-42", Name: "Auto"}}}
	_, err := f.a.Store.DB.Exec("INSERT INTO provider_catalogs(provider_id,config_dir,cwd,data) VALUES(?,?,?,?)", config.ID, provider.ConfigurationDirectory(config), workspace.CWD(custom.Profile.Scope), store.JSON(catalog))
	if err != nil {
		t.Fatal(err)
	}
	claude := f.agent("claude")
	var original model.Run
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: f.chat(claude).ID, Operation: "main", Text: "[wire] original",
		Selection: &model.Selection{Provider: "claude", Permission: "accept_edits"}}, 200, &original)
	f.wait(original.ID, "completed")

	cases := []struct {
		agent model.Agent
		old   string
		want  model.AgentPermissionPolicy
	}{
		{f.agent("codex"), "turbo", model.AgentPermissionFullAccess},
		{claude, "accept_edits", model.AgentPermissionAuto},
		{custom, "mode-42", model.AgentPermissionAuto},
		{f.acpAgent(config), "unidentified", model.AgentPermissionAsk},
		{f.agent("codex"), "read_only", model.AgentPermissionReadOnly},
	}
	for _, tc := range cases {
		if _, err := f.a.Store.DB.Exec("UPDATE agents SET data=json_set(data,'$.profile.permission',?) WHERE id=?", tc.old, tc.agent.ID); err != nil {
			t.Fatal(err)
		}
	}
	restartProviderFixture(t, f)
	for _, tc := range cases {
		agent, err := store.Get[model.Agent](t.Context(), f.a.Store.DB, "SELECT data FROM agents WHERE id=?", tc.agent.ID)
		if err != nil || agent.Profile.Permission != tc.want {
			t.Fatalf("legacy %q -> %q, want %q (err %v)", tc.old, agent.Profile.Permission, tc.want, err)
		}
	}
	session, err := store.Get[model.Session](t.Context(), f.a.Store.DB, "SELECT data FROM sessions WHERE id=?", original.SessionID)
	if err != nil || session.Selection.Permission != "accept_edits" {
		t.Fatalf("legacy session changed: %+v, %v", session.Selection, err)
	}
	if run := f.wait(original.ID, "completed"); run.Selection.Permission != "accept_edits" {
		t.Fatalf("legacy run changed: %+v", run.Selection)
	}
}

func TestACPAgentPolicyDiscoversNativeModeOnFirstUse(t *testing.T) {
	f := newFixture(t)
	config := f.acpProvider("policy", "--named-permissions")
	agent := f.acpAgent(config)
	agent.Profile.Permission = model.AgentPermissionAuto
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	var cached int
	if err := f.a.Store.DB.QueryRow("SELECT count(*) FROM provider_catalogs WHERE provider_id=?", config.ID).Scan(&cached); err != nil || cached != 0 {
		t.Fatalf("saving Profile probed the provider: %d, %v", cached, err)
	}

	chat := f.chat(agent)
	run := f.wait(f.send(chat.ID, "main", "", "first use").ID, "completed")
	if run.Selection.Permission != "build-mode" || run.Selection.PendingPermission != (model.PendingPermission{}) || acpReceipt(t, run)["mode"] != "build-mode" {
		t.Fatalf("native mode was not applied and saved: %+v", run.Selection)
	}
	var catalog model.Catalog
	f.request("GET", "/providers/"+config.ID+"/models?cwd="+url.QueryEscape(f.root), nil, 200, &catalog)
	if catalog.PolicyPermissions["auto"] != "build-mode" || catalog.PolicyPermissions["ask"] != "review-mode" {
		t.Fatal("preview and actual ACP permissions differ", catalog.PolicyPermissions)
	}
	if res := catalog.PolicyResolutions["full_access"]; res.Permission != "build-mode" || res.Status != model.PermissionResolutionSteppedDown {
		t.Fatalf("expected full_access to step down to build-mode, got %+v", res)
	}
	agent.Profile.Permission = model.AgentPermissionFullAccess
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	// Existing session keeps its approved mode; a fresh session safely steps down
	// from full_access to the highest available mode (Auto / build-mode).
	if next := f.wait(f.send(chat.ID, "main", "", "continue").ID, "completed"); next.Selection.Permission != "build-mode" {
		t.Fatal(next.Selection)
	}
	input := model.SendInput{CommandID: app.ID(), AgentID: agent.ID, Operation: "topic", Text: "step down full_access"}
	f.request("POST", "/messages", input, 200, &run)
	if result := acpReceipt(t, f.wait(run.ID, "completed")); result["mode"] != "build-mode" {
		t.Fatalf("expected stepped-down mode build-mode, got %+v", result)
	}
	// Explicit native permission override still takes precedence.
	input = model.SendInput{CommandID: app.ID(), AgentID: agent.ID, Operation: "topic", Text: "explicit review", Selection: &model.Selection{Provider: config.ID, Permission: "review-mode"}}
	f.request("POST", "/messages", input, 200, &run)
	if result := acpReceipt(t, f.wait(run.ID, "completed")); result["mode"] != "review-mode" {
		t.Fatal(result)
	}

	// Never escalate: a runtime exposing only Full Access rejects an Ask policy
	// until the user selects the native permission explicitly.
	yoloOnly := f.acpProvider("yolo-only", "--full-access-only")
	restricted := f.acpAgent(yoloOnly)
	restricted.Profile.Permission = model.AgentPermissionAsk
	f.request("PUT", "/agents/"+restricted.ID, restricted, 200, &restricted)
	var yoloCat model.Catalog
	f.request("GET", "/providers/"+yoloOnly.ID+"/models?cwd="+url.QueryEscape(f.root), nil, 200, &yoloCat)
	if res := yoloCat.PolicyResolutions["ask"]; res.Status != model.PermissionResolutionUnsupported {
		t.Fatalf("expected ask on yolo-only runtime to be unsupported, got %+v", res)
	}
	escalate := model.SendInput{CommandID: app.ID(), AgentID: restricted.ID, Operation: "main", Text: "must not escalate"}
	f.request("POST", "/messages", escalate, 400, nil)
	escalate.Selection = &model.Selection{Provider: yoloOnly.ID, Permission: "full-mode"}
	f.request("POST", "/messages", escalate, 200, &run)
	if result := acpReceipt(t, f.wait(run.ID, "completed")); result["mode"] != "full-mode" {
		t.Fatal(result)
	}
}

func TestACPAgentPolicyWithoutAdvertisedModes(t *testing.T) {
	f := newFixture(t)
	config := f.acpProvider("no-modes", "--no-permissions")
	agent := f.acpAgent(config)
	agent.Profile.Permission = model.AgentPermissionFullAccess
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)

	// Cold first-use discovery accepts full_access on a runtime with no selectable permission modes.
	chat := f.chat(agent)
	run := f.wait(f.send(chat.ID, "main", "", "first use").ID, "completed")
	if run.Selection.Permission != "" || run.Selection.PendingPermission != (model.PendingPermission{}) {
		t.Fatalf("unexpected selection after cold discovery: %+v", run.Selection)
	}

	var catalog model.Catalog
	f.request("GET", "/providers/"+config.ID+"/models?cwd="+url.QueryEscape(f.root), nil, 200, &catalog)
	if len(catalog.Permissions) != 0 {
		t.Fatalf("expected no advertised permissions, got %+v", catalog.Permissions)
	}
	for _, policy := range []string{"ask", "auto", "full_access"} {
		val, ok := catalog.PolicyPermissions[policy]
		if !ok || val != "" {
			t.Fatalf("PolicyPermissions[%q] = (%q, %t), want (\"\", true)", policy, val, ok)
		}
	}
	if _, ok := catalog.PolicyPermissions["read_only"]; ok {
		t.Fatalf("read_only must not be supported on a mode-less ACP runtime: %+v", catalog.PolicyPermissions)
	}

	// Fresh topics with auto and ask succeed; legacy read_only remains rejected.
	for _, policy := range []model.AgentPermissionPolicy{model.AgentPermissionAuto, model.AgentPermissionAsk} {
		agent.Profile.Permission = policy
		f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
		var next model.Run
		f.request("POST", "/messages", model.SendInput{
			CommandID: app.ID(), AgentID: agent.ID, Operation: "topic", Text: "policy " + string(policy),
		}, 200, &next)
		done := f.wait(next.ID, "completed")
		if done.Selection.Permission != "" {
			t.Fatalf("policy %q produced unexpected native permission %q", policy, done.Selection.Permission)
		}
	}

	agent.Profile.Permission = model.AgentPermissionReadOnly
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), AgentID: agent.ID, Operation: "topic", Text: "must reject read_only",
	}, 400, nil)
}
