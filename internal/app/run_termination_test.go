package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func seedAfterFinishAutomation(t *testing.T, a *App, label string) (model.Agent, model.Chat, model.Session, model.Automation) {
	t.Helper()
	ctx := t.Context()
	conn, err := a.SaveProvider(ctx, ProviderInput{
		Provider: model.Provider{
			PluginID:       "lever.codex",
			ContributionID: "codex",
			Type:           "codex",
			Name:           "Codex " + label,
			Enabled:        true,
		},
	})
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "Auto Agent " + label,
		Profile: model.Profile{
			Provider: conn.ID,
			Scope:    model.Scope{Roots: []model.Root{{ID: "r-" + label, Path: t.TempDir()}}, PrimaryRootID: "r-" + label},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}
	chat, err := a.CreateChat(ctx, agent.ID, "Auto Chat "+label)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	sess := model.Session{
		ID:        "sess-af-" + label,
		ChatID:    chat.ID,
		AgentID:   agent.ID,
		Kind:      "main",
		Scope:     agent.Profile.Scope,
		Selection: profileRuntimeSelection(agent.Profile),
		CreatedAt: now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)`,
			sess.ID, chat.ID, sess.Kind, store.JSON(sess), `{"unreadSequence":1,"readSequence":1}`)
		return err
	}); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	plan, err := a.SaveAutomation(ctx, "", model.AutomationInput{
		Name:         "Watch " + label,
		Prompt:       "Check " + label,
		SessionBound: true,
		Destination:  model.AutomationDestination{Mode: "session", SessionID: sess.ID},
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{IntervalMinutes: 5, AfterFinish: true, ExpiresAt: time.Now().Unix() + 3600},
		},
	})
	if err != nil {
		t.Fatalf("SaveAutomation: %v", err)
	}
	return agent, chat, sess, plan
}

func seedAutomationRunRow(t *testing.T, a *App, plan model.Automation, sess model.Session, run model.Run) model.Run {
	t.Helper()
	ctx := t.Context()
	run.SessionID = sess.ID
	run.ChatID = sess.ChatID
	run.AgentID = sess.AgentID
	run.AutomationID = plan.ID
	if run.Operation == "" {
		run.Operation = "main"
	}
	if run.CreatedAt == "" {
		run.CreatedAt = now()
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := store.InsertRun(tx, &run, "cmd-"+run.ID, "hash-"+run.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,run_id,status,work_item,done)
VALUES(?,?,?,'schedule',?,?,?,0,0)`, "ar-"+run.ID, plan.ID, plan.Name, now(), run.ID, run.Status); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE automations SET next_at=NULL WHERE id=?", plan.ID)
		return err
	}); err != nil {
		t.Fatalf("seedAutomationRunRow(%s): %v", run.ID, err)
	}
	return run
}

func requireAutomationNextAtScheduled(t *testing.T, a *App, planID, label string) {
	t.Helper()
	plan, err := getAutomation(t.Context(), a.Store.ReadDB(), planID)
	if err != nil {
		t.Fatalf("%s: getAutomation: %v", label, err)
	}
	if plan.NextAt <= time.Now().Unix() {
		t.Fatalf("%s: expected afterFinish next_at > now, got %d", label, plan.NextAt)
	}
}

