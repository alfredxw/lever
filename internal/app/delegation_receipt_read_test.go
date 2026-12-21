package app

import (
	"database/sql"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func TestAcknowledgeDelegationReceiptsTxAndEdgeCases(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	conn, err := a.SaveProvider(ctx, ProviderInput{
		Provider: model.Provider{
			PluginID:       "lever.codex",
			ContributionID: "codex",
			Type:           "codex",
			Name:           "Codex",
			Enabled:        true,
		},
	})
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	scopeDir := t.TempDir()
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "Lever",
		Profile: model.Profile{
			Provider: conn.ID,
			Scope:    model.Scope{Roots: []model.Root{{ID: "r1", Path: scopeDir}}, PrimaryRootID: "r1"},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}

	loadConv := func(sessionID string) model.Conversation {
		t.Helper()
		c, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", sessionID)
		if err != nil {
			t.Fatalf("load conversation %s: %v", sessionID, err)
		}
		return c
	}

	wakeFinishedAt := "2026-12-21T06:30:00Z"
	wakeFinishedMs := parseTimestampMs(wakeFinishedAt)

	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		chat := model.Chat{ID: "chat-main", AgentID: agent.ID, Title: "Master", CreatedAt: now(), UpdatedAt: now()}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)`, chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		insertSession := func(id, kind string, activity model.Conversation) error {
			sess := model.Session{ID: id, ChatID: chat.ID, AgentID: agent.ID, Kind: kind, Title: id, CreatedAt: now()}
			_, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)`, id, chat.ID, kind, store.JSON(sess), store.JSON(activity))
			return err
		}
		insertRun := func(r model.Run) error {
			_, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)`,
				r.ID, r.SessionID, r.ChatID, r.AgentID, "cmd-"+r.ID, "h-"+r.ID, r.Status, store.JSON(r))
			return err
		}
		insertDeleg := func(delID, parentRunID, childRunID, wakeRunID string) error {
			d := model.Delegation{ID: delID, ParentSessionID: "sess-main", ParentRunID: parentRunID, AgentID: agent.ID, ChatID: chat.ID, SessionID: delID, RunID: childRunID, Turn: 1, AutoWake: true}
			if _, err := tx.Exec(`INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES(?,?,?,?,?)`, delID, parentRunID, "k-"+delID, "h-"+delID, store.JSON(d)); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
VALUES(?,?,?,?,?,?,?,?,1,1,?,?)`, "dr-"+delID, delID, "sess-main", parentRunID, childRunID, "k-"+delID, "h-"+delID, 1, wakeRunID, now())
			return err
		}

		// Main session + parent run + failed wake + completed wake
		if err := insertSession("sess-main", "main", model.Conversation{ID: "sess-main", ChatID: chat.ID, AgentID: agent.ID, Kind: "main", UnreadSequence: 500}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "run-parent", SessionID: "sess-main", ChatID: chat.ID, AgentID: agent.ID, Status: "completed", CreatedAt: now()}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "wake-failed", SessionID: "sess-main", ChatID: chat.ID, AgentID: agent.ID, Status: "failed", CreatedAt: now(), FinishedAt: wakeFinishedAt}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "wake-ok", SessionID: "sess-main", ChatID: chat.ID, AgentID: agent.ID, Status: "completed", CreatedAt: now(), FinishedAt: wakeFinishedAt}); err != nil {
			return err
		}

		// 1. Normal topic whose wake FAILED: must stay unread.
		prev0 := int64(0)
		if err := insertSession("topic-failwake", "topic", model.Conversation{ID: "topic-failwake", ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", UnreadSequence: 100}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "child-failwake", SessionID: "topic-failwake", ChatID: chat.ID, AgentID: agent.ID, Status: "completed", UnreadSequence: 100, PreviousUnreadSequence: &prev0, CreatedAt: now()}); err != nil {
			return err
		}
		if err := insertDeleg("topic-failwake", "run-parent", "child-failwake", "wake-failed"); err != nil {
			return err
		}

		// 2. Topic with expired request (0..80) + interrupted child run (80..100): both ranges clear contiguously.
		prev80 := int64(80)
		if err := insertSession("topic-expiredreq", "topic", model.Conversation{ID: "topic-expiredreq", ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", UnreadSequence: 100}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "child-expiredreq", SessionID: "topic-expiredreq", ChatID: chat.ID, AgentID: agent.ID, Status: "interrupted", UnreadSequence: 100, PreviousUnreadSequence: &prev80, CreatedAt: now()}); err != nil {
			return err
		}
		req := model.Request{ID: "req-exp", RunID: "child-expiredreq", SessionID: "topic-expiredreq", ChatID: chat.ID, Kind: "approval", Status: "expired", UnreadSequence: 80, PreviousUnreadSequence: &prev0}
		if _, err := tx.Exec(`INSERT INTO requests(id,run_id,chat_id,status,data) VALUES(?,?,?,?,?)`, req.ID, req.RunID, req.ChatID, req.Status, store.JSON(req)); err != nil {
			return err
		}
		if err := insertDeleg("topic-expiredreq", "run-parent", "child-expiredreq", "wake-ok"); err != nil {
			return err
		}

		// 3. Topic with explicit manual unread: readSequence advances, but manualUnreadSequence is preserved!
		if err := insertSession("topic-manual", "topic", model.Conversation{ID: "topic-manual", ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", UnreadSequence: 110, ManualUnreadSequence: 110}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "child-manual", SessionID: "topic-manual", ChatID: chat.ID, AgentID: agent.ID, Status: "completed", UnreadSequence: 110, PreviousUnreadSequence: &prev0, CreatedAt: now()}); err != nil {
			return err
		}
		if err := insertDeleg("topic-manual", "run-parent", "child-manual", "wake-ok"); err != nil {
			return err
		}

		// 4. Topic with an earlier unread non-delegated run (0..50) AND delegated run (50..120):
		//    earlier unread turn must NOT be swallowed (ReadSequence stays 0, ReadAhead records 50..120).
		prev50 := int64(50)
		if err := insertSession("topic-gap", "topic", model.Conversation{ID: "topic-gap", ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", UnreadSequence: 120}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "child-gap", SessionID: "topic-gap", ChatID: chat.ID, AgentID: agent.ID, Status: "completed", UnreadSequence: 120, PreviousUnreadSequence: &prev50, CreatedAt: now()}); err != nil {
			return err
		}
		if err := insertDeleg("topic-gap", "run-parent", "child-gap", "wake-ok"); err != nil {
			return err
		}

		// 5. Unknown child run: must stay unread for manual check.
		if err := insertSession("topic-unknown", "topic", model.Conversation{ID: "topic-unknown", ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", UnreadSequence: 130}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "child-unknown", SessionID: "topic-unknown", ChatID: chat.ID, AgentID: agent.ID, Status: "unknown", UnreadSequence: 130, PreviousUnreadSequence: &prev0, CreatedAt: now()}); err != nil {
			return err
		}
		if err := insertDeleg("topic-unknown", "run-parent", "child-unknown", "wake-ok"); err != nil {
			return err
		}

		// 6. Topic with delegated run (0..140) followed by a newer manual user run (140..160):
		//    only 0..140 clears, leaving 160 unread.
		if err := insertSession("topic-later-manual", "topic", model.Conversation{ID: "topic-later-manual", ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", UnreadSequence: 160}); err != nil {
			return err
		}
		if err := insertRun(model.Run{ID: "child-earlier", SessionID: "topic-later-manual", ChatID: chat.ID, AgentID: agent.ID, Status: "completed", UnreadSequence: 140, PreviousUnreadSequence: &prev0, CreatedAt: now()}); err != nil {
			return err
		}
		if err := insertDeleg("topic-later-manual", "run-parent", "child-earlier", "wake-ok"); err != nil {
			return err
		}

		// Failed wake must do nothing.
		if err := acknowledgeDelegationReceiptsTx(ctx, tx, model.Run{
			ID: "wake-failed", ChatID: chat.ID, Status: "failed", FinishedAt: wakeFinishedAt,
			DelegationReceipts: []model.DelegationReceipt{{RunID: "child-failwake", SessionID: "topic-failwake"}},
		}); err != nil {
			return err
		}
		// Completed wake acknowledges all linked children.
		return acknowledgeDelegationReceiptsTx(ctx, tx, model.Run{
			ID: "wake-ok", ChatID: chat.ID, Status: "completed", FinishedAt: wakeFinishedAt,
		})
	}); err != nil {
		t.Fatalf("seed and acknowledge: %v", err)
	}

	if c := loadConv("topic-failwake"); c.ReadSequence != 0 {
		t.Fatalf("failed wake must leave child unread: %+v", c)
	}
	if c := loadConv("topic-expiredreq"); c.ReadSequence != 100 || c.ReadAt != wakeFinishedMs {
		t.Fatalf("expired request + child run should clear contiguously with wake readAt: %+v (want readAt=%d)", c, wakeFinishedMs)
	}
	if c := loadConv("topic-manual"); c.ReadSequence != 110 || c.ManualUnreadSequence != 110 {
		t.Fatalf("manual unread must be preserved when wake completes: %+v", c)
	}
	if c := loadConv("topic-gap"); c.ReadSequence != 0 || len(c.ReadAhead) != 1 || c.ReadAhead[0] != (model.ReadRange{After: 50, Through: 120}) {
		t.Fatalf("earlier unread turn must remain unread with delegated range in readAhead: %+v", c)
	}
	if c := loadConv("topic-unknown"); c.ReadSequence != 0 {
		t.Fatalf("unknown child run must stay unread: %+v", c)
	}
	if c := loadConv("topic-later-manual"); c.ReadSequence != 140 || c.UnreadSequence != 160 {
		t.Fatalf("newer non-delegated turn must stay unread: %+v", c)
	}

	// Verify ChatDelegations exposes ReceiptCompletedAt only for completed wakes on non-unknown children.
	links, err := a.Store.ChatDelegations(ctx, "chat-main")
	if err != nil {
		t.Fatalf("ChatDelegations: %v", err)
	}
	bySession := map[string]model.DelegatedRun{}
	for _, d := range links.Outgoing["run-parent"] {
		bySession[d.SessionID] = d
	}
	if bySession["topic-failwake"].ReceiptCompletedAt != "" {
		t.Fatalf("failed wake must not set receiptCompletedAt: %+v", bySession["topic-failwake"])
	}
	if bySession["topic-unknown"].ReceiptCompletedAt != "" {
		t.Fatalf("unknown child must not set receiptCompletedAt: %+v", bySession["topic-unknown"])
	}
	if bySession["topic-expiredreq"].ReceiptCompletedAt != wakeFinishedAt {
		t.Fatalf("expected receiptCompletedAt=%q, got %+v", wakeFinishedAt, bySession["topic-expiredreq"])
	}

	// Verify startup reconciliation backfills pre-existing completed receipts and is idempotent.
	historicalWakeAt := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	historicalWakeMs := parseTimestampMs(historicalWakeAt)
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		prev0 := int64(0)
		sess := model.Session{ID: "topic-hist", ChatID: "chat-main", AgentID: agent.ID, Kind: "topic", Title: "Historical", CreatedAt: now()}
		act := model.Conversation{ID: "topic-hist", ChatID: "chat-main", AgentID: agent.ID, Kind: "topic", UnreadSequence: 200}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)`, sess.ID, sess.ChatID, "topic", store.JSON(sess), store.JSON(act)); err != nil {
			return err
		}
		wake := model.Run{ID: "wake-hist", SessionID: "sess-main", ChatID: "chat-main", AgentID: agent.ID, Status: "completed", CreatedAt: historicalWakeAt, FinishedAt: historicalWakeAt}
		if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)`, wake.ID, wake.SessionID, wake.ChatID, wake.AgentID, "cmd-wh", "h-wh", wake.Status, store.JSON(wake)); err != nil {
			return err
		}
		child := model.Run{ID: "child-hist", SessionID: "topic-hist", ChatID: "chat-main", AgentID: agent.ID, Status: "completed", UnreadSequence: 200, PreviousUnreadSequence: &prev0, CreatedAt: historicalWakeAt}
		if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)`, child.ID, child.SessionID, child.ChatID, child.AgentID, "cmd-ch", "h-ch", child.Status, store.JSON(child)); err != nil {
			return err
		}
		d := model.Delegation{ID: "topic-hist", ParentSessionID: "sess-main", ParentRunID: "run-parent", AgentID: agent.ID, ChatID: "chat-main", SessionID: "topic-hist", RunID: "child-hist", Turn: 1, AutoWake: true}
		if _, err := tx.Exec(`INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES(?,?,?,?,?)`, d.ID, d.ParentRunID, "k-hist", "h-hist", store.JSON(d)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
VALUES('dr-hist','topic-hist','sess-main','run-parent','child-hist','k-hist','h-hist',1,1,1,'wake-hist',?)`, historicalWakeAt)
		return err
	}); err != nil {
		t.Fatalf("seed historical receipt: %v", err)
	}

	if err := a.reconcileCompletedDelegationReceipts(ctx); err != nil {
		t.Fatalf("reconcileCompletedDelegationReceipts: %v", err)
	}
	if c := loadConv("topic-hist"); c.ReadSequence != 200 || c.ReadAt != historicalWakeMs {
		t.Fatalf("historical completed receipt should reconcile with wake finishedAt: %+v (want readAt=%d)", c, historicalWakeMs)
	}
	// Running reconciliation again must be a no-op (including for topic-gap whose range is already in readAhead).
	var seqBefore, seqAfter int64
	_ = a.Store.ReadDB().QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence),0) FROM events").Scan(&seqBefore)
	if err := a.reconcileCompletedDelegationReceipts(ctx); err != nil {
		t.Fatalf("reconcileCompletedDelegationReceipts second pass: %v", err)
	}
	_ = a.Store.ReadDB().QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence),0) FROM events").Scan(&seqAfter)
	if seqAfter != seqBefore {
		t.Fatalf("second reconcile emitted unexpected events: before=%d after=%d", seqBefore, seqAfter)
	}
}
