package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/model"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/store"
)

func seedWatchExecution(t *testing.T, a *App, label, token, automationID string, quiet bool) (*execution, model.Session) {
	t.Helper()
	ctx := t.Context()
	conn, err := a.SaveProvider(ctx, ProviderInput{
		Provider: model.Provider{
			PluginID:       "lever.codex",
			ContributionID: "codex",
			Type:           "codex",
			Name:           "Watch runtime " + label,
			Enabled:        true,
		},
	})
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "Watch Agent " + label,
		Profile: model.Profile{
			Provider: conn.ID,
			Scope:    model.Scope{Roots: []model.Root{{ID: "r-" + label, Path: t.TempDir()}}, PrimaryRootID: "r-" + label},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}
	chat, err := a.CreateChat(ctx, agent.ID, "Release "+label)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	sess := model.Session{
		ID:        "sess-" + label,
		ChatID:    chat.ID,
		AgentID:   agent.ID,
		Kind:      "main",
		Title:     "Release " + label,
		Scope:     agent.Profile.Scope,
		CreatedAt: now(),
	}
	run := model.Run{
		ID:           "run-" + label,
		SessionID:    sess.ID,
		ChatID:       chat.ID,
		AgentID:      agent.ID,
		AutomationID: automationID,
		Status:       "running",
		Quiet:        quiet,
		CreatedAt:    now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, chat.ID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		return store.InsertRun(tx, &run, "cmd-"+label, "hash-"+label)
	}); err != nil {
		t.Fatalf("seed session/run: %v", err)
	}
	execCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	persisted := make(chan struct{})
	close(persisted)
	e := &execution{
		app:          a,
		ctx:          execCtx,
		cancel:       cancel,
		run:          run,
		session:      sess,
		profile:      agent.Profile,
		token:        token,
		contextToken: token,
		persisted:    persisted,
		requests:     map[string]chan model.Answer{},
	}
	a.mu.Lock()
	a.active[run.ID] = e
	a.mu.Unlock()
	a.wakeKeepAwake()
	t.Cleanup(func() {
		a.mu.Lock()
		delete(a.active, run.ID)
		a.mu.Unlock()
	})
	return e, sess
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestQuestionNoTimeoutAndRequiredSecret(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	normal := model.Request{
		Kind:      "question",
		Questions: []model.Question{{ID: "q1", Text: "Proceed?"}},
	}
	if _, ok, err := prepareQuestionDeadline(ctx, a.Store.ReadDB(), &normal); err != nil || !ok || normal.ExpiresAt == "" {
		t.Fatalf("normal question expected deadline, got ok=%v expires=%q err=%v", ok, normal.ExpiresAt, err)
	}

	noTimeout := model.Request{
		Kind:      "question",
		NoTimeout: true,
		Questions: []model.Question{{ID: "q1", Text: "Approve deploy?"}},
	}
	if _, ok, err := prepareQuestionDeadline(ctx, a.Store.ReadDB(), &noTimeout); err != nil || ok || noTimeout.ExpiresAt != "" {
		t.Fatalf("NoTimeout question must not get deadline, got ok=%v expires=%q err=%v", ok, noTimeout.ExpiresAt, err)
	}

	secretReq := model.Request{
		Kind: "question",
		Questions: []model.Question{{
			ID:     "otp",
			Text:   "Enter MFA code",
			Secret: true,
		}},
	}
	if _, ok, err := prepareQuestionDeadline(ctx, a.Store.ReadDB(), &secretReq); err != nil || ok || secretReq.ExpiresAt != "" {
		t.Fatalf("required empty secret question must not get deadline, got ok=%v expires=%q err=%v", ok, secretReq.ExpiresAt, err)
	}
}

func TestGuardrailIntentionalWaitExempt(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	// Intentional shell sleep (>=5s) interleaved with identical poll calls must not trip.
	gSleep := newRunGuardrail(true, testGuardrailCfg(), t0)
	cur := t0
	for i := 0; i < 8; i++ {
		cmdID := fmt.Sprintf("poll-%d", i)
		_ = gSleep.observeItem(model.Item{ID: cmdID, Kind: "tool", Title: "Bash", ToolAction: model.ToolActionCommand, Status: "running"}, `{"command":"curl -s status"}`, false, cur)
		if tripped := gSleep.observeItem(model.Item{ID: cmdID, Kind: "tool", Title: "Bash", ToolAction: model.ToolActionCommand, Status: "completed", Text: "running"}, "", false, cur.Add(200*time.Millisecond)); tripped != nil {
			t.Fatalf("false positive with sleep poll %d: %+v", i, tripped)
		}
		sleepID := fmt.Sprintf("sleep-%d", i)
		_ = gSleep.observeItem(model.Item{ID: sleepID, Kind: "tool", Title: "Bash", ToolAction: model.ToolActionCommand, Status: "running"}, `{"command":"sleep 8"}`, false, cur.Add(300*time.Millisecond))
		if tripped := gSleep.observeItem(model.Item{ID: sleepID, Kind: "tool", Title: "Bash", ToolAction: model.ToolActionCommand, Status: "completed", Text: ""}, "", false, cur.Add(8300*time.Millisecond)); tripped != nil {
			t.Fatalf("false positive on sleep %d: %+v", i, tripped)
		}
		cur = cur.Add(9 * time.Second)
	}

	// Fast (<5s) spin loop using sleep must still trip.
	gFast := newRunGuardrail(true, testGuardrailCfg(), t0)
	cur = t0
	var tripped *model.RunGuardrail
	for i := 0; i < guardrailLoopRepeatMin+2 && tripped == nil; i++ {
		id := fmt.Sprintf("fast-%d", i)
		_ = gFast.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", ToolAction: model.ToolActionCommand, Status: "running"}, `{"command":"sleep 0.2"}`, false, cur)
		tripped = gFast.observeItem(model.Item{ID: id, Kind: "tool", Title: "Bash", ToolAction: model.ToolActionCommand, Status: "completed", Text: ""}, "", false, cur.Add(200*time.Millisecond))
		cur = cur.Add(500 * time.Millisecond)
	}
	if tripped == nil || tripped.Kind != "loop" {
		t.Fatalf("expected fast <5s wait spin loop to trip, got %+v", tripped)
	}
}

