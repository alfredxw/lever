package app

import (
	"database/sql"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func seedSyncTestSession(t *testing.T, a *App, agentID, chatID, sessID string, act model.Conversation) {
	t.Helper()
	err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, _ = tx.Exec(`INSERT OR IGNORE INTO agents(id,data) VALUES(?,?)`, agentID, store.JSON(model.Agent{ID: agentID, Name: agentID}))
		_, _ = tx.Exec(`INSERT OR IGNORE INTO chats(id,agent_id,data) VALUES(?,?,?)`, chatID, agentID, store.JSON(model.Chat{
			ID:        chatID,
			AgentID:   agentID,
			Title:     chatID,
			CreatedAt: time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano),
			UpdatedAt: time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano),
		}))
		act.ID = sessID
		act.ChatID = chatID
		act.AgentID = agentID
		if act.Kind == "" {
			act.Kind = "topic"
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)`,
			sessID, chatID, act.Kind,
			store.JSON(model.Session{ID: sessID, ChatID: chatID, AgentID: agentID, Kind: act.Kind, Title: act.Title}),
			store.JSON(act),
		)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAtomicClearAndSyncMutationsOrdering(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	seedSyncTestSession(t, a, "ag-1", "ch-1", "sess-unread", model.Conversation{
		Title:          "Unread Done Task",
		UnreadSequence: 12,
		MessageAt:      time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano),
	})
	seedSyncTestSession(t, a, "ag-1", "ch-1", "sess-manual", model.Conversation{
		Title:                "Manual Unread",
		UnreadSequence:       15,
		ReadSequence:         15,
		ManualUnreadSequence: 15,
		MessageAt:            time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano),
	})
	seedSyncTestSession(t, a, "ag-1", "ch-1", "sess-pinned", model.Conversation{
		Title:          "Pinned Task",
		UnreadSequence: 20,
		ReadSequence:   20,
		PinnedAt:       1700000000000,
		MessageAt:      time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano),
	})

	// 1. Clearing an ordinary unread session atomically advances readSequence + clearedSequence.
	res, err := a.MarkSessionsClearedDetailed(ctx, []model.ClearMark{
		{SessionID: "sess-unread", Sequence: 12},
		{SessionID: "sess-manual", Sequence: 15},
		{SessionID: "sess-pinned", Sequence: 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Applied) != 1 || res.Applied[0] != "sess-unread" {
		t.Fatalf("expected sess-unread applied, got %+v", res)
	}
	if len(res.Rejected) != 2 {
		t.Fatalf("expected 2 rejections, got %+v", res.Rejected)
	}
	rejByID := map[string]string{}
	for _, r := range res.Rejected {
		rejByID[r.SessionID] = r.Reason
	}
	if rejByID["sess-manual"] != "manual_unread" || rejByID["sess-pinned"] != "pinned" {
		t.Fatalf("unexpected rejection reasons: %+v", rejByID)
	}
	gotUnread, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess-unread'")
	if err != nil {
		t.Fatal(err)
	}
	if gotUnread.ClearedSequence != 12 || gotUnread.ReadSequence != 12 || gotUnread.ReadAt <= 0 {
		t.Fatalf("expected atomic clear+read on sess-unread, got %+v", gotUnread)
	}

	// 2. ApplySyncMutations with MarkRead:true atomically overrides manualUnreadSequence and clears.
	scope := model.SharedScope{HubID: "h1", SpaceID: "s1"}
	mutResp, err := a.ApplySyncMutations(ctx, scope, "phone-1", []model.SyncMutation{
		{ID: 1, Kind: "clear", SessionID: "sess-manual", Sequence: 15, MarkRead: true},
		{ID: 2, Kind: "clear", SessionID: "sess-pinned", Sequence: 20, MarkRead: true},
		{ID: 3, Kind: "restore", SessionID: "sess-unread"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mutResp.LastMutationID != 3 || len(mutResp.Results) != 3 {
		t.Fatalf("unexpected mutation response: %+v", mutResp)
	}
	if mutResp.Results[0].Status != "applied" || mutResp.Results[1].Status != "rejected" || mutResp.Results[1].Reason != "pinned" || mutResp.Results[2].Status != "applied" {
		t.Fatalf("unexpected per-mutation results: %+v", mutResp.Results)
	}
	gotManual, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess-manual'")
	if err != nil {
		t.Fatal(err)
	}
	if gotManual.ClearedSequence != 15 || gotManual.ManualUnreadSequence != 0 {
		t.Fatalf("expected MarkRead clear to clear manualUnreadSequence, got %+v", gotManual)
	}

	// 3. Replaying an older mutation ID (e.g. delayed offline dropbox delivery of id=1)
	// must NOT overwrite newer state (sess-unread was restored at id=3, so an old clear at id=2 is ignored).
	replayResp, err := a.ApplySyncMutations(ctx, scope, "phone-1", []model.SyncMutation{
		{ID: 2, Kind: "clear", SessionID: "sess-unread", Sequence: 12, MarkRead: true},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if replayResp.LastMutationID != 3 {
		t.Fatalf("expected lastMutationId preserved at 3, got %+v", replayResp)
	}
	gotUnreadAfterReplay, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess-unread'")
	if err != nil {
		t.Fatal(err)
	}
	if gotUnreadAfterReplay.ClearedSequence != 0 {
		t.Fatalf("stale mutation id<=lastMutationId must not re-clear restored session: %+v", gotUnreadAfterReplay)
	}
}

func TestHostAutoClearSweepRespectsProtectionAndOpenTabs(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	// Configure 10-minute auto-clear.
	if _, err := a.SaveTaskReminderSettings(ctx, model.TaskReminderSettings{
		SidebarAutoClearMinutes: new(10),
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	oldTime := now.Add(-20 * time.Minute)
	recentTime := now.Add(-2 * time.Minute)

	seedSyncTestSession(t, a, "ag-1", "ch-auto", "sess-due", model.Conversation{
		Title:          "Old Idle Read",
		UnreadSequence: 5,
		ReadSequence:   5,
		ReadAt:         oldTime.UnixMilli(),
		FinishedAt:     oldTime.Format(time.RFC3339Nano),
		MessageAt:      oldTime.Format(time.RFC3339Nano),
	})
	seedSyncTestSession(t, a, "ag-1", "ch-auto", "sess-open-tab", model.Conversation{
		Title:          "Old But Open In Desktop",
		UnreadSequence: 6,
		ReadSequence:   6,
		ReadAt:         oldTime.UnixMilli(),
		FinishedAt:     oldTime.Format(time.RFC3339Nano),
		MessageAt:      oldTime.Format(time.RFC3339Nano),
	})
	seedSyncTestSession(t, a, "ag-1", "ch-auto", "sess-recent", model.Conversation{
		Title:          "Recently Read",
		UnreadSequence: 7,
		ReadSequence:   7,
		ReadAt:         recentTime.UnixMilli(),
		FinishedAt:     oldTime.Format(time.RFC3339Nano),
		MessageAt:      oldTime.Format(time.RFC3339Nano),
	})
	seedSyncTestSession(t, a, "ag-1", "ch-auto", "sess-unread-old", model.Conversation{
		Title:          "Old Unread",
		UnreadSequence: 8,
		ReadSequence:   0,
		FinishedAt:     oldTime.Format(time.RFC3339Nano),
		MessageAt:      oldTime.Format(time.RFC3339Nano),
	})
	seedSyncTestSession(t, a, "ag-1", "ch-auto", "sess-pinned-old", model.Conversation{
		Title:          "Old Pinned",
		UnreadSequence: 9,
		ReadSequence:   9,
		ReadAt:         oldTime.UnixMilli(),
		PinnedAt:       oldTime.UnixMilli(),
		MessageAt:      oldTime.Format(time.RFC3339Nano),
	})

	a.SetDesktopPresenceWithSessions(true, []string{"sess-open-tab"})

	cleared, err := a.RunAutoClearSweep(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if cleared != 1 {
		t.Fatalf("expected exactly 1 session auto-cleared, got %d", cleared)
	}
	checkCleared := func(id string, wantCleared bool) {
		t.Helper()
		c, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", id)
		if err != nil {
			t.Fatal(err)
		}
		gotCleared := c.ClearedSequence > 0 && c.UnreadSequence <= c.ClearedSequence
		if gotCleared != wantCleared {
			t.Fatalf("session %s cleared=%v, want %v (conv=%+v)", id, gotCleared, wantCleared, c)
		}
	}
	checkCleared("sess-due", true)
	checkCleared("sess-open-tab", false)
	checkCleared("sess-recent", false)
	checkCleared("sess-unread-old", false)
	checkCleared("sess-pinned-old", false)
}

func TestSyncDelayedClearKeepsNewReplyUnread(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()
	seedSyncTestSession(t, a, "a", "chat", "topic", model.Conversation{UnreadSequence: 13, ReadSequence: 11})
	// The phone cleared at 12 while offline. A new reply arrived before delivery.
	m := model.SyncMutation{ID: 7, Kind: "clear", Sequence: 12, SessionID: "topic", MarkRead: true}
	for range 2 {
		resp, err := a.ApplySyncMutations(ctx, model.SharedScope{}, "phone", []model.SyncMutation{m}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp.LastMutationID != 7 || len(resp.Results) != 1 || resp.Results[0].Status != "rejected" || resp.Results[0].Reason != "new_activity" {
			t.Fatalf("stale clear receipt: %+v", resp)
		}
	}
	got, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='topic'")
	if err != nil || got.ClearedSequence != 0 || got.ReadSequence != 11 || got.UnreadSequence != 13 {
		t.Fatalf("new reply changed: %+v, err=%v", got, err)
	}
}

func TestHostAutoClearBacklogAndWatch(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()
	// Advance only the sweep clock so the background timer cannot clear our fixture.
	now := time.Now().UTC()
	seedSyncTestSession(t, a, "ag", "ch", "watched", model.Conversation{UnreadSequence: 5, ReadSequence: 5, MessageAt: now.Format(time.RFC3339Nano)})
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO automations(id,state,data) VALUES('watch','active','{"destination":{"mode":"session","sessionId":"watched"}}')`); err != nil {
			return err
		}
		_, err := tx.Exec(`WITH RECURSIVE backlog(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM backlog WHERE n<?)
INSERT INTO sessions(id,chat_id,kind,data,activity)
SELECT 'old-'||n,'ch','topic',json_set(data,'$.id','old-'||n),json_set(activity,'$.id','old-'||n)
FROM sessions,backlog WHERE id='watched'`, maxClearMarks+1)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveTaskReminderSettings(ctx, model.TaskReminderSettings{SidebarAutoClearMinutes: new(10)}); err != nil {
		t.Fatal(err)
	}
	cleared, err := a.RunAutoClearSweep(ctx, now.Add(time.Hour))
	if err != nil || cleared != maxClearMarks+1 {
		t.Fatalf("backlog cleared=%d err=%v", cleared, err)
	}
	got, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='watched'")
	if err != nil || got.ClearedSequence != 0 {
		t.Fatalf("watched session was cleared: %+v %v", got, err)
	}
}

