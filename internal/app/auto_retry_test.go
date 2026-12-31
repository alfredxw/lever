package app

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func TestAutoRetryClassifyRunError(t *testing.T) {
	cases := []struct {
		err      string
		want     string
		wantHint time.Duration
	}{
		{"API Error: 503 Service Unavailable", autoRetryReasonTrans, 0},
		{"HTTP 429 Too Many Requests: retry-after 45 seconds", autoRetryReasonTrans, 45 * time.Second},
		{"server_overloaded: upstream connect error", autoRetryReasonTrans, 0},
		{"connection lost mid-response (ECONNRESET)", autoRetryReasonTrans, 0},
		{"usage_limit_exceeded: 5-hour limit reached, resets in 12 minutes", autoRetryReasonUsage, 12 * time.Minute},
		{"401 Unauthorized: OAuth token has expired (503)", "", 0},
		{"invalid_api_key: please run /login", "", 0},
		{"context_window_exceeded: prompt is too long", "", 0},
		{"model_not_found: gpt-99", "", 0},
		{"exit status 1 on port 5030", "", 0},
		{"exit 1 after 500 ms", "", 0},
		{"processed 502 items before validation error", "", 0},
		{"HTTP 503 (req-400-abc)", autoRetryReasonTrans, 0},
		{"status=504 gateway timeout", autoRetryReasonTrans, 0},
		{"Claude returned an empty response", autoRetryReasonTrans, 0},
		{`Antigravity background command "timeout 60 curl https://example.com" produced no output for 5 minutes and was stopped.`, "", 0},
		{`Antigravity background commands ("npm test -- 429", "go test ./...") did not finish within 30 minutes and were stopped.`, "", 0},
	}
	for _, tc := range cases {
		got, hint := ClassifyRunError(tc.err)
		if got != tc.want || hint != tc.wantHint {
			t.Errorf("ClassifyRunError(%q) = (%q, %v), want (%q, %v)", tc.err, got, hint, tc.want, tc.wantHint)
		}
	}
}

