package httpapi_test

import (
	"database/sql"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/store"
)

func TestAutomationNotificationReceiptsFollowTheirSource(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	topic := f.send(chat.ID, "topic", "", "Start watch")
	f.wait(topic.ID, "completed")
	plan := f.createAutomation(model.AutomationInput{
		Name: "Watch", Prompt: "Inspect alerts", NotifyPolicy: "actionable",
		Trigger:      model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{IntervalMinutes: 30, AfterFinish: true}},
		Destination:  model.AutomationDestination{Mode: "session", ChatID: chat.ID, SessionID: topic.SessionID},
		SessionBound: true, WorkItem: new(false),
	})
	path := "/tasks/automations/" + plan.ID
	fire := func(count int) model.Run {
		t.Helper()
		f.request("POST", path+"/run", map[string]string{"commandId": app.ID()}, 200, nil)
		return f.wait(f.waitAutomationRuns(plan.ID, count)[0].Execution.RunID, "completed")
	}
	// Seed only the provider's output. Exercise the actual action API, including
	// the receipt transaction, idempotency and the queued follow-up.
	notify := func(run model.Run, ids ...string) {
		t.Helper()
		run.CustomNotified, run.Quiet = true, false
		for _, id := range ids {
			run.Notifications = append(run.Notifications, model.ScriptNotification{
				ID: id, Title: id, Severity: "info", CreatedAt: run.CreatedAt,
				Actions: []model.NotificationAction{{ID: "send", Label: "Send", Style: "primary"}},
			})
		}
		if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error {
			return store.SaveRunSnapshot(tx, &run)
		}); err != nil {
			t.Fatal(err)
		}
	}
	act := func(run model.Run, ids ...string) model.Run {
		t.Helper()
		input := model.NotificationActInput{CommandID: app.ID()}
		for _, id := range ids {
			input.Items = append(input.Items, model.NotificationActItem{NoticeID: id, ActionID: "send"})
		}
		var result, replay model.NotificationActResult
		endpoint := "/runs/" + run.ID + "/notifications/act"
		f.request("POST", endpoint, input, 200, &result)
		f.request("POST", endpoint, input, 200, &replay)
		if replay.Run.ID != result.Run.ID {
			t.Fatal("duplicate action created a new run")
		}
		return f.wait(result.Run.ID, "completed")
	}
	feed := func() []model.AutomationRun {
		t.Helper()
		var rows []model.AutomationRun
		f.request("GET", "/tasks/automation-runs", nil, 200, &rows)
		if len(rows) != 2 {
			t.Fatalf("expected two fires, got %d", len(rows))
		}
		return rows
	}
	first := fire(1)
	notify(first, "one", "two")
	second := fire(2)
	notify(second, "three")
	partial := act(first, "one")
	rows := feed()
	if rows[1].PendingNotificationRunID != first.ID || rows[1].NotificationState != "active" || rows[1].LatestRunID != partial.ID || rows[1].ReplyCount != 1 {
		t.Fatalf("partial action lost its source: %+v", rows[1])
	}
	if rows[0].PendingNotificationRunID != second.ID || rows[0].LatestRunID != second.ID || rows[0].ReplyCount != 0 {
		t.Fatalf("action bled into next fire: %+v", rows[0])
	}
	last := act(first, "two")
	single := act(second, "three")
	for _, row := range feed() {
		if row.PendingNotificationRunID != "" || row.NotificationState != "handled" || row.LatestNotificationState != "handled" || row.Done {
			t.Fatalf("receipt should close attention independently of manual done: %+v", row)
		}
	}
	// A follow-up can itself ask for a new decision after a later fire.
	notify(last, "four", "five")
	if row := feed()[1]; row.PendingNotificationRunID != last.ID || row.LatestNotificationState != "active" {
		t.Fatalf("new decisions not visible: %+v", row)
	}
	batch := act(last, "four", "five")
	if row := feed()[1]; row.PendingNotificationRunID != "" || row.LatestRunID != batch.ID || row.LatestNotificationState != "handled" || row.ReplyCount != 3 {
		t.Fatalf("batch should count once and close the new decisions: %+v", row)
	}
	single.Status, single.Error = "failed", "delivery failed"
	if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error { return store.SaveRunSnapshot(tx, &single) }); err != nil {
		t.Fatal(err)
	}
	if row := feed()[0]; row.LatestStatus != "failed" || row.LatestError != single.Error || row.LatestNotificationState == "handled" {
		t.Fatalf("failed follow-up hidden: %+v", row)
	}
}