func TestKeepAwakeAutoHoldGraceAndDisable(t *testing.T) {
	t.Setenv("LEVER_DISABLE_KEEP_AWAKE", "")
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	var held atomic.Int32
	var acquires atomic.Int32
	a.keepAwakeGrace = 120 * time.Millisecond
	a.preventIdleSleep = func(context.Context) (func(), error) {
		held.Add(1)
		acquires.Add(1)
		var once atomic.Bool
		return func() {
			if once.CompareAndSwap(false, true) {
				held.Add(-1)
			}
		}, nil
	}
	a.StartAutomations()

	// Active preRunHook -> should acquire keep-awake.
	a.mu.Lock()
	a.preRunActive = map[string]bool{"watch-1:": true}
	a.mu.Unlock()
	a.wakeKeepAwake()
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 1 }, "keep-awake hold during active pre-run hook")

	// Clearing preRunHook -> stays held briefly during grace, then releases.
	a.mu.Lock()
	delete(a.preRunActive, "watch-1:")
	a.mu.Unlock()
	a.wakeKeepAwake()
	time.Sleep(40 * time.Millisecond)
	if held.Load() != 1 {
		t.Fatalf("keep-awake released before grace window elapsed")
	}
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 0 }, "keep-awake release after grace")

	// Creating an active sessionBound watch holds keep-awake across idle gaps after the turn ends.
	e, _ := seedWatchExecution(t, a, "ka", "tok-ka", "", false)
	watch, err := a.CreateSessionWatchCLI(t.Context(), "Bearer tok-ka", WatchCreateInput{
		Name:            "Deploy watch",
		Prompt:          "Check status",
		IntervalMinutes: 5,
	})
	if err != nil {
		t.Fatalf("CreateSessionWatchCLI: %v", err)
	}
	a.mu.Lock()
	delete(a.active, e.run.ID)
	a.mu.Unlock()
	a.wakeKeepAwake()
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 1 }, "keep-awake hold during session watch")
	time.Sleep(200 * time.Millisecond)
	if held.Load() != 1 {
		t.Fatalf("expected active session watch %s to keep awake after grace, held=%d", watch.ID, held.Load())
	}

	// Disabling the setting releases immediately without waiting for grace.
	if _, err := a.SaveKeepAwakeSettings(t.Context(), model.KeepAwakeSettings{Enabled: false}); err != nil {
		t.Fatalf("SaveKeepAwakeSettings: %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 0 }, "immediate release when keep-awake disabled")
	if acquires.Load() < 1 {
		t.Fatalf("expected at least one acquire")
	}
}

func TestKeepAwakeRemoteACPowerPendingApprovalAndPostRunGrace(t *testing.T) {
	t.Setenv("LEVER_DISABLE_KEEP_AWAKE", "")
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	var held atomic.Int32
	var onAC atomic.Bool
	onAC.Store(true)
	a.keepAwakeGrace = 120 * time.Millisecond
	a.keepAwakeRunGrace = 180 * time.Millisecond
	a.checkACPower = func(context.Context) (bool, bool) { return onAC.Load(), true }
	a.preventIdleSleep = func(context.Context) (func(), error) {
		held.Add(1)
		var once atomic.Bool
		return func() {
			if once.CompareAndSwap(false, true) {
				held.Add(-1)
			}
		}, nil
	}
	a.StartAutomations()

	// Default mode is remote_ac; without any remote membership, idle host does not hold keep-awake.
	cfg, err := a.KeepAwakeSettings(t.Context())
	if err != nil || cfg.Mode != model.KeepAwakeRemoteAC || !cfg.Enabled || cfg.Active {
		t.Fatalf("unexpected initial keep-awake settings: %+v err=%v", cfg, err)
	}
	if held.Load() != 0 {
		t.Fatalf("idle local-only host should not hold keep-awake, held=%d", held.Load())
	}

	// Add a Hub workstation membership -> on AC power, should immediately hold with reason="remote_ac".
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,lan,expose_all)
			VALUES('hub-1','space-1','https://hub.example','{"role":"workstation"}','ep-1',0,1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.WakeKeepAwake()
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 1 }, "hold on AC with remote access")
	cfg, err = a.KeepAwakeSettings(t.Context())
	if err != nil || !cfg.Active || cfg.Reason != "remote_ac" || cfg.OnACPower == nil || !*cfg.OnACPower {
		t.Fatalf("expected active remote_ac status, got %+v err=%v", cfg, err)
	}

	// Unplug onto battery -> drops immediately without waiting for release grace.
	onAC.Store(false)
	a.WakeKeepAwake()
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 0 }, "release immediately on battery")
	cfg, err = a.KeepAwakeSettings(t.Context())
	if err != nil || cfg.Active || cfg.Reason != "on_battery" || cfg.OnACPower == nil || *cfg.OnACPower {
		t.Fatalf("expected paused on_battery status, got %+v err=%v", cfg, err)
	}

	// While on battery, a pending approval request holds keep-awake ("active"),
	// and a recently finished non-quiet run holds during post-run grace ("grace").
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES('agent-ka','{"id":"agent-ka","name":"KA"}')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('chat-ka','agent-ka','{"id":"chat-ka","agentId":"agent-ka"}')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES('sess-ka','chat-ka','main','{"id":"sess-ka","chatId":"chat-ka","agentId":"agent-ka","kind":"main"}')`); err != nil {
			return err
		}
		run := model.Run{
			ID:        "run-ka",
			ChatID:    "chat-ka",
			SessionID: "sess-ka",
			AgentID:   "agent-ka",
			Status:    "waiting_user",
		}
		if err := store.InsertRun(tx, &run, "cmd-ka", "hash-ka"); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO requests(id,run_id,chat_id,status,data) VALUES('req-ka','run-ka','chat-ka','pending','{"id":"req-ka","runId":"run-ka","chatId":"chat-ka","status":"pending"}')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.WakeKeepAwake()
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 1 }, "hold for pending request on battery")

	// Resolve pending request and complete the run -> stays held for post-run grace, then releases.
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE requests SET status='answered' WHERE id='req-ka'`); err != nil {
			return err
		}
		run := model.Run{
			ID:         "run-ka",
			ChatID:     "chat-ka",
			SessionID:  "sess-ka",
			AgentID:    "agent-ka",
			Status:     "completed",
			FinishedAt: time.Now().UTC().Format(time.RFC3339Nano),
		}
		_, err := tx.Exec(`UPDATE runs SET status=?,data=? WHERE id=?`, run.Status, store.JSON(run), run.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.WakeKeepAwake()
	time.Sleep(50 * time.Millisecond)
	if held.Load() != 1 {
		t.Fatalf("expected post-run grace hold on battery")
	}
	time.Sleep(220 * time.Millisecond)
	a.WakeKeepAwake()
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 0 }, "release after post-run grace expires on battery")

	// Always mode holds even on battery; switching to active releases immediately.
	if _, err := a.SaveKeepAwakeSettings(t.Context(), model.KeepAwakeSettings{Mode: model.KeepAwakeAlways}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 1 }, "always mode holds on battery")
	if _, err := a.SaveKeepAwakeSettings(t.Context(), model.KeepAwakeSettings{Mode: model.KeepAwakeActive}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 2*time.Second, func() bool { return held.Load() == 0 }, "active mode releases always immediately")

	// Invalid mode rejected with 400.
	if _, err := a.SaveKeepAwakeSettings(t.Context(), model.KeepAwakeSettings{Mode: "bogus"}); err == nil {
		t.Fatal("expected invalid keep-awake mode to fail")
	}
}

