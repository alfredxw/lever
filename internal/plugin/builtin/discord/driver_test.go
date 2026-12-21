package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"lever/internal/channelcore"
	"lever/internal/plugin"
)

func TestDiscordDriverGatewayAndDeliver(t *testing.T) {
	var posted string
	var edited string

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		// Send Op 10 Hello
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"op":10,"d":{"heartbeat_interval":60000}}`))
		// Read Op 2 Identify
		_, idRaw, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var gp gatewayPayload
		_ = json.Unmarshal(idRaw, &gp)
		if gp.Op != 2 {
			return
		}
		// Send READY + MESSAGE_CREATE
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"op":0,"s":1,"t":"READY","d":{"session_id":"sess-1","resume_gateway_url":"","user":{"id":"900","username":"lever"}}}`))
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"op":0,"s":2,"t":"MESSAGE_CREATE","d":{"id":"m-1","channel_id":"ch-1","guild_id":"g-1","content":"<@900> status","timestamp":"2026-01-01T00:00:00Z","author":{"id":"u-1","username":"alice"},"mentions":[{"id":"900","username":"lever"}]}}`))
		<-r.Context().Done()
	}))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/users/@me"):
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "900", "username": "lever"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/gateway/bot"):
			_ = json.NewEncoder(w).Encode(map[string]any{"url": wsURL})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/channels/ch-1/messages"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			posted, _ = body["content"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "reply-1"})
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/channels/ch-1/messages/reply-1"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			edited, _ = body["content"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "reply-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer apiSrv.Close()

	drv := &Driver{APIBaseURL: apiSrv.URL, HTTPClient: apiSrv.Client()}
	ident, err := drv.Verify(context.Background(), map[string]string{"botToken": "MT.test"})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if ident.ID != "900" {
		t.Fatalf("unexpected identity: %+v", ident)
	}

	inst, err := drv.NewInstance(map[string]string{"botToken": "MT.test", "allowedGuildIds": "g-1"})
	if err != nil {
		t.Fatalf("NewInstance: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var got plugin.BotInboundMessage
	if err := inst.Listen(ctx, nil, func(_ context.Context, msg plugin.BotInboundMessage) error {
		got = msg
		cancel()
		return nil
	}); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if got.ID != "m-1" || got.ChatType != "group" || len(got.Mentions) != 1 || !got.Mentions[0].IsSelf {
		t.Fatalf("unexpected inbound message: %+v", got)
	}

	rec, err := inst.Deliver(context.Background(), plugin.BotDeliverRequest{
		ChatID: "ch-1",
		Text:   "All green",
	})
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if rec.MessageID != "reply-1" || posted != "All green" {
		t.Fatalf("unexpected deliver: rec=%+v posted=%q", rec, posted)
	}
	editable := inst.(plugin.BotEditableInstance)
	if err := editable.EditMessage(context.Background(), "ch-1", "reply-1", "Done"); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	if edited != "Done" {
		t.Fatalf("expected edited text Done, got %q", edited)
	}
}

func TestDiscordClose4014IsTerminal(t *testing.T) {
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"op":10,"d":{"heartbeat_interval":60000}}`))
		_, _, _ = conn.Read(r.Context())
		_ = conn.Close(websocket.StatusCode(4014), "Disallowed intent")
	}))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/users/@me") {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "900", "username": "lever"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"url": wsURL})
	}))
	defer apiSrv.Close()

	drv := &Driver{APIBaseURL: apiSrv.URL, HTTPClient: apiSrv.Client()}
	inst, err := drv.NewInstance(map[string]string{"botToken": "MT.test"})
	if err != nil {
		t.Fatalf("NewInstance: %v", err)
	}
	err = inst.Listen(context.Background(), nil, func(context.Context, plugin.BotInboundMessage) error { return nil })
	state, ok := channelcore.TerminalState(err)
	if !ok || state != "auth_failed" || !strings.Contains(err.Error(), "Message Content Intent") {
		t.Fatalf("expected 4014 auth_failed terminal error with Message Content hint, got ok=%v state=%q err=%v", ok, state, err)
	}
}
