package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

func testGuardrailCfg() guardrailConfig {
	return guardrailConfig{
		stallTimeout:   15 * time.Minute,
		sleepTolerance: 10 * time.Second,
		tickInterval:   time.Second,
		loopMaxGap:     30 * time.Second,
	}
}

func TestGuardrailSettingsAndOverview(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()

	got, err := a.GuardrailSettings(t.Context())
	if err != nil {
		t.Fatalf("GuardrailSettings: %v", err)
	}
	if !got.Enabled {
		t.Fatalf("expected guardrail enabled by default, got %+v", got)
	}

	saved, err := a.SaveGuardrailSettings(t.Context(), model.GuardrailSettings{Enabled: false})
	if err != nil {
		t.Fatalf("SaveGuardrailSettings: %v", err)
	}
	if saved.Enabled {
		t.Fatalf("expected disabled after save, got %+v", saved)
	}

	ov, err := a.Overview(t.Context())
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if ov.GuardrailSettings != saved {
		t.Fatalf("overview guardrailSettings = %+v, want %+v", ov.GuardrailSettings, saved)
	}
}

func TestGuardrailLoopSingleStepFailureWithInterleavedReasoning(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	g := newRunGuardrail(true, testGuardrailCfg(), t0)
	exit1 := 1
	for i := 1; i <= guardrailLoopErrorMin; i++ {
		at := t0.Add(time.Duration(i) * 2 * time.Second)
		id := fmt.Sprintf("t%d", i)
		// Interleaved reasoning must not break the tool-call window.
		if tripped := g.observeItem(model.Item{ID: fmt.Sprintf("r%d", i), Kind: "reasoning", Text: "thinking", Status: "completed"}, "", false, at); tripped != nil {
			t.Fatalf("unexpected trip on reasoning %d: %+v", i, tripped)
		}
		if tripped := g.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", Status: "running"}, `{"cmd":"go test ./..."}`, false, at); tripped != nil {
			t.Fatalf("unexpected trip on running %d: %+v", i, tripped)
		}
		// JSON key order / formatting differs across calls yet canonicalizes equal.
		if i%2 == 0 {
			_ = g.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", Status: "running"}, `{ "cmd" : "go test ./..." }`, false, at)
		}
		tripped := g.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", Status: "failed", ExitCode: &exit1, Text: "FAIL"}, "", false, at.Add(500*time.Millisecond))
		if i < guardrailLoopErrorMin && tripped != nil {
			t.Fatalf("tripped too early at %d: %+v", i, tripped)
		}
		if i == guardrailLoopErrorMin {
			if tripped == nil || tripped.Kind != "loop" || tripped.Tool != "Bash" || tripped.Count != guardrailLoopErrorMin || tripped.Period != 1 || !tripped.Failed {
				t.Fatalf("got trip %+v, want loop Bash count=%d period=1 failed=true", tripped, guardrailLoopErrorMin)
			}
		}
	}
}

func TestGuardrailLoopPiOverwriteDifferentInputsNoFalsePositive(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	g := newRunGuardrail(true, testGuardrailCfg(), t0)
	// Simulates Pi: start provides distinct args, completion overwrites Text with identical error.
	for i := 1; i <= 10; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		id := fmt.Sprintf("tool-%d", i)
		args := fmt.Sprintf(`{"path":"file-%d.go"}`, i)
		if tripped := g.observeItem(model.Item{ID: id, Kind: "tool", Title: "read", Status: "running", Text: args}, args, false, at); tripped != nil {
			t.Fatalf("unexpected trip on start %d: %+v", i, tripped)
		}
		if tripped := g.observeItem(model.Item{ID: id, Kind: "tool", Title: "read", Status: "failed", Text: "ENOENT: no such file"}, "", false, at.Add(100*time.Millisecond)); tripped != nil {
			t.Fatalf("false positive on distinct inputs at %d: %+v", i, tripped)
		}
	}
}

