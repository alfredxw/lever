package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

func seedActiveRunForRecoveryTest(t *testing.T, a *App, run model.Run) (model.Session, model.Run) {
	t.Helper()
	ctx := t.Context()
	agent := model.Agent{ID: "agent-" + run.ID, Name: "Test Agent", CreatedAt: now(), UpdatedAt: now()}
	chat := model.Chat{ID: "chat-" + run.ID, AgentID: agent.ID, CreatedAt: now(), UpdatedAt: now()}
	session := model.Session{ID: "session-" + run.ID, ChatID: chat.ID, AgentID: agent.ID, Kind: "main", CreatedAt: now()}
	run.AgentID, run.ChatID, run.SessionID = agent.ID, chat.ID, session.ID
	if run.Operation == "" {
		run.Operation = "main"
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, agent.ID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		return store.InsertRun(tx, &run, "cmd-"+run.ID, "hash-"+run.ID)
	}); err != nil {
		t.Fatal(err)
	}
	return session, run
}

func TestRestartDoesNotResumeUserCancellation(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		pause        bool
		result       error
	}{
		{"stop", "interrupted", false, context.Canceled},
		{"pause", "paused", true, provider.ErrPaused},
		{"unconfirmed pause", "unknown", true, provider.ErrUnconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			session, run := seedActiveRunForRecoveryTest(t, a, model.Run{
				ID: "stopping", Status: "running", CanPause: true,
			})
			e := a.newExecution(run, session, model.Profile{}, "", model.Provider{Type: "codex"}, nil)
			a.mu.Lock()
			defer a.mu.Unlock()
			if err := e.stop(t.Context(), tc.pause); err != nil {
				t.Fatal(err)
			}
			// The update begins while the provider is still acknowledging the user's request.
			a.closed = true
			if err := e.suspend(t.Context()); err != nil {
				t.Fatal(err)
			}
			e.finalizeOutcome(tc.result)
			if e.run.Status != tc.status || e.run.ResumeAfterShutdown {
				t.Fatalf("status=%q resumeAfterShutdown=%v, want %q without automatic resume", e.run.Status, e.run.ResumeAfterShutdown, tc.status)
			}
		})
	}
}

func TestIsTransientStoreErrorRecognizesCantOpen(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "missing", "nested", "lever.db")
	db, err := sql.Open("sqlite", missingPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Ping()
	if err == nil {
		t.Fatal("expected SQLITE_CANTOPEN error")
	}
	if !isTransientStoreError(err) {
		t.Fatalf("expected SQLITE_CANTOPEN to be treated as transient, got %T: %v", err, err)
	}
	wrapped := fmt.Errorf("%w: %w", context.DeadlineExceeded, err)
	if !isTransientStoreError(wrapped) {
		t.Fatalf("expected wrapped SQLITE_CANTOPEN to remain transient: %v", wrapped)
	}
}

