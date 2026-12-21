package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"lever/internal/channelcore"
	"lever/internal/plugin"
)

func TestTelegramDriverVerifyListenDeliverEdit(t *testing.T) {
	var sentHTML bool
	var editedText string
	var pollCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"id":         1001,
					"is_bot":     true,
					"first_name": "LeverBot",
					"username":   "lever_test_bot",
				},
			})
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			if pollCalls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"result": []map[string]any{{
						"update_id": 42,
						"message": map[string]any{
							"message_id":        9,
							"message_thread_id": 77,
							"date":              1700000000,
							"from":              map[string]any{"id": 500, "first_name": "Alice", "username": "alice"},
							"chat":              map[string]any{"id": -100999, "type": "supergroup", "title": "Eng"},
							"text":              "🚀 @lever_test_bot deploy now",
							"entities":          []map[string]any{{"type": "mention", "offset": 3, "length": 15}},
						},
					}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []any{}})
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["parse_mode"] == "HTML" {
				sentHTML = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     true,
				"result": map[string]any{"message_id": 321, "message_thread_id": 77},
			})
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			editedText, _ = body["text"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := &Driver{BaseURL: srv.URL, HTTPClient: srv.Client()}
	ident, err := drv.Verify(context.Background(), map[string]string{"botToken": "tok-123"})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if ident.ID != "1001" || ident.Username != "lever_test_bot" {
		t.Fatalf("unexpected identity: %+v", ident)
	}

	inst, err := drv.NewInstance(map[string]string{"botToken": "tok-123"})
	if err != nil {
		t.Fatalf("NewInstance: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var got plugin.BotInboundMessage
	err = inst.Listen(ctx, nil, func(_ context.Context, msg plugin.BotInboundMessage) error {
		got = msg
		cancel()
		return nil
	})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if got.ChatType != "group" || got.ThreadID != "77" || len(got.Mentions) != 1 || !got.Mentions[0].IsSelf {
		t.Fatalf("unexpected inbound message: %+v", got)
	}

	rec, err := inst.Deliver(context.Background(), plugin.BotDeliverRequest{
		ChatID:   "-100999",
		ThreadID: "77",
		Text:     "**Done** `ok`",
		Markdown: true,
	})
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if !sentHTML || rec.MessageID != "321" {
		t.Fatalf("unexpected delivery: sentHTML=%v rec=%+v", sentHTML, rec)
	}

	editable := inst.(plugin.BotEditableInstance)
	if err := editable.EditMessage(context.Background(), "-100999", "321", "**Updated**"); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	if !strings.Contains(editedText, "<b>Updated</b>") {
		t.Fatalf("expected HTML bold in edit, got %q", editedText)
	}
}

func TestTelegramDriverAuthFailureIsTerminal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 401, "description": "Unauthorized"})
	}))
	defer srv.Close()

	drv := &Driver{BaseURL: srv.URL, HTTPClient: srv.Client()}
	_, err := drv.Verify(context.Background(), map[string]string{"botToken": "secret-token"})
	if state, ok := channelcore.TerminalState(err); !ok || state != "auth_failed" {
		t.Fatalf("expected auth_failed terminal error, got ok=%v state=%q err=%v", ok, state, err)
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("token leaked in error: %v", err)
	}
}