func TestAutoRetrySettingsAndOverview(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()

	got, err := a.AutoRetrySettings(t.Context())
	if err != nil {
		t.Fatalf("AutoRetrySettings: %v", err)
	}
	if !got.Enabled || got.MaxTransientRetries != model.DefaultMaxTransientRetries || !got.WaitForUsageReset {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	if _, err := a.SaveAutoRetrySettings(t.Context(), model.AutoRetrySettings{MaxTransientRetries: -1}); err == nil {
		t.Fatal("expected validation error for negative retries")
	}
	saved, err := a.SaveAutoRetrySettings(t.Context(), model.AutoRetrySettings{
		Enabled:             true,
		MaxTransientRetries: 3,
		WaitForUsageReset:   false,
	})
	if err != nil {
		t.Fatalf("SaveAutoRetrySettings: %v", err)
	}
	if saved.MaxTransientRetries != 3 || saved.WaitForUsageReset {
		t.Fatalf("unexpected saved settings: %+v", saved)
	}
	ov, err := a.Overview(t.Context())
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if ov.AutoRetrySettings != saved {
		t.Fatalf("overview autoRetrySettings = %+v, want %+v", ov.AutoRetrySettings, saved)
	}
}

func TestUnappliedRetryPreservesPendingTimer(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	wake := time.Now().Add(time.Hour)
	_, run := seedActiveRunForRecoveryTest(t, a, model.Run{
		ID: "failed", Status: "failed", ContinuationCommandID: "prior-retry",
		AutoRetryAt: wake.UTC().Format(time.RFC3339Nano), AutoRetryReason: autoRetryReasonTrans,
	})
	a.mu.Lock()
	a.scheduleAutoRetryTimerLocked(run.ID, wake)
	timer := a.autoRetryTimers[run.ID]
	a.mu.Unlock()

	if _, err := a.RetryWithProvider(t.Context(), run.ID, "retry", "missing-provider"); err == nil {
		t.Fatal("expected retry with unavailable provider to fail")
	}
	if _, err := a.RetryWithProvider(t.Context(), run.ID, "prior-retry", ""); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.CancelAutoRetry(cancelled, run.ID); err == nil {
		t.Fatal("expected cancelled transaction to fail")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if timer == nil || a.autoRetryTimers[run.ID] != timer {
		t.Fatal("uncommitted action removed the scheduled automatic retry")
	}
}

func TestRestartRollbackRearmsAutoRetry(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	_, run := seedActiveRunForRecoveryTest(t, a, model.Run{
		ID: "deferred", Status: "failed", AutoRetryAt: now(), AutoRetryReason: autoRetryReasonTrans,
	})
	a.mu.Lock()
	a.scheduleAutoRetryTimerLocked(run.ID, time.Now().Add(time.Hour))
	entry := a.autoRetryTimers[run.ID]
	entry.timer.Stop()
	a.closed = true
	a.mu.Unlock()
	// Deliver the timer deterministically while restart admission is closed.
	a.fireAutoRetry(run.ID, entry)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rollbackDesktopRestartLocked(nil)
	defer a.cancelAutoRetryTimerLocked(run.ID)
	if retry := a.autoRetryTimers[run.ID]; retry == nil || retry == entry {
		t.Fatal("restart rollback left an elapsed automatic retry without a timer")
	}
}

func TestCanContinueInterruptedRunIgnoresSyntheticClaudeRetryItems(t *testing.T) {
	session := model.Session{
		ID:        "s1",
		NativeID:  "native-1",
		Selection: model.Selection{Provider: "claude"},
	}
	onlySynthetic := model.Run{
		ID:        "r1",
		Status:    "failed",
		Selection: model.Selection{Provider: "claude"},
		Items: []model.Item{
			{ID: "claude-retry:1", Kind: "tool", Title: "Retrying API request"},
		},
	}
	if canContinueInterruptedRun(onlySynthetic, session) {
		t.Fatal("expected run with only synthetic claude-retry items not to take in-place continuation")
	}
	withRealItem := onlySynthetic
	withRealItem.Items = append(withRealItem.Items, model.Item{ID: "msg-1", Kind: "text", Text: "partial"})
	if !canContinueInterruptedRun(withRealItem, session) {
		t.Fatal("expected run with real progress items to allow in-place continuation")
	}
}

func TestReplaceDelegationRunIDUpdatesBothTables(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()

	ctx := t.Context()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		agent := model.Agent{ID: "a1", Name: "Agent 1"}
		chat := model.Chat{ID: "c1", AgentID: "a1", Title: "Chat 1", CreatedAt: now(), UpdatedAt: now()}
		sess := model.Session{ID: "s1", ChatID: "c1", AgentID: "a1", Kind: "main", CreatedAt: now()}
		parent := model.Run{ID: "parent-1", SessionID: "s1", ChatID: "c1", AgentID: "a1", Status: "completed", CreatedAt: now()}
		oldChild := model.Run{ID: "child-old", SessionID: "s1", ChatID: "c1", AgentID: "a1", Status: "failed", CreatedAt: now()}
		newChild := model.Run{ID: "child-new", SessionID: "s1", ChatID: "c1", AgentID: "a1", Status: "running", CreatedAt: now()}
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, sess.ChatID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		for i, r := range []model.Run{parent, oldChild, newChild} {
			if err := store.InsertRun(tx, &r, "cmd-"+r.ID, "hash-"+string(rune('a'+i))); err != nil {
				return err
			}
		}
		deleg := model.Delegation{
			ID:              "d1",
			ParentSessionID: "s1",
			ParentRunID:     "parent-1",
			AgentID:         "a1",
			ChatID:          "c1",
			SessionID:       "s1",
			RunID:           "child-old",
			RunIDs:          []string{"child-old"},
			Turn:            1,
		}
		if _, err := tx.Exec("INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES(?,?,?,?,?)", deleg.ID, deleg.ParentRunID, "rk1", "ih1", store.JSON(deleg)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
			VALUES('dr1','d1','s1','parent-1','child-old','rk1','ih1',1,1,0,'',?)`, now()); err != nil {
			return err
		}
		return replaceDelegationRunID(ctx, tx, "child-old", "child-new")
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	gotDeleg, err := store.Get[model.Delegation](ctx, a.Store.DB, "SELECT data FROM delegations WHERE id='d1'")
	if err != nil {
		t.Fatalf("get delegation: %v", err)
	}
	if gotDeleg.RunID != "child-new" || len(gotDeleg.RunIDs) != 1 || gotDeleg.RunIDs[0] != "child-new" {
		t.Fatalf("delegations.data not updated: %+v", gotDeleg)
	}
	var drChild string
	if err := a.Store.DB.QueryRowContext(ctx, "SELECT child_run_id FROM delegation_runs WHERE id='dr1'").Scan(&drChild); err != nil {
		t.Fatalf("get delegation_runs: %v", err)
	}
	if drChild != "child-new" {
		t.Fatalf("delegation_runs.child_run_id = %q, want child-new", drChild)
	}
}

func TestHasPendingDelegationReceiptsRespectsAutoRetryAt(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()

	ctx := t.Context()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		agent := model.Agent{ID: "a1", Name: "Agent 1"}
		chat := model.Chat{ID: "c1", AgentID: "a1", Title: "Chat 1", CreatedAt: now(), UpdatedAt: now()}
		sess := model.Session{ID: "s1", ChatID: "c1", AgentID: "a1", Kind: "main", CreatedAt: now()}
		parent := model.Run{ID: "parent-1", SessionID: "s1", ChatID: "c1", AgentID: "a1", Status: "completed", CreatedAt: now()}
		child := model.Run{ID: "child-1", SessionID: "s1", ChatID: "c1", AgentID: "a1", Status: "failed", AutoRetryAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano), CreatedAt: now()}
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, sess.ChatID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		if err := store.InsertRun(tx, &parent, "cmd-p", "hp"); err != nil {
			return err
		}
		if err := store.InsertRun(tx, &child, "cmd-c", "hc"); err != nil {
			return err
		}
		deleg := model.Delegation{ID: "d1", ParentSessionID: "s1", ParentRunID: "parent-1", AgentID: "a1", ChatID: "c1", SessionID: "s1", RunID: "child-1", RunIDs: []string{"child-1"}, Turn: 1}
		if _, err := tx.Exec("INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES(?,?,?,?,?)", deleg.ID, deleg.ParentRunID, "rk1", "ih1", store.JSON(deleg)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
			VALUES('dr1','d1','s1','parent-1','child-1','rk1','ih1',1,1,0,'',?)`, now())
		return err
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	a.mu.Lock()
	pendingBefore := a.hasPendingDelegationReceiptsLocked("s1")
	activeBefore := a.hasActiveDelegationsLocked("s1")
	a.mu.Unlock()
	if pendingBefore {
		t.Fatal("expected pending receipts to be false while child has scheduled autoRetryAt")
	}
	if !activeBefore {
		t.Fatal("expected active delegations to be true while child has scheduled autoRetryAt")
	}
	if _, err := a.CancelAutoRetry(ctx, "child-1"); err != nil {
		t.Fatalf("CancelAutoRetry: %v", err)
	}
	a.mu.Lock()
	pendingAfter := a.hasPendingDelegationReceiptsLocked("s1")
	a.mu.Unlock()
	if !pendingAfter {
		t.Fatal("expected pending receipts to become true after CancelAutoRetry clears autoRetryAt")
	}
}
