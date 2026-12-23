package app

import (
	"testing"

	"lever/internal/model"
	"lever/internal/store"
)

func TestUpdateRuntimeCoalescesContextAndSkipsInternalBroadcast(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	session, run := seedActiveRunForRecoveryTest(t, a, model.Run{
		ID:        "run-runtime-batch",
		Status:    "running",
		CreatedAt: now(),
	})
	e := &execution{
		app:     a,
		ctx:     t.Context(),
		run:     run,
		session: session,
	}

	countEvents := func(eventType string) int {
		t.Helper()
		var n int
		if err := a.Store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM events WHERE json_extract(data,'$.type')=?",
			eventType,
		).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// 1. Internal-only flags persist immediately to SQLite without broadcasting any event.
	if err := e.UpdateRuntime(func(s *model.SessionRuntime) {
		s.MemoryInjected = true
		s.PromptedAt = "2026-12-22T00:00:00Z"
	}); err != nil {
		t.Fatal(err)
	}
	if got := countEvents("session-runtime"); got != 0 {
		t.Fatalf("expected 0 events for internal-only runtime update, got %d", got)
	}
	stored, err := store.Get[model.Session](t.Context(), a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", session.ID)
	if err != nil || stored.Runtime == nil || !stored.Runtime.MemoryInjected || stored.Runtime.PromptedAt == "" {
		t.Fatalf("expected internal runtime fields persisted immediately, got %+v err=%v", stored.Runtime, err)
	}

	// 2. Repeated high-frequency Context updates coalesce in memory with 0 immediate SQLite writes/events.
	for i := int64(1); i <= 5; i++ {
		used := i * 10000
		if err := e.UpdateRuntime(func(s *model.SessionRuntime) {
			s.Context = &model.ContextUsage{
				Used:                 used,
				Window:               200000,
				PromptCacheExpiresAt: 1893456000000 + i*1000,
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	if got := countEvents("session-runtime"); got != 0 {
		t.Fatalf("expected 0 immediate events during context updates, got %d", got)
	}
	if !e.runtimeDirty || !e.runtimeEventPending {
		t.Fatalf("expected runtimeDirty + runtimeEventPending set")
	}

	// 3. pollItems before checkpointInterval does not flush; once checkpointInterval elapses it flushes once.
	if err := e.pollItems(e.runtimeDirtyAt.Add(checkpointInterval / 2)); err != nil {
		t.Fatal(err)
	}
	if got := countEvents("session-runtime"); got != 0 {
		t.Fatalf("expected 0 events before checkpointInterval, got %d", got)
	}
	if err := e.pollItems(e.runtimeDirtyAt.Add(checkpointInterval)); err != nil {
		t.Fatal(err)
	}
	if got := countEvents("session-runtime"); got != 1 {
		t.Fatalf("expected 1 coalesced session-runtime event after checkpointInterval, got %d", got)
	}
	if e.runtimeDirty || e.runtimeEventPending {
		t.Fatalf("expected dirty flags cleared after flush")
	}

	stored, err = store.Get[model.Session](t.Context(), a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", session.ID)
	if err != nil || stored.Runtime == nil || stored.Runtime.Context == nil || stored.Runtime.Context.Used != 50000 {
		t.Fatalf("expected latest coalesced context persisted, got %+v err=%v", stored.Runtime, err)
	}

	// Verify emitted event carries AgentID.
	var eventAgentID string
	if err := a.Store.ReadDB().QueryRow(
		"SELECT coalesce(json_extract(data,'$.agentId'),'') FROM events WHERE json_extract(data,'$.type')='session-runtime' ORDER BY sequence DESC LIMIT 1",
	).Scan(&eventAgentID); err != nil {
		t.Fatal(err)
	}
	if eventAgentID != session.AgentID {
		t.Fatalf("expected session-runtime event agentId=%q, got %q", session.AgentID, eventAgentID)
	}

	// 4. Urgent Goal update persists and broadcasts immediately.
	if err := e.UpdateRuntime(func(s *model.SessionRuntime) {
		s.Goal = &model.SessionGoal{Objective: "ship plan B", Status: "active"}
	}); err != nil {
		t.Fatal(err)
	}
	if got := countEvents("session-runtime"); got != 2 {
		t.Fatalf("expected immediate event for Goal update, got %d", got)
	}

	// 5. Pending Context update flushes atomically inside persistOutcome even before 2s.
	if err := e.UpdateRuntime(func(s *model.SessionRuntime) {
		s.Context = &model.ContextUsage{Used: 77000, Window: 200000}
	}); err != nil {
		t.Fatal(err)
	}
	e.run.Status = "completed"
	e.run.FinishedAt = now()
	if _, err := e.persistOutcome(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := countEvents("session-runtime"); got != 3 {
		t.Fatalf("expected pending context flushed in persistOutcome, got %d", got)
	}
	stored, err = store.Get[model.Session](t.Context(), a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", session.ID)
	if err != nil || stored.Runtime == nil || stored.Runtime.Context == nil || stored.Runtime.Context.Used != 77000 {
		t.Fatalf("expected final context persisted in persistOutcome, got %+v err=%v", stored.Runtime, err)
	}
}

func TestContextResetEmitsDedicatedEventWithAgentID(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	session, _ := seedActiveRunForRecoveryTest(t, a, model.Run{
		ID:         "run-ctx-reset",
		Status:     "completed",
		CreatedAt:  now(),
		FinishedAt: now(),
	})
	res, err := a.ResetSessionContext(t.Context(), session.ID, model.ContextResetInput{})
	if err != nil {
		t.Fatal(err)
	}
	var evType, evAgentID string
	if err := a.Store.ReadDB().QueryRow(
		"SELECT json_extract(data,'$.type'), coalesce(json_extract(data,'$.agentId'),'') FROM events ORDER BY sequence DESC LIMIT 1",
	).Scan(&evType, &evAgentID); err != nil {
		t.Fatal(err)
	}
	if evType != "session-context-reset" || evAgentID != session.AgentID {
		t.Fatalf("ResetSessionContext emitted type=%q agentId=%q, want session-context-reset / %q", evType, evAgentID, session.AgentID)
	}

	if _, err := a.UndoSessionContextReset(t.Context(), session.ID, res.Reset.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.ReadDB().QueryRow(
		"SELECT json_extract(data,'$.type'), coalesce(json_extract(data,'$.agentId'),'') FROM events ORDER BY sequence DESC LIMIT 1",
	).Scan(&evType, &evAgentID); err != nil {
		t.Fatal(err)
	}
	if evType != "session-context-reset" || evAgentID != session.AgentID {
		t.Fatalf("UndoSessionContextReset emitted type=%q agentId=%q, want session-context-reset / %q", evType, evAgentID, session.AgentID)
	}
}