func TestManualClearAllowsProtectedAttentionAndExcludesArchivedAutomations(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	now := time.Now().UTC()
	oldTime := now.Add(-30 * time.Minute)
	seedSyncTestSession(t, a, "ag-1", "ch-1", "sess-active-notice", model.Conversation{
		Title:          "Active Automation Notice",
		UnreadSequence: 10,
		ReadSequence:   10,
		ReadAt:         oldTime.UnixMilli(),
		FinishedAt:     oldTime.Format(time.RFC3339Nano),
		MessageAt:      oldTime.Format(time.RFC3339Nano),
	})
	seedSyncTestSession(t, a, "ag-1", "ch-1", "sess-archived-notice", model.Conversation{
		Title:          "Archived Watch Notice",
		UnreadSequence: 11,
		ReadSequence:   11,
		ReadAt:         oldTime.UnixMilli(),
		FinishedAt:     oldTime.Format(time.RFC3339Nano),
		MessageAt:      oldTime.Format(time.RFC3339Nano),
	})

	runWithActionNotice := func(id, sessionID, automationID string, pos int) string {
		return store.JSON(model.Run{
			ID:           id,
			SessionID:    sessionID,
			ChatID:       "ch-1",
			AgentID:      "ag-1",
			AutomationID: automationID,
			Status:       "completed",
			CreatedAt:    oldTime.Format(time.RFC3339Nano),
			FinishedAt:   oldTime.Format(time.RFC3339Nano),
			Notifications: []model.ScriptNotification{{
				ID:       "n-" + id,
				Title:    "Action needed",
				Severity: "info",
				Actions:  []model.NotificationAction{{ID: "a1", Label: "Approve"}},
			}},
		})
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, spec := range []struct {
			autoID, state, arID, runID, sessID string
			pos                                int
		}{
			{"auto-active", "active", "ar-active", "run-active", "sess-active-notice", 1},
			{"auto-archived", "archived", "ar-archived", "run-archived", "sess-archived-notice", 2},
		} {
			if _, err := tx.Exec(`INSERT INTO automations(id,state,data) VALUES(?,?,?)`,
				spec.autoID, spec.state, `{"id":"`+spec.autoID+`","name":"`+spec.autoID+`"}`); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data)
VALUES(?,?,?,?,?,?,?,?)`,
				spec.runID, spec.sessID, "ch-1", "ag-1", "cmd-"+spec.runID, "hash-"+spec.runID, "completed",
				runWithActionNotice(spec.runID, spec.sessID, spec.autoID, spec.pos)); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,event_count,run_id,status,done,error)
VALUES(?,?,?,'schedule',?,0,?,'',0,'')`,
				spec.arID, spec.autoID, spec.autoID, oldTime.Format(time.RFC3339Nano), spec.runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. ProtectedAttentionSessionsTx includes only non-archived automations.
	ov, err := a.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	convByID := map[string]model.Conversation{}
	for _, c := range ov.Conversations {
		convByID[c.ID] = c
	}
	if !convByID["sess-active-notice"].ProtectedAttention {
		t.Fatalf("expected active automation session to carry ProtectedAttention, got %+v", convByID["sess-active-notice"])
	}
	if convByID["sess-archived-notice"].ProtectedAttention {
		t.Fatalf("archived automation must not stamp ProtectedAttention, got %+v", convByID["sess-archived-notice"])
	}

	// 2. Background auto-clear skips active-automation attention, but sweeps archived-watch session.
	if _, err := a.SaveTaskReminderSettings(ctx, model.TaskReminderSettings{
		SidebarAutoClearMinutes: new(10),
	}); err != nil {
		t.Fatal(err)
	}
	cleared, err := a.RunAutoClearSweep(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if cleared != 1 {
		t.Fatalf("expected only archived-watch session auto-cleared, got %d", cleared)
	}
	gotActive, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess-active-notice'")
	if err != nil || gotActive.ClearedSequence != 0 {
		t.Fatalf("active automation session should be protected from background auto-clear: %+v %v", gotActive, err)
	}
	gotArchived, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess-archived-notice'")
	if err != nil || gotArchived.ClearedSequence != 11 {
		t.Fatalf("archived automation session should be auto-cleared: %+v %v", gotArchived, err)
	}

	// 3. Explicit manual clear MUST succeed even when ProtectedAttention is true.
	res, err := a.MarkSessionsClearedDetailed(ctx, []model.ClearMark{
		{SessionID: "sess-active-notice", Sequence: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Applied) != 1 || res.Applied[0] != "sess-active-notice" || len(res.Rejected) != 0 {
		t.Fatalf("expected manual clear to succeed on protectedAttention session, got %+v", res)
	}
	gotActiveAfter, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id='sess-active-notice'")
	if err != nil || gotActiveAfter.ClearedSequence != 10 {
		t.Fatalf("expected sess-active-notice clearedSequence=10, got %+v %v", gotActiveAfter, err)
	}
}
