package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

type fakeRemoteCollaborator struct {
	mu           sync.Mutex
	targets      []model.RemoteAgentTarget
	submitFn     func(ctx context.Context, scope model.SharedScope, intent p.Intent) (p.InboxItem, error)
	lookupFn     func(ctx context.Context, scope model.SharedScope, deviceID, commandID string) (p.InboxItem, error)
	submittedIDs []string
}

func (f *fakeRemoteCollaborator) ListRemoteTargets(_ context.Context, _ *model.SharedScope) ([]model.RemoteAgentTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]model.RemoteAgentTarget(nil), f.targets...), nil
}

func (f *fakeRemoteCollaborator) SubmitRemoteIntent(ctx context.Context, scope model.SharedScope, intent p.Intent) (p.InboxItem, error) {
	f.mu.Lock()
	f.submittedIDs = append(f.submittedIDs, intent.ID)
	fn := f.submitFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, scope, intent)
	}
	return p.InboxItem{}, errors.New("not configured")
}

func (f *fakeRemoteCollaborator) LookupRemoteCommand(ctx context.Context, scope model.SharedScope, deviceID, commandID string) (p.InboxItem, error) {
	f.mu.Lock()
	fn := f.lookupFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, scope, deviceID, commandID)
	}
	return p.InboxItem{}, errors.New("not found")
}

func (f *fakeRemoteCollaborator) ReadRemoteChat(_ context.Context, _ model.SharedScope, _, _ string) ([]p.Record, error) {
	return nil, nil
}