func TestGuardrailLoopSlowPollingAndOpaqueToolExempt(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	g := newRunGuardrail(true, testGuardrailCfg(), t0)
	// Calls >= 30s apart (legitimate CI/log polling) must never trip.
	for i := 1; i <= 12; i++ {
		at := t0.Add(time.Duration(i) * 35 * time.Second)
		id := fmt.Sprintf("poll-%d", i)
		_ = g.observeItem(model.Item{ID: id, Kind: "tool", Title: "gh pr checks", ToolAction: model.ToolActionCommand, Status: "running"}, "gh pr checks", false, at)
		if tripped := g.observeItem(model.Item{ID: id, Kind: "tool", Title: "gh pr checks", ToolAction: model.ToolActionCommand, Status: "completed", Text: "pending"}, "", false, at.Add(time.Second)); tripped != nil {
			t.Fatalf("false positive on slow poll %d: %+v", i, tripped)
		}
	}
	// Opaque tool calls with empty rawInput must never trip.
	for i := 1; i <= 12; i++ {
		at := t0.Add(time.Hour + time.Duration(i)*time.Second)
		id := fmt.Sprintf("opaque-%d", i)
		_ = g.observeItem(model.Item{ID: id, Kind: "tool", Title: "Running tool", Status: "running"}, "", false, at)
		if tripped := g.observeItem(model.Item{ID: id, Kind: "tool", Title: "Running tool", Status: "failed", Text: "err"}, "", false, at.Add(100*time.Millisecond)); tripped != nil {
			t.Fatalf("false positive on opaque tool %d: %+v", i, tripped)
		}
	}
}

func TestGuardrailLoopRepeatSuccessAndMultiStepCycleAndUserReset(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	g := newRunGuardrail(true, testGuardrailCfg(), t0)
	// 2-step ping-pong (A, B) repeated 4 cycles = 8 calls.
	for i := 0; i < guardrailLoopCycleMin*2; i++ {
		at := t0.Add(time.Duration(i) * 2 * time.Second)
		id := fmt.Sprintf("pp-%d", i)
		name, args, out := "read", `{"p":"a.go"}`, "alpha"
		if i%2 == 1 {
			name, args, out = "edit", `{"p":"a.go","x":1}`, "beta"
		}
		_ = g.observeItem(model.Item{ID: id, Kind: "tool", Title: name, Status: "running"}, args, false, at)
		tripped := g.observeItem(model.Item{ID: id, Kind: "tool", Title: name, Status: "completed", Text: out}, "", false, at.Add(200*time.Millisecond))
		if i < guardrailLoopCycleMin*2-1 && tripped != nil {
			t.Fatalf("tripped too early at %d: %+v", i, tripped)
		}
		if i == guardrailLoopCycleMin*2-1 {
			if tripped == nil || tripped.Period != 2 || tripped.Count != guardrailLoopCycleMin || tripped.Failed {
				t.Fatalf("got %+v, want period=2 count=%d failed=false", tripped, guardrailLoopCycleMin)
			}
		}
	}

	// User steer resets loop history.
	g2 := newRunGuardrail(true, testGuardrailCfg(), t0)
	for i := 1; i <= 5; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		id := fmt.Sprintf("u1-%d", i)
		_ = g2.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", Status: "running"}, "ls", false, at)
		_ = g2.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", Status: "failed", Text: "boom"}, "", false, at.Add(100*time.Millisecond))
	}
	_ = g2.observeItem(model.Item{ID: "steer-1", Kind: "user", Status: "completed"}, "", false, t0.Add(6*time.Second))
	for i := 1; i <= 5; i++ {
		at := t0.Add(time.Duration(6+i) * time.Second)
		id := fmt.Sprintf("u2-%d", i)
		_ = g2.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", Status: "running"}, "ls", false, at)
		if tripped := g2.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", Status: "failed", Text: "boom"}, "", false, at.Add(100*time.Millisecond)); tripped != nil {
			t.Fatalf("expected user message to reset loop window, tripped at %d: %+v", i, tripped)
		}
	}
}