func TestSessionWatchLifecycleOwnershipAndApproval(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	_, sessA := seedWatchExecution(t, a, "a", "tok-a", "", false)
	_, _ = seedWatchExecution(t, a, "b", "tok-b", "", false)

	created, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-a", WatchCreateInput{
		Name:            "CI watch",
		Prompt:          "Check browser pipeline",
		IntervalMinutes: 3,
	})
	if err != nil {
		t.Fatalf("CreateSessionWatchCLI: %v", err)
	}
	if !created.SessionBound || created.Destination.Mode != "session" || created.Destination.SessionID != sessA.ID {
		t.Fatalf("unexpected watch binding: %+v", created.Destination)
	}
	if created.Trigger.Schedule == nil || !created.Trigger.Schedule.AfterFinish || created.Trigger.Schedule.ExpiresAt <= time.Now().Unix() {
		t.Fatalf("unexpected default schedule: %+v", created.Trigger.Schedule)
	}
	if created.EffectiveNotifyPolicy() != "actionable" {
		t.Fatalf("default notify policy = %q, want actionable", created.EffectiveNotifyPolicy())
	}

	// Cross-session isolation: session B cannot list, update, or archive session A's watch.
	listB, err := a.ListSessionWatchesCLI(ctx, "Bearer tok-b")
	if err != nil || len(listB) != 0 {
		t.Fatalf("session B should not see session A watch: len=%d err=%v", len(listB), err)
	}
	newName := "Hijack"
	_, err = a.UpdateSessionWatchCLI(ctx, "Bearer tok-b", created.ID, WatchUpdateInput{Name: &newName})
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Status != http.StatusNotFound {
		t.Fatalf("cross-session update err = %v, want 404", err)
	}
	err = a.ArchiveSessionWatchCLI(ctx, "Bearer tok-b", created.ID)
	if !errors.As(err, &appErr) || appErr.Status != http.StatusNotFound {
		t.Fatalf("cross-session archive err = %v, want 404", err)
	}

	// Adding PreRunCommand triggers an interactive no-timeout approval card; deny blocks creation.
	answerNextApproval := func(allow bool) {
		t.Helper()
		var req model.Request
		waitUntil(t, 2*time.Second, func() bool {
			list, err := store.List[model.Request](ctx, a.Store.ReadDB(), "SELECT data FROM requests WHERE status='pending'")
			if err == nil && len(list) == 1 {
				req = list[0]
				return true
			}
			return false
		}, "pending preRunHook approval request")
		if req.Kind != "approval" || !req.NoTimeout {
			t.Fatalf("expected no-timeout approval card, got kind=%q noTimeout=%v", req.Kind, req.NoTimeout)
		}
		if err := a.Answer(ctx, req.ID, model.Answer{Allow: allow}); err != nil {
			t.Fatalf("Answer(%v): %v", allow, err)
		}
	}

	denyDone := make(chan error, 1)
	go func() {
		_, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-a", WatchCreateInput{
			Name:          "Denied hook",
			Prompt:        "Check",
			PreRunCommand: "echo changed",
		})
		denyDone <- err
	}()
	answerNextApproval(false)
	if err := <-denyDone; !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
		t.Fatalf("denied preRunHook err = %v, want 403", err)
	}

	// Allowing approval saves the watch with PreRunHook.
	allowDone := make(chan model.Automation, 1)
	allowErr := make(chan error, 1)
	go func() {
		w, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-a", WatchCreateInput{
			Name:          "Approved hook",
			Prompt:        "Check",
			PreRunCommand: "echo changed",
		})
		allowDone <- w
		allowErr <- err
	}()
	answerNextApproval(true)
	if err := <-allowErr; err != nil {
		t.Fatalf("approved preRunHook failed: %v", err)
	}
	hooked := <-allowDone
	if hooked.PreRunHook == nil || hooked.PreRunHook.Command != "echo changed" {
		t.Fatalf("expected saved preRunHook, got %+v", hooked.PreRunHook)
	}

	if err := a.ArchiveSessionWatchCLI(ctx, "Bearer tok-a", created.ID); err != nil {
		t.Fatalf("ArchiveSessionWatchCLI: %v", err)
	}
	listA, err := a.ListSessionWatchesCLI(ctx, "Bearer tok-a")
	if err != nil || len(listA) != 1 || listA[0].ID != hooked.ID {
		t.Fatalf("unexpected remaining watches for session A: %+v err=%v", listA, err)
	}
}

func TestPreRunHookOutcomesAndAfterFinishExpiry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh exit codes")
	}
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	_, sess := seedWatchExecution(t, a, "hook", "tok-hook", "", false)
	future := time.Now().Unix() + 3600

	// 1. exit 2 -> zero-token skipped outcome with done=1, next_at rescheduled, no error notice.
	skipPlan, err := a.SaveAutomation(ctx, "", model.AutomationInput{
		Name:         "Skip watch",
		Prompt:       "Inspect status",
		SessionBound: true,
		Destination:  model.AutomationDestination{Mode: "session", SessionID: sess.ID},
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{IntervalMinutes: 5, AfterFinish: true, ExpiresAt: future},
		},
		PreRunHook: &model.AutomationPreRunHook{Command: "exit 2", TimeoutSeconds: 10},
	})
	if err != nil {
		t.Fatalf("SaveAutomation skipPlan: %v", err)
	}
	a.mu.Lock()
	a.preRunActive = map[string]bool{skipPlan.ID + ":": true}
	a.mu.Unlock()
	a.executeAutomationPreRunHook(automationFire{id: ID(), plan: skipPlan, trigger: "schedule", advance: true}, "", skipPlan.ID+":")

	var status, reason string
	var done int
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT status,error,done FROM automation_runs WHERE automation_id=? ORDER BY rowid DESC LIMIT 1", skipPlan.ID).Scan(&status, &reason, &done); err != nil {
		t.Fatalf("read skipped automation_run: %v", err)
	}
	if status != "skipped" || done != 1 {
		t.Fatalf("exit 2 recorded status=%q done=%d reason=%q, want skipped done=1", status, done, reason)
	}
	reloadedSkip, err := getAutomation(ctx, a.Store.ReadDB(), skipPlan.ID)
	if err != nil || reloadedSkip.NextAt <= time.Now().Unix() {
		t.Fatalf("expected rescheduled nextAt after skip, got %+v err=%v", reloadedSkip.NextAt, err)
	}

	// 2. exit 1 -> fail-closed failed outcome + error script-notification.
	failPlan, err := a.SaveAutomation(ctx, "", model.AutomationInput{
		Name:         "Fail watch",
		Prompt:       "Inspect status",
		SessionBound: true,
		Destination:  model.AutomationDestination{Mode: "session", SessionID: sess.ID},
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{IntervalMinutes: 5, AfterFinish: true, ExpiresAt: future},
		},
		PreRunHook: &model.AutomationPreRunHook{Command: "echo 'auth expired' >&2; exit 1", TimeoutSeconds: 10},
	})
	if err != nil {
		t.Fatalf("SaveAutomation failPlan: %v", err)
	}
	a.mu.Lock()
	a.preRunActive[failPlan.ID+":"] = true
	a.mu.Unlock()
	a.executeAutomationPreRunHook(automationFire{id: ID(), plan: failPlan, trigger: "schedule", advance: true}, "", failPlan.ID+":")

	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT status,error,done FROM automation_runs WHERE automation_id=? ORDER BY rowid DESC LIMIT 1", failPlan.ID).Scan(&status, &reason, &done); err != nil {
		t.Fatalf("read failed automation_run: %v", err)
	}
	if status != "failed" || !strings.Contains(reason, "auth expired") {
		t.Fatalf("exit 1 recorded status=%q reason=%q, want failed containing auth expired", status, reason)
	}
	events, err := store.List[model.Event](ctx, a.Store.ReadDB(), "SELECT data FROM events WHERE json_extract(data,'$.type')='script-notification'")
	if err != nil || len(events) != 1 || events[0].ScriptNotification == nil || events[0].ScriptNotification.Severity != "error" || events[0].SessionID != sess.ID {
		t.Fatalf("expected single error script-notification for session %s, got %+v err=%v", sess.ID, events, err)
	}

	// 3. exit 0 captures stdout.
	code, stdout, _, timedOut, runErr := runPreRunHookCommand(ctx, model.AutomationPreRunHook{Command: "printf 'stage=canary-approval'", TimeoutSeconds: 10}, "", []byte(`{}`))
	if runErr != nil || timedOut || code != 0 || stdout != "stage=canary-approval" {
		t.Fatalf("exit 0 hook = (%d, %q, timedOut=%v, err=%v)", code, stdout, timedOut, runErr)
	}

	// 4. recoverAfterFinishAutomations restores next_at when NULL on active watch, and onAutomationRunFinishedLocked pauses expired watches.
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE automations SET next_at=NULL WHERE id=?", skipPlan.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.recoverAfterFinishAutomations(ctx, time.Now()); err != nil {
		t.Fatalf("recoverAfterFinishAutomations: %v", err)
	}
	recovered, err := getAutomation(ctx, a.Store.ReadDB(), skipPlan.ID)
	if err != nil || recovered.NextAt <= time.Now().Unix() {
		t.Fatalf("expected recovered nextAt, got %d err=%v", recovered.NextAt, err)
	}

	// Mark watch expired and finish a run -> should auto-pause.
	expiredData := skipPlan.AutomationInput
	expiredData.Trigger.Schedule.ExpiresAt = time.Now().Unix() - 10
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE automations SET data=?,next_at=NULL WHERE id=?", store.JSON(expiredData), skipPlan.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.onAutomationRunFinishedLocked(model.Run{ID: "finished-1", AutomationID: skipPlan.ID, Status: "completed"})
	a.mu.Unlock()
	paused, err := getAutomation(ctx, a.Store.ReadDB(), skipPlan.ID)
	if err != nil || paused.Enabled || paused.NextAt != 0 {
		t.Fatalf("expected expired watch auto-paused, got enabled=%v nextAt=%d err=%v", paused.Enabled, paused.NextAt, err)
	}
}

