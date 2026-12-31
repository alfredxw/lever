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
	"lever/internal/plugin"
	"lever/internal/store"
)

type fakeBotDriver struct {
	mu      sync.Mutex
	inbound chan plugin.BotInboundMessage
	sent    []plugin.BotDeliverRequest
	edited  []string
}

func (d *fakeBotDriver) Verify(_ context.Context, creds map[string]string) (plugin.BotIdentity, error) {
	if creds["botToken"] == "" {
		return plugin.BotIdentity{}, errors.New("missing token")
	}
	return plugin.BotIdentity{ID: "bot-uid", Name: "FakeBot", Username: "fake_bot"}, nil
}

func (d *fakeBotDriver) NewInstance(_ map[string]string) (plugin.BotChannelInstance, error) {
	return d, nil
}

func (d *fakeBotDriver) Listen(ctx context.Context, onState func(string, *plugin.BotIdentity), onMessage func(context.Context, plugin.BotInboundMessage) error) error {
	if onState != nil {
		ident := plugin.BotIdentity{ID: "bot-uid", Name: "FakeBot", Username: "fake_bot"}
		onState("online", &ident)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg := <-d.inbound:
			_ = onMessage(ctx, msg)
		}
	}
}

func (d *fakeBotDriver) Deliver(_ context.Context, req plugin.BotDeliverRequest) (plugin.BotDeliverReceipt, error) {
	d.mu.Lock()
	d.sent = append(d.sent, req)
	d.mu.Unlock()
	return plugin.BotDeliverReceipt{MessageID: "remote-msg-1", ThreadID: req.ThreadID}, nil
}

func (d *fakeBotDriver) EditMessage(_ context.Context, _, _, text string) error {
	d.mu.Lock()
	d.edited = append(d.edited, text)
	d.mu.Unlock()
	return nil
}

func TestBuiltinBotChannelsDefaultDisabled(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	plugins, err := a.Plugins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]bool{}
	for _, p := range plugins {
		states[p.ID] = p.Enabled
	}
	for _, id := range []string{"lever.telegram", "lever.slack", "lever.discord"} {
		enabled, ok := states[id]
		if !ok {
			t.Fatalf("missing built-in channel plugin %s", id)
		}
		if enabled {
			t.Fatalf("expected built-in plugin %s to default Enabled=false", id)
		}
	}
	if !states["lever.feishu"] || !states["lever.larkx"] {
		t.Fatalf("expected existing Feishu/Larkx built-ins to remain enabled: %+v", states)
	}
}

