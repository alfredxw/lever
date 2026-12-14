package app

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
)

func seedTestAgent(t *testing.T, db *store.Store, id, name, providerID, dir string) model.Agent {
	t.Helper()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	agent := model.Agent{
		ID:   id,
		Name: name,
		Profile: model.Profile{
			Provider: providerID,
			Scope: model.Scope{
				PrimaryRootID: "root-1",
				Roots:         []model.Root{{ID: "root-1", Path: dir}},
			},
			Skills:      []string{},
			Delegations: []model.DelegationRule{},
		},
		CreatedAt: now(),
		UpdatedAt: now(),
	}
	if _, err := db.DB.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestParseTaskTriageReport(t *testing.T) {
	expected := []string{"t1", "t2", "t3", "t4"}
	validAgents := map[string]bool{"ag-core": true, "ag-web": true}

	t.Run("parses lever-triage block, strips hallucinations, repairs invalid agent, tracks unclassified", func(t *testing.T) {
		md := strings.Join([]string{
			"### Summary",
			"- t1 is safe",
			"```lever-triage",
			`{"version":1,"items":[{"taskId":"t1","action":"enqueue","reason":"Small single-file fix","recommendedAgentId":"ag-web"},{"taskId":"t2","action":"review","reason":"Touches auth","recommendedAgentId":"missing-agent","verifyHint":"Check token expiry"},{"taskId":"t3","action":"clarify","reason":"Unclear spec","questions":["Allow auto queue?"]},{"taskId":"hallucinated","action":"defer","reason":"nope"}]}`,
			"```",
		}, "\n")
		got := ParseTaskTriageReport(md, expected, validAgents, "ag-core")
		if got.Fallback {
			t.Fatalf("expected structured parse, got fallback")
		}
		if len(got.Items) != 3 {
			t.Fatalf("expected 3 items, got %d: %+v", len(got.Items), got.Items)
		}
		if got.Items[0].RecommendedAgentID != "ag-web" || got.Items[0].Action != model.TaskTriageActionEnqueue {
			t.Fatalf("unexpected item 0: %+v", got.Items[0])
		}
		if got.Items[1].RecommendedAgentID != "ag-core" || got.Items[1].VerifyHint != "Check token expiry" {
			t.Fatalf("expected invalid agent fallback to ag-core, got %+v", got.Items[1])
		}
		if len(got.Items[2].Questions) != 1 || got.Items[2].Questions[0] != "Allow auto queue?" {
			t.Fatalf("unexpected questions: %+v", got.Items[2])
		}
		if len(got.UnclassifiedIDs) != 1 || got.UnclassifiedIDs[0] != "t4" {
			t.Fatalf("expected t4 unclassified, got %+v", got.UnclassifiedIDs)
		}
	})

	t.Run("prefers last valid lever-triage block and supports 4-backtick fences", func(t *testing.T) {
		md := "```lever-triage\n{broken json\n```\n````lever-triage\n{\"version\":1,\"items\":[{\"taskId\":\"t1\",\"action\":\"defer\",\"reason\":\"See ```code``` in repo\",\"duplicateOf\":\"#10\"}]}\n````"
		got := ParseTaskTriageReport(md, []string{"t1"}, validAgents, "ag-core")
		if got.Fallback || len(got.Items) != 1 || got.Items[0].DuplicateOf != "#10" {
			t.Fatalf("unexpected parse: %+v", got)
		}
	})

	t.Run("falls back to generic json block when lever-triage fence missing", func(t *testing.T) {
		md := "Summary text\n```json\n{\"version\":1,\"items\":[{\"taskId\":\"t2\",\"action\":\"enqueue\",\"reason\":\"ok\"}]}\n```"
		got := ParseTaskTriageReport(md, []string{"t2"}, validAgents, "ag-core")
		if got.Fallback || len(got.Items) != 1 || got.Items[0].TaskID != "t2" {
			t.Fatalf("unexpected json fallback parse: %+v", got)
		}
	})

	t.Run("falls back gracefully on truncated JSON or pure markdown", func(t *testing.T) {
		for _, md := range []string{
			"",
			"Just plain markdown report without any code blocks.",
			"```lever-triage\n{\"version\":1,\"items\":[{\"taskId\":\"t1\",\"action\":\"enq",
			"```lever-triage\n{\"version\":1,\"items\":[{\"taskId\":\"unknown\",\"action\":\"enqueue\",\"reason\":\"x\"}]}\n```",
		} {
			got := ParseTaskTriageReport(md, expected, validAgents, "ag-core")
			if !got.Fallback || len(got.Items) != 0 {
				t.Fatalf("expected fallback for %q, got %+v", md, got)
			}
		}
	})
}

func TestResolveTriagePermissionAndIsReadOnlyRun(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{Store: db}
	ctx := t.Context()
	scope := model.Scope{PrimaryRootID: "r", Roots: []model.Root{{ID: "r", Path: t.TempDir()}}}

	cases := []struct {
		name     string
		provider model.Provider
		wantTier model.TaskTriagePermissionTier
		wantPerm string
	}{
		{"codex", model.Provider{ID: "codex", Type: "codex"}, model.TaskTriagePermSandboxReadOnly, "read_only"},
		{"claude", model.Provider{ID: "claude", Type: "claude"}, model.TaskTriagePermPlanReadOnly, "plan"},
		{"pi", model.Provider{ID: "pi", Type: "pi"}, model.TaskTriagePermAskFallback, "ask"},
		{"antigravity cli", model.Provider{ID: "antigravity", Type: "antigravity", Command: "agy"}, model.TaskTriagePermAskFallback, "request-review"},
		{"uncached acp", model.Provider{ID: "dsh", Type: "acp", Command: "dsh"}, model.TaskTriagePermUnverified, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tier, perm := resolveTriagePermission(ctx, db.ReadDB(), tc.provider, scope)
			if tier != tc.wantTier || perm != tc.wantPerm {
				t.Fatalf("got (%s, %q), want (%s, %q)", tier, perm, tc.wantTier, tc.wantPerm)
			}
		})
	}

	// Claude plan mode must count as read-only even without DisableWriteTools.
	if !a.isReadOnlyRun(ctx, model.Provider{ID: "claude", Type: "claude"}, scope, model.Run{
		Selection: model.Selection{Provider: "claude", Permission: "plan"},
	}) {
		t.Fatal("expected Claude plan run to be treated as read-only")
	}
	// Pi ask mode is writable unless DisableWriteTools is explicitly set.
	if a.isReadOnlyRun(ctx, model.Provider{ID: "pi", Type: "pi"}, scope, model.Run{
		Selection: model.Selection{Provider: "pi", Permission: "ask"},
	}) {
		t.Fatal("expected normal Pi ask run not to be treated as read-only")
	}
	if !a.isReadOnlyRun(ctx, model.Provider{ID: "pi", Type: "pi"}, scope, model.Run{
		DisableWriteTools: true,
		Selection:         model.Selection{Provider: "pi", Permission: "ask"},
	}) {
		t.Fatal("expected Pi run with DisableWriteTools to be read-only")
	}
	// DisableWriteTools must also disable delegations.
	ex := &execution{
		delegationPolicy: model.DelegationPolicyAll,
		run:              model.Run{DisableWriteTools: true},
	}
	if ex.canDelegateLocked() {
		t.Fatal("expected DisableWriteTools to block delegation")
	}
}