func TestRunNotifyAndSilenceSemantics(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	execNotify, sess := seedWatchExecution(t, a, "notify", "tok-notify", "auto-1", true)

	// Calling notify promotes actionable run (Quiet: true -> false) and emits scoped notification.
	res1, err := a.RunNotifyCLI(ctx, "Bearer tok-notify", RunNotifyInput{
		Title: "Approval needed",
		Body:  "Canary gate waiting",
		Key:   "release-42:canary",
		Error: true,
	})
	if err != nil || !res1.Notified || !res1.Promoted || res1.Deduplicated {
		t.Fatalf("first RunNotifyCLI = (%+v, %v)", res1, err)
	}
	execNotify.mu.Lock()
	stillQuiet := execNotify.run.Quiet
	customNotified := execNotify.run.CustomNotified
	execNotify.mu.Unlock()
	if stillQuiet {
		t.Fatal("expected RunNotifyCLI to clear run.Quiet")
	}
	if !customNotified {
		t.Fatal("expected RunNotifyCLI with title/body to mark run.CustomNotified")
	}

	// Bare promote-only notify clears Quiet without setting CustomNotified so completion still alerts.
	execPromote, _ := seedWatchExecution(t, a, "promote", "tok-promote", "auto-promote", true)
	resPromote, err := a.RunNotifyCLI(ctx, "Bearer tok-promote", RunNotifyInput{})
	if err != nil || !resPromote.Notified || !resPromote.Promoted {
		t.Fatalf("bare RunNotifyCLI = (%+v, %v)", resPromote, err)
	}
	execPromote.mu.Lock()
	promoteQuiet := execPromote.run.Quiet
	promoteCustom := execPromote.run.CustomNotified
	if !execPromote.run.NotifyPromoted {
		t.Error("bare notify must preserve explicit promotion")
	}
	execPromote.mu.Unlock()
	if promoteQuiet || promoteCustom {
		t.Fatalf("expected bare notify to clear Quiet and keep CustomNotified=false, got quiet=%v custom=%v", promoteQuiet, promoteCustom)
	}

	// Duplicate key within 24h in same session is deduplicated.
	res2, err := a.RunNotifyCLI(ctx, "Bearer tok-notify", RunNotifyInput{
		Title: "Approval needed",
		Body:  "Canary gate waiting",
		Key:   "release-42:canary",
	})
	if err != nil || res2.Notified || !res2.Deduplicated {
		t.Fatalf("duplicate RunNotifyCLI = (%+v, %v)", res2, err)
	}

	// Cannot silence after notify was already called.
	var appErr *Error
	if _, err := a.RunSilenceCLI(ctx, "Bearer tok-notify"); !errors.As(err, &appErr) || appErr.Status != http.StatusConflict {
		t.Fatalf("RunSilenceCLI after notify err = %v, want 409", err)
	}

	events, err := store.List[model.Event](ctx, a.Store.ReadDB(), "SELECT data FROM events WHERE json_extract(data,'$.type')='script-notification'")
	if err != nil || len(events) != 1 || events[0].ChatID != sess.ChatID || events[0].SessionID != sess.ID || events[0].RunID != execNotify.run.ID {
		t.Fatalf("unexpected notification events: %+v err=%v", events, err)
	}
	persistedRun, err := store.Get[model.Run](ctx, a.Store.ReadDB(), "SELECT data FROM runs WHERE id=?", execNotify.run.ID)
	if err != nil {
		t.Fatalf("load persisted run: %v", err)
	}
	if len(persistedRun.Notifications) != 1 ||
		persistedRun.Notifications[0].ID != events[0].ScriptNotification.ID ||
		persistedRun.Notifications[0].Title != "Approval needed" ||
		persistedRun.Notifications[0].Body != "Canary gate waiting" ||
		persistedRun.Notifications[0].Severity != "error" {
		t.Fatalf("expected persisted run.Notifications to match script-notification, got %+v", persistedRun.Notifications)
	}
	// Completed run lazy step folding must retain persisted Notifications.
	persistedRun.Status = "completed"
	persistedRun.Items = []model.Item{
		{ID: "t1", Kind: "tool", Title: "lever run notify", Status: "completed"},
		{ID: "txt1", Kind: "text", Text: "Draft attached in notification", Status: "completed"},
	}
	persistedRun.DeferCompletedSteps()
	if persistedRun.StepCount != 1 || len(persistedRun.Notifications) != 1 {
		t.Fatalf("expected DeferCompletedSteps to keep notifications, got stepCount=%d notifications=%+v", persistedRun.StepCount, persistedRun.Notifications)
	}

	// On a non-quiet run, RunSilenceCLI requests silence cleanly before completion.
	execSilence, _ := seedWatchExecution(t, a, "silence", "tok-silence", "auto-2", false)
	sRes, err := a.RunSilenceCLI(ctx, "Bearer tok-silence")
	if err != nil || !sRes.Silenced {
		t.Fatalf("RunSilenceCLI = (%+v, %v)", sRes, err)
	}
	execSilence.mu.Lock()
	if execSilence.run.Quiet || !execSilence.silenceRequested {
		execSilence.mu.Unlock()
		t.Fatalf("expected deferred silenceRequested without mutating Quiet prematurely")
	}
	execSilence.mu.Unlock()
}