func TestAutomationHistoricalReceiptsWithoutFollowUp(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	plan := f.createAutomation(model.AutomationInput{
		Name: "Imported history", Prompt: "Check alerts",
		Trigger:     model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		WorkItem:    new(true),
	})
	path := "/tasks/automations/" + plan.ID
	f.request("POST", path+"/run", map[string]string{"commandId": app.ID()}, 200, nil)
	fire := f.waitAutomationRuns(plan.ID, 1)[0]
	run := f.wait(fire.Execution.RunID, "completed")
	run.Notifications = []model.ScriptNotification{
		{ID: "old", Actions: []model.NotificationAction{{ID: "send"}}, Acted: &model.NotificationActionReceipt{ActionID: "send", RunID: "old-result"}},
		{ID: "info", Severity: "info"},
	}
	save := func() {
		t.Helper()
		if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error { return store.SaveRunSnapshot(tx, &run) }); err != nil {
			t.Fatal(err)
		}
	}
	save()
	for _, endpoint := range []string{path + "/history", "/tasks/automation-runs"} {
		var rows []model.AutomationRun
		f.request("GET", endpoint, nil, 200, &rows)
		if len(rows) != 1 || rows[0].Done || rows[0].NotificationState != "handled" || rows[0].PendingNotificationRunID != "" {
			t.Fatalf("historical receipt not reconciled in %s: %+v", endpoint, rows)
		}
	}
	var issue model.Issue
	f.request("GET", "/tasks/issues/"+fire.ID, nil, 200, &issue)
	if issue.Done || issue.Execution == nil || issue.Execution.NotificationState != "handled" {
		t.Fatalf("automation review did not track receipt: %+v", issue)
	}
	run.Notifications = append(run.Notifications, model.ScriptNotification{ID: "error", Severity: "error"})
	save()
	row := f.waitAutomationRuns(plan.ID, 1)[0]
	if row.PendingNotificationRunID != run.ID || row.NotificationState != "active" {
		t.Fatalf("new error suppressed: %+v", row)
	}
}

func TestDirectSubAgentReplySupersedesPendingNotificationsAndSessionReadProjects(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	topic := f.send(chat.ID, "topic", "", "Start watch")
	f.wait(topic.ID, "completed")
	plan := f.createAutomation(model.AutomationInput{
		Name: "Direct reply watch", Prompt: "Check status", NotifyPolicy: "actionable",
		Trigger:      model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{IntervalMinutes: 30, AfterFinish: true}},
		Destination:  model.AutomationDestination{Mode: "session", ChatID: chat.ID, SessionID: topic.SessionID},
		SessionBound: true, WorkItem: new(true),
	})
	path := "/tasks/automations/" + plan.ID
	f.request("POST", path+"/run", map[string]string{"commandId": app.ID()}, 200, nil)
	firstFire := f.waitAutomationRuns(plan.ID, 1)[0]
	firstRun := f.wait(firstFire.Execution.RunID, "completed")
	firstRun.CustomNotified, firstRun.Quiet = true, false
	firstRun.Notifications = []model.ScriptNotification{
		{
			ID: "draft-1", Title: "Send reply?", Severity: "info", CreatedAt: firstRun.CreatedAt,
			Actions: []model.NotificationAction{{ID: "send", Label: "Send", Style: "primary"}},
		},
		{
			ID: "err-1", Title: "Transient timeout", Severity: "error", CreatedAt: firstRun.CreatedAt,
		},
	}
	if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		return store.SaveRunSnapshot(tx, &firstRun)
	}); err != nil {
		t.Fatal(err)
	}

	var rows []model.AutomationRun
	f.request("GET", "/tasks/automation-runs", nil, 200, &rows)
	if len(rows) != 1 || rows[0].PendingNotificationRunID != firstRun.ID {
		t.Fatalf("expected pending notification before reply, got %+v", rows)
	}
	if rows[0].Execution == nil || rows[0].Execution.SessionRead {
		t.Fatalf("expected unread execution before mark-read, got %+v", rows[0].Execution)
	}

	// Mark session read -> projects sessionRead=true on execution.
	f.request("POST", "/sessions/read", map[string]any{
		"items": []map[string]any{{"sessionId": topic.SessionID, "sequence": 999999}},
	}, 200, nil)
	f.request("GET", "/tasks/automation-runs", nil, 200, &rows)
	if rows[0].Execution == nil || !rows[0].Execution.SessionRead {
		t.Fatalf("expected sessionRead=true after marking session read, got %+v", rows[0].Execution)
	}
	// Reading alone does NOT clear actionable/error notifications.
	if rows[0].PendingNotificationRunID != firstRun.ID {
		t.Fatalf("reading alone should not clear actionable notifications: %+v", rows[0])
	}

	// User replies directly in the sub-agent conversation without clicking the card buttons.
	reply := f.send(chat.ID, "reply", topic.SessionID, "我已经直接处理好了，不用发草稿了")
	f.wait(reply.ID, "completed")

	f.request("GET", "/tasks/automation-runs", nil, 200, &rows)
	if len(rows) != 1 {
		t.Fatalf("expected 1 run, got %d", len(rows))
	}
	if rows[0].PendingNotificationRunID != "" {
		t.Fatalf("direct user reply should supersede earlier pending notifications: %+v", rows[0])
	}
	if rows[0].LatestNotificationState != "handled" {
		t.Fatalf("expected clean follow-up reply to settle latestNotificationState=handled, got %+v", rows[0])
	}
	var issue model.Issue
	f.request("GET", "/tasks/issues/"+firstFire.ID, nil, 200, &issue)
	if issue.Execution == nil || issue.Execution.NotificationState != "handled" {
		t.Fatalf("expected linked automation review issue to also settle to handled, got %+v", issue.Execution)
	}
}

