package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func seedCLIExecution(t *testing.T, a *App, suffix, token string, prov model.Provider, permission string, unattended, disableWrites bool, memReview string) (*execution, model.Session) {
	t.Helper()
	ctx := t.Context()
	conn, err := a.SaveProvider(ctx, ProviderInput{
		Provider: model.Provider{
			PluginID:       "lever.codex",
			ContributionID: "codex",
			Type:           "codex",
			Name:           "CLI Policy runtime " + suffix,
			Enabled:        true,
		},
	})
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "CLI Policy Agent " + suffix,
		Profile: model.Profile{
			Provider: conn.ID,
			Scope:    model.Scope{Roots: []model.Root{{Path: t.TempDir()}}},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}
	chat, err := a.CreateChat(ctx, agent.ID, "Chat "+suffix)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	sess := model.Session{
		ID:        ID(),
		ChatID:    chat.ID,
		AgentID:   agent.ID,
		Kind:      "topic",
		Title:     "Topic " + suffix,
		Scope:     agent.Profile.Scope,
		Selection: model.Selection{Provider: prov.ID, Permission: permission},
		CreatedAt: now(),
	}
	run := model.Run{
		ID:                ID(),
		SessionID:         sess.ID,
		ChatID:            chat.ID,
		AgentID:           agent.ID,
		Status:            "running",
		Selection:         sess.Selection,
		DisableWriteTools: disableWrites,
		MemoryReview:      memReview,
		CreatedAt:         now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, chat.ID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		return store.InsertRun(tx, &run, ID(), "")
	}); err != nil {
		t.Fatalf("seed session/run: %v", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e := &execution{
		app:          a,
		ctx:          runCtx,
		cancel:       cancel,
		run:          run,
		session:      sess,
		profile:      agent.Profile,
		provider:     prov,
		requests:     map[string]chan model.Answer{},
		token:        "mcp-" + token,
		contextToken: token,
		unattended:   unattended,
	}
	a.mu.Lock()
	a.active[run.ID] = e
	a.mu.Unlock()
	t.Cleanup(func() {
		a.mu.Lock()
		delete(a.active, run.ID)
		a.mu.Unlock()
	})
	return e, sess
}

func TestOperatorCLIPolicyModesAndProviders(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// Invalid / empty tokens fail both read and write with 401.
	for _, bad := range []string{"", "Bearer missing-token"} {
		var appErr *Error
		if err := a.AuthorizeOperatorCLIRead(ctx, bad); !errors.As(err, &appErr) || appErr.Status != http.StatusUnauthorized {
			t.Fatalf("read(%q) = %v, want 401", bad, err)
		}
		if err := a.AuthorizeOperatorCLIWrite(ctx, bad, CLIAccessAction{Title: "Test"}); !errors.As(err, &appErr) || appErr.Status != http.StatusUnauthorized {
			t.Fatalf("write(%q) = %v, want 401", bad, err)
		}
	}

	// Normalized full_access across Codex, Claude, Pi, Antigravity (turbo), and ACP (yolo) allows reads & writes directly.
	fullCases := []struct {
		name string
		prov model.Provider
		perm string
	}{
		{"codex", model.Provider{ID: "codex", Type: "codex"}, "full_access"},
		{"claude", model.Provider{ID: "claude", Type: "claude"}, "full_access"},
		{"pi", model.Provider{ID: "pi", Type: "pi"}, "full_access"},
		{"antigravity", model.Provider{ID: "agy", Type: "antigravity", Command: "agy"}, "turbo"},
		{"acp-full", model.Provider{ID: "acp", Type: "acp"}, "full_access"},
		{"acp-yolo", model.Provider{ID: "acp", Type: "acp"}, "yolo"},
	}
	for _, tc := range fullCases {
		tok := "tok-full-" + tc.name
		seedCLIExecution(t, a, tc.name, tok, tc.prov, tc.perm, false, false, "")
		if err := a.AuthorizeOperatorCLIRead(ctx, "Bearer "+tok); err != nil {
			t.Fatalf("%s full_access read failed: %v", tc.name, err)
		}
		if err := a.AuthorizeOperatorCLIWrite(ctx, "Bearer "+tok, CLIAccessAction{Title: "Create automation"}); err != nil {
			t.Fatalf("%s full_access write failed: %v", tc.name, err)
		}
	}

	// Read-only, Claude plan, DisableWriteTools, MemoryReview, and unattended non-full_access:
	// reads allowed, writes denied with 403.
	denyCases := []struct {
		name          string
		prov          model.Provider
		perm          string
		unattended    bool
		disableWrites bool
		memReview     string
	}{
		{"codex-ro", model.Provider{ID: "codex", Type: "codex"}, "read_only", false, false, ""},
		{"claude-plan", model.Provider{ID: "claude", Type: "claude"}, "plan", false, false, ""},
		{"disable-writes", model.Provider{ID: "codex", Type: "codex"}, "full_access", false, true, ""},
		{"memory-review", model.Provider{ID: "codex", Type: "codex"}, "full_access", false, false, "review"},
		{"unattended-auto", model.Provider{ID: "codex", Type: "codex"}, "auto_review", true, false, ""},
	}
	for _, tc := range denyCases {
		tok := "tok-deny-" + tc.name
		seedCLIExecution(t, a, tc.name, tok, tc.prov, tc.perm, tc.unattended, tc.disableWrites, tc.memReview)
		if err := a.AuthorizeOperatorCLIRead(ctx, "Bearer "+tok); err != nil {
			t.Fatalf("%s read should succeed, got: %v", tc.name, err)
		}
		var appErr *Error
		if err := a.AuthorizeOperatorCLIWrite(ctx, "Bearer "+tok, CLIAccessAction{Title: "Write"}); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
			t.Fatalf("%s write = %v, want 403", tc.name, err)
		}
	}

	// Unattended full_access run allows writes directly.
	seedCLIExecution(t, a, "unattended-full", "tok-unatt-full", model.Provider{ID: "codex", Type: "codex"}, "full_access", true, false, "")
	if err := a.AuthorizeOperatorCLIWrite(ctx, "Bearer tok-unatt-full", CLIAccessAction{Title: "Write"}); err != nil {
		t.Fatalf("unattended full_access write failed: %v", err)
	}
}