func TestLegacyBrowserTextChangedGateReportsActionableError(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// Creating/saving a new browser_text_changed hook is rejected cleanly.
	if _, err := normalizeAutomationPreRunHook(&model.AutomationPreRunHook{Kind: "browser_text_changed"}); err == nil || !strings.Contains(err.Error(), "no longer supported") {
		t.Fatalf("normalizeAutomationPreRunHook = %v, want unsupported error", err)
	}

	// Legacy v0.4.0 automations still stored in SQLite fail visibly on fire instead of bypassing the gate.
	_, sess := seedWatchExecution(t, a, "bw", "tok-bw", "", false)
	watch, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-bw", WatchCreateInput{
		Name:            "Legacy browser watch",
		Prompt:          "Report pipeline change",
		IntervalMinutes: 3,
	})
	if err != nil {
		t.Fatalf("CreateSessionWatchCLI: %v", err)
	}
	legacy := watch
	legacy.PreRunHook = &model.AutomationPreRunHook{Kind: "browser_text_changed"}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE automations SET data=? WHERE id=?", store.JSON(legacy.AutomationInput), watch.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !legacy.PreRunHook.Active() {
		t.Fatalf("expected legacy browser_text_changed hook to stay active for explicit failure")
	}
	a.mu.Lock()
	a.preRunActive = map[string]bool{watch.ID + ":": true}
	a.mu.Unlock()
	a.executeAutomationPreRunHook(automationFire{id: ID(), plan: legacy, trigger: "schedule", advance: true}, "", watch.ID+":")

	var status, reason string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT status,error FROM automation_runs WHERE automation_id=? ORDER BY rowid DESC LIMIT 1", watch.ID).Scan(&status, &reason); err != nil {
		t.Fatalf("read failed legacy browser run: %v", err)
	}
	if status != "failed" || !strings.Contains(reason, "no longer supported") {
		t.Fatalf("legacy run = (%q, %q), want failed with migration guidance", status, reason)
	}
	_ = sess
}

func TestChannelSessionWatchPersonalChannelDefaultAndOptInDelivery(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// 1. Native Lever chat rejects DeliverToChannel=true.
	_, _ = seedWatchExecution(t, a, "native", "tok-native", "", false)
	if _, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-native", WatchCreateInput{
		Name:             "Invalid native channel deliver",
		Prompt:           "Check status",
		IntervalMinutes:  5,
		DeliverToChannel: true,
	}); err == nil || !strings.Contains(err.Error(), "messaging channel") {
		t.Fatalf("expected error for DeliverToChannel on native chat, got %v", err)
	}

	// 2. Personal channel (Larkx) session with outbound channel history.
	exec, sess := seedWatchExecution(t, a, "larkx", "tok-larkx", "", false)
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE chats SET data=json_set(data,'$.source','channel','$.channel','larkx') WHERE id=?", sess.ChatID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO channel_deliveries(run_id,binding_id,message_id,part,status) VALUES(?,?,?,'answer','sent')",
			exec.run.ID, "larkx:acct-1", "msg-100"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO personal_channel_turns(run_id,binding,chat,conversation,thread,command,signature,context_ready,reaction,reaction_status,chat_name,reply_mode)
VALUES(?,?,?,?,?,?,?,1,'','off','Project Group','thread')`,
			exec.run.ID, "larkx:acct-1", "chat-999", "conv-1", "thread-1", "/ai", "AI · Watch")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Default watch creation succeeds with DeliverToChannel=false (Lever-only).
	watch, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-larkx", WatchCreateInput{
		Name:            "Larkx case watch",
		Prompt:          "Check C3 and A2 replies",
		IntervalMinutes: 15,
	})
	if err != nil {
		t.Fatalf("CreateSessionWatchCLI on personal channel failed: %v", err)
	}
	if watch.DeliverToChannel {
		t.Fatalf("expected DeliverToChannel default false, got true")
	}

	// Non-quiet completed watch run with DeliverToChannel=false must NOT enqueue channel_deliveries.
	localRun := model.Run{
		ID:           "watch-run-local",
		SessionID:    sess.ID,
		ChatID:       sess.ChatID,
		AgentID:      sess.AgentID,
		AutomationID: watch.ID,
		Status:       "completed",
		Quiet:        false,
		CreatedAt:    now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := store.InsertRun(tx, &localRun, "cmd-watch-local", "h-local"); err != nil {
			return err
		}
		return a.enqueueWatchChannelDeliveryTx(ctx, tx, localRun)
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM channel_deliveries WHERE run_id=?", localRun.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected 0 channel deliveries when DeliverToChannel=false, got count=%d err=%v", count, err)
	}

	// Enable opt-in channel delivery.
	optIn := true
	updated, err := a.UpdateSessionWatchCLI(ctx, "Bearer tok-larkx", watch.ID, WatchUpdateInput{
		DeliverToChannel: &optIn,
	})
	if err != nil || !updated.DeliverToChannel {
		t.Fatalf("UpdateSessionWatchCLI DeliverToChannel=true = (%+v, %v)", updated, err)
	}

	// Quiet completed run (no change in actionable mode) must STILL NOT deliver to channel.
	quietRun := model.Run{
		ID:           "watch-run-quiet",
		SessionID:    sess.ID,
		ChatID:       sess.ChatID,
		AgentID:      sess.AgentID,
		AutomationID: watch.ID,
		Status:       "completed",
		Quiet:        true,
		CreatedAt:    now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := store.InsertRun(tx, &quietRun, "cmd-watch-quiet", "h-quiet"); err != nil {
			return err
		}
		return a.enqueueWatchChannelDeliveryTx(ctx, tx, quietRun)
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM channel_deliveries WHERE run_id=?", quietRun.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected 0 channel deliveries for quiet actionable run, got count=%d err=%v", count, err)
	}

	// Archive/stop the watch before finalizing the alerting run: final alert must STILL deliver.
	if err := a.ArchiveSessionWatchCLI(ctx, "Bearer tok-larkx", watch.ID); err != nil {
		t.Fatalf("ArchiveSessionWatchCLI: %v", err)
	}
	alertRun := model.Run{
		ID:           "watch-run-alert",
		SessionID:    sess.ID,
		ChatID:       sess.ChatID,
		AgentID:      sess.AgentID,
		AutomationID: watch.ID,
		Status:       "completed",
		Quiet:        false,
		CreatedAt:    now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := store.InsertRun(tx, &alertRun, "cmd-watch-alert", "h-alert"); err != nil {
			return err
		}
		return a.enqueueWatchChannelDeliveryTx(ctx, tx, alertRun)
	}); err != nil {
		t.Fatal(err)
	}
	var bindingID, msgID, status string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT binding_id, message_id, status FROM channel_deliveries WHERE run_id=? AND part='answer'", alertRun.ID).Scan(&bindingID, &msgID, &status); err != nil {
		t.Fatalf("expected pending channel delivery for alerted watch run: %v", err)
	}
	if bindingID != "larkx:acct-1" || msgID != "msg-100" || status != "pending" {
		t.Fatalf("unexpected channel delivery row: binding=%q msg=%q status=%q", bindingID, msgID, status)
	}
	var remoteChat, thread, replyMode string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT chat, thread, reply_mode FROM personal_channel_turns WHERE run_id=?", alertRun.ID).Scan(&remoteChat, &thread, &replyMode); err != nil {
		t.Fatalf("expected personal_channel_turns row for alerted watch run: %v", err)
	}
	if remoteChat != "chat-999" || thread != "thread-1" || replyMode != "thread" {
		t.Fatalf("unexpected personal turn metadata: chat=%q thread=%q replyMode=%q", remoteChat, thread, replyMode)
	}

	// 3. Local-only /draft personal channel session (reply_mode='lever', no channel_deliveries):
	// Lever-only watch succeeds, but DeliverToChannel=true is rejected.
	draftExec, draftSess := seedWatchExecution(t, a, "larkx-draft", "tok-draft", "", false)
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE chats SET data=json_set(data,'$.source','channel','$.channel','larkx') WHERE id=?", draftSess.ChatID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO personal_channel_turns(run_id,binding,chat,conversation,thread,command,signature,context_ready,reaction,reaction_status,chat_name,reply_mode)
VALUES(?,?,?,?,?,?,?,1,'','off','Draft Chat','lever')`,
			draftExec.run.ID, "larkx:acct-1", "chat-888", "conv-draft", "", "/draft", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-draft", WatchCreateInput{
		Name:            "Draft watch",
		Prompt:          "Monitor thread",
		IntervalMinutes: 10,
	}); err != nil {
		t.Fatalf("expected Lever-only watch to succeed on /draft session: %v", err)
	}
	if _, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-draft", WatchCreateInput{
		Name:             "Draft channel watch",
		Prompt:           "Monitor thread",
		IntervalMinutes:  10,
		DeliverToChannel: true,
	}); err == nil || !strings.Contains(err.Error(), "outbound channel reply target") {
		t.Fatalf("expected rejection for DeliverToChannel on /draft session, got %v", err)
	}
}