func TestBatchUpdateAutomationRunsAndUndo(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	plan := f.createAutomation(model.AutomationInput{
		Name: "Batch plan", Prompt: "Report", NotifyPolicy: "always",
		Trigger:     model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"}},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		WorkItem:    new(true),
	})
	path := "/tasks/automations/" + plan.ID
	f.request("POST", path+"/run", map[string]string{"commandId": app.ID()}, 200, nil)
	first := f.waitAutomationRuns(plan.ID, 1)[0]
	f.wait(first.Execution.RunID, "completed")
	f.request("POST", path+"/run", map[string]string{"commandId": app.ID()}, 200, nil)
	runs := f.waitAutomationRuns(plan.ID, 2)
	f.wait(runs[0].Execution.RunID, "completed")

	var batchRes model.AutomationRunBatchResult
	f.request("POST", "/tasks/automation-runs/batch", model.AutomationRunBatchUpdate{
		IDs:  []string{runs[0].ID, runs[1].ID, "missing-id"},
		Done: true,
	}, 200, &batchRes)
	if batchRes.Updated != 2 || batchRes.Skipped != 1 {
		t.Fatalf("unexpected batch result: %+v", batchRes)
	}
	var feed []model.AutomationRun
	f.request("GET", "/tasks/automation-runs", nil, 200, &feed)
	for _, r := range feed {
		if !r.Done {
			t.Fatalf("expected run %s done=true after batch", r.ID)
		}
	}

	// Undo via batch done=false.
	f.request("POST", "/tasks/automation-runs/batch", model.AutomationRunBatchUpdate{
		IDs:  []string{runs[0].ID, runs[1].ID},
		Done: false,
	}, 200, &batchRes)
	if batchRes.Updated != 2 {
		t.Fatalf("unexpected undo result: %+v", batchRes)
	}
	f.request("GET", "/tasks/automation-runs", nil, 200, &feed)
	for _, r := range feed {
		if r.Done {
			t.Fatalf("expected run %s done=false after batch undo", r.ID)
		}
	}
}