func TestBatchEnqueueTasksPerItemAgentsIsolationAndUndo(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{Store: db, taskQueueWake: make(chan struct{}, 1)}
	ctx := t.Context()
	if err := a.initPlugins(ctx); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	seedTestAgent(t, db, "ag-core", "Core", "codex", dir)
	seedTestAgent(t, db, "ag-web", "Web", "claude", dir)

	// Create two unconfirmed agent-proposed issues and one archived issue.
	w1, err := a.CreateAgentIssue(ctx, "ag-core", nil, model.WorkItemInput{Title: "Item 1", RequestKey: "k1", Status: model.IssueStatusTriage})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := a.CreateAgentIssue(ctx, "ag-core", nil, model.WorkItemInput{Title: "Item 2", RequestKey: "k2", Status: model.IssueStatusTriage})
	if err != nil {
		t.Fatal(err)
	}
	wClosed, err := a.CreateAgentIssue(ctx, "ag-core", nil, model.WorkItemInput{Title: "Closed", RequestKey: "k3", Status: model.IssueStatusTriage})
	if err != nil {
		t.Fatal(err)
	}
	arTrue := true
	if _, err := a.UpdateIssue(ctx, wClosed.ID, model.IssueUpdate{Archived: &arTrue}); err != nil {
		t.Fatal(err)
	}

	res, err := a.BatchEnqueueTasks(ctx, model.TaskQueueBatchInput{
		Items: []model.TaskQueueInput{
			{Record: model.TaskRecordWorkItem, TaskDispatch: model.TaskDispatch{TaskID: w1.ID, CommandID: "cmd-1", AgentID: "ag-core"}},
			{Record: model.TaskRecordWorkItem, TaskDispatch: model.TaskDispatch{TaskID: w2.ID, CommandID: "cmd-2", AgentID: "ag-web"}},
			{Record: model.TaskRecordWorkItem, TaskDispatch: model.TaskDispatch{TaskID: wClosed.ID, CommandID: "cmd-3", AgentID: "ag-core"}},
			// Duplicate taskId should be deduped silently.
			{Record: model.TaskRecordWorkItem, TaskDispatch: model.TaskDispatch{TaskID: w1.ID, CommandID: "cmd-dup", AgentID: "ag-web"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Enqueued != 2 || res.Skipped != 1 || len(res.Results) != 3 {
		t.Fatalf("unexpected batch enqueue result: %+v", res)
	}
	if res.Results[0].QueueID != "cmd-1" || res.Results[1].QueueID != "cmd-2" || res.Results[2].Outcome != "skipped" {
		t.Fatalf("unexpected per-item results: %+v", res.Results)
	}

	// Verify distinct agents assigned and both auto-accepted.
	list, err := a.Issues(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]model.Issue{}
	for _, iss := range list {
		byID[iss.ID] = iss
	}
	if byID[w1.ID].Queue == nil || byID[w1.ID].Queue.AgentID != "ag-core" || byID[w1.ID].Status == model.IssueStatusTriage {
		t.Fatalf("unexpected w1 issue: %+v", byID[w1.ID])
	}
	if byID[w2.ID].Queue == nil || byID[w2.ID].Queue.AgentID != "ag-web" || byID[w2.ID].Status == model.IssueStatusTriage {
		t.Fatalf("unexpected w2 issue: %+v", byID[w2.ID])
	}

	// Undo: withdraw then unaccept returns unconfirmed items cleanly.
	wd, err := a.BatchUpdateIssues(ctx, model.IssueBatchUpdate{
		Action: "withdraw",
		IDs:    []string{w1.ID, w2.ID},
	})
	if err != nil || wd.Updated != 2 {
		t.Fatalf("withdraw failed: %+v, %v", wd, err)
	}
	ua, err := a.BatchUpdateIssues(ctx, model.IssueBatchUpdate{
		Action: "unaccept",
		IDs:    []string{w1.ID, w2.ID},
	})
	if err != nil || ua.Updated != 2 {
		t.Fatalf("unaccept failed: %+v, %v", ua, err)
	}
	list, _ = a.Issues(ctx)
	for _, iss := range list {
		if (iss.ID == w1.ID || iss.ID == w2.ID) && (iss.Status != model.IssueStatusTriage || iss.Queue != nil) {
			t.Fatalf("expected undone item returned to triage, got %+v", iss)
		}
	}
}

func TestStartTaskTriageUnverifiedGateAndSnapshotLifecycle(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{Store: db}
	ctx := t.Context()
	if err := a.initPlugins(ctx); err != nil {
		t.Fatal(err)
	}
	// Seed an uncached custom ACP provider so permission tier is unverified.
	acpProv := model.Provider{ID: "custom-acp", PluginID: "lever.acp", ContributionID: "acp", Type: "acp", Name: "Custom ACP", Command: "custom-acp", Enabled: true}
	if _, err := db.DB.Exec("INSERT INTO providers(id,data) VALUES(?,?)", acpProv.ID, store.JSON(acpProv)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	seedTestAgent(t, db, "ag-acp", "ACP Agent", "custom-acp", dir)
	seedTestAgent(t, db, "ag-codex", "Codex Agent", "codex", dir)

	w1, err := a.CreateIssue(ctx, model.IssueCreate{Title: "Fix button focus ring", Body: "Check Button component"})
	if err != nil {
		t.Fatal(err)
	}

	// Unverified ACP must require ConfirmUnverified=true.
	_, err = a.StartTaskTriage(ctx, model.TaskTriageInput{
		CommandID: "tri-1",
		AgentID:   "ag-acp",
		Tasks:     []model.TaskTriageTarget{{ID: w1.ID, TaskLocation: model.TaskLocation{Record: model.TaskRecordWorkItem}}},
	})
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("expected unverified read-only confirmation error, got %v", err)
	}

	// Batch > 30 rejected.
	tooMany := make([]model.TaskTriageTarget, maxTaskTriageBatch+1)
	for i := range tooMany {
		tooMany[i] = model.TaskTriageTarget{ID: w1.ID, TaskLocation: model.TaskLocation{Record: model.TaskRecordWorkItem}}
	}
	if _, err := a.StartTaskTriage(ctx, model.TaskTriageInput{CommandID: "tri-big", AgentID: "ag-codex", Tasks: tooMany}); err == nil {
		t.Fatal("expected error for batch larger than maxTaskTriageBatch")
	}

	// Hydrate completed snapshot stored in settings KV without touching WorkItem schema.
	run := model.Run{
		ID:                "run-tri-1",
		ChatID:            "chat-tri-1",
		SessionID:         "sess-tri-1",
		AgentID:           "ag-codex",
		DisableWriteTools: true,
		Status:            "completed",
		Selection:         model.Selection{Provider: "codex", Permission: "read_only"},
		CreatedAt:         now(),
		Items: []model.Item{
			{ID: "step-1", Kind: "tool", Title: "read button.tsx", Status: "completed"},
			{ID: "txt-1", Kind: "text", Status: "completed", Text: "Summary\n```lever-triage\n" + mustJSON(map[string]any{
				"version": 1,
				"items":   []map[string]any{{"taskId": w1.ID, "action": "enqueue", "reason": "One-line CSS fix", "recommendedAgentId": "ag-codex"}},
			}) + "\n```"},
		},
	}
	chat := model.Chat{ID: "chat-tri-1", AgentID: "ag-codex", Title: taskTriageChatTitle, Source: "triage", CreatedAt: now(), UpdatedAt: now()}
	sess := model.Session{ID: "sess-tri-1", ChatID: "chat-tri-1", AgentID: "ag-codex", Kind: "topic", Title: "AI Triage · 1 task", CreatedAt: now()}
	meta := storedTriageSnapshot{
		RunID:               run.ID,
		ChatID:              chat.ID,
		SessionID:           sess.ID,
		AgentID:             "ag-codex",
		ScopeLabel:          "todo",
		TaskIDs:             []string{w1.ID},
		TotalCandidates:     5,
		PermissionTier:      model.TaskTriagePermSandboxReadOnly,
		EffectivePermission: "read_only",
		CreatedAt:           run.CreatedAt,
		CreatedAtMs:         1<<62 - 1, // never expires
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, chat.ID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,sequence,status,data) VALUES(?,?,?,?,?,?,1,?,?)",
			run.ID, sess.ID, chat.ID, run.AgentID, "cmd-tri", "h", run.Status, store.JSON(run)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO settings(key,value) VALUES(?,?)", taskTriageSnapshotKey, store.JSON(meta))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	snap, err := a.LatestTaskTriage(ctx)
	if err != nil || snap == nil {
		t.Fatalf("expected snapshot, got %+v, %v", snap, err)
	}
	if snap.Fallback || len(snap.Items) != 1 || snap.Items[0].TaskID != w1.ID || len(snap.Steps) != 1 {
		t.Fatalf("unexpected hydrated snapshot: %+v", snap)
	}
	// Task must remain unlinked (enqueueable) after triage.
	if err := checkTaskUnlinked(ctx, db.ReadDB(), w1.ID); err != nil {
		t.Fatalf("expected triaged task to remain unlinked, got %v", err)
	}

	// Clearing snapshot deletes KV pointer but leaves underlying chat/session/run intact.
	if err := a.ClearLatestTaskTriage(ctx); err != nil {
		t.Fatal(err)
	}
	cleared, err := a.LatestTaskTriage(ctx)
	if err != nil || cleared != nil {
		t.Fatalf("expected nil after clear, got %+v, %v", cleared, err)
	}
	var runExists int
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE id=?", run.ID).Scan(&runExists); err != nil || runExists != 1 {
		t.Fatalf("expected underlying triage run preserved, count=%d err=%v", runExists, err)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