func TestChannelSessionWatchFeishuBotAdminAndDelivery(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	exec, sess := seedWatchExecution(t, a, "feishu-bot", "tok-feishu-admin", "", false)
	a.mu.Lock()
	a.feishu.bots = []feishuBotConfig{{
		ID:      "bot-1",
		AppID:   "cli_test",
		Enabled: true,
		Binding: channelBinding{ID: "bind-1", UserID: "ou_admin", ChatID: "oc_dm"},
		Settings: model.FeishuBotSettings{
			Admins: []string{"ou_admin"},
		},
	}}
	a.mu.Unlock()

	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE chats SET data=json_set(data,'$.source','channel','$.channel',?) WHERE id=?", larkbot.ChannelID, sess.ChatID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO channel_deliveries(run_id,binding_id,message_id,part,status) VALUES(?,?,?,'answer','sent')",
			exec.run.ID, "bot-1", "om_feishu_1"); err != nil {
			return err
		}
		meta := feishuDeliveryMeta{
			BotID:           "bot-1",
			RemoteChatID:    "oc_group_1",
			RemoteUserID:    "ou_guest",
			ChatType:        "group",
			ReplyStyle:      "card",
			ReplyMention:    "requester",
			HideLocal:       true,
			ReactionAck:     true,
			ReactionID:      "react-1",
			StreamCardID:    "card-1",
			StreamMessageID: "om_stream",
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?)", exec.run.ID, store.JSON(meta))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Non-admin Feishu sender is blocked with 403 Forbidden.
	var appErr *Error
	if _, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-feishu-admin", WatchCreateInput{
		Name:            "Guest watch attempt",
		Prompt:          "Poll forever",
		IntervalMinutes: 5,
	}); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for non-admin Feishu user, got %v", err)
	}

	// Promote sender in meta to admin and set session selection so sendLocked can accept a watch fire.
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE feishu_delivery_meta SET data=json_set(data,'$.remoteUserId','ou_admin') WHERE run_id=?", exec.run.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE sessions SET data=json_set(data,'$.selection',json(?)) WHERE id=?", store.JSON(profileRuntimeSelection(exec.profile)), sess.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Regular desktop sends on Feishu chats remain blocked by checkDesktopChat.
	if _, err := a.Send(ctx, model.SendInput{
		CommandID: "desktop-feishu-blocked",
		ChatID:    sess.ChatID,
		Operation: "main",
		Text:      "desktop message",
		Delivery:  "queue",
	}); err == nil || !strings.Contains(err.Error(), "messaging channel") {
		t.Fatalf("expected desktop send on Feishu chat to stay blocked, got %v", err)
	}

	watch, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-feishu-admin", WatchCreateInput{
		Name:             "Feishu release watch",
		Prompt:           "Check deploy",
		IntervalMinutes:  10,
		DeliverToChannel: true,
	})
	if err != nil {
		t.Fatalf("CreateSessionWatchCLI for Feishu admin failed: %v", err)
	}

	// Firing the watch via sendAutomationLocked must bypass checkDesktopChat for Feishu chats
	// and must NOT enqueue an upfront channel delivery before completion.
	a.mu.Lock()
	fireErr := a.sendAutomationLocked(ctx, automationFire{
		id:      ID(),
		trigger: "schedule",
		plan:    watch,
		target:  watch.EffectiveTargets()[0],
	})
	a.mu.Unlock()
	if fireErr != nil {
		t.Fatalf("sendAutomationLocked on Feishu session watch failed: %v", fireErr)
	}
	var firedRunID string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT run_id FROM automation_runs WHERE automation_id=? ORDER BY rowid DESC LIMIT 1", watch.ID).Scan(&firedRunID); err != nil || firedRunID == "" {
		t.Fatalf("expected accepted run for Feishu watch fire: id=%q err=%v", firedRunID, err)
	}
	var upfront int
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM channel_deliveries WHERE run_id=?", firedRunID).Scan(&upfront); err != nil || upfront != 0 {
		t.Fatalf("expected 0 upfront channel deliveries for watch fire, got %d err=%v", upfront, err)
	}

	// Failed watch run with DeliverToChannel=true must enqueue delivery with sanitized feishu_delivery_meta.
	failedRun := model.Run{
		ID:           "watch-feishu-fail",
		SessionID:    sess.ID,
		ChatID:       sess.ChatID,
		AgentID:      sess.AgentID,
		AutomationID: watch.ID,
		Status:       "failed",
		Quiet:        true,
		CreatedAt:    now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := store.InsertRun(tx, &failedRun, "cmd-feishu-fail", "h-feishu-fail"); err != nil {
			return err
		}
		return a.enqueueWatchChannelDeliveryTx(ctx, tx, failedRun)
	}); err != nil {
		t.Fatal(err)
	}
	var bindingID, msgID string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT binding_id, message_id FROM channel_deliveries WHERE run_id=? AND part='answer'", failedRun.ID).Scan(&bindingID, &msgID); err != nil {
		t.Fatalf("expected channel delivery for failed Feishu watch run: %v", err)
	}
	if bindingID != "bot-1" || msgID != "om_feishu_1" {
		t.Fatalf("unexpected Feishu watch delivery target: binding=%q msg=%q", bindingID, msgID)
	}
	meta, err := store.Get[feishuDeliveryMeta](ctx, a.Store.ReadDB(), "SELECT data FROM feishu_delivery_meta WHERE run_id=?", failedRun.ID)
	if err != nil {
		t.Fatalf("load watch feishu_delivery_meta: %v", err)
	}
	if meta.RemoteChatID != "oc_group_1" || !meta.HideLocal || meta.ReactionAck || meta.ReactionID != "" || meta.StreamCardID != "" || meta.StreamMessageID != "" {
		t.Fatalf("unexpected sanitized feishu_delivery_meta: %+v", meta)
	}
}

