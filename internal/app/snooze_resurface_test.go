package app

import (
	"database/sql"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func TestResurfaceSnoozedForRunTxClearsLinkedIssueAndAutomationRun(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := t.Context()
	seedTestAgent(t, db, "ag-snooze", "Snooze Agent", "codex", t.TempDir())
	future := time.Now().Add(4 * time.Hour).UnixMilli()
	ts := now()

	var run model.Run
	err = db.Write(ctx, func(tx *sql.Tx) error {
		chat := model.Chat{ID: "chat-snooze", AgentID: "ag-snooze", Title: "Main", CreatedAt: ts, UpdatedAt: ts}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)`, chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		sess := model.Session{ID: "sess-snooze", ChatID: chat.ID, AgentID: "ag-snooze", Kind: "topic", CreatedAt: ts}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)`, sess.ID, sess.ChatID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		run = model.Run{
			ID:        "run-snooze",
			SessionID: sess.ID,
			ChatID:    chat.ID,
			AgentID:   "ag-snooze",
			Input:     "check build",
			Status:    "running",
			CreatedAt: ts,
		}
		if err := store.InsertRun(tx, &run, "cmd-snooze-1", "hash-1"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO issues(id,source_kind,title,status,session_id,snoozed_until,created_at,updated_at)
VALUES('issue-snooze','manual','Snoozed work','in_progress',?,?,?,?)`, sess.ID, future, ts, ts); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO automations(id,state,data) VALUES('auto-1','active','{}')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO automation_runs(id,automation_id,name,trigger,agent_id,run_id,status,snoozed_until,done,created_at)
VALUES('ar-snooze','auto-1','Nightly Check','manual','ag-snooze',?,'running',?,0,?)`, run.ID, future, ts); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed snoozed state: %v", err)
	}

	// Verify InsertRun persisted CommandID onto Run JSON as well.
	storedRun, err := store.Get[model.Run](ctx, db.ReadDB(), "SELECT data FROM runs WHERE id=?", run.ID)
	if err != nil {
		t.Fatalf("load run: %v", err)
	}
	if storedRun.CommandID != "cmd-snooze-1" {
		t.Fatalf("expected run.CommandID=cmd-snooze-1, got %q", storedRun.CommandID)
	}

	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return resurfaceSnoozedForRunTx(ctx, tx, storedRun)
	}); err != nil {
		t.Fatalf("resurface snoozed: %v", err)
	}

	var issueSnooze, arSnooze int64
	if err := db.ReadDB().QueryRowContext(ctx, "SELECT snoozed_until FROM issues WHERE id='issue-snooze'").Scan(&issueSnooze); err != nil {
		t.Fatalf("read issue snooze: %v", err)
	}
	if err := db.ReadDB().QueryRowContext(ctx, "SELECT snoozed_until FROM automation_runs WHERE id='ar-snooze'").Scan(&arSnooze); err != nil {
		t.Fatalf("read automation run snooze: %v", err)
	}
	if issueSnooze != 0 || arSnooze != 0 {
		t.Fatalf("expected both snoozes cleared, got issue=%d automation_run=%d", issueSnooze, arSnooze)
	}
}
