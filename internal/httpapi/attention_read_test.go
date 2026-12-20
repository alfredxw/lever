package httpapi_test

import (
	"database/sql"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/store"
)

func TestAttentionReadAcrossEntrypoints(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	topic := f.send(chat.ID, "topic", "", "Watch")
	f.wait(topic.ID, "completed")
	plan := f.createAutomation(model.AutomationInput{
		Name: "Reports", Prompt: "Report status", NotifyPolicy: "always",
		Trigger:      model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{IntervalMinutes: 30, AfterFinish: true}},
		Destination:  model.AutomationDestination{Mode: "session", ChatID: chat.ID, SessionID: topic.SessionID},
		SessionBound: true, WorkItem: new(true),
	})
	feed := func() []model.AutomationRun {
		t.Helper()
		var rows []model.AutomationRun
		f.request("GET", "/tasks/automation-runs", nil, 200, &rows)
		return rows
	}
	fire := func(count int) model.AutomationRun {
		t.Helper()
		f.request("POST", "/tasks/automations/"+plan.ID+"/run", map[string]string{"commandId": app.ID()}, 200, nil)
		f.wait(f.waitAutomationRuns(plan.ID, count)[0].Execution.RunID, "completed")
		run := feed()[0]
		if run.Execution.ReportState != "unread" || run.Execution.ResultSequence <= 0 {
			t.Fatalf("fresh fire: %+v", run.Execution)
		}
		return run
	}
	read := func(seq int64) {
		f.request("POST", "/sessions/read", map[string]any{"items": []model.ReadMark{{SessionID: topic.SessionID, Sequence: seq}}}, 200, nil)
	}
	check := func(states ...string) {
		t.Helper()
		rows := feed()
		if len(rows) != len(states) {
			t.Fatal(len(rows))
		}
		for i, row := range rows {
			if row.Execution.ReportState != states[i] || row.Done {
				t.Fatalf("row %d want %s, got %+v", i, states[i], row.Execution)
			}
			var issue model.Issue
			f.request("GET", "/tasks/issues/"+row.ID, nil, 200, &issue)
			if issue.Done || issue.Execution.ReportState != states[i] {
				t.Fatalf("board mirror: %+v", issue.Execution)
			}
		}
	}
	cursor := func(want int64) {
		t.Helper()
		conv, err := store.Get[model.Conversation](t.Context(), f.a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", topic.SessionID)
		if err != nil || conv.ReadSequence != want {
			t.Fatalf("want %d, got %+v %v", want, conv, err)
		}
	}
	one, two, three := fire(1), fire(2), fire(3)
	// A pre-upgrade result still has a sequence, but no predecessor field.
	if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE runs SET data=json_remove(data,'$.previousUnreadSequence') WHERE id=?", two.Execution.RunID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	path := "/tasks/automation-runs/" + two.ID + "/read"
	receipt := map[string]any{"runId": two.Execution.RunID, "sequence": two.Execution.ResultSequence}
	f.request("POST", path, map[string]any{"runId": three.Execution.RunID, "sequence": three.Execution.ResultSequence}, 409, nil)
	f.request("POST", path, receipt, 200, nil)
	f.request("POST", path, receipt, 200, nil)
	check("unread", "read", "unread")
	cursor(0)
	read(one.Execution.ResultSequence)
	cursor(two.Execution.ResultSequence)
	check("unread", "read", "read")
	f.request("PUT", "/settings/task-reminders", model.TaskReminderSettings{KeepReadReports: new(true)}, 200, nil)
	read(three.Execution.ResultSequence)
	check("kept", "read", "read")
	f.request("PUT", "/settings/task-reminders", model.TaskReminderSettings{KeepReadReports: new(false)}, 200, nil)
	read(three.Execution.ResultSequence)
	check("kept", "read", "read")
	receipt["keep"] = true
	f.request("POST", path, receipt, 200, nil)
	check("kept", "kept", "read")
	four, five := fire(4), fire(5)
	check("unread", "unread", "kept", "kept", "read")
	f.request("PATCH", "/tasks/automation-runs/"+four.ID, map[string]any{"done": true, "resultSequence": five.Execution.ResultSequence}, 409, nil)
	cursor(three.Execution.ResultSequence)
	f.request("PATCH", "/tasks/automation-runs/"+four.ID, map[string]any{"done": true, "resultSequence": four.Execution.ResultSequence}, 200, nil)
	cursor(four.Execution.ResultSequence)
	if row := feed()[0]; row.ID != five.ID || row.Execution.ReportState != "unread" {
		t.Fatal("newer result marked read")
	}
	f.request("PATCH", "/tasks/automation-runs/"+four.ID, map[string]bool{"done": false}, 200, nil)
	check("unread", "kept", "kept", "kept", "read")
	cursor(four.Execution.ResultSequence)
	f.request("PATCH", "/tasks/issues/"+five.ID, map[string]any{"done": true, "resultSequence": four.Execution.ResultSequence}, 409, nil)
	cursor(four.Execution.ResultSequence)
	f.request("PATCH", "/tasks/issues/"+five.ID, map[string]any{"done": true, "resultSequence": five.Execution.ResultSequence}, 200, nil)
	cursor(five.Execution.ResultSequence)
}