func TestTrackRetriesTransientOutcomePersistenceUntilRecovery(t *testing.T) {
	prevTimeout, prevRetry := finishWriteTimeout, finishRetryInterval
	finishWriteTimeout = 120 * time.Millisecond
	finishRetryInterval = 40 * time.Millisecond
	t.Cleanup(func() {
		finishWriteTimeout = prevTimeout
		finishRetryInterval = prevRetry
	})

	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Store.DB.Exec("PRAGMA busy_timeout=25"); err != nil {
		t.Fatal(err)
	}

	session, run := seedActiveRunForRecoveryTest(t, a, model.Run{
		ID:     "run-retry",
		Status: "running",
		Items: []model.Item{
			{ID: "tool-1", Kind: "tool", Status: "running", Title: "edit file"},
		},
	})
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		return store.SaveRequest(tx, model.Request{
			ID: "req-retry", RunID: run.ID, ChatID: run.ChatID, SessionID: run.SessionID,
			Kind: "approval", Status: "pending",
		})
	}); err != nil {
		t.Fatal(err)
	}

	// Hold an external SQLite write lock so the initial finish persistence fails
	// with SQLITE_BUSY and enters the background retry loop.
	blockerDB, err := store.OpenConnection(a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer blockerDB.Close()
	blockerTx, err := blockerDB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blockerTx.Rollback()

	e := a.newExecution(run, session, model.Profile{}, "", model.Provider{ID: "antigravity", Type: "antigravity"}, nil)
	a.mu.Lock()
	a.trackLocked(e, func() error {
		return errors.New("The Antigravity process serving this session exited unexpectedly")
	})
	a.mu.Unlock()

	deadline := time.Now().Add(2 * time.Second)
	for !e.isFinished() {
		if time.Now().After(deadline) {
			t.Fatal("execution did not finish runtime phase")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Wait past the first finishWriteTimeout attempt and verify the execution is
	// still tracked (not orphaned) and App.mu is not blocked.
	time.Sleep(220 * time.Millisecond)
	if got := a.RunningCount(); got != 1 {
		t.Fatalf("RunningCount while DB write is blocked = %d, want 1", got)
	}

	// Release the write lock; the retry loop should persist the original failure.
	if err := blockerTx.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for outcome persistence retry to succeed")
	}

	if got := a.RunningCount(); got != 0 {
		t.Fatalf("RunningCount after recovery = %d, want 0", got)
	}
	saved, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != "failed" {
		t.Fatalf("saved.Status = %q, want failed", saved.Status)
	}
	if saved.Error != "The Antigravity process serving this session exited unexpectedly" {
		t.Fatalf("saved.Error = %q", saved.Error)
	}
	if saved.FinishedAt == "" {
		t.Fatal("expected FinishedAt to be set")
	}
	if len(saved.Items) != 1 || saved.Items[0].Status != "failed" {
		t.Fatalf("expected running tool item to become failed, got %+v", saved.Items)
	}
	req, err := store.Get[model.Request](t.Context(), a.Store.DB, "SELECT data FROM requests WHERE id=?", "req-retry")
	if err != nil {
		t.Fatal(err)
	}
	if req.Status != "expired" {
		t.Fatalf("request status = %q, want expired", req.Status)
	}
	savedSession, err := store.Get[model.Session](t.Context(), a.Store.DB, "SELECT data FROM sessions WHERE id=?", session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !savedSession.QueuePaused {
		t.Fatal("expected session queue to pause after failed run")
	}
}

func TestStopPersistsFinishedExecutionWaitingForRetry(t *testing.T) {
	prevTimeout, prevRetry := finishWriteTimeout, finishRetryInterval
	finishWriteTimeout = 100 * time.Millisecond
	finishRetryInterval = 10 * time.Second // Long enough to prove Stop triggers immediate persistence.
	t.Cleanup(func() {
		finishWriteTimeout = prevTimeout
		finishRetryInterval = prevRetry
	})

	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Store.DB.Exec("PRAGMA busy_timeout=25"); err != nil {
		t.Fatal(err)
	}

	session, run := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "run-stop-retry", Status: "running"})
	blockerDB, err := store.OpenConnection(a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer blockerDB.Close()
	blockerTx, err := blockerDB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blockerTx.Rollback()

	e := a.newExecution(run, session, model.Profile{}, "", model.Provider{ID: "antigravity", Type: "antigravity"}, nil)
	a.mu.Lock()
	a.trackLocked(e, func() error { return errors.New("process exited unexpectedly") })
	a.mu.Unlock()

	time.Sleep(220 * time.Millisecond)
	if !e.isFinished() || a.RunningCount() != 1 {
		t.Fatalf("expected finished execution waiting for retry, finished=%v running=%d", e.isFinished(), a.RunningCount())
	}
	if err := a.Pause(t.Context(), run.ID); err == nil {
		t.Fatal("expected Pause on already-finished execution to return conflict")
	}

	if err := blockerTx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(t.Context(), run.ID); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	select {
	case <-e.done:
	case <-time.After(time.Second):
		t.Fatal("expected Stop to retire retry loop immediately")
	}

	saved, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != "failed" || saved.Error != "process exited unexpectedly" {
		t.Fatalf("saved = %+v, want failed with original error", saved)
	}
}

func TestStopReconcilesOrphanedActiveRun(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	session, run := seedActiveRunForRecoveryTest(t, a, model.Run{
		ID:       "run-orphan",
		Status:   "running",
		CanSteer: true,
		Items: []model.Item{
			{ID: "tool-1", Kind: "tool", Status: "running", Title: "edit file"},
			{ID: "sub-1", Kind: "subagent", Status: "running", Title: "research"},
			{ID: "steer-inflight", Kind: "user", Status: "running"},
		},
	})
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if err := store.SaveRequest(tx, model.Request{
			ID: "req-orphan", RunID: run.ID, ChatID: run.ChatID, SessionID: run.SessionID,
			Kind: "question", Status: "pending",
		}); err != nil {
			return err
		}
		queuedSteer := model.Run{
			ID: "steer-queued", AgentID: run.AgentID, ChatID: run.ChatID, SessionID: run.SessionID,
			Operation: "main", Status: "queued", Delivery: "steer", SteerRunID: run.ID,
		}
		if err := store.InsertRun(tx, &queuedSteer, "cmd-sq", "hash-sq"); err != nil {
			return err
		}
		inflightSteer := model.Run{
			ID: "steer-inflight", AgentID: run.AgentID, ChatID: run.ChatID, SessionID: run.SessionID,
			Operation: "main", Status: "steering", Delivery: "steer", SteerRunID: run.ID,
		}
		return store.InsertRun(tx, &inflightSteer, "cmd-si", "hash-si")
	}); err != nil {
		t.Fatal(err)
	}

	// There is no live entry in a.active, yet Stop must reconcile the orphaned run.
	if err := a.Stop(t.Context(), run.ID); err != nil {
		t.Fatalf("Stop on orphaned run failed: %v", err)
	}

	saved, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != "interrupted" || saved.FinishedAt == "" || saved.Error == "" || saved.CanSteer {
		t.Fatalf("unexpected reconciled run: %+v", saved)
	}
	if saved.Items[0].Status != "interrupted" || saved.Items[1].Status != "unknown" || saved.Items[2].Status != "unknown" {
		t.Fatalf("unexpected item statuses: %+v", saved.Items)
	}
	req, err := store.Get[model.Request](t.Context(), a.Store.DB, "SELECT data FROM requests WHERE id=?", "req-orphan")
	if err != nil {
		t.Fatal(err)
	}
	if req.Status != "expired" {
		t.Fatalf("expected pending request to expire, got %q", req.Status)
	}
	qs, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", "steer-queued")
	if err != nil {
		t.Fatal(err)
	}
	if qs.SteerRunID != "" || qs.Delivery != "queue" {
		t.Fatalf("expected queued steer to be released, got %+v", qs)
	}
	is, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", "steer-inflight")
	if err != nil {
		t.Fatal(err)
	}
	if is.Status != "steered" {
		t.Fatalf("expected inflight steer to become steered, got %+v", is)
	}
	savedSession, err := store.Get[model.Session](t.Context(), a.Store.DB, "SELECT data FROM sessions WHERE id=?", session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !savedSession.QueuePaused {
		t.Fatal("expected session queue to be paused")
	}

	// Unknown runs must still require explicit Resolve rather than Stop.
	_, unknownRun := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "run-unknown", Status: "unknown"})
	if err := a.Stop(t.Context(), unknownRun.ID); err == nil {
		t.Fatal("expected Stop on unknown run to return conflict")
	}

	// Already completed runs remain untouched by Stop.
	_, completedRun := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "run-done", Status: "completed", FinishedAt: now()})
	if err := a.Stop(t.Context(), completedRun.ID); err != nil {
		t.Fatalf("Stop on completed run failed: %v", err)
	}
	reloadedDone, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", completedRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedDone.Status != "completed" {
		t.Fatalf("completed run mutated to %q", reloadedDone.Status)
	}
}