func TestGuardrailLoopConcurrentOutOfOrderAndSafeLabel(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	g := newRunGuardrail(true, testGuardrailCfg(), t0)
	// Codex puts full raw command (possibly containing secrets) in Item.Title alongside ToolActionCommand.
	secretCmd := "curl -H 'Authorization: Bearer sk-secret-123' https://example.com"
	for i := 0; i < guardrailLoopRepeatMin; i += 2 {
		at := t0.Add(time.Duration(i) * time.Second)
		idA, idB := fmt.Sprintf("c-%d", i), fmt.Sprintf("c-%d", i+1)
		_ = g.observeItem(model.Item{ID: idA, Kind: "tool", Title: secretCmd, ToolAction: model.ToolActionCommand, Status: "running"}, secretCmd, false, at)
		_ = g.observeItem(model.Item{ID: idB, Kind: "tool", Title: secretCmd, ToolAction: model.ToolActionCommand, Status: "running"}, secretCmd, false, at.Add(100*time.Millisecond))
		// Complete out of order (B before A).
		_ = g.observeItem(model.Item{ID: idB, Kind: "tool", Title: secretCmd, ToolAction: model.ToolActionCommand, Status: "completed", Text: "same"}, "", false, at.Add(200*time.Millisecond))
		tripped := g.observeItem(model.Item{ID: idA, Kind: "tool", Title: secretCmd, ToolAction: model.ToolActionCommand, Status: "completed", Text: "same"}, "", false, at.Add(300*time.Millisecond))
		if i+2 == guardrailLoopRepeatMin {
			if tripped == nil || tripped.Tool != "command" || tripped.Count != guardrailLoopRepeatMin {
				t.Fatalf("got %+v, want safe label 'command' and count=%d", tripped, guardrailLoopRepeatMin)
			}
		}
	}
}

func TestGuardrailStallTickFrozenAndHostSleepExempt(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	cfg := guardrailConfig{
		stallTimeout:   5 * time.Second,
		sleepTolerance: 10 * time.Second,
		tickInterval:   time.Second,
		loopMaxGap:     30 * time.Second,
	}
	g := newRunGuardrail(true, cfg, t0)

	// Paused (running tool / waiting_user / active goal) freezes the timer.
	for i := 1; i <= 10; i++ {
		if tripped := g.tick(t0.Add(time.Duration(i)*time.Second), true); tripped != nil {
			t.Fatalf("unexpected stall while paused at %ds: %+v", i, tripped)
		}
	}
	// Idle-exempt (Claude /loop waiting) freezes the timer.
	g.setIdleExempt(true, t0.Add(10*time.Second))
	for i := 11; i <= 20; i++ {
		if tripped := g.tick(t0.Add(time.Duration(i)*time.Second), false); tripped != nil {
			t.Fatalf("unexpected stall while idleExempt at %ds: %+v", i, tripped)
		}
	}
	g.setIdleExempt(false, t0.Add(20*time.Second))

	// Host sleep jump (> tickInterval + sleepTolerance) resets lastProgressAt instead of firing.
	afterSleep := t0.Add(20*time.Second + 30*time.Minute)
	if tripped := g.tick(afterSleep, false); tripped != nil {
		t.Fatalf("unexpected stall right after host sleep wakeup: %+v", tripped)
	}

	// Genuine continuous silence triggers at stallTimeout.
	for i := 1; i < 5; i++ {
		if tripped := g.tick(afterSleep.Add(time.Duration(i)*time.Second), false); tripped != nil {
			t.Fatalf("stalled too early at %ds: %+v", i, tripped)
		}
	}
	tripped := g.tick(afterSleep.Add(5*time.Second), false)
	if tripped == nil || tripped.Kind != "stall" || tripped.TriggeredAt == "" {
		t.Fatalf("expected stall trip, got %+v", tripped)
	}
}

