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
				Actions: []model.NotificationAction{{ID: "skip", Label: "Skip", Style: "subtle"}},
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
			input.Items = append(input.Items, model.NotificationActItem{NoticeID: id, ActionID: "skip"})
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