func TestChannelSessionBuiltinSkillBundling(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	nonePaths, err := a.ensureBuiltinSkillPaths(builtinSkillsNone)
	if err != nil || len(nonePaths) != 0 {
		t.Fatalf("builtinSkillsNone = (%v, %v), want empty", nonePaths, err)
	}
	chanPaths, err := a.ensureBuiltinSkillPaths(builtinSkillsChannel)
	if err != nil || len(chanPaths) != 1 || filepath.Base(chanPaths[0]) != "lever-watch" {
		t.Fatalf("builtinSkillsChannel = (%v, %v), want only lever-watch", chanPaths, err)
	}
	fullPaths, err := a.ensureBuiltinSkillPaths(builtinSkillsFull)
	if err != nil || len(fullPaths) != 4 {
		t.Fatalf("builtinSkillsFull = (%v, %v), want 4 skills", fullPaths, err)
	}
}

func TestActionableAutomationInjectsNotifyPromotionDirective(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	exec, sess := seedWatchExecution(t, a, "actionable-prompt", "tok-ap", "", true)
	savePlan := func(name, notifyPolicy string) model.Automation {
		t.Helper()
		plan, err := a.SaveAutomation(ctx, "", model.AutomationInput{
			Name:   name,
			Prompt: "Check waiting threads.",
			Trigger: model.AutomationTrigger{
				Kind:     "schedule",
				Schedule: &model.AutomationSchedule{Time: "17:30", Timezone: "UTC"},
			},
			Destination:  model.AutomationDestination{Mode: "topic", AgentID: sess.AgentID},
			NotifyPolicy: notifyPolicy,
			WorkItem:     new(false),
		})
		if err != nil {
			t.Fatalf("SaveAutomation(%s): %v", notifyPolicy, err)
		}
		return plan
	}

	actionablePlan := savePlan("Feishu waiting check", "actionable")
	silentPlan := savePlan("Silent check", "silent")
	alwaysPlan := savePlan("Always check", "always")

	// Actionable quiet automation gets the lever run notify promotion directive.
	runActionable := exec.run
	runActionable.AutomationID = actionablePlan.ID
	runActionable.Quiet = true
	gotActionable := exec.providerInput(runActionable)
	if !strings.Contains(gotActionable.TaskPrompt, "lever run notify") {
		t.Fatalf("expected actionable automation TaskPrompt to mention lever run notify, got %q", gotActionable.TaskPrompt)
	}

	// Already-promoted actionable run or memory-review run does not get duplicate directive.
	runPromoted := runActionable
	runPromoted.Quiet = false
	if got := exec.providerInput(runPromoted).TaskPrompt; strings.Contains(got, "lever run notify") {
		t.Fatalf("promoted run should not inject actionable directive, got %q", got)
	}
	runMemReview := runActionable
	runMemReview.MemoryReview = "review"
	if got := exec.providerInput(runMemReview).TaskPrompt; strings.Contains(got, "lever run notify") {
		t.Fatalf("memory review run should not inject actionable directive, got %q", got)
	}

	// Silent automation gets the silent errors-only directive (not actionable); always gets none.
	runSilent := exec.run
	runSilent.AutomationID = silentPlan.ID
	runSilent.Quiet = true
	if got := exec.providerInput(runSilent).TaskPrompt; !strings.Contains(got, "silent (errors-only)") || strings.Contains(got, "actionable-only") {
		t.Fatalf("silent automation should inject silent errors-only directive, got %q", got)
	}
	runAlways := exec.run
	runAlways.AutomationID = alwaysPlan.ID
	runAlways.Quiet = false
	if got := exec.providerInput(runAlways).TaskPrompt; got != "" {
		t.Fatalf("always automation should not inject TaskPrompt, got %q", got)
	}

	// Composes cleanly with an assigned Lever task.
	runWithTask := runActionable
	runWithTask.Task = &model.RunTask{ID: "task-1"}
	gotWithTask := exec.providerInput(runWithTask)
	if !strings.Contains(gotWithTask.TaskPrompt, "lever task complete") || !strings.Contains(gotWithTask.TaskPrompt, "lever run notify") {
		t.Fatalf("expected both task and actionable directives, got %q", gotWithTask.TaskPrompt)
	}
}