func TestOperatorCLIInteractiveApprovalOnceSessionAndDowngrade(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	exec, sess := seedCLIExecution(t, a, "interactive", "tok-ask", model.Provider{ID: "codex", Type: "codex"}, "auto_review", false, false, "")
	auth := "Bearer tok-ask"

	answerPending := func(optID string, allow bool) model.Request {
		t.Helper()
		var req model.Request
		waitUntil(t, 2*time.Second, func() bool {
			list, err := store.List[model.Request](ctx, a.Store.ReadDB(), "SELECT data FROM requests WHERE run_id=? AND status='pending'", exec.run.ID)
			if err != nil || len(list) == 0 {
				return false
			}
			req = list[0]
			return true
		}, "pending CLI approval card")
		if err := a.Answer(ctx, req.ID, model.Answer{Allow: allow, OptionID: optID}); err != nil {
			t.Fatalf("Answer(%s): %v", optID, err)
		}
		return req
	}

	// 1. Deny rejects with 403.
	errCh := make(chan error, 1)
	go func() {
		errCh <- a.AuthorizeOperatorCLIWrite(ctx, auth, CLIAccessAction{Title: "Create automation", Detail: "Daily brief"})
	}()
	req := answerPending(cliApproveDeny, false)
	if len(req.Options) != 3 || req.Options[1].ID != cliApproveSession {
		t.Fatalf("expected 3 approval options including allow_session, got %+v", req.Options)
	}
	var appErr *Error
	if err := <-errCh; !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
		t.Fatalf("expected 403 on deny, got %v", err)
	}

	// 2. Allow once permits this call only, not subsequent calls.
	go func() {
		errCh <- a.AuthorizeOperatorCLIWrite(ctx, auth, CLIAccessAction{Title: "Create automation", Detail: "Once"})
	}()
	answerPending(cliApproveOnce, true)
	if err := <-errCh; err != nil {
		t.Fatalf("expected allow_once to succeed, got %v", err)
	}
	if a.hasCLISessionGrant(sess.ID) {
		t.Fatal("allow_once must not set session grant")
	}

	// 3. Concurrent writes with Allow this session pop only one approval card and grant both.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = a.AuthorizeOperatorCLIWrite(ctx, auth, CLIAccessAction{Title: "Create automation", Detail: "Batch"})
		}(i)
	}
	answerPending(cliApproveSession, true)
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("expected concurrent writes after allow_session to succeed, got %v", errs)
	}
	if !a.hasCLISessionGrant(sess.ID) {
		t.Fatal("expected session grant to be cached after allow_session")
	}

	// 4. Subsequent write succeeds immediately without prompting.
	if err := a.AuthorizeOperatorCLIWrite(ctx, auth, CLIAccessAction{Title: "Create automation", Detail: "Cached"}); err != nil {
		t.Fatalf("expected cached session grant to allow write: %v", err)
	}

	// 5. Downgrading permission clears the cached session grant and blocks writes in read_only.
	exec.mu.Lock()
	err = exec.savePermissionLocked("read_only")
	exec.mu.Unlock()
	if err != nil {
		t.Fatalf("savePermissionLocked: %v", err)
	}
	if a.hasCLISessionGrant(sess.ID) {
		t.Fatal("expected permission change to clear cached CLI session grant")
	}
	if err := a.AuthorizeOperatorCLIWrite(ctx, auth, CLIAccessAction{Title: "Blocked"}); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
		t.Fatalf("expected 403 after downgrade to read_only, got %v", err)
	}

	// 6. Full access watch --check skips pre-run approval prompt.
	fullExec, _ := seedCLIExecution(t, a, "watch-full", "tok-watch-full", model.Provider{ID: "codex", Type: "codex"}, "full_access", false, false, "")
	if _, err := a.CreateSessionWatchCLI(ctx, "Bearer tok-watch-full", WatchCreateInput{
		Name:          "Full access watch",
		Prompt:        "Check deploy",
		PreRunCommand: "echo ok",
	}); err != nil {
		t.Fatalf("expected full_access watch --check to skip approval, got %v", err)
	}
	reqs, err := store.List[model.Request](ctx, a.Store.ReadDB(), "SELECT data FROM requests WHERE run_id=?", fullExec.run.ID)
	if err != nil || len(reqs) != 0 {
		t.Fatalf("expected no approval requests for full_access watch, got %+v err=%v", reqs, err)
	}
}

