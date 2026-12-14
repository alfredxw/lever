package app

import (
	"database/sql"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
)

func TestIsAutomationOriginRun(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := t.Context()
	seedTestAgent(t, db, "ag-1", "Worker", "codex", t.TempDir())

	// Seed a direct chat root run, an automation root run, and delegated child runs for each.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		chat := model.Chat{ID: "chat-1", AgentID: "ag-1", Title: "Main", CreatedAt: now(), UpdatedAt: now()}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		sessions := []model.Session{
			{ID: "sess-direct", ChatID: chat.ID, AgentID: "ag-1", Kind: "main", CreatedAt: now()},
			{ID: "sess-direct-child", ChatID: chat.ID, AgentID: "ag-1", Kind: "topic", ParentRunID: "run-direct", CreatedAt: now()},
			{ID: "sess-auto", ChatID: chat.ID, AgentID: "ag-1", Kind: "topic", CreatedAt: now()},
			{ID: "sess-auto-child", ChatID: chat.ID, AgentID: "ag-1", Kind: "topic", ParentRunID: "run-auto", CreatedAt: now()},
			{ID: "sess-auto-grandchild", ChatID: chat.ID, AgentID: "ag-1", Kind: "topic", ParentRunID: "run-auto-child", CreatedAt: now()},
		}
		for _, s := range sessions {
			if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", s.ID, s.ChatID, s.Kind, store.JSON(s)); err != nil {
				return err
			}
		}
		runs := []model.Run{
			{ID: "run-direct", SessionID: "sess-direct", ChatID: chat.ID, AgentID: "ag-1", Status: "running", CreatedAt: now()},
			{ID: "run-direct-child", SessionID: "sess-direct-child", ChatID: chat.ID, AgentID: "ag-1", Status: "running", CreatedAt: now()},
			{ID: "run-auto", SessionID: "sess-auto", ChatID: chat.ID, AgentID: "ag-1", AutomationID: "auto-1", Status: "running", CreatedAt: now()},
			{ID: "run-auto-child", SessionID: "sess-auto-child", ChatID: chat.ID, AgentID: "ag-1", Status: "running", CreatedAt: now()},
		}
		for i, r := range runs {
			if _, err := tx.ExecContext(ctx,
				"INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)",
				r.ID, r.SessionID, r.ChatID, r.AgentID, "cmd-"+r.ID, "hash-"+string(rune('a'+i)), r.Status, store.JSON(r),
			); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if isAutomationOriginRun(ctx, db.ReadDB(), "", "") {
		t.Fatal("direct run should not be classified as automation")
	}
	if isAutomationOriginRun(ctx, db.ReadDB(), "", "run-direct") {
		t.Fatal("child of direct run should not be classified as automation")
	}
	if !isAutomationOriginRun(ctx, db.ReadDB(), "auto-1", "") {
		t.Fatal("direct automation run should be classified as automation")
	}
	if !isAutomationOriginRun(ctx, db.ReadDB(), "", "run-auto") {
		t.Fatal("child of automation run should be classified as automation")
	}
	if !isAutomationOriginRun(ctx, db.ReadDB(), "", "run-auto-child") {
		t.Fatal("grandchild of automation run should be classified as automation")
	}
	if isAutomationOriginRun(ctx, db.ReadDB(), "", "remote:dev-1:run-1") {
		t.Fatal("remote parent run should not panic or misclassify")
	}
}
