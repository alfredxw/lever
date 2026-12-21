package slack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"lever/internal/plugin"
)

func TestSlackDriverSocketModeAndDeliver(t *testing.T) {
	ackedCh := make(chan string, 1)
	var postedText string
	var updatedText string

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		ev, _ := json.Marshal(map[string]any{
			"envelope_id": "env-1",
			"type":        "events_api",
			"payload": map[string]any{
				"event": map[string]any{
					"type":         "app_mention",
					"channel":      "C123",
					"channel_type": "channel",
					"user":         "U999",
					"text":         "<@U_BOT> run tests",
					"ts":           "1700000000.000100",
				},
			},
		})
		_ = conn.Write(r.Context(), websocket.MessageText, ev)
		_, ackRaw, err := conn.Read(r.Context())
		if err == nil {
			var ack map[string]string
			_ = json.Unmarshal(ackRaw, &ack)
			ackedCh <- ack["envelope_id"]
		}
		<-r.Context().Done()
	}))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/auth.test"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user_id": "U_BOT", "bot_id": "B1", "user": "lever"})
		case strings.HasSuffix(r.URL.Path, "/apps.connections.open"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": wsURL})
		case strings.HasSuffix(r.URL.Path, "/users.info"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": map[string]any{"real_name": "Alice"}})
		case strings.HasSuffix(r.URL.Path, "/conversations.info"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "channel": map[string]any{"name": "eng"}})
		case strings.HasSuffix(r.URL.Path, "/chat.postMessage"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			postedText, _ = body["text"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "1700000001.000200"})
		case strings.HasSuffix(r.URL.Path, "/chat.update"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			updatedText, _ = body["text"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "1700000001.000200"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer apiSrv.Close()

	drv := &Driver{APIBaseURL: apiSrv.URL, HTTPClient: apiSrv.Client()}
	ident, err := drv.Verify(context.Background(), map[string]string{"appToken": "xapp-test", "botToken": "xoxb-test"})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if ident.ID != "U_BOT" {
		t.Fatalf("unexpected identity: %+v", ident)
	}

	inst, err := drv.NewInstance(map[string]string{"appToken": "xapp-test", "botToken": "xoxb-test"})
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
	if ackedEnvelope := <-ackedCh; ackedEnvelope != "env-1" {
		t.Fatalf("expected envelope ACK before handler, got %q", ackedEnvelope)
	}
	if got.ChatID != "C123" || got.UserName != "Alice" || len(got.Mentions) != 1 || !got.Mentions[0].IsSelf {
		t.Fatalf("unexpected inbound message: %+v", got)
	}

	rec, err := inst.Deliver(context.Background(), plugin.BotDeliverRequest{
		ChatID:        "C123",
		MessageID:     "C123:1700000000.000100",
		ReplyInThread: true,
		Text:          "**Passed** [logs](https://example.com)",
		Markdown:      true,
	})
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if rec.MessageID != "1700000001.000200" || !strings.Contains(postedText, "*Passed* <https://example.com|logs>") {
		t.Fatalf("unexpected deliver: rec=%+v text=%q", rec, postedText)
	}

	editable := inst.(plugin.BotEditableInstance)
	if err := editable.EditMessage(context.Background(), "C123", rec.MessageID, "**Final**"); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	if updatedText != "*Final*" {
		t.Fatalf("unexpected edit text: %q", updatedText)
	}
}
