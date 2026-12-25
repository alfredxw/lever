package httpapi_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

func TestSubagentModel(t *testing.T) {
	f := newFixture(t)
	parent := f.agent("codex")
	chat := f.chat(parent)
	_, initial := runMCPTurn(f, chat.ID, "main", "")
	if slices.Contains(initial.Tools, "subagent_start") {
		t.Fatal("unconfigured session exposes subagents")
	}
	no := false
	parent.Profile.AcceptDelegations = &no
	parent.Profile.SubagentModel = &model.ModelTarget{Provider: "claude", Model: "claude-review"}
	f.request("PUT", "/agents/"+parent.ID, parent, 200, &parent)
	call := mcpCall{Name: "subagent_start", Arguments: map[string]any{"task": "inspect parsing", "requestKey": "parse"}}
	run, got := runMCPTurn(f, chat.ID, "main", "", call, call,
		mcpCall{Name: "subagent_start", Arguments: map[string]any{"task": "inspect tests", "requestKey": "tests"}})
	if !slices.Contains(got.Tools, "subagent_start") || slices.Contains(got.Tools, "delegate_start") || len(got.Results) != 3 {
		t.Fatalf("unexpected tools: %+v", got)
	}
	var children [3]model.Delegation
	for i, result := range got.Results {
		if result.Error != "" {
			t.Fatal(result.Error)
		}
		if err := json.Unmarshal(result.Body, &children[i]); err != nil {
			t.Fatal(err)
		}
	}
	if children[0].RunID != children[1].RunID || children[0].SessionID == children[2].SessionID {
		t.Fatalf("incorrect task isolation: %+v", children)
	}
	for _, d := range children {
		child := f.wait(d.RunID, "completed")
		session := f.waitNative(d.SessionID)
		if child.AgentID != parent.ID || child.Selection.Provider != "claude" || child.Selection.Model != "claude-review" || !session.Subagent || session.DelegationDepthAllowsMore() || session.ParentRunID != run.ID || session.PrimaryRootID != parent.Profile.PrimaryRootID {
			t.Fatalf("wrong subagent: %+v %+v", child, session)
		}
	}
	view, err := f.a.Store.ChatDelegations(t.Context(), chat.ID)
	if err != nil || len(view.Outgoing[run.ID]) != 2 || !view.Outgoing[run.ID][0].Subagent || view.Outgoing[run.ID][0].Model != "claude-review" {
		t.Fatalf("projection: %+v %v", view, err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var page model.ChatView
		f.request("GET", "/chats/"+chat.ID, nil, 200, &page)
		count := 0
		for _, r := range page.Runs {
			for _, rec := range r.DelegationReceipts {
				if rec.SubagentModel != "claude-review" || r.Selection.Provider != "codex" || !strings.Contains(r.Input, "Subagent: claude-review") {
					t.Fatalf("receipt: %+v", r)
				}
				count++
			}
		}
		if count == 2 {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("subagent results did not wake parent")
}

func TestSubagentModelUnavailable(t *testing.T) {
	f := newFixture(t)
	a := f.agent("codex")
	a.Profile.SubagentModel = &model.ModelTarget{Provider: "claude"}
	f.request("PUT", "/agents/"+a.ID, a, 400, nil)
	a.Profile.SubagentModel.Model = "removed-model"
	f.request("PUT", "/agents/"+a.ID, a, 200, &a)
	chat := f.chat(a)
	run, got := runMCPTurn(f, chat.ID, "main", "", mcpCall{Name: "subagent_start", Arguments: map[string]any{"task": "check", "requestKey": "check"}})
	if len(got.Results) != 1 || !strings.Contains(got.Results[0].Error, "removed-model") {
		t.Fatalf("missing error: %+v", got)
	}
	view, err := f.a.Store.ChatDelegations(t.Context(), chat.ID)
	if err != nil || len(view.Outgoing[run.ID]) != 0 {
		t.Fatalf("unexpected fallback: %+v %v", view, err)
	}
	a.Profile.SubagentModel = nil
	f.request("PUT", "/agents/"+a.ID, a, 200, &a)
	_, reset := runMCPTurn(f, chat.ID, "main", "")
	if slices.Contains(reset.Tools, "subagent_start") {
		t.Fatal("stale subagent model after reset")
	}
}

func TestSubagentTargetProviders(t *testing.T) {
	for _, kind := range []string{"codex", "pi", "antigravity", "dsh", "acp"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			id := kind
			if kind == "acp" {
				id = f.acpProvider("subagent", "--named-permissions").ID
			}
			catalog, err := f.a.Catalog(t.Context(), id, f.root, false)
			if err != nil || catalog == nil || len(catalog.Models) == 0 {
				t.Fatalf("catalog: %v", err)
			}
			target := catalog.Models[0].ID
			parent := f.agent("codex")
			parent.Profile.SubagentModel = &model.ModelTarget{Provider: id, Model: target}
			parent.Profile.Permission = "auto"
			if kind == "codex" {
				parent.Profile.Permission = "read_only"
			}
			f.request("PUT", "/agents/"+parent.ID, parent, 200, &parent)
			chat := f.chat(parent)
			_, got := runMCPTurn(f, chat.ID, "main", "", mcpCall{Name: "subagent_start", Arguments: map[string]any{"task": "check test files", "requestKey": "test"}})
			if kind == "dsh" {
				// This fixture exposes only opaque, unranked permission modes.
				if len(got.Results) != 1 || !strings.Contains(got.Results[0].Error, "permission") {
					t.Fatalf("expected permission refusal: %+v", got.Results)
				}
				return
			}
			if len(got.Results) != 1 || got.Results[0].Error != "" {
				t.Fatalf("start: %+v", got.Results)
			}
			var d model.Delegation
			if err := json.Unmarshal(got.Results[0].Body, &d); err != nil {
				t.Fatal(err)
			}
			child := f.wait(d.RunID, "completed")
			if child.Selection.Provider != id || child.Selection.Model != target || child.Selection.Permission == "full_access" || kind == "codex" && child.Selection.Permission != "read_only" {
				t.Fatalf("wrong selection: %+v", child.Selection)
			}
		})
	}
}

func TestSubagentParentProviders(t *testing.T) {
	for _, kind := range []string{"claude", "acp", "antigravity"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			id := kind
			if kind == "acp" {
				id = f.acpProvider("caller", "--named-permissions").ID
			}
			parent := f.agent(id)
			parent.Profile.SubagentModel = &model.ModelTarget{Provider: "codex", Model: "gpt-test"}
			f.request("PUT", "/agents/"+parent.ID, parent, 200, &parent)
			chat := f.chat(parent)
			_, got := runMCPTurn(f, chat.ID, "main", "", mcpCall{Name: "subagent_start", Arguments: map[string]any{"task": "check", "requestKey": "check"}})
			if len(got.Results) != 1 || got.Results[0].Error != "" {
				t.Fatalf("start: %+v", got.Results)
			}
			var child model.Delegation
			if err := json.Unmarshal(got.Results[0].Body, &child); err != nil {
				t.Fatal(err)
			}
			if sel := f.wait(child.RunID, "completed").Selection; sel.Provider != "codex" || sel.Model != "gpt-test" || sel.Permission != "ask" {
				t.Fatalf("wrong selection: %+v", sel)
			}
		})
	}
}

