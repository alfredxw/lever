package app

import (
	"context"
	"database/sql"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
)

func TestAutomationRunNotificationState(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := t.Context()
	seedTestAgent(t, db, "ag-notify", "Notify Agent", "codex", t.TempDir())
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		chat := model.Chat{ID: "chat-notify", AgentID: "ag-notify", Title: "Notifications", CreatedAt: now()}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		session := model.Session{ID: "sess-notify", ChatID: chat.ID, AgentID: chat.AgentID, Kind: "topic", CreatedAt: now()}
		if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		plan := model.Automation{ID: "auto-notify", Name: "On-call", Enabled: true}
		if _, err := tx.ExecContext(ctx, "INSERT INTO automations(id,data,state) VALUES(?,?,?)", plan.ID, store.JSON(plan), "active"); err != nil {
			return err
		}

		runs := []model.Run{
			{ID: "run-quiet", SessionID: session.ID, ChatID: chat.ID, AgentID: chat.AgentID, AutomationID: plan.ID, Status: "completed", Quiet: true, CreatedAt: now()},
			{ID: "run-notified", SessionID: session.ID, ChatID: chat.ID, AgentID: chat.AgentID, AutomationID: plan.ID, Status: "completed", Quiet: true, CustomNotified: true, CreatedAt: now()},
			{ID: "run-promoted", SessionID: session.ID, ChatID: chat.ID, AgentID: chat.AgentID, AutomationID: plan.ID, Status: "completed", NotifyPromoted: true, CreatedAt: now()},
			{ID: "run-asked", SessionID: session.ID, ChatID: chat.ID, AgentID: chat.AgentID, AutomationID: plan.ID, Status: "completed", Quiet: true, CreatedAt: now()},
			{ID: "run-always", SessionID: session.ID, ChatID: chat.ID, AgentID: chat.AgentID, AutomationID: plan.ID, Status: "completed", CreatedAt: now()},
			{ID: "run-failed", SessionID: session.ID, ChatID: chat.ID, AgentID: chat.AgentID, AutomationID: plan.ID, Status: "failed", Quiet: true, Error: "check failed", CreatedAt: now()},
		}
		for _, run := range runs {
			if err := store.InsertRun(tx, &run, "cmd-"+run.ID, "hash-"+run.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,run_id,status,work_item,done)
VALUES(?,?,?,'schedule',?,?,?,1,0)`, "ar-"+run.ID, plan.ID, plan.Name, now(), run.ID, run.Status); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO issues(id,source_kind,automation_id,origin_run_id,title,status,assignee_agent_id,session_id,created_at,updated_at)
VALUES('ar-`+run.ID+`','automation',?,?,'On-call','in_review',?,?,?,?)`, plan.ID, run.ID, chat.AgentID, session.ID, now(), now()); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,status,work_item,done)
VALUES('ar-skipped',?,'Skipped','schedule',?,'skipped',0,1)`, plan.ID, now()); err != nil {
			return err
		}
		request := model.Request{
			ID: "request-pending", RunID: "run-asked", ChatID: chat.ID, SessionID: session.ID,
			Kind: "question", Title: "Which incident?", Status: "pending",
		}
		return store.SaveRequest(tx, request)
	}); err != nil {
		t.Fatal(err)
	}

	a := &App{Store: db}
	entries, err := a.AllAutomationRuns(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	states := make(map[string]string, len(entries))
	executionStates := make(map[string]string, len(entries))
	for _, entry := range entries {
		states[entry.ID] = entry.NotificationState
		if entry.Execution != nil {
			if want := entry.ID == "ar-run-notified" || entry.ID == "ar-run-promoted"; entry.Execution.ExplicitNotify != want {
				t.Errorf("entry %s explicitNotify = %v, want %v", entry.ID, entry.Execution.ExplicitNotify, want)
			}
			executionStates[entry.ID] = entry.Execution.NotificationState
		}
	}
	for id, want := range map[string]string{
		"ar-run-quiet":    "quiet",
		"ar-run-notified": "active",
		"ar-run-asked":    "active",
		"ar-run-always":   "active",
		"ar-run-failed":   "",
		"ar-skipped":      "",
	} {
		if got := states[id]; got != want {
			t.Errorf("%s notificationState = %q, want %q", id, got, want)
		}
	}
	if got := executionStates["ar-run-quiet"]; got != "quiet" {
		t.Fatalf("quiet execution state = %q, want quiet", got)
	}
	if got := executionStates["ar-run-asked"]; got != "active" {
		t.Fatalf("pending-request execution state = %q, want active", got)
	}
	issues, err := a.Issues(ctx)
	if err != nil {
		t.Fatal(err)
	}
	issueStates := make(map[string]string, len(issues))
	for _, issue := range issues {
		if issue.Execution != nil {
			if want := issue.ID == "ar-run-notified" || issue.ID == "ar-run-promoted"; issue.Execution.ExplicitNotify != want {
				t.Errorf("issue %s explicitNotify = %v, want %v", issue.ID, issue.Execution.ExplicitNotify, want)
			}
			issueStates[issue.ID] = issue.Execution.NotificationState
		}
	}
	if got := issueStates["ar-run-quiet"]; got != "quiet" {
		t.Fatalf("issue execution state = %q, want quiet", got)
	}
	if got := issueStates["ar-run-notified"]; got != "active" {
		t.Fatalf("notified issue execution state = %q, want active", got)
	}
}

func TestAutomationNotificationStateDistinguishesLatestFollowUp(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := t.Context()
	seedTestAgent(t, db, "ag-follow", "Follow Agent", "codex", t.TempDir())
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return seedNotificationFollowUp(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	a := &App{Store: db}
	entries, err := a.AllAutomationRuns(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d automation runs, want 1", len(entries))
	}
	entry := entries[0]
	if entry.NotificationState != "quiet" {
		t.Fatalf("source state = %q, want quiet", entry.NotificationState)
	}
	if entry.LatestNotificationState != "active" {
		t.Fatalf("latest follow-up state = %q, want active", entry.LatestNotificationState)
	}
}

func seedNotificationFollowUp(ctx context.Context, tx *sql.Tx) error {
	chat := model.Chat{ID: "chat-follow", AgentID: "ag-follow", Title: "Follow", CreatedAt: now()}
	if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
		return err
	}
	session := model.Session{ID: "sess-follow", ChatID: chat.ID, AgentID: chat.AgentID, Kind: "topic", CreatedAt: now()}
	if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
		return err
	}
	plan := model.Automation{ID: "auto-follow", Name: "Follow", Enabled: true}
	if _, err := tx.ExecContext(ctx, "INSERT INTO automations(id,data,state) VALUES(?,?,?)", plan.ID, store.JSON(plan), "active"); err != nil {
		return err
	}
	for _, id := range []string{"run-source", "run-follow-up"} {
		run := model.Run{ID: id, SessionID: session.ID, ChatID: chat.ID, AgentID: chat.AgentID, Status: "completed", CreatedAt: now()}
		if id == "run-source" {
			run.AutomationID = plan.ID
			run.Quiet = true
		}
		if err := store.InsertRun(tx, &run, "cmd-"+id, "hash-"+id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,run_id,status,work_item,done)
VALUES('ar-follow',?,'Follow','schedule',?,'run-source','completed',1,0)`, plan.ID, now()); err != nil {
		return err
	}
	return nil
}