func TestCrossTargetReadAccessAndAutoUpdateManifestGuard(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	roExec, _ := seedCLIExecution(t, a, "ro-read", "tok-ro-read", model.Provider{ID: "codex", Type: "codex"}, "read_only", false, false, "")
	if !a.hasOperatorCLICrossTargetAccess(ctx, roExec) {
		t.Fatal("expected read_only active execution to allow cross-target read-only CLI queries")
	}
	reviewExec, _ := seedCLIExecution(t, a, "mem-review", "tok-mem-review", model.Provider{ID: "codex", Type: "codex"}, "full_access", true, false, "review")
	if a.hasOperatorCLICrossTargetAccess(ctx, reviewExec) {
		t.Fatal("expected automated memory review run to remain scoped")
	}

	base := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "example.desk",
		Name:            "Desk",
		Version:         "1.0.0",
		Contributes: model.PluginContributions{
			ResourceSources: []model.ResourceSourceContribution{
				{ID: "docs", Name: "Docs", Driver: "resource-stdio-v1", Command: "bin/docs"},
			},
			Views: []model.ViewContribution{
				{ID: "main", Title: "Desk", Surface: "primary", Entry: "ui/index.html", Permissions: []string{"agents:read"}, ConnectOrigins: []string{"https://api.example.com"}},
			},
		},
	}
	safeUpdate := base
	safeUpdate.Version = "1.0.1"
	if !manifestsSafeForAutoUpdate(base, safeUpdate) {
		t.Fatal("expected metadata-only update to remain auto-update safe")
	}

	addBackend := base
	addBackend.Contributes.Views = []model.ViewContribution{base.Contributes.Views[0]}
	addBackend.Contributes.Views[0].Backend = &model.ViewBackend{Driver: "action-stdio-v1", Command: "bin/handler"}
	if manifestsSafeForAutoUpdate(base, addBackend) {
		t.Fatal("expected adding a view backend command to require manual review")
	}

	expandPerms := base
	expandPerms.Contributes.Views = []model.ViewContribution{base.Contributes.Views[0]}
	expandPerms.Contributes.Views[0].Permissions = []string{"agents:read", "chat:send"}
	if manifestsSafeForAutoUpdate(base, expandPerms) {
		t.Fatal("expected expanding view permissions to require manual review")
	}

	changeResourceCmd := base
	changeResourceCmd.Contributes.ResourceSources = []model.ResourceSourceContribution{
		{ID: "docs", Name: "Docs", Driver: "resource-stdio-v1", Command: "bin/other"},
	}
	if manifestsSafeForAutoUpdate(base, changeResourceCmd) {
		t.Fatal("expected changing resource source command to require manual review")
	}
}