func TestSubagentWithNamedCollaborator(t *testing.T) {
	f := newFixture(t)
	main := f.agent("codex")
	main.Profile.SubagentModel = &model.ModelTarget{Provider: "claude", Model: "claude-review"}
	main.Profile.DelegationPolicy = model.DelegationPolicyAll
	main.Profile.Permission = "full_access"
	f.request("PUT", "/agents/"+main.ID, main, 200, &main)
	worker := f.agent("codex")
	worker.Profile.Model = "gpt-review"
	f.request("PUT", "/agents/"+worker.ID, worker, 200, &worker)
	chat := f.chat(main)
	payload, err := json.Marshal([]mcpCall{
		{Name: "subagent_start", Arguments: map[string]any{"requestKey": "sub", "task": "inspect types"}},
		{Name: "delegate_start", Arguments: map[string]any{"agentId": worker.ID, "requestKey": "named", "task": "inspect tests"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var run model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "[chat-context] " + string(payload),
		Selection: &model.Selection{Provider: "codex", Model: "gpt-test", Permission: "read_only"},
	}, 200, &run)
	f.wait(run.ID, "completed")
	view, err := f.a.Store.ChatDelegations(t.Context(), chat.ID)
	if err != nil || len(view.Outgoing[run.ID]) != 2 {
		t.Fatalf("expected both tasks: %+v %v", view, err)
	}
	for _, d := range view.Outgoing[run.ID] {
		child := f.wait(d.RunID, "completed")
		switch child.AgentID {
		case main.ID:
			if !d.Subagent || child.Selection.Model != "claude-review" || child.Selection.Permission != "plan" {
				t.Fatalf("unexpected subagent: %+v", child.Selection)
			}
		case worker.ID:
			if d.Subagent || child.Selection.Model != "gpt-review" || child.Selection.Permission != "read_only" {
				t.Fatalf("unexpected collaborator: %+v", child.Selection)
			}
		default:
			t.Fatalf("unexpected target %s", child.AgentID)
		}
	}
}

func TestSubagentInheritsConversationFullAccessOverride(t *testing.T) {
	for _, tc := range []struct {
		name           string
		parentProvider string
		subProvider    string
		subModel       string
		wantPermission string
	}{
		{
			name:           "same provider codex",
			parentProvider: "codex",
			subProvider:    "codex",
			subModel:       "gpt-mini",
			wantPermission: "full_access",
		},
		{
			name:           "cross provider codex to claude",
			parentProvider: "codex",
			subProvider:    "claude",
			subModel:       "claude-review",
			wantPermission: "full_access",
		},
		{
			name:           "cross provider codex to pi",
			parentProvider: "codex",
			subProvider:    "pi",
			subModel:       "pi-fast",
			wantPermission: "full_access",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			catalog, err := f.a.Catalog(t.Context(), tc.subProvider, f.root, false)
			if err != nil || catalog == nil || len(catalog.Models) == 0 {
				t.Fatalf("catalog for %s: %v", tc.subProvider, err)
			}
			subModel := catalog.Models[0].ID
			parent := f.agent(tc.parentProvider)
			// Agent profile default stays restrictive ("ask"), while the user
			// overrides this conversation to Full Access.
			parent.Profile.Permission = model.AgentPermissionAsk
			parent.Profile.SubagentModel = &model.ModelTarget{Provider: tc.subProvider, Model: subModel}
			f.request("PUT", "/agents/"+parent.ID, parent, 200, &parent)
			chat := f.chat(parent)

			payload, err := json.Marshal([]mcpCall{
				{Name: "subagent_start", Arguments: map[string]any{"requestKey": "perf", "task": "profile hot path"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var run model.Run
			f.request("POST", "/messages", model.SendInput{
				CommandID: app.ID(),
				ChatID:    chat.ID,
				Operation: "main",
				Text:      "[chat-context] " + string(payload),
				Selection: &model.Selection{Provider: tc.parentProvider, Model: "gpt-test", Permission: "full_access"},
			}, 200, &run)
			f.wait(run.ID, "completed")

			view, err := f.a.Store.ChatDelegations(t.Context(), chat.ID)
			if err != nil || len(view.Outgoing[run.ID]) != 1 {
				t.Fatalf("expected 1 managed subagent, got %+v (err=%v)", view, err)
			}
			child := f.wait(view.Outgoing[run.ID][0].RunID, "completed")
			if child.Selection.Provider != tc.subProvider || child.Selection.Model != subModel || child.Selection.Permission != tc.wantPermission {
				t.Fatalf("subagent selection = %+v, want provider=%s model=%s permission=%s",
					child.Selection, tc.subProvider, subModel, tc.wantPermission)
			}
		})
	}
}