func TestAfterFinishAutomationRescheduledOnAllTerminationPaths(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// 1. Resolve on unknown run: finalizes running items, expires pending request, reschedules afterFinish.
	_, _, sess1, plan1 := seedAfterFinishAutomation(t, a, "resolve")
	run1 := seedAutomationRunRow(t, a, plan1, sess1, model.Run{
		ID:       "run-resolve",
		Status:   "unknown",
		CanSteer: true,
		Items:    []model.Item{{ID: "t1", Kind: "tool", Status: "running", Title: "check"}},
	})
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.SaveRequest(tx, model.Request{
			ID: "req-resolve", RunID: run1.ID, ChatID: run1.ChatID, SessionID: run1.SessionID,
			Kind: "approval", Status: "pending",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Resolve(ctx, run1.ID); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	saved1, err := store.Get[model.Run](ctx, a.Store.ReadDB(), "SELECT data FROM runs WHERE id=?", run1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved1.Status != "interrupted" || saved1.CanSteer || len(saved1.Items) != 1 || saved1.Items[0].Status != "interrupted" {
		t.Fatalf("Resolve did not finalize run items cleanly: %+v", saved1)
	}
	req1, err := store.Get[model.Request](ctx, a.Store.ReadDB(), "SELECT data FROM requests WHERE id=?", "req-resolve")
	if err != nil || req1.Status != "expired" {
		t.Fatalf("Resolve did not expire pending request: %+v err=%v", req1, err)
	}
	requireAutomationNextAtScheduled(t, a, plan1.ID, "Resolve")

	// 2. reconcileOrphanedRunLocked via Stop on orphaned active run.
	_, _, sess2, plan2 := seedAfterFinishAutomation(t, a, "orphan")
	run2 := seedAutomationRunRow(t, a, plan2, sess2, model.Run{ID: "run-orphan-af", Status: "running"})
	if err := a.Stop(ctx, run2.ID); err != nil {
		t.Fatalf("Stop orphan: %v", err)
	}
	requireAutomationNextAtScheduled(t, a, plan2.ID, "reconcileOrphanedRunLocked")

	// 3. QueueAction("remove") on queued automation run.
	_, _, sess3, plan3 := seedAfterFinishAutomation(t, a, "queue-rm")
	run3 := seedAutomationRunRow(t, a, plan3, sess3, model.Run{ID: "run-queued-af", Status: "queued"})
	if err := a.QueueAction(ctx, run3.ID, "remove", ""); err != nil {
		t.Fatalf("QueueAction remove: %v", err)
	}
	requireAutomationNextAtScheduled(t, a, plan3.ID, "QueueAction remove")

	// 4. Stop on paused run (stopInactiveLocked -> finishPausedRun).
	_, _, sess4, plan4 := seedAfterFinishAutomation(t, a, "stop-paused")
	run4 := seedAutomationRunRow(t, a, plan4, sess4, model.Run{ID: "run-paused-stop-af", Status: "paused"})
	if err := a.Stop(ctx, run4.ID); err != nil {
		t.Fatalf("Stop paused: %v", err)
	}
	requireAutomationNextAtScheduled(t, a, plan4.ID, "Stop paused")

	// 5. MarkSessionsCleared on paused run (MarkSessionsCleared -> finishPausedRun).
	_, _, sess5, plan5 := seedAfterFinishAutomation(t, a, "clear-paused")
	_ = seedAutomationRunRow(t, a, plan5, sess5, model.Run{ID: "run-paused-clear-af", Status: "paused"})
	if err := a.MarkSessionsCleared(ctx, []model.ClearMark{{SessionID: sess5.ID, Sequence: 10}}); err != nil {
		t.Fatalf("MarkSessionsCleared: %v", err)
	}
	requireAutomationNextAtScheduled(t, a, plan5.ID, "MarkSessionsCleared paused")
}

func TestAfterFinishDeferredDuringAutoRetryAndRescheduledOnCancel(t *testing.T) {
	restoreDelays := SetAutoRetryDelaysForTest([]time.Duration{time.Hour}, time.Hour)
	defer restoreDelays()

	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	agent, _, sess, plan := seedAfterFinishAutomation(t, a, "autoretry")
	run := seedAutomationRunRow(t, a, plan, sess, model.Run{
		ID:        "run-af-transient",
		Status:    "failed",
		Error:     "API Error: 503 Service Unavailable",
		Selection: sess.Selection,
	})
	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	e := &execution{
		app:       a,
		ctx:       execCtx,
		cancel:    cancel,
		run:       run,
		session:   sess,
		profile:   agent.Profile,
		persisted: make(chan struct{}),
		requests:  map[string]chan model.Answer{},
	}
	a.mu.Lock()
	a.active[run.ID] = e
	a.completeExecutionLocked(e, false)
	a.mu.Unlock()

	saved, err := store.Get[model.Run](ctx, a.Store.ReadDB(), "SELECT data FROM runs WHERE id=?", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.AutoRetryAt == "" {
		t.Fatal("expected AutoRetryAt to be scheduled for transient 503 error")
	}
	// While auto-retry is pending, afterFinish must stay deferred (next_at == 0 / NULL).
	reloaded, err := getAutomation(ctx, a.Store.ReadDB(), plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.NextAt != 0 {
		t.Fatalf("expected afterFinish next_at to remain deferred (0) during pending auto-retry, got %d", reloaded.NextAt)
	}

	// Cancelling the pending auto-retry must immediately reschedule afterFinish.
	if _, err := a.CancelAutoRetry(ctx, run.ID); err != nil {
		t.Fatalf("CancelAutoRetry: %v", err)
	}
	requireAutomationNextAtScheduled(t, a, plan.ID, "CancelAutoRetry")

	// Also verify SaveAutoRetrySettings(Enabled: false) reschedules pending afterFinish runs.
	_, _, sess2, plan2 := seedAfterFinishAutomation(t, a, "autoretry-disable")
	run2 := seedAutomationRunRow(t, a, plan2, sess2, model.Run{
		ID:          "run-af-disable",
		Status:      "failed",
		AutoRetryAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano),
		Selection:   sess2.Selection,
	})
	if _, err := a.SaveAutoRetrySettings(ctx, model.AutoRetrySettings{Enabled: false, MaxTransientRetries: 0}); err != nil {
		t.Fatalf("SaveAutoRetrySettings: %v", err)
	}
	_ = run2
	requireAutomationNextAtScheduled(t, a, plan2.ID, "SaveAutoRetrySettings(false)")
}

func TestFinishPausedRunNotifiesDelegatedParent(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	conn, err := a.SaveProvider(ctx, ProviderInput{
		Provider: model.Provider{PluginID: "lever.codex", ContributionID: "codex", Type: "codex", Name: "Codex", Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name:    "Lead",
		Profile: model.Profile{Provider: conn.ID, Scope: model.Scope{Roots: []model.Root{{ID: "r1", Path: t.TempDir()}}, PrimaryRootID: "r1"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	seedDelegatedPaused := func(label string) (parentSessionID, childSessionID, childRunID string) {
		pChat, err := a.CreateChat(ctx, agent.ID, "Parent "+label)
		if err != nil {
			t.Fatal(err)
		}
		cChat, err := a.CreateChat(ctx, agent.ID, "Child "+label)
		if err != nil {
			t.Fatal(err)
		}
		pSess := model.Session{ID: "ps-" + label, ChatID: pChat.ID, AgentID: agent.ID, Kind: "main", Scope: agent.Profile.Scope, Selection: profileRuntimeSelection(agent.Profile), CreatedAt: now()}
		cSess := model.Session{ID: "cs-" + label, ChatID: cChat.ID, AgentID: agent.ID, Kind: "main", ParentRunID: "pr-" + label, Scope: agent.Profile.Scope, Selection: profileRuntimeSelection(agent.Profile), CreatedAt: now()}
		pRun := model.Run{ID: "pr-" + label, SessionID: pSess.ID, ChatID: pChat.ID, AgentID: agent.ID, Status: "completed", Operation: "main", CreatedAt: now(), FinishedAt: now()}
		cRun := model.Run{ID: "cr-" + label, SessionID: cSess.ID, ChatID: cChat.ID, AgentID: agent.ID, Status: "paused", LocalDelegation: true, Operation: "main", CreatedAt: now()}
		if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)`, pSess.ID, pChat.ID, "main", store.JSON(pSess), `{"unreadSequence":1,"readSequence":1}`); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)`, cSess.ID, cChat.ID, "main", store.JSON(cSess), `{"unreadSequence":1,"readSequence":1}`); err != nil {
				return err
			}
			if err := store.InsertRun(tx, &pRun, "cmd-p-"+label, "hp-"+label); err != nil {
				return err
			}
			if err := store.InsertRun(tx, &cRun, "cmd-c-"+label, "hc-"+label); err != nil {
				return err
			}
			d := model.Delegation{ID: "del-" + label, ParentSessionID: pSess.ID, ParentRunID: pRun.ID, AgentID: agent.ID, ChatID: cChat.ID, SessionID: cSess.ID, RunID: cRun.ID, RunIDs: []string{cRun.ID}, Turn: 1, AutoWake: true}
			if _, err := tx.Exec("INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES(?,?,?,?,?)", d.ID, pRun.ID, "rk-"+label, "ih-"+label, store.JSON(d)); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
VALUES(?,?,?,?,?,?,?,1,1,0,'',?)`, "dr-"+label, d.ID, pSess.ID, pRun.ID, cRun.ID, "rk-"+label, "ih-"+label, now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		// Pause parent queue with a dummy queued check? No: keep parent queue paused with a queued run so deliverPendingDelegationReceiptsLocked
		// would skip OR leave parent unpaused and check receipt_consumed=1 + wake_run_id set!
		// Set typing defer on parent so we can check hasPendingDelegationReceiptsLocked or let deliver run cleanly with queuePaused=false!
		// Even simpler: keep a dummy active execution in a.active for parent? Wait: if parent has no active execution, deliverPendingDelegationReceiptsLocked runs sendLocked and atomically sets receipt_consumed=1, wake_run_id!
		// Put parent session's queuePaused=false; wait: launchLocked would invoke codex CLI! Prevent actual runtime launch by setting a.typingUntil[pSess.ID] so scheduleDelegationReceiptsLocked arms a receipt timer (proving onDelegatedChildFinishedLocked fired!) WITHOUT launching codex.
		a.mu.Lock()
		a.typingUntil[pSess.ID] = time.Now().Add(time.Minute)
		a.mu.Unlock()
		return pSess.ID, cSess.ID, cRun.ID
	}

	// 1. Stop paused child -> arms parent receipt timer via unified termination hook.
	p1, _, cr1 := seedDelegatedPaused("stop")
	if err := a.Stop(ctx, cr1); err != nil {
		t.Fatalf("Stop paused child: %v", err)
	}
	a.mu.Lock()
	hasTimer1 := a.receiptTimers[p1] != nil
	if t1 := a.receiptTimers[p1]; t1 != nil {
		t1.Stop()
		delete(a.receiptTimers, p1)
	}
	a.mu.Unlock()
	if !hasTimer1 {
		t.Fatal("expected Stop on paused delegated child to notify parent and schedule receipt delivery")
	}

	// 2. MarkSessionsCleared on paused child -> arms parent receipt timer via unified termination hook.
	p2, cs2, _ := seedDelegatedPaused("clear")
	if err := a.MarkSessionsCleared(ctx, []model.ClearMark{{SessionID: cs2, Sequence: 10}}); err != nil {
		t.Fatalf("MarkSessionsCleared paused child: %v", err)
	}
	a.mu.Lock()
	hasTimer2 := a.receiptTimers[p2] != nil
	if t2 := a.receiptTimers[p2]; t2 != nil {
		t2.Stop()
		delete(a.receiptTimers, p2)
	}
	a.mu.Unlock()
	if !hasTimer2 {
		t.Fatal("expected MarkSessionsCleared on paused delegated child to notify parent and schedule receipt delivery")
	}

	// 3. reserveRun finishing a paused delegated child (e.g. a queued message starting on the child session)
	// also notifies the delegated parent via onRunTerminatedLocked.
	p3, cs3, _ := seedDelegatedPaused("reserve")
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		nextRun := model.Run{
			ID:        "cr-reserve-next",
			SessionID: cs3,
			ChatID:    "chat-reserve-placeholder",
			AgentID:   agent.ID,
			Status:    "queued",
			Operation: "main",
			CreatedAt: now(),
		}
		var chatID string
		if err := tx.QueryRow("SELECT chat_id FROM sessions WHERE id=?", cs3).Scan(&chatID); err != nil {
			return err
		}
		nextRun.ChatID = chatID
		return store.InsertRun(tx, &nextRun, "cmd-cr-reserve-next", "h-cr-reserve-next")
	}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	if err := a.advanceQueueLocked(cs3); err != nil {
		a.mu.Unlock()
		t.Fatalf("advanceQueueLocked: %v", err)
	}
	hasTimer3 := a.receiptTimers[p3] != nil
	if t3 := a.receiptTimers[p3]; t3 != nil {
		t3.Stop()
		delete(a.receiptTimers, p3)
	}
	a.mu.Unlock()
	if !hasTimer3 {
		t.Fatal("expected reserveRun finishing paused delegated child to notify parent and schedule receipt delivery")
	}
}

func TestAllAutomationRunsExcludesSkippedAndPreservesActionable(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	_, _, sess, watchPlan := seedAfterFinishAutomation(t, a, "watch-skip")
	_, _, sess2, failPlan := seedAfterFinishAutomation(t, a, "fail-keep")

	// Insert an older failed automation run.
	failRun := seedAutomationRunRow(t, a, failPlan, sess2, model.Run{
		ID:     "run-old-failed",
		Status: "failed",
		Error:  "canary deploy failed",
	})
	_ = failRun

	// Insert 150 newer skipped rows (more than AllAutomationRuns limit of 100/120).
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 150; i++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO automation_runs(id,automation_id,name,trigger,planned_at,created_at,status,error,work_item,done,target_id)
VALUES(?,?,?,'schedule',?,?,'skipped','no change',0,1,'')`,
				fmt.Sprintf("ar-skip-%03d", i), watchPlan.ID, watchPlan.Name, int64(1000+i), now()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = sess

	all, err := a.AllAutomationRuns(ctx, 100)
	if err != nil {
		t.Fatalf("AllAutomationRuns: %v", err)
	}
	if len(all) != 1 || all[0].ID != "ar-run-old-failed" {
		t.Fatalf("expected only actionable failed run (excluding skipped), got %d rows: %+v", len(all), all)
	}

	snap, err := a.AutomationSnapshot(ctx)
	if err != nil {
		t.Fatalf("AutomationSnapshot: %v", err)
	}
	if len(snap.Runs) != 1 || snap.Runs[0].ID != "ar-run-old-failed" {
		t.Fatalf("expected AutomationSnapshot to preserve failed run, got %+v", snap.Runs)
	}

	att, err := a.AttentionSummary(ctx, nil)
	if err != nil {
		t.Fatalf("AttentionSummary: %v", err)
	}
	foundFailed := false
	for _, item := range att.Pending {
		if item.ID == "local:auto:ar-run-old-failed" {
			foundFailed = true
			break
		}
	}
	if !foundFailed {
		t.Fatalf("expected AttentionSummary to still include failed automation run, got %+v", att.Pending)
	}
}

func TestAutomationRunsBoundedAndPrunesOldSkippedRows(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	_, _, _, plan := seedAfterFinishAutomation(t, a, "prune-skip")

	// Record 75 skipped outcomes for the same target; retention must cap at maxRetainedSkippedRunsPerTarget (50).
	for i := 1; i <= 75; i++ {
		fire := automationFire{
			id:        fmt.Sprintf("skip-%03d", i),
			trigger:   "schedule",
			plan:      plan,
			plannedAt: int64(10000 + i),
			markDone:  true,
		}
		if err := a.recordAutomationOutcome(ctx, fire, "skipped", "Pre-run check skipped (no change)", false); err != nil {
			t.Fatalf("recordAutomationOutcome %d: %v", i, err)
		}
	}
	var skipCount int
	var minPlanned, maxPlanned int64
	if err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*), MIN(planned_at), MAX(planned_at)
FROM automation_runs WHERE automation_id=? AND status='skipped'`, plan.ID).Scan(&skipCount, &minPlanned, &maxPlanned); err != nil {
		t.Fatal(err)
	}
	if skipCount != maxRetainedSkippedRunsPerTarget {
		t.Fatalf("retained skipped count = %d, want %d", skipCount, maxRetainedSkippedRunsPerTarget)
	}
	if minPlanned != 10026 || maxPlanned != 10075 {
		t.Fatalf("retained skipped planned_at range = [%d, %d], want [10026, 10075]", minPlanned, maxPlanned)
	}

	// Insert 230 failed rows for a second plan and confirm AutomationRuns(ctx, id) is bounded to maxAutomationHistoryRuns (200).
	_, _, _, plan2 := seedAfterFinishAutomation(t, a, "history-cap")
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 230; i++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO automation_runs(id,automation_id,name,trigger,planned_at,created_at,status,error,work_item,done)
VALUES(?,?,?,'schedule',?,?,'failed','err',0,0)`, fmt.Sprintf("fail-%03d", i), plan2.ID, plan2.Name, int64(20000+i), now()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	history, err := a.AutomationRuns(ctx, plan2.ID)
	if err != nil {
		t.Fatalf("AutomationRuns: %v", err)
	}
	if len(history) != maxAutomationHistoryRuns {
		t.Fatalf("AutomationRuns len = %d, want bounded %d", len(history), maxAutomationHistoryRuns)
	}
	if history[0].ID != "fail-229" {
		t.Fatalf("expected newest row first (fail-229), got %q", history[0].ID)
	}
}

func TestLimitedBufferConcurrentWriteAndReadRace(t *testing.T) {
	buf := &limitedBuffer{limit: 64}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			chunk := []byte(fmt.Sprintf("worker-%d-output-line\n", id))
			for i := 0; i < 100; i++ {
				_, _ = buf.Write(chunk)
			}
		}(g)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_ = buf.String()
			}
		}()
	}
	wg.Wait()
	got := buf.String()
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected truncated output with ellipsis, got %q", got)
	}
}

func TestPrepareDesktopRestartRollbackOnTimeoutAndSuspendFailure(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// Case 1: Timeout waiting for an execution that does not exit before ctx.Done().
	// e1 finishes and persists ResumeAfterShutdown=true; e2 stays blocked past timeout.
	sess1, run1 := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "rst-e1", Status: "running"})
	sess2, run2 := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "rst-e2", Status: "running"})
	releaseE2 := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseE2) }) }
	defer release()

	e1 := a.newExecution(run1, sess1, model.Profile{}, "", model.Provider{ID: "codex", Type: "codex"}, nil)
	e2 := a.newExecution(run2, sess2, model.Profile{}, "", model.Provider{ID: "codex", Type: "codex"}, nil)
	a.mu.Lock()
	a.trackLocked(e1, func() error {
		<-e1.ctx.Done()
		return context.Canceled
	})
	a.trackLocked(e2, func() error {
		<-releaseE2
		return context.Canceled
	})
	a.mu.Unlock()

	shortCtx, cancel := context.WithTimeout(ctx, 120*time.Millisecond)
	defer cancel()
	err = a.PrepareDesktopRestart(shortCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("PrepareDesktopRestart err = %v, want context.DeadlineExceeded", err)
	}

	// Admission must be reopened, e2.suspendForRestart cleared, and e1 must not remain stranded with resumeAfterShutdown=true.
	a.mu.Lock()
	closedAfter := a.closed
	a.mu.Unlock()
	if closedAfter {
		t.Fatal("expected a.closed=false after PrepareDesktopRestart timeout rollback")
	}
	e2.mu.Lock()
	e2Suspend := e2.suspendForRestart
	e2.mu.Unlock()
	if e2Suspend {
		t.Fatal("expected e2.suspendForRestart=false after rollback")
	}
	saved1, err := store.Get[model.Run](ctx, a.Store.ReadDB(), "SELECT data FROM runs WHERE id=?", run1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved1.ResumeAfterShutdown {
		t.Fatalf("expected e1 to be resumed/cleared by rollback rather than stranded with resumeAfterShutdown=true: %+v", saved1)
	}

	// Release e2 and verify it terminates with ResumeAfterShutdown=false (not stranded).
	release()
	<-e2.done
	saved2, err := store.Get[model.Run](ctx, a.Store.ReadDB(), "SELECT data FROM runs WHERE id=?", run2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved2.ResumeAfterShutdown {
		t.Fatalf("expected e2 to finish without resumeAfterShutdown=true after rollback, got %+v", saved2)
	}

	// Case 2: Immediate suspend failure on a cancelled context rolls back suspendForRestart
	// on any already-suspended execution and reopens admission.
	sess3, run3 := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "rst-e3", Status: "running"})
	e3 := a.newExecution(run3, sess3, model.Profile{}, "", model.Provider{ID: "codex", Type: "codex"}, nil)
	a.mu.Lock()
	a.trackLocked(e3, func() error {
		<-e3.ctx.Done()
		return context.Canceled
	})
	a.mu.Unlock()

	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	// Hold a SQLite write lock so e3.suspend(canceledCtx) fails immediately with context.Canceled.
	blockerDB, err := store.OpenConnection(a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer blockerDB.Close()
	blockerTx, err := blockerDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.PrepareDesktopRestart(canceledCtx); err == nil {
		_ = blockerTx.Rollback()
		t.Fatal("expected PrepareDesktopRestart to fail when suspend context is canceled under DB lock")
	}
	_ = blockerTx.Rollback()

	a.mu.Lock()
	closedCase2 := a.closed
	a.mu.Unlock()
	if closedCase2 {
		t.Fatal("expected a.closed=false after suspend failure rollback")
	}
	e3.mu.Lock()
	e3Suspend := e3.suspendForRestart
	e3.mu.Unlock()
	if e3Suspend {
		t.Fatal("expected e3.suspendForRestart=false after suspend failure")
	}
	// Cleanly stop e3.
	if err := a.Stop(ctx, run3.ID); err != nil {
		t.Fatalf("Stop e3: %v", err)
	}
	<-e3.done
}