func TestTrackShutdownDoesNotHangWhenOutcomePersistenceFails(t *testing.T) {
	prevTimeout, prevRetry := finishWriteTimeout, finishRetryInterval
	finishWriteTimeout = 80 * time.Millisecond
	finishRetryInterval = 10 * time.Second
	t.Cleanup(func() {
		finishWriteTimeout = prevTimeout
		finishRetryInterval = prevRetry
	})

	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Store.DB.Exec("PRAGMA busy_timeout=25"); err != nil {
		t.Fatal(err)
	}

	session, run := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "run-shutdown", Status: "running"})
	blockerDB, err := store.OpenConnection(a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer blockerDB.Close()
	blockerTx, err := blockerDB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blockerTx.Rollback()

	e := a.newExecution(run, session, model.Profile{}, "", model.Provider{ID: "antigravity", Type: "antigravity"}, nil)
	a.mu.Lock()
	a.trackLocked(e, func() error { return errors.New("process exited") })
	a.mu.Unlock()

	time.Sleep(150 * time.Millisecond)
	done := make(chan struct{})
	go func() {
		a.Shutdown()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown hung while outcome persistence was failing")
	}
	if got := a.RunningCount(); got != 0 {
		t.Fatalf("RunningCount after Shutdown = %d, want 0", got)
	}
}