func TestAutomationSilentDismissClearsPendingWithoutFollowUp(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	plan := f.createAutomation(model.AutomationInput{
		Name: "Message assistant", Prompt: "Check messages", NotifyPolicy: "actionable",
		Trigger:     model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{IntervalMinutes: 30}},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		WorkItem:    new(true),
	})
	path := "/tasks/automations/" + plan.ID
	f.request("POST", path+"/run", map[string]string{"commandId": app.ID()}, 200, nil)
	fire := f.waitAutomationRuns(plan.ID, 1)[0]
	run := f.wait(fire.Execution.RunID, "completed")

	run.CustomNotified, run.Quiet = true, false
	run.Notifications = []model.ScriptNotification{
		{
			ID: "n1", Title: "Draft 1", Severity: "info", CreatedAt: run.CreatedAt, Inline: true,
			Payload: &model.NotificationPayload{Label: "建议回复草稿", Text: "草稿一"},
			Actions: []model.NotificationAction{
				{ID: "send", Label: "确认代发", Reply: "按草稿发送", Style: "primary"},
				{ID: "ignore", Label: "暂不回复", Reply: "暂不代发，本人自行处理或忽略此条（无需发消息）。", Style: "subtle"},
			},
		},
		{
			ID: "n2", Title: "Draft 2", Severity: "info", CreatedAt: run.CreatedAt, Inline: true,
			Payload: &model.NotificationPayload{Label: "建议回复草稿", Text: "草稿二"},
			Actions: []model.NotificationAction{
				{ID: "send", Label: "确认代发", Reply: "按草稿发送", Style: "primary"},
				{ID: "ignore", Label: "暂不回复", Style: "subtle"},
			},
		},
	}
	if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if err := store.SaveRunSnapshot(tx, &run); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO automation_followups(automation_id,target_id,agent_id,item_key,run_id,data) VALUES(?,?,?,?,?,?)`,
			plan.ID, "", agent.ID, "msg-1", run.ID, store.JSON(model.AutomationFollowUp{Key: "msg-1", NoticeID: "n1", State: "active", Revision: "rev-1", Evidence: "ev-1"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Mark session read first (simulates user viewing the conversation when clicking 暂不回复).
	f.request("POST", "/sessions/read", map[string]any{
		"items": []map[string]any{{"sessionId": run.SessionID, "sequence": 999999}},
	}, 200, nil)

	var rows []model.AutomationRun
	f.request("GET", "/tasks/automation-runs", nil, 200, &rows)
	if len(rows) != 1 || rows[0].PendingNotificationRunID != run.ID || rows[0].NotificationState != "active" {
		t.Fatalf("expected active pending notification before dismiss, got %+v", rows)
	}

	// Dismiss n1 silently -> no new run, automation_followups removed, n2 keeps card pending.
	cmd1 := app.ID()
	var res1, replay1 model.NotificationActResult
	endpoint := "/runs/" + run.ID + "/notifications/act"
	input1 := model.NotificationActInput{
		CommandID: cmd1,
		Items:     []model.NotificationActItem{{NoticeID: "n1", ActionID: "ignore"}},
	}
	f.request("POST", endpoint, input1, 200, &res1)
	f.request("POST", endpoint, input1, 200, &replay1)
	if !res1.Dismissed || !replay1.Dismissed || res1.Run.ID != run.ID || replay1.Run.ID != run.ID {
		t.Fatalf("expected idempotent silent dismiss without new run, res=%+v replay=%+v", res1, replay1)
	}

	var followCount int
	if err := f.a.Store.ReadDB().QueryRowContext(t.Context(), "SELECT COUNT(*) FROM automation_followups WHERE run_id=?", run.ID).Scan(&followCount); err != nil {
		t.Fatal(err)
	}
	if followCount != 0 {
		t.Fatalf("expected automation_followups for n1 to be deleted, got %d", followCount)
	}

	f.request("GET", "/tasks/automation-runs", nil, 200, &rows)
	if len(rows) != 1 || rows[0].PendingNotificationRunID != run.ID || rows[0].ReplyCount != 0 {
		t.Fatalf("partial silent dismiss should keep n2 pending with 0 follow-up replies: %+v", rows)
	}

	// Dismiss n2 silently -> clears pending automation card and review issue with zero follow-up runs!
	var res2 model.NotificationActResult
	f.request("POST", endpoint, model.NotificationActInput{
		CommandID: app.ID(),
		Items:     []model.NotificationActItem{{NoticeID: "n2", ActionID: "ignore"}},
	}, 200, &res2)
	if !res2.Dismissed || res2.Run.ID != run.ID {
		t.Fatalf("expected silent dismiss for n2, got %+v", res2)
	}

	var sessionRunCount int
	if err := f.a.Store.ReadDB().QueryRowContext(t.Context(), "SELECT COUNT(*) FROM runs WHERE session_id=?", run.SessionID).Scan(&sessionRunCount); err != nil {
		t.Fatal(err)
	}
	if sessionRunCount != 1 {
		t.Fatalf("silent dismiss must not create any follow-up runs in session, got %d", sessionRunCount)
	}

	f.request("GET", "/tasks/automation-runs", nil, 200, &rows)
	if len(rows) != 1 || rows[0].PendingNotificationRunID != "" || rows[0].NotificationState != "handled" || rows[0].LatestNotificationState != "handled" || rows[0].ReplyCount != 0 || rows[0].Done {
		t.Fatalf("expected silent dismiss to clear pending card with 0 replies: %+v", rows)
	}

	var issue model.Issue
	f.request("GET", "/tasks/issues/"+fire.ID, nil, 200, &issue)
	if issue.Execution == nil || issue.Execution.NotificationState != "handled" {
		t.Fatalf("expected linked automation review issue to settle to handled, got %+v", issue)
	}

	summary, err := f.a.AttentionSummary(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range summary.Pending {
		if item.AutomationRunID == fire.ID {
			t.Fatalf("dismissed automation run still present in AttentionSummary: %+v", item)
		}
	}
}