func TestBotChannelSummaryAndConfirmUnknownRetry(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	// Enable lever.telegram and register a fake driver.
	drv := &fakeBotDriver{inbound: make(chan plugin.BotInboundMessage, 4)}
	a.botChannels.mu.Lock()
	a.botChannels.drivers["lever.telegram"] = drv
	a.botChannels.mu.Unlock()

	if err := a.UpdatePlugin(ctx, "lever.telegram", true, false); err != nil {
		t.Fatalf("UpdatePlugin: %v", err)
	}

	view, err := a.CreateBotChannelBot(ctx, "lever.telegram", model.BotCreateInput{
		DisplayName: "Ops Bot",
		Preset:      "dev",
		Credentials: map[string]string{"botToken": "tok-1"},
	})
	if err != nil {
		t.Fatalf("CreateBotChannelBot: %v", err)
	}
	if len(view.Bots) != 1 {
		t.Fatalf("expected 1 bot, got %d", len(view.Bots))
	}
	botID := view.Bots[0].ID

	summaries := a.ChannelSummaries(ctx)
	foundTG := false
	for _, s := range summaries {
		if s.PluginID == "lever.telegram" {
			foundTG = true
			if !s.ReadOnly || !s.Configured || s.BotCount != 1 {
				t.Fatalf("unexpected telegram summary: %+v", s)
			}
		}
	}
	if !foundTG {
		t.Fatalf("telegram summary missing from %+v", summaries)
	}

	// Verify RetryChannelReply enforces confirmUnknown=false -> 409 and confirmUnknown=true -> 200.
	runID := "run-unknown-1"
	nowTS := now()
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		ag := model.Agent{ID: "agent-1", Name: "Tester", CreatedAt: nowTS, UpdatedAt: nowTS}
		if _, err := tx.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES(?,?)", ag.ID, store.JSON(ag)); err != nil {
			return err
		}
		ch := model.Chat{ID: "chat-1", AgentID: ag.ID, Title: "Telegram", Source: "channel", Channel: "lever.telegram", CreatedAt: nowTS, UpdatedAt: nowTS}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", ch.ID, ag.ID, store.JSON(ch)); err != nil {
			return err
		}
		sess := model.Session{ID: "sess-1", ChatID: ch.ID, AgentID: ag.ID, Kind: "main", CreatedAt: nowTS}
		if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, ch.ID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		run := model.Run{
			ID:        runID,
			ChatID:    ch.ID,
			SessionID: sess.ID,
			AgentID:   ag.ID,
			Status:    "completed",
			CreatedAt: nowTS,
			Channel:   &model.ChannelTurn{Status: "unknown"},
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)", run.ID, run.SessionID, run.ChatID, run.AgentID, "cmd-unknown-1", "hash-1", run.Status, store.JSON(run)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO channel_deliveries(run_id,binding_id,message_id,part,status,attempts,next_retry_at)
VALUES(?,?,?,?,?,?,?)`,
			runID, botID, "m-1", "answer", "unknown", 1, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// Without confirmation, must return 409 Conflict.
	err = a.RetryChannelReply(ctx, runID, false)
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 without confirmUnknown, got %v", err)
	}

	// With confirmUnknown=true, must reset delivery status out of unknown (pending or sent).
	if err := a.RetryChannelReply(ctx, runID, true); err != nil {
		t.Fatalf("RetryChannelReply(confirmUnknown=true): %v", err)
	}
	var deliveryStatus string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT status FROM channel_deliveries WHERE run_id=? AND part='answer'", runID).Scan(&deliveryStatus); err != nil {
		t.Fatalf("read delivery status: %v", err)
	}
	if deliveryStatus != "pending" && deliveryStatus != "sending" && deliveryStatus != "sent" {
		t.Fatalf("expected pending/sending/sent status after confirmed retry, got %q", deliveryStatus)
	}

	// ReconnectChannelBinding should succeed on the running bot binding.
	if err := a.ReconnectChannelBinding(ctx, botID); err != nil {
		t.Fatalf("ReconnectChannelBinding: %v", err)
	}
	// Give runtime a moment to settle before cleanup.
	time.Sleep(50 * time.Millisecond)
}

func TestPinnedDesktopChatWatchPermissionAndRetry(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	drv := &fakeBotDriver{inbound: make(chan plugin.BotInboundMessage, 4)}
	a.botChannels.mu.Lock()
	a.botChannels.drivers["lever.telegram"] = drv
	a.botChannels.mu.Unlock()
	if err := a.UpdatePlugin(ctx, "lever.telegram", true, false); err != nil {
		t.Fatal(err)
	}
	view, err := a.CreateBotChannelBot(ctx, "lever.telegram", model.BotCreateInput{
		DisplayName: "Pin Bot",
		Credentials: map[string]string{"botToken": "tok-pin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	botID := view.Bots[0].ID

	// Add an admin user to the bot.
	s := view.Bots[0].Settings
	s.Admins = []string{"u-admin"}
	if _, err := a.UpdateBotChannelSettings(ctx, "lever.telegram", botID, s); err != nil {
		t.Fatal(err)
	}

	// Seed a regular Desktop Chat (Channel == "") targeted by a pinned bot group run.
	nowTS := now()
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		ag := model.Agent{ID: "ag-pin", Name: "PinAgent", CreatedAt: nowTS, UpdatedAt: nowTS}
		if _, err := tx.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES(?,?)", ag.ID, store.JSON(ag)); err != nil {
			return err
		}
		ch := model.Chat{ID: "chat-desktop", AgentID: ag.ID, Title: "Desktop", Source: "user", Channel: "", CreatedAt: nowTS, UpdatedAt: nowTS}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", ch.ID, ag.ID, store.JSON(ch)); err != nil {
			return err
		}
		sess := model.Session{ID: "sess-desktop", ChatID: ch.ID, AgentID: ag.ID, Kind: "main", CreatedAt: nowTS}
		if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, ch.ID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		for _, tc := range []struct {
			runID, userID, status string
		}{
			{"run-nonadmin", "u-member", "failed"},
			{"run-admin", "u-admin", "failed"},
		} {
			run := model.Run{ID: tc.runID, ChatID: ch.ID, SessionID: sess.ID, AgentID: ag.ID, Status: "completed", CreatedAt: nowTS, Channel: &model.ChannelTurn{Status: tc.status}}
			if _, err := tx.ExecContext(ctx, "INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)",
				run.ID, run.SessionID, run.ChatID, run.AgentID, "cmd-"+tc.runID, "hash-"+tc.runID, run.Status, store.JSON(run)); err != nil {
				return err
			}
			meta := botDeliveryMeta{PluginID: "lever.telegram", BotID: botID, RemoteChatID: "-100", RemoteUserID: tc.userID, ChatType: "group"}
			if _, err := tx.ExecContext(ctx, "INSERT INTO bot_channel_delivery_meta(run_id,plugin_id,data) VALUES(?,?,?)", tc.runID, "lever.telegram", store.JSON(meta)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO channel_deliveries(run_id,binding_id,message_id,part,status,attempts,next_retry_at) VALUES(?,?,?,?,?,?,?)",
				tc.runID, botID, "m-"+tc.runID, "answer", tc.status, 1, 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Non-admin in pinned desktop chat MUST be denied watch permission (403).
	err = a.requireChannelWatchPermission(ctx, "chat-desktop", "run-nonadmin")
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Status != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin in pinned desktop chat, got %v", err)
	}
	// Admin in pinned desktop chat MUST be allowed.
	if err := a.requireChannelWatchPermission(ctx, "chat-desktop", "run-admin"); err != nil {
		t.Fatalf("expected admin allowed in pinned desktop chat, got %v", err)
	}
	// Retrying a failed delivery in a pinned desktop chat (chats.channel == "") MUST succeed.
	if err := a.RetryChannelReply(ctx, "run-nonadmin", false); err != nil {
		t.Fatalf("RetryChannelReply on pinned desktop chat failed: %v", err)
	}
}

func TestValidateBotCredentialsClearsOptionalTextField(t *testing.T) {
	fields := []model.EventSourceField{
		{ID: "botToken", Label: "Token", Kind: "secret", Required: true},
		{ID: "allowedGuildIds", Label: "Guilds", Kind: "text", Required: false},
	}
	existing := map[string]string{"botToken": "sec-1", "allowedGuildIds": "123,456"}
	merged, pub, err := validateBotCredentials(fields, map[string]string{"botToken": "", "allowedGuildIds": "", "extra": "ignored"}, existing)
	if err != nil {
		t.Fatalf("validateBotCredentials: %v", err)
	}
	if merged["botToken"] != "sec-1" {
		t.Fatalf("expected secret preserved when empty, got %q", merged["botToken"])
	}
	if _, ok := merged["allowedGuildIds"]; ok {
		t.Fatalf("expected optional text field cleared, got %q", merged["allowedGuildIds"])
	}
	if _, ok := merged["extra"]; ok {
		t.Fatalf("expected undeclared field stripped")
	}
	if len(pub) != 0 {
		t.Fatalf("expected empty publicFields, got %+v", pub)
	}
}

func TestBotReconnectDoesNotWaitForPluginSwitchLock(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	const id = "lever.telegram"
	a.botChannels.mu.Lock()
	a.botChannels.drivers[id] = &fakeBotDriver{}
	a.botChannels.mu.Unlock()
	view, err := a.CreateBotChannelBot(t.Context(), id, model.BotCreateInput{
		DisplayName: "Test", Preset: "dev", Credentials: map[string]string{"botToken": "test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.startBotChannels()

	// A plugin switch holds a.mu while it waits for the bot lifecycle lock.
	a.mu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := a.ReconnectBotChannelBot(t.Context(), id, view.Bots[0].ID)
		done <- err
	}()
	select {
	case err = <-done:
		a.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		a.mu.Unlock()
		t.Fatal("bot reconnect blocked on the application lock")
	}
}