func TestGuardrailAutoRetryPolicy(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()

	// Seed a real agent/chat/session/run only for stall retry persistence check;
	// verify loop guardrail is rejected immediately before DB update.
	e := &execution{app: a}
	loopRun := model.Run{
		ID:        "run-loop",
		Status:    "failed",
		Error:     "Stopped automatically: Bash timed out 6 times in a row.",
		Guardrail: &model.RunGuardrail{Kind: "loop", Tool: "Bash", Count: 6, Period: 1, Failed: true},
	}
	a.mu.Lock()
	loopScheduled := a.scheduleAutoRetryIfEligibleLocked(e, loopRun)
	a.mu.Unlock()
	if loopScheduled {
		t.Fatal("loop guardrail must never trigger auto-retry even when error contains 'timed out'")
	}
	stallSecond := model.Run{
		ID:             "run-stall-2",
		Status:         "failed",
		AutoRetryCount: 1,
		Error:          guardrailMessage(model.RunGuardrail{Kind: "stall"}, false),
		Guardrail:      &model.RunGuardrail{Kind: "stall"},
	}
	// First stall (AutoRetryCount == 0) schedules exactly one silent transient continuation.
	restoreDelays := SetAutoRetryDelaysForTest([]time.Duration{time.Minute}, time.Minute)
	defer restoreDelays()
	stallFirst := model.Run{
		ID:        "run-stall-1",
		SessionID: "sess-stall",
		ChatID:    "chat-stall",
		AgentID:   "agent-stall",
		Status:    "failed",
		Error:     guardrailMessage(model.RunGuardrail{Kind: "stall"}, false),
		Guardrail: &model.RunGuardrail{Kind: "stall"},
	}
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", "agent-stall", store.JSON(model.Agent{ID: "agent-stall", Name: "Test"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", "chat-stall", "agent-stall", store.JSON(model.Chat{ID: "chat-stall", AgentID: "agent-stall"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", "sess-stall", "chat-stall", "main", store.JSON(model.Session{ID: "sess-stall", ChatID: "chat-stall", Kind: "main"})); err != nil {
			return err
		}
		return store.InsertRun(tx, &stallFirst, "cmd-stall-1", "hash-stall-1")
	}); err != nil {
		t.Fatalf("seed stall run: %v", err)
	}
	a.mu.Lock()
	scheduled := a.scheduleAutoRetryIfEligibleLocked(e, stallFirst)
	a.mu.Unlock()
	if !scheduled {
		t.Fatal("first stall must schedule a single auto-retry when auto-retry is enabled")
	}
	persisted, err := store.Get[model.Run](t.Context(), a.Store.DB, "SELECT data FROM runs WHERE id=?", stallFirst.ID)
	if err != nil {
		t.Fatalf("read persisted run: %v", err)
	}
	if persisted.AutoRetryAt == "" || persisted.AutoRetryReason != autoRetryReasonTrans {
		t.Fatalf("unexpected persisted retry fields: at=%q reason=%q", persisted.AutoRetryAt, persisted.AutoRetryReason)
	}

	a.mu.Lock()
	if a.scheduleAutoRetryIfEligibleLocked(e, stallSecond) {
		a.mu.Unlock()
		t.Fatal("stall guardrail must auto-retry at most once")
	}
	a.mu.Unlock()
}