func TestCompletingAutomationIssueMarksSessionRead(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	ctx := t.Context()
	seedTestAgent(t, a.Store, "ag-issue-read", "Issue Agent", "codex", t.TempDir())
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		chat := model.Chat{ID: "chat-ir", AgentID: "ag-issue-read", Title: "Master", CreatedAt: now()}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		session := model.Session{ID: "sess-ir", ChatID: chat.ID, AgentID: chat.AgentID, Kind: "topic", Title: "Daily sync", CreatedAt: now()}
		if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		plan := model.Automation{ID: "auto-ir", Name: "Daily sync", Enabled: true}
		if _, err := tx.ExecContext(ctx, "INSERT INTO automations(id,data,state) VALUES(?,?,?)", plan.ID, store.JSON(plan), "active"); err != nil {
			return err
		}
		run := model.Run{
			ID:           "run-ir",
			SessionID:    session.ID,
			ChatID:       chat.ID,
			AgentID:      chat.AgentID,
			AutomationID: plan.ID,
			Status:       "running",
			Input:        "sync repos",
			CreatedAt:    now(),
		}
		if err := store.InsertRun(tx, &run, "cmd-ir", "hash-ir"); err != nil {
			return err
		}
		run.Status = "completed"
		run.FinishedAt = now()
		run.Items = []model.Item{{ID: "txt-1", Kind: "text", Text: "Synced 3 repos", Status: "completed"}}
		if err := store.SaveRun(tx, run); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,run_id,status,work_item,done)
VALUES('ar-ir',?,'Daily sync','schedule',?,'run-ir','completed',1,0)`, plan.ID, now()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO issues(id,source_kind,automation_id,origin_run_id,title,status,assignee_agent_id,session_id,created_at,updated_at)
VALUES('ar-ir','automation',?,'run-ir','Daily sync','in_review',?,?,?,?)`, plan.ID, chat.AgentID, session.ID, now(), now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	before, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess-ir'")
	if err != nil {
		t.Fatal(err)
	}
	if before.UnreadSequence <= 0 || before.ReadSequence >= before.UnreadSequence {
		t.Fatalf("expected unread automation topic before issue completion, got %+v", before)
	}

	doneStatus := model.IssueStatusDone
	if _, err := a.UpdateIssue(ctx, "ar-ir", model.IssueUpdate{Status: &doneStatus}); err != nil {
		t.Fatalf("UpdateIssue(done): %v", err)
	}

	after, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess-ir'")
	if err != nil {
		t.Fatal(err)
	}
	if after.ReadSequence < after.UnreadSequence {
		t.Fatalf("expected automation topic readSequence >= unreadSequence after completing board issue, got read=%d unread=%d", after.ReadSequence, after.UnreadSequence)
	}
}