func seedDelegationPair(t *testing.T, a *App, label string) (*execution, model.Agent, model.Provider) {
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
	dir := t.TempDir()
	worker, err := a.SaveAgent(ctx, model.Agent{
		Name: "Worker " + label,
		Profile: model.Profile{
			Provider: conn.ID,
			Scope:    model.Scope{Roots: []model.Root{{ID: "rw-" + label, Path: dir}}, PrimaryRootID: "rw-" + label},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent worker: %v", err)
	}
	lead, err := a.SaveAgent(ctx, model.Agent{
		Name: "Lead " + label,
		Profile: model.Profile{
			Provider:         conn.ID,
			DelegationPolicy: model.DelegationPolicyAll,
			Scope:            model.Scope{Roots: []model.Root{{ID: "rl-" + label, Path: dir}}, PrimaryRootID: "rl-" + label},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent lead: %v", err)
	}
	chat, err := a.CreateChat(ctx, lead.ID, "Lead Chat "+label)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	sess := model.Session{
		ID:        "sess-lead-" + label,
		ChatID:    chat.ID,
		AgentID:   lead.ID,
		Kind:      "main",
		Scope:     lead.Profile.Scope,
		Selection: profileRuntimeSelection(lead.Profile),
		CreatedAt: now(),
	}
	run := model.Run{
		ID:        "run-lead-" + label,
		SessionID: sess.ID,
		ChatID:    chat.ID,
		AgentID:   lead.ID,
		Status:    "running",
		Selection: sess.Selection,
		CreatedAt: now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, chat.ID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		return store.InsertRun(tx, &run, "cmd-lead-"+label, "hash-lead-"+label)
	}); err != nil {
		t.Fatalf("seed lead: %v", err)
	}
	execCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	parent := &execution{
		app:                a,
		ctx:                execCtx,
		cancel:             cancel,
		run:                run,
		session:            sess,
		profile:            lead.Profile,
		provider:           conn,
		delegationPolicy:   model.DelegationPolicyAll,
		delegationMaxDepth: model.MaxDelegationHops,
		requests:           map[string]chan model.Answer{},
	}
	return parent, worker, conn
}

func TestLocalDelegationAtomicPersistenceAndDeterministicReply(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	parent, worker, _ := seedDelegationPair(t, a, "atomic")

	// 1. Atomic rollback: if sendLocked fails (e.g., target workspace missing on disk),
	// no orphan delegations or chats row should be persisted.
	brokenWorker, err := a.SaveAgent(ctx, model.Agent{
		Name: "Broken Worker",
		Profile: model.Profile{
			Provider: parent.provider.ID,
			Scope:    model.Scope{Roots: []model.Root{{ID: "rb", Path: t.TempDir()}}, PrimaryRootID: "rb"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Point brokenWorker's scope directly at a nonexistent path in DB so checkSessionScope fails inside sendLocked.
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		brokenWorker.Profile.Scope.Roots[0].Path = "/nonexistent/lever/test/path/does-not-exist"
		_, err := tx.Exec("UPDATE agents SET data=? WHERE id=?", store.JSON(brokenWorker), brokenWorker.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.startDelegation(ctx, parent, delegateInput{
		AgentID:    brokenWorker.ID,
		RequestKey: "rk-rollback",
		Task:       "Should roll back cleanly",
		Workspace:  "agent",
	}, nil); err == nil {
		t.Fatal("expected startDelegation to fail when target scope is missing")
	}
	var orphanDelegCount int
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM delegations WHERE parent_run_id=? AND request_key='rk-rollback'", parent.run.ID).Scan(&orphanDelegCount); err != nil || orphanDelegCount != 0 {
		t.Fatalf("expected 0 orphan delegations after failed sendLocked, got %d (err=%v)", orphanDelegCount, err)
	}

	// 1b. Atomic startDelegation success + idempotent replay + conflict.
	startIn := delegateInput{
		AgentID:    worker.ID,
		RequestKey: "rk-atomic-start",
		Task:       "Inspect architecture",
		Workspace:  "inherit",
	}
	started1, err := a.startDelegation(ctx, parent, startIn, nil)
	if err != nil {
		t.Fatalf("startDelegation: %v", err)
	}
	if started1.ID == "" || started1.RunID == "" || started1.SessionID == "" || started1.ChatID == "" || started1.Turn != 1 {
		t.Fatalf("unexpected startDelegation result: %+v", started1)
	}
	// Both delegations and delegation_runs must be persisted atomically with the run.
	var startDRChild string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT child_run_id FROM delegation_runs WHERE delegation_id=? AND parent_run_id=? AND request_key=?", started1.ID, parent.run.ID, startIn.RequestKey).Scan(&startDRChild); err != nil || startDRChild != started1.RunID {
		t.Fatalf("expected atomic delegation_runs row for startDelegation, got (%q, %v), want %q", startDRChild, err, started1.RunID)
	}
	started2, err := a.startDelegation(ctx, parent, startIn, nil)
	if err != nil || started2.ID != started1.ID || started2.RunID != started1.RunID {
		t.Fatalf("idempotent startDelegation replay = (%+v, %v), want (%s, %s)", started2, err, started1.ID, started1.RunID)
	}
	if _, err := a.startDelegation(ctx, parent, delegateInput{
		AgentID:    worker.ID,
		RequestKey: "rk-atomic-start",
		Task:       "Different task for same key",
		Workspace:  "inherit",
	}, nil); err == nil {
		t.Fatal("expected conflict on startDelegation requestKey reuse with different task")
	}

	// 2. Atomic delegateReply + deterministic CommandID.
	// Seed a paused delegation session so reply stays queued cleanly for inspection without spawning an external binary.
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		dChat := model.Chat{ID: "chat-d1", AgentID: worker.ID, Title: "Delegations", Source: "delegation", CreatedAt: now(), UpdatedAt: now()}
		dSess := model.Session{ID: "sess-d1", ChatID: dChat.ID, AgentID: worker.ID, Kind: "topic", ParentRunID: parent.run.ID, Scope: worker.Profile.Scope, Selection: profileRuntimeSelection(worker.Profile), QueuePaused: true, CreatedAt: now()}
		firstRun := model.Run{ID: "child-run-1", SessionID: dSess.ID, ChatID: dChat.ID, AgentID: worker.ID, Status: "completed", Operation: "topic", LocalDelegation: true, CreatedAt: now(), FinishedAt: now(), Items: []model.Item{{ID: "t1", Kind: "text", Status: "completed", Text: "Done turn 1"}}}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", dChat.ID, worker.ID, store.JSON(dChat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", dSess.ID, dChat.ID, "topic", store.JSON(dSess)); err != nil {
			return err
		}
		if err := store.InsertRun(tx, &firstRun, model.DelegationCommandPrefix+"del-atomic-1", "h-first"); err != nil {
			return err
		}
		// Keep a dummy queued run so QueuePaused stays true and reply stays queued without spawning codex!
		holdRun := model.Run{ID: "child-hold", SessionID: dSess.ID, ChatID: dChat.ID, AgentID: worker.ID, Status: "queued", Operation: "reply", CreatedAt: now()}
		if err := store.InsertRun(tx, &holdRun, "cmd-hold", "h-hold"); err != nil {
			return err
		}
		d := model.Delegation{ID: "del-atomic-1", ParentSessionID: parent.session.ID, ParentRunID: parent.run.ID, AgentID: worker.ID, AgentName: worker.Name, ChatID: dChat.ID, SessionID: dSess.ID, RunID: firstRun.ID, RunIDs: []string{firstRun.ID}, Turn: 1, Workspace: "inherit", AutoWake: true}
		if _, err := tx.Exec("INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES(?,?,?,?,?)", d.ID, parent.run.ID, "rk-start", "ih-start", store.JSON(d)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,receipt_consumed,wake_run_id,created_at)
VALUES('dr-1','del-atomic-1',?,?,'child-run-1','rk-start','ih-start',1,1,0,'',?)`, parent.session.ID, parent.run.ID, now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	replyIn := delegateReplyInput{
		ID:         "del-atomic-1",
		RequestKey: "rk-reply-1",
		Message:    "Please also update docs",
	}
	d1, err := a.delegateReply(ctx, parent, replyIn)
	if err != nil {
		t.Fatalf("delegateReply: %v", err)
	}
	if d1.RunID == "" || d1.Turn != 2 {
		t.Fatalf("unexpected delegateReply result: %+v", d1)
	}
	// Verify deterministic CommandID derived from (parentRunID, requestKey).
	wantCmdID := model.DelegationCommandPrefix + "reply:" + hash([]string{parent.run.ID, replyIn.RequestKey})
	var gotCmdID string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT command_id FROM runs WHERE id=?", d1.RunID).Scan(&gotCmdID); err != nil {
		t.Fatal(err)
	}
	if gotCmdID != wantCmdID {
		t.Fatalf("delegateReply command_id = %q, want deterministic %q", gotCmdID, wantCmdID)
	}
	// Verify delegation_runs row was persisted atomically in the same transaction.
	var drChildID string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT child_run_id FROM delegation_runs WHERE parent_run_id=? AND request_key=?", parent.run.ID, replyIn.RequestKey).Scan(&drChildID); err != nil || drChildID != d1.RunID {
		t.Fatalf("delegation_runs child_run_id = (%q, %v), want %q", drChildID, err, d1.RunID)
	}
	// Idempotent retry returns exact same RunID and Turn without duplicating runs.
	d2, err := a.delegateReply(ctx, parent, replyIn)
	if err != nil {
		t.Fatalf("delegateReply retry: %v", err)
	}
	if d2.RunID != d1.RunID || d2.Turn != d1.Turn {
		t.Fatalf("delegateReply retry = %+v, want RunID=%q Turn=%d", d2, d1.RunID, d1.Turn)
	}
	// Conflicting payload on same requestKey fails cleanly.
	if _, err := a.delegateReply(ctx, parent, delegateReplyInput{
		ID:         "del-atomic-1",
		RequestKey: "rk-reply-1",
		Message:    "Different payload",
	}); err == nil {
		t.Fatal("expected conflict on reused requestKey with different payload")
	}

	// 3. Atomic receipt consumption inside deliverPendingDelegationReceiptsLocked.
	// Complete parent run and pause parent session queue? Wait: deliverPendingDelegationReceiptsLocked skips if queuePaused && hasQueued.
	// Instead, keep parent session unpaused with a dummy queued run? No, hasUserQueued blocks receipt delivery.
	// Let's keep parent session active? No, deliverPendingDelegationReceiptsLocked skips if hasActiveSessionLocked.
	// If we insert a pending delegation receipt and call deliverPendingDelegationReceiptsLocked while parent session has
	// a paused queue with NO queued runs, sendLocked clears queuePaused, inserts the wake run AND sets receipt_consumed=1 atomically!
	// Prevent launchLocked from executing external codex by setting a.closed = false, and wait for the single wake run to be created (codex failing fast is harmless or wait: mark parent.run as completed and verify DB immediately under a.mu).
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		// Mark parent run completed so dr-1 (child-run-1 completed) is eligible for receipt delivery.
		if _, err := tx.Exec("UPDATE runs SET status='completed', data=json_set(data,'$.status','completed') WHERE id=?", parent.run.ID); err != nil {
			return err
		}
		// Keep dr-2 (queued) not auto-wake so only dr-1 is pending.
		_, err := tx.Exec("UPDATE delegation_runs SET auto_wake=0 WHERE child_run_id=?", d1.RunID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Put a dummy active execution in a.active for a DIFFERENT session, wait: we want sendLocked NOT to spawn real codex.
	// Setting a.Store.Write with a channel? No: in deliverPendingDelegationReceiptsLocked, sendLocked creates the wake run
	// AND updates delegation_runs.receipt_consumed=1, wake_run_id=wakeRun.ID atomically inside sendLocked's transaction BEFORE advanceQueueLocked runs!
	a.mu.Lock()
	a.deliverPendingDelegationReceiptsLocked(parent.session.ID)
	// Even before unlocking a.mu (before any launched goroutine can complete), receipt_consumed and wake_run_id MUST already be committed!
	var consumed int
	var wakeRunID string
	err = a.Store.ReadDB().QueryRowContext(ctx, "SELECT receipt_consumed, wake_run_id FROM delegation_runs WHERE id='dr-1'").Scan(&consumed, &wakeRunID)
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if consumed != 1 || wakeRunID == "" {
		t.Fatalf("expected atomic receipt_consumed=1 and non-empty wake_run_id, got consumed=%d wake_run_id=%q", consumed, wakeRunID)
	}
	// Confirm wake_run_id actually exists in runs with command_id starting with delegation-receipt:.
	var wakeCmd string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT command_id FROM runs WHERE id=?", wakeRunID).Scan(&wakeCmd); err != nil || !strings.HasPrefix(wakeCmd, "delegation-receipt:") {
		t.Fatalf("expected wake run %q with delegation-receipt: command_id, got (%q, %v)", wakeRunID, wakeCmd, err)
	}
}

func TestRemoteDelegationRetryAfterFailureDoesNotReturnFalseSuccess(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	parent, _, _ := seedDelegationPair(t, a, "remote-retry")

	attempts := 0
	rc := &fakeRemoteCollaborator{
		targets: []model.RemoteAgentTarget{{
			HubID:      "hub-1",
			SpaceID:    "space-1",
			DeviceID:   "dev-remote-1",
			DeviceName: "MacMini",
			AgentID:    "ag-remote-1",
			Name:       "Remote Worker",
			Provider:   "codex",
			Model:      "gpt-5",
			Online:     true,
		}},
		submitFn: func(_ context.Context, _ model.SharedScope, intent p.Intent) (p.InboxItem, error) {
			attempts++
			if attempts == 1 {
				return p.InboxItem{}, errors.New("temporary network disconnect")
			}
			if attempts == 2 {
				return p.InboxItem{
					Receipt: p.Receipt{
						ID:        intent.ID,
						Status:    "accepted",
						ChatID:    "r-chat-1",
						SessionID: "r-sess-1",
						RunID:     "r-run-1",
					},
				}, nil
			}
			if attempts == 3 {
				return p.InboxItem{
					Receipt: p.Receipt{
						ID:     intent.ID,
						Status: "failed",
						Detail: "remote queue temporarily busy",
					},
				}, nil
			}
			return p.InboxItem{
				Receipt: p.Receipt{
					ID:        intent.ID,
					Status:    "accepted",
					ChatID:    "r-chat-1",
					SessionID: "r-sess-1",
					RunID:     "r-run-2",
				},
			}, nil
		},
	}
	a.SetRemoteCollaborator(rc)

	// 1. delegateRemote first attempt fails with network error.
	startIn := delegateInput{
		DeviceID:   "dev-remote-1",
		AgentID:    "ag-remote-1",
		RequestKey: "rk-rem-start",
		Task:       "Run remote tests",
	}
	if _, err := a.delegateRemote(ctx, parent, startIn); err == nil {
		t.Fatal("expected first delegateRemote attempt to return error")
	}
	var st, rid string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT status, run_id FROM remote_delegation_runs WHERE parent_run_id=? AND request_key=?", parent.run.ID, startIn.RequestKey).Scan(&st, &rid); err != nil {
		t.Fatal(err)
	}
	if st != "failed" || rid != "" {
		t.Fatalf("after failed first attempt: status=%q run_id=%q, want failed and empty", st, rid)
	}

	// 2. Retry delegateRemote with the SAME requestKey: must NOT return false success with empty RunID;
	// must re-submit with the exact same deterministic command_id and succeed!
	d, err := a.delegateRemote(ctx, parent, startIn)
	if err != nil {
		t.Fatalf("second delegateRemote retry failed: %v", err)
	}
	if d.RunID != "r-run-1" || d.ChatID != "r-chat-1" || d.SessionID != "r-sess-1" {
		t.Fatalf("unexpected delegation after retry: %+v", d)
	}
	rc.mu.Lock()
	if len(rc.submittedIDs) != 2 || rc.submittedIDs[0] != rc.submittedIDs[1] {
		t.Fatalf("expected retry to reuse identical deterministic command_id, got %v", rc.submittedIDs)
	}
	rc.mu.Unlock()

	// 3. Subsequent idempotent call after acceptance returns cached delegation without re-submitting.
	dCached, err := a.delegateRemote(ctx, parent, startIn)
	if err != nil || dCached.RunID != "r-run-1" {
		t.Fatalf("cached delegateRemote = (%+v, %v), want r-run-1", dCached, err)
	}
	rc.mu.Lock()
	if len(rc.submittedIDs) != 2 {
		t.Fatalf("expected no extra remote submission after acceptance, got %d", len(rc.submittedIDs))
	}
	rc.mu.Unlock()

	// 4. delegateReplyRemote first attempt fails (remote returned status='failed').
	replyIn := delegateReplyInput{
		ID:         d.ID,
		RequestKey: "rk-rem-reply",
		Message:    "Check logs too",
	}
	if _, err := a.delegateReplyRemote(ctx, parent, d, replyIn); err == nil {
		t.Fatal("expected first delegateReplyRemote attempt to fail")
	}
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT status, run_id FROM remote_delegation_runs WHERE parent_run_id=? AND request_key=?", parent.run.ID, replyIn.RequestKey).Scan(&st, &rid); err != nil {
		t.Fatal(err)
	}
	if st != "failed" || rid != "" {
		t.Fatalf("after failed reply attempt: status=%q run_id=%q, want failed and empty", st, rid)
	}

	// 5. Retry delegateReplyRemote with the SAME requestKey: re-submits cleanly with identical command_id and succeeds!
	dReply, err := a.delegateReplyRemote(ctx, parent, d, replyIn)
	if err != nil {
		t.Fatalf("second delegateReplyRemote retry failed: %v", err)
	}
	if dReply.RunID != "r-run-2" || dReply.Turn != 2 {
		t.Fatalf("unexpected delegation after reply retry: %+v", dReply)
	}
	rc.mu.Lock()
	if len(rc.submittedIDs) != 4 || rc.submittedIDs[2] != rc.submittedIDs[3] {
		t.Fatalf("expected reply retry to reuse identical deterministic command_id, got %v", rc.submittedIDs)
	}
	rc.mu.Unlock()
}
