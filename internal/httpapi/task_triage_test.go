package httpapi_test

import (
	"testing"

	"lever/internal/app"
	"lever/internal/model"
)

func TestTaskTriageAndBatchQueueHTTP(t *testing.T) {
	f := newFixture(t)
	codexAgent := f.agent("codex")
	claudeAgent := f.agent("claude")

	// Capabilities reflect honest per-provider read-only tiers.
	var caps []model.TaskTriageAgentCapability
	f.request("GET", "/tasks/triage/capabilities", nil, 200, &caps)
	tierByAgent := map[string]model.TaskTriagePermissionTier{}
	for _, c := range caps {
		tierByAgent[c.AgentID] = c.PermissionTier
	}
	if tierByAgent[codexAgent.ID] != model.TaskTriagePermSandboxReadOnly {
		t.Fatalf("expected codex sandbox_readonly, got %+v", caps)
	}
	if tierByAgent[claudeAgent.ID] != model.TaskTriagePermPlanReadOnly {
		t.Fatalf("expected claude plan_readonly, got %+v", caps)
	}

	var w1, w2, wClosed model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Add retry metric", Body: "Simple counter"}, 200, &w1)
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Refine dark contrast", Body: "Check board column"}, 200, &w2)
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Already closed"}, 200, &wClosed)
	f.boardAction(wClosed.ID, model.TaskLocation{Record: model.TaskRecordWorkItem}, "close", 200)

	// Start AI triage over HTTP: reuses dedicated read-only Topic run.
	cmdID := app.ID()
	var started model.TaskTriageSnapshot
	f.request("POST", "/tasks/triage", model.TaskTriageInput{
		CommandID:       cmdID,
		AgentID:         codexAgent.ID,
		ScopeLabel:      "todo",
		TotalCandidates: 2,
		Language:        "en-US",
		Tasks: []model.TaskTriageTarget{
			{ID: w1.ID, TaskLocation: model.TaskLocation{Record: model.TaskRecordWorkItem}},
			{ID: w2.ID, TaskLocation: model.TaskLocation{Record: model.TaskRecordWorkItem}},
		},
	}, 200, &started)
	if started.RunID == "" || started.PermissionTier != model.TaskTriagePermSandboxReadOnly || started.EffectivePermission != "read_only" {
		t.Fatalf("unexpected started triage snapshot: %+v", started)
	}

	// Idempotent retry returns same runId.
	var replay model.TaskTriageSnapshot
	f.request("POST", "/tasks/triage", model.TaskTriageInput{
		CommandID:       cmdID,
		AgentID:         codexAgent.ID,
		ScopeLabel:      "todo",
		TotalCandidates: 2,
		Language:        "en-US",
		Tasks: []model.TaskTriageTarget{
			{ID: w1.ID, TaskLocation: model.TaskLocation{Record: model.TaskRecordWorkItem}},
			{ID: w2.ID, TaskLocation: model.TaskLocation{Record: model.TaskRecordWorkItem}},
		},
	}, 200, &replay)
	if replay.RunID != started.RunID {
		t.Fatalf("expected idempotent retry run %s, got %s", started.RunID, replay.RunID)
	}

	f.wait(started.RunID, "completed")

	var run model.Run
	f.request("GET", "/runs/"+started.RunID, nil, 200, &run)
	if !run.DisableWriteTools || run.Selection.Permission != "read_only" {
		t.Fatalf("expected read-only locked triage run, got disableWriteTools=%v perm=%s", run.DisableWriteTools, run.Selection.Permission)
	}

	// Fake runtime replies with plain text -> gracefully degrades to Markdown fallback without error.
	var latest model.TaskTriageSnapshot
	f.request("GET", "/tasks/triage/latest", nil, 200, &latest)
	if latest.RunID != started.RunID || latest.Status != "completed" || !latest.Fallback {
		t.Fatalf("expected completed fallback snapshot, got %+v", latest)
	}

	// WorksSnapshot includes the ephemeral triage snapshot for remote/Hub sync.
	var ws model.WorksSnapshot
	f.request("GET", "/tasks/snapshot", nil, 200, &ws)
	if ws.TriageSnapshot == nil || ws.TriageSnapshot.RunID != started.RunID {
		t.Fatalf("expected WorksSnapshot.TriageSnapshot=%s, got %+v", started.RunID, ws.TriageSnapshot)
	}

	// Second triage run reuses the same dedicated source="triage" Chat with a new Topic session.
	var second model.TaskTriageSnapshot
	f.request("POST", "/tasks/triage", model.TaskTriageInput{
		CommandID: app.ID(),
		AgentID:   codexAgent.ID,
		Tasks:     []model.TaskTriageTarget{{ID: w1.ID, TaskLocation: model.TaskLocation{Record: model.TaskRecordWorkItem}}},
	}, 200, &second)
	if second.ChatID != started.ChatID || second.SessionID == started.SessionID {
		t.Fatalf("expected reused triage chat with new topic session; first=%+v second=%+v", started, second)
	}
	f.wait(second.RunID, "completed")

	// Clear snapshot removes KV pointer while keeping the underlying run readable.
	f.request("DELETE", "/tasks/triage/latest", nil, 200, nil)
	var afterClear *model.TaskTriageSnapshot
	f.request("GET", "/tasks/triage/latest", nil, 200, &afterClear)
	if afterClear != nil {
		t.Fatalf("expected nil snapshot after delete, got %+v", afterClear)
	}
	f.request("GET", "/runs/"+started.RunID, nil, 200, &run)

	// Add a third open item so we verify multi-task grouping on codexAgent (2 tasks -> 1 unified Topic)
	// alongside a single task on claudeAgent (1 task -> 1 Topic), while skipping closed items.
	var w3 model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Third codex item", Body: "Extra context"}, 200, &w3)

	// Triaged tasks were NOT linked to the triage topic, so batch-dispatch groups them cleanly by Agent.
	var batch model.IssueBatchDispatchResult
	f.request("POST", "/tasks/issues/batch-dispatch", model.IssueBatchDispatchInput{
		CommandID: app.ID(),
		Items: []model.IssueBatchDispatchItem{
			{TaskID: w1.ID, Record: model.TaskRecordWorkItem, AgentID: codexAgent.ID},
			{TaskID: w3.ID, Record: model.TaskRecordWorkItem, AgentID: codexAgent.ID},
			{TaskID: w2.ID, Record: model.TaskRecordWorkItem, AgentID: claudeAgent.ID},
			{TaskID: wClosed.ID, Record: model.TaskRecordWorkItem, AgentID: codexAgent.ID},
		},
	}, 200, &batch)
	if batch.Dispatched != 3 || batch.Skipped != 1 || len(batch.Groups) != 2 {
		t.Fatalf("unexpected batch dispatch HTTP result: %+v", batch)
	}
	codexGroup := batch.Groups[0]
	claudeGroup := batch.Groups[1]
	if codexGroup.AgentID != codexAgent.ID || len(codexGroup.TaskIDs) != 2 || codexGroup.SessionID == "" {
		t.Fatalf("expected 1 unified Topic group for 2 codex tasks, got %+v", codexGroup)
	}
	if claudeGroup.AgentID != claudeAgent.ID || len(claudeGroup.TaskIDs) != 1 || claudeGroup.SessionID == "" {
		t.Fatalf("expected 1 Topic group for 1 claude task, got %+v", claudeGroup)
	}

	f.wait(codexGroup.RunID, "completed")
	f.wait(claudeGroup.RunID, "completed")

	iss1 := f.taskIssue(w1.ID)
	iss3 := f.taskIssue(w3.ID)
	iss2 := f.taskIssue(w2.ID)
	if iss1.Execution == nil || iss3.Execution == nil || iss1.Execution.SessionID != codexGroup.SessionID || iss3.Execution.SessionID != codexGroup.SessionID {
		t.Fatalf("expected w1 and w3 to share the unified codex Topic session: iss1=%+v iss3=%+v", iss1, iss3)
	}
	if iss1.BoardStatus != model.IssueBoardStatusReview || iss3.BoardStatus != model.IssueBoardStatusReview {
		t.Fatalf("expected both batch tasks to enter review after unified run completed: iss1=%+v iss3=%+v", iss1, iss3)
	}
	if iss2.Execution == nil || iss2.Execution.SessionID != claudeGroup.SessionID {
		t.Fatalf("unexpected w2 execution: %+v", iss2)
	}

	// Returning one task from a unified batch Topic to todo unlinks ONLY that task.
	var returned model.Issue
	f.request("PATCH", "/tasks/issues/"+w1.ID, model.IssueUpdate{Action: "return_to_todo"}, 200, &returned)
	if returned.BoardStatus != model.IssueBoardStatusTodo || returned.Execution != nil {
		t.Fatalf("expected w1 returned cleanly to todo without execution, got %+v", returned)
	}
	if stillBound := f.taskIssue(w3.ID); stillBound.Execution == nil || stillBound.Execution.SessionID != codexGroup.SessionID {
		t.Fatalf("returning w1 should not unlink sibling w3 from unified Topic: %+v", stillBound)
	}
}