func TestAttentionInlineReplyRead(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	topic := f.send(chat.ID, "topic", "", "Report")
	source := f.wait(topic.ID, "completed")
	receipt := &model.ResultReceipt{RunID: source.ID, Sequence: source.UnreadSequence}
	input := model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "Follow up", ReadResult: receipt}
	f.request("POST", "/messages", input, 409, nil)
	activity := func() model.Conversation {
		c, err := store.Get[model.Conversation](t.Context(), f.a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", source.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if activity().ReadSequence != 0 {
		t.Fatal("rejected reply marked the source read")
	}
	input.Operation, input.SessionID = "reply", source.SessionID
	var followUp model.Run
	f.request("POST", "/messages", input, 200, &followUp)
	f.wait(followUp.ID, "completed")
	f.request("POST", "/messages", input, 200, nil)
	if c := activity(); c.ReadSequence != source.UnreadSequence || c.UnreadSequence <= c.ReadSequence {
		t.Fatalf("source %d, read %d, latest %d", source.UnreadSequence, c.ReadSequence, c.UnreadSequence)
	}
}

func TestAttentionRequestReadStopsBeforeNextResult(t *testing.T) {
	for _, prompt := range []string{"[approval]", "[question]"} {
		t.Run(prompt, func(t *testing.T) {
			f := newFixture(t)
			chat := f.chat(f.agent("codex"))
			run := f.send(chat.ID, "main", "", prompt)
			f.wait(run.ID, "waiting_user")
			var overview model.Overview
			f.request("GET", "/overview", nil, 200, &overview)
			if len(overview.Requests) != 1 {
				t.Fatalf("requests: %d", len(overview.Requests))
			}
			req := overview.Requests[0]
			if req.UnreadSequence <= 0 || req.PreviousUnreadSequence == nil {
				t.Fatal("request lacks a fixed unread cursor")
			}
			answer := model.Answer{Allow: true, Answers: map[string][]string{"choice": {"Green"}}}
			f.request("POST", "/requests/"+req.ID+"/answer", answer, 200, nil)
			f.wait(run.ID, "completed")
			f.request("POST", "/requests/"+req.ID+"/answer", answer, 200, nil)
			conv, err := store.Get[model.Conversation](t.Context(), f.a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", req.SessionID)
			if err != nil || conv.ReadSequence != req.UnreadSequence || conv.UnreadSequence <= req.UnreadSequence {
				t.Fatalf("answered request %d, cursor %d, latest %d: %v", req.UnreadSequence, conv.ReadSequence, conv.UnreadSequence, err)
			}
		})
	}
}

func TestManualUnreadAndClearProtections(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	topic := f.send(chat.ID, "topic", "", "Long report")
	run := f.wait(topic.ID, "completed")

	loadConv := func() model.Conversation {
		t.Helper()
		c, err := store.Get[model.Conversation](t.Context(), f.a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", run.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Mark read stamps readAt and advances readSequence.
	f.request("POST", "/sessions/read", map[string]any{
		"items": []model.ReadMark{{SessionID: run.SessionID, Sequence: run.UnreadSequence}},
	}, 200, nil)
	c := loadConv()
	if c.ReadSequence != run.UnreadSequence || c.ReadAt <= 0 || c.ManualUnreadSequence != 0 {
		t.Fatalf("after read: %+v", c)
	}

	// Mark unread via Unread:true keeps readSequence intact and protects from clear.
	f.request("POST", "/sessions/read", map[string]any{
		"items": []model.ReadMark{{SessionID: run.SessionID, Unread: true}},
	}, 200, nil)
	c = loadConv()
	if c.ReadSequence != run.UnreadSequence || c.ManualUnreadSequence != run.UnreadSequence {
		t.Fatalf("after mark unread: %+v", c)
	}
	f.request("POST", "/sessions/cleared", map[string]any{
		"items": []model.ClearMark{{SessionID: run.SessionID, Sequence: run.UnreadSequence}},
	}, 200, nil)
	if c = loadConv(); c.ClearedSequence != 0 {
		t.Fatalf("manually unread session should be protected from clear: %+v", c)
	}

	// Marking read again clears manualUnreadSequence and updates readAt, allowing clear.
	f.request("POST", "/sessions/read", map[string]any{
		"items": []model.ReadMark{{SessionID: run.SessionID, Sequence: run.UnreadSequence}},
	}, 200, nil)
	c = loadConv()
	if c.ManualUnreadSequence != 0 || c.ReadAt <= 0 {
		t.Fatalf("after re-read: %+v", c)
	}
	f.request("POST", "/sessions/cleared", map[string]any{
		"items": []model.ClearMark{{SessionID: run.SessionID, Sequence: run.UnreadSequence}},
	}, 200, nil)
	if c = loadConv(); c.ClearedSequence < run.UnreadSequence {
		t.Fatalf("expected session to clear after re-read: %+v", c)
	}

	// Marking a cleared session unread restores it out of cleared history.
	f.request("POST", "/sessions/read", map[string]any{
		"items": []model.ReadMark{{SessionID: run.SessionID, Unread: true}},
	}, 200, nil)
	if c = loadConv(); c.ClearedSequence != 0 || c.ManualUnreadSequence != run.UnreadSequence {
		t.Fatalf("mark unread should restore cleared session: %+v", c)
	}
}

func TestSidebarLinkageSettingsDefaultsAndPartialSave(t *testing.T) {
	f := newFixture(t)
	var settings model.TaskReminderSettings
	f.request("GET", "/settings/task-reminders", nil, 200, &settings)
	if settings.SidebarAutoClearMinutes == nil || *settings.SidebarAutoClearMinutes != 0 {
		t.Fatalf("expected auto-clear disabled by default, got %+v", settings.SidebarAutoClearMinutes)
	}
	if settings.CardDoneClearMode != "off" {
		t.Fatalf("expected cardDoneClearMode=off, got %q", settings.CardDoneClearMode)
	}
	if settings.RecoveryAutoConverge == nil || !*settings.RecoveryAutoConverge {
		t.Fatalf("expected recoveryAutoConverge=true by default, got %+v", settings.RecoveryAutoConverge)
	}

	// Enable 10m auto-clear + 3m notice + immediate post-card clear.
	f.request("PUT", "/settings/task-reminders", model.TaskReminderSettings{
		SidebarAutoClearMinutes:       new(10),
		SidebarAutoClearNoticeMinutes: new(3),
		CardDoneClearMode:             "immediate",
		RecoveryAutoConverge:          new(false),
	}, 200, &settings)
	if *settings.SidebarAutoClearMinutes != 10 || *settings.SidebarAutoClearNoticeMinutes != 3 ||
		settings.CardDoneClearMode != "immediate" || *settings.RecoveryAutoConverge {
		t.Fatalf("unexpected saved settings: %+v", settings)
	}

	// Partial save from an older client that only sends keepReadReports must preserve new fields.
	f.request("PUT", "/settings/task-reminders", model.TaskReminderSettings{
		KeepReadReports: new(true),
	}, 200, &settings)
	if !*settings.KeepReadReports || *settings.SidebarAutoClearMinutes != 10 ||
		*settings.SidebarAutoClearNoticeMinutes != 3 || settings.CardDoneClearMode != "immediate" || *settings.RecoveryAutoConverge {
		t.Fatalf("partial save clobbered sidebar/linkage settings: %+v", settings)
	}

	// Invalid values are rejected with 400.
	f.request("PUT", "/settings/task-reminders", model.TaskReminderSettings{
		SidebarAutoClearMinutes: new(999),
	}, 400, nil)
	f.request("PUT", "/settings/task-reminders", model.TaskReminderSettings{
		CardDoneClearMode: "bogus",
	}, 400, nil)
}