func TestSilentAutomationSuppressesNonErrorNotifyAndKeepsSessionQuiet(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	execSilent, sessSilent := seedWatchExecution(t, a, "silent-plan", "tok-silent-plan", "", true)
	silentPlan, err := a.SaveAutomation(ctx, "", model.AutomationInput{
		Name:   "Daily repo sync",
		Prompt: "Sync git repositories.",
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"},
		},
		Destination:  model.AutomationDestination{Mode: "topic", AgentID: sessSilent.AgentID},
		NotifyPolicy: "silent",
		WorkItem:     new(false),
	})
	if err != nil {
		t.Fatalf("SaveAutomation(silent): %v", err)
	}
	execSilent.mu.Lock()
	execSilent.run.AutomationID = silentPlan.ID
	execSilent.mu.Unlock()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE runs SET data=json_set(data,'$.automationId',?) WHERE id=?", silentPlan.ID, execSilent.run.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO automation_runs(id,automation_id,target_id,agent_id,name,trigger,created_at,run_id,status,work_item,done) VALUES('ar-silent',?,'',?,?,'schedule',?,?,'running',0,0)",
			silentPlan.ID, sessSilent.AgentID, silentPlan.Name, now(), execSilent.run.ID)
		return err
	}); err != nil {
		t.Fatalf("link silent automation run: %v", err)
	}

	// 1. Routine informational lever run notify is suppressed without promoting or alerting.
	resInfo, err := a.RunNotifyCLI(ctx, "Bearer tok-silent-plan", RunNotifyInput{
		Title: "Synced 5 repos",
		Body:  "All fast-forwarded cleanly",
		Key:   "daily-sync-ok",
	})
	if err != nil || resInfo.Notified || resInfo.Promoted || !resInfo.Suppressed || resInfo.Reason == "" {
		t.Fatalf("silent info RunNotifyCLI = (%+v, %v), want suppressed", resInfo, err)
	}

	// 2. Bare promote-only notify is also suppressed.
	resBare, err := a.RunNotifyCLI(ctx, "Bearer tok-silent-plan", RunNotifyInput{})
	if err != nil || resBare.Notified || resBare.Promoted || !resBare.Suppressed {
		t.Fatalf("silent bare RunNotifyCLI = (%+v, %v), want suppressed", resBare, err)
	}

	// 3. Non-error --follow open is suppressed while --follow list still works.
	resFollowOpen, err := a.RunNotifyCLI(ctx, "Bearer tok-silent-plan", RunNotifyInput{
		Follow:   "open",
		Key:      "matter-1",
		Evidence: "msg-1",
		Title:    "Routine update",
		Actions:  []model.NotificationAction{{ID: "ok", Label: "OK"}},
	})
	if err != nil || resFollowOpen.Notified || resFollowOpen.Promoted || !resFollowOpen.Suppressed {
		t.Fatalf("silent follow open = (%+v, %v), want suppressed", resFollowOpen, err)
	}
	resFollowList, err := a.RunNotifyCLI(ctx, "Bearer tok-silent-plan", RunNotifyInput{Follow: "list"})
	if err != nil || resFollowList.Suppressed {
		t.Fatalf("silent follow list = (%+v, %v), want allowed", resFollowList, err)
	}

	// 4. Creating a board triage issue from a silent automation does not promote the quiet Topic.
	if _, err := a.CreateAgentIssueCLI(ctx, "Bearer tok-silent-plan", model.WorkItemInput{
		Title:      "Optional follow-up",
		RequestKey: "silent-issue-1",
	}); err != nil {
		t.Fatalf("CreateAgentIssueCLI in silent automation: %v", err)
	}

	// 5. RunSilenceCLI still succeeds because no real notify happened.
	if sRes, err := a.RunSilenceCLI(ctx, "Bearer tok-silent-plan"); err != nil || !sRes.Silenced {
		t.Fatalf("RunSilenceCLI after suppressed notify = (%+v, %v)", sRes, err)
	}

	execSilent.mu.Lock()
	if !execSilent.run.Quiet || execSilent.run.CustomNotified || execSilent.run.NotifyPromoted || len(execSilent.run.Notifications) != 0 {
		execSilent.mu.Unlock()
		t.Fatalf("expected silent run to stay quiet and unnotified, got %+v", execSilent.run)
	}
	completedSilent := execSilent.run
	completedSilent.Status = "completed"
	completedSilent.FinishedAt = now()
	completedSilent.Items = []model.Item{{ID: "t1", Kind: "text", Text: "Synced 5 repos", Status: "completed"}}
	execSilent.mu.Unlock()

	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.SaveRun(tx, completedSilent)
	}); err != nil {
		t.Fatalf("SaveRun completed silent: %v", err)
	}
	actSilent, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", sessSilent.ID)
	if err != nil {
		t.Fatalf("load silent session activity: %v", err)
	}
	if !actSilent.BackgroundOnly || actSilent.UnreadSequence != 0 {
		t.Fatalf("silent completed session must stay backgroundOnly without unread, got %+v", actSilent)
	}
	events, err := store.List[model.Event](ctx, a.Store.ReadDB(), "SELECT data FROM events WHERE json_extract(data,'$.type')='script-notification'")
	if err != nil || len(events) != 0 {
		t.Fatalf("expected zero script-notification events for suppressed silent run, got %+v err=%v", events, err)
	}

	// 6. Explicit --error alert on a silent automation STILL surfaces (Silent · errors only).
	execSilentErr, sessSilentErr := seedWatchExecution(t, a, "silent-err", "tok-silent-err", silentPlan.ID, true)
	resErr, err := a.RunNotifyCLI(ctx, "Bearer tok-silent-err", RunNotifyInput{
		Title: "Sync failed",
		Body:  "GitHub token expired",
		Error: true,
	})
	if err != nil || !resErr.Notified || !resErr.Promoted || resErr.Suppressed {
		t.Fatalf("silent --error RunNotifyCLI = (%+v, %v), want notified & promoted", resErr, err)
	}
	execSilentErr.mu.Lock()
	completedErr := execSilentErr.run
	completedErr.Status = "completed"
	completedErr.FinishedAt = now()
	execSilentErr.mu.Unlock()
	if completedErr.Quiet || !completedErr.CustomNotified || len(completedErr.Notifications) != 1 || completedErr.Notifications[0].Severity != "error" {
		t.Fatalf("expected --error alert to promote silent run with error severity, got %+v", completedErr)
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.SaveRun(tx, completedErr)
	}); err != nil {
		t.Fatalf("SaveRun silent error-notified: %v", err)
	}
	actErr, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", sessSilentErr.ID)
	if err != nil {
		t.Fatalf("load error-notified session activity: %v", err)
	}
	if actErr.BackgroundOnly || actErr.UnreadSequence == 0 {
		t.Fatalf("expected --error alert on silent automation to surface unread, got %+v", actErr)
	}

	// 7. Actionable automation still promotes normally on both CreateAgentIssueCLI and non-error RunNotifyCLI.
	execAct, sessAct := seedWatchExecution(t, a, "actionable-plan", "tok-actionable-plan", "", true)
	actionablePlan, err := a.SaveAutomation(ctx, "", model.AutomationInput{
		Name:   "Actionable check",
		Prompt: "Check alerts.",
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{Time: "09:00", Timezone: "UTC"},
		},
		Destination:  model.AutomationDestination{Mode: "topic", AgentID: sessAct.AgentID},
		NotifyPolicy: "actionable",
		WorkItem:     new(false),
	})
	if err != nil {
		t.Fatalf("SaveAutomation(actionable): %v", err)
	}
	execAct.mu.Lock()
	execAct.run.AutomationID = actionablePlan.ID
	execAct.mu.Unlock()
	if _, err := a.CreateAgentIssueCLI(ctx, "Bearer tok-actionable-plan", model.WorkItemInput{
		Title:      "Actionable proposal",
		RequestKey: "act-issue-1",
	}); err != nil {
		t.Fatalf("CreateAgentIssueCLI in actionable automation: %v", err)
	}
	execAct.mu.Lock()
	actPromoted := !execAct.run.Quiet
	execAct.mu.Unlock()
	if !actPromoted {
		t.Fatal("expected CreateAgentIssueCLI to keep promoting actionable automations")
	}
}
