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
	larkbot "lever/internal/plugin/builtin/lark-bot"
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

func TestOperatorCLIOwnerVsGuestIsolation(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// Seed a private target chat + memory to verify cross-target isolation.
	privateExec, privateSess := seedCLIExecution(t, a, "private-target", "tok-private-target", model.Provider{ID: "codex", Type: "codex"}, "full_access", false, false, "")
	if _, err := a.AppendAgentMemory(ctx, privateSess.AgentID, "- Private owner note", false); err != nil {
		t.Fatalf("AppendAgentMemory: %v", err)
	}
	_ = privateExec

	// Configure a Feishu bot (admin = ou_admin) and a generic bot plugin (admin = u_admin).
	feishuCfg := feishuBotConfig{
		ID:      "bot-feishu-1",
		AppID:   "cli_test",
		Enabled: true,
		Binding: channelBinding{ID: "bind-1", UserID: "ou_owner"},
		Settings: model.FeishuBotSettings{
			Admins: []string{"ou_admin"},
		},
	}
	a.mu.Lock()
	a.feishu.bots = []feishuBotConfig{feishuCfg}
	a.mu.Unlock()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO channel_connections(kind,data) VALUES(?,?) ON CONFLICT(kind) DO UPDATE SET data=excluded.data",
			larkbot.ChannelID, store.JSON(feishuSaveConfig{Bots: []feishuBotConfig{feishuCfg}})); err != nil {
			return err
		}
		if err := saveBotChannelBotsTx(ctx, tx, "lever.telegram", []botChannelConfig{{
			ID:       "tg-bot-1",
			PluginID: "lever.telegram",
			Enabled:  true,
			Binding:  botChannelBinding{ID: "tg-bind-1", UserID: "u_owner"},
			Settings: model.BotInstanceSettings{Admins: []string{"u_admin"}},
		}}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,lan,policy) VALUES('hub-1','space-team','',?,'e',0,1),('hub-1','space-personal','',?,'e',0,1)`,
			`{"spaceKind":"team"}`, `{"spaceKind":"personal"}`,
		); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("seed channel/space metadata: %v", err)
	}

	assertIsolated := func(t *testing.T, label, auth string, exec *execution) {
		t.Helper()
		var appErr *Error
		if err := a.AuthorizeOperatorCLIRead(ctx, auth); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
			t.Fatalf("%s: AuthorizeOperatorCLIRead = %v, want 403", label, err)
		}
		if err := a.AuthorizeOperatorCLIWrite(ctx, auth, CLIAccessAction{Title: "Write"}); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
			t.Fatalf("%s: AuthorizeOperatorCLIWrite = %v, want 403", label, err)
		}
		if a.hasOperatorCLICrossTargetAccess(ctx, exec) {
			t.Fatalf("%s: expected hasOperatorCLICrossTargetAccess=false", label)
		}
		if a.IsFullAccessExecution(ctx, auth) {
			t.Fatalf("%s: expected IsFullAccessExecution=false", label)
		}
		id, err := a.CLIIdentity(ctx, auth)
		if err != nil || !id.Isolated || id.Writes != "denied" {
			t.Fatalf("%s: CLIIdentity = (%+v, %v), want isolated=true writes=denied", label, id, err)
		}
		if _, err := a.FindChatContextCLI(ctx, auth, FindContextCLIInput{ChatID: privateSess.ChatID}); err == nil {
			t.Fatalf("%s: expected explicit chatId FindChatContextCLI rejected", label)
		}
		if _, err := a.ReadChatContextCLI(ctx, auth, ReadContextCLIInput{ChatID: privateSess.ChatID, Target: "main"}); err == nil {
			t.Fatalf("%s: expected explicit chatId ReadChatContextCLI rejected", label)
		}
		if _, err := a.ListTopicsCLI(ctx, auth, ListTopicsCLIInput{ChatID: privateSess.ChatID}); err == nil {
			t.Fatalf("%s: expected explicit chatId ListTopicsCLI rejected", label)
		}
		if _, err := a.MemoryReadCLI(ctx, auth, "agent", privateSess.AgentID, ""); err == nil {
			t.Fatalf("%s: expected explicit agentId MemoryReadCLI rejected", label)
		}
		if _, err := a.MemoryWriteCLI(ctx, auth, MemoryWriteInput{AgentID: privateSess.AgentID, Action: "append", Text: "x"}); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
			t.Fatalf("%s: explicit agentId MemoryWriteCLI = %v, want 403", label, err)
		}
		if _, err := a.CreateTopicsCLI(ctx, auth, []TopicCreateItem{{ChatID: privateSess.ChatID, Title: "Hijack", RequestKey: "k-" + label}}); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
			t.Fatalf("%s: explicit chatId CreateTopicsCLI = %v, want 403", label, err)
		}
		if _, err := a.ResourceSourcesCLI(ctx, auth); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
			t.Fatalf("%s: ResourceSourcesCLI = %v, want 403", label, err)
		}
		if _, err := a.FileTransferCLI(ctx, auth, FileTransferInput{Action: "list"}); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
			t.Fatalf("%s: FileTransferCLI = %v, want 403", label, err)
		}
		if _, err := a.CreateSessionWatchCLI(ctx, auth, WatchCreateInput{Name: "Watch", Prompt: "Poll"}); !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
			t.Fatalf("%s: CreateSessionWatchCLI = %v, want 403", label, err)
		}
	}

	assertOwnerFull := func(t *testing.T, label, auth string, exec *execution) {
		t.Helper()
		if err := a.AuthorizeOperatorCLIRead(ctx, auth); err != nil {
			t.Fatalf("%s: AuthorizeOperatorCLIRead failed: %v", label, err)
		}
		if err := a.AuthorizeOperatorCLIWrite(ctx, auth, CLIAccessAction{Title: "Write"}); err != nil {
			t.Fatalf("%s: AuthorizeOperatorCLIWrite failed: %v", label, err)
		}
		if !a.hasOperatorCLICrossTargetAccess(ctx, exec) {
			t.Fatalf("%s: expected hasOperatorCLICrossTargetAccess=true", label)
		}
		id, err := a.CLIIdentity(ctx, auth)
		if err != nil || id.Isolated || id.Writes != "allowed" {
			t.Fatalf("%s: CLIIdentity = (%+v, %v), want isolated=false writes=allowed", label, id, err)
		}
		if _, err := a.ResourceSourcesCLI(ctx, auth); err != nil {
			t.Fatalf("%s: ResourceSourcesCLI failed: %v", label, err)
		}
		if mem, err := a.MemoryReadCLI(ctx, auth, "agent", privateSess.AgentID, ""); err != nil || mem.Content == "" {
			t.Fatalf("%s: MemoryReadCLI explicit agent = (%+v, %v), want content", label, mem, err)
		}
	}

	// 1. Feishu Bot non-admin (group & DM) under full_access -> strictly isolated.
	feishuGuestExec, _ := seedCLIExecution(t, a, "feishu-guest", "tok-feishu-guest", model.Provider{ID: "codex", Type: "codex"}, "full_access", true, false, "")
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?)",
			feishuGuestExec.run.ID, store.JSON(feishuDeliveryMeta{BotID: "bot-feishu-1", RemoteChatID: "oc_group_1", RemoteUserID: "ou_stranger", ChatType: "group"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertIsolated(t, "feishu-group-guest", "Bearer tok-feishu-guest", feishuGuestExec)

	// 2. Feishu Bot admin in group chat (Option 1A) -> stays Owner.
	feishuAdminGroupExec, _ := seedCLIExecution(t, a, "feishu-admin-group", "tok-feishu-admin-group", model.Provider{ID: "codex", Type: "codex"}, "full_access", true, false, "")
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?)",
			feishuAdminGroupExec.run.ID, store.JSON(feishuDeliveryMeta{BotID: "bot-feishu-1", RemoteChatID: "oc_group_1", RemoteUserID: "ou_admin", ChatType: "group"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertOwnerFull(t, "feishu-group-admin", "Bearer tok-feishu-admin-group", feishuAdminGroupExec)

	// 3. Generic bot channel plugin: non-admin isolated, owner/admin stays Owner.
	botGuestExec, _ := seedCLIExecution(t, a, "tg-guest", "tok-tg-guest", model.Provider{ID: "codex", Type: "codex"}, "full_access", true, false, "")
	botAdminExec, _ := seedCLIExecution(t, a, "tg-admin", "tok-tg-admin", model.Provider{ID: "codex", Type: "codex"}, "full_access", true, false, "")
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO bot_channel_delivery_meta(run_id,plugin_id,data) VALUES(?,?,?)",
			botGuestExec.run.ID, "lever.telegram", store.JSON(botDeliveryMeta{PluginID: "lever.telegram", BotID: "tg-bot-1", RemoteUserID: "u_other", ChatType: "group"})); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO bot_channel_delivery_meta(run_id,plugin_id,data) VALUES(?,?,?)",
			botAdminExec.run.ID, "lever.telegram", store.JSON(botDeliveryMeta{PluginID: "lever.telegram", BotID: "tg-bot-1", RemoteUserID: "u_owner", ChatType: "dm"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertIsolated(t, "telegram-guest", "Bearer tok-tg-guest", botGuestExec)
	assertOwnerFull(t, "telegram-admin", "Bearer tok-tg-admin", botAdminExec)

	// 4. Personal Larkx /cmd (both group & DM, always owner-triggered) -> stays Owner with zero change.
	larkxExec, _ := seedCLIExecution(t, a, "larkx-cmd", "tok-larkx-cmd", model.Provider{ID: "codex", Type: "codex"}, "full_access", true, false, "")
	larkxExec.session.Channel = &model.ChannelOrigin{Channel: "lever.larkx", ChatID: "123456", Kind: "group", Command: "/ask"}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		turn := personalTurn{
			binding:      "lever.larkx:acct-1",
			remoteChat:   "123456",
			conversation: "group",
			command:      "/ask",
			signature:    "AI",
			chatName:     "Team Group",
			replyMode:    model.PersonalChannelReplyThread,
		}
		return turn.record(ctx, tx, larkxExec.run.ID)
	}); err != nil {
		t.Fatal(err)
	}
	assertOwnerFull(t, "personal-larkx-cmd", "Bearer tok-larkx-cmd", larkxExec)

	// 5. Remote peer delegation (DelegatedFrom != nil) -> unattended + isolated even under full_access.
	remoteExec, remoteSess := seedCLIExecution(t, a, "remote-del", "tok-remote-del", model.Provider{ID: "codex", Type: "codex"}, "full_access", false, false, "")
	remoteSess.DelegatedFrom = &model.RemoteDelegationSource{DeviceID: "peer-2", RunID: "parent-remote-run"}
	remoteExec.session = remoteSess
	a.mu.Lock()
	realRemote := a.newExecution(remoteExec.run, remoteSess, remoteExec.profile, "", remoteExec.provider, nil)
	a.mu.Unlock()
	if !realRemote.unattended {
		t.Fatal("expected remote delegation execution to be marked unattended")
	}
	assertIsolated(t, "remote-delegation", "Bearer tok-remote-del", remoteExec)

	// 6. Team shared space vs personal space.
	teamExec, teamSess := seedCLIExecution(t, a, "team-shared", "tok-team-shared", model.Provider{ID: "codex", Type: "codex"}, "full_access", false, false, "")
	personalExec, personalSess := seedCLIExecution(t, a, "personal-space", "tok-personal-space", model.Provider{ID: "codex", Type: "codex"}, "full_access", false, false, "")
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, pair := range []struct {
			chatID  string
			spaceID string
		}{
			{teamSess.ChatID, "space-team"},
			{personalSess.ChatID, "space-personal"},
		} {
			ch, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", pair.chatID)
			if err != nil {
				return err
			}
			ch.SharedScope = &model.SharedScope{HubID: "hub-1", SpaceID: pair.spaceID}
			if _, err := tx.ExecContext(ctx, "UPDATE chats SET data=? WHERE id=?", store.JSON(ch), pair.chatID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertIsolated(t, "team-shared-space", "Bearer tok-team-shared", teamExec)
	if topics, err := a.ListTopicsCLI(ctx, "Bearer tok-team-shared", ListTopicsCLIInput{}); err != nil || len(topics) != 0 {
		t.Fatalf("expected team shared ListTopicsCLI without chatId to return empty slice, got (%v, %v)", topics, err)
	}
	assertOwnerFull(t, "personal-space", "Bearer tok-personal-space", personalExec)

	// 7. Local subagent spawned under an isolated parent inherits isolation.
	childExec, childSess := seedCLIExecution(t, a, "isolated-child", "tok-isolated-child", model.Provider{ID: "codex", Type: "codex"}, "full_access", true, false, "")
	childSess.ParentRunID = feishuGuestExec.run.ID
	childSess.Subagent = true
	a.mu.Lock()
	builtChild := a.newExecution(childExec.run, childSess, childExec.profile, "", childExec.provider, nil)
	builtChild.contextToken = "tok-isolated-child"
	a.active[builtChild.run.ID] = builtChild
	a.mu.Unlock()
	if !builtChild.inheritedIsolated {
		t.Fatal("expected child execution spawned under isolated parent to inherit isolation")
	}
	assertIsolated(t, "isolated-subagent-child", "Bearer tok-isolated-child", builtChild)
}