func TestGuardrailFinalizeOutcomePrecedence(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()

	// Helper builds a minimal execution with cancelled context simulating guardrail cancel.
	makeExec := func(kind string, unattended bool, canPause bool) *execution {
		ctx, cancel := context.WithCancel(context.Background())
		rtCtx, interrupt := context.WithCancelCause(ctx)
		return &execution{
			app:        a,
			ctx:        ctx,
			cancel:     cancel,
			runtimeCtx: rtCtx,
			interrupt:  interrupt,
			unattended: unattended,
			run: model.Run{
				ID:        ID(),
				Status:    "running",
				CanPause:  canPause,
				Guardrail: &model.RunGuardrail{Kind: kind, Tool: "Bash", Count: 6, Period: 1, Failed: true},
			},
		}
	}

	// 1. Interactive loop + ErrPaused -> paused with clear guardrail error.
	e1 := makeExec("loop", false, true)
	e1.run.PauseRequested = true
	e1.finalizeOutcome(provider.ErrPaused)
	if e1.run.Status != "paused" || e1.run.Guardrail == nil || e1.run.Error == "" {
		t.Fatalf("interactive pause: status=%s guardrail=%+v err=%q", e1.run.Status, e1.run.Guardrail, e1.run.Error)
	}

	// 2. Interactive loop without pause -> interrupted with guardrail error.
	e2 := makeExec("loop", false, false)
	e2.cancel()
	e2.finalizeOutcome(context.Canceled)
	if e2.run.Status != "interrupted" || e2.run.Guardrail == nil || e2.run.Error == "" {
		t.Fatalf("interactive cancel: status=%s guardrail=%+v err=%q", e2.run.Status, e2.run.Guardrail, e2.run.Error)
	}

	// 3. Unattended loop -> failed so automations surface in Needs Attention.
	e3 := makeExec("loop", true, true)
	e3.cancel()
	e3.finalizeOutcome(context.Canceled)
	if e3.run.Status != "failed" || e3.run.Guardrail == nil {
		t.Fatalf("unattended loop: status=%s guardrail=%+v", e3.run.Status, e3.run.Guardrail)
	}

	// 4. Stall -> failed (eligible for single auto-retry).
	e4 := makeExec("stall", false, true)
	e4.cancel()
	e4.finalizeOutcome(context.Canceled)
	if e4.run.Status != "failed" || e4.run.Guardrail == nil || e4.run.Guardrail.Kind != "stall" {
		t.Fatalf("stall: status=%s guardrail=%+v", e4.run.Status, e4.run.Guardrail)
	}

	// 5. Completed cleanly before cancel took effect -> clears guardrail.
	e5 := makeExec("stall", false, false)
	e5.finalizeOutcome(nil)
	if e5.run.Status != "completed" || e5.run.Guardrail != nil {
		t.Fatalf("completed race: status=%s guardrail=%+v", e5.run.Status, e5.run.Guardrail)
	}

	// 6. Permanent provider error without cancel outranks guardrail.
	e6 := makeExec("stall", false, false)
	e6.finalizeOutcome(errors.New("401 Unauthorized"))
	if e6.run.Status != "failed" || e6.run.Guardrail != nil || e6.run.Error != "401 Unauthorized" {
		t.Fatalf("permanent error: status=%s guardrail=%+v err=%q", e6.run.Status, e6.run.Guardrail, e6.run.Error)
	}

	// 7. tripGuardrailLocked triggers ErrPauseRequested vs cancel properly.
	var pausedCause atomic.Bool
	e7 := makeExec("loop", false, true)
	e7.run.Guardrail = nil
	e7.tripGuardrailLocked(&model.RunGuardrail{Kind: "loop", Tool: "Bash", Count: 6, Period: 1, Failed: true})
	pausedCause.Store(errors.Is(context.Cause(e7.runtimeCtx), provider.ErrPauseRequested))
	if !pausedCause.Load() || !e7.run.PauseRequested || e7.ctx.Err() != nil {
		t.Fatalf("expected graceful ErrPauseRequested without hard cancel")
	}
	e7.cancel()
}

func TestGuardrailModelQueue(t *testing.T) {
	e := &execution{run: model.Run{Status: "running"}, guardrail: newRunGuardrail(true, testGuardrailCfg(), time.Now())}
	position := 706
	e.SetModelQueue(&position)
	start := e.guardrail.lastProgressAt
	if !e.dirty || e.run.ModelQueuePosition == nil {
		t.Fatal("missing queue snapshot")
	}
	e.dirty = false
	e.SetModelQueue(&position)
	if e.dirty {
		t.Fatal("duplicate queue update wrote a snapshot")
	}
	for i := time.Second; i <= time.Hour+time.Second; i += time.Second {
		now := start.Add(i)
		if hit := e.guardrail.tick(now, e.guardrailPausedLocked(now)); hit != nil {
			if i < time.Hour-time.Second || hit.Kind != "stall" {
				t.Fatalf("premature stop at %v: %+v", i, hit)
			}
			break
		}
	}
	if e.guardrail.tripped == nil || e.run.ModelQueuePosition != nil {
		t.Fatal("stale queue kept the run alive")
	}
	e.SetModelQueue(&position)
	e.SetModelQueue(nil)
	if e.guardrailPausedLocked(time.Now()) || e.run.ModelQueuePosition != nil {
		t.Fatal("queue did not clear")
	}
}