func TestEvaluateKeepAwakeUsesIndexesAndHonorsPostRunGrace(t *testing.T) {
	t.Setenv("LEVER_DISABLE_KEEP_AWAKE", "")
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// Verify EXPLAIN QUERY PLAN uses runs_status_finished and paused_runs (no full table scan of runs).
	cutoff := time.Now().UTC().Add(-5 * time.Minute).Format("2006-01-02T15:04:05.000000000Z")
	rows, err := a.Store.ReadDB().QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT EXISTS(
SELECT 1 FROM runs
WHERE status IN ('completed','failed','interrupted')
  AND coalesce(json_extract(data,'$.finishedAt'),'') >= ?
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND coalesce(json_extract(data,'$.quiet'),0)=0
) OR EXISTS(
SELECT 1 FROM runs
WHERE status='paused'
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND coalesce(json_extract(data,'$.quiet'),0)=0
  AND coalesce(json_extract(data,'$.guardrail.triggeredAt'),'') >= ?
)`, cutoff, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		plans = append(plans, detail)
	}
	rows.Close()
	joined := strings.Join(plans, "\n")
	if !strings.Contains(joined, "SEARCH runs USING INDEX runs_status_finished (status=? AND") {
		t.Fatalf("expected EXPLAIN QUERY PLAN to use runs_status_finished range search, got:\n%s", joined)
	}
	if strings.Count(joined, "SEARCH runs USING INDEX") < 2 && !strings.Contains(joined, "USING INDEX paused_runs") {
		t.Fatalf("expected both EXISTS branches to use indexed access on runs, got:\n%s", joined)
	}
	if strings.Contains(joined, "SCAN runs") {
		t.Fatalf("unexpected full table scan on runs:\n%s", joined)
	}

	// Verify guardrail-paused run within grace triggers keep-awake grace decision.
	_, run := seedActiveRunForRecoveryTest(t, a, model.Run{
		ID:     "run-guardrail-grace",
		Status: "paused",
		Guardrail: &model.RunGuardrail{
			Kind:        "loop",
			TriggeredAt: time.Now().UTC().Format(time.RFC3339Nano),
		},
	})
	_ = run
	dec := a.evaluateKeepAwake(ctx, func(context.Context) (bool, bool) { return false, true })
	if !dec.wanted || dec.reason != "grace" {
		t.Fatalf("expected grace hold for recently guardrail-paused run, got %+v", dec)
	}
}

func TestPeriodicTurnDiffPruneRunsAndStopsCleanly(t *testing.T) {
	prev := turnDiffPruneInterval
	turnDiffPruneInterval = 25 * time.Millisecond
	t.Cleanup(func() { turnDiffPruneInterval = prev })

	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if err := a.Close(); err != nil {
		t.Fatalf("Close with periodic turn diff pruner: %v", err)
	}
}
